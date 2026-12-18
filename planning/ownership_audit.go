package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// AuditHouseholdOwnership evaluates current household ownership, trust-funding,
// beneficiary-designation, retirement/HSA titling, and probate-screening state
// in a single read-only store snapshot. It returns deterministic,
// insertion-order-invariant findings ordered by canonical (ref, code, path)
// without mutating household records or valuations, and fails closed with a
// record location on corrupt persisted records, invalid shares, unsupported
// schema versions, or dangling entity references.
func (h *Household) AuditHouseholdOwnership(ctx context.Context, _ OwnershipAuditRequest) (OwnershipAuditResult, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) (OwnershipAuditResult, error) {
		return auditHouseholdOwnershipTx(ctx, tx)
	})
}

type ownershipAuditNativeAssets struct {
	accounts            map[AssetRef]InvestmentAccount
	properties          map[AssetRef]RealEstateProperty
	grants              map[AssetRef]EquityGrant
	otherAssets         map[AssetRef]OtherAsset
	archivedOtherAssets map[AssetRef]struct{}
	policies            map[AssetRef]InsurancePolicy
	archivedPolicies    map[AssetRef]struct{}
}

func auditHouseholdOwnershipTx(ctx context.Context, tx household.Reader) (OwnershipAuditResult, error) {
	if err := ctx.Err(); err != nil {
		return OwnershipAuditResult{}, err
	}

	activeEntities, err := loadAuditHouseholdEntities(tx)
	if err != nil {
		return OwnershipAuditResult{}, err
	}
	if err := validateAuditEstateInstruments(tx, activeEntities); err != nil {
		return OwnershipAuditResult{}, err
	}
	native, err := loadAuditNativeAssets(ctx, tx)
	if err != nil {
		return OwnershipAuditResult{}, err
	}
	activeEdges, err := loadAuditOwnershipEdges(tx, activeEntities)
	if err != nil {
		return OwnershipAuditResult{}, err
	}

	scopeSet := make(map[AssetRef]struct{}, len(native.accounts)+len(native.properties)+len(native.grants)+len(native.otherAssets)+len(native.policies)+len(activeEdges))
	for ref := range native.accounts {
		scopeSet[ref] = struct{}{}
	}
	for ref := range native.properties {
		scopeSet[ref] = struct{}{}
	}
	for ref := range native.grants {
		scopeSet[ref] = struct{}{}
	}
	for ref := range native.otherAssets {
		scopeSet[ref] = struct{}{}
	}
	for ref := range native.policies {
		scopeSet[ref] = struct{}{}
	}
	for ref := range activeEdges {
		scopeSet[ref] = struct{}{}
		if ref.Kind() == AssetRefOther {
			if _, ok := native.otherAssets[ref]; !ok {
				_, rawID, err := ref.Split()
				if err == nil && ValidateOtherAssetID(rawID) == nil {
					latestRev, err := storage.LatestRevision(tx, otherAssetRevisionCollection, []string{rawID})
					if err != nil {
						return OwnershipAuditResult{}, wrapCorruptStoredRecord("other_asset_revision", rawID, err)
					}
					if latestRev > 0 {
						native.archivedOtherAssets[ref] = struct{}{}
					}
				}
			}
		}
		if ref.Kind() == AssetRefPolicy {
			if _, ok := native.policies[ref]; !ok {
				_, rawID, err := ref.Split()
				if err == nil && ValidateInsurancePolicyID(rawID) == nil {
					latestRev, err := storage.LatestRevision(tx, insurancePolicyRevisionCollection, []string{rawID})
					if err != nil {
						return OwnershipAuditResult{}, wrapCorruptStoredRecord("insurance_policy_revision", rawID, err)
					}
					if latestRev > 0 {
						native.archivedPolicies[ref] = struct{}{}
					}
				}
			}
		}
	}

	if len(scopeSet) == 0 {
		return OwnershipAuditResult{
			Complete:       false,
			AssetsReviewed: 0,
			Findings:       []OwnershipAuditFinding{},
		}, nil
	}

	scopeRefs := make([]AssetRef, 0, len(scopeSet))
	for ref := range scopeSet {
		scopeRefs = append(scopeRefs, ref)
	}
	SortAssetRefs(scopeRefs)

	complete := true
	findings := make([]OwnershipAuditFinding, 0)
	for _, ref := range scopeRefs {
		edge, hasEdge := activeEdges[ref]
		if !hasEdge {
			findings = append(findings, OwnershipAuditFinding{
				Ref:  ref,
				Code: OwnershipFindingMissingEdge,
				Path: "",
			})
			complete = false
			continue
		}

		edgeFindings, edgeComplete := evaluateOwnershipEdgeAudit(ref, edge, native, activeEntities)
		findings = append(findings, edgeFindings...)
		if !edgeComplete {
			complete = false
		}
	}

	return OwnershipAuditResult{
		Complete:       complete,
		AssetsReviewed: len(scopeRefs),
		Findings:       CanonicalizeOwnershipAuditFindings(findings),
	}, nil
}

