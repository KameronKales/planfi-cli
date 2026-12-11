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

func TestBillVarianceTransferExclusionAndFrequencyAnnualization(t *testing.T) {
	ctx := t.Context()
	plan := budget.Plan{
		Entries: []budget.SavedEntry{
			{Entry: budget.Entry{ID: "q-water", Name: "City Water", Kind: "expense", Frequency: "quarterly", Start: "2026-01-15", Amount: 9000}},
		},
		BankPostings: []budget.BankPosting{
			// Quarterly bill drifts from $90.00 (Jan) to $96.00 (Apr) -> +$6.00/qtr = +$24.00/yr = +$2.00/mo.
			{Destination: "checking", FITID: "fit-w1", Key: "w1", Date: "2026-01-15", Name: "City Water", Cents: -9000},
			{Destination: "checking", FITID: "fit-w2", Key: "w2", Date: "2026-04-15", Name: "City Water", Cents: -9600},
			// Transfers and card payments across multiple months must NEVER surface in unmatchedRecurring.
			{Destination: "checking", FITID: "fit-tr1", Key: "tr1", Date: "2026-01-10", Name: "Savings Transfer", TransferID: "t1", Cents: -50000},
			{Destination: "checking", FITID: "fit-tr2", Key: "tr2", Date: "2026-02-10", Name: "Savings Transfer", TransferID: "t2", Cents: -50000},
			{Destination: "checking", FITID: "fit-cp1", Key: "cp1", Date: "2026-01-20", Name: "Card Autopay", CardPayment: true, Cents: -25000},
			{Destination: "checking", FITID: "fit-cp2", Key: "cp2", Date: "2026-02-20", Name: "Card Autopay", CardPayment: true, Cents: -25000},
			// Unmatched recurring merchant with *ref suffix.
			{Destination: "checking", FITID: "fit-cb1", Key: "cb1", Date: "2026-01-12", Name: "Cloud Backup *A12345", Cents: -999},
			{Destination: "checking", FITID: "fit-cb2", Key: "cb2", Date: "2026-02-12", Name: "Cloud Backup *B98765", Cents: -999},
		},
	}

	rep, err := billVarianceRangeWithPlan(ctx, plan, "2026-01", "2026-04", "2026-04-30", false, defaultBillVarianceWindowDays)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.UnmatchedRecurring) != 1 {
		t.Fatalf("expected only Cloud Backup in unmatchedRecurring (transfers/card payments excluded), got %+v", rep.UnmatchedRecurring)
	}
	cb := rep.UnmatchedRecurring[0]
	if cb.Merchant != "Cloud Backup" || cb.Occurrences != 2 || cb.AverageAmount.Cents() != 999 || cb.EstimatedAnnualCost.Cents() != 11988 {
		t.Fatalf("unexpected Cloud Backup candidate: %+v", cb)
	}
	if len(rep.PriceDrift) != 1 {
		t.Fatalf("expected 1 quarterly priceDrift entry, got %+v", rep.PriceDrift)
	}
	wd := rep.PriceDrift[0]
	if wd.EntryID != "q-water" || wd.Frequency != "quarterly" || wd.MonthlyDelta.Cents() != 200 || wd.AnnualizedImpact.Cents() != 2400 {
		t.Fatalf("unexpected quarterly priceDrift: %+v", wd)
	}
}
