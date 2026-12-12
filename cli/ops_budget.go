package cli

import (
	"context"
	"encoding/json"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

type cashRequest struct {
	Date     string            `json:"date"`
	Amount   planning.USD      `json:"amount"`
	Revision planning.Revision `json:"revision,omitempty"`
}

type deletedEntry struct {
	ID string `json:"id"`
}

type deleteEntryRequest struct {
	ID       string            `json:"id"`
	Revision planning.Revision `json:"revision"`
}

type reconcileMonthRequest struct {
	Month    string            `json:"month"`
	Actual   planning.USD      `json:"actual"`
	Revision planning.Revision `json:"revision,omitempty"`
}

type entryRequest struct {
	Entry    planning.Entry    `json:"entry"`
	Revision planning.Revision `json:"revision,omitempty"`
}

type monthRequest struct {
	Month string `json:"month"`
}

type revisionReceipt struct {
	Revision planning.Revision `json:"revision"`
}

func dispatchBudgetOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "project-account-cash":
		var q planning.AccountCashRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := planning.ProjectAccountCash(ctx, q)
		return res, err, true
	case "project-cash-calendar":
		var q planning.CashCalendarRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := planning.ProjectCashCalendar(ctx, q)
		return res, err, true
	case "budget-calendar":
		var q planning.CashCalendarPeriod
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CashCalendar(ctx, q) })
		return res, err, true
	case "list-budget-records", "budget-records":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.BudgetRecords(ctx) })
		return res, err, true
	case "bill-variance":
		var q planning.BillVarianceRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.BillVariance(ctx, q) })
		return res, err, true
	case "budget-month":
		var q monthRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.MonthlyBudget(ctx, q.Month) })
		return res, err, true
	case "set-bill-override":
		var q planning.BillOverrideRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			r, err := h.SetBillOverride(ctx, q)
			return revisionReceipt{r}, err
		})
		return res, err, true
	case "set-opening-cash":
		var q cashRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			r, err := h.SetOpeningCash(ctx, q.Date, q.Amount, q.Revision)
			return revisionReceipt{r}, err
		})
		return res, err, true
	case "delete-entry":
		var q deleteEntryRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return deletedEntry{q.ID}, h.DeleteEntry(ctx, q.ID, q.Revision)
		})
		return res, err, true
	case "reconcile-month":
		var q reconcileMonthRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ReconcileMonth(ctx, q.Month, q.Actual, q.Revision) })
		return res, err, true
	case "save-entry":
		var q entryRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			r, err := h.SaveEntry(ctx, q.Entry, q.Revision)
			if _, ok := planning.InputPointer(err); ok {
				err = contractjson.At("entry", err)
			}
			return revisionReceipt{r}, err
		})
		return res, err, true
	case "investable-surplus":
		var q planning.InvestableSurplusRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.InvestableSurplus(ctx, q) })
		return res, err, true
	case "compare-retirement-spending":
		var q planning.SpendingChoicesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CompareRetirementSpending(ctx, q) })
		return res, err, true
	case "retirement-spending-baseline":
		var q planning.RetirementSpendingBaselineRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.RetirementSpendingBaseline(ctx, q) })
		return res, err, true
	default:
		return nil, nil, false
	}
}