func wrapCorruptStoredRecord(collection, key string, err error) error {
	if errors.Is(err, ErrUnsupportedSchemaVersion) {
		return fmt.Errorf("%s %q: %w", collection, key, err)
	}
	if ptr, ok := contractjson.Pointer(err); ok {
		return fmt.Errorf("corrupt %s %q (%s): %s", collection, key, ptr, err.Error())
	}
	return fmt.Errorf("corrupt %s %q: %s", collection, key, err.Error())
}

func loadAuditHouseholdEntities(tx household.Reader) (map[AssetRef]HouseholdEntity, error) {
	rows, err := storage.Scan(tx, householdEntityCollection)
	if err != nil {
		return nil, err
	}
	out := make(map[AssetRef]HouseholdEntity, len(rows))
	for _, row := range rows {
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return nil, fmt.Errorf("corrupt household_entity key %v", row.Parts)
		}
		key := row.Parts[0]
		_, env, err := decodeOwnershipStoredEnvelope[HouseholdEntity](row.Value)
		if err != nil {
			return nil, wrapCorruptStoredRecord("household_entity", key, err)
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if env.Payload.ID != key {
			return nil, fmt.Errorf("corrupt household_entity %q (/id): payload id %q does not match key", key, env.Payload.ID)
		}
		if err := env.Payload.Validate(); err != nil {
			return nil, wrapCorruptStoredRecord("household_entity", key, err)
		}
		ref, err := env.Payload.Ref()
		if err != nil {
			return nil, wrapCorruptStoredRecord("household_entity", key, err)
		}
		out[ref] = env.Payload
	}
	return out, nil
}

func validateAuditEstateInstruments(tx household.Reader, activeEntities map[AssetRef]HouseholdEntity) error {
	rows, err := storage.Scan(tx, estateInstrumentCollection)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return fmt.Errorf("corrupt estate_instrument key %v", row.Parts)
		}
		key := row.Parts[0]
		_, env, err := decodeOwnershipStoredEnvelope[EstateInstrument](row.Value)
		if err != nil {
			return wrapCorruptStoredRecord("estate_instrument", key, err)
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if env.Payload.ID != key {
			return fmt.Errorf("corrupt estate_instrument %q (/id): payload id %q does not match key", key, env.Payload.ID)
		}
		inst := cloneNormalizedEstateInstrument(env.Payload)
		if err := inst.Validate(); err != nil {
			return wrapCorruptStoredRecord("estate_instrument", key, err)
		}
		reqSubjectKind := inst.Kind.RequiredSubjectEntityKind()
		for i, ref := range inst.SubjectRefs {
			ent, ok := activeEntities[ref]
			if !ok {
				return fmt.Errorf("corrupt estate_instrument %q (/subjectRefs/%d): dangling entity reference %q", key, i, ref)
			}
			if ent.Kind != reqSubjectKind {
				return fmt.Errorf("corrupt estate_instrument %q (/subjectRefs/%d): entity %q has kind %q; %s requires %s", key, i, ref, ent.Kind, inst.Kind, reqSubjectKind)
			}
		}
		for i, appt := range inst.Appointments {
			ent, ok := activeEntities[appt.EntityRef]
			if !ok {
				return fmt.Errorf("corrupt estate_instrument %q (/appointments/%d/entityRef): dangling entity reference %q", key, i, appt.EntityRef)
			}
			if ent.Kind != HouseholdEntityPerson {
				return fmt.Errorf("corrupt estate_instrument %q (/appointments/%d/entityRef): entity %q has kind %q; %s requires person", key, i, appt.EntityRef, ent.Kind, appt.Role)
			}
			if appt.WardRef != "" {
				ward, ok := activeEntities[appt.WardRef]
				if !ok {
					return fmt.Errorf("corrupt estate_instrument %q (/appointments/%d/wardRef): dangling entity reference %q", key, i, appt.WardRef)
				}
				if ward.Kind != HouseholdEntityPerson {
					return fmt.Errorf("corrupt estate_instrument %q (/appointments/%d/wardRef): entity %q has kind %q; guardian ward requires person", key, i, appt.WardRef, ward.Kind)
				}
			}
		}
	}
	return nil
}

