package planning_test

import (
	"errors"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestSplitBankPostingAcrossCategoriesAndEnvelopes(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(50000), ""); err != nil {
		t.Fatal(err)
	}
	for _, move := range []planning.CategoryMove{
		{ID: "fund-groc", Date: "2026-01-01", To: "groceries", Amount: planning.USDFromCents(20000)},
		{ID: "fund-home", Date: "2026-01-01", To: "household", Amount: planning.USDFromCents(15000)},
	} {
		if _, err := h.MoveCategoryFunds(ctx, move); err != nil {
			t.Fatal(err)
		}
	}

	csv := "Date,Payee,Ref,Amount\n2026-01-10,Superstore,fit-split-1,-140.00\n"
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "checking",
		BankID:      "bank-1",
		AccountID:   "acct-1",
		Statement:   csv,
		CSVMapping: &planning.BankCSVMapping{
			AccountType:     "deposit",
			Currency:        "USD",
			DateFormat:      "YYYY-MM-DD",
			DateColumn:      "Date",
			PayeeColumn:     "Payee",
			ReferenceColumn: "Ref",
			AmountColumn:    "Amount",
		},
	}); err != nil {
		t.Fatal(err)
	}
	before, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
	if err != nil || len(before.Postings) != 1 {
		t.Fatalf("expected 1 posting before split: %+v %v", before, err)
	}
	rev := before.Postings[0].Revision

	// Off-by-one-cent split must fail with invalid_input + /allocations pointer.
	if _, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
		Destination: "checking",
		FITID:       "fit-split-1",
		Revision:    rev,
		Allocations: []planning.PostingAllocation{
			{Category: "groceries", Amount: planning.USDFromCents(9000)},
			{Category: "household", Amount: planning.USDFromCents(4999)},
		},
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for off-by-1-cent split, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/allocations" {
		t.Fatalf("expected /allocations pointer, got %q (%v)", ptr, ok)
	}

	// Exact $90.00 + $50.00 = $140.00 split succeeds.
	split, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
		Destination: "checking",
		FITID:       "fit-split-1",
		Revision:    rev,
		Allocations: []planning.PostingAllocation{
			{Category: "groceries", Amount: planning.USDFromCents(9000)},
			{Category: "household", Amount: planning.USDFromCents(5000)},
		},
	})
	if err != nil || len(split.Allocations) != 2 {
		t.Fatalf("split attribution failed: %+v %v", split, err)
	}

	// Verify category-spending, category-envelopes, and unchanged cash ($500 - $140 = $360).
	spending, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
	if err != nil || spending.Net.Cents() != 14000 || len(spending.Categories) != 2 {
		t.Fatalf("unexpected category spending: %+v %v", spending, err)
	}
	env, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-01-31"})
	if err != nil {
		t.Fatal(err)
	}
	if env.Cash.Cents() != 36000 {
		t.Fatalf("expected unchanged checking cash $360.00, got %+v", env.Cash)
	}
	envByCat := map[string]int64{}
	for _, c := range env.Categories {
		envByCat[c.Category] = c.Balance.Cents()
	}
	if envByCat["groceries"] != 11000 || envByCat["household"] != 10000 {
		t.Fatalf("expected groceries $110.00 and household $100.00, got %+v", envByCat)
	}
}
