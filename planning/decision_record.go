package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func decodeDecisionRecordStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[DecisionRecord], error) {
	var zero VersionedEnvelope[DecisionRecord]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored decision record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored decision record revision")
	}
	env, err := DecodeVersioned[DecisionRecord]([]byte(stored.Envelope), DecisionRecordSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored decision record revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeDecisionRecordCurrentRecord(env VersionedEnvelope[DecisionRecord], rev int64) ([]byte, json.RawMessage, error) {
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

func readActiveDecisionRecord(tx household.Reader, id string) (int64, VersionedEnvelope[DecisionRecord], error) {
	var zero VersionedEnvelope[DecisionRecord]
	raw, err := tx.Get(storage.K(decisionRecordCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound(fmt.Sprintf("decision record %q not found", id))
		}
		return 0, zero, err
	}
	rev, env, err := decodeDecisionRecordStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound(fmt.Sprintf("decision record %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, zero, fmt.Errorf("stored decision record payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored decision record payload: %w", err)
	}
	env.Payload = canon
	return rev, env, nil
}

// readActiveDecisionRecordsTx reads all active DecisionRecord envelopes from
// v1/decisionrecord inside an existing single-snapshot read or write
// transaction, sorted ascending by DecisionRecord.ID. Stored records with
// schemaVersion > DecisionRecordSchemaVersion fail closed with
// ErrUnsupportedSchemaVersion.
func readActiveDecisionRecordsTx(tx household.Reader) ([]VersionedEnvelope[DecisionRecord], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := storage.Scan(tx, decisionRecordCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[DecisionRecord], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeDecisionRecordStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored decision record payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored decision record payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[DecisionRecord]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

// readDecisionRecordAsOfTx bi-temporally resolves the DecisionRecord identified
// by id effective on asOf (YYYY-MM-DD) from v1/decisionrecordrev inside an
// existing read or write transaction. When no active revision existed as of
// asOf (or the winning revision is tombstoned), it returns (nil, false, nil).
// Any stored revision with schemaVersion > DecisionRecordSchemaVersion fails
// closed with ErrUnsupportedSchemaVersion.
func readDecisionRecordAsOfTx(tx household.Reader, id, asOf string) (*VersionedEnvelope[DecisionRecord], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateDecisionRecordID(id); err != nil {
		return nil, false, contractjson.At("id", err)
	}
	if err := validateDocumentCivilDate(asOf); err != nil {
		return nil, false, contractjson.At("asOf", err)
	}
	storedEnv, err := storage.ReadAsOf[DecisionRecord](
		tx,
		decisionRecordRevisionCollection,
		[]string{id},
		storage.AsOfQuery{EffectiveDate: asOf},
		DecisionRecordSchemaVersion,
		nil,
	)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	env := fromStorageEnvelope(storedEnv)
	if env.Payload.ID != id {
		return nil, false, fmt.Errorf("stored decision record payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return nil, false, fmt.Errorf("invalid stored decision record payload: %w", err)
	}
	env.Payload = canon
	return &env, true, nil
}

func listDecisionRecordsAsOfTx(tx household.Reader, asOf string) ([]VersionedEnvelope[DecisionRecord], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateDocumentCivilDate(asOf); err != nil {
		return nil, contractjson.At("asOf", err)
	}
	records, err := storage.ScanAsOf[DecisionRecord](
		tx,
		decisionRecordRevisionCollection,
		nil,
		storage.AsOfQuery{EffectiveDate: asOf},
		DecisionRecordSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[DecisionRecord], 0, len(records))
	for _, rec := range records {
		env := fromStorageEnvelope(rec.Envelope)
		if len(rec.EntityParts) != 1 || env.Payload.ID != rec.EntityParts[0] {
			return nil, fmt.Errorf("stored decision record payload id %q does not match key %v", env.Payload.ID, rec.EntityParts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored decision record payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[DecisionRecord]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func resolveDecisionRecordApprovedBy(tx household.Reader, origApprovedBy []string) error {
	for i, entityID := range origApprovedBy {
		if _, _, err := readActiveHouseholdEntity(tx, entityID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At("approvedBy", contractjson.At(strconv.Itoa(i), fmt.Errorf("approving entity %q does not exist or is archived", entityID))))
			}
			return err
		}
	}
	return nil
}

func saveDecisionRecordTx(tx household.Writer, now time.Time, req SaveDecisionRecordRequest) (VersionedEnvelope[DecisionRecord], error) {
	var zero VersionedEnvelope[DecisionRecord]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	origApprovedBy := slices.Clone(req.Payload.ApprovedBy)
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	newPayloadRaw, err := json.Marshal(canonReq.Payload)
	if err != nil {
		return zero, err
	}

	id := canonReq.Payload.ID
	var nextRev int64
	curRev, curEnv, err := readActiveDecisionRecord(tx, id)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision.IsEmpty() {
			return zero, errAlreadyExists(fmt.Sprintf("decision record %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("decision record %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		curPayloadRaw, marshalErr := json.Marshal(curEnv.Payload)
		if marshalErr != nil {
			return zero, marshalErr
		}
		if bytes.Equal(newPayloadRaw, curPayloadRaw) &&
			canonReq.EffectiveAt == curEnv.EffectiveAt &&
			canonReq.ActorEntityID == curEnv.ActorEntityID &&
			canonReq.SourceDocID == curEnv.SourceDocID &&
			canonReq.ProposalID == curEnv.ProposalID {
			return curEnv, nil
		}
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, decisionRecordRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev == 0 {
			if !canonReq.ExpectedRevision.IsEmpty() {
				return zero, errNotFound(fmt.Sprintf("decision record %q not found", id))
			}
			nextRev = 1
		} else {
			latestKey := household.Key{
				Collection: decisionRecordRevisionCollection,
				Parts:      []string{id, storage.FormatRevisionKey(latestRev)},
			}
			rawLatest, getErr := tx.Get(latestKey)
			if getErr != nil {
				return zero, getErr
			}
			_, latestEnv, decErr := decodeDecisionRecordStoredEnvelope(rawLatest)
			if decErr != nil {
				return zero, decErr
			}
			if latestEnv.Status != EnvelopeStatusTombstoned {
				return zero, fmt.Errorf("stored decision record %q latest revision %d has status %q without active current row", id, latestRev, latestEnv.Status)
			}
			if canonReq.ExpectedRevision.IsEmpty() {
				if latestRev == math.MaxInt64 {
					return zero, contractjson.At("expectedRevision", errors.New("revision exceeds maximum counter value"))
				}
				nextRev = latestRev + 1
			} else {
				nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, latestRev)
				if err != nil {
					if errors.Is(err, ErrRevisionConflict) {
						return zero, errRevisionConflict(fmt.Sprintf("archived decision record %q is at revision %s", id, RevisionFromInt64(latestRev)))
					}
					return zero, err
				}
			}
		}
	default:
		return zero, err
	}

	if err := resolveDecisionRecordApprovedBy(tx, origApprovedBy); err != nil {
		return zero, err
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[DecisionRecord]{
		SchemaVersion: DecisionRecordSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       canonReq.Payload,
	}
	currentBytes, payloadRaw, err := encodeDecisionRecordCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  decisionRecordCurrentCollection,
		RevisionCollection: decisionRecordRevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      DecisionRecordSchemaVersion,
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

// SaveDecisionRecord creates, replaces, or monotonically re-adopts a
// DecisionRecord in one atomic transaction over v1/decisionrecord and
// append-only v1/decisionrecordrev using C0 WriteDual.
//
// Pre-write canonicalization, domain validation, and offline secret/BIP-39
// scanning run before opening a write transaction so invalid requests leave
// zero partial rows. Every entityId in payload.approvedBy must resolve to an
// active HouseholdEntity in v1/householdentity at save time; historical
// DecisionRecords do not block future HouseholdEntity archival.
//
// Lifecycle semantics:
//   - First create (no active row, zero history): expectedRevision must be
//     empty and writes revision 1; a non-empty expectedRevision returns
//     ErrNotFound.
//   - Replace active (active row at revision N): omitting expectedRevision
//     returns ErrAlreadyExists; any mismatch returns ErrRevisionConflict; a
//     matching expectedRevision with byte-equivalent canonical payload and
//     identical EffectiveAt, ActorEntityID, SourceDocID, and ProposalID is a
//     guarded idempotent no-op returning the current envelope unchanged; any
//     other matching update writes revision N+1.
//   - Re-adopt after archive (no active row, latest history tombstone at
//     revision N): omitting expectedRevision or supplying expectedRevision == N
//     writes active revision N+1 preserving revisions 1..N monotonically; any
//     other expectedRevision returns ErrRevisionConflict.
func (h *Household) SaveDecisionRecord(ctx context.Context, req SaveDecisionRecordRequest) (VersionedEnvelope[DecisionRecord], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[DecisionRecord]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[DecisionRecord], error) {
		return saveDecisionRecordTx(tx, time.Now().UTC(), req)
	})
}

// GetDecisionRecord returns the DecisionRecord identified by req.ID. When
// req.AsOf is empty it reads the current active row from v1/decisionrecord;
// when req.AsOf is supplied (YYYY-MM-DD) it resolves bi-temporally from
// v1/decisionrecordrev via storage.ReadAsOf. Returns ErrNotFound when absent
// or tombstoned, and fails closed with ErrUnsupportedSchemaVersion when a
// stored envelope has schemaVersion > DecisionRecordSchemaVersion.
func (h *Household) GetDecisionRecord(ctx context.Context, req GetDecisionRecordRequest) (VersionedEnvelope[DecisionRecord], error) {
	var zero VersionedEnvelope[DecisionRecord]
	if err := req.Validate(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[DecisionRecord], error) {
		if req.AsOf == "" {
			_, env, err := readActiveDecisionRecord(tx, req.ID)
			return env, err
		}
		env, ok, err := readDecisionRecordAsOfTx(tx, req.ID, req.AsOf)
		if err != nil {
			return zero, err
		}
		if !ok {
			return zero, errNotFound(fmt.Sprintf("decision record %q not found as of %s", req.ID, req.AsOf))
		}
		return *env, nil
	})
}

// ListDecisionRecords returns active DecisionRecord envelopes sorted ascending
// by ID, optionally filtered by status, category, and bi-temporal asOf civil
// date. When req.AsOf is omitted it reads current active rows from
// v1/decisionrecord; when req.AsOf is supplied it resolves bi-temporally from
// v1/decisionrecordrev via storage.ScanAsOf.
func (h *Household) ListDecisionRecords(ctx context.Context, req ListDecisionRecordsRequest) ([]VersionedEnvelope[DecisionRecord], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[DecisionRecord], error) {
		var (
			all []VersionedEnvelope[DecisionRecord]
			err error
		)
		if req.AsOf == "" {
			all, err = readActiveDecisionRecordsTx(tx)
		} else {
			all, err = listDecisionRecordsAsOfTx(tx, req.AsOf)
		}
		if err != nil {
			return nil, err
		}
		out := make([]VersionedEnvelope[DecisionRecord], 0, len(all))
		for _, env := range all {
			if req.Status != "" && env.Payload.Status != req.Status {
				continue
			}
			if req.Category != "" && env.Payload.Category != req.Category {
				continue
			}
			out = append(out, env)
		}
		return out, nil
	})
}

func archiveDecisionRecordTx(tx household.Writer, now time.Time, req ArchiveDecisionRecordRequest) (VersionedEnvelope[DecisionRecord], error) {
	var zero VersionedEnvelope[DecisionRecord]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveDecisionRecord(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("decision record %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  decisionRecordCurrentCollection,
		RevisionCollection: decisionRecordRevisionCollection,
		EntityParts:        []string{req.ID},
		SchemaVersion:      DecisionRecordSchemaVersion,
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
	return VersionedEnvelope[DecisionRecord]{
		SchemaVersion: DecisionRecordSchemaVersion,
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

// ArchiveDecisionRecord tombstones the active DecisionRecord identified by
// req.ID at req.ExpectedRevision == N in one atomic transaction via
// storage.TombstoneDual, appending tombstoned revision N+1 to
// v1/decisionrecordrev and deleting the active row from v1/decisionrecord while
// preserving immutable revision history for bi-temporal AsOf replay and
// monotonic re-adoption.
func (h *Household) ArchiveDecisionRecord(ctx context.Context, req ArchiveDecisionRecordRequest) (VersionedEnvelope[DecisionRecord], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[DecisionRecord]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[DecisionRecord], error) {
		return archiveDecisionRecordTx(tx, time.Now().UTC(), req)
	})
}
