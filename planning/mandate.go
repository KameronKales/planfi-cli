package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func decodeHouseholdMandateStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[HouseholdMandate], error) {
	var zero VersionedEnvelope[HouseholdMandate]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored household mandate record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored household mandate record revision")
	}
	env, err := DecodeVersioned[HouseholdMandate]([]byte(stored.Envelope), HouseholdMandateSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored household mandate revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeHouseholdMandateCurrentRecord(env VersionedEnvelope[HouseholdMandate], rev int64) ([]byte, json.RawMessage, error) {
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

func readActiveHouseholdMandate(tx household.Reader) (int64, VersionedEnvelope[HouseholdMandate], error) {
	var zero VersionedEnvelope[HouseholdMandate]
	raw, err := tx.Get(storage.K(householdMandateCollection, HouseholdMandateDefaultID))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound("household mandate not found")
		}
		return 0, zero, err
	}
	rev, env, err := decodeHouseholdMandateStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound("household mandate not found")
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored household mandate payload: %w", err)
	}
	env.Payload = canon
	return rev, env, nil
}

// readActiveMandateTx reads the current active singleton HouseholdMandate inside
// an existing read or write transaction. When no active mandate exists (never
// created or currently tombstoned), it returns (nil, false, nil). Stored
// records with schemaVersion > HouseholdMandateSchemaVersion fail closed with
// ErrUnsupportedSchemaVersion.
func readActiveMandateTx(tx household.Reader) (*VersionedEnvelope[HouseholdMandate], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	_, env, err := readActiveHouseholdMandate(tx)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &env, true, nil
}

// readMandateAsOfTx bi-temporally resolves the singleton HouseholdMandate
// effective on asOf (YYYY-MM-DD) from v1/householdmandaterev inside an existing
// read or write transaction. When no active mandate existed as of asOf (or the
// winning revision as of asOf is tombstoned), it returns (nil, false, nil).
// Any stored revision with schemaVersion > HouseholdMandateSchemaVersion fails
// closed with ErrUnsupportedSchemaVersion.
func readMandateAsOfTx(tx household.Reader, asOf string) (*VersionedEnvelope[HouseholdMandate], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateOtherAssetEffectiveAt(asOf); err != nil {
		return nil, false, contractjson.At("asOf", err)
	}
	storedEnv, err := storage.ReadAsOf[HouseholdMandate](
		tx,
		householdMandateRevisionCollection,
		[]string{HouseholdMandateDefaultID},
		storage.AsOfQuery{EffectiveDate: asOf},
		HouseholdMandateSchemaVersion,
		nil,
	)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	env := fromStorageEnvelope(storedEnv)
	canon, err := env.Payload.Canonical()
	if err != nil {
		return nil, false, fmt.Errorf("invalid stored household mandate payload: %w", err)
	}
	env.Payload = canon
	return &env, true, nil
}

func saveHouseholdMandateTx(tx household.Writer, now time.Time, req SaveHouseholdMandateRequest) (VersionedEnvelope[HouseholdMandate], error) {
	var zero VersionedEnvelope[HouseholdMandate]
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

	var nextRev int64
	curRev, curEnv, err := readActiveHouseholdMandate(tx)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision.IsEmpty() {
			return zero, errAlreadyExists("household mandate already exists")
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("household mandate is at revision %s", RevisionFromInt64(curRev)))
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
		latestRev, histErr := storage.LatestRevision(tx, householdMandateRevisionCollection, []string{HouseholdMandateDefaultID})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev == 0 {
			if !canonReq.ExpectedRevision.IsEmpty() {
				return zero, errNotFound("household mandate not found")
			}
			nextRev = 1
		} else {
			latestKey := household.Key{
				Collection: householdMandateRevisionCollection,
				Parts:      []string{HouseholdMandateDefaultID, storage.FormatRevisionKey(latestRev)},
			}
			rawLatest, getErr := tx.Get(latestKey)
			if getErr != nil {
				return zero, getErr
			}
			_, latestEnv, decErr := decodeHouseholdMandateStoredEnvelope(rawLatest)
			if decErr != nil {
				return zero, decErr
			}
			if latestEnv.Status != EnvelopeStatusTombstoned {
				return zero, fmt.Errorf("stored household mandate latest revision %d has status %q without active current row", latestRev, latestEnv.Status)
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
						return zero, errRevisionConflict(fmt.Sprintf("archived household mandate is at revision %s", RevisionFromInt64(latestRev)))
					}
					return zero, err
				}
			}
		}
	default:
		return zero, err
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[HouseholdMandate]{
		SchemaVersion: HouseholdMandateSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       canonReq.Payload,
	}
	currentBytes, payloadRaw, err := encodeHouseholdMandateCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  householdMandateCurrentCollection,
		RevisionCollection: householdMandateRevisionCollection,
		EntityParts:        []string{HouseholdMandateDefaultID},
		CurrentValue:       currentBytes,
		SchemaVersion:      HouseholdMandateSchemaVersion,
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