func loadAuditNativeAssets(ctx context.Context, tx household.Reader) (ownershipAuditNativeAssets, error) {
	out := ownershipAuditNativeAssets{
		accounts:            make(map[AssetRef]InvestmentAccount),
		properties:          make(map[AssetRef]RealEstateProperty),
		grants:              make(map[AssetRef]EquityGrant),
		otherAssets:         make(map[AssetRef]OtherAsset),
		archivedOtherAssets: make(map[AssetRef]struct{}),
		policies:            make(map[AssetRef]InsurancePolicy),
		archivedPolicies:    make(map[AssetRef]struct{}),
	}

	if err := scanInvestmentAccounts(tx, func(detail InvestmentAccountDetail) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if detail.Account.Archived {
			return nil
		}
		ref, err := FormatAssetRef(AssetRefAccount, detail.Account.ID)
		if err != nil {
			return wrapCorruptStoredRecord("investment_account", detail.Account.ID, err)
		}
		out.accounts[ref] = detail.Account
		return nil
	}); err != nil {
		return ownershipAuditNativeAssets{}, err
	}

	propRows, err := storage.Scan(tx, realEstateCollection)
	if err != nil {
		return ownershipAuditNativeAssets{}, err
	}
	for _, row := range propRows {
		if err := ctx.Err(); err != nil {
			return ownershipAuditNativeAssets{}, err
		}
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return ownershipAuditNativeAssets{}, fmt.Errorf("corrupt real_estate_property key %v", row.Parts)
		}
		var stored realEstateStoredRecord
		if err := json.Unmarshal(row.Value, &stored); err != nil {
			return ownershipAuditNativeAssets{}, wrapCorruptStoredRecord("real_estate_property", row.Parts[0], err)
		}
		rec, err := stored.decode(row.Parts[0])
		if err != nil {
			return ownershipAuditNativeAssets{}, wrapCorruptStoredRecord("real_estate_property", row.Parts[0], err)
		}
		if rec.Property.Archived {
			continue
		}
		ref, err := FormatAssetRef(AssetRefProperty, rec.Property.ID)
		if err != nil {
			return ownershipAuditNativeAssets{}, wrapCorruptStoredRecord("real_estate_property", rec.Property.ID, err)
		}
		out.properties[ref] = rec.Property
	}

	grantRows, err := storage.Scan(tx, equityGrantCollection)
	if err != nil {
		return ownershipAuditNativeAssets{}, err
	}
	for _, row := range grantRows {
		if err := ctx.Err(); err != nil {
			return ownershipAuditNativeAssets{}, err
		}
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return ownershipAuditNativeAssets{}, fmt.Errorf("corrupt equity_grant key %v", row.Parts)
		}
		var stored equityGrantStoredRecord
		if err := json.Unmarshal(row.Value, &stored); err != nil {
			return ownershipAuditNativeAssets{}, wrapCorruptStoredRecord("equity_grant", row.Parts[0], err)
		}
		rec, err := stored.decode(row.Parts[0])
		if err != nil {
			return ownershipAuditNativeAssets{}, wrapCorruptStoredRecord("equity_grant", row.Parts[0], err)
		}
		if rec.Grant.Archived {
			continue
		}
		ref, err := FormatAssetRef(AssetRefGrant, rec.Grant.ID)
		if err != nil {
			return ownershipAuditNativeAssets{}, wrapCorruptStoredRecord("equity_grant", rec.Grant.ID, err)
		}
		out.grants[ref] = rec.Grant
	}

	otherRows, err := storage.Scan(tx, otherAssetCollection)
	if err != nil {
		return ownershipAuditNativeAssets{}, err
	}
	for _, row := range otherRows {
		if err := ctx.Err(); err != nil {
			return ownershipAuditNativeAssets{}, err
		}
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return ownershipAuditNativeAssets{}, fmt.Errorf("corrupt other_asset key %v", row.Parts)
		}
		key := row.Parts[0]
		_, env, err := decodeOtherAssetStoredEnvelope(row.Value)
		if err != nil {
			return ownershipAuditNativeAssets{}, wrapCorruptStoredRecord("other_asset", key, err)
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if env.Payload.ID != key {
			return ownershipAuditNativeAssets{}, fmt.Errorf("corrupt other_asset %q (/id): payload id %q does not match key", key, env.Payload.ID)
		}
		if err := env.Payload.Validate(); err != nil {
			return ownershipAuditNativeAssets{}, wrapCorruptStoredRecord("other_asset", key, err)
		}
		ref, err := env.Payload.Ref()
		if err != nil {
			return ownershipAuditNativeAssets{}, wrapCorruptStoredRecord("other_asset", key, err)
		}
		out.otherAssets[ref] = env.Payload
	}

	policyRows, err := storage.Scan(tx, insurancePolicyCollection)
	if err != nil {
		return ownershipAuditNativeAssets{}, err
	}
	for _, row := range policyRows {
		if err := ctx.Err(); err != nil {
			return ownershipAuditNativeAssets{}, err
		}
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return ownershipAuditNativeAssets{}, fmt.Errorf("corrupt insurance_policy key %v", row.Parts)
		}
		key := row.Parts[0]
		_, env, err := decodeInsurancePolicyStoredEnvelope(row.Value)
		if err != nil {
			return ownershipAuditNativeAssets{}, wrapCorruptStoredRecord("insurance_policy", key, err)
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if env.Payload.ID != key {
			return ownershipAuditNativeAssets{}, fmt.Errorf("corrupt insurance_policy %q (/id): payload id %q does not match key", key, env.Payload.ID)
		}
		if err := env.Payload.Validate(); err != nil {
			return ownershipAuditNativeAssets{}, wrapCorruptStoredRecord("insurance_policy", key, err)
		}
		ref, err := env.Payload.Ref()
		if err != nil {
			return ownershipAuditNativeAssets{}, wrapCorruptStoredRecord("insurance_policy", key, err)
		}
		out.policies[ref] = env.Payload
	}

	return out, nil
}

