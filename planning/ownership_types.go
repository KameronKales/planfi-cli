package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	// MinOwnershipShareBps is the minimum positive basis-point share per entity.
	MinOwnershipShareBps = 1
	// MaxOwnershipBps is the exact basis-point total (100.00%) required for owners
	// and each populated beneficiary tier.
	MaxOwnershipBps = 10000
)

// HouseholdEntityKind identifies the legal entity classification of a HouseholdEntity.
type HouseholdEntityKind string

const (
	HouseholdEntityPerson HouseholdEntityKind = "person"
	HouseholdEntityTrust  HouseholdEntityKind = "trust"
	HouseholdEntityLLC    HouseholdEntityKind = "llc"
	HouseholdEntityEstate HouseholdEntityKind = "estate"
)

// IsValid reports whether k is one of person, trust, llc, or estate.
func (k HouseholdEntityKind) IsValid() bool {
	switch k {
	case HouseholdEntityPerson, HouseholdEntityTrust, HouseholdEntityLLC, HouseholdEntityEstate:
		return true
	default:
		return false
	}
}

// HouseholdEntity represents a person, trust, LLC, or estate referenced by
// estate instruments and asset ownership edges. IDs are stable and display
// names may coincide across distinct entities.
type HouseholdEntity struct {
	ID          string              `json:"id"`
	Kind        HouseholdEntityKind `json:"kind"`
	DisplayName string              `json:"displayName"`
}

func (e *HouseholdEntity) UnmarshalJSON(raw []byte) error {
	type wire HouseholdEntity
	return contractjson.Object(raw, (*wire)(e))
}

// Ref returns the canonical entity:<encoded-id> AssetRef for e.
func (e HouseholdEntity) Ref() (AssetRef, error) {
	return FormatAssetRef(AssetRefEntity, e.ID)
}

// Validate checks e's stable ID, kind, and display name.
func (e HouseholdEntity) Validate() error {
	if !inventoryLabel(e.ID) {
		return contractjson.At("id", errors.New("id must be a nonempty label without surrounding whitespace or control characters"))
	}
	if !e.Kind.IsValid() {
		return contractjson.At("kind", errors.New("kind must be person, trust, llc, or estate"))
	}
	if !inventoryLabel(e.DisplayName) {
		return contractjson.At("displayName", errors.New("displayName must be a nonempty label without surrounding whitespace or control characters"))
	}
	return nil
}

// EstateInstrumentKind identifies the kind of estate planning instrument.
type EstateInstrumentKind string

const (
	EstateInstrumentRevocableTrust   EstateInstrumentKind = "revocable_trust"
	EstateInstrumentIrrevocableTrust EstateInstrumentKind = "irrevocable_trust"
	EstateInstrumentWill             EstateInstrumentKind = "will"
	EstateInstrumentFinPOA           EstateInstrumentKind = "fin_poa"
	EstateInstrumentMedPOA           EstateInstrumentKind = "med_poa"
)

// IsValid reports whether k is a supported EstateInstrumentKind.
func (k EstateInstrumentKind) IsValid() bool {
	switch k {
	case EstateInstrumentRevocableTrust, EstateInstrumentIrrevocableTrust, EstateInstrumentWill, EstateInstrumentFinPOA, EstateInstrumentMedPOA:
		return true
	default:
		return false
	}
}

// IsTrust reports whether k is a revocable or irrevocable trust instrument.
func (k EstateInstrumentKind) IsTrust() bool {
	return k == EstateInstrumentRevocableTrust || k == EstateInstrumentIrrevocableTrust
}

// RequiredSubjectEntityKind returns the HouseholdEntityKind required for
// subjectRefs of instrument kind k (trust for trusts, person for wills/POAs).
func (k EstateInstrumentKind) RequiredSubjectEntityKind() HouseholdEntityKind {
	if k.IsTrust() {
		return HouseholdEntityTrust
	}
	if k.IsValid() {
		return HouseholdEntityPerson
	}
	return ""
}

