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

func TestSavedSpendingPathsAccountsNetScheduleAndFailClosed(t *testing.T) {
	ctx := t.Context()
	c := isolatedCLI(t)
	h, err := planning.Open(ctx, filepath.Join(c.dir, "household.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// 1. Fail closed on unset/zero desiredAnnualSpend when monthlyWithdrawal is omitted.
	zeroPlan := planning.Plan{
		Age: new(65.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 25,
		DesiredAnnualSpend: new(planning.USDFromCents(0)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.0),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(10000000)},
		Cash:   &planning.Cash{InitialValue: planning.USDFromCents(1000000)},
	}
	if _, err := h.CreateScenario(ctx, "zero-spend", zeroPlan); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SimulateSpendingPaths(ctx, planning.SavedSpendingPathsRequest{
		Scenario: "zero-spend", Months: 12, Seed: 7, PathCount: 4,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unset/zero spending, got %v", err)
	}
	zeroUSD := planning.USDFromCents(0)
	if _, err := h.SimulateSpendingPaths(ctx, planning.SavedSpendingPathsRequest{
		Scenario: "zero-spend", Months: 12, MonthlyWithdrawal: &zeroUSD, Seed: 7, PathCount: 4,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for explicit $0.00 monthlyWithdrawal, got %v", err)
	}

	// 2. Scenario with Social Security ($12,000/yr at age 65) and desiredAnnualSpend ($36,000/yr) ->
	// scenario_net monthly withdrawal is ($36,000 - $12,000) / 12 = $2,000.00/mo!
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

	// Run scenario_net with accountIds + expectedRevisions.
	goRes, err := h.SimulateSpendingPaths(ctx, planning.SavedSpendingPathsRequest{
		Scenario:          "retire-net",
		AccountIDs:        []string{"broker-1"},
		ExpectedRevisions: map[string]planning.Revision{"broker-1": planning.RevisionFromInt64(acct.Revision)},
		Months:            12,
		WithdrawalMode:    "scenario_net",
		Seed:              42,
		PathCount:         6,
	})
	if err != nil {
		t.Fatalf("SimulateSpendingPaths scenario_net: %v", err)
	}
	// Starting balance = $150,000 brokerage + $5,000 scenario cash = $155,000.00.
	if goRes.StartingBalance.Cents() != 15500000 ||
		goRes.WithdrawalMode != "scenario_net" ||
		goRes.MonthlyWithdrawal.Cents() != 200000 ||
		len(goRes.Withdrawals) != 12 ||
		goRes.Withdrawals[0].Cents() != 200000 ||
		len(goRes.Sources) != 1 ||
		goRes.SourceVersion == nil ||
		goRes.HistorySource == "" {
		t.Fatalf("unexpected scenario_net result: %+v", goRes)
	}

	// Saved-quote sensitivity: scenario with quoted holding updates StartingBalance and QuoteCount when quote changes.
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
	q150Res, err := h.SimulateSpendingPaths(ctx, planning.SavedSpendingPathsRequest{
		Scenario: "retire-quoted", Months: 12, WithdrawalMode: "scenario_net", Seed: 42, PathCount: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if q150Res.QuoteCount != 1 || q150Res.StartingBalance.Cents() != 15500000 {
		t.Fatalf("expected quoteCount=1 and startingBalance=$155,000.00 at $150/sh, got %+v", q150Res)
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
	q160Res, err := h.SimulateSpendingPaths(ctx, planning.SavedSpendingPathsRequest{
		Scenario: "retire-quoted", Months: 12, WithdrawalMode: "scenario_net", Seed: 42, PathCount: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if q160Res.QuoteCount != 1 || q160Res.StartingBalance.Cents() != 16500000 {
		t.Fatalf("expected quoteCount=1 and startingBalance=$165,000.00 at $160/sh, got %+v", q160Res)
	}

	// CLI JSON parity with Go result.
	cliRaw := operationResult(t, c, `{
		"scenario":"retire-net",
		"accountIds":["broker-1"],
		"expectedRevisions":{"broker-1":1},
		"months":12,
		"withdrawalMode":"scenario_net",
		"seed":42,
		"pathCount":6
	}`, "ops", "saved-spending-paths")
	var cliRes planning.SavedSpendingPathsResult
	if err := json.Unmarshal(cliRaw, &cliRes); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliRes, goRes) {
		t.Fatalf("CLI/Go mismatch:\ngot=%+v\nwant=%+v", cliRes, goRes)
	}

	// Passing back matching expectedSourceVersion succeeds; stale revision fails with ErrConflict.
	if _, err := h.SimulateSpendingPaths(ctx, planning.SavedSpendingPathsRequest{
		Scenario:              "retire-net",
		AccountIDs:            []string{"broker-1"},
		ExpectedSourceVersion: goRes.SourceVersion,
		Months:                12,
		WithdrawalMode:        "scenario_net",
		Seed:                  42,
		PathCount:             6,
	}); err != nil {
		t.Fatalf("matching expectedSourceVersion failed: %v", err)
	}

	// Update linked Budget cash ($20,000) -> StartingBalance changes from $155,000 to $170,000,
	// and previous expectedSourceVersion fails with ErrConflict.
	if _, err := h.SetOpeningCash(ctx, "2026-01-31", planning.USDFromCents(2000000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
		Scenario: "retire-net", Revision: created.Revision, Action: planning.LinkBudgetCash, Month: "2026-01",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SimulateSpendingPaths(ctx, planning.SavedSpendingPathsRequest{
		Scenario:              "retire-net",
		AccountIDs:            []string{"broker-1"},
		ExpectedSourceVersion: goRes.SourceVersion,
		Months:                12,
		WithdrawalMode:        "scenario_net",
		Seed:                  42,
		PathCount:             6,
	}); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict for stale expectedSourceVersion, got %v", err)
	}
	updatedRes, err := h.SimulateSpendingPaths(ctx, planning.SavedSpendingPathsRequest{
		Scenario:       "retire-net",
		AccountIDs:     []string{"broker-1"},
		Months:         12,
		WithdrawalMode: "scenario_net",
		Seed:           42,
		PathCount:      6,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updatedRes.StartingBalance.Cents() != 17000000 || updatedRes.CashSource != "budget:2026-01" {
		t.Fatalf("expected updated balance $170,000.00 (budget:2026-01), got %+v", updatedRes)
	}

	// Reject combining withdrawalMode="scenario_net" with monthlyWithdrawal.
	w1000 := planning.USDFromCents(100000)
	if _, err := h.SimulateSpendingPaths(ctx, planning.SavedSpendingPathsRequest{
		Scenario: "retire-net", Months: 12, WithdrawalMode: "scenario_net", MonthlyWithdrawal: &w1000, Seed: 42, PathCount: 4,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for scenario_net + monthlyWithdrawal, got %v", err)
	}

	// Reject scenario_net when all projected months have $0.00 net retirement withdrawals.
	if _, err := h.SimulateSpendingPaths(ctx, planning.SavedSpendingPathsRequest{
		Scenario: "zero-spend", Months: 12, WithdrawalMode: "scenario_net", Seed: 42, PathCount: 4,
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for all-zero scenario_net, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/withdrawalMode" {
		t.Fatalf("expected /withdrawalMode pointer, got %q (ok=%v)", ptr, ok)
	}

	// CLI rejects explicit empty withdrawalMode "" with invalid_input at /withdrawalMode
	// (verifying cli/ops_scenarios.go invokes SavedSpendingPathsRequest.UnmarshalJSON).
	out, err := c.call(`{"scenario":"retire-net","months":12,"withdrawalMode":"","seed":42,"pathCount":4}`, "--json", "ops", "saved-spending-paths")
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

	// Dynamic spendingPolicy parity between Go API and CLI JSON on saved-spending-paths
	// (including guardrails with accountIds + scenario_net and smile auto-resolving startAge).
	dynPolicy := &planning.SpendingPolicy{
		Kind:            planning.SpendingPolicyGuardrails,
		AnnualInflation: new(0.03),
	}
	goDyn, err := h.SimulateSpendingPaths(ctx, planning.SavedSpendingPathsRequest{
		Scenario:       "retire-net",
		AccountIDs:     []string{"broker-1"},
		Months:         24,
		WithdrawalMode: "scenario_net",
		Seed:           42,
		PathCount:      4,
		SpendingPolicy: dynPolicy,
	})
	if err != nil {
		t.Fatalf("Go saved-spending-paths with guardrails failed: %v", err)
	}
	cliDynRaw := c.must(`{"scenario":"retire-net","accountIds":["broker-1"],"months":24,"withdrawalMode":"scenario_net","seed":42,"pathCount":4,"spendingPolicy":{"kind":"guardrails","annualInflation":0.03}}`, "--json", "ops", "saved-spending-paths")
	var cliDynEnv struct {
		OK     bool                              `json:"ok"`
		Result planning.SavedSpendingPathsResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(cliDynRaw), &cliDynEnv); err != nil || !cliDynEnv.OK {
		t.Fatalf("parse dynamic CLI result: %v (%s)", err, cliDynRaw)
	}
	if !reflect.DeepEqual(cliDynEnv.Result, goDyn) {
		t.Fatalf("dynamic CLI/Go mismatch:\ngot=%+v\nwant=%+v", cliDynEnv.Result, goDyn)
	}
	if len(goDyn.Simulation.Assessment.Outcomes) != 4 || goDyn.Simulation.Assessment.Outcomes[0].TotalSpendingDelivered == nil {
		t.Fatalf("expected dynamic outcome metrics on saved-spending-paths: %+v", goDyn.Simulation.Assessment)
	}
}
