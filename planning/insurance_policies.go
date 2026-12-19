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
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func decodeInsurancePolicyStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[InsurancePolicy], error) {
	var zero VersionedEnvelope[InsurancePolicy]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored insurance policy record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored insurance policy record revision")
	}
	env, err := DecodeVersioned[InsurancePolicy]([]byte(stored.Envelope), InsurancePolicySchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored insurance policy revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeInsurancePolicyCurrentRecord(env VersionedEnvelope[InsurancePolicy], rev int64) ([]byte, json.RawMessage, error) {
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

func cloneNormalizedInsurancePolicy(p InsurancePolicy) InsurancePolicy {
	out := p
	if p.Beneficiaries != nil {
		b := PolicyBeneficiaries{}
		if len(p.Beneficiaries.Primary) > 0 {
			b.Primary = slices.Clone(p.Beneficiaries.Primary)
			slices.SortFunc(b.Primary, func(a, c PolicyBeneficiaryShare) int {
				return strings.Compare(a.EntityID, c.EntityID)
			})
		}
		if len(p.Beneficiaries.Contingent) > 0 {
			b.Contingent = slices.Clone(p.Beneficiaries.Contingent)
			slices.SortFunc(b.Contingent, func(a, c PolicyBeneficiaryShare) int {
				return strings.Compare(a.EntityID, c.EntityID)
			})
		}
		out.Beneficiaries = &b
	}
	if len(p.DocumentRefIDs) == 0 {
		out.DocumentRefIDs = nil
	} else {
		out.DocumentRefIDs = slices.Clone(p.DocumentRefIDs)
		slices.Sort(out.DocumentRefIDs)
	}
	return out
}

func policyBeneficiariesEqual(a, b *PolicyBeneficiaries) bool {
	if a == nil || b == nil {
		return a == b
	}
	return slices.Equal(a.Primary, b.Primary) && slices.Equal(a.Contingent, b.Contingent)
}

func insurancePoliciesEqual(a, b InsurancePolicy) bool {
	return a.ID == b.ID &&
		a.Kind == b.Kind &&
		a.Carrier == b.Carrier &&
		a.PolicyNumber == b.PolicyNumber &&
		a.EmployerSponsored == b.EmployerSponsored &&
		a.InsuredEntityID == b.InsuredEntityID &&
		a.OwnerEntityID == b.OwnerEntityID &&
		a.LinkedAssetRef == b.LinkedAssetRef &&
		a.LinkedExpenseID == b.LinkedExpenseID &&
		a.CoverageAmount.Cents() == b.CoverageAmount.Cents() &&
		a.Deductible.Cents() == b.Deductible.Cents() &&
		a.AnnualPremium.Cents() == b.AnnualPremium.Cents() &&
		a.RenewalDate == b.RenewalDate &&
		a.TermEndDate == b.TermEndDate &&
		policyBeneficiariesEqual(a.Beneficiaries, b.Beneficiaries) &&
		slices.Equal(a.DocumentRefIDs, b.DocumentRefIDs)
}

func insurancePolicyReferencesEntity(p InsurancePolicy, entityID string) bool {
	if p.InsuredEntityID == entityID || p.OwnerEntityID == entityID {
		return true
	}
	if p.Beneficiaries == nil {
		return false
	}
	for _, share := range p.Beneficiaries.Primary {
		if share.EntityID == entityID {
			return true
		}
	}
	for _, share := range p.Beneficiaries.Contingent {
		if share.EntityID == entityID {
			return true
		}
	}
	return false
}

func readActiveInsurancePolicy(tx household.Reader, id string) (int64, VersionedEnvelope[InsurancePolicy], error) {
	raw, err := tx.Get(storage.K(insurancePolicyCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, VersionedEnvelope[InsurancePolicy]{}, errNotFound(fmt.Sprintf("insurance policy %q not found", id))
		}
		return 0, VersionedEnvelope[InsurancePolicy]{}, err
	}
	rev, env, err := decodeInsurancePolicyStoredEnvelope(raw)
	if err != nil {
		return 0, VersionedEnvelope[InsurancePolicy]{}, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, VersionedEnvelope[InsurancePolicy]{}, errNotFound(fmt.Sprintf("insurance policy %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, VersionedEnvelope[InsurancePolicy]{}, fmt.Errorf("stored insurance policy payload id %q does not match key %q", env.Payload.ID, id)
	}
	env.Payload = cloneNormalizedInsurancePolicy(env.Payload)
	return rev, env, nil
}

func listActiveInsurancePoliciesTx(tx household.Reader, filter ListInsurancePoliciesRequest) ([]VersionedEnvelope[InsurancePolicy], error) {
	rows, err := storage.Scan(tx, insurancePolicyCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[InsurancePolicy], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeInsurancePolicyStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored insurance policy payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		env.Payload = cloneNormalizedInsurancePolicy(env.Payload)
		if filter.Kind != "" && env.Payload.Kind != filter.Kind {
			continue
		}
		if filter.InsuredEntityID != "" && env.Payload.InsuredEntityID != filter.InsuredEntityID {
			continue
		}
		if filter.OwnerEntityID != "" && env.Payload.OwnerEntityID != filter.OwnerEntityID {
			continue
		}
		if filter.EmployerSponsored != nil && env.Payload.EmployerSponsored != *filter.EmployerSponsored {
			continue
		}
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[InsurancePolicy]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func resolveInsurancePolicyEntities(
	tx household.Reader,
	payload InsurancePolicy,
	origPrimary, origContingent []PolicyBeneficiaryShare,
) error {
	_, insuredEnv, err := readActiveHouseholdEntity(tx, payload.InsuredEntityID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return contractjson.At("payload", contractjson.At("insuredEntityId", fmt.Errorf("insured entity %q does not exist or is archived", payload.InsuredEntityID)))
		}
		return err
	}
	if payload.Kind.RequiresPersonInsured() && insuredEnv.Payload.Kind != HouseholdEntityPerson {
		return contractjson.At("payload", contractjson.At("insuredEntityId", fmt.Errorf("insured entity %q has kind %q; %s policy requires a person entity", payload.InsuredEntityID, insuredEnv.Payload.Kind, payload.Kind)))
	}

	if _, _, err := readActiveHouseholdEntity(tx, payload.OwnerEntityID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return contractjson.At("payload", contractjson.At("ownerEntityId", fmt.Errorf("owner entity %q does not exist or is archived", payload.OwnerEntityID)))
		}
		return err
	}

	if payload.Beneficiaries != nil {
		for _, tier := range []struct {
			name   string
			shares []PolicyBeneficiaryShare
		}{
			{"primary", origPrimary},
			{"contingent", origContingent},
		} {
			for i, share := range tier.shares {
				if _, _, err := readActiveHouseholdEntity(tx, share.EntityID); err != nil {
					if errors.Is(err, ErrNotFound) {
						return contractjson.At("payload", contractjson.At("beneficiaries", contractjson.At(tier.name, contractjson.At(strconv.Itoa(i), contractjson.At("entityId", fmt.Errorf("beneficiary entity %q does not exist or is archived", share.EntityID))))))
					}
					return err
				}
			}
		}
	}
	return nil
}

func resolveInsurancePolicyLinkedAssetRef(tx household.Reader, linkedAssetRef string) error {
	if linkedAssetRef == "" {
		return nil
	}
	canonical, err := ParseAssetRef(linkedAssetRef)
	if err != nil {
		return contractjson.At("payload", contractjson.At("linkedAssetRef", err))
	}
	kind, rawID, err := canonical.Split()
	if err != nil {
		return contractjson.At("payload", contractjson.At("linkedAssetRef", err))
	}
	switch kind {
	case AssetRefProperty:
		prop, err := readRealEstateProperty(tx, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return contractjson.At("payload", contractjson.At("linkedAssetRef", fmt.Errorf("native real estate property %q does not exist", rawID)))
			}
			return err
		}
		if prop.Property.Archived {
			return contractjson.At("payload", contractjson.At("linkedAssetRef", fmt.Errorf("native real estate property %q is archived", rawID)))
		}
		return nil
	case AssetRefOther:
		if _, _, err := readActiveOtherAsset(tx, rawID); err != nil {
			if errors.Is(err, ErrNotFound) {
				latestRev, histErr := storage.LatestRevision(tx, otherAssetRevisionCollection, []string{rawID})
				if histErr != nil {
					return histErr
				}
				if latestRev > 0 {
					return contractjson.At("payload", contractjson.At("linkedAssetRef", fmt.Errorf("native other asset %q is archived", rawID)))
				}
				return contractjson.At("payload", contractjson.At("linkedAssetRef", fmt.Errorf("native other asset %q does not exist", rawID)))
			}
			return err
		}
		return nil
	case AssetRefAccount:
		acct, err := readInvestmentAccount(tx, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return contractjson.At("payload", contractjson.At("linkedAssetRef", fmt.Errorf("native investment account %q does not exist", rawID)))
			}
			return err
		}
		if acct.Account.Archived {
			return contractjson.At("payload", contractjson.At("linkedAssetRef", fmt.Errorf("native investment account %q is archived", rawID)))
		}
		return nil
	case AssetRefGrant:
		grant, err := readEquityGrant(tx, rawID)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return contractjson.At("payload", contractjson.At("linkedAssetRef", fmt.Errorf("native equity grant %q does not exist", rawID)))
			}
			return err
		}
		if grant.Grant.Archived {
			return contractjson.At("payload", contractjson.At("linkedAssetRef", fmt.Errorf("native equity grant %q is archived", rawID)))
		}
		return nil
	default:
		return contractjson.At("payload", contractjson.At("linkedAssetRef", fmt.Errorf("linkedAssetRef prefix %q must be property, other, account, or grant", kind)))
	}
}

