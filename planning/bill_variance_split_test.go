package planning

import (
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/budget"
)

func TestBillVarianceSplitLinkedAndDeterministicTieBreaking(t *testing.T) {
	ctx := t.Context()
	plan := budget.Plan{
		Entries: []budget.SavedEntry{
			{Entry: budget.Entry{ID: "annual-ins", Name: "Home Insurance", Kind: "expense", Frequency: "annual", Start: "2026-01-20", Amount: 120000}},
			{Entry: budget.Entry{ID: "tie-bill", Name: "Streaming", Kind: "expense", Frequency: "once", Start: "2026-01-10", Amount: 2000}},
		},
		// Intentionally unsorted postings to verify deterministic (Date, FITID) sorting.
		BankPostings: []budget.BankPosting{
			{Destination: "checking", FITID: "fit-ins-b", Key: "k2", Date: "2026-01-21", Name: "Home Insurance Part B", Schedule: "annual-ins", ScheduleDate: "2026-01-20", Cents: -50500},
			{Destination: "checking", FITID: "fit-ins-a", Key: "k1", Date: "2026-01-20", Name: "Home Insurance Part A", Schedule: "annual-ins", ScheduleDate: "2026-01-20", Cents: -70000},
			{Destination: "checking", FITID: "fit-stream-z", Key: "kz", Date: "2026-01-10", Name: "Streaming Co", Cents: -2500},
			{Destination: "checking", FITID: "fit-stream-a", Key: "ka", Date: "2026-01-10", Name: "Streaming Co", Cents: -2000},
		},
	}

	rep, err := billVarianceWithPlan(ctx, plan, "2026-01", "2026-01-31", false, defaultBillVarianceWindowDays)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]BillVarianceItem{}
	for _, it := range rep.Items {
		byID[it.EntryID] = it
	}

	// 2-part split payment linked to (annual-ins, 2026-01-20): $700.00 + $505.00 = $1,205.00 (+$5.00 variance).
	ins := byID["annual-ins"]
	actual, ok := ins.Actual.Value()
	variance, _ := ins.Variance.Value()
	if ins.Status != "amount_changed" || !ok || actual.Cents() != 120500 || variance.Cents() != 500 ||
		ins.MatchedFITID != "fit-ins-a" || ins.MatchedDate != "2026-01-21" ||
		!slices.Equal(ins.MatchedFITIDs, []string{"fit-ins-a", "fit-ins-b"}) {
		t.Fatalf("unexpected 2-part split aggregation: %+v", ins)
	}

	// Deterministic tie-break on same date picks fit-stream-a before fit-stream-z regardless of input order.
	tie := byID["tie-bill"]
	if tie.Status != "matched" || tie.MatchedFITID != "fit-stream-a" || !slices.Equal(tie.MatchedFITIDs, []string{"fit-stream-a"}) {
		t.Fatalf("unexpected deterministic tie-break: %+v", tie)
	}
}
