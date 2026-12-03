package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func calendarSample(t *testing.T) planning.CashCalendarRequest {
	t.Helper()
	var q planning.CashCalendarRequest
	if err := json.Unmarshal([]byte(examples.CashCalendar), &q); err != nil {
		t.Fatal(err)
	}
	return q
}

func TestCashCalendarReserve(t *testing.T) {
	q := calendarSample(t)
	ctx := context.Background()
	got, err := planning.ProjectCashCalendar(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	r := got.Reserve
	if len(got.Days) != 31 || r == nil || r.DaysBelow != 10 || len(r.Breaches) != 1 {
		t.Fatalf("%+v", r)
	}
	b := r.Breaches[0]
	if b.From != "2030-01-05" || b.Through != "2030-01-14" || b.RecoveredOn != "2030-01-15" || b.LowestOn != b.From || b.PeakGap.Cents() != 70000 || b.LowestCash.Cents() != -20000 {
		t.Fatal(b)
	}
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err = h.SetOpeningCash(ctx, q.OpeningCash.Date, q.OpeningCash.Amount, ""); err != nil {
		t.Fatal(err)
	}
	for _, e := range q.Entries {
		if _, err = h.SaveEntry(ctx, e, ""); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{Month: q.Month, ReserveFloor: q.ReserveFloor})
	if err != nil || !reflect.DeepEqual(saved, got) {
		t.Fatal("saved and supplied calendars differ", err)
	}
	q.Entries[1].StartDate = "2030-01-03"
	early, err := planning.ProjectCashCalendar(ctx, q)
	if err != nil || early.Reserve.DaysBelow != 0 || len(early.Reserve.Breaches) != 0 || early.Days[30].Closing != got.Days[30].Closing {
		t.Fatal(early.Reserve, err)
	}
}

func TestCashCalendarCoverageAndCrossMonthRecovery(t *testing.T) {
	q := calendarSample(t)
	q.Month = "2024-02"
	q.ThroughMonth = "2024-03"
	q.OpeningCash.Date = "2024-02-28"
	q.Entries[0].StartDate = "2024-02-29"
	q.Entries[0].Frequency = planning.Once
	q.Entries[1].StartDate = "2024-03-02"
	q.Entries[1].Amount = planning.USDFromCents(70000)
	q.Entries[1].Frequency = planning.Once
	q.Entries = append(q.Entries, planning.Entry{ID: "before", Name: "Earlier", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2024-02-01", Amount: planning.USDFromCents(1)})
	got, err := planning.ProjectCashCalendar(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Days) != 60 || got.Reserve.From != "2024-02-28" || got.Reserve.DaysBelow != 2 || got.Reserve.Breaches[0].RecoveredOn != "2024-03-02" || got.Days[0].NetChange.Cents() != -1 {
		t.Fatal(got.Reserve)
	}
	if _, ok := got.Days[0].Closing.Value(); ok {
		t.Fatal("invented balance before opening")
	}
	if v, ok := got.Days[30].Closing.Value(); !ok || v.Cents() != 50000 {
		t.Fatal(v, ok)
	}
	q.OpeningCash = nil
	unknown, err := planning.ProjectCashCalendar(context.Background(), q)
	if err != nil || unknown.Reserve != nil || len(unknown.Days[28].Postings) != 1 {
		t.Fatal(unknown.Reserve, err)
	}
	q.OpeningCash = &planning.DatedCash{Date: "2014-03-01", Amount: planning.USDFromCents(0)}
	bounded, err := planning.ProjectCashCalendar(context.Background(), q)
	if err != nil || bounded.Reserve.Through != "2024-03-01" {
		t.Fatal(bounded.Reserve, err)
	}
	if _, ok := bounded.Days[30].Closing.Value(); ok {
		t.Fatal("invented balance beyond ten-year horizon")
	}
}

func TestCashCalendarValidationAndCancellation(t *testing.T) {
	for _, edit := range []func(*planning.CashCalendarRequest){
		func(q *planning.CashCalendarRequest) { q.Month = "2030-13" },
		func(q *planning.CashCalendarRequest) { q.ThroughMonth = "2029-12" },
		func(q *planning.CashCalendarRequest) { q.ThroughMonth = "2040-02" },
		func(q *planning.CashCalendarRequest) { q.OpeningCash.Date = "2030-02-30" },
		func(q *planning.CashCalendarRequest) { q.ReserveFloor = planning.USDFromCents(-1) },
		func(q *planning.CashCalendarRequest) { q.Entries[1].ID = q.Entries[0].ID },
		func(q *planning.CashCalendarRequest) { q.Entries[0].CardID = "visa" },
	} {
		q := calendarSample(t)
		edit(&q)
		if got, err := planning.ProjectCashCalendar(context.Background(), q); err == nil || len(got.Days) > 0 {
			t.Fatal("accepted invalid calendar", q)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := planning.ProjectCashCalendar(ctx, calendarSample(t)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestWeeklyQuarterlyAnnualSchedules(t *testing.T) {
	q := planning.CashCalendarRequest{Month: "2024-02", ThroughMonth: "2025-04", OpeningCash: &planning.DatedCash{Date: "2024-01-01", Amount: planning.USDFromCents(100000)}}
	entry := func(id string, f planning.Frequency, start, end string, cents int64, weekend bool) planning.Entry {
		return planning.Entry{ID: id, Name: id, Kind: planning.Expense, Frequency: f, StartDate: start, EndDate: end, Amount: planning.USDFromCents(cents), PreviousWeekday: weekend}
	}
	q.Entries = []planning.Entry{
		entry("weekly", planning.Weekly, "2024-02-17", "2024-03-02", 1007, true),
		entry("quarterly", planning.Quarterly, "2024-01-31", "2024-10-31", 1500, false),
		entry("annual", planning.Annual, "2024-02-29", "2025-02-28", 2000, false),
		entry("cross-month", planning.Quarterly, "2024-03-01", "2024-06-01", 400, true),
	}
	c, err := planning.ProjectCashCalendar(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, day := range c.Days {
		for _, post := range day.Postings {
			got[post.ID] = append(got[post.ID], day.Date)
		}
	}
	want := map[string][]string{"weekly": {"2024-02-16", "2024-02-23", "2024-03-01"}, "quarterly": {"2024-04-30", "2024-07-31", "2024-10-31"}, "annual": {"2024-02-29", "2025-02-28"}, "cross-month": {"2024-03-01", "2024-05-31"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	last, ok := c.Days[len(c.Days)-1].Closing.Value()
	// Starting cash includes January's $15 quarterly payment before the displayed months.
	if !ok || last.Cents() != 100000-3*1007-4*1500-2*2000-2*400 {
		t.Fatal(last)
	}
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.SetOpeningCash(t.Context(), q.OpeningCash.Date, q.OpeningCash.Amount, ""); err != nil {
		t.Fatal(err)
	}
	for _, e := range q.Entries {
		if _, err := h.SaveEntry(t.Context(), e, ""); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := h.CashCalendar(t.Context(), planning.CashCalendarPeriod{Month: q.Month, ThroughMonth: q.ThroughMonth})
	if err != nil || !reflect.DeepEqual(saved, c) {
		t.Fatal("saved and standalone calendars differ", err)
	}
}

func TestOneTimeSpendingCapacity(t *testing.T) {
	q := calendarSample(t)
	q.ReserveFloor = planning.USDFromCents(20000)
	q.Entries[0].Amount = planning.USDFromCents(70007)
	q.Entries[0].Frequency = planning.Once
	project := func() planning.CashCalendar {
		got, err := planning.ProjectCashCalendar(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	c := project()
	for _, n := range []struct {
		day    int
		amount int64
		limit  string
	}{
		{0, 9993, "2030-01-05"}, {4, 9993, "2030-01-05"}, {5, 9993, "2030-01-06"}, {14, 159993, "2030-01-15"},
	} {
		got := c.Days[n.day].SpendingCapacity
		if got == nil || got.Amount.Cents() != n.amount || got.LimitingDate != n.limit {
			t.Fatal(n, got)
		}
	}
	q.Entries = append(q.Entries, planning.Entry{ID: "purchase", Name: "Purchase", Amount: planning.USDFromCents(9993), Kind: planning.Expense, Frequency: planning.Once, StartDate: "2030-01-02"})
	if r := project().Reserve; r.DaysBelow != 0 || r.LowestCash.Cents() != 20000 {
		t.Fatal(r)
	}
	q.Entries[2].Amount = planning.USDFromCents(9994)
	c = project()
	if c.Reserve.Breaches[0].PeakGap.Cents() != 1 || c.Days[0].SpendingCapacity.Amount.Cents() != 0 {
		t.Fatal(c.Reserve)
	}
	q.OpeningCash.Date = "2030-01-03"
	c = project()
	if c.Days[0].SpendingCapacity != nil || c.Days[2].SpendingCapacity == nil {
		t.Fatal("partial opening coverage")
	}
	q.OpeningCash.Date = "2020-01-15"
	c = project()
	for _, d := range c.Days {
		if d.SpendingCapacity != nil {
			t.Fatal("incomplete horizon produced a capacity", d.Date)
		}
	}
}

func TestFollowingWeekdayBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		frequency               planning.Frequency
		start, end, month, want string
	}{
		{"weekly", planning.Weekly, "2026-01-31", "2026-02-01", "2026-02", "2026-02-02"},
		{"quarterly", planning.Quarterly, "2026-02-28", "2026-05-28", "2026-03", "2026-03-02"},
		{"annual", planning.Annual, "2025-05-31", "2026-05-31", "2026-06", "2026-06-01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := planning.Entry{ID: "bill", Name: "Bill", Kind: planning.Expense, Frequency: tc.frequency, StartDate: tc.start, EndDate: tc.end, Amount: planning.USDFromCents(10017), NextWeekday: true}
			q := planning.CashCalendarRequest{Month: tc.month, Entries: []planning.Entry{entry}}
			calendar, err := planning.ProjectCashCalendar(t.Context(), q)
			if err != nil {
				t.Fatal(err)
			}
			var dates []string
			for _, d := range calendar.Days {
				for range d.Postings {
					dates = append(dates, d.Date)
				}
			}
			if !reflect.DeepEqual(dates, []string{tc.want}) {
				t.Fatal(dates)
			}
			entry.PreviousWeekday = true
			q.Entries[0] = entry
			if _, err = planning.ProjectCashCalendar(t.Context(), q); err == nil {
				t.Fatal("conflicting date elections accepted")
			}
		})
	}
}

func TestNextWeekdayUnsupportedCadence(t *testing.T) {
	for _, frequency := range []planning.Frequency{planning.Once, planning.Biweekly} {
		e := planning.Entry{ID: "salary", Name: "Payroll", Kind: planning.Income, Frequency: frequency, StartDate: "2026-01-01", NextWeekday: true, Amount: planning.USDFromCents(100)}
		_, err := planning.ProjectCashCalendar(t.Context(), planning.CashCalendarRequest{Month: "2026-01", Entries: []planning.Entry{e}})
		if err == nil {
			t.Fatal("unsupported weekday adjustment accepted", frequency)
		}
	}
}
