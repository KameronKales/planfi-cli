package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	ownershipSchemaVersion      = 1
	maxOwnershipProvenanceRunes = 128

	householdEntityCollection         = "householdentity"
	householdEntityCurrentCollection  = "v1/householdentity"
	householdEntityRevisionCollection = "v1/householdentityrev"

	estateInstrumentCollection         = "estateinstrument"
	estateInstrumentCurrentCollection  = "v1/estateinstrument"
	estateInstrumentRevisionCollection = "v1/estateinstrumentrev"

	ownershipEdgeCollection         = "ownershipedge"
	ownershipEdgeCurrentCollection  = "v1/ownershipedge"
	ownershipEdgeRevisionCollection = "v1/ownershipedgerev"
)

// ErrAlreadyExists identifies an attempt to create a record whose key already
// exists or remains reserved after archival. It aliases ErrScenarioExists so
// CLI and MCP error mapping emit canonical error code "already_exists".
var ErrAlreadyExists = ErrScenarioExists

// ErrNotFound identifies a missing or archived active household record.
// It aliases household.ErrNotFound (and ErrScenarioNotFound) so CLI and MCP
// error mapping emit canonical error code "not_found".
var ErrNotFound = household.ErrNotFound

type sentinelMessageError struct {
	msg    string
	target error
}

func (e *sentinelMessageError) Error() string { return e.msg }
func (e *sentinelMessageError) Unwrap() error { return e.target }

func errAlreadyExists(msg string) error {
	return &sentinelMessageError{msg: msg, target: ErrAlreadyExists}
}

func errNotFound(msg string) error {
	return &sentinelMessageError{msg: msg, target: ErrNotFound}
}

func errRevisionConflict(msg string) error {
	return &sentinelMessageError{msg: msg, target: ErrRevisionConflict}
}

// SaveHouseholdEntityRequest creates or replaces a HouseholdEntity using
// optimistic expectedRevision locking and C0 versioned envelope provenance.
// Omit ExpectedRevision to create; supply the observed revision string to replace.
type SaveHouseholdEntityRequest struct {
	Payload          HouseholdEntity `json:"payload"`
	EffectiveAt      string          `json:"effectiveAt"`
	ExpectedRevision Revision        `json:"expectedRevision,omitempty"`
	ActorEntityID    string          `json:"actorEntityId,omitempty"`
	SourceDocID      string          `json:"sourceDocId,omitempty"`
	ProposalID       string          `json:"proposalId,omitempty"`
}

func (q *SaveHouseholdEntityRequest) UnmarshalJSON(raw []byte) error {
	type wire SaveHouseholdEntityRequest
	return contractjson.Object(raw, (*wire)(q))
}

// ArchiveHouseholdEntityRequest tombstones an active HouseholdEntity at its
// observed revision while keeping its ID reserved in revision history.
type ArchiveHouseholdEntityRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

func (q *ArchiveHouseholdEntityRequest) UnmarshalJSON(raw []byte) error {
	type wire ArchiveHouseholdEntityRequest
	return contractjson.Object(raw, (*wire)(q))
}

func validateOwnershipProvenance(actorEntityID, sourceDocID, proposalID string) error {
	for _, field := range []struct {
		name  string
		value string
	}{
		{"actorEntityId", actorEntityID},
		{"sourceDocId", sourceDocID},
		{"proposalId", proposalID},
	} {
		if field.value == "" {
			continue
		}
		if !utf8.ValidString(field.value) {
			return contractjson.At(field.name, fmt.Errorf("%s must be valid UTF-8", field.name))
		}
		if utf8.RuneCountInString(field.value) > maxOwnershipProvenanceRunes {
			return contractjson.At(field.name, fmt.Errorf("%s exceeds %d runes", field.name, maxOwnershipProvenanceRunes))
		}
		for _, r := range field.value {
			if r == 0 || unicode.IsControl(r) {
				return contractjson.At(field.name, fmt.Errorf("%s must not contain control characters", field.name))
			}
		}
	}
	return nil
}

