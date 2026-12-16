package planning_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/planning"
)

func openTestEnvelopeFundingHousehold(t *testing.T, sqlite bool) *planning.Household {
	t.Helper()
	if !sqlite {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	}
	requireSQLite(t)
	db := filepath.Join(t.TempDir(), "envelope-funding.sqlite")
	h, err := planning.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func importCardCharge(t *testing.T, h *planning.Household, destination, fitid, date, payee string, cents int64, category string) {
	t.Helper()
	ofxDate := strings.ReplaceAll(date, "-", "")
	amt := planning.USDFromCents(-cents)
	ofx := fmt.Sprintf(
		"<OFX><CREDITCARDMSGSRSV1><CCSTMTTRNRS><CCSTMTRS><CURDEF>USD</CURDEF><CCACCTFROM><ACCTID>%s</ACCTID></CCACCTFROM><BANKTRANLIST>"+
			"<STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>%s</DTPOSTED><TRNAMT>-%s</TRNAMT><FITID>%s</FITID><NAME>%s</NAME></STMTTRN>"+
			"</BANKTRANLIST></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>",
		destination, ofxDate, amt.String(), fitid, payee,
	)
	if _, err := h.ImportBankStatement(t.Context(), planning.BankStatementRequest{
		BankID:      "issuer",
		AccountID:   destination,
		Destination: destination,
		Statement:   ofx,
		Allocations: map[string][]planning.PostingAllocation{
			fitid: {{Category: category, Amount: amt}},
		},
	}); err != nil {
		t.Fatalf("import card charge %s: %v", fitid, err)
	}
}

func saveTarget(t *testing.T, h *planning.Household, month, category string, cents int64) planning.Revision {
	t.Helper()
	amt := planning.USDFromCents(cents)
	rep, err := h.SaveCategorySpendingTarget(t.Context(), planning.SaveCategorySpendingTargetRequest{
		Month:    month,
		Category: category,
		Target:   &amt,
	})
	if err != nil {
		t.Fatalf("save target %s/%s: %v", month, category, err)
	}
	return rep.Revision
}

func assertInputErrorAt(t *testing.T, err error, wantSentinel error, wantPointer string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %v at %q, got nil", wantSentinel, wantPointer)
	}
	if !errors.Is(err, wantSentinel) {
		t.Fatalf("expected errors.Is(..., %v), got %v", wantSentinel, err)
	}
	if wantSentinel == planning.ErrRevisionConflict && errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("ErrRevisionConflict must not also wrap ErrInvalidInput: %v", err)
	}
	if wantPointer != "" {
		got, ok := planning.InputPointer(err)
		if !ok || got != wantPointer {
			t.Fatalf("expected pointer %q, got %q (ok=%v, err=%v)", wantPointer, got, ok, err)
		}
	}
}

