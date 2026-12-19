package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func decodeExceptionStateStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[ExceptionState], error) {
	var zero VersionedEnvelope[ExceptionState]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored exception state record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored exception state record revision")
	}
	env, err := DecodeVersioned[ExceptionState]([]byte(stored.Envelope), ExceptionStateSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored exception state revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeExceptionStateCurrentRecord(env VersionedEnvelope[ExceptionState], rev int64) ([]byte, json.RawMessage, error) {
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

func readActiveExceptionState(tx household.Reader, fingerprint string) (int64, VersionedEnvelope[ExceptionState], error) {
	var zero VersionedEnvelope[ExceptionState]
	raw, err := tx.Get(storage.K(exceptionStateCollection, fingerprint))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound(fmt.Sprintf("exception state %q not found", fingerprint))
		}
		return 0, zero, err
	}
	rev, env, err := decodeExceptionStateStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound(fmt.Sprintf("exception state %q not found", fingerprint))
	}
	if env.Payload.Fingerprint != fingerprint {
		return 0, zero, fmt.Errorf("stored exception state payload fingerprint %q does not match key %q", env.Payload.Fingerprint, fingerprint)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored exception state payload: %w", err)
	}
	env.Payload = canon
	return rev, env, nil
}

func listActiveExceptionStatesTx(tx household.Reader) ([]VersionedEnvelope[ExceptionState], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := storage.Scan(tx, exceptionStateCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[ExceptionState], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeExceptionStateStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.Fingerprint != row.Parts[0] {
			return nil, fmt.Errorf("stored exception state payload fingerprint %q does not match key %v", env.Payload.Fingerprint, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored exception state payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[ExceptionState]) int {
		return strings.Compare(a.Payload.Fingerprint, b.Payload.Fingerprint)
	})
	return out, nil
}

// readActiveExceptionStatesTx reads all active ExceptionState payloads from
// v1/exceptionstate inside an existing single-snapshot read or write
// transaction and returns them indexed by canonical Fingerprint for
// OpportunityBrief quiet-mode filtering. Stored records with schemaVersion >
// ExceptionStateSchemaVersion fail closed with ErrUnsupportedSchemaVersion.
func readActiveExceptionStatesTx(tx household.Reader) (map[string]ExceptionState, error) {
	rows, err := listActiveExceptionStatesTx(tx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]ExceptionState, len(rows))
	for _, env := range rows {
		out[env.Payload.Fingerprint] = env.Payload
	}
	return out, nil
}

// readExceptionStateAsOfTx bi-temporally resolves the ExceptionState keyed by
// fingerprint effective on asOf (YYYY-MM-DD) from v1/exceptionstaterev inside
// an existing read or write transaction. When no active revision existed as of
// asOf (or the winning revision is tombstoned), it returns (nil, false, nil).
// Any stored revision with schemaVersion > ExceptionStateSchemaVersion fails
// closed with ErrUnsupportedSchemaVersion.
func readExceptionStateAsOfTx(tx household.Reader, fingerprint, asOf string) (*VersionedEnvelope[ExceptionState], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateExceptionFingerprint(fingerprint); err != nil {
		return nil, false, contractjson.At("fingerprint", err)
	}
	if err := validateDocumentCivilDate(asOf); err != nil {
		return nil, false, contractjson.At("asOf", err)
	}
	storedEnv, err := storage.ReadAsOf[ExceptionState](
		tx,
		exceptionStateRevisionCollection,
		[]string{fingerprint},
		storage.AsOfQuery{EffectiveDate: asOf},
		ExceptionStateSchemaVersion,
		nil,
	)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	env := fromStorageEnvelope(storedEnv)
	if env.Payload.Fingerprint != fingerprint {
		return nil, false, fmt.Errorf("stored exception state payload fingerprint %q does not match key %q", env.Payload.Fingerprint, fingerprint)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return nil, false, fmt.Errorf("invalid stored exception state payload: %w", err)
	}
	env.Payload = canon
	return &env, true, nil
}

