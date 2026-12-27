package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.ArchiveEvidenceRefRequest, planning.VersionedEnvelope[planning.EvidenceRef]](
		"evidence",
		"archive-evidence-ref",
		"Tombstone an active field-level EvidenceRef/v1 envelope at its observed expectedRevision while preserving immutable revision history for bi-temporal replay and audit-log inspection.",
		"write",
	))
	registerOperation(operation[planning.AssessEvidenceConflictsRequest, planning.AssessEvidenceConflictsResult](
		"evidence",
		"assess-evidence-conflicts",
		"Evaluate active field-level evidence across the 7-state taxonomy, multi-source disagreements, A1 SourceRecord projections, and DocumentRef SHA-256 drift inside one read-only snapshot with zero model-confidence weight.",
		"read",
	))
	registerOperation(operation[planning.DiscoverMissingEvidenceRequest, planning.DiscoverMissingEvidenceResult](
		"evidence",
		"discover-missing-evidence",
		"Discover missing, unverified, conflicting, or stale financial evidence across up to 6 household planning scopes inside one read-only, URI-free, PII-free snapshot.",
		"read",
	))
	registerOperation(operation[planning.GetEvidenceRefRequest, planning.VersionedEnvelope[planning.EvidenceRef]](
		"evidence",
		"get-evidence-ref",
		"Read one active EvidenceRef/v1 envelope by canonical ID, or resolve its bi-temporal revision effective as of an optional YYYY-MM-DD civil date.",
		"read",
	))
	registerOperation(operation[planning.GetExtractionIntakeRequest, planning.VersionedEnvelope[planning.ExtractionIntake]](
		"evidence",
		"get-extraction-intake",
		"Read one active ExtractionIntake/v1 envelope by canonical ID, or resolve its bi-temporal revision effective as of an optional YYYY-MM-DD civil date.",
		"read",
	))
	registerOperation(operation[planning.IntakeDocumentExtractionRequest, planning.IntakeDocumentExtractionResult](
		"evidence",
		"intake-document-extraction",
		"Validate (dryRun) or atomically persist a provider-independent ExtractionIntake/v1 batch across 8 document profiles as strictly unverified_extraction EvidenceRefs with optional C6 ChangeProposal staging and A1 dry-run preview.",
		"write",
	))
	registerOperation(operation[planning.ListEvidenceRefsRequest, []planning.VersionedEnvelope[planning.EvidenceRef]](
		"evidence",
		"list-evidence-refs",
		"List active EvidenceRef/v1 envelopes sorted deterministically by targetRef, fieldPath, effectiveDate, and ID, optionally filtered by target, fieldPath, document, dataSource, intake, qualityState, verificationStatus, and bi-temporal asOf.",
		"read",
	))
	registerOperation(operation[planning.ListExtractionIntakesRequest, []planning.VersionedEnvelope[planning.ExtractionIntake]](
		"evidence",
		"list-extraction-intakes",
		"List active ExtractionIntake/v1 envelopes ordered by ascending ID, optionally filtered by documentRefId, documentProfile, dataSourceId, completeness, and bi-temporal asOf.",
		"read",
	))
	registerOperation(operation[planning.ResolveEvidenceConflictRequest, planning.ResolveEvidenceConflictResult](
		"evidence",
		"resolve-evidence-conflict",
		"Atomically resolve an active field-level evidence conflict by A1 authority precedence or explicit human approval using expectedRevisions optimistic locking, optionally staging a linked C6 ChangeProposal.",
		"write",
	))
	registerOperation(operation[planning.SaveEvidenceRefRequest, planning.VersionedEnvelope[planning.EvidenceRef]](
		"evidence",
		"save-evidence-ref",
		"Create or replace a versioned field-level EvidenceRef/v1 envelope with canonical exact typed values, DocumentRef SHA-256 snapshotting, deterministic evidenceDigest, optimistic expectedRevision locking, and offline secret rejection.",
		"write",
	))
	registerOperation(operation[planning.VerifyEvidenceRefRequest, planning.VersionedEnvelope[planning.EvidenceRef]](
		"evidence",
		"verify-evidence-ref",
		"Record an explicit human verify or reject decision against an active EvidenceRef/v1 envelope with optional qualityState promotion and optimistic expectedRevision locking.",
		"write",
	))

	registerOperationDispatcher(dispatchEvidenceOp)
}

func dispatchEvidenceOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "archive-evidence-ref":
		var q planning.ArchiveEvidenceRefRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveEvidenceRef(ctx, q)
		})
		return res, err, true
	case "assess-evidence-conflicts":
		var q planning.AssessEvidenceConflictsRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.AssessEvidenceConflicts(ctx, q)
		})
		return res, err, true
	case "discover-missing-evidence":
		var q planning.DiscoverMissingEvidenceRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.DiscoverMissingEvidence(ctx, q)
		})
		return res, err, true
	case "get-evidence-ref":
		var q planning.GetEvidenceRefRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetEvidenceRef(ctx, q)
		})
		return res, err, true
	case "get-extraction-intake":
		var q planning.GetExtractionIntakeRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetExtractionIntake(ctx, q)
		})
		return res, err, true
	case "intake-document-extraction":
		var q planning.IntakeDocumentExtractionRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		opCtx := ctx
		if q.DryRun {
			opCtx = withReadOnlyHousehold(ctx)
		}
		res, err := withHousehold(opCtx, path, func(h *planning.Household) (any, error) {
			return h.IntakeDocumentExtraction(ctx, q)
		})
		return res, err, true
	case "list-evidence-refs":
		var q planning.ListEvidenceRefsRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListEvidenceRefs(ctx, q)
		})
		return res, err, true
	case "list-extraction-intakes":
		var q planning.ListExtractionIntakesRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListExtractionIntakes(ctx, q)
		})
		return res, err, true
	case "resolve-evidence-conflict":
		var q planning.ResolveEvidenceConflictRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ResolveEvidenceConflict(ctx, q)
		})
		return res, err, true
	case "save-evidence-ref":
		var q planning.SaveEvidenceRefRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveEvidenceRef(ctx, q)
		})
		return res, err, true
	case "verify-evidence-ref":
		var q planning.VerifyEvidenceRefRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.VerifyEvidenceRef(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