func decodeOwnershipStoredEnvelope[T any](rawRow []byte) (int64, VersionedEnvelope[T], error) {
	var zero VersionedEnvelope[T]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored ownership record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored ownership record revision")
	}
	env, err := DecodeVersioned[T]([]byte(stored.Envelope), ownershipSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored ownership revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func latestOwnershipRevision[T any](tx household.Reader, revCollection string, entityParts []string) (int64, bool, error) {
	rows, err := tx.Scan(revCollection, household.ScanOptions{
		Prefix:  entityParts,
		Reverse: true,
		Limit:   1,
	})
	if err != nil {
		return 0, false, err
	}
	if len(rows) == 0 {
		return 0, false, nil
	}
	rev, _, err := decodeOwnershipStoredEnvelope[T](rows[0].Value)
	if err != nil {
		return 0, false, err
	}
	return rev, true, nil
}

func encodeOwnershipCurrentRecord[T any](env VersionedEnvelope[T], rev int64) ([]byte, json.RawMessage, error) {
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

func readActiveHouseholdEntity(tx household.Reader, id string) (int64, VersionedEnvelope[HouseholdEntity], error) {
	raw, err := tx.Get(storage.K(householdEntityCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, VersionedEnvelope[HouseholdEntity]{}, errNotFound(fmt.Sprintf("household entity %q not found", id))
		}
		return 0, VersionedEnvelope[HouseholdEntity]{}, err
	}
	rev, env, err := decodeOwnershipStoredEnvelope[HouseholdEntity](raw)
	if err != nil {
		return 0, VersionedEnvelope[HouseholdEntity]{}, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, VersionedEnvelope[HouseholdEntity]{}, errNotFound(fmt.Sprintf("household entity %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, VersionedEnvelope[HouseholdEntity]{}, fmt.Errorf("stored household entity payload id %q does not match key %q", env.Payload.ID, id)
	}
	return rev, env, nil
}

func ensureHouseholdEntityUnreferenced(tx household.Reader, id string) error {
	targetRef, err := FormatAssetRef(AssetRefEntity, id)
	if err != nil {
		return contractjson.At("id", err)
	}
	instruments, err := listActiveEstateInstrumentsTx(tx)
	if err != nil {
		return err
	}
	for _, env := range instruments {
		if estateInstrumentReferencesEntity(env.Payload, targetRef) {
			return contractjson.At("id", fmt.Errorf("cannot archive household entity %q: referenced by active estate instrument %q", id, env.Payload.ID))
		}
	}
	edges, err := listActiveOwnershipEdgesTx(tx)
	if err != nil {
		return err
	}
	for _, env := range edges {
		if ownershipEdgeReferencesEntity(env.Payload, targetRef) {
			return contractjson.At("id", fmt.Errorf("cannot archive household entity %q: referenced by active ownership edge %q", id, env.Payload.AssetRef))
		}
	}
	policies, err := listActiveInsurancePoliciesTx(tx, ListInsurancePoliciesRequest{})
	if err != nil {
		return err
	}
	for _, env := range policies {
		if insurancePolicyReferencesEntity(env.Payload, id) {
			return contractjson.At("id", fmt.Errorf("cannot archive household entity %q: referenced by active insurance policy %q", id, env.Payload.ID))
		}
	}
	return nil
}

func ensureHouseholdEntityKindChangeAllowed(tx household.Reader, id string, oldKind, newKind HouseholdEntityKind) error {
	if oldKind == newKind {
		return nil
	}
	targetRef, err := FormatAssetRef(AssetRefEntity, id)
	if err != nil {
		return contractjson.At("payload", contractjson.At("id", err))
	}
	instruments, err := listActiveEstateInstrumentsTx(tx)
	if err != nil {
		return err
	}
	for _, env := range instruments {
		inst := env.Payload
		if slices.Contains(inst.SubjectRefs, targetRef) && inst.Kind.RequiredSubjectEntityKind() != newKind {
			return contractjson.At("payload", contractjson.At("kind", fmt.Errorf(
				"cannot change household entity %q kind from %q to %q: referenced as subject by active %s instrument %q",
				id, oldKind, newKind, inst.Kind, inst.ID,
			)))
		}
		for _, appt := range inst.Appointments {
			if appt.EntityRef == targetRef && newKind != HouseholdEntityPerson {
				return contractjson.At("payload", contractjson.At("kind", fmt.Errorf(
					"cannot change household entity %q kind from %q to %q: appointed as %s in active estate instrument %q",
					id, oldKind, newKind, appt.Role, inst.ID,
				)))
			}
			if appt.WardRef == targetRef && newKind != HouseholdEntityPerson {
				return contractjson.At("payload", contractjson.At("kind", fmt.Errorf(
					"cannot change household entity %q kind from %q to %q: named as guardian ward in active estate instrument %q",
					id, oldKind, newKind, inst.ID,
				)))
			}
		}
	}
	edges, err := listActiveOwnershipEdgesTx(tx)
	if err != nil {
		return err
	}
	for _, env := range edges {
		edge := env.Payload
		if slices.Contains(edge.CurrentTitling.HolderRefs, targetRef) && edge.CurrentTitling.Kind.RequiredHolderEntityKind() != newKind {
			return contractjson.At("payload", contractjson.At("kind", fmt.Errorf(
				"cannot change household entity %q kind from %q to %q: referenced as current %s holder in active ownership edge %q",
				id, oldKind, newKind, edge.CurrentTitling.Kind, edge.AssetRef,
			)))
		}
		if edge.CurrentTitling.CustodianRef == targetRef && newKind != HouseholdEntityPerson {
			return contractjson.At("payload", contractjson.At("kind", fmt.Errorf(
				"cannot change household entity %q kind from %q to %q: referenced as current %s custodian in active ownership edge %q",
				id, oldKind, newKind, edge.CurrentTitling.Kind, edge.AssetRef,
			)))
		}
		if slices.Contains(edge.TargetTitling.HolderRefs, targetRef) && edge.TargetTitling.Kind.RequiredHolderEntityKind() != newKind {
			return contractjson.At("payload", contractjson.At("kind", fmt.Errorf(
				"cannot change household entity %q kind from %q to %q: referenced as target %s holder in active ownership edge %q",
				id, oldKind, newKind, edge.TargetTitling.Kind, edge.AssetRef,
			)))
		}
		if edge.TargetTitling.CustodianRef == targetRef && newKind != HouseholdEntityPerson {
			return contractjson.At("payload", contractjson.At("kind", fmt.Errorf(
				"cannot change household entity %q kind from %q to %q: referenced as target %s custodian in active ownership edge %q",
				id, oldKind, newKind, edge.TargetTitling.Kind, edge.AssetRef,
			)))
		}
	}
	policies, err := listActiveInsurancePoliciesTx(tx, ListInsurancePoliciesRequest{})
	if err != nil {
		return err
	}
	for _, env := range policies {
		policy := env.Payload
		if policy.InsuredEntityID == id && policy.Kind.RequiresPersonInsured() && newKind != HouseholdEntityPerson {
			return contractjson.At("payload", contractjson.At("kind", fmt.Errorf(
				"cannot change household entity %q kind from %q to %q: insured by active %s insurance policy %q which requires person",
				id, oldKind, newKind, policy.Kind, policy.ID,
			)))
		}
	}
	return nil
}

func normalizeTxNow(now time.Time) time.Time {
	if now.IsZero() {
		return time.Now().UTC()
	}
	return now.UTC()
}

func validateSaveHouseholdEntityRequest(req SaveHouseholdEntityRequest) error {
	if err := req.Payload.Validate(); err != nil {
		return contractjson.At("payload", err)
	}
	if err := storage.ValidateEffectiveAt(req.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if err := validateCreateOrEditCounterRevision("expectedRevision", req.ExpectedRevision); err != nil {
		return err
	}
	if err := validateOwnershipProvenance(req.ActorEntityID, req.SourceDocID, req.ProposalID); err != nil {
		return err
	}
	return nil
}

func saveHouseholdEntityTx(tx household.Writer, now time.Time, req SaveHouseholdEntityRequest) (VersionedEnvelope[HouseholdEntity], error) {
	var zero VersionedEnvelope[HouseholdEntity]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := validateSaveHouseholdEntityRequest(req); err != nil {
		return zero, err
	}

	id := req.Payload.ID
	var nextRev int64
	curRev, curEnv, err := readActiveHouseholdEntity(tx, id)
	switch {
	case err == nil:
		if req.ExpectedRevision == "" {
			return zero, errAlreadyExists(fmt.Sprintf("household entity %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("household entity %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		if err := ensureHouseholdEntityKindChangeAllowed(tx, id, curEnv.Payload.Kind, req.Payload.Kind); err != nil {
			return zero, err
		}
	case errors.Is(err, ErrNotFound):
		_, hasHistory, histErr := latestOwnershipRevision[HouseholdEntity](tx, householdEntityRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if req.ExpectedRevision == "" {
			if hasHistory {
				return zero, errAlreadyExists(fmt.Sprintf("household entity %q is archived and its ID remains reserved", id))
			}
			nextRev = 1
		} else {
			return zero, errNotFound(fmt.Sprintf("household entity %q not found", id))
		}
	default:
		return zero, err
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[HouseholdEntity]{
		SchemaVersion: ownershipSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   req.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: req.ActorEntityID,
		SourceDocID:   req.SourceDocID,
		ProposalID:    req.ProposalID,
		Payload:       req.Payload,
	}
	currentBytes, payloadRaw, err := encodeOwnershipCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  householdEntityCurrentCollection,
		RevisionCollection: householdEntityRevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      ownershipSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        req.EffectiveAt,
		RecordedAt:         now,
		ActorEntityID:      req.ActorEntityID,
		SourceDocID:        req.SourceDocID,
		ProposalID:         req.ProposalID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}
	return env, nil
}

// SaveHouseholdEntity creates or replaces a HouseholdEntity in one transaction,
// writing both v1/householdentity and append-only v1/householdentityrev using C0
// VersionedEnvelope dual-write helpers. Archived IDs remain reserved.
func (h *Household) SaveHouseholdEntity(ctx context.Context, req SaveHouseholdEntityRequest) (VersionedEnvelope[HouseholdEntity], error) {
	if err := validateSaveHouseholdEntityRequest(req); err != nil {
		return VersionedEnvelope[HouseholdEntity]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[HouseholdEntity], error) {
		return saveHouseholdEntityTx(tx, time.Now().UTC(), req)
	})
}

// GetHouseholdEntity returns the current active VersionedEnvelope for id, or
// ErrNotFound when the key is missing or archived.
func (h *Household) GetHouseholdEntity(ctx context.Context, id string) (VersionedEnvelope[HouseholdEntity], error) {
	if !inventoryLabel(id) {
		return VersionedEnvelope[HouseholdEntity]{}, contractjson.At("id", errors.New("id must be a nonempty label without surrounding whitespace or control characters"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[HouseholdEntity], error) {
		_, env, err := readActiveHouseholdEntity(tx, id)
		return env, err
	})
}

// ListHouseholdEntities returns all active HouseholdEntity envelopes ordered by
// ascending entity ID, hiding tombstoned records.
func (h *Household) ListHouseholdEntities(ctx context.Context) ([]VersionedEnvelope[HouseholdEntity], error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[HouseholdEntity], error) {
		rows, err := storage.Scan(tx, householdEntityCollection)
		if err != nil {
			return nil, err
		}
		out := make([]VersionedEnvelope[HouseholdEntity], 0, len(rows))
		for _, row := range rows {
			_, env, err := decodeOwnershipStoredEnvelope[HouseholdEntity](row.Value)
			if err != nil {
				return nil, err
			}
			if env.Status != EnvelopeStatusActive {
				continue
			}
			if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
				return nil, fmt.Errorf("stored household entity payload id %q does not match key %v", env.Payload.ID, row.Parts)
			}
			out = append(out, env)
		}
		slices.SortFunc(out, func(a, b VersionedEnvelope[HouseholdEntity]) int {
			return strings.Compare(a.Payload.ID, b.Payload.ID)
		})
		return out, nil
	})
}

func validateArchiveHouseholdEntityRequest(req ArchiveHouseholdEntityRequest) error {
	if !inventoryLabel(req.ID) {
		return contractjson.At("id", errors.New("id must be a nonempty label without surrounding whitespace or control characters"))
	}
	if err := storage.ValidateEffectiveAt(req.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if err := validateRequiredCounterRevision("expectedRevision", req.ExpectedRevision); err != nil {
		return err
	}
	if err := validateOwnershipProvenance(req.ActorEntityID, req.SourceDocID, req.ProposalID); err != nil {
		return err
	}
	return nil
}

func archiveHouseholdEntityTx(tx household.Writer, now time.Time, req ArchiveHouseholdEntityRequest) (VersionedEnvelope[HouseholdEntity], error) {
	var zero VersionedEnvelope[HouseholdEntity]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := validateArchiveHouseholdEntityRequest(req); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveHouseholdEntity(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("household entity %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}
	if err := ensureHouseholdEntityUnreferenced(tx, req.ID); err != nil {
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  householdEntityCurrentCollection,
		RevisionCollection: householdEntityRevisionCollection,
		EntityParts:        []string{req.ID},
		SchemaVersion:      ownershipSchemaVersion,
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
	return VersionedEnvelope[HouseholdEntity]{
		SchemaVersion: ownershipSchemaVersion,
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

// ArchiveHouseholdEntity tombstones an active HouseholdEntity at its observed
// revision, removing it from v1/householdentity while preserving immutable
// revision history and reserving its ID. Archival fails atomically if any active
// EstateInstrument, active OwnershipEdge, or active InsurancePolicy still
// references the entity.
func (h *Household) ArchiveHouseholdEntity(ctx context.Context, req ArchiveHouseholdEntityRequest) (VersionedEnvelope[HouseholdEntity], error) {
	if err := validateArchiveHouseholdEntityRequest(req); err != nil {
		return VersionedEnvelope[HouseholdEntity]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[HouseholdEntity], error) {
		return archiveHouseholdEntityTx(tx, time.Now().UTC(), req)
	})
}