func resolveInsurancePolicyLinkedExpense(tx household.Reader, linkedExpenseID string) error {
	if linkedExpenseID == "" {
		return nil
	}
	plan, err := budget.Records(context.Background(), tx)
	if err != nil {
		return err
	}
	for i := range plan.Entries {
		entry := &plan.Entries[i]
		if entry.ID != linkedExpenseID {
			continue
		}
		if entry.Kind != "expense" {
			return contractjson.At("payload", contractjson.At("linkedExpenseId", fmt.Errorf("budget entry %q has kind %q; linkedExpenseId requires an expense entry", linkedExpenseID, entry.Kind)))
		}
		if entry.Statement != nil {
			return contractjson.At("payload", contractjson.At("linkedExpenseId", fmt.Errorf("budget entry %q is a card statement; linkedExpenseId requires a recurring expense", linkedExpenseID)))
		}
		switch entry.Frequency {
		case "weekly", "monthly", "quarterly", "annual":
			return nil
		default:
			return contractjson.At("payload", contractjson.At("linkedExpenseId", fmt.Errorf("budget expense %q has frequency %q; linkedExpenseId requires weekly, monthly, quarterly, or annual frequency", linkedExpenseID, entry.Frequency)))
		}
	}
	return contractjson.At("payload", contractjson.At("linkedExpenseId", fmt.Errorf("budget expense %q does not exist", linkedExpenseID)))
}