// AllowsRole reports whether appointment role r is compatible with instrument kind k.
func (k EstateInstrumentKind) AllowsRole(r EstateAppointmentRole) bool {
	switch k {
	case EstateInstrumentRevocableTrust, EstateInstrumentIrrevocableTrust:
		return r == EstateRoleGrantor || r == EstateRoleTrustee || r == EstateRoleSuccessorTrustee
	case EstateInstrumentWill:
		return r == EstateRoleExecutor || r == EstateRoleGuardian
	case EstateInstrumentFinPOA, EstateInstrumentMedPOA:
		return r == EstateRoleAgent
	default:
		return false
	}
}

// EstateAppointmentRole identifies an appointment role within an EstateInstrument.
type EstateAppointmentRole string

const (
	EstateRoleGrantor          EstateAppointmentRole = "grantor"
	EstateRoleTrustee          EstateAppointmentRole = "trustee"
	EstateRoleSuccessorTrustee EstateAppointmentRole = "successor_trustee"
	EstateRoleExecutor         EstateAppointmentRole = "executor"
	EstateRoleGuardian         EstateAppointmentRole = "guardian"
	EstateRoleAgent            EstateAppointmentRole = "agent"
)

// IsValid reports whether r is a supported EstateAppointmentRole.
func (r EstateAppointmentRole) IsValid() bool {
	switch r {
	case EstateRoleGrantor, EstateRoleTrustee, EstateRoleSuccessorTrustee, EstateRoleExecutor, EstateRoleGuardian, EstateRoleAgent:
		return true
	default:
		return false
	}
}

// EstateAppointment records one fiduciary or principal appointment on an
// EstateInstrument. Positive integer priority 1 permits distinct peers (such as
// co-grantors or co-trustees); higher integers express succession within a role.
// Guardian appointments must specify the child entity via WardRef.
type EstateAppointment struct {
	Role      EstateAppointmentRole `json:"role"`
	EntityRef AssetRef              `json:"entityRef"`
	Priority  int                   `json:"priority"`
	WardRef   AssetRef              `json:"wardRef,omitempty"`
}

func (a *EstateAppointment) UnmarshalJSON(raw []byte) error {
	type wire EstateAppointment
	return contractjson.Object(raw, (*wire)(a))
}

// EstateInstrument records a trust, will, financial POA, or medical POA and its
// appointed roles. Appointments confer no ownership share.
type EstateInstrument struct {
	ID           string               `json:"id"`
	Kind         EstateInstrumentKind `json:"kind"`
	SubjectRefs  []AssetRef           `json:"subjectRefs"`
	Appointments []EstateAppointment  `json:"appointments"`
}

func (inst *EstateInstrument) UnmarshalJSON(raw []byte) error {
	type wire EstateInstrument
	return contractjson.Object(raw, (*wire)(inst))
}

func validateEntityRef(ref AssetRef) (AssetRef, error) {
	canonical, err := ParseAssetRef(string(ref))
	if err != nil {
		return "", err
	}
	if canonical.Kind() != AssetRefEntity {
		return "", fmt.Errorf("reference %q must use prefix %q", ref, AssetRefEntity)
	}
	return canonical, nil
}

