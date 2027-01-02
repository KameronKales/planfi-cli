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
	default:
		return nil, nil, false
	}
}
