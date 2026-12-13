package planning_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func saveStoredHistory(t *testing.T, store household.Store, provider string, payload string) {
	t.Helper()
	if err := store.Update(t.Context(), func(tx household.Writer) error {
		return storage.Put(tx, storage.K("reference", "history"), storage.Reference{
			Provider: provider,
			Loaded:   "2026-01-01T00:00:00Z",
			Payload:  json.RawMessage(payload),
		})
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSavedBacktestTracksLinkedBudgetCashQuotesHistoryAndDeterminism(t *testing.T) {
	ctx := t.Context()
	store := memory.New()
	h, err := planning.WithStore(store)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Bundled Shiller history by default, constant withdrawal from desiredAnnualSpend.
	plan := planning.Plan{
		Age: new(65.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 25,
		DesiredAnnualSpend: new(planning.USDFromCents(2400000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.0),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(10000000)},
		Cash:   &planning.Cash{InitialValue: planning.USDFromCents(500000)},
	}
	created, err := h.CreateScenario(ctx, "retire", plan)
	if err != nil {
		t.Fatal(err)
	}

	req := planning.SavedBacktestRequest{
		Scenario: "retire",
		Months:   24,
	}
	first, err := h.Backtest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.Backtest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if first.StartingBalance.Cents() != 10500000 ||
		first.WithdrawalMode != "constant" ||
		first.AnnualSpending == nil || first.AnnualSpending.Cents() != 2400000 ||
		first.CashSource != "scenario assumption" ||
		first.HistorySource != "bundled" ||
		first.Backtest.RequestedMonths != 24 ||
		first.Backtest.TotalScenarios <= 0 {
		t.Fatalf("unexpected bundled saved backtest result: %+v", first)
	}
	b1, _ := json.Marshal(first)
	b2, _ := json.Marshal(second)
	if !bytes.Equal(b1, b2) {
		t.Fatalf("expected byte-identical deterministic replay")
	}

	// Store a 4-month flat 0% real return history.
	// With $105,000.00 balance and $24,000.00/yr ($2,000.00/mo) over 3 months:
	// 2 rolling windows (2020-01..2020-03, 2020-02..2020-04), both succeed with endingReserve = $99,000.00.
	saveStoredHistory(t, store, "file", `{"yearlyDates":["2020-01"],"monthlyReturns":[0,0,0,0]}`)
	flatRes, err := h.Backtest(ctx, planning.SavedBacktestRequest{Scenario: "retire", Months: 3})
	if err != nil {
		t.Fatal(err)
	}
	if flatRes.HistorySource != "file" ||
		flatRes.Backtest.TotalScenarios != 2 ||
		flatRes.Backtest.SuccessfulScenarios != 2 ||
		flatRes.Backtest.FailureRate != 0 ||
		flatRes.Backtest.HardestWindow.EndingReserve.Cents() != 9900000 {
		t.Fatalf("unexpected flat-history result: %+v", flatRes)
	}

	// Update stored data history to include a -50% crash in month 4: [0, 0, 0, -0.5].
	// Window 1 (2020-01..2020-03): $105,000 - 3*$2,000 = $99,000.00.
	// Window 2 (2020-02..2020-04): after 2 months = $101,000.00; month 3 applies -50% -> $50,500.00 - $2,000 = $48,500.00.
	saveStoredHistory(t, store, "synthetic-crash", `{"yearlyDates":["2020-01"],"monthlyReturns":[0,0,0,-0.5]}`)
	crashRes, err := h.Backtest(ctx, planning.SavedBacktestRequest{Scenario: "retire", Months: 3})
	if err != nil {
		t.Fatal(err)
	}
	if crashRes.HistorySource != "synthetic-crash" ||
		crashRes.Backtest.TotalScenarios != 2 ||
		crashRes.Backtest.HardestWindow.StartMonth != "2020-02" ||
		crashRes.Backtest.HardestWindow.EndingReserve.Cents() != 4850000 {
		t.Fatalf("expected hardest endingReserve=$48,500.00 after history update, got %+v", crashRes)
	}

	// Link Budget cash ($1,200.00 replaces $5,000.00 scenario cash -> $101,200.00 opening).
	// Window 2: ($101,200 - $4,000) * 0.5 - $2,000 = $97,200 * 0.5 - $2,000 = $46,600.00.
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(120000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
		Scenario: "retire", Revision: created.Revision, Action: planning.LinkBudgetCash, Month: "2026-01",
	}); err != nil {
		t.Fatal(err)
	}
	linkedRes, err := h.Backtest(ctx, planning.SavedBacktestRequest{Scenario: "retire", Months: 3})
	if err != nil {
		t.Fatal(err)
	}
	if linkedRes.StartingBalance.Cents() != 10120000 ||
		linkedRes.CashSource != "budget:2026-01" ||
		linkedRes.Backtest.HardestWindow.EndingReserve.Cents() != 4660000 {
		t.Fatalf("expected linked cash $101,200.00 and hardest endingReserve=$46,600.00, got %+v", linkedRes)
	}

	// Saved-quote sensitivity: scenario with 1,000 shares of VTI + $5,000 cash.
	unit150, err := planning.ParseUnitPrice("150.00")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "VTI",
		AsOf:   time.Date(2026, 1, 31, 21, 0, 0, 0, time.UTC),
		Price:  unit150,
		Source: "test-feed",
	}}); err != nil {
		t.Fatal(err)
	}
	quotedPlan := plan
	quotedPlan.Stocks = planning.Stocks{
		InitialValue:       planning.USDFromCents(0),
		AdvancedMode:       new(true),
		IndividualHoldings: []planning.Holding{{Ticker: "VTI", Shares: 1000}},
	}
	if _, err := h.CreateScenario(ctx, "retire-quoted", quotedPlan); err != nil {
		t.Fatal(err)
	}
	saveStoredHistory(t, store, "flat", `{"yearlyDates":["2020-01"],"monthlyReturns":[0,0,0]}`)
	q150, err := h.Backtest(ctx, planning.SavedBacktestRequest{Scenario: "retire-quoted", Months: 3})
	if err != nil {
		t.Fatal(err)
	}
	// $150,000 + $5,000 = $155,000; 3 * $2,000 = $6,000 -> ending $149,000.00.
	if q150.QuoteCount != 1 || q150.StartingBalance.Cents() != 15500000 || q150.Backtest.HardestWindow.EndingReserve.Cents() != 14900000 {
		t.Fatalf("unexpected $150 quote result: %+v", q150)
	}

	unit160, err := planning.ParseUnitPrice("160.00")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "VTI",
		AsOf:   time.Date(2026, 2, 1, 21, 0, 0, 0, time.UTC),
		Price:  unit160,
		Source: "test-feed",
	}}); err != nil {
		t.Fatal(err)
	}
	q160, err := h.Backtest(ctx, planning.SavedBacktestRequest{Scenario: "retire-quoted", Months: 3})
	if err != nil {
		t.Fatal(err)
	}
	// $160,000 + $5,000 = $165,000; 3 * $2,000 = $6,000 -> ending $159,000.00.
	if q160.QuoteCount != 1 || q160.StartingBalance.Cents() != 16500000 || q160.Backtest.HardestWindow.EndingReserve.Cents() != 15900000 {
		t.Fatalf("unexpected $160 quote result: %+v", q160)
	}
}