func TestEnvelopeFundingFullAndSequentialEquivalence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		sqlite bool
	}{
		{name: "memory", sqlite: false},
		{name: "sqlite", sqlite: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			usd := planning.USDFromCents

			h := openTestEnvelopeFundingHousehold(t, tc.sqlite)
			seq := openTestEnvelopeFundingHousehold(t, false)

			for _, hh := range []*planning.Household{h, seq} {
				if _, err := hh.SetOpeningCash(ctx, "2026-04-01", usd(200000), ""); err != nil {
					t.Fatal(err)
				}
			}
			targets := []struct {
				cat   string
				cents int64
			}{
				{"rent", 100000},
				{"groceries", 42550},
				{"utilities", 14975},
				{"dining", 12025},
				{"transit", 8000},
			}
			for _, tg := range targets {
				saveTarget(t, h, "2026-04", tg.cat, tg.cents)
			}

			// Preview must not modify the household.
			preview, err := h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{
				Date:       "2026-04-01",
				Priorities: []string{"rent", "groceries"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if preview.Date != "2026-04-01" || preview.Month != "2026-04" || preview.ShortfallPolicy != "priority" {
				t.Fatalf("unexpected preview header: %+v", preview)
			}
			if preview.AvailableBefore.Cents() != 200000 || preview.AvailableAfter.Cents() != 22450 {
				t.Fatalf("unexpected available before/after: %+v", preview)
			}
			if preview.TotalTarget.Cents() != 177550 || preview.TotalRequired.Cents() != 177550 || preview.TotalProposed.Cents() != 177550 || preview.TotalShortfall.Cents() != 0 {
				t.Fatalf("unexpected totals: %+v", preview)
			}
			// Effective order: priorities first ("rent", "groceries"), then alphabetical ("dining", "transit", "utilities").
			wantOrder := []string{"rent", "groceries", "dining", "transit", "utilities"}
			if len(preview.Items) != len(wantOrder) {
				t.Fatalf("got %d items, want %d", len(preview.Items), len(wantOrder))
			}
			for i, wantCat := range wantOrder {
				it := preview.Items[i]
				if it.Category != wantCat || it.Status != "funded" || it.Shortfall.Cents() != 0 {
					t.Fatalf("item[%d] = %+v, want category %q funded", i, it, wantCat)
				}
			}
			// Confirm preview made zero DB writes.
			beforeEnv, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-04-01"})
			if err != nil {
				t.Fatal(err)
			}
			if len(beforeEnv.Moves) != 0 || beforeEnv.AvailableToAssign.Cents() != 200000 {
				t.Fatalf("preview mutated household: %+v", beforeEnv)
			}

			// Apply with preview's targetRevisions.
			applied, err := h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{
				Date:              "2026-04-01",
				Priorities:        []string{"rent", "groceries"},
				ExpectedRevisions: preview.TargetRevisions,
			})
			if err != nil {
				t.Fatal(err)
			}
			if applied.BatchID != "fund-2026-04-01" || applied.TotalApplied.Cents() != 177550 || len(applied.Moves) != 5 {
				t.Fatalf("unexpected apply result: %+v", applied)
			}

			// Post the exact same 5 moves sequentially on an independent household.
			for _, mv := range applied.Moves {
				if _, err := seq.MoveCategoryFunds(ctx, mv); err != nil {
					t.Fatalf("sequential move %+v: %v", mv, err)
				}
			}
			seqEnv, err := seq.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-04-01"})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(applied.Envelopes.Categories, seqEnv.Categories) {
				t.Fatalf("categories mismatch:\napply=%+v\nseq  =%+v", applied.Envelopes.Categories, seqEnv.Categories)
			}
			if applied.Envelopes.Unassigned != seqEnv.Unassigned ||
				applied.Envelopes.AvailableToAssign != seqEnv.AvailableToAssign ||
				applied.Envelopes.CardPaymentReserve != seqEnv.CardPaymentReserve {
				t.Fatalf("envelope summary mismatch:\napply=%+v\nseq  =%+v", applied.Envelopes, seqEnv)
			}
		})
	}
}