// Validate checks inst's ID, kind, subjectRefs, role compatibility, positive
// integer priorities, guardian wardRef requirements, and duplicate assignments.
func (inst EstateInstrument) Validate() error {
	if !inventoryLabel(inst.ID) {
		return contractjson.At("id", errors.New("id must be a nonempty label without surrounding whitespace or control characters"))
	}
	if !inst.Kind.IsValid() {
		return contractjson.At("kind", errors.New("kind must be revocable_trust, irrevocable_trust, will, fin_poa, or med_poa"))
	}
	if len(inst.SubjectRefs) == 0 {
		return contractjson.At("subjectRefs", errors.New("subjectRefs must be nonempty"))
	}
	if inst.Kind.IsTrust() && len(inst.SubjectRefs) != 1 {
		return contractjson.At("subjectRefs", errors.New("trust instrument must name exactly one trust entity in subjectRefs"))
	}
	seenSubjects := make(map[AssetRef]struct{}, len(inst.SubjectRefs))
	for i, ref := range inst.SubjectRefs {
		canonical, err := validateEntityRef(ref)
		if err != nil {
			return contractjson.At("subjectRefs", contractjson.At(strconv.Itoa(i), err))
		}
		if _, dup := seenSubjects[canonical]; dup {
			return contractjson.At("subjectRefs", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate subjectRef %q", canonical)))
		}
		seenSubjects[canonical] = struct{}{}
	}

	type appointmentKey struct {
		role      EstateAppointmentRole
		entityRef AssetRef
		wardRef   AssetRef
	}
	seenAppointments := make(map[appointmentKey]struct{}, len(inst.Appointments))
	for i, appt := range inst.Appointments {
		idx := strconv.Itoa(i)
		if !appt.Role.IsValid() {
			return contractjson.At("appointments", contractjson.At(idx, contractjson.At("role", errors.New("role must be grantor, trustee, successor_trustee, executor, guardian, or agent"))))
		}
		if !inst.Kind.AllowsRole(appt.Role) {
			return contractjson.At("appointments", contractjson.At(idx, contractjson.At("role", fmt.Errorf("role %q is not valid for instrument kind %q", appt.Role, inst.Kind))))
		}
		entityRef, err := validateEntityRef(appt.EntityRef)
		if err != nil {
			return contractjson.At("appointments", contractjson.At(idx, contractjson.At("entityRef", err)))
		}
		if inst.Kind.IsTrust() && entityRef == inst.SubjectRefs[0] {
			return contractjson.At("appointments", contractjson.At(idx, contractjson.At("entityRef", errors.New("trust entity cannot be appointed to its own trust instrument"))))
		}
		if appt.Priority < 1 {
			return contractjson.At("appointments", contractjson.At(idx, contractjson.At("priority", errors.New("priority must be a positive integer (>= 1)"))))
		}
		var wardRef AssetRef
		if appt.Role == EstateRoleGuardian {
			if appt.WardRef == "" {
				return contractjson.At("appointments", contractjson.At(idx, contractjson.At("wardRef", errors.New("wardRef is required for guardian appointments"))))
			}
			wardRef, err = validateEntityRef(appt.WardRef)
			if err != nil {
				return contractjson.At("appointments", contractjson.At(idx, contractjson.At("wardRef", err)))
			}
			if wardRef == entityRef {
				return contractjson.At("appointments", contractjson.At(idx, contractjson.At("wardRef", errors.New("guardian cannot be appointed for themselves"))))
			}
		} else if appt.WardRef != "" {
			return contractjson.At("appointments", contractjson.At(idx, contractjson.At("wardRef", errors.New("wardRef is only allowed for guardian appointments"))))
		}

		key := appointmentKey{role: appt.Role, entityRef: entityRef, wardRef: wardRef}
		if _, dup := seenAppointments[key]; dup {
			return contractjson.At("appointments", contractjson.At(idx, fmt.Errorf("duplicate appointment for role %q and entity %q", appt.Role, entityRef)))
		}
		seenAppointments[key] = struct{}{}
	}
	return nil
}

// OwnershipTitleKind identifies how an asset is legally titled.
type OwnershipTitleKind string

const (
	OwnershipTitleIndividual OwnershipTitleKind = "individual"
	OwnershipTitleJoint      OwnershipTitleKind = "joint"
	OwnershipTitleTrust      OwnershipTitleKind = "trust"
	OwnershipTitleLLC        OwnershipTitleKind = "llc"
	OwnershipTitleEstate     OwnershipTitleKind = "estate"
	OwnershipTitleUGMA       OwnershipTitleKind = "ugma"
	OwnershipTitleUTMA       OwnershipTitleKind = "utma"
)

// IsValid reports whether k is a supported OwnershipTitleKind.
func (k OwnershipTitleKind) IsValid() bool {
	switch k {
	case OwnershipTitleIndividual, OwnershipTitleJoint, OwnershipTitleTrust, OwnershipTitleLLC, OwnershipTitleEstate, OwnershipTitleUGMA, OwnershipTitleUTMA:
		return true
	default:
		return false
	}
}

// IsTrust reports whether k is a trust title.
func (k OwnershipTitleKind) IsTrust() bool {
	return k == OwnershipTitleTrust
}

// IsCustodial reports whether k is a UGMA or UTMA custodial title.
func (k OwnershipTitleKind) IsCustodial() bool {
	return k == OwnershipTitleUGMA || k == OwnershipTitleUTMA
}

// RequiredHolderEntityKind returns the HouseholdEntityKind required for holderRefs
// of title kind k.
func (k OwnershipTitleKind) RequiredHolderEntityKind() HouseholdEntityKind {
	switch k {
	case OwnershipTitleIndividual, OwnershipTitleJoint, OwnershipTitleUGMA, OwnershipTitleUTMA:
		return HouseholdEntityPerson
	case OwnershipTitleTrust:
		return HouseholdEntityTrust
	case OwnershipTitleLLC:
		return HouseholdEntityLLC
	case OwnershipTitleEstate:
		return HouseholdEntityEstate
	default:
		return ""
	}
}

// OwnershipTitle describes the current or target titling of an asset.
// Order-independent equality compares kind, holder set, and custodianRef.
type OwnershipTitle struct {
	Kind         OwnershipTitleKind `json:"kind"`
	HolderRefs   []AssetRef         `json:"holderRefs"`
	CustodianRef AssetRef           `json:"custodianRef,omitempty"`
}

func (t *OwnershipTitle) UnmarshalJSON(raw []byte) error {
	type wire OwnershipTitle
	return contractjson.Object(raw, (*wire)(t))
}

// IsTrust reports whether t is a trust title.
func (t OwnershipTitle) IsTrust() bool { return t.Kind.IsTrust() }

// IsCustodial reports whether t is a UGMA or UTMA custodial title.
func (t OwnershipTitle) IsCustodial() bool { return t.Kind.IsCustodial() }

// Validate checks title kind, holder count/uniqueness, and custodial custodianRef rules.
func (t OwnershipTitle) Validate() error {
	if !t.Kind.IsValid() {
		return contractjson.At("kind", errors.New("kind must be individual, joint, trust, llc, estate, ugma, or utma"))
	}
	seen := make(map[AssetRef]struct{}, len(t.HolderRefs))
	for i, ref := range t.HolderRefs {
		canonical, err := validateEntityRef(ref)
		if err != nil {
			return contractjson.At("holderRefs", contractjson.At(strconv.Itoa(i), err))
		}
		if _, dup := seen[canonical]; dup {
			return contractjson.At("holderRefs", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate holderRef %q", canonical)))
		}
		seen[canonical] = struct{}{}
	}
	switch t.Kind {
	case OwnershipTitleJoint:
		if len(t.HolderRefs) < 2 {
			return contractjson.At("holderRefs", errors.New("joint title requires at least two distinct holders"))
		}
	default:
		if len(t.HolderRefs) != 1 {
			return contractjson.At("holderRefs", fmt.Errorf("%s title requires exactly one holder", t.Kind))
		}
	}
	if t.Kind.IsCustodial() {
		if t.CustodianRef == "" {
			return contractjson.At("custodianRef", fmt.Errorf("%s title requires custodianRef", t.Kind))
		}
		custodian, err := validateEntityRef(t.CustodianRef)
		if err != nil {
			return contractjson.At("custodianRef", err)
		}
		if custodian == t.HolderRefs[0] {
			return contractjson.At("custodianRef", errors.New("custodianRef must be distinct from the minor holder"))
		}
	} else if t.CustodianRef != "" {
		return contractjson.At("custodianRef", errors.New("custodianRef is only allowed for ugma and utma titles"))
	}
	return nil
}

// Canonical returns a copy of t with HolderRefs sorted in canonical AssetRef order.
func (t OwnershipTitle) Canonical() OwnershipTitle {
	out := t
	if len(t.HolderRefs) > 0 {
		out.HolderRefs = slices.Clone(t.HolderRefs)
		SortAssetRefs(out.HolderRefs)
	}
	return out
}

// Equal reports whether t and other are both valid titles with the same kind,
// holder set (independent of input order), and custodianRef.
func (t OwnershipTitle) Equal(other OwnershipTitle) bool {
	if t.Validate() != nil || other.Validate() != nil {
		return false
	}
	a := t.Canonical()
	b := other.Canonical()
	return a.Kind == b.Kind && a.CustodianRef == b.CustodianRef && slices.Equal(a.HolderRefs, b.HolderRefs)
}

// OwnershipShare assigns an exact integer basis-point share (1..10000) to an entity.
type OwnershipShare struct {
	EntityRef AssetRef `json:"entityRef"`
	Bps       int      `json:"bps"`
}

func (s *OwnershipShare) UnmarshalJSON(raw []byte) error {
	type wire OwnershipShare
	return contractjson.Object(raw, (*wire)(s))
}

// ValidateOwnershipShares validates a share group (owners, primary, or contingent).
// When required is true, an empty slice is rejected; when false, an empty slice
// succeeds. Any populated share group must have unique entityRefs, integer bps
// in [1, 10000] per row, and a bounded exact integer sum of 10000 bps.
func ValidateOwnershipShares(field string, shares []OwnershipShare, required bool) error {
	if len(shares) == 0 {
		if required {
			return contractjson.At(field, fmt.Errorf("%s must be nonempty", field))
		}
		return nil
	}
	seen := make(map[AssetRef]struct{}, len(shares))
	var total int64
	for i, share := range shares {
		idx := strconv.Itoa(i)
		entityRef, err := validateEntityRef(share.EntityRef)
		if err != nil {
			return contractjson.At(field, contractjson.At(idx, contractjson.At("entityRef", err)))
		}
		if _, dup := seen[entityRef]; dup {
			return contractjson.At(field, contractjson.At(idx, contractjson.At("entityRef", fmt.Errorf("duplicate entityRef %q in %s", entityRef, field))))
		}
		seen[entityRef] = struct{}{}
		if share.Bps < MinOwnershipShareBps || share.Bps > MaxOwnershipBps {
			return contractjson.At(field, contractjson.At(idx, contractjson.At("bps", fmt.Errorf("bps must be an integer between %d and %d", MinOwnershipShareBps, MaxOwnershipBps))))
		}
		next, err := checkedAdd64(total, int64(share.Bps))
		if err != nil {
			return contractjson.At(field, err)
		}
		total = next
	}
	if total != MaxOwnershipBps {
		return contractjson.At(field, fmt.Errorf("%s shares must sum to exactly %d bps, got %d", field, MaxOwnershipBps, total))
	}
	return nil
}

// BeneficiaryApplicability records whether beneficiary designations apply to an asset.
type BeneficiaryApplicability string

const (
	BeneficiaryApplicabilityDesignated    BeneficiaryApplicability = "designated"
	BeneficiaryApplicabilityNotApplicable BeneficiaryApplicability = "not_applicable"
	BeneficiaryApplicabilityUnknown       BeneficiaryApplicability = "unknown"
)

// IsValid reports whether a is designated, not_applicable, or unknown.
func (a BeneficiaryApplicability) IsValid() bool {
	switch a {
	case BeneficiaryApplicabilityDesignated, BeneficiaryApplicabilityNotApplicable, BeneficiaryApplicabilityUnknown:
		return true
	default:
		return false
	}
}

func (a *BeneficiaryApplicability) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(errors.New("applicability must be designated, not_applicable, or unknown"))
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return contractjson.Invalid(err)
	}
	v := BeneficiaryApplicability(s)
	if !v.IsValid() {
		return contractjson.Invalid(errors.New("applicability must be designated, not_applicable, or unknown"))
	}
	*a = v
	return nil
}

