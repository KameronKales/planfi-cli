package budget

import (
	"errors"
	"slices"
	"testing"
)

func TestBudgetExpenseOccurrenceEvidence(t *testing.T) {
	bill := SavedEntry{Entry: Entry{ID: "dues", Name: "Dues", Kind: "expense", Frequency: "monthly", Start: "2026-02-01", PreviousWeekday: true, Amount: 10000}, Revision: "v2", Overrides: map[string]int64{"2026-03": 0}}
	p := Plan{Entries: []SavedEntry{bill}, BankPostings: []BankPosting{
		{Schedule: "dues", ScheduleDate: "2026-04-01", Date: "2026-04-02", Cents: -15001},
		{Date: "2026-04-02", Cents: -15001, CardPayment: true},
		{Date: "2026-04-03", Cents: -1000, TransferID: "move"},
	}}
	q := ExpenseElection{EntryID: "dues", FromDate: "2026-02-01", ThroughDate: "2026-04-30"}
	got, err := p.ExpenseSource(q)
	// February 1 moved to January 30, March 1 moved to February 27.
	want := []ExpenseOccurrence{{"2026-02-27", 0}, {"2026-04-02", 150.01}}
	if err != nil || !slices.Equal(got.Occurrences, want) {
		t.Fatal(got, err)
	}
	p.BankPostings[0].Deleted = true
	got, err = p.ExpenseSource(q)
	if err != nil || !slices.Equal(got.Occurrences, want[:1]) {
		t.Fatal(got, err)
	}
	p.Entries[0].CardID = "card"
	p.BankPostings = nil
	got, err = p.ExpenseSource(q)
	if err != nil || len(got.Occurrences) != 2 || got.Occurrences[1] != (ExpenseOccurrence{"2026-04-01", 100}) {
		t.Fatal(got, err)
	}
	q.EntryID = "missing"
	if _, err := p.ExpenseSource(q); !errors.Is(err, ErrExpenseSource) {
		t.Fatal(err)
	}
}
