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

func decodeHouseholdGoalStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[HouseholdGoal], error) {
	var zero VersionedEnvelope[HouseholdGoal]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored household goal record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored household goal record revision")
	}
	env, err := DecodeVersioned[HouseholdGoal]([]byte(stored.Envelope), HouseholdGoalSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored household goal revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeHouseholdGoalCurrentRecord(env VersionedEnvelope[HouseholdGoal], rev int64) ([]byte, json.RawMessage, error) {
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

func readActiveHouseholdGoal(tx household.Reader, id string) (int64, VersionedEnvelope[HouseholdGoal], error) {
	var zero VersionedEnvelope[HouseholdGoal]
	raw, err := tx.Get(storage.K(householdGoalCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound(fmt.Sprintf("household goal %q not found", id))
		}
		return 0, zero, err
	}
	rev, env, err := decodeHouseholdGoalStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound(fmt.Sprintf("household goal %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, zero, fmt.Errorf("stored household goal payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored household goal payload: %w", err)
	}
	env.Payload = canon
	return rev, env, nil
}

func readActiveHouseholdGoalsTx(tx household.Reader) ([]VersionedEnvelope[HouseholdGoal], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := storage.Scan(tx, householdGoalCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[HouseholdGoal], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeHouseholdGoalStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored household goal payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored household goal payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[HouseholdGoal]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func listAllHouseholdGoalsTx(tx household.Reader) ([]VersionedEnvelope[HouseholdGoal], error) {
	active, err := readActiveHouseholdGoalsTx(tx)
	if err != nil {
		return nil, err
	}
	activeIDs := make(map[string]struct{}, len(active))
	for _, env := range active {
		activeIDs[env.Payload.ID] = struct{}{}
	}

	revRows, err := tx.Scan(householdGoalRevisionCollection, household.ScanOptions{})
	if err != nil {
		return nil, err
	}
	type latestRecord struct {
		rev int64
		env VersionedEnvelope[HouseholdGoal]
	}
	archivedLatest := make(map[string]latestRecord)
	for _, row := range revRows {
		if len(row.Parts) != 2 {
			return nil, fmt.Errorf("invalid stored household goal revision key %v", row.Parts)
		}
		keyRev, err := storage.ParseRevisionKey(row.Parts[1])
		if err != nil {
			return nil, fmt.Errorf("invalid stored household goal revision key %v: %w", row.Parts, err)
		}
		rev, env, err := decodeHouseholdGoalStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if rev != keyRev {
			return nil, fmt.Errorf("stored household goal revision %d does not match key revision %d", rev, keyRev)
		}
		id := row.Parts[0]
		if env.Payload.ID != id {
			return nil, fmt.Errorf("stored household goal revision payload id %q does not match key %q", env.Payload.ID, id)
		}
		if _, isActive := activeIDs[id]; isActive {
			continue
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored household goal revision payload: %w", err)
		}
		env.Payload = canon
		if prev, ok := archivedLatest[id]; !ok || rev > prev.rev {
			archivedLatest[id] = latestRecord{rev: rev, env: env}
		}
	}

	out := make([]VersionedEnvelope[HouseholdGoal], 0, len(active)+len(archivedLatest))
	out = append(out, active...)
	for id, rec := range archivedLatest {
		if rec.env.Status != EnvelopeStatusTombstoned {
			return nil, fmt.Errorf("stored household goal %q latest revision %d has status %q without active current row", id, rec.rev, rec.env.Status)
		}
		out = append(out, rec.env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[HouseholdGoal]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func readHouseholdGoalAsOfTx(tx household.Reader, id, asOf string) (*VersionedEnvelope[HouseholdGoal], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateHouseholdGoalID(id); err != nil {
		return nil, false, contractjson.At("id", err)
	}
	if err := validateOtherAssetEffectiveAt(asOf); err != nil {
		return nil, false, contractjson.At("asOf", err)
	}
	storedEnv, err := storage.ReadAsOf[HouseholdGoal](
		tx,
		householdGoalRevisionCollection,
		[]string{id},
		storage.AsOfQuery{EffectiveDate: asOf},
		HouseholdGoalSchemaVersion,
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
		return nil, false, fmt.Errorf("stored household goal payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return nil, false, fmt.Errorf("invalid stored household goal payload: %w", err)
	}
	env.Payload = canon
	return &env, true, nil
}

func listHouseholdGoalsAsOfTx(tx household.Reader, asOf string, includeArchived bool) ([]VersionedEnvelope[HouseholdGoal], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateOtherAssetEffectiveAt(asOf); err != nil {
		return nil, contractjson.At("asOf", err)
	}
	records, err := storage.ScanAsOf[HouseholdGoal](
		tx,
		householdGoalRevisionCollection,
		nil,
		storage.AsOfQuery{
			EffectiveDate:     asOf,
			IncludeTombstoned: includeArchived,
		},
		HouseholdGoalSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[HouseholdGoal], 0, len(records))
	for _, rec := range records {
		env := fromStorageEnvelope(rec.Envelope)
		if len(rec.EntityParts) != 1 || env.Payload.ID != rec.EntityParts[0] {
			return nil, fmt.Errorf("stored household goal payload id %q does not match key %v", env.Payload.ID, rec.EntityParts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored household goal payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[HouseholdGoal]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func householdGoalMatchesFilter(g HouseholdGoal, req ListHouseholdGoalsRequest) bool {
	if req.Category != "" && g.Category != req.Category {
		return false
	}
	if req.Status != "" && g.Status != req.Status {
		return false
	}
	if req.Priority != "" && g.Priority != req.Priority {
		return false
	}
	if req.EntityID != "" &&
		!slices.Contains(g.OwnerEntityIDs, req.EntityID) &&
		!slices.Contains(g.BeneficiaryEntityIDs, req.EntityID) {
		return false
	}
	return true
}

func validateHouseholdGoalDAGTx(tx household.Reader, candidate HouseholdGoal) error {
	active, err := readActiveHouseholdGoalsTx(tx)
	if err != nil {
		return err
	}
	goals := make([]HouseholdGoal, 0, len(active)+1)
	for _, env := range active {
		if env.Payload.ID == candidate.ID {
			continue
		}
		goals = append(goals, env.Payload)
	}
	goals = append(goals, candidate)
	if err := ValidateHouseholdGoalDependencyDAG(goals); err != nil {
		return contractjson.At("payload", err)
	}
	return nil
}

// getHouseholdGoalTx reads one HouseholdGoal envelope inside an existing read
// or write transaction. When req.AsOf is omitted it reads the active row from
// v1/householdgoal; when req.AsOf is supplied (YYYY-MM-DD) it resolves
// bi-temporally from v1/householdgoalrev via storage.ReadAsOf.
func getHouseholdGoalTx(tx household.Reader, req GetHouseholdGoalRequest) (VersionedEnvelope[HouseholdGoal], error) {
	var zero VersionedEnvelope[HouseholdGoal]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}
	if req.AsOf == "" {
		_, env, err := readActiveHouseholdGoal(tx, req.ID)
		return env, err
	}
	env, ok, err := readHouseholdGoalAsOfTx(tx, req.ID, req.AsOf)
	if err != nil {
		return zero, err
	}
	if !ok {
		return zero, errNotFound(fmt.Sprintf("household goal %q not found as of %s", req.ID, req.AsOf))
	}
	return *env, nil
}

// listHouseholdGoalsTx returns HouseholdGoal envelopes inside an existing read
// or write transaction, sorted ascending by ID and filtered conjunctively by
// asOf, category, status, priority, entityId (matching ownerEntityIds or
// beneficiaryEntityIds), and includeArchived.
func listHouseholdGoalsTx(tx household.Reader, req ListHouseholdGoalsRequest) ([]VersionedEnvelope[HouseholdGoal], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	var (
		all []VersionedEnvelope[HouseholdGoal]
		err error
	)
	switch {
	case req.AsOf != "":
		all, err = listHouseholdGoalsAsOfTx(tx, req.AsOf, req.IncludeArchived)
	case req.IncludeArchived:
		all, err = listAllHouseholdGoalsTx(tx)
	default:
		all, err = readActiveHouseholdGoalsTx(tx)
	}
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[HouseholdGoal], 0, len(all))
	for _, env := range all {
		if householdGoalMatchesFilter(env.Payload, req) {
			out = append(out, env)
		}
	}
	return out, nil
}

// saveHouseholdGoalTx creates, replaces, or monotonically re-adopts a
// HouseholdGoal inside an existing write transaction using C0 WriteDual on
// v1/householdgoal and v1/householdgoalrev. It enforces optimistic revision
// control, guarded idempotent no-ops, and cross-goal dependency DAG acyclicity
// across all active stored goals before committing any mutation.
func saveHouseholdGoalTx(tx household.Writer, now time.Time, req SaveHouseholdGoalRequest) (VersionedEnvelope[HouseholdGoal], error) {
	var zero VersionedEnvelope[HouseholdGoal]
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

	id := canonReq.Payload.ID
	var (
		nextRev int64
		curEnv  VersionedEnvelope[HouseholdGoal]
		isNoOp  bool
	)
	curRev, activeEnv, err := readActiveHouseholdGoal(tx, id)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision.IsEmpty() {
			return zero, errAlreadyExists(fmt.Sprintf("household goal %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("household goal %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		curPayloadRaw, marshalErr := json.Marshal(activeEnv.Payload)
		if marshalErr != nil {
			return zero, marshalErr
		}
		if bytes.Equal(newPayloadRaw, curPayloadRaw) &&
			canonReq.EffectiveAt == activeEnv.EffectiveAt &&
			canonReq.ActorEntityID == activeEnv.ActorEntityID &&
			canonReq.SourceDocID == activeEnv.SourceDocID &&
			canonReq.ProposalID == activeEnv.ProposalID {
			curEnv = activeEnv
			isNoOp = true
		}
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, householdGoalRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev == 0 {
			if !canonReq.ExpectedRevision.IsEmpty() {
				return zero, errNotFound(fmt.Sprintf("household goal %q not found", id))
			}
			nextRev = 1
		} else {
			latestKey := household.Key{
				Collection: householdGoalRevisionCollection,
				Parts:      []string{id, storage.FormatRevisionKey(latestRev)},
			}
			rawLatest, getErr := tx.Get(latestKey)
			if getErr != nil {
				return zero, getErr
			}
			_, latestEnv, decErr := decodeHouseholdGoalStoredEnvelope(rawLatest)
			if decErr != nil {
				return zero, decErr
			}
			if latestEnv.Status != EnvelopeStatusTombstoned {
				return zero, fmt.Errorf("stored household goal %q latest revision %d has status %q without active current row", id, latestRev, latestEnv.Status)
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
						return zero, errRevisionConflict(fmt.Sprintf("archived household goal %q is at revision %s", id, RevisionFromInt64(latestRev)))
					}
					return zero, err
				}
			}
		}
	default:
		return zero, err
	}

	if err := validateHouseholdGoalDAGTx(tx, canonReq.Payload); err != nil {
		return zero, err
	}
	if isNoOp {
		return curEnv, nil
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[HouseholdGoal]{
		SchemaVersion: HouseholdGoalSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       canonReq.Payload,
	}
	currentBytes, payloadRaw, err := encodeHouseholdGoalCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  householdGoalCurrentCollection,
		RevisionCollection: householdGoalRevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      HouseholdGoalSchemaVersion,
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

// archiveHouseholdGoalTx tombstones an active HouseholdGoal inside an existing
// write transaction at req.ExpectedRevision == N using C0 TombstoneDual on
// v1/householdgoal and v1/householdgoalrev.
func archiveHouseholdGoalTx(tx household.Writer, now time.Time, req ArchiveHouseholdGoalRequest) (VersionedEnvelope[HouseholdGoal], error) {
	var zero VersionedEnvelope[HouseholdGoal]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveHouseholdGoal(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("household goal %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  householdGoalCurrentCollection,
		RevisionCollection: householdGoalRevisionCollection,
		EntityParts:        []string{req.ID},
		SchemaVersion:      HouseholdGoalSchemaVersion,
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
	return VersionedEnvelope[HouseholdGoal]{
		SchemaVersion: HouseholdGoalSchemaVersion,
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

// SaveHouseholdGoal creates, replaces, or monotonically re-adopts a
// HouseholdGoal in one atomic transaction over v1/householdgoal and
// append-only v1/householdgoalrev using C0 WriteDual.
//
// Pre-write canonicalization, domain validation (including
// supersededByGoalId != id, self-dependency rejection, and offline
// secret/BIP-39 scanning) run before opening a write transaction so invalid
// requests leave zero partial rows. Inside the transaction, SaveHouseholdGoal
// rejects any direct or transitive cross-goal dependency cycle across active
// stored goals with ErrInvalidInput and zero mutation.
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
func (h *Household) SaveHouseholdGoal(ctx context.Context, req SaveHouseholdGoalRequest) (VersionedEnvelope[HouseholdGoal], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[HouseholdGoal]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[HouseholdGoal], error) {
		return saveHouseholdGoalTx(tx, time.Now().UTC(), req)
	})
}

// GetHouseholdGoal returns the HouseholdGoal identified by req.ID. When
// req.AsOf is empty it reads the current active row from v1/householdgoal;
// when req.AsOf is supplied (YYYY-MM-DD) it resolves bi-temporally from
// v1/householdgoalrev via storage.ReadAsOf. Returns ErrNotFound when absent
// or tombstoned, and fails closed with ErrUnsupportedSchemaVersion when a
// stored envelope has schemaVersion > HouseholdGoalSchemaVersion.
func (h *Household) GetHouseholdGoal(ctx context.Context, req GetHouseholdGoalRequest) (VersionedEnvelope[HouseholdGoal], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[HouseholdGoal]{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[HouseholdGoal], error) {
		return getHouseholdGoalTx(tx, req)
	})
}

// ListHouseholdGoals returns HouseholdGoal envelopes sorted ascending by ID,
// optionally filtered conjunctively by bi-temporal asOf, category, status,
// priority, entityId (matching ownerEntityIds or beneficiaryEntityIds), and
// includeArchived. Returns an empty non-nil slice on zero matches.
func (h *Household) ListHouseholdGoals(ctx context.Context, req ListHouseholdGoalsRequest) ([]VersionedEnvelope[HouseholdGoal], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[HouseholdGoal], error) {
		return listHouseholdGoalsTx(tx, req)
	})
}

// ArchiveHouseholdGoal tombstones the active HouseholdGoal identified by
// req.ID at req.ExpectedRevision == N in one atomic transaction via
// storage.TombstoneDual, appending tombstoned revision N+1 to
// v1/householdgoalrev and deleting the active row from v1/householdgoal while
// preserving immutable revision history for bi-temporal AsOf replay and
// monotonic re-adoption.
func (h *Household) ArchiveHouseholdGoal(ctx context.Context, req ArchiveHouseholdGoalRequest) (VersionedEnvelope[HouseholdGoal], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[HouseholdGoal]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[HouseholdGoal], error) {
		return archiveHouseholdGoalTx(tx, time.Now().UTC(), req)
	})
}