// BeneficiaryDesignations records beneficiary applicability and optional primary
// and contingent share tiers.
type BeneficiaryDesignations struct {
	Applicability BeneficiaryApplicability `json:"applicability,omitempty"`
	Primary       []OwnershipShare         `json:"primary,omitempty"`
	Contingent    []OwnershipShare         `json:"contingent,omitempty"`
}

func (b *BeneficiaryDesignations) UnmarshalJSON(raw []byte) error {
	type wire BeneficiaryDesignations
	return contractjson.Object(raw, (*wire)(b))
}

// EffectiveApplicability returns b.Applicability, mapping absent evidence ("")
// to BeneficiaryApplicabilityUnknown.
func (b BeneficiaryDesignations) EffectiveApplicability() BeneficiaryApplicability {
	if b.Applicability == "" {
		return BeneficiaryApplicabilityUnknown
	}
	return b.Applicability
}

// Validate checks beneficiary applicability and validates each populated tier
// independently to strictly 10000 bps. Populated tiers are rejected when
// applicability is not_applicable or unknown.
func (b BeneficiaryDesignations) Validate() error {
	if b.Applicability != "" && !b.Applicability.IsValid() {
		return contractjson.At("applicability", errors.New("applicability must be designated, not_applicable, or unknown"))
	}
	eff := b.EffectiveApplicability()
	switch eff {
	case BeneficiaryApplicabilityDesignated:
		if err := ValidateOwnershipShares("primary", b.Primary, false); err != nil {
			return err
		}
		if err := ValidateOwnershipShares("contingent", b.Contingent, false); err != nil {
			return err
		}
	case BeneficiaryApplicabilityNotApplicable, BeneficiaryApplicabilityUnknown:
		if len(b.Primary) > 0 {
			return contractjson.At("primary", fmt.Errorf("primary beneficiaries must be empty when applicability is %s", eff))
		}
		if len(b.Contingent) > 0 {
			return contractjson.At("contingent", fmt.Errorf("contingent beneficiaries must be empty when applicability is %s", eff))
		}
	}
	return nil
}

