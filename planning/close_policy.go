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

func resolveClosePolicyLocation(policy *ClosePolicy) (string, *time.Location, error) {
	if policy == nil {
		return DefaultClosePolicyReportingTimezone, time.UTC, nil
	}
	loc, err := LoadClosePolicyLocation(policy.ReportingTimezone)
	if err != nil {
		return "", nil, contractjson.At("reportingTimezone", err)
	}
	return policy.ReportingTimezone, loc, nil
}

// ResolveCloseInstant deterministically converts a non-zero instant into a
// YYYY-MM-DD civil date using policy.ReportingTimezone (defaulting to "UTC"
// when policy is nil) via PlanFi's pinned embedded IANA zoneinfo database
// (internal/tzdb) with zero wall-clock reads.
func ResolveCloseInstant(instant time.Time, policy *ClosePolicy) (ResolvedCloseDate, error) {
	if instant.IsZero() {
		return ResolvedCloseDate{}, contractjson.At("asOfInstant", errors.New("asOfInstant must not be zero"))
	}
	tz, loc, err := resolveClosePolicyLocation(policy)
	if err != nil {
		return ResolvedCloseDate{}, err
	}
	inLoc := instant.UTC().In(loc)
	if inLoc.Year() < 1 || inLoc.Year() > 9999 {
		return ResolvedCloseDate{}, contractjson.At("asOfInstant", errors.New("asOfInstant resolved year must be in [1, 9999]"))
	}
	return ResolvedCloseDate{
		AsOf:              inLoc.Format(time.DateOnly),
		ReportingTimezone: tz,
	}, nil
}

// ResolveCloseAsOfDate deterministically maps mutually exclusive civil date
// asOf (YYYY-MM-DD) vs RFC 3339 timestamp asOfInstant using
// policy.ReportingTimezone (defaulting to "UTC" when policy is nil) via
// PlanFi's pinned embedded IANA zoneinfo database (internal/tzdb) with zero
// wall-clock reads.
func ResolveCloseAsOfDate(asOf, asOfInstant string, policy *ClosePolicy) (ResolvedCloseDate, error) {
	tz, loc, err := resolveClosePolicyLocation(policy)
	if err != nil {
		return ResolvedCloseDate{}, err
	}
	hasDate := asOf != ""
	hasInstant := asOfInstant != ""
	switch {
	case hasDate && hasInstant:
		return ResolvedCloseDate{}, contractjson.At("asOfInstant", errors.New("asOf and asOfInstant are mutually exclusive; supply exactly one"))
	case !hasDate && !hasInstant:
		return ResolvedCloseDate{}, contractjson.At("asOf", errors.New("either asOf or asOfInstant is required"))
	case hasDate:
		if err := validateOtherAssetEffectiveAt(asOf); err != nil {
			return ResolvedCloseDate{}, contractjson.At("asOf", err)
		}
		return ResolvedCloseDate{
			AsOf:              asOf,
			ReportingTimezone: tz,
		}, nil
	default:
		if err := ValidateNoSecretMaterial("", asOfInstant); err != nil {
			return ResolvedCloseDate{}, contractjson.At("asOfInstant", err)
		}
		instant, err := storage.ValidateRecordedAt(asOfInstant)
		if err != nil {
			return ResolvedCloseDate{}, contractjson.At("asOfInstant", errors.New("asOfInstant must be a valid RFC 3339 timestamp with explicit timezone offset"))
		}
		inLoc := instant.In(loc)
		if inLoc.Year() < 1 || inLoc.Year() > 9999 {
			return ResolvedCloseDate{}, contractjson.At("asOfInstant", errors.New("asOfInstant resolved year must be in [1, 9999]"))
		}
		return ResolvedCloseDate{
			AsOf:              inLoc.Format(time.DateOnly),
			ReportingTimezone: tz,
		}, nil
	}
}

func decodeClosePolicyStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[ClosePolicy], error) {
	var zero VersionedEnvelope[ClosePolicy]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored close policy record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored close policy record revision")
	}
	env, err := DecodeVersioned[ClosePolicy]([]byte(stored.Envelope), ClosePolicySchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored close policy revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeClosePolicyCurrentRecord(env VersionedEnvelope[ClosePolicy], rev int64) ([]byte, json.RawMessage, error) {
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

func readActiveClosePolicy(tx household.Reader) (int64, VersionedEnvelope[ClosePolicy], error) {
	var zero VersionedEnvelope[ClosePolicy]
	raw, err := tx.Get(storage.K(closePolicyCollection, ClosePolicyDefaultID))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound("close policy not found")
		}
		return 0, zero, err
	}
	rev, env, err := decodeClosePolicyStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound("close policy not found")
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored close policy payload: %w", err)
	}
	env.Payload = canon
	return rev, env, nil
}

