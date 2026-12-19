package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// SaveOwnershipEdgeRequest creates or replaces an OwnershipEdge keyed by
// canonical assetRef using optimistic expectedRevision locking and C0 versioned
// envelope provenance. Omit ExpectedRevision to create; supply the observed
// revision string to replace.
type SaveOwnershipEdgeRequest struct {
	Payload          OwnershipEdge `json:"payload"`
	EffectiveAt      string        `json:"effectiveAt"`
	ExpectedRevision Revision      `json:"expectedRevision,omitempty"`
	ActorEntityID    string        `json:"actorEntityId,omitempty"`
	SourceDocID      string        `json:"sourceDocId,omitempty"`
	ProposalID       string        `json:"proposalId,omitempty"`
}

func (q *SaveOwnershipEdgeRequest) UnmarshalJSON(raw []byte) error {
	type wire SaveOwnershipEdgeRequest
	return contractjson.Object(raw, (*wire)(q))
}

// ArchiveOwnershipEdgeRequest tombstones an active OwnershipEdge at its observed
// revision while keeping its canonical assetRef reserved in revision history.
type ArchiveOwnershipEdgeRequest struct {
	AssetRef         AssetRef `json:"assetRef"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

func (q *ArchiveOwnershipEdgeRequest) UnmarshalJSON(raw []byte) error {
	type wire ArchiveOwnershipEdgeRequest
	return contractjson.Object(raw, (*wire)(q))
}

func cloneNormalizedOwnershipEdge(edge OwnershipEdge) OwnershipEdge {
	out := edge
	out.CurrentTitling.HolderRefs = slices.Clone(edge.CurrentTitling.HolderRefs)
	out.TargetTitling.HolderRefs = slices.Clone(edge.TargetTitling.HolderRefs)
	out.Owners = slices.Clone(edge.Owners)
	if len(edge.Beneficiaries.Primary) == 0 {
		out.Beneficiaries.Primary = nil
	} else {
		out.Beneficiaries.Primary = slices.Clone(edge.Beneficiaries.Primary)
	}
	if len(edge.Beneficiaries.Contingent) == 0 {
		out.Beneficiaries.Contingent = nil
	} else {
		out.Beneficiaries.Contingent = slices.Clone(edge.Beneficiaries.Contingent)
	}
	return out
}

func ownershipEdgeReferencesEntity(edge OwnershipEdge, targetRef AssetRef) bool {
	if slices.Contains(edge.CurrentTitling.HolderRefs, targetRef) || edge.CurrentTitling.CustodianRef == targetRef {
		return true
	}
	if slices.Contains(edge.TargetTitling.HolderRefs, targetRef) || edge.TargetTitling.CustodianRef == targetRef {
		return true
	}
	for _, owner := range edge.Owners {
		if owner.EntityRef == targetRef {
			return true
		}
	}
	for _, ben := range edge.Beneficiaries.Primary {
		if ben.EntityRef == targetRef {
			return true
		}
	}
	for _, ben := range edge.Beneficiaries.Contingent {
		if ben.EntityRef == targetRef {
			return true
		}
	}
	return false
}

func validateOwnershipEdgeAssetRefKey(ref AssetRef) (AssetRef, error) {
	canonical, err := ParseAssetRef(string(ref))
	if err != nil {
		return "", contractjson.At("assetRef", err)
	}
	if !canonical.Kind().IsAsset() {
		return "", contractjson.At("assetRef", errors.New("assetRef must have kind account, property, policy, grant, or other"))
	}
	return canonical, nil
}

func readActiveOwnershipEdge(tx household.Reader, assetRef AssetRef) (int64, VersionedEnvelope[OwnershipEdge], error) {
	raw, err := tx.Get(storage.K(ownershipEdgeCollection, string(assetRef)))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, VersionedEnvelope[OwnershipEdge]{}, errNotFound(fmt.Sprintf("ownership edge %q not found", assetRef))
		}
		return 0, VersionedEnvelope[OwnershipEdge]{}, err
	}
	rev, env, err := decodeOwnershipStoredEnvelope[OwnershipEdge](raw)
	if err != nil {
		return 0, VersionedEnvelope[OwnershipEdge]{}, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, VersionedEnvelope[OwnershipEdge]{}, errNotFound(fmt.Sprintf("ownership edge %q not found", assetRef))
	}
	if env.Payload.AssetRef != assetRef {
		return 0, VersionedEnvelope[OwnershipEdge]{}, fmt.Errorf("stored ownership edge payload assetRef %q does not match key %q", env.Payload.AssetRef, assetRef)
	}
	env.Payload = cloneNormalizedOwnershipEdge(env.Payload)
	return rev, env, nil
}

func listActiveOwnershipEdgesTx(tx household.Reader) ([]VersionedEnvelope[OwnershipEdge], error) {
	rows, err := storage.Scan(tx, ownershipEdgeCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[OwnershipEdge], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeOwnershipStoredEnvelope[OwnershipEdge](row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || string(env.Payload.AssetRef) != row.Parts[0] {
			return nil, fmt.Errorf("stored ownership edge payload assetRef %q does not match key %v", env.Payload.AssetRef, row.Parts)
		}
		env.Payload = cloneNormalizedOwnershipEdge(env.Payload)
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[OwnershipEdge]) int {
		return CompareAssetRef(a.Payload.AssetRef, b.Payload.AssetRef)
	})
	return out, nil
}

func resolveOwnershipEdgeTarget(tx household.Reader, assetRef AssetRef) error {
	kind, rawID, err := assetRef.Split()
	if err != nil {
		return contractjson.At("payload", contractjson.At("assetRef", err))
	}
	switch kind {
	case AssetRefAccount:
		acct, err := readInvestmentAccount(tx, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return contractjson.At("payload", contractjson.At("assetRef", fmt.Errorf("native investment account %q does not exist", rawID)))
			}
			return err
		}
		if acct.Account.Archived {
			return contractjson.At("payload", contractjson.At("assetRef", fmt.Errorf("native investment account %q is archived", rawID)))
		}
		return nil
	case AssetRefProperty:
		prop, err := readRealEstateProperty(tx, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return contractjson.At("payload", contractjson.At("assetRef", fmt.Errorf("native real estate property %q does not exist", rawID)))
			}
			return err
		}
		if prop.Property.Archived {
			return contractjson.At("payload", contractjson.At("assetRef", fmt.Errorf("native real estate property %q is archived", rawID)))
		}
		return nil
	case AssetRefGrant:
		grant, err := readEquityGrant(tx, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return contractjson.At("payload", contractjson.At("assetRef", fmt.Errorf("native equity grant %q does not exist", rawID)))
			}
			return err
		}
		if grant.Grant.Archived {
			return contractjson.At("payload", contractjson.At("assetRef", fmt.Errorf("native equity grant %q is archived", rawID)))
		}
		return nil
	case AssetRefPolicy:
		if ValidateInsurancePolicyID(rawID) != nil {
			// Household-declared external policy:<id> refs with non-slug IDs remain allowed.
			return nil
		}
		if _, _, err := readActiveInsurancePolicy(tx, rawID); err != nil {
			if !errors.Is(err, ErrNotFound) {
				return err
			}
			latestRev, histErr := storage.LatestRevision(tx, insurancePolicyRevisionCollection, []string{rawID})
			if histErr != nil {
				return histErr
			}
			if latestRev > 0 {
				return contractjson.At("payload", contractjson.At("assetRef", fmt.Errorf("native insurance policy %q is archived", rawID)))
			}
		}
		return nil
	case AssetRefOther:
		if ValidateOtherAssetID(rawID) != nil {
			// Household-declared external other:<id> refs with non-slug IDs remain allowed.
			return nil
		}
		if _, _, err := readActiveOtherAsset(tx, rawID); err != nil {
			if !errors.Is(err, ErrNotFound) {
				return err
			}
			latestRev, histErr := storage.LatestRevision(tx, otherAssetRevisionCollection, []string{rawID})
			if histErr != nil {
				return histErr
			}
			if latestRev > 0 {
				return contractjson.At("payload", contractjson.At("assetRef", fmt.Errorf("native other asset %q is archived", rawID)))
			}
		}
		return nil
	default:
		return contractjson.At("payload", contractjson.At("assetRef", errors.New("assetRef must have kind account, property, policy, grant, or other")))
	}
}

func resolveOwnershipEdgeTitleEntities(tx household.Reader, field string, title OwnershipTitle) error {
	reqKind := title.Kind.RequiredHolderEntityKind()
	for i, ref := range title.HolderRefs {
		idx := strconv.Itoa(i)
		_, rawID, err := ref.Split()
		if err != nil {
			return contractjson.At("payload", contractjson.At(field, contractjson.At("holderRefs", contractjson.At(idx, err))))
		}
		_, entEnv, err := readActiveHouseholdEntity(tx, rawID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At(field, contractjson.At("holderRefs", contractjson.At(idx, fmt.Errorf("entity %q does not exist or is archived", ref)))))
			}
			return err
		}
		if entEnv.Payload.Kind != reqKind {
			return contractjson.At("payload", contractjson.At(field, contractjson.At("holderRefs", contractjson.At(idx, fmt.Errorf("entity %q has kind %q; %s title requires %s holder", ref, entEnv.Payload.Kind, title.Kind, reqKind)))))
		}
	}
	if title.CustodianRef != "" {
		_, custID, err := title.CustodianRef.Split()
		if err != nil {
			return contractjson.At("payload", contractjson.At(field, contractjson.At("custodianRef", err)))
		}
		_, custEnv, err := readActiveHouseholdEntity(tx, custID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At(field, contractjson.At("custodianRef", fmt.Errorf("entity %q does not exist or is archived", title.CustodianRef))))
			}
			return err
		}
		if custEnv.Payload.Kind != HouseholdEntityPerson {
			return contractjson.At("payload", contractjson.At(field, contractjson.At("custodianRef", fmt.Errorf("entity %q has kind %q; %s custodianRef requires a person entity", title.CustodianRef, custEnv.Payload.Kind, title.Kind))))
		}
	}
	return nil
}

func resolveOwnershipEdgeEntities(tx household.Reader, edge OwnershipEdge) error {
	if err := resolveOwnershipEdgeTitleEntities(tx, "currentTitling", edge.CurrentTitling); err != nil {
		return err
	}
	if err := resolveOwnershipEdgeTitleEntities(tx, "targetTitling", edge.TargetTitling); err != nil {
		return err
	}
	reqOwnerKind := edge.CurrentTitling.Kind.RequiredHolderEntityKind()
	for i, owner := range edge.Owners {
		idx := strconv.Itoa(i)
		_, rawID, err := owner.EntityRef.Split()
		if err != nil {
			return contractjson.At("payload", contractjson.At("owners", contractjson.At(idx, contractjson.At("entityRef", err))))
		}
		_, entEnv, err := readActiveHouseholdEntity(tx, rawID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At("owners", contractjson.At(idx, contractjson.At("entityRef", fmt.Errorf("entity %q does not exist or is archived", owner.EntityRef)))))
			}
			return err
		}
		if entEnv.Payload.Kind != reqOwnerKind {
			return contractjson.At("payload", contractjson.At("owners", contractjson.At(idx, contractjson.At("entityRef", fmt.Errorf("entity %q has kind %q; %s title requires %s owner", owner.EntityRef, entEnv.Payload.Kind, edge.CurrentTitling.Kind, reqOwnerKind)))))
		}
	}
	for _, tier := range []struct {
		name   string
		shares []OwnershipShare
	}{
		{"primary", edge.Beneficiaries.Primary},
		{"contingent", edge.Beneficiaries.Contingent},
	} {
		for i, ben := range tier.shares {
			idx := strconv.Itoa(i)
			_, rawID, err := ben.EntityRef.Split()
			if err != nil {
				return contractjson.At("payload", contractjson.At("beneficiaries", contractjson.At(tier.name, contractjson.At(idx, contractjson.At("entityRef", err)))))
			}
			if _, _, err := readActiveHouseholdEntity(tx, rawID); err != nil {
				if errors.Is(err, ErrNotFound) {
					return contractjson.At("payload", contractjson.At("beneficiaries", contractjson.At(tier.name, contractjson.At(idx, contractjson.At("entityRef", fmt.Errorf("entity %q does not exist or is archived", ben.EntityRef))))))
				}
				return err
			}
		}
	}
	return nil
}

func validateSaveOwnershipEdgeRequest(req SaveOwnershipEdgeRequest) (OwnershipEdge, error) {
	payload := cloneNormalizedOwnershipEdge(req.Payload)
	if err := payload.Validate(); err != nil {
		return OwnershipEdge{}, contractjson.At("payload", err)
	}
	if err := storage.ValidateEffectiveAt(req.EffectiveAt); err != nil {
		return OwnershipEdge{}, contractjson.At("effectiveAt", err)
	}
	if err := validateCreateOrEditCounterRevision("expectedRevision", req.ExpectedRevision); err != nil {
		return OwnershipEdge{}, err
	}
	if err := validateOwnershipProvenance(req.ActorEntityID, req.SourceDocID, req.ProposalID); err != nil {
		return OwnershipEdge{}, err
	}
	return payload, nil
}

func saveOwnershipEdgeTx(tx household.Writer, now time.Time, req SaveOwnershipEdgeRequest) (VersionedEnvelope[OwnershipEdge], error) {
	var zero VersionedEnvelope[OwnershipEdge]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	payload, err := validateSaveOwnershipEdgeRequest(req)
	if err != nil {
		return zero, err
	}

	assetRef := payload.AssetRef
	key := string(assetRef)
	var nextRev int64
	curRev, _, err := readActiveOwnershipEdge(tx, assetRef)
	switch {
	case err == nil:
		if req.ExpectedRevision == "" {
			return zero, errAlreadyExists(fmt.Sprintf("ownership edge %q already exists", key))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("ownership edge %q is at revision %s", key, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
	case errors.Is(err, ErrNotFound):
		_, hasHistory, histErr := latestOwnershipRevision[OwnershipEdge](tx, ownershipEdgeRevisionCollection, []string{key})
		if histErr != nil {
			return zero, histErr
		}
		if req.ExpectedRevision == "" {
			if hasHistory {
				return zero, errAlreadyExists(fmt.Sprintf("ownership edge %q is archived and its assetRef remains reserved", key))
			}
			nextRev = 1
		} else {
			return zero, errNotFound(fmt.Sprintf("ownership edge %q not found", key))
		}
	default:
		return zero, err
	}

	if err := resolveOwnershipEdgeTarget(tx, assetRef); err != nil {
		return zero, err
	}
	if err := resolveOwnershipEdgeEntities(tx, payload); err != nil {
		return zero, err
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[OwnershipEdge]{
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
		CurrentCollection:  ownershipEdgeCurrentCollection,
		RevisionCollection: ownershipEdgeRevisionCollection,
		EntityParts:        []string{key},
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

// SaveOwnershipEdge creates or replaces an OwnershipEdge keyed by canonical
// assetRef in one transaction, resolving active native targets (account:,
// property:, grant:, and archived-guard checks for native policy: and other:)
// and active HouseholdEntity references with required entity kinds before
// writing both v1/ownershipedge and append-only v1/ownershipedgerev.
// Household-declared external policy:/other: refs without an archived native
// record remain allowed without URI dereferencing; doc: provenance is accepted
// without requiring a document registry. Archived assetRefs remain reserved.
func (h *Household) SaveOwnershipEdge(ctx context.Context, req SaveOwnershipEdgeRequest) (VersionedEnvelope[OwnershipEdge], error) {
	if _, err := validateSaveOwnershipEdgeRequest(req); err != nil {
		return VersionedEnvelope[OwnershipEdge]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[OwnershipEdge], error) {
		return saveOwnershipEdgeTx(tx, time.Now().UTC(), req)
	})
}

// GetOwnershipEdge returns the current active VersionedEnvelope for canonical
// assetRef, or ErrNotFound when the key is missing or archived.
func (h *Household) GetOwnershipEdge(ctx context.Context, assetRef AssetRef) (VersionedEnvelope[OwnershipEdge], error) {
	canonical, err := validateOwnershipEdgeAssetRefKey(assetRef)
	if err != nil {
		return VersionedEnvelope[OwnershipEdge]{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[OwnershipEdge], error) {
		_, env, err := readActiveOwnershipEdge(tx, canonical)
		return env, err
	})
}

// ListOwnershipEdges returns all active OwnershipEdge envelopes ordered by
// ascending canonical assetRef, hiding tombstoned records.
func (h *Household) ListOwnershipEdges(ctx context.Context) ([]VersionedEnvelope[OwnershipEdge], error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[OwnershipEdge], error) {
		return listActiveOwnershipEdgesTx(tx)
	})
}

func validateArchiveOwnershipEdgeRequest(req ArchiveOwnershipEdgeRequest) (AssetRef, error) {
	canonical, err := validateOwnershipEdgeAssetRefKey(req.AssetRef)
	if err != nil {
		return "", err
	}
	if err := storage.ValidateEffectiveAt(req.EffectiveAt); err != nil {
		return "", contractjson.At("effectiveAt", err)
	}
	if err := validateRequiredCounterRevision("expectedRevision", req.ExpectedRevision); err != nil {
		return "", err
	}
	if err := validateOwnershipProvenance(req.ActorEntityID, req.SourceDocID, req.ProposalID); err != nil {
		return "", err
	}
	return canonical, nil
}

func archiveOwnershipEdgeTx(tx household.Writer, now time.Time, req ArchiveOwnershipEdgeRequest) (VersionedEnvelope[OwnershipEdge], error) {
	var zero VersionedEnvelope[OwnershipEdge]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	canonical, err := validateArchiveOwnershipEdgeRequest(req)
	if err != nil {
		return zero, err
	}

	key := string(canonical)
	curRev, curEnv, err := readActiveOwnershipEdge(tx, canonical)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("ownership edge %q is at revision %s", key, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  ownershipEdgeCurrentCollection,
		RevisionCollection: ownershipEdgeRevisionCollection,
		EntityParts:        []string{key},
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
	return VersionedEnvelope[OwnershipEdge]{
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

// ArchiveOwnershipEdge tombstones an active OwnershipEdge at its observed
// revision, removing it from v1/ownershipedge while preserving immutable
// revision history and reserving its canonical assetRef.
func (h *Household) ArchiveOwnershipEdge(ctx context.Context, req ArchiveOwnershipEdgeRequest) (VersionedEnvelope[OwnershipEdge], error) {
	if _, err := validateArchiveOwnershipEdgeRequest(req); err != nil {
		return VersionedEnvelope[OwnershipEdge]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[OwnershipEdge], error) {
		return archiveOwnershipEdgeTx(tx, time.Now().UTC(), req)
	})
}
