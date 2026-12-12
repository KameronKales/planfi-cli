package planning_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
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

func TestAttributeBankPostingCreditCardRefundGuardAndUnsplitLifecycle(t *testing.T) {
	requireSQLite(t)
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "splits.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatal(err)
			}
			for _, move := range []planning.CategoryMove{
				{ID: "fund-groc", Date: "2026-01-01", To: "groceries", Amount: planning.USDFromCents(30000)},
				{ID: "fund-home", Date: "2026-01-01", To: "household", Amount: planning.USDFromCents(20000)},
				{ID: "fund-util", Date: "2026-01-01", To: "utilities", Amount: planning.USDFromCents(20000)},
			} {
				if _, err := h.MoveCategoryFunds(ctx, move); err != nil {
					t.Fatal(err)
				}
			}

			// 1. Credit-card purchase (-$100) + multi-category credit-card refund (+$40: $25 groceries + $15 household).
			cardCSV := "Date,Payee,Ref,Amount\n2026-01-05,Market,card-buy-1,-100.00\n2026-01-08,Market Return,card-ref-1,40.00\n"
			if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
				Destination: "visa",
				BankID:      "card-1",
				AccountID:   "visa-1",
				Statement:   cardCSV,
				CSVMapping: &planning.BankCSVMapping{
					AccountType:     "credit-card",
					Currency:        "USD",
					DateFormat:      "YYYY-MM-DD",
					DateColumn:      "Date",
					PayeeColumn:     "Payee",
					ReferenceColumn: "Ref",
					AmountColumn:    "Amount",
				},
				Allocations: map[string][]planning.PostingAllocation{
					"card-buy-1": {{Category: "groceries", Amount: planning.USDFromCents(10000)}},
					"card-ref-1": {
						{Category: "groceries", Amount: planning.USDFromCents(2500)},
						{Category: "household", Amount: planning.USDFromCents(1500)},
					},
				},
			}); err != nil {
				t.Fatal(err)
			}

			envBefore, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-01-31"})
			if err != nil {
				t.Fatal(err)
			}
			spendingBefore, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
			if err != nil {
				t.Fatal(err)
			}
			var cardRefRev planning.Revision
			for _, p := range spendingBefore.Postings {
				if p.FITID == "card-ref-1" {
					cardRefRev = p.Revision
					if p.Kind != "refund" || len(p.Allocations) != 2 {
						t.Fatalf("expected 2-part card refund, got %+v", p)
					}
				}
			}
			if cardRefRev == "" {
				t.Fatal("missing card-ref-1")
			}

			// Clearing allocations on a credit-card refund MUST fail with /allocations and leave reserve/unassigned untouched.
			if _, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
				Destination: "visa",
				FITID:       "card-ref-1",
				Revision:    cardRefRev,
				Allocations: []planning.PostingAllocation{},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput clearing credit-card refund, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/allocations" {
				t.Fatalf("expected /allocations pointer, got %q (%v)", ptr, ok)
			}
			envAfterCard, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-01-31"})
			if err != nil {
				t.Fatal(err)
			}
			if envAfterCard.CardPaymentReserve != envBefore.CardPaymentReserve || envAfterCard.Unassigned != envBefore.Unassigned {
				t.Fatalf("failed card-refund unsplit mutated envelopes: before=%+v after=%+v", envBefore, envAfterCard)
			}

			// 2. Per-field RFC 6901 pointers for omitted required fields.
			for _, tc := range []struct {
				req  planning.AttributeBankPostingRequest
				want string
			}{
				{planning.AttributeBankPostingRequest{FITID: "x", Revision: "r", Allocations: []planning.PostingAllocation{}}, "/destination"},
				{planning.AttributeBankPostingRequest{Destination: "visa", Revision: "r", Allocations: []planning.PostingAllocation{}}, "/fitId"},
				{planning.AttributeBankPostingRequest{Destination: "visa", FITID: "x", Allocations: []planning.PostingAllocation{}}, "/revision"},
				{planning.AttributeBankPostingRequest{Destination: "visa", FITID: "x", Revision: "r"}, "/allocations"},
			} {
				_, err := h.AttributeBankPosting(ctx, tc.req)
				if !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("want ErrInvalidInput for %s, got %v", tc.want, err)
				}
				if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.want {
					t.Fatalf("want pointer %s, got %q (%v)", tc.want, ptr, ok)
				}
			}

			// 3. Checking statement: matched bill (-$80 utilities), unscheduled debit (-$50), and deposit refund (+$20).
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID: "water", Name: "City Water", Kind: planning.Expense, Frequency: planning.Monthly,
				StartDate: "2026-01-12", Category: "utilities", Amount: planning.USDFromCents(8000),
			}, ""); err != nil {
				t.Fatal(err)
			}
			chkCSV := "Date,Payee,Ref,Amount\n2026-01-12,City Water,chk-bill-1,-80.00\n2026-01-14,Shop,chk-buy-1,-50.00\n2026-01-15,Refund Co,chk-ref-1,20.00\n"
			if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
				Destination: "checking",
				BankID:      "bank-1",
				AccountID:   "chk-1",
				Statement:   chkCSV,
				CSVMapping: &planning.BankCSVMapping{
					AccountType:     "deposit",
					Currency:        "USD",
					DateFormat:      "YYYY-MM-DD",
					DateColumn:      "Date",
					PayeeColumn:     "Payee",
					ReferenceColumn: "Ref",
					AmountColumn:    "Amount",
				},
				Allocations: map[string][]planning.PostingAllocation{
					"chk-bill-1": {
						{Category: "utilities", Amount: planning.USDFromCents(6000)},
						{Category: "household", Amount: planning.USDFromCents(2000)},
					},
					"chk-buy-1": {{Category: "groceries", Amount: planning.USDFromCents(5000)}},
					"chk-ref-1": {{Category: "groceries", Amount: planning.USDFromCents(2000)}},
				},
			}); err != nil {
				t.Fatal(err)
			}

			sp, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
			if err != nil {
				t.Fatal(err)
			}
			revByFIT := map[string]planning.Revision{}
			for _, p := range sp.Postings {
				revByFIT[p.FITID] = p.Revision
			}

			// Unsplit matched bill -> reverts to inherited bill category "utilities" ($80).
			billUnsplit, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
				Destination: "checking", FITID: "chk-bill-1", Revision: revByFIT["chk-bill-1"], Allocations: []planning.PostingAllocation{},
			})
			if err != nil || len(billUnsplit.Allocations) != 1 || billUnsplit.Allocations[0].Category != "utilities" || billUnsplit.Allocations[0].Amount.Cents() != 8000 {
				t.Fatalf("matched bill unsplit did not revert to utilities: %+v %v", billUnsplit, err)
			}

			// Unsplit debit -> reverts to uncategorized.
			buyUnsplit, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
				Destination: "checking", FITID: "chk-buy-1", Revision: revByFIT["chk-buy-1"], Allocations: []planning.PostingAllocation{},
			})
			if err != nil || len(buyUnsplit.Allocations) != 0 || buyUnsplit.Kind != "purchase" {
				t.Fatalf("debit unsplit mismatch: %+v %v", buyUnsplit, err)
			}

			// Unsplit deposit refund -> reverts Kind to "income" and shifts MonthlyBudget Income by +$20.
			mbBefore, err := h.MonthlyBudget(ctx, "2026-01")
			if err != nil {
				t.Fatal(err)
			}
			refUnsplit, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
				Destination: "checking", FITID: "chk-ref-1", Revision: revByFIT["chk-ref-1"], Allocations: []planning.PostingAllocation{},
			})
			if err != nil || refUnsplit.Kind != "income" || len(refUnsplit.Allocations) != 0 {
				t.Fatalf("deposit refund unsplit did not revert to income: %+v %v", refUnsplit, err)
			}
			mbAfter, err := h.MonthlyBudget(ctx, "2026-01")
			if err != nil {
				t.Fatal(err)
			}
			if mbAfter.Income.Cents()-mbBefore.Income.Cents() != 2000 {
				t.Fatalf("expected MonthlyBudget Income +$20.00 after refund unsplit, before=%s after=%s", mbBefore.Income, mbAfter.Income)
			}

			// 4. AttributeBankPosting on a voided manual posting returns ErrNotFound.
			man, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID: "man-void-1", Destination: "checking", Date: "2026-01-16", Payee: "Cafe",
				Amount: planning.USDFromCents(-1200), Category: "groceries",
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{
				ID: "man-void-1", Destination: "checking", Revision: man.Revision,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
				Destination: "checking", FITID: man.FITID, Revision: man.Revision, Allocations: []planning.PostingAllocation{},
			}); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound on voided posting, got %v", err)
			}
		})
	}
}