func loadAuditOwnershipEdges(tx household.Reader, activeEntities map[AssetRef]HouseholdEntity) (map[AssetRef]OwnershipEdge, error) {
	rows, err := storage.Scan(tx, ownershipEdgeCollection)
	if err != nil {
		return nil, err
	}
	out := make(map[AssetRef]OwnershipEdge, len(rows))
	for _, row := range rows {
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return nil, fmt.Errorf("corrupt ownership_edge key %v", row.Parts)
		}
		key := row.Parts[0]
		_, env, err := decodeOwnershipStoredEnvelope[OwnershipEdge](row.Value)
		if err != nil {
			return nil, wrapCorruptStoredRecord("ownership_edge", key, err)
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if string(env.Payload.AssetRef) != key {
			return nil, fmt.Errorf("corrupt ownership_edge %q (/assetRef): payload assetRef %q does not match key", key, env.Payload.AssetRef)
		}
		edge := cloneNormalizedOwnershipEdge(env.Payload)
		if err := edge.Validate(); err != nil {
			return nil, wrapCorruptStoredRecord("ownership_edge", key, err)
		}
		if err := validateAuditEdgeEntities(key, edge, activeEntities); err != nil {
			return nil, err
		}
		out[edge.AssetRef] = edge
	}
	return out, nil
}

func validateAuditTitleEntities(key, field string, title OwnershipTitle, activeEntities map[AssetRef]HouseholdEntity) error {
	reqKind := title.Kind.RequiredHolderEntityKind()
	for i, ref := range title.HolderRefs {
		ent, ok := activeEntities[ref]
		if !ok {
			return fmt.Errorf("corrupt ownership_edge %q (/%s/holderRefs/%d): dangling entity reference %q", key, field, i, ref)
		}
		if ent.Kind != reqKind {
			return fmt.Errorf("corrupt ownership_edge %q (/%s/holderRefs/%d): entity %q has kind %q; %s title requires %s", key, field, i, ref, ent.Kind, title.Kind, reqKind)
		}
	}
	if title.CustodianRef != "" {
		cust, ok := activeEntities[title.CustodianRef]
		if !ok {
			return fmt.Errorf("corrupt ownership_edge %q (/%s/custodianRef): dangling entity reference %q", key, field, title.CustodianRef)
		}
		if cust.Kind != HouseholdEntityPerson {
			return fmt.Errorf("corrupt ownership_edge %q (/%s/custodianRef): entity %q has kind %q; %s custodian requires person", key, field, title.CustodianRef, cust.Kind, title.Kind)
		}
	}
	return nil
}

