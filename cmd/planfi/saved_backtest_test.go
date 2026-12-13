package main

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestSavedBacktestAccountsLinkedCashQuotesHistoryAndValidation(t *testing.T) {
	ctx := t.Context()
	c := isolatedCLI(t)
	h, err := planning.Open(ctx, filepath.Join(c.dir, "household.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// 1. Fail closed on unset/zero desiredAnnualSpend when annualSpending is omitted.
	zeroPlan := planning.Plan{
		Age: new(65.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 25,
		DesiredAnnualSpend: new(planning.USDFromCents(0)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.0),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(10000000)},
		Cash:   &planning.Cash{InitialValue: planning.USDFromCents(1000000)},
	}
	if _, err := h.CreateScenario(ctx, "zero-spend", zeroPlan); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario: "zero-spend", Months: 12,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unset/zero spending, got %v", err)
	}
	zeroUSD := planning.USDFromCents(0)
	if _, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario: "zero-spend", Months: 12, AnnualSpending: &zeroUSD,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for explicit $0.00 annualSpending, got %v", err)
	}

	// 2. Scenario with Social Security ($12,000/yr at age 65) and desiredAnnualSpend ($36,000/yr) ->
	// scenario_net monthly withdrawal is ($36,000 - $12,000) / 12 = $2,000.00/mo.
	netPlan := planning.Plan{
		Age: new(65.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 25,
		DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.0),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(10000000)},
		Cash:   &planning.Cash{InitialValue: planning.USDFromCents(500000)},
		SocialSecurity: []planning.SocialSecurity{{
			StartAge:      65.0,
			MonthlyAmount: planning.USDFromCents(100000),
		}},
	}
	created, err := h.CreateScenario(ctx, "retire-net", netPlan)
	if err != nil {
		t.Fatal(err)
	}

	// Save a brokerage account (1,000 shares of VTI) + saved quote ($150.00 -> $150,000.00).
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
	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "broker-1", Name: "Taxable Brokerage", Kind: "brokerage", Institution: "Example",
			Owners: []string{"Juniper"}, AsOf: "2026-01-31", Balance: planning.KnownBalance(planning.USDFromCents(15000000)),
			Holdings: []planning.InvestmentHolding{{
				Name: "VTI", Symbol: "VTI", AssetClass: "us_equity",
				Value:     planning.USDFromCents(15000000),
				CostBasis: new(planning.USDFromCents(10000000)),
				Lot:       &planning.BrokerageLot{ID: "vti-1", Acquired: "2020-01-02", Shares: 1000},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Run scenario_net with accountIds + expectedRevisions against bundled Shiller history.
	goRes, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:          "retire-net",
		AccountIDs:        []string{"broker-1"},
		ExpectedRevisions: map[string]planning.Revision{"broker-1": planning.RevisionFromInt64(acct.Revision)},
		Months:            12,
		WithdrawalMode:    "scenario_net",
	})
	if err != nil {
		t.Fatalf("Backtest scenario_net: %v", err)
	}
	// Starting balance = $150,000 brokerage + $5,000 scenario cash = $155,000.00.
	if goRes.StartingBalance.Cents() != 15500000 ||
		goRes.WithdrawalMode != "scenario_net" ||
		goRes.AnnualSpending != nil ||
		len(goRes.Withdrawals) != 12 ||
		goRes.Withdrawals[0].Cents() != 200000 ||
		len(goRes.Sources) != 1 ||
		goRes.SourceVersion == nil ||
		goRes.HistorySource != "bundled" ||
		goRes.Backtest.RequestedMonths != 12 ||
		goRes.Backtest.TotalScenarios <= 0 {
		t.Fatalf("unexpected scenario_net result: %+v", goRes)
	}

	// CLI JSON parity with Go result.
	cliRaw := operationResult(t, c, `{
		"scenario":"retire-net",
		"accountIds":["broker-1"],
		"expectedRevisions":{"broker-1":1},
		"months":12,
		"withdrawalMode":"scenario_net"
	}`, "ops", "saved-backtest")
	var cliRes planning.SavedBacktestResult
	if err := json.Unmarshal(cliRaw, &cliRes); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliRes, goRes) {
		t.Fatalf("CLI/Go mismatch:\ngot=%+v\nwant=%+v", cliRes, goRes)
	}

	// Constant mode CLI JSON parity with Go result.
	constGo, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:          "retire-net",
		AccountIDs:        []string{"broker-1"},
		ExpectedRevisions: map[string]planning.Revision{"broker-1": planning.RevisionFromInt64(acct.Revision)},
		Months:            12,
	})
	if err != nil {
		t.Fatal(err)
	}
	constRaw := operationResult(t, c, `{
		"scenario":"retire-net",
		"accountIds":["broker-1"],
		"expectedRevisions":{"broker-1":1},
		"months":12
	}`, "ops", "saved-backtest")
	var constCLI planning.SavedBacktestResult
	if err := json.Unmarshal(constRaw, &constCLI); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(constCLI, constGo) {
		t.Fatalf("constant mode CLI/Go mismatch:\ngot=%+v\nwant=%+v", constCLI, constGo)
	}
	if constGo.WithdrawalMode != "constant" || constGo.AnnualSpending == nil || constGo.AnnualSpending.Cents() != 3600000 {
		t.Fatalf("unexpected constant mode result: %+v", constGo)
	}

	// 3. Updating stored data history via CLI updates the next run immediately.
	// 4-month flat history [0, 0, 0, 0] with months=3:
	//   $155,000 - 3 * $2,000 = $149,000.00 across 2 windows.
	flatHistory := c.write("flat-history.json", `{"yearlyDates":["2020-01"],"monthlyReturns":[0,0,0,0]}`)
	c.must("", "data", "history", "-file", flatHistory)
	flatRes, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:       "retire-net",
		AccountIDs:     []string{"broker-1"},
		Months:         3,
		WithdrawalMode: "scenario_net",
	})
	if err != nil {
		t.Fatal(err)
	}
	if flatRes.HistorySource != "file" ||
		flatRes.Backtest.TotalScenarios != 2 ||
		flatRes.Backtest.SuccessfulScenarios != 2 ||
		flatRes.Backtest.HardestWindow.EndingReserve.Cents() != 14900000 {
		t.Fatalf("expected flat history endingReserve=$149,000.00 (2 windows), got %+v", flatRes)
	}

	// Update data history to include a -50% crash in month 4: [0, 0, 0, -0.5].
	// Window 2 (2020-02..2020-04): ($155,000 - $4,000) * 0.5 - $2,000 = $75,500 - $2,000 = $73,500.00.
	crashHistory := c.write("crash-history.json", `{"yearlyDates":["2020-01"],"monthlyReturns":[0,0,0,-0.5]}`)
	c.must("", "data", "history", "-file", crashHistory)
	crashRes, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:       "retire-net",
		AccountIDs:     []string{"broker-1"},
		Months:         3,
		WithdrawalMode: "scenario_net",
	})
	if err != nil {
		t.Fatal(err)
	}
	if crashRes.HistorySource != "file" ||
		crashRes.Backtest.TotalScenarios != 2 ||
		crashRes.Backtest.HardestWindow.StartMonth != "2020-02" ||
		crashRes.Backtest.HardestWindow.EndingReserve.Cents() != 7350000 {
		t.Fatalf("expected crash history endingReserve=$73,500.00, got %+v", crashRes)
	}

	// 4. Updating linked Budget cash ($20,000 replaces $5,000 -> $170,000 opening) updates the result
	// and invalidates the prior expectedSourceVersion.
	if _, err := h.SetOpeningCash(ctx, "2026-01-31", planning.USDFromCents(2000000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
		Scenario: "retire-net", Revision: created.Revision, Action: planning.LinkBudgetCash, Month: "2026-01",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:              "retire-net",
		AccountIDs:            []string{"broker-1"},
		ExpectedSourceVersion: goRes.SourceVersion,
		Months:                3,
		WithdrawalMode:        "scenario_net",
	}); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict for stale expectedSourceVersion, got %v", err)
	}
	// Window 2 with $170,000 opening: ($170,000 - $4,000) * 0.5 - $2,000 = $83,000 - $2,000 = $81,000.00.
	updatedCashRes, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario:       "retire-net",
		AccountIDs:     []string{"broker-1"},
		Months:         3,
		WithdrawalMode: "scenario_net",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updatedCashRes.StartingBalance.Cents() != 17000000 ||
		updatedCashRes.CashSource != "budget:2026-01" ||
		updatedCashRes.Backtest.HardestWindow.EndingReserve.Cents() != 8100000 {
		t.Fatalf("expected updated cash $170,000.00 and endingReserve=$81,000.00, got %+v", updatedCashRes)
	}

	// 5. Saved-quote sensitivity: scenario with quoted holding updates StartingBalance, QuoteCount,
	// and Backtest.HardestWindow.EndingReserve when the saved quote changes.
	quotedPlan := netPlan
	quotedPlan.Stocks = planning.Stocks{
		InitialValue: planning.USDFromCents(0),
		AdvancedMode: new(true),
		IndividualHoldings: []planning.Holding{{
			Ticker: "VTI",
			Shares: 1000,
		}},
	}
	if _, err := h.CreateScenario(ctx, "retire-quoted", quotedPlan); err != nil {
		t.Fatal(err)
	}
	c.must("", "data", "history", "-file", flatHistory)
	q150Res, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario: "retire-quoted", Months: 3, WithdrawalMode: "scenario_net",
	})
	if err != nil {
		t.Fatal(err)
	}
	if q150Res.QuoteCount != 1 || q150Res.StartingBalance.Cents() != 15500000 || q150Res.Backtest.HardestWindow.EndingReserve.Cents() != 14900000 {
		t.Fatalf("expected quoteCount=1, startingBalance=$155,000.00, endingReserve=$149,000.00 at $150/sh, got %+v", q150Res)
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
	q160Res, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario: "retire-quoted", Months: 3, WithdrawalMode: "scenario_net",
	})
	if err != nil {
		t.Fatal(err)
	}
	if q160Res.QuoteCount != 1 || q160Res.StartingBalance.Cents() != 16500000 || q160Res.Backtest.HardestWindow.EndingReserve.Cents() != 15900000 {
		t.Fatalf("expected quoteCount=1, startingBalance=$165,000.00, endingReserve=$159,000.00 at $160/sh, got %+v", q160Res)
	}

	// Resetting data history returns to bundled Shiller history.
	c.must("", "data", "history", "-reset")
	resetRes, err := h.Backtest(ctx, planning.SavedBacktestRequest{
		Scenario: "retire-quoted", Months: 12, WithdrawalMode: "scenario_net",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resetRes.HistorySource != "bundled" || resetRes.Backtest.TotalScenarios <= 2 {
		t.Fatalf("expected bundled history after -reset, got %+v", resetRes)
	}

	// 6. CLI rejects explicit empty withdrawalMode "" with invalid_input at /withdrawalMode.
	out, err := c.call(`{"scenario":"retire-net","months":12,"withdrawalMode":""}`, "--json", "ops", "saved-backtest")
	if err == nil {
		t.Fatalf("expected CLI error for empty withdrawalMode, got stdout=%s", out)
	}
	var env struct {
		OK    bool `json:"ok"`
		Error struct {
			Code    string `json:"code"`
			Pointer string `json:"pointer"`
		} `json:"error"`
	}
	if jerr := json.Unmarshal([]byte(out), &env); jerr != nil {
		t.Fatalf("parse CLI error envelope %q: %v", out, jerr)
	}
	if env.OK || env.Error.Code != "invalid_input" || env.Error.Pointer != "/withdrawalMode" {
		t.Fatalf("expected invalid_input at /withdrawalMode, got %+v", env)
	}

	// CLI rejects combining scenario_net with annualSpending at /annualSpending.
	out, err = c.call(`{"scenario":"retire-net","months":12,"withdrawalMode":"scenario_net","annualSpending":{"currency":"USD","amount":"24000.00"}}`, "--json", "ops", "saved-backtest")
	if err == nil {
		t.Fatalf("expected CLI error for scenario_net + annualSpending, got stdout=%s", out)
	}
	if jerr := json.Unmarshal([]byte(out), &env); jerr != nil {
		t.Fatalf("parse CLI error envelope %q: %v", out, jerr)
	}
	if env.OK || env.Error.Code != "invalid_input" || env.Error.Pointer != "/annualSpending" {
		t.Fatalf("expected invalid_input at /annualSpending, got %+v", env)
	}
}
