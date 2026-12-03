package planning

import (
	"context"
	"errors"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// EnvelopeTargetRequest quotes a balance to be funded strictly before DueDate.
type EnvelopeTargetRequest struct {
	Date     string `json:"date"`
	Category string `json:"category"`
	Target   USD    `json:"target"`
	DueDate  string `json:"dueDate"`
}

type EnvelopeInstallment struct {
	Date   string `json:"date"`
	Amount USD    `json:"amount"`
}

type EnvelopeTargetQuote struct {
	Date           string                `json:"date"`
	Category       string                `json:"category"`
	Target         USD                   `json:"target"`
	DueDate        string                `json:"dueDate"`
	CommittedNet   USD                   `json:"committedNet"`
	Funded         USD                   `json:"funded"`
	Remaining      USD                   `json:"remaining"`
	Opportunities  int                   `json:"opportunities"`
	Installments   []EnvelopeInstallment `json:"installments"`
	AvailableToday USD                   `json:"availableToday"`
	AffordableNow  USD                   `json:"affordableNow"`
	ShortfallNow   USD                   `json:"shortfallNow"`
	Status         string                `json:"status"`
}

// QuoteEnvelopeTarget reads a single household snapshot. A household can fund the
// envelope on the review date and on each following month start before the deadline.
func (h *Household) QuoteEnvelopeTarget(ctx context.Context, q EnvelopeTargetRequest) (EnvelopeTargetQuote, error) {
	date, due, err := targetDates(q)
	if err != nil {
		return EnvelopeTargetQuote{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (EnvelopeTargetQuote, error) {
		var empty EnvelopeTargetQuote
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		report, err := envelopeReport(ctx, p, q.Date)
		if err != nil {
			return empty, err
		}
		free, _, err := laterAssignmentLimit(ctx, p, q.Date, "", report.assignmentCapacity("", q.Category))
		if err != nil {
			return empty, err
		}
		return calculateTarget(q, date, due, p, report, free, true)
	})
}

func targetDates(q EnvelopeTargetRequest) (time.Time, time.Time, error) {
	if !budget.ValidEnvelopeID(q.Category) {
		return time.Time{}, time.Time{}, contractjson.At("category", errors.New("supply a lowercase envelope ID"))
	}
	if q.Target.Cents() < 0 {
		return time.Time{}, time.Time{}, contractjson.At("target", errors.New("supply a nonnegative target balance"))
	}
	date, err := time.Parse(time.DateOnly, q.Date)
	if err != nil {
		return time.Time{}, time.Time{}, contractjson.At("date", errors.New("supply YYYY-MM-DD"))
	}
	due, err := time.Parse(time.DateOnly, q.DueDate)
	if err != nil {
		return time.Time{}, time.Time{}, contractjson.At("dueDate", errors.New("supply YYYY-MM-DD"))
	}
	return date, due, nil
}

// calculateTarget evaluates one deadline against an existing household snapshot.
// A priority quote only needs this installment, whereas a single target exposes every date.
func calculateTarget(q EnvelopeTargetRequest, date, due time.Time, p budget.Plan, report EnvelopeReport, free int64, includeSchedule bool) (EnvelopeTargetQuote, error) {
	var err error
	out := EnvelopeTargetQuote{Date: q.Date, Category: q.Category, Target: q.Target, DueDate: q.DueDate, Funded: report.categoryBalance(q.Category), AvailableToday: USDFromCents(free), Installments: []EnvelopeInstallment{}}
	// Existing dated assignments into or out of this category are already agreed.
	// Reserve their cash once, and do not propose them again.
	for _, move := range p.EnvelopeMoves {
		if move.Date <= q.Date || move.Date >= q.DueDate {
			continue
		}
		switch q.Category {
		case move.To:
			out.CommittedNet, err = addMoney(out.CommittedNet, USDFromCents(move.Cents))
		case move.From:
			out.CommittedNet, err = moneyDifference(out.CommittedNet, USDFromCents(move.Cents))
		}
		if err != nil {
			return EnvelopeTargetQuote{}, err
		}
	}
	committed, err := addMoney(out.Funded, out.CommittedNet)
	if err != nil {
		return EnvelopeTargetQuote{}, err
	}
	if committed.Cents() < q.Target.Cents() {
		out.Remaining, err = moneyDifference(q.Target, committed)
		if err != nil {
			return EnvelopeTargetQuote{}, err
		}
	}
	if date.Before(due) {
		out.Opportunities = (due.Year()-date.Year())*12 + int(due.Month()-date.Month())
		if due.Day() > 1 {
			out.Opportunities++
		}
	}
	count := int64(out.Opportunities)
	switch {
	case out.Remaining.Cents() == 0:
		out.Status = "funded"
		if out.Funded.Cents() < q.Target.Cents() {
			out.Status = "covered_by_commitments"
		}
	case count == 0:
		out.Status = "deadline_reached"
	default:
		out.Status = "funding_needed"
	}
	if count > 0 {
		regular, extra := out.Remaining.Cents()/count, out.Remaining.Cents()%count
		first := regular
		if extra > 0 {
			first++
		}
		out.AffordableNow = USDFromCents(min(free, first))
		out.ShortfallNow = USDFromCents(first - out.AffordableNow.Cents())
		if includeSchedule {
			for i, d := int64(0), date; i < count; i, d = i+1, time.Date(d.Year(), d.Month()+1, 1, 0, 0, 0, 0, time.UTC) {
				amount := regular
				if i < extra {
					amount++
				}
				out.Installments = append(out.Installments, EnvelopeInstallment{Date: d.Format(time.DateOnly), Amount: USDFromCents(amount)})
			}
		}
	}
	return out, nil
}
