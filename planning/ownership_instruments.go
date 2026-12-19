package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// SaveEstateInstrumentRequest creates or replaces an EstateInstrument using
// optimistic expectedRevision locking and C0 versioned envelope provenance.
// Omit ExpectedRevision to create; supply the observed revision string to replace.
type SaveEstateInstrumentRequest struct {
	Payload          EstateInstrument `json:"payload"`
	EffectiveAt      string           `json:"effectiveAt"`
	ExpectedRevision Revision         `json:"expectedRevision,omitempty"`
	ActorEntityID    string           `json:"actorEntityId,omitempty"`
	SourceDocID      string           `json:"sourceDocId,omitempty"`
	ProposalID       string           `json:"proposalId,omitempty"`
}

func (q *SaveEstateInstrumentRequest) UnmarshalJSON(raw []byte) error {
	type wire SaveEstateInstrumentRequest
	return contractjson.Object(raw, (*wire)(q))
}

// ArchiveEstateInstrumentRequest tombstones an active EstateInstrument at its
// observed revision while keeping its ID reserved in revision history.
type ArchiveEstateInstrumentRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

func (q *ArchiveEstateInstrumentRequest) UnmarshalJSON(raw []byte) error {
	type wire ArchiveEstateInstrumentRequest
	return contractjson.Object(raw, (*wire)(q))
}

func cloneNormalizedEstateInstrument(inst EstateInstrument) EstateInstrument {
	out := inst
	out.SubjectRefs = slices.Clone(inst.SubjectRefs)
	if inst.Appointments == nil {
		out.Appointments = []EstateAppointment{}
	} else {
		out.Appointments = slices.Clone(inst.Appointments)
	}
	return out
}

func estateInstrumentReferencesEntity(inst EstateInstrument, targetRef AssetRef) bool {
	if slices.Contains(inst.SubjectRefs, targetRef) {
		return true
	}
	for _, appt := range inst.Appointments {
		if appt.EntityRef == targetRef || appt.WardRef == targetRef {
			return true
		}
	}
	return false
}

func readActiveEstateInstrument(tx household.Reader, id string) (int64, VersionedEnvelope[EstateInstrument], error) {
	raw, err := tx.Get(storage.K(estateInstrumentCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, VersionedEnvelope[EstateInstrument]{}, errNotFound(fmt.Sprintf("estate instrument %q not found", id))
		}
		return 0, VersionedEnvelope[EstateInstrument]{}, err
	}
	rev, env, err := decodeOwnershipStoredEnvelope[EstateInstrument](raw)
	if err != nil {
		return 0, VersionedEnvelope[EstateInstrument]{}, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, VersionedEnvelope[EstateInstrument]{}, errNotFound(fmt.Sprintf("estate instrument %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, VersionedEnvelope[EstateInstrument]{}, fmt.Errorf("stored estate instrument payload id %q does not match key %q", env.Payload.ID, id)
	}
	env.Payload = cloneNormalizedEstateInstrument(env.Payload)
	return rev, env, nil
}

func listActiveEstateInstrumentsTx(tx household.Reader) ([]VersionedEnvelope[EstateInstrument], error) {
	rows, err := storage.Scan(tx, estateInstrumentCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[EstateInstrument], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeOwnershipStoredEnvelope[EstateInstrument](row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored estate instrument payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		env.Payload = cloneNormalizedEstateInstrument(env.Payload)
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[EstateInstrument]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func resolveEstateInstrumentEntities(tx household.Reader, inst EstateInstrument) error {
	reqSubjectKind := inst.Kind.RequiredSubjectEntityKind()
	for i, ref := range inst.SubjectRefs {
		idx := strconv.Itoa(i)
		_, rawID, err := ref.Split()
		if err != nil {
			return contractjson.At("payload", contractjson.At("subjectRefs", contractjson.At(idx, err)))
		}
		_, entEnv, err := readActiveHouseholdEntity(tx, rawID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At("subjectRefs", contractjson.At(idx, fmt.Errorf("entity %q does not exist or is archived", ref))))
			}
			return err
		}
		if entEnv.Payload.Kind != reqSubjectKind {
			return contractjson.At("payload", contractjson.At("subjectRefs", contractjson.At(idx, fmt.Errorf("entity %q has kind %q; %s instrument requires %s subject", ref, entEnv.Payload.Kind, inst.Kind, reqSubjectKind))))
		}
	}

	for i, appt := range inst.Appointments {
		idx := strconv.Itoa(i)
		_, rawID, err := appt.EntityRef.Split()
		if err != nil {
			return contractjson.At("payload", contractjson.At("appointments", contractjson.At(idx, contractjson.At("entityRef", err))))
		}
		_, entEnv, err := readActiveHouseholdEntity(tx, rawID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At("appointments", contractjson.At(idx, contractjson.At("entityRef", fmt.Errorf("entity %q does not exist or is archived", appt.EntityRef)))))
			}
			return err
		}
		if entEnv.Payload.Kind != HouseholdEntityPerson {
			return contractjson.At("payload", contractjson.At("appointments", contractjson.At(idx, contractjson.At("entityRef", fmt.Errorf("entity %q has kind %q; %s appointment requires a person entity", appt.EntityRef, entEnv.Payload.Kind, appt.Role)))))
		}

		if appt.WardRef != "" {
			_, wardID, err := appt.WardRef.Split()
			if err != nil {
				return contractjson.At("payload", contractjson.At("appointments", contractjson.At(idx, contractjson.At("wardRef", err))))
			}
			_, wardEnv, err := readActiveHouseholdEntity(tx, wardID)
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					return contractjson.At("payload", contractjson.At("appointments", contractjson.At(idx, contractjson.At("wardRef", fmt.Errorf("entity %q does not exist or is archived", appt.WardRef)))))
				}
				return err
			}
			if wardEnv.Payload.Kind != HouseholdEntityPerson {
				return contractjson.At("payload", contractjson.At("appointments", contractjson.At(idx, contractjson.At("wardRef", fmt.Errorf("entity %q has kind %q; guardian wardRef requires a person entity", appt.WardRef, wardEnv.Payload.Kind)))))
			}
		}
	}
	return nil
}