func validateAuditEdgeEntities(key string, edge OwnershipEdge, activeEntities map[AssetRef]HouseholdEntity) error {
	if err := validateAuditTitleEntities(key, "currentTitling", edge.CurrentTitling, activeEntities); err != nil {
		return err
	}
	if err := validateAuditTitleEntities(key, "targetTitling", edge.TargetTitling, activeEntities); err != nil {
		return err
	}
	reqOwnerKind := edge.CurrentTitling.Kind.RequiredHolderEntityKind()
	for i, owner := range edge.Owners {
		ent, ok := activeEntities[owner.EntityRef]
		if !ok {
			return fmt.Errorf("corrupt ownership_edge %q (/owners/%d/entityRef): dangling entity reference %q", key, i, owner.EntityRef)
		}
		if ent.Kind != reqOwnerKind {
			return fmt.Errorf("corrupt ownership_edge %q (/owners/%d/entityRef): entity %q has kind %q; %s title requires %s owner", key, i, owner.EntityRef, ent.Kind, edge.CurrentTitling.Kind, reqOwnerKind)
		}
	}
	for _, tier := range []struct {
		name   string
		shares []OwnershipShare
	}{
		{"primary", edge.Beneficiaries.Primary},
		{"contingent", edge.Beneficiaries.Contingent},
	} {
		for i, share := range tier.shares {
			if _, ok := activeEntities[share.EntityRef]; !ok {
				return fmt.Errorf("corrupt ownership_edge %q (/beneficiaries/%s/%s/entityRef): dangling entity reference %q", key, tier.name, strconv.Itoa(i), share.EntityRef)
			}
		}
	}
	return nil
}

func isRetirementOrHSAAccountKind(kind string) bool {
	switch kind {
	case "401k", "traditional-ira", "roth-ira", "hsa":
		return true
	default:
		return false
	}
}

func hasSolePersonFullOwner(edge OwnershipEdge, activeEntities map[AssetRef]HouseholdEntity) bool {
	if len(edge.Owners) != 1 || len(edge.CurrentTitling.HolderRefs) != 1 {
		return false
	}
	owner := edge.Owners[0]
	if owner.Bps != MaxOwnershipBps || owner.EntityRef != edge.CurrentTitling.HolderRefs[0] {
		return false
	}
	ent, ok := activeEntities[owner.EntityRef]
	return ok && ent.Kind == HouseholdEntityPerson
}

func hasNonEstatePrimaryBeneficiary(edge OwnershipEdge, activeEntities map[AssetRef]HouseholdEntity) bool {
	if edge.Beneficiaries.EffectiveApplicability() != BeneficiaryApplicabilityDesignated {
		return false
	}
	for _, share := range edge.Beneficiaries.Primary {
		if ent, ok := activeEntities[share.EntityRef]; ok && ent.Kind != HouseholdEntityEstate {
			return true
		}
	}
	return false
}

