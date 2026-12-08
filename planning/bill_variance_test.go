package planning_test

import (
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestBillVarianceDetectsPriceHikeMissingAndUpcomingBills(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []planning.Entry{
		{ID: "internet", Name: "Fiber Internet", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-05", Category: "utilities", Amount: planning.USDFromCents(6500)},
		{ID: "gym", Name: "City Gym", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-10", Category: "health", Amount: planning.USDFromCents(5000)},
		{ID: "rent", Name: "Rent", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-25", Category: "housing", Amount: planning.USDFromCents(120000)},
	} {
		if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
			t.Fatal(err)
		}
	}

	// Import a bank statement where Fiber Internet posted at $80.00 (+$15.00 hike) and City Gym never posted.
	csv := "Date,Payee,Ref,Amount\n2026-01-05,Fiber Internet Autopay,fit-net-1,-80.00\n"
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

	report, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", AsOf: "2026-01-15"})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Items) != 3 {
		t.Fatalf("expected 3 items, got %d: %+v", len(report.Items), report.Items)
	}
	byID := map[string]planning.BillVarianceItem{}
	for _, item := range report.Items {
		byID[item.EntryID] = item
	}
	net := byID["internet"]
	v, ok := net.Variance.Value()
	if net.Status != "amount_changed" || !ok || v.Cents() != 1500 {
		t.Fatalf("expected internet amount_changed +$15.00, got %+v", net)
	}
	if byID["gym"].Status != "missing_past_due" {
		t.Fatalf("expected gym missing_past_due, got %+v", byID["gym"])
	}
	if byID["rent"].Status != "upcoming" {
		t.Fatalf("expected rent upcoming, got %+v", byID["rent"])
	}
	if report.ScheduledTotal.Cents() != 131500 || report.ActualTotal.Cents() != 8000 {
		t.Fatalf("unexpected totals: scheduled=%s actual=%s", report.ScheduledTotal, report.ActualTotal)
	}

	// Splitting the matched internet bill across two categories must not break BillVariance matching.
	sp, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
	if err != nil || len(sp.Postings) != 1 {
		t.Fatalf("expected 1 posting, got %+v %v", sp, err)
	}
	if _, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
		Destination: "checking",
		FITID:       sp.Postings[0].FITID,
		Revision:    sp.Postings[0].Revision,
		Allocations: []planning.PostingAllocation{
			{Category: "utilities", Amount: planning.USDFromCents(6000)},
			{Category: "office", Amount: planning.USDFromCents(2000)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	afterSplit, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", AsOf: "2026-01-15"})
	if err != nil {
		t.Fatal(err)
	}
	if afterSplit.ActualTotal.Cents() != 8000 || afterSplit.ScheduledTotal.Cents() != 131500 {
		t.Fatalf("split matched bill altered bill variance totals: %+v", afterSplit)
	}
}
