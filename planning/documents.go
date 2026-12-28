package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	documentSchemaVersion = 1

	documentRefCollection         = "documentref"
	documentRefCurrentCollection  = "v1/documentref"
	documentRefRevisionCollection = "v1/documentrefrev"

	advisorContactCollection         = "advisorcontact"
	advisorContactCurrentCollection  = "v1/advisorcontact"
	advisorContactRevisionCollection = "v1/advisorcontactrev"
)

func decodeDocumentStoredEnvelope[T any](rawRow []byte) (int64, VersionedEnvelope[T], error) {
	var zero VersionedEnvelope[T]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored document record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored document record revision")
	}
	env, err := DecodeVersioned[T]([]byte(stored.Envelope), documentSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored document revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeDocumentCurrentRecord[T any](env VersionedEnvelope[T], rev int64) ([]byte, json.RawMessage, error) {
	payloadRaw, err := json.Marshal(env.Payload)
	if err != nil {
		return nil, nil, err
	}
	envJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: env.SchemaVersion,
		Revision:      env.Revision.String(),
		Status:        storage.EnvelopeStatus(env.Status),
		EffectiveAt:   env.EffectiveAt,
		RecordedAt:    env.RecordedAt,
		ActorEntityID: env.ActorEntityID,
		SourceDocID:   env.SourceDocID,
		ProposalID:    env.ProposalID,
		Payload:       json.RawMessage(payloadRaw),
	})
	if err != nil {
		return nil, nil, err
	}
	currentBytes, err := json.Marshal(storage.RevisionRecord{
		Revision: rev,
		Envelope: string(envJSON),
	})
	if err != nil {
		return nil, nil, err
	}
	return currentBytes, json.RawMessage(payloadRaw), nil
}

func cloneNormalizedDocumentRef(doc DocumentRef) DocumentRef {
	out := doc
	if len(doc.LinkedRefs) == 0 {
		out.LinkedRefs = []AssetRef{}
	} else {
		out.LinkedRefs = slices.Clone(doc.LinkedRefs)
		SortAssetRefs(out.LinkedRefs)
	}
	return out
}

func documentRefsEqual(a, b DocumentRef) bool {
	return a.ID == b.ID &&
		a.Kind == b.Kind &&
		a.Title == b.Title &&
		a.URI == b.URI &&
		a.SHA256 == b.SHA256 &&
		a.EffectiveDate == b.EffectiveDate &&
		a.ExpiresOn == b.ExpiresOn &&
		a.VerifiedAt == b.VerifiedAt &&
		a.TaxYear == b.TaxYear &&
		a.POAType == b.POAType &&
		slices.Equal(a.LinkedRefs, b.LinkedRefs)
}

// applyDocumentAttestationReset clears a carried-over prior VerifiedAt
// attestation whenever URI or SHA256 changes unless the caller supplied a fresh
// explicit VerifiedAt timestamp distinct from the previous attestation.
func applyDocumentAttestationReset(cur, next DocumentRef) DocumentRef {
	if next.URI == cur.URI && next.SHA256 == cur.SHA256 {
		return next
	}
	if cur.VerifiedAt == "" || next.VerifiedAt == "" {
		return next
	}
	curTime, curErr := ValidateDocumentUTCInstant(cur.VerifiedAt)
	nextTime, nextErr := ValidateDocumentUTCInstant(next.VerifiedAt)
	if (curErr == nil && nextErr == nil && nextTime.Equal(curTime)) || next.VerifiedAt == cur.VerifiedAt {
		next.VerifiedAt = ""
	}
	return next
}

