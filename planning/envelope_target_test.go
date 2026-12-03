package planning_test

import (
	"context"
	"math"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestEnvelopeTargetHouseholdDecision(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	usd := planning.USDFromCents
	apr := "2026-04-01"
	q := planning.EnvelopeTargetRequest{Date: apr, Category: "roof", Target: usd(100000), DueDate: "2026-07-01"}
	if _, err = h.QuoteEnvelopeTarget(ctx, q); err == nil {
		t.Fatal("unknown opening cash became known zero")
	}
	open := func(n int64) {
		t.Helper()
		if _, err := h.SetOpeningCash(ctx, apr, usd(n), ""); err != nil {
			t.Fatal(err)
		}
	}
	open(100000)
	move := func(id, date, from, to string, n int64) {
		t.Helper()
		if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: id, Date: date, From: from, To: to, Amount: usd(n)}); err != nil {
			t.Fatal(err)
		}
	}
	quote := func() planning.EnvelopeTargetQuote {
		t.Helper()
		out, err := h.QuoteEnvelopeTarget(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	move("rent-start", apr, "", "rent", 62500)
	move("roof-start", apr, "", "roof", 20000)
	for range 2 {
		r := quote()
		if r.Status != "funding_needed" || r.Opportunities != 3 || r.Funded.Cents() != 20000 || r.Remaining.Cents() != 80000 || r.AvailableToday.Cents() != 17500 || r.AffordableNow.Cents() != 17500 || r.ShortfallNow.Cents() != 9167 {
			t.Fatal(r)
		}
		want := []planning.EnvelopeInstallment{{Date: apr, Amount: usd(26667)}, {Date: "2026-05-01", Amount: usd(26667)}, {Date: "2026-06-01", Amount: usd(26666)}}
		if !slices.Equal(r.Installments, want) {
			t.Fatal(r.Installments)
		}
	}
	move("fund-april", apr, "", "roof", 17500)
	q.Date = "2026-05-01"
	r := quote()
	if r.Funded.Cents() != 37500 || r.AvailableToday.Cents() != 0 || r.AffordableNow.Cents() != 0 || r.ShortfallNow.Cents() != 31250 || len(r.Installments) != 2 || r.Installments[1].Amount.Cents() != 31250 {
		t.Fatal(r)
	}
	q.DueDate = q.Date
	if r := quote(); r.Status != "deadline_reached" || r.Opportunities != 0 || r.Remaining.Cents() != 62500 {
		t.Fatal(r)
	}
	q.Target = usd(37000)
	if r := quote(); r.Status != "funded" || r.Funded.Cents() != 37500 || r.Remaining.Cents() != 0 {
		t.Fatal(r)
	}
}

func TestEnvelopeTargetCommitmentsAndCalendar(t *testing.T) {
	ctx := t.Context()
	h, _ := planning.WithStore(memory.New())
	defer h.Close()
	usd := planning.USDFromCents
	_, err := h.SetOpeningCash(ctx, "2024-02-28", usd(10000), "")
	if err != nil {
		t.Fatal(err)
	}
	move := func(id, date, from, to string, cents int64) {
		t.Helper()
		_, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: id, Date: date, From: from, To: to, Amount: usd(cents)})
		if err != nil {
			t.Fatal(err)
		}
	}
	move("roof-next", "2024-03-01", "", "roof", 2000)
	move("rent-next", "2024-03-05", "", "rent", 7200)
	move("roof-out", "2024-03-06", "roof", "rent", 500)
	q := planning.EnvelopeTargetRequest{Date: "2024-02-29", Category: "roof", DueDate: "2024-03-10", Target: usd(3501)}
	r, err := h.QuoteEnvelopeTarget(ctx, q)
	if err != nil || r.Opportunities != 2 || r.CommittedNet.Cents() != 1500 || r.AvailableToday.Cents() != 800 || r.Funded.Cents() != 0 || r.Remaining.Cents() != 2001 || r.Installments[0].Amount.Cents() != 1001 || r.Installments[1].Amount.Cents() != 1000 || r.ShortfallNow.Cents() != 201 {
		t.Fatal(r, err)
	}
	q.Target = usd(1500)
	if r, err = h.QuoteEnvelopeTarget(ctx, q); err != nil || r.Status != "covered_by_commitments" || r.Installments[0].Amount.Cents() != 0 {
		t.Fatal(r, err)
	}
	q.DueDate = "2024-03-01" // Same-day future moves do not fund a prior deadline.
	if r, err = h.QuoteEnvelopeTarget(ctx, q); err != nil || r.Opportunities != 1 || r.CommittedNet.Cents() != 0 || r.AvailableToday.Cents() != 800 {
		t.Fatal(r, err)
	}
	q.DueDate = "2024-02-28"
	if r, err = h.QuoteEnvelopeTarget(ctx, q); err != nil || r.Status != "deadline_reached" || len(r.Installments) != 0 {
		t.Fatal(r, err)
	}
}

func TestEnvelopeTargetDeficitAndUnknowns(t *testing.T) {
	ctx := context.Background()
	h, _ := planning.WithStore(memory.New())
	defer h.Close()
	usd := planning.USDFromCents
	if _, err := h.SetOpeningCash(ctx, "2026-04-01", usd(10000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{ID: "purchase", Name: "Roof hardware", Kind: planning.Expense, Category: "roof", Amount: usd(2200), Frequency: planning.Once, StartDate: "2026-04-02"}, ""); err != nil {
		t.Fatal(err)
	}
	q := planning.EnvelopeTargetRequest{Date: "2026-04-02", DueDate: "2026-04-03", Category: "roof", Target: usd(1)}
	r, err := h.QuoteEnvelopeTarget(ctx, q)
	if err != nil || r.Funded.Cents() != -2200 || r.Remaining.Cents() != 2201 || r.Installments[0].Amount.Cents() != 2201 || r.AffordableNow.Cents() != 2201 {
		t.Fatal(r, err)
	}
	for _, bad := range []planning.EnvelopeTargetRequest{{Date: q.Date, DueDate: q.DueDate, Category: "Roof", Target: usd(1)}, {Date: q.Date, DueDate: "bad", Category: "roof"}, {Date: "bad", DueDate: q.DueDate, Category: "roof"}, {Date: q.Date, DueDate: q.DueDate, Category: "roof", Target: usd(-1)}, {Date: q.Date, DueDate: q.DueDate, Category: "roof", Target: usd(math.MaxInt64)}} {
		if _, err := h.QuoteEnvelopeTarget(ctx, bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