func TestEnvelopeFundingPartialAndBiweeklyTopUp(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	h := openTestEnvelopeFundingHousehold(t, false)

	if _, err := h.SetOpeningCash(ctx, "2026-04-01", usd(55000), ""); err != nil {
		t.Fatal(err)
	}
	saveTarget(t, h, "2026-04", "groceries", 40000)
	saveTarget(t, h, "2026-04", "utilities", 20000)
	saveTarget(t, h, "2026-04", "dining", 10000)

	priorities := []string{"groceries", "utilities", "dining"}
	res1, err := h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{
		Date:       "2026-04-01",
		Priorities: priorities,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res1.AvailableAfter.Cents() != 0 || res1.TotalApplied.Cents() != 55000 || res1.TotalShortfall.Cents() != 15000 {
		t.Fatalf("unexpected step 1 totals: %+v", res1)
	}
	if res1.Items[0].Status != "funded" || res1.Items[0].Proposed.Cents() != 40000 {
		t.Fatalf("groceries item = %+v", res1.Items[0])
	}
	if res1.Items[1].Status != "partial" || res1.Items[1].Proposed.Cents() != 15000 || res1.Items[1].Shortfall.Cents() != 5000 {
		t.Fatalf("utilities item = %+v", res1.Items[1])
	}
	if res1.Items[2].Status != "unfunded" || res1.Items[2].Proposed.Cents() != 0 || res1.Items[2].Shortfall.Cents() != 10000 {
		t.Fatalf("dining item = %+v", res1.Items[2])
	}

	// Post $120.00 grocery expense on 2026-04-05 and $500.00 paycheck deposit on 2026-04-15.
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "groc-apr5",
		Destination: "checking",
		Date:        "2026-04-05",
		Payee:       "Corner Market",
		Amount:      usd(-12000),
		Category:    "groceries",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "pay-apr15",
		Destination: "checking",
		Date:        "2026-04-15",
		Payee:       "Employer Payroll",
		Amount:      usd(50000),
	}); err != nil {
		t.Fatal(err)
	}

	// Re-run on 2026-04-15: groceries balance is $280.00, monthNetOutflows is $120.00,
	// so fundedForMonth == $400.00 -> required == $0.00 ("already_funded", NOT double-funded).
	res2, err := h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{
		Date:       "2026-04-15",
		Priorities: priorities,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Items[0].Category != "groceries" || res2.Items[0].CurrentBalance.Cents() != 28000 || res2.Items[0].FundedForMonth.Cents() != 40000 || res2.Items[0].Required.Cents() != 0 || res2.Items[0].Status != "already_funded" {
		t.Fatalf("groceries should not double-fund: %+v", res2.Items[0])
	}
	if res2.Items[1].Category != "utilities" || res2.Items[1].Proposed.Cents() != 5000 || res2.Items[1].Status != "funded" {
		t.Fatalf("utilities item = %+v", res2.Items[1])
	}
	if res2.Items[2].Category != "dining" || res2.Items[2].Proposed.Cents() != 10000 || res2.Items[2].Status != "funded" {
		t.Fatalf("dining item = %+v", res2.Items[2])
	}
	if res2.TotalApplied.Cents() != 15000 || len(res2.Moves) != 2 || res2.AvailableAfter.Cents() != 35000 {
		t.Fatalf("unexpected step 2 totals: %+v", res2)
	}
}

func TestEnvelopeFundingFailClosedPolicy(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	h := openTestEnvelopeFundingHousehold(t, false)

	if _, err := h.SetOpeningCash(ctx, "2026-04-01", usd(30000), ""); err != nil {
		t.Fatal(err)
	}
	saveTarget(t, h, "2026-04", "groceries", 40000)

	// Preview with shortfallPolicy: "fail" succeeds and reports shortfall.
	prev, err := h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{
		Date:            "2026-04-01",
		ShortfallPolicy: "fail",
	})
	if err != nil {
		t.Fatal(err)
	}
	if prev.ShortfallPolicy != "fail" || prev.TotalProposed.Cents() != 30000 || prev.TotalShortfall.Cents() != 10000 {
		t.Fatalf("unexpected fail-policy preview: %+v", prev)
	}

	// Apply with shortfallPolicy: "fail" fails closed with ErrInvalidInput at /shortfallPolicy.
	_, err = h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{
		Date:            "2026-04-01",
		ShortfallPolicy: "fail",
	})
	assertInputErrorAt(t, err, planning.ErrInvalidInput, "/shortfallPolicy")

	env, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(env.Moves) != 0 || env.AvailableToAssign.Cents() != 30000 {
		t.Fatalf("fail-closed apply persisted moves: %+v", env)
	}
}

