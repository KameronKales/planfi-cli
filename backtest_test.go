package engine

import (
	"math"
	"math/rand"
	"strings"
	"testing"
)

func TestSustainableWithdrawalBoundary(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for sample := 0; sample < 48; sample++ {
		returns := make([]float64, 60)
		for i := range returns {
			returns[i] = .8 + .45*rng.Float64()
		}
		balance := rng.Float64() * 2000000
		duration := 6 + rng.Intn(30)
		windows := len(returns) - duration + 1
		safe := safeSpending(returns, balance, duration, windows)
		for _, spend := range []float64{safe, safe + 1} {
			successes := 0
			for start := range windows {
				ending := balance
				for _, gross := range returns[start : start+duration] {
					ending = multiply(ending, gross) - spend/12
					if ending < 0 {
						break
					}
				}
				if ending >= 0 {
					successes++
				}
			}
			if (float64(successes)/float64(windows) >= .95) != (spend == safe) {
				t.Fatalf("sample %d: invalid safe threshold at %.0f", sample, spend)
			}
		}
	}
}

func TestHistoryFormats(t *testing.T) {
	h, err := DecodeHistory([]byte(`{"data":[{"Date":"2000-01-01","P":"100","D":"12","Rate_GS10":"6","CPI":"100"},{"Date":"2000-02-01","P":"102","CPI":"101"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(h.YearlyDates) != 1 || len(h.MonthlyReturns) != 1 || h.MonthlyReturns[0] != .03 || math.Abs(h.BondReturns[0]-(1.005/1.01-1)) > 1e-14 {
		t.Fatal(h)
	}
	if _, err := DecodeHistory([]byte(`{}`)); err == nil {
		t.Fatal("empty history accepted")
	}
}

func TestSingleWindowAndSampleDates(t *testing.T) {
	h := History{MonthlyReturns: make([]float64, 24), YearlyDates: []string{"2000-01", "2001-01"}}
	count := 1
	life := 66.
	in := BacktestInput{RetirementBalance: 100000, AnnualSpending: 0, CurrentAge: 65, LifeExpectancy: &life, Options: BacktestOptions{ScenarioCount: &count, CashFraction: 1}}
	v, err := h.BacktestJSON(in)
	if err != nil {
		t.Fatal(err)
	}
	r := v.(*BacktestResult)
	if r.FailureRate != 0 || r.TotalScenarios != 1 || r.Scenarios[0].StartYear != 2000 || r.Scenarios[0].EndYear != 2000 || r.Scenarios[0].FinalBalance == nil || *r.Scenarios[0].FinalBalance != 100000 {
		t.Fatal(r)
	}
	count = 2
	r = h.Backtest(in)
	if s := r.Scenarios[1]; s.StartYear != 2001 || s.EndYear != 2001 {
		t.Fatal(s)
	}
	for _, n := range []int{0, -1} {
		count = n
		if _, err := h.BacktestJSON(in); err == nil {
			t.Fatalf("accepted scenarioCount=%d", n)
		}
	}
}

func TestHistoryRejectsUnusableData(t *testing.T) {
	tests := []string{
		`{"monthlyReturns":[null],"yearlyDates":["2000-01"]}`,
		`{"monthlyReturns":[-1.01],"yearlyDates":["2000-01"]}`,
		`{"monthlyReturns":[0],"bondMonthlyReturns":[],"yearlyDates":["2000-01"]}`,
		`{"monthlyReturns":[0],"bondMonthlyReturns":[null],"yearlyDates":["2000-01"]}`,
		`{"monthlyReturns":[0],"yearlyDates":["garbage"]}`,
		`{"monthlyReturns":[0],"yearlyDates":["2000-01"],"prices":{"BAD":0}}`,
		`{"data":[{"Date":"2000-01","P":100,"D":0},{"Date":"2000-03","P":100}]}`,
		`{"priceBasis":"nominal","data":[{"Date":"2000-01","P":100,"D":0},{"Date":"2000-02","P":100}]}`,
		`{"data":[{"Date":"2000-01","P":100,"D":0},{"Date":"2000-02","P":"bad"}]}`,
		`{"description":"Shiller U.S. Stock Markets Data (1871-Present) - Optimized","monthlyReturns":[0.1],"yearlyDates":["2000-01"],"cpiValues":[100]}`,
	}
	for _, raw := range tests {
		if _, err := DecodeHistory([]byte(raw)); err == nil {
			t.Fatalf("accepted malformed history %s", raw)
		}
	}
}

func TestLegacyObservationsAndArchivedOptimizer(t *testing.T) {
	raw := `{"description":"Shiller U.S. Stock Markets Data (1871-Present)","data":[{"Date":"1871-09-01","P":"100","D":"12","Price":"109","Dividend":"6","CPI":"100","Rate_GS10":"6"},{"Date":"1871-01-01","Fraction":"1871.79","P":"101","D":"12","CPI":"102","Rate_GS10":"6"},{"Date":"1871-11-01","P":"105","CPI":"103"}]}`
	h, err := DecodeHistory([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(h.MonthlyReturns) != 2 || math.Abs(h.MonthlyReturns[0]) > 1e-15 || math.Abs(h.BondReturns[0]-(1.005/1.02-1)) > 1e-15 {
		t.Fatal(h)
	}
	compact := `{"description":"Shiller U.S. Stock Markets Data (1871-Present) - Optimized","monthlyReturns":[0.02,0.04950495],"cpiValues":[100,102,103],"yearlyDates":["1871-09-01"],"dateRange":{"start":"1871-09-01","end":"1871-11-01","count":3}}`
	optimized, err := DecodeHistory([]byte(compact))
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range h.MonthlyReturns {
		if math.Abs(r-optimized.MonthlyReturns[i]) > 1e-7 {
			t.Fatal(h, optimized)
		}
	}
	if len(optimized.BondReturns) != 0 {
		t.Fatal("fabricated bond returns")
	}
	// Missing yields or CPI remove the bond series without corrupting already-real equities.
	for _, missing := range []string{`"CPI":100`, `"Rate_GS10":6`} {
		raw := `{"data":[{"Date":"2000-01","P":100,"D":12,` + missing + `},{"Date":"2000-02","P":102,"CPI":101}]}`
		h, err = DecodeHistory([]byte(raw))
		if err != nil || h.BondReturns != nil || h.MonthlyReturns[0] != .03 {
			t.Fatal(h, err)
		}
	}
}

func TestBondAllocationRequiresActualBondReturns(t *testing.T) {
	h := History{MonthlyReturns: make([]float64, 24), YearlyDates: []string{"2000-11", "2001-11"}}
	life := 66.
	equity := 0.
	in := BacktestInput{RetirementBalance: 100000, CurrentAge: 65, LifeExpectancy: &life, Options: BacktestOptions{EquityAllocation: &equity}}
	if _, err := h.BacktestJSON(in); err == nil {
		t.Fatal("substituted equity for bonds")
	}
	in.Options.CashFraction = 1
	v, err := h.BacktestJSON(in)
	if err != nil {
		t.Fatal(err)
	}
	if s := v.(*BacktestResult).Scenarios[0]; s.EndYear != 2001 || s.StartYear != 2000 {
		t.Fatal(s)
	}
	equity = 1
	in.Options.CashFraction = 0
	in.Options.AnnualFee = .01
	if _, err := h.BacktestJSON(in); err != nil {
		t.Fatal("equity-only fee should not need bonds", err)
	}
}

func TestFundedSpendingAndEndingReserve(t *testing.T) {
	h := History{MonthlyReturns: make([]float64, 12), YearlyDates: []string{"2001-04"}}
	life := 66.
	for _, tc := range []struct {
		balance, annual float64
		months          int
		reserve         float64
		missed          string
	}{
		{1200, 1200, 12, 0, ""},
		{1200.12, 1200.12, 12, 0, ""},
		{1199.99, 1200, 11, 0, "2002-03"},
		{1000, 1200, 10, 0, "2002-02"},
		{1210, 1200, 12, 10, ""},
		{1, 1200, 0, 0, "2001-04"},
		{0, 0, 12, 0, ""},
	} {
		in := BacktestInput{RetirementBalance: tc.balance, AnnualSpending: tc.annual, CurrentAge: 65, LifeExpectancy: &life}
		r := h.Backtest(in)
		s := r.HardestWindow
		if r.RequestedMonths != 12 || s.StartMonth != "2001-04" || s.EndMonth != "2002-03" || s.FirstUnfundedMonth != tc.missed || s.MonthsFunded != tc.months || s.EndingReserve != tc.reserve || *s.FinalBalance != tc.reserve || s.Success != (tc.months == 12) {
			t.Errorf("balance %v, spending %v: %+v", tc.balance, tc.annual, s)
		}
	}
	in := BacktestInput{RetirementBalance: 1200, AnnualSpending: 1200, CurrentAge: 65, LifeExpectancy: &life, Options: BacktestOptions{IncludeMaxSafeSpending: true}}
	if r := h.Backtest(in); *r.MaximumSafeAnnualSpending != 1200 {
		t.Fatalf("maximum annual spending %v; want 1200", *r.MaximumSafeAnnualSpending)
	}
}

func TestRepeatedFractionalWithdrawals(t *testing.T) {
	h := History{MonthlyReturns: make([]float64, 360), YearlyDates: []string{"2000-01"}}
	life := 95.
	const total = 10000000.
	in := BacktestInput{RetirementBalance: total, AnnualSpending: total / 30, CurrentAge: 65, LifeExpectancy: &life}
	for _, c := range []struct {
		initial float64
		months  int
	}{{total, 360}, {total - .01, 359}} {
		in.RetirementBalance = c.initial
		r := h.Backtest(in)
		if r.HardestWindow.MonthsFunded != c.months || r.HardestWindow.EndingReserve != 0 {
			t.Fatalf("$%.2f: %+v", c.initial, r.HardestWindow)
		}
	}
}

func TestHardestWindowOrdersByFundingReserveThenDate(t *testing.T) {
	h := History{MonthlyReturns: []float64{0, 0, -0.5, 0, 0, 0}, YearlyDates: []string{"2000-01"}, summaryOnly: true}
	life := 65.25
	in := BacktestInput{RetirementBalance: 300, AnnualSpending: 1200, CurrentAge: 65, LifeExpectancy: &life}
	r := h.Backtest(in)
	s := r.HardestWindow
	if r.RequestedMonths != 3 || r.TotalScenarios != 4 || r.SuccessfulScenarios != 1 || r.Scenarios != nil || s.MonthsFunded != 1 || s.StartMonth != "2000-03" || s.EndMonth != "2000-05" || s.FirstUnfundedMonth != "2000-04" || s.EndingReserve != 0 {
		t.Fatal(r, s)
	}
	// Every window is funded. January, February, and March have the same
	// low ending reserve, so the earliest equivalent window is selected.
	in.AnnualSpending = 0
	r = h.Backtest(in)
	if s = r.HardestWindow; r.SuccessfulScenarios != 4 || s.MonthsFunded != 3 || s.EndingReserve != 150 || s.StartMonth != "2000-01" || !s.Success {
		t.Fatal(r, s)
	}
}

func TestBacktestRequiresCompleteHistory(t *testing.T) {
	h := History{MonthlyReturns: make([]float64, 11), YearlyDates: []string{"2000-01"}}
	life := 66.
	in := BacktestInput{RetirementBalance: 1200, AnnualSpending: 1200, CurrentAge: 65, LifeExpectancy: &life}
	if _, err := h.BacktestJSON(in); err == nil || !strings.Contains(err.Error(), "12 months required, 11 available") || h.Backtest(in) != nil {
		t.Fatalf("incomplete history: %v", err)
	}
	life = 65 + 11./12
	if r := h.Backtest(in); r == nil || r.RequestedMonths != 11 || r.TotalScenarios != 1 {
		t.Fatalf("exact eleven-month period rejected: %v", r)
	}
}

func TestHistoricalMedianAndContract(t *testing.T) {
	// In the first two-month window both $100 withdrawals clear. The next
	// window loses its remaining $100 before the second payment.
	life := 65 + 2.0/12
	h := History{MonthlyReturns: []float64{0, 0, -1}, YearlyDates: []string{"2000-01-01"}}
	in := BacktestInput{RetirementBalance: 200, AnnualSpending: 1200, CurrentAge: 65, LifeExpectancy: &life}
	result := h.Backtest(in)
	if result == nil || result.SuccessfulScenarios != 1 || result.MedianYearsLasted != 1.5/12 {
		t.Fatalf("expected a median of 1.5 funded months, got %+v", result)
	}
	for _, invalid := range []*BacktestResult{nil, {RequestedMonths: 4}} {
		if _, err := h.PoorOpening(in, invalid); err == nil {
			t.Fatal("expected an error for a missing or incompatible result")
		}
	}
	badShare := 60.0
	for _, tc := range []struct {
		field  string
		change func(*BacktestInput)
	}{
		{"annualSpending", func(q *BacktestInput) { q.AnnualSpending = -1 }},
		{"retirementBalance", func(q *BacktestInput) { q.RetirementBalance = math.NaN() }},
		{"cashFraction", func(q *BacktestInput) { q.Options.CashFraction = 2 }},
		{"annualFee", func(q *BacktestInput) { q.Options.AnnualFee = math.Inf(1) }},
		{"equityAllocation", func(q *BacktestInput) { q.Options.EquityAllocation = &badShare }},
	} {
		q := in
		tc.change(&q)
		if _, err := h.BacktestJSON(q); err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%s: got %v", tc.field, err)
		}
	}
	for _, r := range []float64{-1.01, math.NaN(), math.Inf(1)} {
		h.MonthlyReturns[1] = r
		if _, err := h.BacktestJSON(in); err == nil || !strings.Contains(err.Error(), "monthlyReturns[1]") {
			t.Errorf("return %v: got %v", r, err)
		}
	}
}

func TestDatedWithdrawalsRespectMarketOrder(t *testing.T) {
	opts := BacktestOptions{}
	h := History{MonthlyReturns: []float64{-.5, 1}, YearlyDates: []string{"2000-01"}}
	// 200 -> 100 -> 25 -> 50, then 25 unpaid. Swap the returns and
	// 200 -> 400 -> 325 -> 162.50 -> 87.50.
	for _, tc := range []struct{ early, late, unpaid, ending float64 }{
		{-.5, 1, 25, 0}, {1, -.5, 0, 87.5},
	} {
		h.MonthlyReturns[0], h.MonthlyReturns[1] = tc.early, tc.late
		out, err := h.ReplayWithdrawalSchedule(t.Context(), 200, []float64{75, 75}, opts)
		if err != nil || out.HardestWindow.UnfundedSpending != tc.unpaid || out.HardestWindow.EndingReserve != tc.ending {
			t.Fatal(out, err)
		}
	}
	// Missing a large first payment leaves only subsequent scheduled amounts unpaid.
	out, err := h.ReplayWithdrawalSchedule(t.Context(), 0, []float64{51.25, 0}, opts)
	if err != nil || out.HardestWindow.UnfundedSpending != 51.25 {
		t.Fatal(out, err)
	}
	for _, invalid := range [][]float64{nil, {0, -1}, {math.Inf(1)}} {
		if _, err := h.ReplayWithdrawalSchedule(t.Context(), 200, invalid, opts); err == nil {
			t.Fatal("invalid dated withdrawal", invalid)
		}
	}
}
