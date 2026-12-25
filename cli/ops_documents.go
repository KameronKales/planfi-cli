package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.SaveDocumentRefRequest, planning.VersionedEnvelope[planning.DocumentRef]](
		"documents",
		"save-document-ref",
		"Create or replace a versioned local document reference (portable file:/// URI, SHA-256 digest, dates, and canonical AssetRef links) with optimistic expectedRevision locking.",
		"write",
	))
	registerOperation(operation[planning.GetDocumentRefRequest, planning.VersionedEnvelope[planning.DocumentRef]](
		"documents",
		"get-document-ref",
		"Read one active document reference envelope by stable ID.",
		"read",
	))
	registerOperation(operation[planning.ListDocumentRefsRequest, []planning.VersionedEnvelope[planning.DocumentRef]](
		"documents",
		"list-document-refs",
		"List active document reference envelopes ordered by ascending ID, filtered conjunctively by optional exact canonical AssetRef link and/or 4-digit taxYear, hiding tombstoned records.",
		"read",
	))
	registerOperation(operation[planning.ArchiveDocumentRefRequest, planning.VersionedEnvelope[planning.DocumentRef]](
		"documents",
		"archive-document-ref",
		"Tombstone an active document reference at its observed revision while preserving immutable revision history and reserving its ID.",
		"write",
	))

	registerOperation(operation[planning.SaveAdvisorContactRequest, planning.VersionedEnvelope[planning.AdvisorContact]](
		"documents",
		"save-advisor-contact",
		"Create or replace a versioned trusted advisor contact (CPA, estate attorney, insurance, advisor, or HR) with optimistic expectedRevision locking.",
		"write",
	))
	registerOperation(operation[planning.GetAdvisorContactRequest, planning.VersionedEnvelope[planning.AdvisorContact]](
		"documents",
		"get-advisor-contact",
		"Read one active advisor contact envelope by stable ID.",
		"read",
	))
	registerOperation(operation[planning.ListAdvisorContactsRequest, []planning.VersionedEnvelope[planning.AdvisorContact]](
		"documents",
		"list-advisor-contacts",
		"List active advisor contact envelopes ordered by ascending ID, optionally filtered by role and/or canonical AssetRef link, hiding tombstoned records.",
		"read",
	))
	registerOperation(operation[planning.ArchiveAdvisorContactRequest, planning.VersionedEnvelope[planning.AdvisorContact]](
		"documents",
		"archive-advisor-contact",
		"Tombstone an active advisor contact at its observed revision while preserving immutable revision history and reserving its ID.",
		"write",
	))

	registerOperation(operation[planning.CheckDocumentsRequest, planning.CheckDocumentsResult](
		"documents",
		"check-documents",
		"Deterministically evaluate a dated core-document checklist (current, unverified, expired, missing, or unknown_target) in a read-only snapshot without filesystem I/O.",
		"read",
	))
	registerOperation(operation[planning.AuditLogRequest, planning.AuditLogResult](
		"documents",
		"audit-log",
		"Query metadata-only immutable revision envelopes across covered household domains with conjunctive filters and cursor pagination in a read-only snapshot.",
		"read",
	))

	registerOperationDispatcher(dispatchDocumentsOp)
}

func dispatchDocumentsOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "save-document-ref":
		var q planning.SaveDocumentRefRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveDocumentRef(ctx, q)
		})
		return res, err, true
	case "get-document-ref":
		var q planning.GetDocumentRefRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetDocumentRef(ctx, q)
		})
		return res, err, true
	case "list-document-refs":
		var q planning.ListDocumentRefsRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListDocumentRefs(ctx, q)
		})
		return res, err, true
	case "archive-document-ref":
		var q planning.ArchiveDocumentRefRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveDocumentRef(ctx, q)
		})
		return res, err, true
	case "save-advisor-contact":
		var q planning.SaveAdvisorContactRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveAdvisorContact(ctx, q)
		})
		return res, err, true
	case "get-advisor-contact":
		var q planning.GetAdvisorContactRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetAdvisorContact(ctx, q)
		})
		return res, err, true
	case "list-advisor-contacts":
		var q planning.ListAdvisorContactsRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListAdvisorContacts(ctx, q)
		})
		return res, err, true
	case "archive-advisor-contact":
		var q planning.ArchiveAdvisorContactRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveAdvisorContact(ctx, q)
		})
		return res, err, true
	case "check-documents":
		var q planning.CheckDocumentsRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.CheckDocuments(ctx, q)
		})
		return res, err, true
	case "audit-log":
		var q planning.AuditLogRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.AuditLog(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