func TestEnvelopeFundingCardPaymentReserveAndBackdatedLimit(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents

	t.Run("cardPaymentReserve", func(t *testing.T) {
		h := openTestEnvelopeFundingHousehold(t, false)
		if _, err := h.SetOpeningCash(ctx, "2026-04-01", usd(100000), ""); err != nil {
			t.Fatal(err)
		}
		// Unpaid posted credit-card charge of $300.00 in an unrelated category ("travel")
		// creates a $300.00 cardPaymentReserve and leaves $700.00 availableToAssign.
		importCardCharge(t, h, "visa", "cc-travel-1", "2026-04-01", "Airline", -30000, "travel")
		saveTarget(t, h, "2026-04", "groceries", 50000)
		saveTarget(t, h, "2026-04", "utilities", 40000)

		res, err := h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{
			Date:       "2026-04-01",
			Priorities: []string{"groceries", "utilities"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.CardPaymentReserve.Cents() != 30000 || res.AvailableBefore.Cents() != 70000 {
			t.Fatalf("unexpected reserve/before: %+v", res)
		}
		if res.TotalApplied.Cents() != 70000 || res.TotalShortfall.Cents() != 20000 {
			t.Fatalf("allocated more than availableToAssign: %+v", res)
		}
		if res.Envelopes.CardPaymentReserve.Cents() != 30000 || res.Envelopes.AvailableToAssign.Cents() < 0 {
			t.Fatalf("cardPaymentReserve violated: %+v", res.Envelopes)
		}
	})

	t.Run("backdatedLaterAssignmentLimit", func(t *testing.T) {
		h := openTestEnvelopeFundingHousehold(t, false)
		if _, err := h.SetOpeningCash(ctx, "2026-04-01", usd(100000), ""); err != nil {
			t.Fatal(err)
		}
		// Existing later move on 2026-04-20 commits $600.00.
		if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{
			ID:     "later-rent",
			Date:   "2026-04-20",
			To:     "rent",
			Amount: usd(60000),
		}); err != nil {
			t.Fatal(err)
		}
		saveTarget(t, h, "2026-04", "groceries", 50000)
		saveTarget(t, h, "2026-04", "utilities", 30000)

		res, err := h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{
			Date:       "2026-04-01",
			Priorities: []string{"groceries", "utilities"},
		})
		if err != nil {
			t.Fatal(err)
		}
		// At most $400.00 can be committed on 2026-04-01 without breaking the $600.00 move on 2026-04-20.
		if res.TotalApplied.Cents() != 40000 || res.TotalShortfall.Cents() != 40000 {
			t.Fatalf("backdated funding exceeded laterAssignmentLimit: %+v", res)
		}
		laterEnv, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-04-20"})
		if err != nil {
			t.Fatal(err)
		}
		if laterEnv.Unassigned.Cents() < 0 || laterEnv.AvailableToAssign.Cents() < 0 {
			t.Fatalf("later date over-committed: %+v", laterEnv)
		}
	})
}

