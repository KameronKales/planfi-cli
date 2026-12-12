package planning

import (
	"context"
	"errors"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

type CategorySpendingPlanRequest struct {
	Month    string `json:"month"`
	Category string `json:"category"`
}

type SaveCategorySpendingTargetRequest struct {
	Month    string   `json:"month"`
	Category string   `json:"category"`
	Target   *USD     `json:"target,omitempty"`
	Clear    bool     `json:"clear,omitempty"`
	Revision Revision `json:"revision,omitempty"`
}

type CategorySpendingPlanReport struct {
	Month            string   `json:"month"`
	Category         string   `json:"category"`
	Revision         Revision `json:"revision,omitempty"`
	Target           Balance  `json:"target"`
	NetPosted        USD      `json:"netPosted"`
	Variance         Balance  `json:"variance"`
	FundedAtMonthEnd Balance  `json:"fundedAtMonthEnd"`
	Basis            string   `json:"basis"`
}

func (q CategorySpendingPlanRequest) monthEnd() (string, error) {
	m, err := time.Parse("2006-01", q.Month)
	if err != nil || m.Year() < 1900 || m.Year() > 2199 {
		return "", contractjson.At("month", errors.New("supply YYYY-MM from 1900 through 2199"))
	}
	if !budget.ValidEnvelopeID(q.Category) {
		return "", contractjson.At("category", errors.New("supply a lowercase category ID"))
	}
	return m.AddDate(0, 1, -1).Format(time.DateOnly), nil
}

// SaveCategorySpendingTarget sets or clears a limit for one month and returns the
// updated report from the same transaction. Supply the current revision to edit.
func (h *Household) SaveCategorySpendingTarget(ctx context.Context, q SaveCategorySpendingTargetRequest) (CategorySpendingPlanReport, error) {
	req := CategorySpendingPlanRequest{Month: q.Month, Category: q.Category}
	end, err := req.monthEnd()
	if err != nil {
		return CategorySpendingPlanReport{}, err
	}
	if (q.Target != nil) == q.Clear {
		return CategorySpendingPlanReport{}, contractjson.Invalid(errors.New("supply either a nonnegative target or clear: true"))
	}
	if q.Clear && q.Revision == "" {
		return CategorySpendingPlanReport{}, contractjson.At("revision", errors.New("supply the current target revision to clear it"))
	}
	target := budget.SpendingTarget{Month: q.Month, Category: q.Category, Revision: q.Revision.String()}
	if q.Target != nil {
		if q.Target.Cents() < 0 {
			return CategorySpendingPlanReport{}, contractjson.At("target", errors.New("target must be nonnegative"))
		}
		target.Cents = q.Target.Cents()
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (CategorySpendingPlanReport, error) {
		if _, err := tx.Get(currencyKey("target", q.Month+"/"+q.Category)); err == nil {
			return CategorySpendingPlanReport{}, contractjson.At("target", errors.New("this month and category already have a native spending target"))
		} else if !errors.Is(err, household.ErrNotFound) {
			return CategorySpendingPlanReport{}, err
		}
		if err := budget.SaveSpendingTarget(ctx, tx, target, q.Clear); err != nil {
			return CategorySpendingPlanReport{}, err
		}
		return categorySpendingPlan(ctx, tx, req, end)
	})
}

// CategorySpendingPlan shows the target variance against observed activity. A
// category may be under its target while its funded envelope is overdrawn.
func (h *Household) CategorySpendingPlan(ctx context.Context, q CategorySpendingPlanRequest) (CategorySpendingPlanReport, error) {
	end, err := q.monthEnd()
	if err != nil {
		return CategorySpendingPlanReport{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (CategorySpendingPlanReport, error) {
		return categorySpendingPlan(ctx, tx, q, end)
	})
}

func categorySpendingPlan(ctx context.Context, tx household.Reader, q CategorySpendingPlanRequest, end string) (CategorySpendingPlanReport, error) {
	out := CategorySpendingPlanReport{Month: q.Month, Category: q.Category, Basis: "posted_to_date"}
	p, err := budget.Records(ctx, tx)
	if err != nil {
		return out, err
	}
	report, err := postedCategorySpending(p, q.Month)
	if err != nil {
		return out, err
	}
	for _, category := range report.Categories {
		if category.Category == q.Category {
			out.NetPosted = category.Net
			break
		}
	}
	for _, target := range p.SpendingTargets {
		if target.Month == q.Month && target.Category == q.Category {
			value := USDFromCents(target.Cents)
			difference, err := moneyDifference(value, out.NetPosted)
			if err != nil {
				return out, err
			}
			out.Target, out.Variance, out.Revision = KnownBalance(value), KnownBalance(difference), Revision(target.Revision)
			break
		}
	}
	if p.CashCovers(end) {
		envelopes, err := envelopeReport(ctx, p, end)
		if err != nil {
			return out, err
		}
		out.FundedAtMonthEnd = KnownBalance(envelopes.categoryBalance(q.Category))
	}
	return out, nil
}
