package cli

import (
	"context"
	"time"

	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.SaveClosePolicyRequest, planning.VersionedEnvelope[planning.ClosePolicy]](
		"close",
		"save-close-policy",
		"Create, update, or re-adopt the singleton household ClosePolicy/v1 governing reportingTimezone, close calendar SLO boundaries, and A2 completeness scope with optimistic expectedRevision locking.",
		"write",
	))
	registerOperation(operation[planning.GetClosePolicyRequest, planning.VersionedEnvelope[planning.ClosePolicy]](
		"close",
		"get-close-policy",
		"Read the active singleton ClosePolicy envelope, or resolve its bi-temporal revision effective as of an optional YYYY-MM-DD civil date.",
		"read",
	))
	registerOperation(operation[planning.ArchiveClosePolicyRequest, planning.VersionedEnvelope[planning.ClosePolicy]](
		"close",
		"archive-close-policy",
		"Tombstone the active singleton ClosePolicy at its observed expectedRevision while preserving immutable revision history and audit-log provenance.",
		"write",
	))
	registerOperation(operation[planning.PreviewRestatementRequest, planning.PreviewRestatementResult](
		"close",
		"preview-restatement",
		"Deterministically preview late-arriving changes to a closed month and affected subsequent closed months with exact-cent GrossAccountDelta, single-counted cascade materiality, and optional standing-authorization evaluation.",
		"read",
	))
	registerOperation(operation[planning.RestateMonthRequest, planning.RestateMonthResult](
		"close",
		"restate-month",
		"Atomically persist linked N+1 MonthlyClose restatements across a drifted closed month and affected subsequent closed months while preserving prior revisions 1..N byte-for-byte identically.",
		"write",
	))
	registerOperation(operation[planning.MonthlyCloseSummaryRequest, planning.MonthlyCloseSummaryResult](
		"close",
		"monthly-close-summary",
		"Return a deterministic grounded MonthlyCloseSummary reusing C7 NetWorthBridge, budget status, C5 EvaluateMandate summary, A2 financial completeness summary, C7 HouseholdDeadlines, sorted open exceptions, optional PreviewRestatement, closed 6-state CloseSLO, and exact actionRequired/actionReasons.",
		"read",
	))
	registerOperation(operation[planning.RunAutonomousCycleRequest, planning.RunAutonomousCycleResult](
		"close",
		"run-autonomous-cycle",
		"Execute a synchronous, idempotent, pull-based 5-stage autonomous monthly close cycle (assess-source-coverage -> preview/reconcile-household -> monthly-close-status -> conditional close-month or preview/restate-month -> monthly-close-summary) with zero internal daemons, strict mode=ro dryRun, single-sampled host clock threading, and zero writes on clean idempotent re-runs.",
		"action-dependent",
	))

	registerOperationDispatcher(dispatchCloseAutonomousOp)
}

func dispatchCloseAutonomousOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "save-close-policy":
		var q planning.SaveClosePolicyRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveClosePolicy(ctx, time.Now().UTC(), q)
		})
		return res, err, true
	case "get-close-policy":
		var q planning.GetClosePolicyRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetClosePolicy(ctx, q)
		})
		return res, err, true
	case "archive-close-policy":
		var q planning.ArchiveClosePolicyRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveClosePolicy(ctx, time.Now().UTC(), q)
		})
		return res, err, true
	case "preview-restatement":
		var q planning.PreviewRestatementRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.PreviewRestatement(ctx, q)
		})
		return res, err, true
	case "restate-month":
		var q planning.RestateMonthRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.RestateMonth(ctx, q)
		})
		return res, err, true
	case "monthly-close-summary":
		var q planning.MonthlyCloseSummaryRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.MonthlyCloseSummary(ctx, q)
		})
		return res, err, true
	case "run-autonomous-cycle":
		var q planning.RunAutonomousCycleRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		opCtx := ctx
		if q.DryRun {
			opCtx = withReadOnlyHousehold(ctx)
		}
		res, err := withHousehold(opCtx, path, func(h *planning.Household) (any, error) {
			return h.RunAutonomousCycle(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
