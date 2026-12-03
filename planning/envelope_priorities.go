package planning

import (
	"context"
	"errors"
	"math"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// EnvelopeGoal is a desired category balance strictly before a deadline.
type EnvelopeGoal struct {
	Category string `json:"category"`
	Target   USD    `json:"target"`
	DueDate  string `json:"dueDate"`
}

func (g *EnvelopeGoal) UnmarshalJSON(raw []byte) error {
	type wire EnvelopeGoal
	return contractjson.Object(raw, (*wire)(g))
}

type EnvelopePrioritiesRequest struct {
	Date    string         `json:"date"`
	Targets []EnvelopeGoal `json:"targets"` // First item has highest priority.
}

type EnvelopePriorityItem struct {
	Category     string `json:"category"`
	DueDate      string `json:"dueDate"`
	Target       USD    `json:"target"`
	Funded       USD    `json:"funded"`
	CommittedNet USD    `json:"committedNet"`
	RequiredNow  USD    `json:"requiredNow"`
	Proposed     USD    `json:"proposed"`
	Shortfall    USD    `json:"shortfall"`
	Status       string `json:"status"`
}

type EnvelopePrioritiesResult struct {
	Date           string                 `json:"date"`
	Items          []EnvelopePriorityItem `json:"items"`
	TotalRequired  USD                    `json:"totalRequired"`
	TotalProposed  USD                    `json:"totalProposed"`
	TotalShortfall USD                    `json:"totalShortfall"`
}

// QuoteEnvelopePriorities divides today's assignable cash among dated goals in the
// caller's order. Its proposed moves may be posted in that order if the ledger is unchanged.
func (h *Household) QuoteEnvelopePriorities(ctx context.Context, q EnvelopePrioritiesRequest) (EnvelopePrioritiesResult, error) {
	var empty EnvelopePrioritiesResult
	if len(q.Targets) == 0 {
		return empty, contractjson.At("targets", errors.New("supply at least one dated category target in priority order"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (EnvelopePrioritiesResult, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		report, err := envelopeReport(ctx, p, q.Date)
		if err != nil {
			return empty, err
		}
		// Every proposed assignment reduces later unassigned balances by the same
		// amount. Reserve the lowest balance on a previously committed move date.
		future, _, err := laterAssignmentLimit(ctx, p, q.Date, "", math.MaxInt64)
		if err != nil {
			return empty, err
		}
		result := EnvelopePrioritiesResult{Date: q.Date}
		seen := make(map[string]bool, len(q.Targets))
		for i, goal := range q.Targets {
			if err := ctx.Err(); err != nil {
				return empty, err
			}
			target := EnvelopeTargetRequest{Date: q.Date, Category: goal.Category, Target: goal.Target, DueDate: goal.DueDate}
			date, due, err := targetDates(target)
			if err != nil {
				return empty, atItem("targets", i, err)
			}
			if seen[goal.Category] {
				return empty, atItem("targets", i, contractjson.At("category", errors.New("each category can have one target in this quote")))
			}
			seen[goal.Category] = true
			free := min(future, report.assignmentCapacity("", goal.Category))
			quote, err := calculateTarget(target, date, due, p, report, free, false)
			if err != nil {
				return empty, atItem("targets", i, err)
			}
			proposed := quote.AffordableNow.Cents()
			required, err := addMoney(quote.AffordableNow, quote.ShortfallNow)
			if err != nil {
				return empty, err
			}
			result.TotalRequired, err = addMoney(result.TotalRequired, required)
			if err != nil {
				return empty, err
			}
			result.TotalProposed, err = addMoney(result.TotalProposed, quote.AffordableNow)
			if err != nil {
				return empty, err
			}
			result.Items = append(result.Items, EnvelopePriorityItem{Category: goal.Category, DueDate: goal.DueDate, Target: goal.Target, Funded: quote.Funded, CommittedNet: quote.CommittedNet, RequiredNow: required, Proposed: quote.AffordableNow, Shortfall: quote.ShortfallNow, Status: quote.Status})
			future -= proposed
			report.Unassigned = USDFromCents(report.Unassigned.Cents() - proposed)
			// Covering a deficit reclassifies past spending. Only money above
			// zero creates a new positive reserve that uses available cash.
			newReserve := proposed
			if balance := quote.Funded.Cents(); balance < 0 {
				newReserve = max(0, balance+proposed)
			}
			report.AvailableToAssign = USDFromCents(report.AvailableToAssign.Cents() - newReserve)
		}
		result.TotalShortfall = USDFromCents(result.TotalRequired.Cents() - result.TotalProposed.Cents())
		return result, nil
	})
}
