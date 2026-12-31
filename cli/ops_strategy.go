package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.ExtractCandidateActionsRequest, planning.ExtractCandidateActionsResult](
		"scenarios",
		"extract-candidate-actions",
		"Extract read-only, single-snapshot CandidateFinancialAction/v1 items from OpportunityBrief and EvaluateGoalFeasibility encoded via generic plain-data effects with zero storage writes.",
		"read",
	))
	registerOperation(operation[planning.EvaluateCompositeStrategiesRequest, planning.EvaluateCompositeStrategiesResult](
		"scenarios",
		"evaluate-composite-strategies",
		"Evaluate one or more competing CompositeStrategy/v1 bundles inside one read-only snapshot for joint resource conservation, statutory/caller bucket caps, non-additive federal ordinary tax stacking, mandate compliance, goal impacts, tradeoffs, optional C6 DecisionRecord drafts, and a bound StrategyEvaluationReceipt/v1.",
		"read",
	))
	registerOperation(operation[planning.CheckStrategyStalenessRequest, planning.CheckStrategyStalenessResult](
		"scenarios",
		"check-strategy-staleness",
		"Verify a StrategyEvaluationReceipt/v1 fail-closed against the current household snapshot and civil date (recomputing integrityDigest, actionCatalogDigest, and strategyDigests before checking bound revisions, drift, and optional feasibility re-evaluation) with zero storage writes.",
		"read",
	))
	registerOperation(operation[planning.GenerateCandidateStrategiesRequest, planning.GenerateCandidateStrategiesResult](
		"scenarios",
		"generate-candidate-strategies",
		"Generate bounded deterministic composite strategies from extracted household opportunities and optional caller customActions/customStrategies inside one read-only snapshot (256-combination hard ceiling, optimalityClaim bounded_enumerated_candidates_only, explicit rankingBasis and searchSpaceSummary) reusing evaluateCompositeStrategiesTx verbatim with zero storage writes.",
		"read",
	))

	registerOperationDispatcher(dispatchStrategyOp)
}

func dispatchStrategyOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "extract-candidate-actions":
		var q planning.ExtractCandidateActionsRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ExtractCandidateActions(ctx, q)
		})
		return res, err, true
	case "evaluate-composite-strategies":
		var q planning.EvaluateCompositeStrategiesRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.EvaluateCompositeStrategies(ctx, q)
		})
		return res, err, true
	case "check-strategy-staleness":
		var q planning.CheckStrategyStalenessRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.CheckStrategyStaleness(ctx, q)
		})
		return res, err, true
	case "generate-candidate-strategies":
		var q planning.GenerateCandidateStrategiesRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GenerateCandidateStrategies(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
