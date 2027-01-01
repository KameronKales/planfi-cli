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
	default:
		return nil, nil, false
	}
}
