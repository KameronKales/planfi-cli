package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.SaveStandingAuthorizationRequest, planning.VersionedEnvelope[planning.StandingAuthorization]](
		"governance",
		"save-standing-authorization",
		"Create or monotonically narrow a versioned household StandingAuthorization/v1 grant with closed 8-class exact-cent materiality limits, terminal revocation semantics, and optimistic expectedRevision locking.",
		"write",
	))
	registerOperation(operation[planning.GetStandingAuthorizationRequest, planning.VersionedEnvelope[planning.StandingAuthorization]](
		"governance",
		"get-standing-authorization",
		"Read one active StandingAuthorization envelope by canonical ID, or resolve its bi-temporal revision effective as of an optional YYYY-MM-DD civil date.",
		"read",
	))
	registerOperation(operation[planning.ListStandingAuthorizationsRequest, []planning.VersionedEnvelope[planning.StandingAuthorization]](
		"governance",
		"list-standing-authorizations",
		"List StandingAuthorization envelopes ordered by ascending ID, optionally filtered by actorId, operationClass, includeRevoked, and bi-temporal asOf civil date.",
		"read",
	))
	registerOperation(operation[planning.RevokeStandingAuthorizationRequest, planning.VersionedEnvelope[planning.StandingAuthorization]](
		"governance",
		"revoke-standing-authorization",
		"Terminally revoke an active StandingAuthorization grant at its observed expectedRevision while preserving immutable revision history and audit-log provenance.",
		"write",
	))
	registerOperation(operation[planning.EvaluateAuthorizationRequest, planning.EvaluateAuthorizationResult](
		"governance",
		"evaluate-authorization",
		"Deterministically evaluate standing-authorization eligibility across all 6 precedence levels (registry/prohibitions, snapshot/proposal drift, grant lifecycle/scope, evidence/completeness, per-class exact-cent materiality, and authorized) inside one read-only snapshot.",
		"read",
	))

	registerOperationDispatcher(dispatchStandingAuthOp)
}

func dispatchStandingAuthOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "save-standing-authorization":
		var q planning.SaveStandingAuthorizationRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveStandingAuthorization(ctx, q)
		})
		return res, err, true
	case "get-standing-authorization":
		var q planning.GetStandingAuthorizationRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetStandingAuthorization(ctx, q)
		})
		return res, err, true
	case "list-standing-authorizations":
		var q planning.ListStandingAuthorizationsRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListStandingAuthorizations(ctx, q)
		})
		return res, err, true
	case "revoke-standing-authorization":
		var q planning.RevokeStandingAuthorizationRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.RevokeStandingAuthorization(ctx, q)
		})
		return res, err, true
	case "evaluate-authorization":
		var q planning.EvaluateAuthorizationRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.EvaluateAuthorization(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