func listExceptionStatesAsOfTx(tx household.Reader, asOf string) ([]VersionedEnvelope[ExceptionState], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateDocumentCivilDate(asOf); err != nil {
		return nil, contractjson.At("asOf", err)
	}
	records, err := storage.ScanAsOf[ExceptionState](
		tx,
		exceptionStateRevisionCollection,
		nil,
		storage.AsOfQuery{EffectiveDate: asOf},
		ExceptionStateSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[ExceptionState], 0, len(records))
	for _, rec := range records {
		env := fromStorageEnvelope(rec.Envelope)
		if len(rec.EntityParts) != 1 || env.Payload.Fingerprint != rec.EntityParts[0] {
			return nil, fmt.Errorf("stored exception state payload fingerprint %q does not match key %v", env.Payload.Fingerprint, rec.EntityParts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored exception state payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[ExceptionState]) int {
		return strings.Compare(a.Payload.Fingerprint, b.Payload.Fingerprint)
	})
	return out, nil
}

func saveExceptionStateTx(tx household.Writer, now time.Time, req SaveExceptionStateRequest) (VersionedEnvelope[ExceptionState], error) {
	var zero VersionedEnvelope[ExceptionState]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	newPayloadRaw, err := json.Marshal(canonReq.Payload)
	if err != nil {
		return zero, err
	}

	fingerprint := canonReq.Payload.Fingerprint
	var nextRev int64
	curRev, curEnv, err := readActiveExceptionState(tx, fingerprint)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision.IsEmpty() {
			return zero, errAlreadyExists(fmt.Sprintf("exception state %q already exists", fingerprint))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("exception state %q is at revision %s", fingerprint, RevisionFromInt64(curRev)))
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
		latestRev, histErr := storage.LatestRevision(tx, exceptionStateRevisionCollection, []string{fingerprint})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev == 0 {
			if !canonReq.ExpectedRevision.IsEmpty() {
				return zero, errNotFound(fmt.Sprintf("exception state %q not found", fingerprint))
			}
			nextRev = 1
		} else {
			latestKey := household.Key{
				Collection: exceptionStateRevisionCollection,
				Parts:      []string{fingerprint, storage.FormatRevisionKey(latestRev)},
			}
			rawLatest, getErr := tx.Get(latestKey)
			if getErr != nil {
				return zero, getErr
			}
			_, latestEnv, decErr := decodeExceptionStateStoredEnvelope(rawLatest)
			if decErr != nil {
				return zero, decErr
			}
			if latestEnv.Status != EnvelopeStatusTombstoned {
				return zero, fmt.Errorf("stored exception state %q latest revision %d has status %q without active current row", fingerprint, latestRev, latestEnv.Status)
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
						return zero, errRevisionConflict(fmt.Sprintf("archived exception state %q is at revision %s", fingerprint, RevisionFromInt64(latestRev)))
					}
					return zero, err
				}
			}
		}
	default:
		return zero, err
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[ExceptionState]{
		SchemaVersion: ExceptionStateSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       canonReq.Payload,
	}
	currentBytes, payloadRaw, err := encodeExceptionStateCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  exceptionStateCurrentCollection,
		RevisionCollection: exceptionStateRevisionCollection,
		EntityParts:        []string{fingerprint},
		CurrentValue:       currentBytes,
		SchemaVersion:      ExceptionStateSchemaVersion,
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

// SaveExceptionState creates, replaces, or monotonically re-adopts an
// ExceptionState keyed by canonical fingerprint in one atomic transaction over
// v1/exceptionstate and append-only v1/exceptionstaterev using C0 WriteDual.
//
// Pre-write canonicalization, strict snoozedUntil validation, and offline
// secret/BIP-39 scanning run before opening a write transaction so invalid
// requests leave zero partial rows.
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
func (h *Household) SaveExceptionState(ctx context.Context, req SaveExceptionStateRequest) (VersionedEnvelope[ExceptionState], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[ExceptionState]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[ExceptionState], error) {
		return saveExceptionStateTx(tx, time.Now().UTC(), req)
	})
}

