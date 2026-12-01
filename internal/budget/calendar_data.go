package budget

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// CashSchedule constructs a temporary direct-cash schedule with the same rules as saved entries.
func CashSchedule(ctx context.Context, opening *Balance, entries []Entry) (Plan, error) {
	var p Plan
	if opening != nil {
		if err := opening.validate(); err != nil {
			return Plan{}, contractjson.At("openingCash", fmt.Errorf("openingCash: %w", err))
		}
		p.Balance = &SavedBalance{Balance: *opening}
	}
	ids := make(map[string]bool, len(entries))
	for i, e := range entries {
		if err := ctx.Err(); err != nil {
			return Plan{}, err
		}
		if err := e.validate(); err != nil {
			return Plan{}, contractjson.At("entries", contractjson.At(strconv.Itoa(i), fmt.Errorf("entries[%d]: %w", i, err)))
		}
		if ids[e.ID] {
			return Plan{}, contractjson.Invalid(fmt.Errorf("entries[%d]: duplicate ID %q", i, e.ID))
		}
		if e.CardID != "" {
			return Plan{}, contractjson.Invalid(fmt.Errorf("entries[%d].cardId requires a saved card schedule; use budget-calendar", i))
		}
		ids[e.ID] = true
		p.Entries = append(p.Entries, SavedEntry{Entry: e})
	}
	return p, nil
}

// CalendarWindow contains all scheduled postings and the interval with cash evidence.
type CalendarWindow struct {
	Start, End    time.Time
	From, Through string
	Opening       int64
	Events        []Event
	Closes        map[string]MonthClose
}

func ProjectCalendarWindow(ctx context.Context, p Plan, month, throughMonth string) (CalendarWindow, error) {
	first, err := date(month + "-01")
	if err != nil {
		return CalendarWindow{}, contractjson.At("month", errors.New("month must be YYYY-MM from 1900 through 2199"))
	}
	if throughMonth == "" {
		throughMonth = month
	}
	last, err := date(throughMonth + "-01")
	if err != nil || last.Before(first) || last.After(first.AddDate(0, 120, 0)) {
		return CalendarWindow{}, contractjson.At("throughMonth", errors.New("throughMonth must be a valid calendar month within 120 months after month"))
	}
	end := last.AddDate(0, 1, -1)
	window := CalendarWindow{Start: first, End: end, Closes: make(map[string]MonthClose)}
	if p.Balance != nil {
		opening, err := date(p.Balance.Date)
		if err != nil {
			return CalendarWindow{}, err
		}
		from, through := first, end
		if from.Before(opening) {
			from = opening
		}
		if horizon := shiftMonth(opening, 120); through.After(horizon) {
			through = horizon
		}
		if !from.After(through) {
			window.From, window.Through = from.Format(time.DateOnly), through.Format(time.DateOnly)
			window.Opening = p.Balance.Cents
			if from.After(opening) {
				prior, err := forecast(p, from.AddDate(0, 0, -1))
				if err != nil {
					return CalendarWindow{}, err
				}
				window.Opening = prior.Ending
			}
		}
	}
	for m := first; !m.After(last); m = m.AddDate(0, 1, 0) {
		if err := ctx.Err(); err != nil {
			return CalendarWindow{}, err
		}
		closing := m.AddDate(0, 1, -1)
		current := calendarRange(p, m, closing)
		window.Events = append(window.Events, current.Events...)
		if c := p.closeFor(current.Month); c != nil {
			window.Closes[closing.Format(time.DateOnly)] = *c
		}
	}
	// A caller can supply schedules in any order. Date and ID give equivalent accounts a stable report.
	slices.SortStableFunc(window.Events, func(a, b Event) int {
		if order := cmp.Compare(a.Date, b.Date); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return window, nil
}