func TestEnvelopeFundingCarryoverDeficitAndZeroTarget(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	h := openTestEnvelopeFundingHousehold(t, false)

	if _, err := h.SetOpeningCash(ctx, "2026-03-01", usd(200000), ""); err != nil {
		t.Fatal(err)
	}
	// March carryover: groceries +$75.00, dining +$500.00.
	if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: "mar-groc", Date: "2026-03-01", To: "groceries", Amount: usd(7500)}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: "mar-din", Date: "2026-03-01", To: "dining", Amount: usd(50000)}); err != nil {
		t.Fatal(err)
	}
	// March deficits: utilities -$65.00, misc -$50.00.
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID: "mar-util", Destination: "checking", Date: "2026-03-15", Payee: "Electric", Amount: usd(-6500), Category: "utilities",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID: "mar-misc", Destination: "checking", Date: "2026-03-20", Payee: "Hardware", Amount: usd(-5000), Category: "misc",
	}); err != nil {
		t.Fatal(err)
	}

	saveTarget(t, h, "2026-04", "groceries", 40000)
	saveTarget(t, h, "2026-04", "utilities", 40000)
	saveTarget(t, h, "2026-04", "misc", 0)
	saveTarget(t, h, "2026-04", "dining", 40000)

	prev, err := h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{
		Date:       "2026-04-01",
		Priorities: []string{"groceries", "utilities", "misc", "dining"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// groceries: $400 - $75 = $325
	if prev.Items[0].Required.Cents() != 32500 || prev.Items[0].Status != "funded" {
		t.Fatalf("groceries = %+v", prev.Items[0])
	}
	// utilities: $400 - (-$65) = $465
	if prev.Items[1].Required.Cents() != 46500 || prev.Items[1].Status != "funded" {
		t.Fatalf("utilities = %+v", prev.Items[1])
	}
	// misc: $0 - (-$50) = $50
	if prev.Items[2].Required.Cents() != 5000 || prev.Items[2].Status != "funded" {
		t.Fatalf("misc = %+v", prev.Items[2])
	}
	// dining: $500 carryover >= $400 target -> $0 required ("already_funded", no clawback)
	if prev.Items[3].Required.Cents() != 0 || prev.Items[3].Proposed.Cents() != 0 || prev.Items[3].Status != "already_funded" {
		t.Fatalf("dining = %+v", prev.Items[3])
	}

	applied, err := h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{
		Date:       "2026-04-01",
		Priorities: []string{"groceries", "utilities", "misc", "dining"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if applied.TotalApplied.Cents() != 32500+46500+5000 || len(applied.Moves) != 3 {
		t.Fatalf("unexpected applied totals: %+v", applied)
	}
	if applied.AvailableAfter != applied.Envelopes.AvailableToAssign {
		t.Fatalf("predicted availableAfter %s != post-apply availableToAssign %s", applied.AvailableAfter, applied.Envelopes.AvailableToAssign)
	}
}

func TestEnvelopeFundingIdempotencyBatchConflictAndLongIDs(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	h := openTestEnvelopeFundingHousehold(t, false)

	if _, err := h.SetOpeningCash(ctx, "2026-04-01", usd(100000), ""); err != nil {
		t.Fatal(err)
	}
	longCat := "very-long-household-category-name-exceeding-thirty-five-chars"
	longBatch := "very-long-monthly-funding-batch-identifier-for-april-2026"
	saveTarget(t, h, "2026-04", longCat, 25000)

	// Long batchId + long category (> 64 chars) produces a valid envelope move ID.
	res1, err := h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{
		Date:    "2026-04-01",
		BatchID: longBatch,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res1.Moves) != 1 || !budget.ValidEnvelopeID(res1.Moves[0].ID) || len(res1.Moves[0].ID) > 64 {
		t.Fatalf("invalid move ID %q (len=%d)", res1.Moves[0].ID, len(res1.Moves[0].ID))
	}

	// Re-running immediately after full funding (same or new batchId) is a no-op.
	for _, bid := range []string{longBatch, "second-batch"} {
		noop, err := h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{
			Date:    "2026-04-01",
			BatchID: bid,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(noop.Moves) != 0 || noop.TotalApplied.Cents() != 0 {
			t.Fatalf("expected no-op for batchId %q, got %+v", bid, noop)
		}
		// Ensure moves marshals as [] rather than null.
		raw, err := json.Marshal(noop)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"moves":[]`) {
			t.Fatalf("expected non-null empty moves array, got %s", string(raw))
		}
	}

	// Batch ID conflict: reuse an explicit batchId whose deterministic move ID already exists with different date/amount.
	saveTarget(t, h, "2026-04", "utilities", 30000)
	if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{
		ID:     "fixed-batch-utilities",
		Date:   "2026-04-01",
		To:     "utilities",
		Amount: usd(10000),
	}); err != nil {
		t.Fatal(err)
	}
	_, err = h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{
		Date:    "2026-04-02",
		BatchID: "fixed-batch",
	})
	if !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict on colliding batchId, got %v", err)
	}
}

func TestEnvelopeFundingExpectedRevisions(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	h := openTestEnvelopeFundingHousehold(t, false)

	if _, err := h.SetOpeningCash(ctx, "2026-04-01", usd(100000), ""); err != nil {
		t.Fatal(err)
	}
	rev := saveTarget(t, h, "2026-04", "groceries", 40000)

	prev, err := h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if prev.TargetRevisions["groceries"] != rev {
		t.Fatalf("expected revision %q, got %q", rev, prev.TargetRevisions["groceries"])
	}

	// Edit the target after preview.
	updated := usd(45000)
	if _, err := h.SaveCategorySpendingTarget(ctx, planning.SaveCategorySpendingTargetRequest{
		Month:    "2026-04",
		Category: "groceries",
		Target:   &updated,
		Revision: rev,
	}); err != nil {
		t.Fatal(err)
	}

	// Applying with stale targetRevisions must fail with ErrRevisionConflict at /expectedRevisions/groceries.
	_, err = h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{
		Date:              "2026-04-01",
		ExpectedRevisions: prev.TargetRevisions,
	})
	assertInputErrorAt(t, err, planning.ErrRevisionConflict, "/expectedRevisions/groceries")

	env, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(env.Moves) != 0 {
		t.Fatalf("stale apply persisted moves: %+v", env.Moves)
	}

	// Empty revision token fails with ErrInvalidInput at /expectedRevisions/groceries.
	_, err = h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{
		Date:              "2026-04-01",
		ExpectedRevisions: map[string]planning.Revision{"groceries": ""},
	})
	assertInputErrorAt(t, err, planning.ErrInvalidInput, "/expectedRevisions/groceries")

	// Invalid category ID in expectedRevisions fails with ErrInvalidInput.
	_, err = h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{
		Date:              "2026-04-01",
		ExpectedRevisions: map[string]planning.Revision{"BAD_CAT": "abc"},
	})
	assertInputErrorAt(t, err, planning.ErrInvalidInput, "/expectedRevisions/BAD_CAT")
}

func TestEnvelopeFundingEmptyMonthAndValidation(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	h := openTestEnvelopeFundingHousehold(t, false)

	if _, err := h.SetOpeningCash(ctx, "2026-04-01", usd(100000), ""); err != nil {
		t.Fatal(err)
	}

	// Empty targets month returns empty no-op with non-null slices/maps.
	prev, err := h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Items) != 0 || len(prev.TargetRevisions) != 0 || prev.TotalTarget.Cents() != 0 {
		t.Fatalf("unexpected empty preview: %+v", prev)
	}
	rawPrev, err := json.Marshal(prev)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawPrev), `"items":[]`) || !strings.Contains(string(rawPrev), `"targetRevisions":{}`) {
		t.Fatalf("expected non-null items/targetRevisions, got %s", string(rawPrev))
	}

	applied, err := h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(applied.Items) != 0 || len(applied.Moves) != 0 || applied.TotalApplied.Cents() != 0 {
		t.Fatalf("unexpected empty apply: %+v", applied)
	}

	// Validation errors and exact JSON pointers.
	saveTarget(t, h, "2026-04", "groceries", 10000)

	_, err = h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{Date: "2026-04"})
	assertInputErrorAt(t, err, planning.ErrInvalidInput, "/date")

	_, err = h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{Date: "2026-03-31"})
	assertInputErrorAt(t, err, planning.ErrInvalidInput, "/date")

	_, err = h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{Date: "2026-04-01", Priorities: []string{"BAD"}})
	assertInputErrorAt(t, err, planning.ErrInvalidInput, "/priorities/0")

	_, err = h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{Date: "2026-04-01", Priorities: []string{"groceries", "groceries"}})
	assertInputErrorAt(t, err, planning.ErrInvalidInput, "/priorities/1")

	_, err = h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{Date: "2026-04-01", Priorities: []string{"groceries", "unknown"}})
	assertInputErrorAt(t, err, planning.ErrInvalidInput, "/priorities/1")

	_, err = h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{Date: "2026-04-01", ShortfallPolicy: "proportional"})
	assertInputErrorAt(t, err, planning.ErrInvalidInput, "/shortfallPolicy")

	_, err = h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{Date: "2026-04-01", BatchID: "INVALID_BATCH"})
	assertInputErrorAt(t, err, planning.ErrInvalidInput, "/batchId")
}

func TestEnvelopeFundingMidMonthCreditCardAndRefundOutflows(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	h := openTestEnvelopeFundingHousehold(t, false)

	if _, err := h.SetOpeningCash(ctx, "2026-04-01", usd(100000), ""); err != nil {
		t.Fatal(err)
	}
	saveTarget(t, h, "2026-04", "groceries", 40000)

	// Fund groceries $400 on April 1.
	if _, err := h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{Date: "2026-04-01"}); err != nil {
		t.Fatal(err)
	}

	// Post a $90 credit-card grocery charge on April 4 and a $20 bank refund on April 6.
	// Net month outflow = $90 - $20 = $70; currentBalance = $400 - $90 + $20 = $330;
	// fundedForMonth = $330 + $70 = $400 -> required = $0.
	importCardCharge(t, h, "visa", "cc-groc-apr4", "2026-04-04", "Supermarket", -9000, "groceries")
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "ref-groc-apr6",
		Destination: "checking",
		Date:        "2026-04-06",
		Payee:       "Supermarket Refund",
		Amount:      usd(2000),
		Category:    "groceries",
	}); err != nil {
		t.Fatal(err)
	}

	prev, err := h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{Date: "2026-04-10"})
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(prev.Items))
	}
	it := prev.Items[0]
	if it.CurrentBalance.Cents() != 33000 || it.FundedForMonth.Cents() != 40000 || it.Required.Cents() != 0 || it.Status != "already_funded" {
		t.Fatalf("unexpected mid-month card+refund item: %+v", it)
	}
}