// GetExceptionState returns the ExceptionState identified by req.Fingerprint.
// When req.AsOf is empty it reads the current active row from
// v1/exceptionstate; when req.AsOf is supplied (YYYY-MM-DD) it resolves
// bi-temporally from v1/exceptionstaterev via storage.ReadAsOf. Returns
// ErrNotFound when absent or tombstoned, and fails closed with
// ErrUnsupportedSchemaVersion when a stored envelope has schemaVersion >
// ExceptionStateSchemaVersion.
func (h *Household) GetExceptionState(ctx context.Context, req GetExceptionStateRequest) (VersionedEnvelope[ExceptionState], error) {
	var zero VersionedEnvelope[ExceptionState]
	if err := req.Validate(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[ExceptionState], error) {
		if req.AsOf == "" {
			_, env, err := readActiveExceptionState(tx, req.Fingerprint)
			return env, err
		}
		env, ok, err := readExceptionStateAsOfTx(tx, req.Fingerprint, req.AsOf)
		if err != nil {
			return zero, err
		}
		if !ok {
			return zero, errNotFound(fmt.Sprintf("exception state %q not found as of %s", req.Fingerprint, req.AsOf))
		}
		return *env, nil
	})
}

// ListExceptionStates returns active ExceptionState envelopes sorted ascending
// by Fingerprint, optionally filtered by status, fingerprint prefix, and
// bi-temporal asOf civil date. When req.AsOf is omitted it reads current active
// rows from v1/exceptionstate; when req.AsOf is supplied it resolves
// bi-temporally from v1/exceptionstaterev via storage.ScanAsOf.
func (h *Household) ListExceptionStates(ctx context.Context, req ListExceptionStatesRequest) ([]VersionedEnvelope[ExceptionState], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[ExceptionState], error) {
		var (
			all []VersionedEnvelope[ExceptionState]
			err error
		)
		if req.AsOf == "" {
			all, err = listActiveExceptionStatesTx(tx)
		} else {
			all, err = listExceptionStatesAsOfTx(tx, req.AsOf)
		}
		if err != nil {
			return nil, err
		}
		out := make([]VersionedEnvelope[ExceptionState], 0, len(all))
		for _, env := range all {
			if req.Status != "" && env.Payload.Status != req.Status {
				continue
			}
			if req.Prefix != "" && !strings.HasPrefix(env.Payload.Fingerprint, req.Prefix) {
				continue
			}
			out = append(out, env)
		}
		return out, nil
	})
}

func archiveExceptionStateTx(tx household.Writer, now time.Time, req ArchiveExceptionStateRequest) (VersionedEnvelope[ExceptionState], error) {
	var zero VersionedEnvelope[ExceptionState]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveExceptionState(tx, req.Fingerprint)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("exception state %q is at revision %s", req.Fingerprint, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  exceptionStateCurrentCollection,
		RevisionCollection: exceptionStateRevisionCollection,
		EntityParts:        []string{req.Fingerprint},
		SchemaVersion:      ExceptionStateSchemaVersion,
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
	return VersionedEnvelope[ExceptionState]{
		SchemaVersion: ExceptionStateSchemaVersion,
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

// ArchiveExceptionState tombstones the active ExceptionState identified by
// req.Fingerprint at req.ExpectedRevision == N in one atomic transaction via
// storage.TombstoneDual, appending tombstoned revision N+1 to
// v1/exceptionstaterev and deleting the active row from v1/exceptionstate while
// preserving immutable revision history for bi-temporal AsOf replay and
// monotonic re-adoption.
func (h *Household) ArchiveExceptionState(ctx context.Context, req ArchiveExceptionStateRequest) (VersionedEnvelope[ExceptionState], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[ExceptionState]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[ExceptionState], error) {
		return archiveExceptionStateTx(tx, time.Now().UTC(), req)
	})
}
