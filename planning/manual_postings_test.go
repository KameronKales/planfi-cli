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

	// 2. Invalid category returns /category pointer; revising a voided posting returns ErrNotFound.
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID: "bad-cat", Destination: "checking", Date: "2026-01-08", Payee: "Shop",
		Amount: planning.USDFromCents(-1000), Category: "Bad Category!",
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid category, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/category" {
		t.Fatalf("expected /category pointer, got %q (%v)", ptr, ok)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID: "cash-groc-1", Destination: "checking", Date: "2026-01-08", Payee: "Resurrect",
		Amount: planning.USDFromCents(-1000), Revision: saved.Revision,
	}); err == nil {
		t.Fatalf("expected error attempting to resurrect voided posting")
	}

	// 3. Recurring $140/mo bill overridden to $185 for 2026-01 only; stale revision on no-op rejected.
	billRev, err := h.SaveEntry(ctx, planning.Entry{
		ID: "electric", Name: "Electric", Kind: planning.Expense, Frequency: planning.Monthly,
		StartDate: "2026-01-15", Category: "utilities", Amount: planning.USDFromCents(14000),
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetBillOverride(ctx, planning.BillOverrideRequest{ID: "electric", Month: "2026-01", Clear: true, Revision: "stale"}); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict on stale no-op clear, got %v", err)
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

	// 4. Split manual posting create, re-split via AttributeBankPosting, and void restoring cash & envelopes.
	if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: "fund-home", Date: "2026-01-01", To: "household", Amount: planning.USDFromCents(10000)}); err != nil {
		t.Fatal(err)
	}
	manSplit, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "man-split-1",
		Destination: "checking",
		Date:        "2026-01-20",
		Payee:       "Supercenter",
		Amount:      planning.USDFromCents(-7500),
		Allocations: []planning.PostingAllocation{
			{Category: "groceries", Amount: planning.USDFromCents(5000)},
			{Category: "household", Amount: planning.USDFromCents(2500)},
		},
	})
	if err != nil || len(manSplit.Allocations) != 2 {
		t.Fatalf("save split manual posting failed: %+v %v", manSplit, err)
	}
	reSplit, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
		Destination: "checking",
		FITID:       manSplit.FITID,
		Revision:    manSplit.Revision,
		Allocations: []planning.PostingAllocation{
			{Category: "groceries", Amount: planning.USDFromCents(4000)},
			{Category: "household", Amount: planning.USDFromCents(3500)},
		},
	})
	if err != nil || reSplit.Allocations[0].Amount.Cents() != 4000 {
		t.Fatalf("re-split manual posting failed: %+v %v", reSplit, err)
	}
	if _, err := h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{
		ID:          "man-split-1",
		Destination: "checking",
		Revision:    reSplit.Revision,
	}); err != nil {
		t.Fatalf("void split manual posting failed: %v", err)
	}
	envFinal, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-01-31"})
	if err != nil {
		t.Fatal(err)
	}
	for _, cat := range envFinal.Categories {
		if cat.Category == "groceries" && cat.Balance.Cents() != 20000 {
			t.Fatalf("expected groceries restored to $200.00 after void, got %s", cat.Balance)
		}
		if cat.Category == "household" && cat.Balance.Cents() != 10000 {
			t.Fatalf("expected household restored to $100.00 after void, got %s", cat.Balance)
		}
	}
}