// TransferEvidence records household-observed non-probate transfer evidence on an asset.
type TransferEvidence string

const (
	TransferEvidenceSurvivorship TransferEvidence = "survivorship"
	TransferEvidencePODTOD       TransferEvidence = "pod_tod"
	TransferEvidenceNone         TransferEvidence = "none"
	TransferEvidenceUnknown      TransferEvidence = "unknown"
)

// IsValid reports whether te is survivorship, pod_tod, none, or unknown.
func (te TransferEvidence) IsValid() bool {
	switch te {
	case TransferEvidenceSurvivorship, TransferEvidencePODTOD, TransferEvidenceNone, TransferEvidenceUnknown:
		return true
	default:
		return false
	}
}

func (te *TransferEvidence) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(errors.New("transferEvidence must be survivorship, pod_tod, none, or unknown"))
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return contractjson.Invalid(err)
	}
	v := TransferEvidence(s)
	if !v.IsValid() {
		return contractjson.Invalid(errors.New("transferEvidence must be survivorship, pod_tod, none, or unknown"))
	}
	*te = v
	return nil
}

// OwnershipFundingStatus records the household's trust-funding instruction for an asset.
type OwnershipFundingStatus string

const (
	OwnershipFundingFunded               OwnershipFundingStatus = "funded"
	OwnershipFundingPending              OwnershipFundingStatus = "pending"
	OwnershipFundingIntentionallyOutside OwnershipFundingStatus = "intentionally_outside"
)

