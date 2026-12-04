package planning_test

import (
	"errors"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestManualPostingAndBillOverrideFlows(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: "fund-groc", Date: "2026-01-01", To: "groceries", Amount: planning.USDFromCents(20000)}); err != nil {
		t.Fatal(err)
	}

	// 1. Save a manual $42.15 grocery purchase, check cash and envelope, then void it.
	saved, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "cash-groc-1",
		Destination: "checking",
		Date:        "2026-01-08",
		Payee:       "Farmers Market",
		Amount:      planning.USDFromCents(-4215),
		Category:    "groceries",
	})
	if err != nil || saved.Revision == "" {
		t.Fatalf("save manual posting failed: %+v %v", saved, err)
	}
	envAfter, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-01-31"})
	if err != nil || envAfter.Cash.Cents() != 95785 {
		t.Fatalf("expected cash $957.85 after manual debit, got %+v %v", envAfter.Cash, err)
	}
	if _, err := h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{ID: "cash-groc-1", Destination: "checking", Revision: "stale"}); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected revision conflict on stale void, got %v", err)
	}
	if _, err := h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{ID: "cash-groc-1", Destination: "checking", Revision: saved.Revision}); err != nil {
		t.Fatalf("void manual posting failed: %v", err)
	}
	envRestored, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-01-31"})
	if err != nil || envRestored.Cash.Cents() != 100000 {
		t.Fatalf("expected cash restored to $1,000.00 after void, got %+v %v", envRestored.Cash, err)
	}

	// 2. Recurring $140/mo bill overridden to $185 for 2026-01 only; 2026-02 stays $140.
	billRev, err := h.SaveEntry(ctx, planning.Entry{
		ID: "electric", Name: "Electric", Kind: planning.Expense, Frequency: planning.Monthly,
		StartDate: "2026-01-15", Category: "utilities", Amount: planning.USDFromCents(14000),
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	overrideAmt := planning.USDFromCents(18500)
	if _, err := h.SetBillOverride(ctx, planning.BillOverrideRequest{ID: "electric", Month: "2026-01", Amount: &overrideAmt, Revision: billRev}); err != nil {
		t.Fatalf("set bill override failed: %v", err)
	}
	jan, err := h.MonthlyBudget(ctx, "2026-01")
	if err != nil {
		t.Fatal(err)
	}
	feb, err := h.MonthlyBudget(ctx, "2026-02")
	if err != nil {
		t.Fatal(err)
	}
	if jan.Expenses.Cents() != 18500 || feb.Expenses.Cents() != 14000 {
		t.Fatalf("expected Jan $185.00 and Feb $140.00, got Jan=%s Feb=%s", jan.Expenses, feb.Expenses)
	}
}
