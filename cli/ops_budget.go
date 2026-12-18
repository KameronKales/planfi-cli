package cli

import (
	"context"
	"encoding/json"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.CashCalendarPeriod, planning.CashCalendar]("budget", "budget-calendar", "Read daily cash, dated postings and reserve breaches from one saved household.", "read"))
	registerOperation(operation[planning.BillVarianceRequest, planning.BillVarianceReport]("budget", "bill-variance", "Compare scheduled Budget bills against matched actual bank postings over one or more months, detecting unmatched recurring debits and price drift.", "read"))
	registerOperation(operation[monthRequest, planning.BudgetMonth]("budget", "budget-month", "Read scheduled calendar flows, covered balances and reconciliation.", "read"))
	registerOperation(operation[struct{}, planning.BudgetRecords]("budget", "list-budget-records", "Read opening cash, scheduled entries and their revisions.", "read"))
	registerOperation(deprecatedOperation[struct{}, planning.BudgetRecords]("budget", "budget-records", "list-budget-records", "Read opening cash, scheduled entries and their revisions.", "read"))
	registerOperation(operation[planning.InvestableSurplusRequest, planning.InvestableSurplusResult]("budget", "investable-surplus", "Quote a one-time transfer to a named brokerage through a chosen date, optionally capped by a funding account with the first feasible date for a target.", "read"))
	registerOperation(operation[planning.SpendingChoicesRequest, planning.SpendingChoicesResult]("budget", "compare-retirement-spending", "Compare annual spending options against every monthly cash reserve and spending requirement of one saved household scenario.", "read"))
	registerOperation(operation[planning.RetirementSpendingBaselineRequest, planning.RetirementSpendingBaselineResult]("budget", "retirement-spending-baseline", "Estimate annual retirement spending from named categories and reconciled bank accounts across complete months.", "read"))
	registerOperation(operation[planning.AccountCashRequest, planning.AccountCashForecast]("budget", "project-account-cash", "Project daily balances, transfers and reserve breaches by operating account.", "none"))
	registerOperation(operation[planning.CashCalendarRequest, planning.CashCalendar]("budget", "project-cash-calendar", "Project daily cash and reserve breaches from a supplied schedule.", "none"))
	registerOperation(operation[deleteEntryRequest, deletedEntry]("budget", "delete-entry", "Delete a scheduled Budget entry at its current revision.", "write"))
	registerOperation(operation[reconcileMonthRequest, planning.BudgetMonth]("budget", "reconcile-month", "Confirm or correct actual closing cash for a completed Budget month.", "write"))
	registerOperation(operation[entryRequest, revisionReceipt]("budget", "save-entry", "Create or revise a scheduled Budget entry.", "write"))
	registerOperation(operation[planning.BillOverrideRequest, revisionReceipt]("budget", "set-bill-override", "Replace or clear one month's amount for a recurring direct-cash Budget bill.", "write"))
	registerOperation(operation[cashRequest, revisionReceipt]("budget", "set-opening-cash", "Create or revise dated opening cash.", "write"))
	registerOperationDispatcher(dispatchBudgetOp)
	registerOperationSchema("save-entry", saveEntrySchema)
}

func recurringObligationMetaSchema() schema {
	out := objectSchema(schema{
		"linkedPropertyId": schema{
			"type":        "string",
			"pattern":     realEstateSlugPattern,
			"description": "Optional active real estate property ID linked to this recurring bill.",
		},
		"provider": schema{
			"type":        "string",
			"minLength":   1,
			"maxLength":   120,
			"pattern":     `\S`,
			"description": "Optional utility, HOA, tax, or service provider display name.",
		},
		"accountNumberLast4": schema{
			"type":        "string",
			"pattern":     obligationLast4Pattern,
			"description": "Optional last 4 ASCII digits of the utility or service account number.",
		},
		"autopay": schema{
			"type":        "boolean",
			"description": "Optional autopay enrollment status (true = autopay enabled, false = manual pay; omit when unrecorded).",
		},
		"paymentMethodRef": schema{
			"type":        "string",
			"pattern":     obligationPaymentMethodRefPattern,
			"description": "Optional funding source reference (account:<id> or card:<id>).",
		},
		"portalUrl": schema{
			"type":        "string",
			"format":      "uri",
			"maxLength":   2048,
			"pattern":     obligationPortalURLPattern,
			"description": "Optional HTTPS billing portal URL without embedded credentials.",
		},
		"notes": schema{
			"type":        "string",
			"maxLength":   1024,
			"description": "Optional non-sensitive operational notes (private keys, BIP-39 seed phrases, and secret material are rejected).",
		},
	})
	out["minProperties"] = 1
	return out
}

func saveEntrySchema(root schema, request bool) {
	if !request {
		return
	}
	entrySchema := root["properties"].(schema)["entry"].(schema)
	entrySchema["dependentSchemas"] = schema{
		"obligationMeta": schema{
			"properties": schema{
				"kind":      schema{"const": "expense"},
				"frequency": schema{"enum": []string{"weekly", "monthly", "quarterly", "annual"}},
			},
		},
	}
}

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