// SaveHouseholdMandate creates, replaces, or monotonically re-adopts the
// singleton "default" HouseholdMandate in one atomic transaction over
// v1/householdmandate and append-only v1/householdmandaterev using C0
// WriteDual.
//
// Pre-write canonicalization, domain validation, and offline secret/BIP-39
// scanning run before opening a write transaction so invalid requests leave
// zero partial rows. Lifecycle semantics:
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
func (h *Household) SaveHouseholdMandate(ctx context.Context, req SaveHouseholdMandateRequest) (VersionedEnvelope[HouseholdMandate], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[HouseholdMandate]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[HouseholdMandate], error) {
		return saveHouseholdMandateTx(tx, time.Now().UTC(), req)
	})
}

// GetHouseholdMandate returns the singleton HouseholdMandate. When req.AsOf is
// empty it reads the current active row from v1/householdmandate; when req.AsOf
// is supplied (YYYY-MM-DD) it resolves bi-temporally from v1/householdmandaterev
// via storage.ReadAsOf. Returns ErrNotFound when absent or tombstoned, and
// fails closed with ErrUnsupportedSchemaVersion when a stored envelope has
// schemaVersion > HouseholdMandateSchemaVersion.
func (h *Household) GetHouseholdMandate(ctx context.Context, req GetHouseholdMandateRequest) (VersionedEnvelope[HouseholdMandate], error) {
	var zero VersionedEnvelope[HouseholdMandate]
	if err := req.Validate(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[HouseholdMandate], error) {
		var (
			env *VersionedEnvelope[HouseholdMandate]
			ok  bool
			err error
		)
		if req.AsOf == "" {
			env, ok, err = readActiveMandateTx(tx)
		} else {
			env, ok, err = readMandateAsOfTx(tx, req.AsOf)
		}
		if err != nil {
			return zero, err
		}
		if !ok {
			if req.AsOf == "" {
				return zero, errNotFound("household mandate not found")
			}
			return zero, errNotFound(fmt.Sprintf("household mandate not found as of %s", req.AsOf))
		}
		return *env, nil
	})
}

func archiveHouseholdMandateTx(tx household.Writer, now time.Time, req ArchiveHouseholdMandateRequest) (VersionedEnvelope[HouseholdMandate], error) {
	var zero VersionedEnvelope[HouseholdMandate]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveHouseholdMandate(tx)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("household mandate is at revision %s", RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  householdMandateCurrentCollection,
		RevisionCollection: householdMandateRevisionCollection,
		EntityParts:        []string{HouseholdMandateDefaultID},
		SchemaVersion:      HouseholdMandateSchemaVersion,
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
	return VersionedEnvelope[HouseholdMandate]{
		SchemaVersion: HouseholdMandateSchemaVersion,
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

// ArchiveHouseholdMandate tombstones the active singleton HouseholdMandate at
// req.ExpectedRevision == N in one atomic transaction via storage.TombstoneDual,
// appending tombstoned revision N+1 to v1/householdmandaterev and deleting the
// active row from v1/householdmandate while preserving immutable revision
// history for audit-log and bi-temporal AsOf replay.
func (h *Household) ArchiveHouseholdMandate(ctx context.Context, req ArchiveHouseholdMandateRequest) (VersionedEnvelope[HouseholdMandate], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[HouseholdMandate]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[HouseholdMandate], error) {
		return archiveHouseholdMandateTx(tx, time.Now().UTC(), req)
	})
}
