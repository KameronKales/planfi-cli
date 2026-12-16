package budget

import (
	"testing"
	"time"
)

func TestHouseholdForecast(t *testing.T) {
	p := Plan{Balance: &SavedBalance{Balance: Balance{"2028-01-10", 100000}}, Entries: []SavedEntry{
		{Entry: Entry{ID: "pay", Kind: "income", Amount: 10000, Frequency: "biweekly", Start: "2027-12-31"}},
		{Entry: Entry{ID: "daycare", Kind: "expense", Amount: 2500, Frequency: "monthly", Start: "2028-02-29", End: "2028-03-29"}},
		{Entry: Entry{ID: "bill", Kind: "expense", Amount: 100, Frequency: "monthly", Start: "2027-10-31"}},
		{Entry: Entry{ID: "one", Kind: "expense", Amount: 500, Frequency: "once", Start: "2028-01-10"}},
		{Entry: Entry{ID: "old", Kind: "expense", Amount: 999, Frequency: "once", Start: "2028-01-09"}},
	}}
	until, _ := date("2028-03-31")
	f, err := forecast(p, until)
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{119400, 136800, 154200}
	for i, m := range f.Months {
		if m.Closing != want[i] {
			t.Fatalf("%s got %+v want closing %d", m.Month, m, want[i])
		}
	}
	if f.Ending != 154200 || len(f.Months) != 3 {
		t.Fatal(f)
	}
	partial, _ := date("2028-02-28")
	f, err = forecast(p, partial)
	if err != nil || f.Ending != 139400 {
		t.Fatalf("partial forecast: %+v %v", f, err)
	}
}
func TestInvalidPlan(t *testing.T) {
	if _, err := forecast(Plan{}, time.Time{}); err == nil {
		t.Fatal("missing starting cash accepted")
	}
	e := Entry{ID: "bill", Name: "test", Kind: "expense", Amount: 5, Frequency: "biweekly", Start: "2026-01-01"}
	if e.validate() == nil {
		t.Fatal("invalid bill frequency")
	}
	e.Frequency = "monthly"
	e.End = "2025-12-31"
	if e.validate() == nil {
		t.Fatal("reversed dates")
	}
	if _, err := date("2026-02-29"); err == nil {
		t.Fatal("invalid leap day")
	}
}

func TestThreePaychecks(t *testing.T) {
	lo, _ := date("2028-06-01")
	hi, _ := date("2028-06-30")
	if n := len(dueDates(Entry{Frequency: "biweekly", Start: "2027-12-31"}, lo, hi)); n != 3 {
		t.Fatalf("got %d paychecks", n)
	}
}

func TestScheduledEvents(t *testing.T) {
	lo, _ := date("2026-04-02")
	hi, _ := date("2027-04-01")
	e := SavedEntry{
		Entry: Entry{
			ID:          "hoa",
			Name:        "HOA Dues",
			Kind:        "expense",
			Category:    "hoa",
			Amount:      30000,
			Frequency:   "quarterly",
			Start:       "2026-07-04",
			NextWeekday: true,
		},
		Overrides: map[string]int64{
			"2026-07": 0,
			"2026-10": 36000,
		},
	}
	events := ScheduledEvents(e, lo, hi)
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d: %+v", len(events), events)
	}
	if events[0].Date != "2026-07-06" || events[0].Amount != 0 || events[0].Adjustment == nil {
		t.Fatalf("unexpected first event: %+v", events[0])
	}
	if events[1].Date != "2026-10-05" || events[1].Amount != 36000 || events[1].Adjustment == nil {
		t.Fatalf("unexpected second event: %+v", events[1])
	}
	if events[2].Date != "2027-01-04" || events[2].Amount != 30000 || events[2].Adjustment != nil {
		t.Fatalf("unexpected third event: %+v", events[2])
	}
}

func overviewPlan() Plan {
	p := Plan{Balance: &SavedBalance{Balance: Balance{"2030-06-10", 120000}}, Cards: []SavedCard{{Card: Card{ID: "travel", Name: "Travel", CloseDay: 16, DueDay: 12}}, {Card: Card{ID: "store", Name: "Store", CloseDay: 3, DueDay: 7}}}, Entries: []SavedEntry{
		{Entry: Entry{ID: "pay", Name: "Pay", Kind: "income", Frequency: "biweekly", Start: "2030-06-05", Amount: 42000}},
		{Entry: Entry{ID: "bill", Name: "Utilities", Kind: "expense", Frequency: "monthly", Start: "2030-06-01", Amount: 2800}},
		{Entry: Entry{ID: "one", Name: "Supplies", Kind: "expense", Frequency: "once", Start: "2030-06-10", Amount: 1300}},
	}}
	entry, err := (statementInput{CardID: "travel", Month: "2030-06", Amount: 2200}).booked(p)
	if err != nil {
		panic(err)
	}
	p.Entries = append(p.Entries, entry)
	return p
}