// readActiveClosePolicyTx reads the current active singleton ClosePolicy inside
// an existing read or write transaction. When no active policy exists (never
// created or currently tombstoned), it returns (nil, false, nil). Stored
// records with schemaVersion > ClosePolicySchemaVersion fail closed with
// ErrUnsupportedSchemaVersion.
func readActiveClosePolicyTx(tx household.Reader) (*VersionedEnvelope[ClosePolicy], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	_, env, err := readActiveClosePolicy(tx)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &env, true, nil
}

// readClosePolicyAsOfTx bi-temporally resolves the singleton ClosePolicy
// effective on asOf (YYYY-MM-DD) from v1/closepolicyrev inside an existing read
// or write transaction. When no active policy existed as of asOf (or the
// winning revision as of asOf is tombstoned), it returns (nil, false, nil).
// Any stored revision with schemaVersion > ClosePolicySchemaVersion fails
// closed with ErrUnsupportedSchemaVersion.
func readClosePolicyAsOfTx(tx household.Reader, asOf string) (*VersionedEnvelope[ClosePolicy], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateOtherAssetEffectiveAt(asOf); err != nil {
		return nil, false, contractjson.At("asOf", err)
	}
	storedEnv, err := storage.ReadAsOf[ClosePolicy](
		tx,
		closePolicyRevisionCollection,
		[]string{ClosePolicyDefaultID},
		storage.AsOfQuery{EffectiveDate: asOf},
		ClosePolicySchemaVersion,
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
		return nil, false, fmt.Errorf("invalid stored close policy payload: %w", err)
	}
	env.Payload = canon
	return &env, true, nil
}

func validateClosePolicyRecordedAt(recordedAt time.Time) (time.Time, error) {
	if recordedAt.IsZero() {
		return time.Time{}, contractjson.At("recordedAt", errors.New("recordedAt must be a non-zero host timestamp"))
	}
	utc := recordedAt.UTC()
	if utc.Year() < 1 || utc.Year() > 9999 {
		return time.Time{}, contractjson.At("recordedAt", errors.New("recordedAt year must be in [1, 9999]"))
	}
	return utc, nil
}

func saveClosePolicyTx(tx household.Writer, now time.Time, req SaveClosePolicyRequest) (VersionedEnvelope[ClosePolicy], error) {
	var zero VersionedEnvelope[ClosePolicy]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	utcNow, err := validateClosePolicyRecordedAt(now)
	if err != nil {
		return zero, err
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
	curRev, curEnv, err := readActiveClosePolicy(tx)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision.IsEmpty() {
			return zero, errAlreadyExists("close policy already exists")
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("close policy is at revision %s", RevisionFromInt64(curRev)))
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
		latestRev, histErr := storage.LatestRevision(tx, closePolicyRevisionCollection, []string{ClosePolicyDefaultID})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev == 0 {
			if !canonReq.ExpectedRevision.IsEmpty() {
				return zero, errNotFound("close policy not found")
			}
			nextRev = 1
		} else {
			latestKey := household.Key{
				Collection: closePolicyRevisionCollection,
				Parts:      []string{ClosePolicyDefaultID, storage.FormatRevisionKey(latestRev)},
			}
			rawLatest, getErr := tx.Get(latestKey)
			if getErr != nil {
				return zero, getErr
			}
			_, latestEnv, decErr := decodeClosePolicyStoredEnvelope(rawLatest)
			if decErr != nil {
				return zero, decErr
			}
			if latestEnv.Status != EnvelopeStatusTombstoned {
				return zero, fmt.Errorf("stored close policy latest revision %d has status %q without active current row", latestRev, latestEnv.Status)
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
						return zero, errRevisionConflict(fmt.Sprintf("archived close policy is at revision %s", RevisionFromInt64(latestRev)))
					}
					return zero, err
				}
			}
		}
	default:
		return zero, err
	}

	env := VersionedEnvelope[ClosePolicy]{
		SchemaVersion: ClosePolicySchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    utcNow.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       canonReq.Payload,
	}
	currentBytes, payloadRaw, err := encodeClosePolicyCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  closePolicyCurrentCollection,
		RevisionCollection: closePolicyRevisionCollection,
		EntityParts:        []string{ClosePolicyDefaultID},
		CurrentValue:       currentBytes,
		SchemaVersion:      ClosePolicySchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        canonReq.EffectiveAt,
		RecordedAt:         utcNow,
		ActorEntityID:      canonReq.ActorEntityID,
		SourceDocID:        canonReq.SourceDocID,
		ProposalID:         canonReq.ProposalID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}
	return env, nil
}

