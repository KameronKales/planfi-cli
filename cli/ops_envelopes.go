package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.EnvelopePrioritiesRequest, planning.EnvelopePrioritiesResult]("envelopes", "quote-envelope-priorities", "Split available household cash across dated envelope targets in the supplied priority order.", "read"))
	registerOperation(operation[planning.EnvelopeTargetRequest, planning.EnvelopeTargetQuote]("envelopes", "quote-envelope-target", "Quote monthly assignments from available cash to a category before a dated target.", "read"))
	registerOperation(operation[planning.SaveCategorySpendingTargetRequest, planning.CategorySpendingPlanReport]("envelopes", "save-category-spending-target", "Set or clear a monthly category spending target without assigning cash.", "write"))
	registerOperation(operation[planning.DeleteCategorySpendingTargetRequest, planning.CategorySpendingPlanReport]("envelopes", "delete-category-spending-target", "Delete a monthly category spending target at its observed revision.", "write"))
	registerOperation(operation[planning.CategorySpendingPlanRequest, planning.CategorySpendingPlanReport]("envelopes", "category-spending-plan", "Compare a monthly target with posted net spending and its month-end funded balance.", "read"))
	registerOperation(operation[planning.EnvelopeRequest, planning.EnvelopeReport]("envelopes", "category-envelopes", "Read household cash, unassigned cash and category balances as of a date.", "read"))
	registerOperation(operation[planning.CategoryMove, planning.EnvelopeReport]("envelopes", "move-category-funds", "Assign available cash, release it or move it between categories without a bank posting.", "write"))
	registerOperation(operation[planning.CategorySpendingRequest, planning.CategorySpendingReport]("envelopes", "category-spending", "Reconcile posted purchases, refunds and net spending by category for one month.", "read"))
	registerOperationDispatcher(dispatchEnvelopeOp)
}

func dispatchEnvelopeOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "quote-envelope-priorities":
		var q planning.EnvelopePrioritiesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.QuoteEnvelopePriorities(ctx, q) })
		return res, err, true
	case "quote-envelope-target":
		var q planning.EnvelopeTargetRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.QuoteEnvelopeTarget(ctx, q) })
		return res, err, true
	case "delete-category-spending-target":
		var q planning.DeleteCategorySpendingTargetRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.DeleteCategorySpendingTarget(ctx, q) })
		return res, err, true
	case "save-category-spending-target":
		var q planning.SaveCategorySpendingTargetRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveCategorySpendingTarget(ctx, q) })
		return res, err, true
	case "category-spending-plan":
		var q planning.CategorySpendingPlanRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CategorySpendingPlan(ctx, q) })
		return res, err, true
	case "category-envelopes":
		var q planning.EnvelopeRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CategoryEnvelopes(ctx, q) })
		return res, err, true
	case "move-category-funds":
		var q planning.CategoryMove
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.MoveCategoryFunds(ctx, q) })
		return res, err, true
	case "category-spending":
		var q planning.CategorySpendingRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CategorySpending(ctx, q) })
		return res, err, true
	default:
		return nil, nil, false
	}
}
