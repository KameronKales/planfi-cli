package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/planning"
)

func roundToCents(v float64) int64 {
	return int64(math.Round(v * 100))
}

func runInvestBacktest(t *testing.T, marketJSON []byte, input any) engine.BacktestResult {
	t.Helper()
	args := []string{"-db", filepath.Join(t.TempDir(), "planfi.sqlite"), "backtest"}
	if marketJSON != nil {
		path := filepath.Join(t.TempDir(), "market.json")
		if err := os.WriteFile(path, marketJSON, 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "-market", path)
	}
	rawIn, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := invest.Run(args, bytes.NewReader(rawIn), &out); err != nil {
		t.Fatalf("invest backtest failed: %v", err)
	}
	var res engine.BacktestResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("decode invest backtest output: %v (%s)", err, out.String())
	}
	return res
}

func TestTypedBacktestAndSpecialistCalculate(t *testing.T) {
	ctx := t.Context()

	// 1. Typed backtest with bundled Shiller history (default optional fields omitted).
	life := 90.0
	res, err := planning.Backtest(ctx, planning.BacktestRequest{
		RetirementBalance: planning.USDFromCents(100000000),
		AnnualSpending:    planning.USDFromCents(4000000),
		CurrentAge:        65,
		LifeExpectancy:    &life,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.RequestedMonths != 300 || res.TotalScenarios == 0 || res.HardestWindow.StartMonth == "" {
		t.Fatalf("unexpected backtest summary: %+v", res)
	}
	if res.Windows != nil || res.MaximumSafeAnnualSpending != nil || res.SafeSpendingFundingShare != 0 {
		t.Fatalf("expected optional fields omitted by default, got windows=%d swr=%v share=%v", len(res.Windows), res.MaximumSafeAnnualSpending, res.SafeSpendingFundingShare)
	}
	if math.Abs((res.SurvivalRate+res.FailureRate)-100) > 1e-12 {
		t.Fatalf("expected survivalRate + failureRate == 100, got %v + %v", res.SurvivalRate, res.FailureRate)
	}
	if res.History.Source != "PlanFi bundled monthly real returns" || res.History.FirstMonth != "1871-01" || res.History.Months < 1800 || len(res.History.ReturnsSHA256) != 64 {
		t.Fatalf("unexpected bundled history provenance: %+v", res.History)
	}
	if !(res.CohortPercentiles.P10.Cents() <= res.CohortPercentiles.P25.Cents() &&
		res.CohortPercentiles.P25.Cents() <= res.CohortPercentiles.P50.Cents() &&
		res.CohortPercentiles.P50.Cents() <= res.CohortPercentiles.P75.Cents() &&
		res.CohortPercentiles.P75.Cents() <= res.CohortPercentiles.P90.Cents()) {
		t.Fatalf("cohort percentiles not monotonic: %+v", res.CohortPercentiles)
	}

	// Backward compatibility: marshaled JSON omits optional fields when not requested.
	rawOut, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var outMap map[string]any
	if err := json.Unmarshal(rawOut, &outMap); err != nil {
		t.Fatal(err)
	}
	for _, omitted := range []string{"windows", "maximumSafeAnnualSpending", "safeSpendingFundingShare"} {
		if _, exists := outMap[omitted]; exists {
			t.Fatalf("expected %q omitted from JSON when not requested", omitted)
		}
	}

	// 2. Typed specialist calculator dispatch (mortgage-prepay).
	calc, err := planning.Calculate(ctx, planning.CalculateRequest{
		Calculator: "mortgage-prepay",
		Input:      json.RawMessage(`{"principal":100000,"mortgageRate":0.06,"remainingMonths":360,"extraMonthly":500,"expectedInvestmentReturn":0.07,"marginalTaxRate":0.32,"itemizesDeductions":false}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var prepay map[string]any
	if err := json.Unmarshal(calc.Output, &prepay); err != nil || len(prepay) == 0 {
		t.Fatalf("expected non-empty calculator output: %s (%v)", calc.Output, err)
	}

	// 3. Unknown calculator returns ErrInvalidInput with /calculator pointer.
	if _, err := planning.Calculate(ctx, planning.CalculateRequest{
		Calculator: "not-a-calculator",
		Input:      json.RawMessage(`{}`),
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/calculator" {
		t.Fatalf("expected /calculator pointer, got %q (%v)", ptr, ok)
	}

	// 4. Out-of-range options and NaN return ErrInvalidInput with exact pointers.
	badEq := 1.5
	if _, err := planning.Backtest(ctx, planning.BacktestRequest{
		RetirementBalance: planning.USDFromCents(10000000),
		AnnualSpending:    planning.USDFromCents(400000),
		CurrentAge:        65,
		EquityAllocation:  &badEq,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for equityAllocation 1.5, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/equityAllocation" {
		t.Fatalf("expected /equityAllocation pointer, got %q (%v)", ptr, ok)
	}
	if _, err := planning.Backtest(ctx, planning.BacktestRequest{
		RetirementBalance: planning.USDFromCents(10000000),
		AnnualSpending:    planning.USDFromCents(400000),
		CurrentAge:        math.NaN(),
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for NaN currentAge, got %v", err)
	}
}

func TestTypedBacktestParityWithInvestBacktest(t *testing.T) {
	ctx := t.Context()

	assertWindowParity := func(t *testing.T, label string, got planning.BacktestWindow, want engine.Scenario) {
		t.Helper()
		if got.StartMonth != want.StartMonth || got.EndMonth != want.EndMonth || got.FirstUnfundedMonth != want.FirstUnfundedMonth ||
			got.MonthsFunded != want.MonthsFunded || got.Success != want.Success ||
			math.Abs(got.YearsLasted-want.YearsLasted) > 1e-12 || math.Abs(got.MaxMarketDrawdown-want.MaxMarketDrawdown) > 1e-12 {
			t.Fatalf("%s metadata mismatch:\n got: %+v\nwant: %+v", label, got, want)
		}
		if got.FirstWithdrawalShortfall.Cents() != roundToCents(want.FirstWithdrawalShortfall) {
			t.Fatalf("%s firstWithdrawalShortfall cents = %d, want %d", label, got.FirstWithdrawalShortfall.Cents(), roundToCents(want.FirstWithdrawalShortfall))
		}
		if got.UnfundedSpending.Cents() != roundToCents(want.UnfundedSpending) {
			t.Fatalf("%s unfundedSpending cents = %d, want %d", label, got.UnfundedSpending.Cents(), roundToCents(want.UnfundedSpending))
		}
		if got.EndingReserve.Cents() != roundToCents(want.EndingReserve) {
			t.Fatalf("%s endingReserve cents = %d, want %d", label, got.EndingReserve.Cents(), roundToCents(want.EndingReserve))
		}
		fb, ok := got.FinalBalance.Value()
		if !ok || want.FinalBalance == nil || fb.Cents() != roundToCents(*want.FinalBalance) {
			t.Fatalf("%s finalBalance = (%v, %v), want %v", label, fb, ok, want.FinalBalance)
		}
	}

	assertSummaryParity := func(t *testing.T, label string, got planning.BacktestSummary, want engine.BacktestResult) {
		t.Helper()
		if got.RequestedMonths != want.RequestedMonths || got.TotalScenarios != want.TotalScenarios || got.SuccessfulScenarios != want.SuccessfulScenarios {
			t.Fatalf("%s counts mismatch: got (%d,%d,%d), want (%d,%d,%d)", label,
				got.RequestedMonths, got.TotalScenarios, got.SuccessfulScenarios,
				want.RequestedMonths, want.TotalScenarios, want.SuccessfulScenarios)
		}
		wantSurvival := float64(want.SuccessfulScenarios) / float64(want.TotalScenarios) * 100
		if math.Abs(got.SurvivalRate-wantSurvival) > 1e-12 || math.Abs(got.FailureRate-want.FailureRate) > 1e-12 {
			t.Fatalf("%s rate mismatch: got (surv=%v, fail=%v), want (surv=%v, fail=%v)", label, got.SurvivalRate, got.FailureRate, wantSurvival, want.FailureRate)
		}
		for _, pair := range []struct {
			name      string
			got, want float64
		}{
			{"averageYearsLasted", got.AverageYearsLasted, want.AverageYearsLasted},
			{"medianYearsLasted", got.MedianYearsLasted, want.MedianYearsLasted},
			{"worstCaseYears", got.WorstCaseYears, want.WorstCaseYears},
			{"bestCaseYears", got.BestCaseYears, want.BestCaseYears},
			{"confidence95Years", got.Confidence95Years, want.Confidence95Years},
			{"confidence99Years", got.Confidence99Years, want.Confidence99Years},
			{"worstMarketDrawdown", got.WorstMarketDrawdown, want.WorstMarketDrawdown},
			{"safeSpendingFundingShare", got.SafeSpendingFundingShare, want.SafeSpendingFundingShare},
		} {
			if math.Abs(pair.got-pair.want) > 1e-12 {
				t.Fatalf("%s %s = %v, want %v", label, pair.name, pair.got, pair.want)
			}
		}
		if (got.MaximumSafeAnnualSpending == nil) != (want.MaximumSafeAnnualSpending == nil) {
			t.Fatalf("%s maximumSafeAnnualSpending presence mismatch: got %v, want %v", label, got.MaximumSafeAnnualSpending, want.MaximumSafeAnnualSpending)
		}
		if got.MaximumSafeAnnualSpending != nil && got.MaximumSafeAnnualSpending.Cents() != roundToCents(*want.MaximumSafeAnnualSpending) {
			t.Fatalf("%s maximumSafeAnnualSpending = %d cents, want %d cents", label, got.MaximumSafeAnnualSpending.Cents(), roundToCents(*want.MaximumSafeAnnualSpending))
		}
		assertWindowParity(t, label+".hardestWindow", got.HardestWindow, want.HardestWindow)
		if len(got.Windows) != len(want.Scenarios) {
			t.Fatalf("%s windows len = %d, want %d", label, len(got.Windows), len(want.Scenarios))
		}
		for i := range got.Windows {
			assertWindowParity(t, label+".windows", got.Windows[i], want.Scenarios[i])
		}
	}

	// Fixture 1: Flat 0% real return — exact exhaustion, $0.01 shortfall, and non-round $10.07 reserve.
	flatMarket := []byte(`{"yearlyDates":["2000-01"],"monthlyReturns":[0,0,0,0,0,0,0,0,0,0,0,0]}`)
	flatHistory := &planning.MonthlyReturnHistory{
		Source:        "Flat zero",
		FirstMonth:    "2000-01",
		EquityReturns: make(planning.RealReturns, 12),
	}
	for _, tc := range []struct {
		name    string
		balance int64
		spend   int64
	}{
		{"flat_exact_exhaustion", 120000, 120000},
		{"flat_one_cent_shortfall", 119999, 120000},
		{"flat_non_round_reserve", 121007, 120000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			life := 66.0
			got, err := planning.Backtest(ctx, planning.BacktestRequest{
				RetirementBalance:      planning.USDFromCents(tc.balance),
				AnnualSpending:         planning.USDFromCents(tc.spend),
				CurrentAge:             65,
				LifeExpectancy:         &life,
				History:                flatHistory,
				IncludeMaxSafeSpending: true,
				IncludeWindows:         true,
			})
			if err != nil {
				t.Fatal(err)
			}
			want := runInvestBacktest(t, flatMarket, engine.BacktestInput{
				RetirementBalance: float64(tc.balance) / 100,
				AnnualSpending:    float64(tc.spend) / 100,
				CurrentAge:        65,
				LifeExpectancy:    &life,
				Options:           engine.BacktestOptions{IncludeMaxSafeSpending: true},
			})
			assertSummaryParity(t, tc.name, got, want)
		})
	}

	// Fixture 2: Crash series with multiple rolling windows.
	t.Run("crash_windows", func(t *testing.T) {
		crashMarket := []byte(`{"yearlyDates":["2000-01"],"monthlyReturns":[0,0,-0.5,0,0,0]}`)
		life := 65.25
		got, err := planning.Backtest(ctx, planning.BacktestRequest{
			RetirementBalance: planning.USDFromCents(30000),
			AnnualSpending:    planning.USDFromCents(120000),
			CurrentAge:        65,
			LifeExpectancy:    &life,
			History: &planning.MonthlyReturnHistory{
				Source:        "Synthetic crash",
				FirstMonth:    "2000-01",
				EquityReturns: planning.RealReturns{0, 0, -0.5, 0, 0, 0},
			},
			IncludeMaxSafeSpending: true,
			IncludeWindows:         true,
		})
		if err != nil {
			t.Fatal(err)
		}
		want := runInvestBacktest(t, crashMarket, engine.BacktestInput{
			RetirementBalance: 300,
			AnnualSpending:    1200,
			CurrentAge:        65,
			LifeExpectancy:    &life,
			Options:           engine.BacktestOptions{IncludeMaxSafeSpending: true},
		})
		assertSummaryParity(t, "crash_windows", got, want)
		if got.SurvivalRate != 25 || got.FailureRate != 75 || got.HardestWindow.StartMonth != "2000-03" || got.HardestWindow.FirstUnfundedMonth != "2000-04" {
			t.Fatalf("unexpected crash summary: %+v", got)
		}
	})

	// Fixture 3: Bond-allocated + cash bucket + cash real return.
	t.Run("bond_allocated", func(t *testing.T) {
		bondMarket := []byte(`{"yearlyDates":["2000-01"],"monthlyReturns":[-0.20,0.05,0.02,-0.10,0.04,0.03],"bondMonthlyReturns":[0.03,0.01,-0.01,0.02,0.01,0.005]}`)
		life := 65.25
		eq := 0.60
		share := 1.0
		got, err := planning.Backtest(ctx, planning.BacktestRequest{
			RetirementBalance:        planning.USDFromCents(1000007),
			AnnualSpending:           planning.USDFromCents(400004),
			CurrentAge:               65,
			LifeExpectancy:           &life,
			EquityAllocation:         &eq,
			CashFraction:             0.10,
			CashAnnualRealReturn:     0.012,
			AnnualFee:                0.005,
			IncludeMaxSafeSpending:   true,
			SafeSpendingFundingShare: &share,
			IncludeWindows:           true,
			History: &planning.MonthlyReturnHistory{
				Source:        "Paired stock/bond",
				FirstMonth:    "2000-01",
				EquityReturns: planning.RealReturns{-0.20, 0.05, 0.02, -0.10, 0.04, 0.03},
				BondReturns:   planning.RealReturns{0.03, 0.01, -0.01, 0.02, 0.01, 0.005},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		want := runInvestBacktest(t, bondMarket, engine.BacktestInput{
			RetirementBalance: 10000.07,
			AnnualSpending:    4000.04,
			CurrentAge:        65,
			LifeExpectancy:    &life,
			Options: engine.BacktestOptions{
				EquityAllocation:         &eq,
				CashFraction:             0.10,
				CashAnnualRealReturn:     0.012,
				AnnualFee:                0.005,
				IncludeMaxSafeSpending:   true,
				SafeSpendingFundingShare: &share,
			},
		})
		assertSummaryParity(t, "bond_allocated", got, want)
	})

	// Fixture 4: Fee-adjusted + SWR on bundled Shiller dataset (1871-present).
	t.Run("bundled_fee_and_swr", func(t *testing.T) {
		life := 92.0
		eq := 0.60
		share := 0.90
		got, err := planning.Backtest(ctx, planning.BacktestRequest{
			RetirementBalance:        planning.USDFromCents(75000007),
			AnnualSpending:           planning.USDFromCents(3123456),
			CurrentAge:               62,
			LifeExpectancy:           &life,
			EquityAllocation:         &eq,
			AnnualFee:                0.0075,
			IncludeMaxSafeSpending:   true,
			SafeSpendingFundingShare: &share,
			IncludeWindows:           true,
		})
		if err != nil {
			t.Fatal(err)
		}
		want := runInvestBacktest(t, nil, engine.BacktestInput{
			RetirementBalance: 750000.07,
			AnnualSpending:    31234.56,
			CurrentAge:        62,
			LifeExpectancy:    &life,
			Options: engine.BacktestOptions{
				EquityAllocation:         &eq,
				AnnualFee:                0.0075,
				IncludeMaxSafeSpending:   true,
				SafeSpendingFundingShare: &share,
			},
		})
		assertSummaryParity(t, "bundled_fee_and_swr", got, want)
	})
}

func TestTypedBacktestCohortPercentilesAndWindows(t *testing.T) {
	ctx := t.Context()

	// 10 single-month windows starting with $1,000.00 and $0 spending.
	// Monthly returns produce exact ending reserves: $900, $1000, $1100, ..., $1800.
	// Sorted cents: 90000, 100000, 110000, 120000, 130000, 140000, 150000, 160000, 170000, 180000.
	// Nearest-rank indices for n=10:
	//   p10 -> idx 0 ($900.00)
	//   p25 -> ceil(2.5)-1 = idx 2 ($1,100.00)
	//   p50 -> ceil(5.0)-1 = idx 4 ($1,300.00)
	//   p75 -> ceil(7.5)-1 = idx 7 ($1,600.00)
	//   p90 -> ceil(9.0)-1 = idx 8 ($1,700.00)
	life := 65.0 + 1.0/12.0
	returns := planning.RealReturns{0.30, -0.10, 0.80, 0.00, 0.50, 0.20, 0.70, 0.10, 0.60, 0.40}
	req := planning.BacktestRequest{
		RetirementBalance: planning.USDFromCents(100000),
		AnnualSpending:    planning.USDFromCents(0),
		CurrentAge:        65,
		LifeExpectancy:    &life,
		History: &planning.MonthlyReturnHistory{
			Source:        "Ten distinct months",
			FirstMonth:    "2020-01",
			EquityReturns: returns,
		},
	}

	withoutWindows, err := planning.Backtest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	wantPct := planning.BacktestCohortPercentiles{
		P10: planning.USDFromCents(90000),
		P25: planning.USDFromCents(110000),
		P50: planning.USDFromCents(130000),
		P75: planning.USDFromCents(160000),
		P90: planning.USDFromCents(170000),
	}
	if withoutWindows.CohortPercentiles != wantPct {
		t.Fatalf("cohortPercentiles = %+v, want %+v", withoutWindows.CohortPercentiles, wantPct)
	}
	if withoutWindows.Windows != nil {
		t.Fatalf("expected nil windows when includeWindows is false, got %d", len(withoutWindows.Windows))
	}

	req.IncludeWindows = true
	withWindows, err := planning.Backtest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if withWindows.CohortPercentiles != wantPct {
		t.Fatalf("cohortPercentiles changed when includeWindows=true: %+v", withWindows.CohortPercentiles)
	}
	if len(withWindows.Windows) != 10 {
		t.Fatalf("windows len = %d, want 10", len(withWindows.Windows))
	}
	if withWindows.Windows[0].StartMonth != "2020-01" || withWindows.Windows[0].EndingReserve != planning.USDFromCents(130000) ||
		withWindows.Windows[1].StartMonth != "2020-02" || withWindows.Windows[1].EndingReserve != planning.USDFromCents(90000) ||
		withWindows.Windows[9].StartMonth != "2020-10" || withWindows.Windows[9].EndingReserve != planning.USDFromCents(140000) {
		t.Fatalf("unexpected chronological windows: first=%+v second=%+v last=%+v", withWindows.Windows[0], withWindows.Windows[1], withWindows.Windows[9])
	}
}

func TestTypedBacktestDatedWithdrawals(t *testing.T) {
	ctx := t.Context()

	// Independent derivation:
	// Balance = $300.00, withdrawals = [$100.07, $200.00], returns = [0, 0, -0.5]
	// Window 1 (2020-01..2020-02):
	//   Month 1: $300.00 * 1.0 - $100.07 = $199.93
	//   Month 2: $199.93 * 1.0 - $200.00 = -$0.07 -> unfunded in 2020-02, shortfall $0.07, unfunded $0.07
	// Window 2 (2020-02..2020-03):
	//   Month 1: $300.00 * 1.0 - $100.07 = $199.93
	//   Month 2: $199.93 * 0.5 - $200.00 = $99.965 - $200.00 = -$100.035 -> rounded $100.04 shortfall
	rawReq := `{
		"retirementBalance": {"currency": "USD", "amount": "300.00"},
		"withdrawals": [
			{"currency": "USD", "amount": "100.07"},
			{"currency": "USD", "amount": "200.00"}
		],
		"includeWindows": true,
		"history": {
			"source": "Variable withdrawal test",
			"firstMonth": "2020-01",
			"equityReturns": [0, 0, -0.5]
		}
	}`
	var req planning.BacktestRequest
	if err := json.Unmarshal([]byte(rawReq), &req); err != nil {
		t.Fatalf("expected withdrawals-only JSON request to unmarshal cleanly: %v", err)
	}
	res, err := planning.Backtest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if res.RequestedMonths != 2 || res.TotalScenarios != 2 || res.SuccessfulScenarios != 0 || res.SurvivalRate != 0 || res.FailureRate != 100 {
		t.Fatalf("unexpected variable withdrawal summary: %+v", res)
	}
	if res.Windows[0].FirstWithdrawalShortfall != planning.USDFromCents(7) || res.Windows[0].UnfundedSpending != planning.USDFromCents(7) {
		t.Fatalf("window 0 shortfall mismatch: %+v", res.Windows[0])
	}
	if res.HardestWindow.StartMonth != "2020-02" || res.HardestWindow.FirstUnfundedMonth != "2020-03" || res.HardestWindow.FirstWithdrawalShortfall != planning.USDFromCents(10004) {
		t.Fatalf("hardestWindow mismatch: %+v", res.HardestWindow)
	}

	// Exact parity with engine.History.ReplayWithdrawalSchedule.
	h := engine.History{YearlyDates: []string{"2020-01-01"}, MonthlyReturns: []float64{0, 0, -0.5}}
	direct, err := h.ReplayWithdrawalSchedule(ctx, 300, []float64{100.07, 200}, engine.BacktestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.HardestWindow.UnfundedSpending.Cents() != roundToCents(direct.HardestWindow.UnfundedSpending) {
		t.Fatalf("parity mismatch with ReplayWithdrawalSchedule: got %d, want %d", res.HardestWindow.UnfundedSpending.Cents(), roundToCents(direct.HardestWindow.UnfundedSpending))
	}

	// Mutual exclusion and validation pointers for withdrawals[].
	share := 0.95
	life := 90.0
	for _, tc := range []struct {
		name    string
		req     planning.BacktestRequest
		wantPtr string
	}{
		{"empty_withdrawals", planning.BacktestRequest{RetirementBalance: planning.USDFromCents(10000), Withdrawals: []planning.USD{}}, "/withdrawals"},
		{"negative_withdrawal", planning.BacktestRequest{RetirementBalance: planning.USDFromCents(10000), Withdrawals: []planning.USD{planning.USDFromCents(100), planning.USDFromCents(-1)}}, "/withdrawals/1"},
		{"with_annual_spending", planning.BacktestRequest{RetirementBalance: planning.USDFromCents(10000), AnnualSpending: planning.USDFromCents(100), Withdrawals: []planning.USD{planning.USDFromCents(100)}}, "/annualSpending"},
		{"with_current_age", planning.BacktestRequest{RetirementBalance: planning.USDFromCents(10000), CurrentAge: 65, Withdrawals: []planning.USD{planning.USDFromCents(100)}}, "/currentAge"},
		{"with_life_expectancy", planning.BacktestRequest{RetirementBalance: planning.USDFromCents(10000), LifeExpectancy: &life, Withdrawals: []planning.USD{planning.USDFromCents(100)}}, "/lifeExpectancy"},
		{"with_swr_flag", planning.BacktestRequest{RetirementBalance: planning.USDFromCents(10000), IncludeMaxSafeSpending: true, Withdrawals: []planning.USD{planning.USDFromCents(100)}}, "/includeMaxSafeSpending"},
		{"with_swr_share", planning.BacktestRequest{RetirementBalance: planning.USDFromCents(10000), SafeSpendingFundingShare: &share, Withdrawals: []planning.USD{planning.USDFromCents(100)}}, "/safeSpendingFundingShare"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := planning.Backtest(ctx, tc.req)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.wantPtr {
				t.Fatalf("pointer = (%q, %v), want %q (err=%v)", ptr, ok, tc.wantPtr, err)
			}
		})
	}
}

func TestTypedBacktestProvenanceMatchesSimulateSpendingPaths(t *testing.T) {
	ctx := t.Context()

	life := 66.0
	bt, err := planning.Backtest(ctx, planning.BacktestRequest{
		RetirementBalance: planning.USDFromCents(10000000),
		AnnualSpending:    planning.USDFromCents(400000),
		CurrentAge:        65,
		LifeExpectancy:    &life,
	})
	if err != nil {
		t.Fatal(err)
	}
	sim, err := planning.SimulateSpendingPaths(ctx, planning.SeededSpendingRequest{
		StartingBalance: planning.USDFromCents(10000000),
		Withdrawals:     []planning.USD{planning.USDFromCents(40000)},
		Seed:            1,
		PathCount:       1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if bt.History != sim.History {
		t.Fatalf("bundled history provenance mismatch:\n backtest: %+v\n simulate: %+v", bt.History, sim.History)
	}

	// Signed zero normalization: -0.0 and +0.0 hash identically; changing one observation changes SHA-256.
	negZero := math.Copysign(0, -1)
	hPos, err := planning.Backtest(ctx, planning.BacktestRequest{
		RetirementBalance: planning.USDFromCents(10000),
		Withdrawals:       []planning.USD{planning.USDFromCents(100)},
		History:           &planning.MonthlyReturnHistory{Source: "Zero", FirstMonth: "2020-01", EquityReturns: planning.RealReturns{0}},
	})
	if err != nil {
		t.Fatal(err)
	}
	hNeg, err := planning.Backtest(ctx, planning.BacktestRequest{
		RetirementBalance: planning.USDFromCents(10000),
		Withdrawals:       []planning.USD{planning.USDFromCents(100)},
		History:           &planning.MonthlyReturnHistory{Source: "Zero", FirstMonth: "2020-01", EquityReturns: planning.RealReturns{negZero}},
	})
	if err != nil {
		t.Fatal(err)
	}
	hDiff, err := planning.Backtest(ctx, planning.BacktestRequest{
		RetirementBalance: planning.USDFromCents(10000),
		Withdrawals:       []planning.USD{planning.USDFromCents(100)},
		History:           &planning.MonthlyReturnHistory{Source: "Zero", FirstMonth: "2020-01", EquityReturns: planning.RealReturns{0.01}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hPos.History.ReturnsSHA256 != hNeg.History.ReturnsSHA256 || len(hPos.History.ReturnsSHA256) != 64 {
		t.Fatalf("expected identical SHA-256 for +0.0 and -0.0: %q vs %q", hPos.History.ReturnsSHA256, hNeg.History.ReturnsSHA256)
	}
	if hPos.History.ReturnsSHA256 == hDiff.History.ReturnsSHA256 {
		t.Fatalf("expected different SHA-256 when return changes: %q", hPos.History.ReturnsSHA256)
	}
}

func TestTypedBacktestErrorPropagation(t *testing.T) {
	// 1. Context cancellation returns context.Canceled (never ErrInvalidInput or insufficient history).
	t.Run("context_canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		life := 90.0
		_, err := planning.Backtest(ctx, planning.BacktestRequest{
			RetirementBalance: planning.USDFromCents(100000000),
			AnnualSpending:    planning.USDFromCents(4000000),
			CurrentAge:        65,
			LifeExpectancy:    &life,
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("context.Canceled must not be wrapped as ErrInvalidInput: %v", err)
		}
	})

	// 2. Context deadline exceeded returns context.DeadlineExceeded.
	t.Run("context_deadline_exceeded", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer cancel()
		life := 90.0
		_, err := planning.Backtest(ctx, planning.BacktestRequest{
			RetirementBalance: planning.USDFromCents(100000000),
			AnnualSpending:    planning.USDFromCents(4000000),
			CurrentAge:        65,
			LifeExpectancy:    &life,
		})
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected pure context.DeadlineExceeded, got %v", err)
		}
	})

	// 3. Bond mismatch returns accurate ErrInvalidInput at /history/bondReturns (not insufficient history).
	t.Run("bond_mismatch", func(t *testing.T) {
		ctx := t.Context()
		life := 66.0
		eq := 0.60
		_, err := planning.Backtest(ctx, planning.BacktestRequest{
			RetirementBalance: planning.USDFromCents(10000000),
			AnnualSpending:    planning.USDFromCents(400000),
			CurrentAge:        65,
			LifeExpectancy:    &life,
			EquityAllocation:  &eq,
			History: &planning.MonthlyReturnHistory{
				Source:        "Equity only",
				FirstMonth:    "2000-01",
				EquityReturns: make(planning.RealReturns, 12),
			},
		})
		if !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for missing bondReturns, got %v", err)
		}
		if ptr, ok := planning.InputPointer(err); !ok || ptr != "/history/bondReturns" {
			t.Fatalf("pointer = (%q, %v), want /history/bondReturns (err=%v)", ptr, ok, err)
		}
		if strings.Contains(err.Error(), "complete window") {
			t.Fatalf("bond mismatch misreported as insufficient history: %v", err)
		}

		// 100% cash allocation needs no bond returns and must succeed.
		if _, err := planning.Backtest(ctx, planning.BacktestRequest{
			RetirementBalance: planning.USDFromCents(10000000),
			AnnualSpending:    planning.USDFromCents(400000),
			CurrentAge:        65,
			LifeExpectancy:    &life,
			EquityAllocation:  &eq,
			CashFraction:      1.0,
			History: &planning.MonthlyReturnHistory{
				Source:        "Equity only",
				FirstMonth:    "2000-01",
				EquityReturns: make(planning.RealReturns, 12),
			},
		}); err != nil {
			t.Fatalf("100%% cash allocation should not require bondReturns: %v", err)
		}
	})

	// 4. Overflows return accurate numeric/cent-resolution errors (not insufficient history).
	t.Run("overflows", func(t *testing.T) {
		ctx := t.Context()
		life := 66.0

		// 4a. Input balance outside exact-cent range.
		_, err := planning.Backtest(ctx, planning.BacktestRequest{
			RetirementBalance: planning.USDFromCents(100 * (1 << 46)),
			AnnualSpending:    planning.USDFromCents(0),
			CurrentAge:        65,
			LifeExpectancy:    &life,
		})
		if !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for huge balance, got %v", err)
		}
		if ptr, ok := planning.InputPointer(err); !ok || ptr != "/retirementBalance" {
			t.Fatalf("pointer = (%q, %v), want /retirementBalance", ptr, ok)
		}

		// 4b. Simulation +Inf overflow inside engine.backtestSchedule.
		hugeReturns := make(planning.RealReturns, 12)
		for i := range hugeReturns {
			hugeReturns[i] = 1e150
		}
		_, err = planning.Backtest(ctx, planning.BacktestRequest{
			RetirementBalance: planning.USDFromCents(100000),
			AnnualSpending:    planning.USDFromCents(0),
			CurrentAge:        65,
			LifeExpectancy:    &life,
			History: &planning.MonthlyReturnHistory{
				Source:        "Extreme growth",
				FirstMonth:    "2000-01",
				EquityReturns: hugeReturns,
			},
		})
		if !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "outside the supported numeric range") {
			t.Fatalf("expected numeric range overflow error, got %v", err)
		}

		// 4c. Finite ending reserve exceeding exact cent-resolution range (2^46 dollars).
		centOverflowReturns := make(planning.RealReturns, 12)
		for i := range centOverflowReturns {
			centOverflowReturns[i] = 100
		}
		_, err = planning.Backtest(ctx, planning.BacktestRequest{
			RetirementBalance: planning.USDFromCents(100000000),
			AnnualSpending:    planning.USDFromCents(0),
			CurrentAge:        65,
			LifeExpectancy:    &life,
			History: &planning.MonthlyReturnHistory{
				Source:        "Cent overflow growth",
				FirstMonth:    "2000-01",
				EquityReturns: centOverflowReturns,
			},
		})
		if !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "cent-resolution range") {
			t.Fatalf("expected cent-resolution range overflow error, got %v", err)
		}
	})

	// 5. Insufficient history, omitted lifeExpectancy with currentAge >= 90, invalid safeSpendingFundingShare, and strict JSON decoding.
	t.Run("validation_pointers", func(t *testing.T) {
		ctx := t.Context()
		life := 66.0
		_, err := planning.Backtest(ctx, planning.BacktestRequest{
			RetirementBalance: planning.USDFromCents(100000),
			AnnualSpending:    planning.USDFromCents(10000),
			CurrentAge:        65,
			LifeExpectancy:    &life,
			History: &planning.MonthlyReturnHistory{
				Source:        "Too short",
				FirstMonth:    "2000-01",
				EquityReturns: make(planning.RealReturns, 6),
			},
		})
		if !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "12 months required, 6 available") {
			t.Fatalf("expected insufficient history error with counts, got %v", err)
		}
		if ptr, ok := planning.InputPointer(err); !ok || ptr != "/history" {
			t.Fatalf("pointer = (%q, %v), want /history", ptr, ok)
		}

		// Omitted lifeExpectancy with currentAge >= 90.
		_, err = planning.Backtest(ctx, planning.BacktestRequest{
			RetirementBalance: planning.USDFromCents(100000),
			AnnualSpending:    planning.USDFromCents(10000),
			CurrentAge:        95,
		})
		if !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for currentAge=95 without lifeExpectancy, got %v", err)
		}
		if ptr, ok := planning.InputPointer(err); !ok || ptr != "/lifeExpectancy" {
			t.Fatalf("pointer = (%q, %v), want /lifeExpectancy", ptr, ok)
		}

		// Invalid safeSpendingFundingShare values.
		for _, bad := range []float64{0, -0.1, 1.01, math.NaN(), math.Inf(1)} {
			s := bad
			_, err = planning.Backtest(ctx, planning.BacktestRequest{
				RetirementBalance:        planning.USDFromCents(100000),
				AnnualSpending:           planning.USDFromCents(10000),
				CurrentAge:               65,
				LifeExpectancy:           &life,
				IncludeMaxSafeSpending:   true,
				SafeSpendingFundingShare: &s,
			})
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("safeSpendingFundingShare=%v: expected ErrInvalidInput, got %v", bad, err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != "/safeSpendingFundingShare" {
				t.Fatalf("safeSpendingFundingShare=%v: pointer = (%q, %v), want /safeSpendingFundingShare", bad, ptr, ok)
			}
		}

		// JSON missing required constant-mode fields when withdrawals omitted.
		for _, tc := range []struct {
			raw     string
			wantPtr string
		}{
			{`{"retirementBalance":{"currency":"USD","amount":"100.00"},"currentAge":65}`, "/annualSpending"},
			{`{"retirementBalance":{"currency":"USD","amount":"100.00"},"annualSpending":{"currency":"USD","amount":"10.00"}}`, "/currentAge"},
			{`{"retirementBalance":{"currency":"USD","amount":"100.00"},"withdrawals":[]}`, "/withdrawals"},
			{`{"retirementBalance":{"currency":"USD","amount":"100.00"},"annualSpending":{"currency":"USD","amount":"10.00"},"withdrawals":[{"currency":"USD","amount":"10.00"}]}`, "/annualSpending"},
		} {
			var q planning.BacktestRequest
			err := json.Unmarshal([]byte(tc.raw), &q)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("raw=%s: expected ErrInvalidInput, got %v", tc.raw, err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.wantPtr {
				t.Fatalf("raw=%s: pointer = (%q, %v), want %q (err=%v)", tc.raw, ptr, ok, tc.wantPtr, err)
			}
		}
	})
}