// SaveClosePolicy creates, replaces, or monotonically re-adopts the singleton
// "default" ClosePolicy in one atomic transaction over v1/closepolicy and
// append-only v1/closepolicyrev using C0 WriteDual. Callers must supply a
// non-zero host recording instant (recordedAt); planning never reads the wall
// clock directly.
func (h *Household) SaveClosePolicy(ctx context.Context, recordedAt time.Time, req SaveClosePolicyRequest) (VersionedEnvelope[ClosePolicy], error) {
	if h.isStandingAuthScoped() {
		return VersionedEnvelope[ClosePolicy]{}, newStandingAuthDeniedError(StandingAuthReasonProhibitedSelfEscalation)
	}
	utcNow, err := validateClosePolicyRecordedAt(recordedAt)
	if err != nil {
		return VersionedEnvelope[ClosePolicy]{}, err
	}
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[ClosePolicy]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[ClosePolicy], error) {
		return saveClosePolicyTx(tx, utcNow, req)
	})
}

// GetClosePolicy returns the singleton ClosePolicy. When req.AsOf is empty it
// reads the current active row from v1/closepolicy; when req.AsOf is supplied
// (YYYY-MM-DD) it resolves bi-temporally from v1/closepolicyrev via
// storage.ReadAsOf. Returns ErrNotFound when absent or tombstoned, and fails
// closed with ErrUnsupportedSchemaVersion when a stored envelope has
// schemaVersion > ClosePolicySchemaVersion.
func (h *Household) GetClosePolicy(ctx context.Context, req GetClosePolicyRequest) (VersionedEnvelope[ClosePolicy], error) {
	var zero VersionedEnvelope[ClosePolicy]
	if err := req.Validate(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[ClosePolicy], error) {
		var (
			env *VersionedEnvelope[ClosePolicy]
			ok  bool
			err error
		)
		if req.AsOf == "" {
			env, ok, err = readActiveClosePolicyTx(tx)
		} else {
			env, ok, err = readClosePolicyAsOfTx(tx, req.AsOf)
		}
		if err != nil {
			return zero, err
		}
		if !ok {
			if req.AsOf == "" {
				return zero, errNotFound("close policy not found")
			}
			return zero, errNotFound(fmt.Sprintf("close policy not found as of %s", req.AsOf))
		}
		return *env, nil
	})
}

func archiveClosePolicyTx(tx household.Writer, now time.Time, req ArchiveClosePolicyRequest) (VersionedEnvelope[ClosePolicy], error) {
	var zero VersionedEnvelope[ClosePolicy]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	utcNow, err := validateClosePolicyRecordedAt(now)
	if err != nil {
		return zero, err
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveClosePolicy(tx)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("close policy is at revision %s", RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  closePolicyCurrentCollection,
		RevisionCollection: closePolicyRevisionCollection,
		EntityParts:        []string{ClosePolicyDefaultID},
		SchemaVersion:      ClosePolicySchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        req.EffectiveAt,
		RecordedAt:         utcNow,
		ActorEntityID:      req.ActorEntityID,
		SourceDocID:        req.SourceDocID,
		ProposalID:         req.ProposalID,
		Payload:            json.RawMessage(payloadRaw),
	}); err != nil {
		return zero, err
	}
	return VersionedEnvelope[ClosePolicy]{
		SchemaVersion: ClosePolicySchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusTombstoned,
		EffectiveAt:   req.EffectiveAt,
		RecordedAt:    utcNow.Format(time.RFC3339Nano),
		ActorEntityID: req.ActorEntityID,
		SourceDocID:   req.SourceDocID,
		ProposalID:    req.ProposalID,
		Payload:       curEnv.Payload,
	}, nil
}

// ArchiveClosePolicy tombstones the active singleton ClosePolicy at
// req.ExpectedRevision == N in one atomic transaction via storage.TombstoneDual,
// appending tombstoned revision N+1 to v1/closepolicyrev and deleting the
// active row from v1/closepolicy while preserving immutable revision history
// for audit-log and bi-temporal AsOf replay. Callers must supply a non-zero
// host recording instant (recordedAt); planning never reads the wall clock
// directly.
func (h *Household) ArchiveClosePolicy(ctx context.Context, recordedAt time.Time, req ArchiveClosePolicyRequest) (VersionedEnvelope[ClosePolicy], error) {
	if h.isStandingAuthScoped() {
		return VersionedEnvelope[ClosePolicy]{}, newStandingAuthDeniedError(StandingAuthReasonProhibitedSelfEscalation)
	}
	utcNow, err := validateClosePolicyRecordedAt(recordedAt)
	if err != nil {
		return VersionedEnvelope[ClosePolicy]{}, err
	}
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[ClosePolicy]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[ClosePolicy], error) {
		return archiveClosePolicyTx(tx, utcNow, req)
	})
}