// IsValid reports whether s is funded, pending, or intentionally_outside.
func (s OwnershipFundingStatus) IsValid() bool {
	switch s {
	case OwnershipFundingFunded, OwnershipFundingPending, OwnershipFundingIntentionallyOutside:
		return true
	default:
		return false
	}
}

// OwnershipEdge records the current and target titling, trust-funding status,
// ownership shares, beneficiary designations, transfer evidence, and last
// affirmative verification date for one household asset.
type OwnershipEdge struct {
	AssetRef         AssetRef                `json:"assetRef"`
	CurrentTitling   OwnershipTitle          `json:"currentTitling"`
	TargetTitling    OwnershipTitle          `json:"targetTitling"`
	FundingStatus    OwnershipFundingStatus  `json:"fundingStatus"`
	Owners           []OwnershipShare        `json:"owners"`
	Beneficiaries    BeneficiaryDesignations `json:"beneficiaries,omitempty"`
	TransferEvidence TransferEvidence        `json:"transferEvidence,omitempty"`
	VerifiedAsOf     string                  `json:"verifiedAsOf,omitempty"`
}

func (e *OwnershipEdge) UnmarshalJSON(raw []byte) error {
	type wire OwnershipEdge
	return contractjson.Object(raw, (*wire)(e))
}