func evaluateOwnershipEdgeAudit(
	ref AssetRef,
	edge OwnershipEdge,
	native ownershipAuditNativeAssets,
	activeEntities map[AssetRef]HouseholdEntity,
) ([]OwnershipAuditFinding, bool) {
	findings := make([]OwnershipAuditFinding, 0, 4)
	complete := true

	var (
		activeAccount   InvestmentAccount
		isActiveAccount bool
		nativeMissing   bool
	)
	switch ref.Kind() {
	case AssetRefAccount:
		activeAccount, isActiveAccount = native.accounts[ref]
		nativeMissing = !isActiveAccount
	case AssetRefProperty:
		_, ok := native.properties[ref]
		nativeMissing = !ok
	case AssetRefGrant:
		_, ok := native.grants[ref]
		nativeMissing = !ok
	case AssetRefOther:
		_, archived := native.archivedOtherAssets[ref]
		nativeMissing = archived
	case AssetRefPolicy:
		_, archived := native.archivedPolicies[ref]
		nativeMissing = archived
	}
	if nativeMissing {
		findings = append(findings, OwnershipAuditFinding{
			Ref:  ref,
			Code: OwnershipFindingUnresolvedAsset,
			Path: "/assetRef",
		})
		complete = false
	}

	titleVerified := edge.VerifiedAsOf != ""
	if !titleVerified {
		findings = append(findings, OwnershipAuditFinding{
			Ref:  ref,
			Code: OwnershipFindingUnverifiedTitle,
			Path: "/verifiedAsOf",
		})
		complete = false
	}

	isRetirementOrHSA := isActiveAccount && isRetirementOrHSAAccountKind(activeAccount.Kind)

	if isRetirementOrHSA {
		if edge.TargetTitling.IsTrust() || edge.CurrentTitling.IsTrust() {
			// Suppress retitling advice when a retirement/HSA account targets or holds trust title.
			findings = append(findings, OwnershipAuditFinding{
				Ref:  ref,
				Code: OwnershipFindingReviewAccountTitling,
				Path: "/targetTitling",
			})
		} else if edge.CurrentTitling.Kind != OwnershipTitleIndividual || edge.TargetTitling.Kind != OwnershipTitleIndividual {
			findings = append(findings, OwnershipAuditFinding{
				Ref:  ref,
				Code: OwnershipFindingReviewAccountTitling,
				Path: "/currentTitling",
			})
		}
	} else if edge.FundingStatus == OwnershipFundingPending {
		findings = append(findings, OwnershipAuditFinding{
			Ref:  ref,
			Code: OwnershipFindingPendingTrustRetitling,
			Path: "/currentTitling",
		})
	}

	effApp := edge.Beneficiaries.EffectiveApplicability()
	switch effApp {
	case BeneficiaryApplicabilityUnknown:
		findings = append(findings, OwnershipAuditFinding{
			Ref:  ref,
			Code: OwnershipFindingDesignationUnverified,
			Path: "/beneficiaries/applicability",
		})
		complete = false
	case BeneficiaryApplicabilityNotApplicable:
		if isRetirementOrHSA {
			findings = append(findings, OwnershipAuditFinding{
				Ref:  ref,
				Code: OwnershipFindingDesignationUnverified,
				Path: "/beneficiaries/applicability",
			})
			complete = false
		}
	case BeneficiaryApplicabilityDesignated:
		if len(edge.Beneficiaries.Primary) == 0 {
			findings = append(findings, OwnershipAuditFinding{
				Ref:  ref,
				Code: OwnershipFindingMissingPrimary,
				Path: "/beneficiaries/primary",
			})
			complete = false
		}
		if len(edge.Beneficiaries.Contingent) == 0 {
			findings = append(findings, OwnershipAuditFinding{
				Ref:  ref,
				Code: OwnershipFindingMissingContingent,
				Path: "/beneficiaries/contingent",
			})
			complete = false
		}
	}

	if isRetirementOrHSA &&
		titleVerified &&
		edge.FundingStatus == OwnershipFundingIntentionallyOutside &&
		edge.CurrentTitling.Kind == OwnershipTitleIndividual &&
		edge.TargetTitling.Kind == OwnershipTitleIndividual &&
		edge.CurrentTitling.Equal(edge.TargetTitling) &&
		hasSolePersonFullOwner(edge, activeEntities) &&
		effApp == BeneficiaryApplicabilityDesignated &&
		len(edge.Beneficiaries.Primary) > 0 &&
		len(edge.Beneficiaries.Contingent) > 0 {
		findings = append(findings, OwnershipAuditFinding{
			Ref:  ref,
			Code: OwnershipFindingIndividualRecorded,
			Path: "/beneficiaries",
		})
	}

	if !edge.CurrentTitling.IsTrust() && !hasNonEstatePrimaryBeneficiary(edge, activeEntities) {
		switch edge.EffectiveTransferEvidence() {
		case TransferEvidenceSurvivorship, TransferEvidencePODTOD:
			// Documented non-probate transfer evidence clears probate screening.
		case TransferEvidenceNone:
			if titleVerified {
				findings = append(findings, OwnershipAuditFinding{
					Ref:  ref,
					Code: OwnershipFindingPotentialProbate,
					Path: "/transferEvidence",
				})
			}
		case TransferEvidenceUnknown:
			findings = append(findings, OwnershipAuditFinding{
				Ref:  ref,
				Code: OwnershipFindingTransferUnknown,
				Path: "/transferEvidence",
			})
			complete = false
		}
	}

	return findings, complete
}
