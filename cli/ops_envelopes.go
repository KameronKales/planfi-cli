package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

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