// EffectiveTransferEvidence returns e.TransferEvidence, mapping omitted values
// ("") to TransferEvidenceUnknown.
func (e OwnershipEdge) EffectiveTransferEvidence() TransferEvidence {
	if e.TransferEvidence == "" {
		return TransferEvidenceUnknown
	}
	return e.TransferEvidence
}

// Validate enforces all pure-domain OwnershipEdge invariants with JSON Pointer errors.
func (e OwnershipEdge) Validate() error {
	ref, err := ParseAssetRef(string(e.AssetRef))
	if err != nil {
		return contractjson.At("assetRef", err)
	}
	if !ref.Kind().IsAsset() {
		return contractjson.At("assetRef", errors.New("assetRef must have kind account, property, policy, grant, or other"))
	}
	if err := e.CurrentTitling.Validate(); err != nil {
		return contractjson.At("currentTitling", err)
	}
	if err := e.TargetTitling.Validate(); err != nil {
		return contractjson.At("targetTitling", err)
	}
	sameTitle := e.CurrentTitling.Equal(e.TargetTitling)
	switch e.FundingStatus {
	case OwnershipFundingFunded:
		if !e.CurrentTitling.IsTrust() || !e.TargetTitling.IsTrust() || !sameTitle {
			return contractjson.At("fundingStatus", errors.New("funded status requires currentTitling and targetTitling to identify the same trust"))
		}
	case OwnershipFundingPending:
		if !e.TargetTitling.IsTrust() || sameTitle {
			return contractjson.At("fundingStatus", errors.New("pending status requires a distinct trust targetTitling"))
		}
	case OwnershipFundingIntentionallyOutside:
		if e.CurrentTitling.IsTrust() || e.TargetTitling.IsTrust() || !sameTitle {
			return contractjson.At("fundingStatus", errors.New("intentionally_outside status requires matching non-trust currentTitling and targetTitling"))
		}
	default:
		return contractjson.At("fundingStatus", errors.New("fundingStatus must be funded, pending, or intentionally_outside"))
	}

	if err := ValidateOwnershipShares("owners", e.Owners, true); err != nil {
		return err
	}
	holders := make(map[AssetRef]struct{}, len(e.CurrentTitling.HolderRefs))
	for _, h := range e.CurrentTitling.HolderRefs {
		holders[h] = struct{}{}
	}
	for i, owner := range e.Owners {
		if _, ok := holders[owner.EntityRef]; !ok {
			return contractjson.At("owners", contractjson.At(strconv.Itoa(i), contractjson.At("entityRef", fmt.Errorf("owner %q is not in currentTitling.holderRefs", owner.EntityRef))))
		}
	}
	if len(e.Owners) != len(holders) {
		return contractjson.At("owners", errors.New("owners must match the complete currentTitling.holderRefs set"))
	}

	if err := e.Beneficiaries.Validate(); err != nil {
		return contractjson.At("beneficiaries", err)
	}
	if e.TransferEvidence != "" && !e.TransferEvidence.IsValid() {
		return contractjson.At("transferEvidence", errors.New("transferEvidence must be survivorship, pod_tod, none, or unknown"))
	}
	if e.VerifiedAsOf != "" {
		if _, err := parseStrictISODate(e.VerifiedAsOf); err != nil {
			return contractjson.At("verifiedAsOf", err)
		}
	}
	return nil
}

// OwnershipAuditFindingCode identifies a deterministic finding produced by
// AuditHouseholdOwnership.
type OwnershipAuditFindingCode string

const (
	OwnershipFindingMissingEdge           OwnershipAuditFindingCode = "missing_ownership_edge"
	OwnershipFindingUnresolvedAsset       OwnershipAuditFindingCode = "unresolved_asset"
	OwnershipFindingPendingTrustRetitling OwnershipAuditFindingCode = "pending_trust_retitling"
	OwnershipFindingUnverifiedTitle       OwnershipAuditFindingCode = "unverified_title"
	OwnershipFindingMissingPrimary        OwnershipAuditFindingCode = "missing_primary"
	OwnershipFindingMissingContingent     OwnershipAuditFindingCode = "missing_contingent"
	OwnershipFindingDesignationUnverified OwnershipAuditFindingCode = "designation_unverified"
	OwnershipFindingIndividualRecorded    OwnershipAuditFindingCode = "individual_designation_recorded"
	OwnershipFindingReviewAccountTitling  OwnershipAuditFindingCode = "review_account_titling"
	OwnershipFindingPotentialProbate      OwnershipAuditFindingCode = "potential_probate_review"
	OwnershipFindingTransferUnknown       OwnershipAuditFindingCode = "transfer_evidence_unknown"
)