func validateSaveEstateInstrumentRequest(req SaveEstateInstrumentRequest) (EstateInstrument, error) {
	payload := cloneNormalizedEstateInstrument(req.Payload)
	if err := payload.Validate(); err != nil {
		return EstateInstrument{}, contractjson.At("payload", err)
	}
	if err := storage.ValidateEffectiveAt(req.EffectiveAt); err != nil {
		return EstateInstrument{}, contractjson.At("effectiveAt", err)
	}
	if err := validateCreateOrEditCounterRevision("expectedRevision", req.ExpectedRevision); err != nil {
		return EstateInstrument{}, err
	}
	if err := validateOwnershipProvenance(req.ActorEntityID, req.SourceDocID, req.ProposalID); err != nil {
		return EstateInstrument{}, err
	}
	return payload, nil
}

func saveEstateInstrumentTx(tx household.Writer, now time.Time, req SaveEstateInstrumentRequest) (VersionedEnvelope[EstateInstrument], error) {
	var zero VersionedEnvelope[EstateInstrument]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	payload, err := validateSaveEstateInstrumentRequest(req)
	if err != nil {
		return zero, err
	}

	id := payload.ID
	var nextRev int64
	curRev, _, err := readActiveEstateInstrument(tx, id)
	switch {
	case err == nil:
		if req.ExpectedRevision == "" {
			return zero, errAlreadyExists(fmt.Sprintf("estate instrument %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("estate instrument %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
	case errors.Is(err, ErrNotFound):
		_, hasHistory, histErr := latestOwnershipRevision[EstateInstrument](tx, estateInstrumentRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if req.ExpectedRevision == "" {
			if hasHistory {
				return zero, errAlreadyExists(fmt.Sprintf("estate instrument %q is archived and its ID remains reserved", id))
			}
			nextRev = 1
		} else {
			return zero, errNotFound(fmt.Sprintf("estate instrument %q not found", id))
		}
	default:
		return zero, err
	}

	if err := resolveEstateInstrumentEntities(tx, payload); err != nil {
		return zero, err
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[EstateInstrument]{
		SchemaVersion: ownershipSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   req.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: req.ActorEntityID,
		SourceDocID:   req.SourceDocID,
		ProposalID:    req.ProposalID,
		Payload:       payload,
	}
	currentBytes, payloadRaw, err := encodeOwnershipCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  estateInstrumentCurrentCollection,
		RevisionCollection: estateInstrumentRevisionCollection,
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

// SaveEstateInstrument creates or replaces an EstateInstrument in one transaction,
// validating all subjectRefs, appointment entityRefs, and guardian wardRefs against
// active HouseholdEntity records and required entity kinds before writing both
// v1/estateinstrument and append-only v1/estateinstrumentrev. Archived IDs remain reserved.
func (h *Household) SaveEstateInstrument(ctx context.Context, req SaveEstateInstrumentRequest) (VersionedEnvelope[EstateInstrument], error) {
	if _, err := validateSaveEstateInstrumentRequest(req); err != nil {
		return VersionedEnvelope[EstateInstrument]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[EstateInstrument], error) {
		return saveEstateInstrumentTx(tx, time.Now().UTC(), req)
	})
}

// GetEstateInstrument returns the current active VersionedEnvelope for id, or
// ErrNotFound when the key is missing or archived.
func (h *Household) GetEstateInstrument(ctx context.Context, id string) (VersionedEnvelope[EstateInstrument], error) {
	if !inventoryLabel(id) {
		return VersionedEnvelope[EstateInstrument]{}, contractjson.At("id", errors.New("id must be a nonempty label without surrounding whitespace or control characters"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[EstateInstrument], error) {
		_, env, err := readActiveEstateInstrument(tx, id)
		return env, err
	})
}

// ListEstateInstruments returns all active EstateInstrument envelopes ordered by
// ascending instrument ID, hiding tombstoned records.
func (h *Household) ListEstateInstruments(ctx context.Context) ([]VersionedEnvelope[EstateInstrument], error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[EstateInstrument], error) {
		return listActiveEstateInstrumentsTx(tx)
	})
}

func validateArchiveEstateInstrumentRequest(req ArchiveEstateInstrumentRequest) error {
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

func archiveEstateInstrumentTx(tx household.Writer, now time.Time, req ArchiveEstateInstrumentRequest) (VersionedEnvelope[EstateInstrument], error) {
	var zero VersionedEnvelope[EstateInstrument]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := validateArchiveEstateInstrumentRequest(req); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveEstateInstrument(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("estate instrument %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  estateInstrumentCurrentCollection,
		RevisionCollection: estateInstrumentRevisionCollection,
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
	return VersionedEnvelope[EstateInstrument]{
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

// ArchiveEstateInstrument tombstones an active EstateInstrument at its observed
// revision, removing it from v1/estateinstrument while preserving immutable
// revision history and reserving its ID.
func (h *Household) ArchiveEstateInstrument(ctx context.Context, req ArchiveEstateInstrumentRequest) (VersionedEnvelope[EstateInstrument], error) {
	if err := validateArchiveEstateInstrumentRequest(req); err != nil {
		return VersionedEnvelope[EstateInstrument]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[EstateInstrument], error) {
		return archiveEstateInstrumentTx(tx, time.Now().UTC(), req)
	})
}
