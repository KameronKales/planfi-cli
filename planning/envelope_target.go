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
	if !budget.ValidEnvelopeID(q.Category) {
		return EnvelopeTargetQuote{}, contractjson.At("category", errors.New("supply a lowercase envelope ID"))
	}
	if q.Target.Cents() < 0 {
		return EnvelopeTargetQuote{}, contractjson.At("target", errors.New("supply a nonnegative target balance"))
	}
	date, err := time.Parse(time.DateOnly, q.Date)
	if err != nil {
		return EnvelopeTargetQuote{}, contractjson.At("date", errors.New("supply YYYY-MM-DD"))
	}
	due, err := time.Parse(time.DateOnly, q.DueDate)
	if err != nil {
		return EnvelopeTargetQuote{}, contractjson.At("dueDate", errors.New("supply YYYY-MM-DD"))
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
				return empty, err
			}
		}
		committed, err := addMoney(out.Funded, out.CommittedNet)
		if err != nil {
			return empty, err
		}
		if committed.Cents() < q.Target.Cents() {
			out.Remaining, err = moneyDifference(q.Target, committed)
			if err != nil {
				return empty, err
			}
		}
		for d := date; d.Before(due); d = time.Date(d.Year(), d.Month()+1, 1, 0, 0, 0, 0, time.UTC) {
			out.Installments = append(out.Installments, EnvelopeInstallment{Date: d.Format(time.DateOnly)})
		}
		out.Opportunities = len(out.Installments)
		switch {
		case out.Remaining.Cents() == 0:
			out.Status = "funded"
			if out.Funded.Cents() < q.Target.Cents() {
				out.Status = "covered_by_commitments"
			}
		case out.Opportunities == 0:
			out.Status = "deadline_reached"
		default:
			out.Status = "funding_needed"
			count := int64(out.Opportunities)
			regular, extra := out.Remaining.Cents()/count, out.Remaining.Cents()%count
			for i := range out.Installments {
				cents := regular
				if int64(i) < extra {
					cents++
				}
				out.Installments[i].Amount = USDFromCents(cents)
			}
			first := out.Installments[0].Amount.Cents()
			out.AffordableNow = USDFromCents(min(free, first))
			out.ShortfallNow = USDFromCents(first - out.AffordableNow.Cents())
		}
		return out, nil
	})
}
