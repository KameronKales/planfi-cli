package planning_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestSavedSpendingPathsTracksLinkedBudgetCashAndSeedDeterminism(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	plan := planning.Plan{
		Age: new(65.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 25,
		DesiredAnnualSpend: new(planning.USDFromCents(2400000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.02),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(10000000)},
		Cash:   &planning.Cash{InitialValue: planning.USDFromCents(500000)},
	}
	created, err := h.CreateScenario(ctx, "retire", plan)
	if err != nil {
		t.Fatal(err)
	}
	req := planning.SavedSpendingPathsRequest{
		Scenario:  "retire",
		Months:    24,
		Seed:      42,
		PathCount: 8,
	}
	first, err := h.SimulateSpendingPaths(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.SimulateSpendingPaths(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if first.StartingBalance.Cents() != 10500000 || first.MonthlyWithdrawal.Cents() != 200000 {
		t.Fatalf("unexpected resolved inputs: %+v", first)
	}
	b1, _ := json.Marshal(first)
	b2, _ := json.Marshal(second)
	if !bytes.Equal(b1, b2) {
		t.Fatalf("expected byte-identical seeded replay")
	}

	// Link Budget cash ($1,200) and confirm StartingBalance updates from $105,000 to $101,200.
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(120000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
		Scenario: "retire", Revision: created.Revision, Action: planning.LinkBudgetCash, Month: "2026-01",
	}); err != nil {
		t.Fatal(err)
	}
	linked, err := h.SimulateSpendingPaths(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if linked.StartingBalance.Cents() != 10120000 || linked.CashSource != "budget:2026-01" {
		t.Fatalf("expected linked cash $101,200.00 (budget:2026-01), got %+v", linked)
	}
}