func TestSavedBacktestScenarioNetAccountsAndValidation(t *testing.T) {
	ctx := t.Context()
	store := memory.New()
	h, err := planning.WithStore(store)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// 4-month series with 3rd-month crash: [0, 0, -0.5, 0].
	saveStoredHistory(t, store, "custom-net", `{"yearlyDates":["2020-01"],"monthlyReturns":[0,0,-0.5,0]}`)

	// DesiredAnnualSpend $36,000 ($3,000/mo) - SocialSecurity $1,000/mo = $2,000/mo net withdrawal.
	netPlan := planning.Plan{
		Age: new(65.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 25,
		DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.0),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(10000000)},
		Cash:   &planning.Cash{InitialValue: planning.USDFromCents(100000)},
		SocialSecurity: []planning.SocialSecurity{{
			StartAge:      65.0,
			MonthlyAmount: planning.USDFromCents(100000),
		}},
	}
	if _, err := h.CreateScenario(ctx, "retire-net", netPlan); err != nil {
		t.Fatal(err)
	}
	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "broker-1", Name: "Taxable Brokerage", Kind: "brokerage", Institution: "Example",
			Owners: []string{"Juniper"}, AsOf: "2026-01-31", Balance: planning.KnownBalance(planning.USDFromCents(400000)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Starting balance = $4,000 brokerage + $1,000 scenario cash = $5,000.00.
	// Withdrawals = [$2,000.00, $2,000.00, $2,000.00].
	// Window 1 (2020-01..2020-03, returns [0, 0, -0.5]):
	//   m1: $5,000 - $2,000 = $3,000
	//   m2: $3,000 - $2,000 = $1,000
	//   m3: $1,000 * 0.5 = $500 < $2,000 -> fails in month 3 (2020-03), shortfall $1,500.00, unfunded $1,500.00.
	// Window 2 (2020-02..2020-04, returns [0, -0.5, 0]):
	//   m1: $5,000 - $2,000 = $3,000
	//   m2: $3,000 * 0.5 = $1,500 < $2,000 -> fails in month 2 (2020-03), shortfall $500.00, unfunded $2,500.00.
	// Hardest window is Window 2 (monthsFunded=1 < 2): shortfall=$500.00, unfunded=$2,500.00.
	res, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:          "retire-net",
		AccountIDs:        []string{"broker-1"},
		ExpectedRevisions: map[string]planning.Revision{"broker-1": planning.RevisionFromInt64(acct.Revision)},
		Months:            3,
		WithdrawalMode:    "scenario_net",
	})
	if err != nil {
		t.Fatalf("Backtest scenario_net: %v", err)
	}
	if res.StartingBalance.Cents() != 500000 ||
		res.WithdrawalMode != "scenario_net" ||
		res.AnnualSpending != nil ||
		len(res.Withdrawals) != 3 ||
		res.Withdrawals[0].Cents() != 200000 ||
		len(res.Sources) != 1 ||
		res.SourceVersion == nil ||
		res.Backtest.TotalScenarios != 2 ||
		res.Backtest.SuccessfulScenarios != 0 ||
		res.Backtest.FailureRate != 100 ||
		res.Backtest.HardestWindow.StartMonth != "2020-02" ||
		res.Backtest.HardestWindow.MonthsFunded != 1 ||
		res.Backtest.HardestWindow.FirstWithdrawalShortfall.Cents() != 50000 ||
		res.Backtest.HardestWindow.UnfundedSpending.Cents() != 250000 {
		t.Fatalf("unexpected scenario_net backtest result: %+v", res)
	}

	// Matching expectedSourceVersion succeeds; stale revision fails with ErrRevisionConflict.
	if _, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:              "retire-net",
		AccountIDs:            []string{"broker-1"},
		ExpectedSourceVersion: res.SourceVersion,
		Months:                3,
		WithdrawalMode:        "scenario_net",
	}); err != nil {
		t.Fatalf("matching expectedSourceVersion failed: %v", err)
	}
	if _, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:          "retire-net",
		AccountIDs:        []string{"broker-1"},
		ExpectedRevisions: map[string]planning.Revision{"broker-1": planning.RevisionFromInt64(acct.Revision + 1)},
		Months:            3,
		WithdrawalMode:    "scenario_net",
	}); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict, got %v", err)
	}

	// Equity-only stored history rejects equityAllocation < 1 in scenario_net mode.
	if _, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:         "retire-net",
		Months:           3,
		WithdrawalMode:   "scenario_net",
		EquityAllocation: new(0.6),
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bond mismatch on equity-only history, got %v", err)
	}

	// Reject combining scenario_net with annualSpending.
	spend := planning.USDFromCents(2400000)
	if _, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:       "retire-net",
		Months:         3,
		WithdrawalMode: "scenario_net",
		AnnualSpending: &spend,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for scenario_net + annualSpending, got %v", err)
	}

	// Reject zero-spend scenario when annualSpending is omitted in constant mode, and all-zero scenario_net.
	zeroPlan := netPlan
	zeroPlan.DesiredAnnualSpend = new(planning.USDFromCents(0))
	if _, err := h.CreateScenario(ctx, "zero-spend", zeroPlan); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario: "zero-spend",
		Months:   3,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for zero desiredAnnualSpend, got %v", err)
	}
	if _, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:       "zero-spend",
		Months:         3,
		WithdrawalMode: "scenario_net",
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for all-zero scenario_net, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/withdrawalMode" {
		t.Fatalf("expected /withdrawalMode pointer, got %q (ok=%v)", ptr, ok)
	}

	// Reject explicit empty withdrawalMode "" and unknown fields via UnmarshalJSON.
	var decoded planning.SavedBacktestRequest
	if err := json.Unmarshal([]byte(`{"scenario":"retire-net","months":3,"withdrawalMode":""}`), &decoded); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty withdrawalMode, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/withdrawalMode" {
		t.Fatalf("expected /withdrawalMode pointer, got %q (ok=%v)", ptr, ok)
	}
	if err := json.Unmarshal([]byte(`{"scenario":"retire-net","months":3,"extra":true}`), &decoded); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unknown field, got %v", err)
	}
}
