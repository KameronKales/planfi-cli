package planning

import (
	"context"
	"errors"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// DatedCash is the amount available before postings on Date.
type DatedCash struct {
	Date   string `json:"date"`
	Amount USD    `json:"amount"`
}

func (c *DatedCash) UnmarshalJSON(raw []byte) error {
	type wire DatedCash
	return contractjson.Object(raw, (*wire)(c))
}

// CashCalendarRequest describes a standalone schedule of direct cash income and expenses.
type CashCalendarRequest struct {
	ThroughMonth string     `json:"throughMonth,omitempty"`
	Month        string     `json:"month"`
	ReserveFloor USD        `json:"reserveFloor"`
	OpeningCash  *DatedCash `json:"openingCash,omitempty"`
	Entries      []Entry    `json:"entries"`
}

func (q *CashCalendarRequest) UnmarshalJSON(raw []byte) error {
	type wire CashCalendarRequest
	return contractjson.Object(raw, (*wire)(q))
}

type CashPosting struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Amount USD    `json:"amount"` // Income and expenses are positive. Transfers are signed.
}

// SpendingCapacity is the largest additional one-time expense after this day's
// scheduled postings that preserves the reserve through the requested horizon.
type SpendingCapacity struct {
	Amount       USD    `json:"amount"`
	LimitingDate string `json:"limitingDate"`
}

type CashDay struct {
	SpendingCapacity *SpendingCapacity     `json:"spendingCapacity,omitempty"`
	Date             string                `json:"date"`
	Postings         []CashPosting         `json:"postings"`
	NetChange        USD                   `json:"netChange"` // Scheduled income less expenses plus transfers.
	Opening          Balance               `json:"opening"`
	Closing          Balance               `json:"closing"`
	ClosingSource    string                `json:"closingSource"` // unknown, projected or reconciled
	Reconciliation   *BudgetReconciliation `json:"reconciliation,omitempty"`
}

// ReserveBreach is a consecutive run of covered days closing strictly below the floor.
// RecoveredOn is present when another covered day in this request reaches the floor.
type ReserveBreach struct {
	From        string `json:"from"`
	Through     string `json:"through"`
	LowestOn    string `json:"lowestOn"`
	LowestCash  USD    `json:"lowestCash"`
	PeakGap     USD    `json:"peakGap"`
	RecoveredOn string `json:"recoveredOn,omitempty"`
}

type CashReserve struct {
	From       string          `json:"from"`
	Through    string          `json:"through"`
	LowestOn   string          `json:"lowestOn"`
	LowestCash USD             `json:"lowestCash"`
	DaysBelow  int             `json:"daysBelow"`
	Breaches   []ReserveBreach `json:"breaches"`
}

// CashCalendar reports all calendar days. Reserve is present only for covered daily closes.
type CashCalendar struct {
	ThroughMonth string       `json:"throughMonth"`
	Month        string       `json:"month"`
	ReserveFloor USD          `json:"reserveFloor"`
	Days         []CashDay    `json:"days"`
	Reserve      *CashReserve `json:"reserve,omitempty"`
}

// ProjectCashCalendar evaluates a supplied schedule offline without opening a household.
func ProjectCashCalendar(ctx context.Context, q CashCalendarRequest) (CashCalendar, error) {
	if err := ctx.Err(); err != nil {
		return CashCalendar{}, err
	}
	p, err := cashSchedule(ctx, q.OpeningCash, q.Entries)
	if err != nil {
		return CashCalendar{}, err
	}
	return calendarFor(ctx, p, q.Month, q.ThroughMonth, q.ReserveFloor)
}

func cashSchedule(ctx context.Context, cash *DatedCash, schedule []Entry) (budget.Plan, error) {
	var opening *budget.Balance
	if cash != nil {
		opening = &budget.Balance{Date: cash.Date, Cents: cash.Amount.cents}
	}
	entries := make([]budget.Entry, len(schedule))
	for i, e := range schedule {
		entries[i] = e.budgetEntry()
	}
	return budget.CashSchedule(ctx, opening, entries)
}

// CashCalendarPeriod selects calendar months and a nonnegative day-end reserve floor.
type CashCalendarPeriod struct {
	Month        string `json:"month"`
	ThroughMonth string `json:"throughMonth,omitempty"`
	ReserveFloor USD    `json:"reserveFloor"`
}

// CashCalendar uses the saved household's schedules, card payments, transfers and confirmed closes.
func (h *Household) CashCalendar(ctx context.Context, period CashCalendarPeriod) (CashCalendar, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) (CashCalendar, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return CashCalendar{}, err
		}
		return calendarFor(ctx, p, period.Month, period.ThroughMonth, period.ReserveFloor)
	})
}

func calendarFor(ctx context.Context, p budget.Plan, month, throughMonth string, floor USD) (CashCalendar, error) {
	return calendarThrough(ctx, p, month, throughMonth, floor, "")
}