// IsValid reports whether c is a recognized OwnershipAuditFindingCode.
func (c OwnershipAuditFindingCode) IsValid() bool {
	switch c {
	case OwnershipFindingMissingEdge,
		OwnershipFindingUnresolvedAsset,
		OwnershipFindingPendingTrustRetitling,
		OwnershipFindingUnverifiedTitle,
		OwnershipFindingMissingPrimary,
		OwnershipFindingMissingContingent,
		OwnershipFindingDesignationUnverified,
		OwnershipFindingIndividualRecorded,
		OwnershipFindingReviewAccountTitling,
		OwnershipFindingPotentialProbate,
		OwnershipFindingTransferUnknown:
		return true
	default:
		return false
	}
}

// OwnershipAuditRequest is the request payload for AuditHouseholdOwnership.
type OwnershipAuditRequest struct{}

func (q *OwnershipAuditRequest) UnmarshalJSON(raw []byte) error {
	type wire OwnershipAuditRequest
	return contractjson.Object(raw, (*wire)(q))
}

// OwnershipAuditFinding identifies one deterministic ownership or beneficiary finding.
type OwnershipAuditFinding struct {
	Ref  AssetRef                  `json:"ref"`
	Code OwnershipAuditFindingCode `json:"code"`
	Path string                    `json:"path"`
}

func (f *OwnershipAuditFinding) UnmarshalJSON(raw []byte) error {
	type wire OwnershipAuditFinding
	return contractjson.Object(raw, (*wire)(f))
}

// Validate checks that f has a canonical AssetRef, known finding code, and
// empty or RFC 6901 JSON Pointer path.
func (f OwnershipAuditFinding) Validate() error {
	if _, err := ParseAssetRef(string(f.Ref)); err != nil {
		return contractjson.At("ref", err)
	}
	if !f.Code.IsValid() {
		return contractjson.At("code", fmt.Errorf("unknown ownership audit finding code %q", f.Code))
	}
	if f.Path != "" && !strings.HasPrefix(f.Path, "/") {
		return contractjson.At("path", errors.New("path must be empty or a JSON Pointer starting with '/'"))
	}
	return nil
}

// CompareOwnershipAuditFinding orders two findings by canonical ref, code, then path.
func CompareOwnershipAuditFinding(a, b OwnershipAuditFinding) int {
	if c := CompareAssetRef(a.Ref, b.Ref); c != 0 {
		return c
	}
	if c := strings.Compare(string(a.Code), string(b.Code)); c != 0 {
		return c
	}
	return strings.Compare(a.Path, b.Path)
}

// CanonicalizeOwnershipAuditFindings returns a sorted, deduplicated copy of
// findings. The returned slice is always non-nil so empty results serialize as [].
func CanonicalizeOwnershipAuditFindings(findings []OwnershipAuditFinding) []OwnershipAuditFinding {
	if len(findings) == 0 {
		return []OwnershipAuditFinding{}
	}
	out := slices.Clone(findings)
	slices.SortFunc(out, CompareOwnershipAuditFinding)
	return slices.Compact(out)
}

// OwnershipAuditResult is the deterministic output of AuditHouseholdOwnership.
type OwnershipAuditResult struct {
	Complete       bool                    `json:"complete"`
	AssetsReviewed int                     `json:"assetsReviewed"`
	Findings       []OwnershipAuditFinding `json:"findings"`
}

func (r *OwnershipAuditResult) UnmarshalJSON(raw []byte) error {
	type wire OwnershipAuditResult
	return contractjson.Object(raw, (*wire)(r))
}
