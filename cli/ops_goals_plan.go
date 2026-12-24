package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.SaveBaselinePlanRequest, planning.VersionedEnvelope[planning.BaselineFinancialPlan]](
		"goals",
		"save-baseline-plan",
		"Create, replace, or monotonically re-adopt a versioned BaselineFinancialPlan/v1 envelope separating authoritative observation bindings from forward assumptions, with optimistic expectedRevision locking and offline secret rejection.",
		"write",
	))
	registerOperation(operation[planning.GetBaselinePlanRequest, planning.VersionedEnvelope[planning.BaselineFinancialPlan]](
		"goals",
		"get-baseline-plan",
		"Read a BaselineFinancialPlan/v1 envelope (resolving planId, active default, or the sole active plan), either the current active revision or a bi-temporal asOf snapshot.",
		"read",
	))
	registerOperation(operation[planning.ListBaselinePlanRevisionsRequest, []planning.VersionedEnvelope[planning.BaselineFinancialPlan]](
		"goals",
		"list-baseline-plan-revisions",
		"List the full append-only revision history for one BaselineFinancialPlan/v1 in ascending revision order.",
		"read",
	))
	registerOperation(operation[planning.ArchiveBaselinePlanRequest, planning.VersionedEnvelope[planning.BaselineFinancialPlan]](
		"goals",
		"archive-baseline-plan",
		"Tombstone an active BaselineFinancialPlan/v1 at its observed expectedRevision while preserving immutable revision history for bi-temporal replay and monotonic re-adoption.",
		"write",
	))
	registerOperation(operation[planning.EvaluateBaselinePlanRequest, planning.BaselinePlanEvaluationResult](
		"goals",
		"evaluate-baseline-plan",
		"Materialize a maintained BaselineFinancialPlan/v1 against authoritative household observations as of asOf inside one read-only snapshot without mutating plan revisions or assumptions, emitting staleness diagnostics and a reproducible revision-linked BaselinePlanReceipt.",
		"read",
	))
	registerOperation(operation[planning.EvaluateGoalFeasibilityRequest, planning.GoalFeasibilityResult](
		"goals",
		"evaluate-goal-feasibility",
		"Deterministically evaluate competing HouseholdGoal/v1 targets against a maintained BaselineFinancialPlan/v1 inside one read-only snapshot, computing exact-cent funding progress, shared-source 10000-bps caps, monthly capacity contention, dependency shortfalls, optional life-event shock shifts, and assumption sensitivity.",
		"read",
	))

	registerOperationDispatcher(dispatchGoalsPlanOp)
}

func dispatchGoalsPlanOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "save-baseline-plan":
		var q planning.SaveBaselinePlanRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveBaselinePlan(ctx, q)
		})
		return res, err, true
	case "get-baseline-plan":
		var q planning.GetBaselinePlanRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetBaselinePlan(ctx, q)
		})
		return res, err, true
	case "list-baseline-plan-revisions":
		var q planning.ListBaselinePlanRevisionsRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListBaselinePlanRevisions(ctx, q)
		})
		return res, err, true
	case "archive-baseline-plan":
		var q planning.ArchiveBaselinePlanRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveBaselinePlan(ctx, q)
		})
		return res, err, true
	case "evaluate-baseline-plan":
		var q planning.EvaluateBaselinePlanRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.EvaluateBaselinePlan(ctx, q)
		})
		return res, err, true
	case "evaluate-goal-feasibility":
		var q planning.EvaluateGoalFeasibilityRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.EvaluateGoalFeasibility(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