// cutoff is an optional inclusive last posting date within the final month.
func calendarThrough(ctx context.Context, p budget.Plan, month, throughMonth string, floor USD, cutoff string) (CashCalendar, error) {
	if err := ctx.Err(); err != nil {
		return CashCalendar{}, err
	}
	if floor.cents < 0 {
		return CashCalendar{}, contractjson.At("reserveFloor", errors.New("reserveFloor must be nonnegative"))
	}
	window, err := budget.ProjectCalendarWindow(ctx, p, month, throughMonth)
	if err != nil {
		return CashCalendar{}, err
	}
	if cutoff != "" {
		window.End, err = time.Parse(time.DateOnly, cutoff)
		if err != nil {
			return CashCalendar{}, err
		}
		window.Through = min(window.Through, cutoff)
	}
	out := CashCalendar{Month: month, ThroughMonth: window.End.Format("2006-01"), ReserveFloor: floor}
	cash := USDFromCents(window.Opening)
	if window.From != "" {
		out.Reserve = &CashReserve{From: window.From, Through: window.Through, Breaches: []ReserveBreach{}}
	}
	events := window.Events
	for day := window.Start; !day.After(window.End); day = day.AddDate(0, 0, 1) {
		if err := ctx.Err(); err != nil {
			return CashCalendar{}, err
		}
		d := CashDay{Date: day.Format(time.DateOnly), Postings: []CashPosting{}, ClosingSource: "unknown"}
		for len(events) > 0 && events[0].Date == d.Date {
			e := events[0]
			events = events[1:]
			amount := USDFromCents(e.Amount)
			d.Postings = append(d.Postings, CashPosting{e.ID, e.Name, e.Kind, amount})
			if e.Kind == "owned-transfer" {
				continue
			}
			if e.Kind == "expense" {
				d.NetChange, err = moneyDifference(d.NetChange, amount)
			} else {
				d.NetChange, err = addMoney(d.NetChange, amount)
			}
			if err != nil {
				return CashCalendar{}, err
			}
		}
		if out.Reserve != nil && d.Date >= window.From && d.Date <= window.Through {
			d.Opening = observed(&cash.cents)
			cash, err = addMoney(cash, d.NetChange)
			if err != nil {
				return CashCalendar{}, err
			}
			d.ClosingSource = "projected"
			if c, ok := window.Closes[d.Date]; ok {
				cash = USDFromCents(c.Actual)
				d.ClosingSource = "reconciled"
				d.Reconciliation = &BudgetReconciliation{USDFromCents(c.Projected), cash, USDFromCents(c.Variance)}
			}
			d.Closing = observed(&cash.cents)
			if err := out.Reserve.observe(d.Date, cash, floor); err != nil {
				return CashCalendar{}, err
			}
		}
		out.Days = append(out.Days, d)
	}
	closedThrough := ""
	for _, close := range p.Closes {
		closedThrough = max(closedThrough, close.Month)
	}
	out.calculateSpendingCapacity(closedThrough)
	return out, nil
}

// A purchase reduces each remaining close by the same amount. Walking back
// from the horizon finds the earliest lowest close for every possible purchase day.
func (c *CashCalendar) calculateSpendingCapacity(closedThrough string) {
	var low USD
	var date string
	for i := len(c.Days) - 1; i >= 0; i-- {
		day := &c.Days[i]
		closing, known := day.Closing.Value()
		if !known || day.Date[:7] <= closedThrough {
			break
		}
		if date == "" || closing.Cents() <= low.Cents() {
			low, date = closing, day.Date
		}
		var amount USD
		if low.cents > c.ReserveFloor.cents {
			amount = USDFromCents(low.cents - c.ReserveFloor.cents)
		}
		day.SpendingCapacity = &SpendingCapacity{Amount: amount, LimitingDate: date}
	}
}

func (r *CashReserve) observe(date string, cash, floor USD) error {
	if r.LowestOn == "" || cash.cents < r.LowestCash.cents {
		r.LowestCash = cash
		r.LowestOn = date
	}
	var open *ReserveBreach
	if n := len(r.Breaches); n > 0 && r.Breaches[n-1].RecoveredOn == "" {
		open = &r.Breaches[n-1]
	}
	if cash.cents >= floor.cents {
		if open != nil {
			open.RecoveredOn = date
		}
		return nil
	}
	r.DaysBelow++
	if open == nil {
		r.Breaches = append(r.Breaches, ReserveBreach{From: date})
		open = &r.Breaches[len(r.Breaches)-1]
	}
	open.Through = date
	if open.LowestOn == "" || cash.cents < open.LowestCash.cents {
		gap, err := moneyDifference(floor, cash)
		if err != nil {
			return err
		}
		open.LowestOn, open.LowestCash, open.PeakGap = date, cash, gap
	}
	return nil
}