func readActiveDocumentRef(tx household.Reader, id string) (int64, VersionedEnvelope[DocumentRef], error) {
	raw, err := tx.Get(storage.K(documentRefCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, VersionedEnvelope[DocumentRef]{}, errNotFound(fmt.Sprintf("document ref %q not found", id))
		}
		return 0, VersionedEnvelope[DocumentRef]{}, err
	}
	rev, env, err := decodeDocumentStoredEnvelope[DocumentRef](raw)
	if err != nil {
		return 0, VersionedEnvelope[DocumentRef]{}, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, VersionedEnvelope[DocumentRef]{}, errNotFound(fmt.Sprintf("document ref %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, VersionedEnvelope[DocumentRef]{}, fmt.Errorf("stored document ref payload id %q does not match key %q", env.Payload.ID, id)
	}
	env.Payload = cloneNormalizedDocumentRef(env.Payload)
	return rev, env, nil
}

func listActiveDocumentRefsTx(tx household.Reader, linkedRef AssetRef, taxYear int) ([]VersionedEnvelope[DocumentRef], error) {
	rows, err := storage.Scan(tx, documentRefCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[DocumentRef], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeDocumentStoredEnvelope[DocumentRef](row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored document ref payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		env.Payload = cloneNormalizedDocumentRef(env.Payload)
		if linkedRef != "" && !slices.Contains(env.Payload.LinkedRefs, linkedRef) {
			continue
		}
		if taxYear != 0 && env.Payload.TaxYear != taxYear {
			continue
		}
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[DocumentRef]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func saveDocumentRefTx(tx household.Writer, now time.Time, req SaveDocumentRefRequest) (VersionedEnvelope[DocumentRef], error) {
	var zero VersionedEnvelope[DocumentRef]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	origLinkedRefs := slices.Clone(req.Payload.LinkedRefs)
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	payload := cloneNormalizedDocumentRef(canonReq.Payload)
	selfRef, err := payload.Ref()
	if err != nil {
		return zero, err
	}

	id := payload.ID
	var nextRev int64
	var existingLinks []AssetRef
	curRev, curEnv, err := readActiveDocumentRef(tx, id)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision == "" {
			return zero, errAlreadyExists(fmt.Sprintf("document ref %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("document ref %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		payload = applyDocumentAttestationReset(curEnv.Payload, payload)
		if documentRefsEqual(payload, curEnv.Payload) &&
			canonReq.EffectiveAt == curEnv.EffectiveAt &&
			canonReq.ActorEntityID == curEnv.ActorEntityID &&
			canonReq.SourceDocID == curEnv.SourceDocID &&
			canonReq.ProposalID == curEnv.ProposalID {
			return curEnv, nil
		}
		existingLinks = curEnv.Payload.LinkedRefs
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, documentRefRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if canonReq.ExpectedRevision == "" {
			if latestRev > 0 {
				return zero, errAlreadyExists(fmt.Sprintf("document ref %q is archived and its ID remains reserved", id))
			}
			nextRev = 1
		} else {
			return zero, errNotFound(fmt.Sprintf("document ref %q not found", id))
		}
	default:
		return zero, err
	}

	if err := resolveNewLinkedRefs(tx, origLinkedRefs, existingLinks, selfRef); err != nil {
		return zero, err
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[DocumentRef]{
		SchemaVersion: documentSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       payload,
	}
	currentBytes, payloadRaw, err := encodeDocumentCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  documentRefCurrentCollection,
		RevisionCollection: documentRefRevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      documentSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        canonReq.EffectiveAt,
		RecordedAt:         now,
		ActorEntityID:      canonReq.ActorEntityID,
		SourceDocID:        canonReq.SourceDocID,
		ProposalID:         canonReq.ProposalID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}
	return env, nil
}

// SaveDocumentRef creates or replaces a DocumentRef in one transaction over
// v1/documentref and append-only v1/documentrefrev using C0 WriteDual.
// Omit ExpectedRevision to create (returning ErrAlreadyExists for active or
// archived IDs); supply the current C0 revision to replace (returning
// ErrRevisionConflict on mismatch with zero revisions appended, or returning
// the current envelope unchanged on a guarded no-op). Replacing URI or SHA256
// without a fresh explicit VerifiedAt clears the prior attestation. New links
// are resolved against active native targets and active DocumentRefs inside the
// write transaction while preserving declared policy/other refs and existing
// historical links to archived records.
func (h *Household) SaveDocumentRef(ctx context.Context, req SaveDocumentRefRequest) (VersionedEnvelope[DocumentRef], error) {
	var zero VersionedEnvelope[DocumentRef]
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	if _, err := cloneNormalizedDocumentRef(canonReq.Payload).Ref(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[DocumentRef], error) {
		return saveDocumentRefTx(tx, time.Now().UTC(), req)
	})
}

// GetDocumentRef returns the current active VersionedEnvelope for req.ID, or
// ErrNotFound when the key is missing or archived.
func (h *Household) GetDocumentRef(ctx context.Context, req GetDocumentRefRequest) (VersionedEnvelope[DocumentRef], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[DocumentRef]{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[DocumentRef], error) {
		_, env, err := readActiveDocumentRef(tx, req.ID)
		return env, err
	})
}

// DocumentRefsAsOfFromReader returns active dated DocumentRef records as of
// civil date asOf from an active read-only household.Reader, sorted
// deterministically in ascending ID order. It honors historical revisions,
// tombstones, and future effective-date exclusions via C0 revision history
// (with a current-row fallback for legacy rows lacking revision history) and
// performs zero filesystem or URI I/O.
func DocumentRefsAsOfFromReader(ctx context.Context, reader household.Reader, asOf string) ([]DocumentRef, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if reader == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateDocumentCivilDate(asOf); err != nil {
		return nil, contractjson.At("asOf", err)
	}

	records, seen, err := storage.ScanAsOfWithSeen[DocumentRef](
		reader,
		documentRefRevisionCollection,
		nil,
		storage.AsOfQuery{
			EffectiveDate:     asOf,
			RecordedCutoff:    nil,
			IncludeTombstoned: false,
		},
		documentSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}

	out := make([]DocumentRef, 0, len(records))
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(rec.EntityParts) != 1 || rec.EntityParts[0] == "" {
			return nil, fmt.Errorf("stored document ref revision key %v is invalid", rec.EntityParts)
		}
		if rec.Envelope.Status != storage.EnvelopeStatusActive {
			continue
		}
		id := rec.EntityParts[0]
		if rec.Envelope.Payload.ID != id {
			return nil, fmt.Errorf("stored document ref payload id %q does not match key %q", rec.Envelope.Payload.ID, id)
		}
		doc, err := rec.Envelope.Payload.Canonical()
		if err != nil {
			return nil, err
		}
		if doc.EffectiveDate > asOf {
			continue
		}
		out = append(out, doc)
	}

	rows, err := storage.Scan(reader, documentRefCollection)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return nil, fmt.Errorf("stored document ref key %v is invalid", row.Parts)
		}
		if _, hasHistory := seen[storage.EntityKeyID(row.Parts)]; hasHistory {
			continue
		}
		_, env, err := decodeDocumentStoredEnvelope[DocumentRef](row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored document ref payload id %q does not match key %q", env.Payload.ID, row.Parts[0])
		}
		if env.EffectiveAt != "" && env.EffectiveAt > asOf {
			continue
		}
		doc, err := env.Payload.Canonical()
		if err != nil {
			return nil, err
		}
		if doc.EffectiveDate > asOf {
			continue
		}
		out = append(out, doc)
	}

	slices.SortFunc(out, func(a, b DocumentRef) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

// ListDocumentRefs returns active DocumentRef envelopes ordered by ascending
// ID, filtered conjunctively by optional exact canonical C1 AssetRef link and
// optional 4-digit taxYear, hiding tombstoned records. Returns an empty
// non-nil slice on zero matches.
func (h *Household) ListDocumentRefs(ctx context.Context, req ListDocumentRefsRequest) ([]VersionedEnvelope[DocumentRef], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[DocumentRef], error) {
		return listActiveDocumentRefsTx(tx, req.LinkedRef, req.TaxYear)
	})
}

func archiveDocumentRefTx(tx household.Writer, now time.Time, req ArchiveDocumentRefRequest) (VersionedEnvelope[DocumentRef], error) {
	var zero VersionedEnvelope[DocumentRef]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveDocumentRef(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("document ref %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  documentRefCurrentCollection,
		RevisionCollection: documentRefRevisionCollection,
		EntityParts:        []string{req.ID},
		SchemaVersion:      documentSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        req.EffectiveAt,
		RecordedAt:         now,
		ActorEntityID:      req.ActorEntityID,
		SourceDocID:        req.SourceDocID,
		ProposalID:         req.ProposalID,
		Payload:            json.RawMessage(payloadRaw),
	}); err != nil {
		return zero, err
	}
	return VersionedEnvelope[DocumentRef]{
		SchemaVersion: documentSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusTombstoned,
		EffectiveAt:   req.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: req.ActorEntityID,
		SourceDocID:   req.SourceDocID,
		ProposalID:    req.ProposalID,
		Payload:       curEnv.Payload,
	}, nil
}

// ArchiveDocumentRef tombstones an active DocumentRef at its observed revision
// in one transaction using C0 TombstoneDual, removing it from active reads and
// listings while preserving immutable revision history and reserving its ID.
func (h *Household) ArchiveDocumentRef(ctx context.Context, req ArchiveDocumentRefRequest) (VersionedEnvelope[DocumentRef], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[DocumentRef]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[DocumentRef], error) {
		return archiveDocumentRefTx(tx, time.Now().UTC(), req)
	})
}
