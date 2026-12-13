package planning

import (
	"errors"
	"testing"
)

func TestReimbursementPostingsCannotBeSpentTwice(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	h, err := Open(ctx, t.TempDir()+"/claims.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := csvRequest()
	q.Statement = "Date,Payee,Debit,Credit,Ref\n01/30/2026,Trip,300,,T1\n01/30/2026,Meals,40,,T2\n02/14/2026,Employer,,150,P1\n01/01/2026,Earlier,,1,PRE\n"
	if _, err := h.ImportBankStatement(ctx, q); err != nil {
		t.Fatal(err)
	}
	ref := func(id string) ClaimPosting { return ClaimPosting{"checking", id} }
	amount := USDFromCents
	first := ReimbursementClaim{ID: "one", Payer: "Employer", Expense: ref("T1"), ClaimedAmount: amount(24000), Repayments: []ReimbursementPayment{{ref("P1"), amount(14000)}}}
	save := func(c ReimbursementClaim, rev Revision) (SavedReimbursementClaim, error) {
		return h.SaveReimbursementClaim(ctx, SaveReimbursementClaimRequest{Claim: c, Revision: rev})
	}
	original, err := save(first, "")
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := save(first, ""); err != nil || retry.Revision != original.Revision {
		t.Fatal(retry, err)
	}
	second := ReimbursementClaim{ID: "two", Payer: "Employer", Expense: ref("T2"), ClaimedAmount: amount(4000), Repayments: []ReimbursementPayment{{ref("P1"), amount(1001)}}}
	if _, err = save(second, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("over-allocated shared credit", err)
	}
	second.Repayments[0].Amount = amount(1000)
	if _, err = save(second, ""); err != nil {
		t.Fatal(err)
	}
	dup := first
	dup.ID = "duplicate"
	if _, err = save(dup, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("duplicate expense", err)
	}
	first.Repayments = append(first.Repayments, ReimbursementPayment{ref("PRE"), amount(1)})
	if _, err = save(first, "1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("credit before expense", err)
	}
	first.Repayments = first.Repayments[:1]
	first.WriteOffs = []ReimbursementWriteOff{{"denied", "2026-03-01", amount(10000)}}
	if _, err = save(first, ""); !errors.Is(err, ErrRevisionConflict) {
		t.Fatal("stale write", err)
	}
	if _, err = save(first, "1"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		date  string
		cents int64
	}{{"2026-01-28", 0}, {"2026-01-31", 28000}, {"2026-02-28", 13000}, {"2026-03-01", 3000}} {
		r, err := h.ReimbursementClaims(ctx, ReimbursementClaimsRequest{Date: tc.date, Payer: "Employer"})
		if err != nil || r.ReviewedOutstanding.Cents() != tc.cents {
			t.Fatal(tc, r, err)
		}
	}
	void := SaveReimbursementClaimRequest{Claim: ReimbursementClaim{ID: "two"}, Revision: "1", Void: true}
	cancelled, err := h.SaveReimbursementClaim(ctx, void)
	if err != nil || !cancelled.Void || cancelled.Revision != "2" {
		t.Fatal(cancelled, err)
	}

	// Re-splitting a claimed purchase changes its revision and transitions the claim to needs-review.
	sp, err := h.CategorySpending(ctx, CategorySpendingRequest{Month: "2026-01"})
	if err != nil {
		t.Fatal(err)
	}
	var t1Rev Revision
	for _, p := range sp.Postings {
		if p.FITID == "T1" {
			t1Rev = p.Revision
		}
	}
	if t1Rev == "" {
		t.Fatal("missing T1 posting")
	}
	if _, err := h.AttributeBankPosting(ctx, AttributeBankPostingRequest{
		Destination: "checking",
		FITID:       "T1",
		Revision:    t1Rev,
		Allocations: []PostingAllocation{
			{Category: "travel", Amount: amount(20000)},
			{Category: "meals", Amount: amount(10000)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	afterResplit, err := h.ReimbursementClaims(ctx, ReimbursementClaimsRequest{Date: "2026-02-28", Payer: "Employer"})
	if err != nil {
		t.Fatal(err)
	}
	if len(afterResplit.Claims) == 0 || afterResplit.Claims[0].Status != "needs-review" {
		t.Fatalf("expected claim to transition to needs-review after re-splitting expense, got %+v", afterResplit.Claims)
	}
}