func resolveInsurancePolicyDocumentRefs(tx household.Reader, origDocRefIDs []string) error {
	for i, docID := range origDocRefIDs {
		if _, _, err := readActiveDocumentRef(tx, docID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("payload", contractjson.At("documentRefIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("document ref %q does not exist or is archived", docID))))
			}
			return err
		}
	}
	return nil
}

func saveInsurancePolicyTx(tx household.Writer, now time.Time, req SaveInsurancePolicyRequest) (VersionedEnvelope[InsurancePolicy], error) {
	var zero VersionedEnvelope[InsurancePolicy]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	var origPrimary, origContingent []PolicyBeneficiaryShare
	if req.Payload.Beneficiaries != nil {
		origPrimary = slices.Clone(req.Payload.Beneficiaries.Primary)
		origContingent = slices.Clone(req.Payload.Beneficiaries.Contingent)
	}
	origDocRefIDs := slices.Clone(req.Payload.DocumentRefIDs)

	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	payload := cloneNormalizedInsurancePolicy(canonReq.Payload)
	id := payload.ID

	var nextRev int64
	curRev, curEnv, err := readActiveInsurancePolicy(tx, id)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision == "" {
			return zero, errAlreadyExists(fmt.Sprintf("insurance policy %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("insurance policy %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		if insurancePoliciesEqual(payload, curEnv.Payload) &&
			canonReq.EffectiveAt == curEnv.EffectiveAt &&
			canonReq.ActorEntityID == curEnv.ActorEntityID &&
			canonReq.SourceDocID == curEnv.SourceDocID &&
			canonReq.ProposalID == curEnv.ProposalID {
			return curEnv, nil
		}
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, insurancePolicyRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if canonReq.ExpectedRevision == "" {
			if latestRev > 0 {
				return zero, errAlreadyExists(fmt.Sprintf("insurance policy %q is archived and its ID remains reserved", id))
			}
			nextRev = 1
		} else {
			return zero, errNotFound(fmt.Sprintf("insurance policy %q not found", id))
		}
	default:
		return zero, err
	}

	if err := resolveInsurancePolicyEntities(tx, payload, origPrimary, origContingent); err != nil {
		return zero, err
	}
	if err := resolveInsurancePolicyLinkedAssetRef(tx, payload.LinkedAssetRef); err != nil {
		return zero, err
	}
	if err := resolveInsurancePolicyLinkedExpense(tx, payload.LinkedExpenseID); err != nil {
		return zero, err
	}
	if err := resolveInsurancePolicyDocumentRefs(tx, origDocRefIDs); err != nil {
		return zero, err
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[InsurancePolicy]{
		SchemaVersion: InsurancePolicySchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       payload,
	}
	currentBytes, payloadRaw, err := encodeInsurancePolicyCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  insurancePolicyCurrentCollection,
		RevisionCollection: insurancePolicyRevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      InsurancePolicySchemaVersion,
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

// SaveInsurancePolicy creates or replaces an InsurancePolicy in one atomic
// transaction over v1/insurancepolicy and append-only v1/insurancepolicyrev
// using C0 WriteDual.
//
// Validation (including offline secret/BIP-39 rejection and exact-bps
// beneficiary rules) runs before any write, and all cross-domain references
// (active C1 HouseholdEntity insured/owner/beneficiaries, optional native
// linkedAssetRef, optional recurring Budget expense linkedExpenseId, and
// optional active C2 DocumentRef IDs) are verified atomically inside the write
// transaction without posting or mutating Budget cash. Omit ExpectedRevision to
// create (returning ErrAlreadyExists for active or archived IDs); supply the
// observed C0 revision to replace (returning ErrRevisionConflict on mismatch
// with zero revisions appended, or returning the current envelope unchanged on
// a guarded no-op).
func (h *Household) SaveInsurancePolicy(ctx context.Context, req SaveInsurancePolicyRequest) (VersionedEnvelope[InsurancePolicy], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[InsurancePolicy]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[InsurancePolicy], error) {
		return saveInsurancePolicyTx(tx, time.Now().UTC(), req)
	})
}

// GetInsurancePolicy returns the current active VersionedEnvelope for id, or
// ErrNotFound when the key is missing or archived.
func (h *Household) GetInsurancePolicy(ctx context.Context, id string) (VersionedEnvelope[InsurancePolicy], error) {
	if err := ValidateInsurancePolicyID(id); err != nil {
		return VersionedEnvelope[InsurancePolicy]{}, contractjson.At("id", err)
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[InsurancePolicy], error) {
		_, env, err := readActiveInsurancePolicy(tx, id)
		return env, err
	})
}

// ListInsurancePolicies returns active InsurancePolicy envelopes ordered by
// ascending ID, applying all supplied filter criteria conjunctively (exact AND
// on kind, insuredEntityId, ownerEntityId, and employerSponsored), hiding
// tombstoned records. Returns an empty non-nil slice on zero matches.
func (h *Household) ListInsurancePolicies(ctx context.Context, req ListInsurancePoliciesRequest) ([]VersionedEnvelope[InsurancePolicy], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[InsurancePolicy], error) {
		return listActiveInsurancePoliciesTx(tx, req)
	})
}

func archiveInsurancePolicyTx(tx household.Writer, now time.Time, req ArchiveInsurancePolicyRequest) (VersionedEnvelope[InsurancePolicy], error) {
	var zero VersionedEnvelope[InsurancePolicy]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveInsurancePolicy(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("insurance policy %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  insurancePolicyCurrentCollection,
		RevisionCollection: insurancePolicyRevisionCollection,
		EntityParts:        []string{req.ID},
		SchemaVersion:      InsurancePolicySchemaVersion,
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
	return VersionedEnvelope[InsurancePolicy]{
		SchemaVersion: InsurancePolicySchemaVersion,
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

// ArchiveInsurancePolicy tombstones an active InsurancePolicy at its observed
// revision in one transaction using C0 TombstoneDual, removing it from active
// reads and listings while preserving immutable revision history and
// permanently reserving its ID.
func (h *Household) ArchiveInsurancePolicy(ctx context.Context, req ArchiveInsurancePolicyRequest) (VersionedEnvelope[InsurancePolicy], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[InsurancePolicy]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[InsurancePolicy], error) {
		return archiveInsurancePolicyTx(tx, time.Now().UTC(), req)
	})
}
