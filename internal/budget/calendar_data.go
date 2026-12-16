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
		if horizon := cashHorizon(opening); through.After(horizon) {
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

// ScheduledExpenseOccurrence describes one projected occurrence of a saved
// recurring Budget expense entry, including monthly expenses charged to a card
// on their purchase date. Synthetic statement payments and allowance estimates
// are excluded.
type ScheduledExpenseOccurrence struct {
	EntryID string
	Name    string
	CardID  string
	Date    string
	Amount  int64
}

// ScheduledRecurringExpenses projects all saved recurring expense occurrences
// (both direct-cash bills and card-charged monthly expenses) whose actual
// occurrence or purchase date falls within [lo, hi] inclusive.
func (p Plan) ScheduledRecurringExpenses(ctx context.Context, lo, hi time.Time) ([]ScheduledExpenseOccurrence, error) {
	lo = time.Date(lo.Year(), lo.Month(), lo.Day(), 0, 0, 0, 0, time.UTC)
	hi = time.Date(hi.Year(), hi.Month(), hi.Day(), 0, 0, 0, 0, time.UTC)
	minDate := time.Date(1900, time.January, 1, 0, 0, 0, 0, time.UTC)
	maxDate := time.Date(2199, time.December, 31, 0, 0, 0, 0, time.UTC)
	if lo.Before(minDate) {
		lo = minDate
	}
	if hi.After(maxDate) {
		hi = maxDate
	}
	if lo.After(hi) {
		return nil, nil
	}
	var out []ScheduledExpenseOccurrence
	for _, e := range p.Entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if e.Kind != "expense" || e.Statement != nil || e.Frequency == "once" {
			continue
		}
		if _, err := date(e.Start); err != nil {
			continue
		}
		eachOccurrence(e.Entry, lo, hi, func(nominal, posted time.Time) {
			ev := e.scheduledEvent(nominal, posted)
			out = append(out, ScheduledExpenseOccurrence{
				EntryID: e.ID,
				Name:    e.Name,
				CardID:  e.CardID,
				Date:    ev.Date,
				Amount:  ev.Amount,
			})
		})
	}
	slices.SortStableFunc(out, func(a, b ScheduledExpenseOccurrence) int {
		if c := cmp.Compare(a.Date, b.Date); c != 0 {
			return c
		}
		return cmp.Compare(a.EntryID, b.EntryID)
	})
	return out, nil
}
