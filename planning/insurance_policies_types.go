package planning

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// InsurancePolicySchemaVersion is the current VersionedEnvelope schemaVersion
	// for InsurancePolicy payloads.
	InsurancePolicySchemaVersion = 1

	insurancePolicyCollection         = "insurancepolicy"
	insurancePolicyCurrentCollection  = "v1/insurancepolicy"
	insurancePolicyRevisionCollection = "v1/insurancepolicyrev"

	// InsurancePolicyMaxCoverageCents is the inclusive upper bound ($1,000,000,000.00)
	// for exact-cent USD coverageAmount on InsurancePolicy.
	InsurancePolicyMaxCoverageCents int64 = 100_000_000_000

	insurancePolicyMaxCarrierBytes      = 120
	insurancePolicyMaxPolicyNumberBytes = 80
	insurancePolicySecretScanLimitBytes = 2048
	insurancePolicyMinCivilYear         = 1900
	insurancePolicyMaxCivilYear         = 2199
)

// InsurancePolicyKind identifies the supported classification of a household
// insurance policy tracked in the C4 versioned registry.
type InsurancePolicyKind string

const (
	InsurancePolicyTermLife   InsurancePolicyKind = "term_life"
	InsurancePolicyPermLife   InsurancePolicyKind = "perm_life"
	InsurancePolicyDisability InsurancePolicyKind = "disability"
	InsurancePolicyUmbrella   InsurancePolicyKind = "umbrella"
	InsurancePolicyHome       InsurancePolicyKind = "home"
	InsurancePolicyAuto       InsurancePolicyKind = "auto"
	InsurancePolicyLTC        InsurancePolicyKind = "ltc"
)

// IsValid reports whether k is one of the seven supported InsurancePolicyKind values.
func (k InsurancePolicyKind) IsValid() bool {
	switch k {
	case InsurancePolicyTermLife,
		InsurancePolicyPermLife,
		InsurancePolicyDisability,
		InsurancePolicyUmbrella,
		InsurancePolicyHome,
		InsurancePolicyAuto,
		InsurancePolicyLTC:
		return true
	default:
		return false
	}
}

// RequiresPersonInsured reports whether policies of kind k must insure a
// HouseholdEntity with kind == "person" (term_life, perm_life, disability, ltc).
func (k InsurancePolicyKind) RequiresPersonInsured() bool {
	switch k {
	case InsurancePolicyTermLife,
		InsurancePolicyPermLife,
		InsurancePolicyDisability,
		InsurancePolicyLTC:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for k.
func (k InsurancePolicyKind) String() string { return string(k) }

// PolicyBeneficiaryShare assigns an exact integer basis-point share (1..10000)
// to a C1 HouseholdEntity ID within a policy beneficiary tier.
type PolicyBeneficiaryShare struct {
	EntityID string `json:"entityId"`
	Bps      int    `json:"bps"`
}

// UnmarshalJSON strictly decodes a PolicyBeneficiaryShare JSON object,
// rejecting unknown fields, duplicate keys, missing required fields, and nulls
// with RFC 6901 JSON Pointer errors.
func (s *PolicyBeneficiaryShare) UnmarshalJSON(raw []byte) error {
	type wire PolicyBeneficiaryShare
	return contractjson.Object(raw, (*wire)(s))
}

// PolicyBeneficiaries records primary and optional contingent beneficiary tiers
// on an InsurancePolicy. When non-nil, Primary must be populated and each
// populated tier must sum via exact integer arithmetic to 10000 bps.
type PolicyBeneficiaries struct {
	Primary    []PolicyBeneficiaryShare `json:"primary,omitempty"`
	Contingent []PolicyBeneficiaryShare `json:"contingent,omitempty"`
}

// UnmarshalJSON strictly decodes a PolicyBeneficiaries JSON object, rejecting
// unknown fields, duplicate keys, and nulls with RFC 6901 JSON Pointer errors.
func (b *PolicyBeneficiaries) UnmarshalJSON(raw []byte) error {
	type wire PolicyBeneficiaries
	return contractjson.Object(raw, (*wire)(b))
}

// Validate checks PolicyBeneficiaries invariants without mutating b.
func (b PolicyBeneficiaries) Validate() error {
	_, err := b.Canonical()
	return err
}

// Canonical validates b and returns a cloned copy with each populated tier
// sorted in canonical ascending entityId order.
func (b PolicyBeneficiaries) Canonical() (PolicyBeneficiaries, error) {
	if len(b.Primary) == 0 {
		if len(b.Contingent) > 0 {
			return PolicyBeneficiaries{}, contractjson.At("primary", errors.New("primary beneficiaries are required when contingent beneficiaries are supplied"))
		}
		return PolicyBeneficiaries{}, contractjson.At("primary", errors.New("beneficiaries must include at least one primary beneficiary"))
	}
	primary, err := canonicalizePolicyBeneficiaryTier("primary", b.Primary)
	if err != nil {
		return PolicyBeneficiaries{}, err
	}
	var contingent []PolicyBeneficiaryShare
	if len(b.Contingent) > 0 {
		contingent, err = canonicalizePolicyBeneficiaryTier("contingent", b.Contingent)
		if err != nil {
			return PolicyBeneficiaries{}, err
		}
	}
	return PolicyBeneficiaries{
		Primary:    primary,
		Contingent: contingent,
	}, nil
}

func canonicalizePolicyBeneficiaryTier(field string, shares []PolicyBeneficiaryShare) ([]PolicyBeneficiaryShare, error) {
	seen := make(map[string]struct{}, len(shares))
	out := make([]PolicyBeneficiaryShare, 0, len(shares))
	var total int64
	for i, share := range shares {
		idx := strconv.Itoa(i)
		if !inventoryLabel(share.EntityID) {
			return nil, contractjson.At(field, contractjson.At(idx, contractjson.At("entityId", errors.New("entityId must be a nonempty label without surrounding whitespace or control characters"))))
		}
		if _, dup := seen[share.EntityID]; dup {
			return nil, contractjson.At(field, contractjson.At(idx, contractjson.At("entityId", fmt.Errorf("duplicate entityId %q in %s", share.EntityID, field))))
		}
		seen[share.EntityID] = struct{}{}
		if share.Bps < MinOwnershipShareBps || share.Bps > MaxOwnershipBps {
			return nil, contractjson.At(field, contractjson.At(idx, contractjson.At("bps", fmt.Errorf("bps must be an integer between %d and %d", MinOwnershipShareBps, MaxOwnershipBps))))
		}
		next, err := checkedAdd64(total, int64(share.Bps))
		if err != nil {
			return nil, contractjson.At(field, err)
		}
		total = next
		out = append(out, share)
	}
	if total != MaxOwnershipBps {
		return nil, contractjson.At(field, fmt.Errorf("%s beneficiaries must sum to exactly %d bps, got %d", field, MaxOwnershipBps, total))
	}
	slices.SortFunc(out, func(a, b PolicyBeneficiaryShare) int {
		return strings.Compare(a.EntityID, b.EntityID)
	})
	return slices.Clip(out), nil
}

// InsurancePolicy is the v1 domain payload for a household insurance policy
// persisted inside a C0 VersionedEnvelope.
//
// EmployerSponsored is always explicitly serialized (never omitempty) so
// downstream risk checks distinguish portable individual policies (false) from
// employer-sponsored group coverage that terminates on job loss (true).
type InsurancePolicy struct {
	ID                string               `json:"id"`
	Kind              InsurancePolicyKind  `json:"kind"`
	Carrier           string               `json:"carrier"`
	PolicyNumber      string               `json:"policyNumber"`
	EmployerSponsored bool                 `json:"employerSponsored"`
	InsuredEntityID   string               `json:"insuredEntityId"`
	OwnerEntityID     string               `json:"ownerEntityId"`
	LinkedAssetRef    string               `json:"linkedAssetRef,omitempty"`
	LinkedExpenseID   string               `json:"linkedExpenseId,omitempty"`
	CoverageAmount    USD                  `json:"coverageAmount"`
	Deductible        USD                  `json:"deductible"`
	AnnualPremium     USD                  `json:"annualPremium"`
	RenewalDate       string               `json:"renewalDate"`
	TermEndDate       string               `json:"termEndDate,omitempty"`
	Beneficiaries     *PolicyBeneficiaries `json:"beneficiaries,omitempty"`
	DocumentRefIDs    []string             `json:"documentRefIds,omitempty"`
}

// UnmarshalJSON strictly decodes an InsurancePolicy JSON object, rejecting
// unknown fields/attachments, duplicate keys, missing required fields
// (including employerSponsored), null values, and explicit blank optional
// strings with RFC 6901 JSON Pointer errors.
func (p *InsurancePolicy) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                string               `json:"id"`
		Kind              InsurancePolicyKind  `json:"kind"`
		Carrier           string               `json:"carrier"`
		PolicyNumber      string               `json:"policyNumber"`
		EmployerSponsored bool                 `json:"employerSponsored"`
		InsuredEntityID   string               `json:"insuredEntityId"`
		OwnerEntityID     string               `json:"ownerEntityId"`
		LinkedAssetRef    *string              `json:"linkedAssetRef,omitempty"`
		LinkedExpenseID   *string              `json:"linkedExpenseId,omitempty"`
		CoverageAmount    USD                  `json:"coverageAmount"`
		Deductible        USD                  `json:"deductible"`
		AnnualPremium     USD                  `json:"annualPremium"`
		RenewalDate       string               `json:"renewalDate"`
		TermEndDate       *string              `json:"termEndDate,omitempty"`
		Beneficiaries     *PolicyBeneficiaries `json:"beneficiaries,omitempty"`
		DocumentRefIDs    []string             `json:"documentRefIds,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	linkedAssetRef, err := decodeOtherAssetOptionalString("linkedAssetRef", wire.LinkedAssetRef)
	if err != nil {
		return err
	}
	linkedExpenseID, err := decodeOtherAssetOptionalString("linkedExpenseId", wire.LinkedExpenseID)
	if err != nil {
		return err
	}
	termEndDate := ""
	if wire.TermEndDate != nil {
		if strings.TrimSpace(*wire.TermEndDate) == "" {
			return contractjson.At("termEndDate", errors.New("termEndDate must be a valid YYYY-MM-DD date when supplied"))
		}
		termEndDate = *wire.TermEndDate
	}
	*p = InsurancePolicy{
		ID:                wire.ID,
		Kind:              wire.Kind,
		Carrier:           wire.Carrier,
		PolicyNumber:      wire.PolicyNumber,
		EmployerSponsored: wire.EmployerSponsored,
		InsuredEntityID:   wire.InsuredEntityID,
		OwnerEntityID:     wire.OwnerEntityID,
		LinkedAssetRef:    linkedAssetRef,
		LinkedExpenseID:   linkedExpenseID,
		CoverageAmount:    wire.CoverageAmount,
		Deductible:        wire.Deductible,
		AnnualPremium:     wire.AnnualPremium,
		RenewalDate:       wire.RenewalDate,
		TermEndDate:       termEndDate,
		Beneficiaries:     wire.Beneficiaries,
		DocumentRefIDs:    wire.DocumentRefIDs,
	}
	return nil
}

// Ref returns the canonical C1 policy:<id> AssetRef for p.
func (p InsurancePolicy) Ref() (AssetRef, error) {
	if err := ValidateInsurancePolicyID(p.ID); err != nil {
		return "", err
	}
	return FormatAssetRef(AssetRefPolicy, p.ID)
}

// Validate checks all InsurancePolicy domain invariants and secret-rejection
// rules without mutating p.
func (p InsurancePolicy) Validate() error {
	_, err := p.Canonical()
	return err
}

// Canonical validates p and returns a cloned copy with trimmed carrier and
// policyNumber, beneficiary tiers sorted in ascending entityId order, and
// documentRefIds sorted in ascending byte order.
func (p InsurancePolicy) Canonical() (InsurancePolicy, error) {
	if err := ValidateInsurancePolicyID(p.ID); err != nil {
		return InsurancePolicy{}, contractjson.At("id", err)
	}
	if !p.Kind.IsValid() {
		return InsurancePolicy{}, contractjson.At("kind", errors.New("kind must be term_life, perm_life, disability, umbrella, home, auto, or ltc"))
	}
	carrier, err := normalizeInsurancePolicyCarrier(p.Carrier)
	if err != nil {
		return InsurancePolicy{}, contractjson.At("carrier", err)
	}
	policyNumber, err := normalizeInsurancePolicyNumber(p.PolicyNumber)
	if err != nil {
		return InsurancePolicy{}, err
	}
	if !inventoryLabel(p.InsuredEntityID) {
		return InsurancePolicy{}, contractjson.At("insuredEntityId", errors.New("insuredEntityId must be a nonempty label without surrounding whitespace or control characters"))
	}
	if !inventoryLabel(p.OwnerEntityID) {
		return InsurancePolicy{}, contractjson.At("ownerEntityId", errors.New("ownerEntityId must be a nonempty label without surrounding whitespace or control characters"))
	}
	linkedAssetRef, err := validateInsurancePolicyLinkedAssetRef(p.LinkedAssetRef)
	if err != nil {
		return InsurancePolicy{}, err
	}
	if p.LinkedExpenseID != "" && !inventoryLabel(p.LinkedExpenseID) {
		return InsurancePolicy{}, contractjson.At("linkedExpenseId", errors.New("linkedExpenseId must be a nonempty label without surrounding whitespace or control characters"))
	}

	coverageCents := p.CoverageAmount.Cents()
	if coverageCents <= 0 || coverageCents > InsurancePolicyMaxCoverageCents {
		return InsurancePolicy{}, contractjson.At("coverageAmount", errors.New("coverageAmount must be strictly greater than $0.00 and at most $1,000,000,000.00"))
	}
	if p.Deductible.Cents() < 0 {
		return InsurancePolicy{}, contractjson.At("deductible", errors.New("deductible must be greater than or equal to $0.00"))
	}
	if p.AnnualPremium.Cents() < 0 {
		return InsurancePolicy{}, contractjson.At("annualPremium", errors.New("annualPremium must be greater than or equal to $0.00"))
	}

	if err := validateInsurancePolicyCivilDate("renewalDate", p.RenewalDate); err != nil {
		return InsurancePolicy{}, contractjson.At("renewalDate", err)
	}
	switch p.Kind {
	case InsurancePolicyTermLife:
		if p.TermEndDate == "" {
			return InsurancePolicy{}, contractjson.At("termEndDate", errors.New("termEndDate is required for term_life policies"))
		}
		if err := validateInsurancePolicyCivilDate("termEndDate", p.TermEndDate); err != nil {
			return InsurancePolicy{}, contractjson.At("termEndDate", err)
		}
	case InsurancePolicyPermLife:
		if p.TermEndDate != "" {
			return InsurancePolicy{}, contractjson.At("termEndDate", errors.New("termEndDate must be omitted for perm_life policies"))
		}
	default:
		if p.TermEndDate != "" {
			if err := validateInsurancePolicyCivilDate("termEndDate", p.TermEndDate); err != nil {
				return InsurancePolicy{}, contractjson.At("termEndDate", err)
			}
		}
	}

	var beneficiariesCopy *PolicyBeneficiaries
	if p.Beneficiaries != nil {
		canonBenef, err := p.Beneficiaries.Canonical()
		if err != nil {
			return InsurancePolicy{}, contractjson.At("beneficiaries", err)
		}
		beneficiariesCopy = &canonBenef
	}

	docRefIDs, err := canonicalizeOtherAssetDocumentRefIDs(p.DocumentRefIDs)
	if err != nil {
		return InsurancePolicy{}, err
	}

	return InsurancePolicy{
		ID:                p.ID,
		Kind:              p.Kind,
		Carrier:           carrier,
		PolicyNumber:      policyNumber,
		EmployerSponsored: p.EmployerSponsored,
		InsuredEntityID:   p.InsuredEntityID,
		OwnerEntityID:     p.OwnerEntityID,
		LinkedAssetRef:    linkedAssetRef,
		LinkedExpenseID:   p.LinkedExpenseID,
		CoverageAmount:    p.CoverageAmount,
		Deductible:        p.Deductible,
		AnnualPremium:     p.AnnualPremium,
		RenewalDate:       p.RenewalDate,
		TermEndDate:       p.TermEndDate,
		Beneficiaries:     beneficiariesCopy,
		DocumentRefIDs:    docRefIDs,
	}, nil
}

// ValidateInsurancePolicyID checks that id matches ^[a-z0-9][a-z0-9._-]{0,63}$.
func ValidateInsurancePolicyID(id string) error {
	if !equitySlugRe.MatchString(id) {
		return contractjson.Invalid(errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	return nil
}

// SaveInsurancePolicyRequest creates (expectedRevision omitted) or replaces
// (expectedRevision set to the observed C0 revision) a versioned InsurancePolicy.
type SaveInsurancePolicyRequest struct {
	Payload          InsurancePolicy `json:"payload"`
	EffectiveAt      string          `json:"effectiveAt"`
	ExpectedRevision Revision        `json:"expectedRevision,omitempty"`
	ActorEntityID    string          `json:"actorEntityId,omitempty"`
	SourceDocID      string          `json:"sourceDocId,omitempty"`
	ProposalID       string          `json:"proposalId,omitempty"`
}

func (r *SaveInsurancePolicyRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          InsurancePolicy `json:"payload"`
		EffectiveAt      string          `json:"effectiveAt"`
		ExpectedRevision *Revision       `json:"expectedRevision,omitempty"`
		ActorEntityID    *string         `json:"actorEntityId,omitempty"`
		SourceDocID      *string         `json:"sourceDocId,omitempty"`
		ProposalID       *string         `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	expectedRev, err := decodeOtherAssetOptionalRevision("expectedRevision", wire.ExpectedRevision)
	if err != nil {
		return err
	}
	actorID, err := decodeOtherAssetOptionalString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOtherAssetOptionalString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = SaveInsurancePolicyRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks SaveInsurancePolicyRequest fields without mutating r.
func (r SaveInsurancePolicyRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveInsurancePolicyRequest) Canonical() (SaveInsurancePolicyRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveInsurancePolicyRequest{}, contractjson.At("payload", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return SaveInsurancePolicyRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveInsurancePolicyRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SaveInsurancePolicyRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SaveInsurancePolicyRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return SaveInsurancePolicyRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// InsurancePolicyIDRequest identifies one InsurancePolicy by its canonical ID.
type InsurancePolicyIDRequest struct {
	ID string `json:"id"`
}

func (r *InsurancePolicyIDRequest) UnmarshalJSON(raw []byte) error {
	type wire InsurancePolicyIDRequest
	return contractjson.Object(raw, (*wire)(r))
}

// Validate checks the canonical policy ID on InsurancePolicyIDRequest.
func (r InsurancePolicyIDRequest) Validate() error {
	if err := ValidateInsurancePolicyID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	return nil
}

// ListInsurancePoliciesRequest lists active InsurancePolicy envelopes,
// optionally filtered by exact AND criteria across kind, insuredEntityId,
// ownerEntityId, and employerSponsored.
type ListInsurancePoliciesRequest struct {
	Kind              InsurancePolicyKind `json:"kind,omitempty"`
	InsuredEntityID   string              `json:"insuredEntityId,omitempty"`
	OwnerEntityID     string              `json:"ownerEntityId,omitempty"`
	EmployerSponsored *bool               `json:"employerSponsored,omitempty"`
}

func (r *ListInsurancePoliciesRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Kind              *InsurancePolicyKind `json:"kind,omitempty"`
		InsuredEntityID   *string              `json:"insuredEntityId,omitempty"`
		OwnerEntityID     *string              `json:"ownerEntityId,omitempty"`
		EmployerSponsored *bool                `json:"employerSponsored,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var kind InsurancePolicyKind
	if wire.Kind != nil {
		if strings.TrimSpace(string(*wire.Kind)) == "" {
			return contractjson.At("kind", errors.New("kind must be term_life, perm_life, disability, umbrella, home, auto, or ltc when supplied"))
		}
		kind = *wire.Kind
	}
	insuredEntityID, err := decodeOtherAssetOptionalString("insuredEntityId", wire.InsuredEntityID)
	if err != nil {
		return err
	}
	ownerEntityID, err := decodeOtherAssetOptionalString("ownerEntityId", wire.OwnerEntityID)
	if err != nil {
		return err
	}
	*r = ListInsurancePoliciesRequest{
		Kind:              kind,
		InsuredEntityID:   insuredEntityID,
		OwnerEntityID:     ownerEntityID,
		EmployerSponsored: wire.EmployerSponsored,
	}
	return nil
}

// Validate checks the optional filter fields on ListInsurancePoliciesRequest.
func (r ListInsurancePoliciesRequest) Validate() error {
	if r.Kind != "" && !r.Kind.IsValid() {
		return contractjson.At("kind", errors.New("kind must be term_life, perm_life, disability, umbrella, home, auto, or ltc"))
	}
	if r.InsuredEntityID != "" && !inventoryLabel(r.InsuredEntityID) {
		return contractjson.At("insuredEntityId", errors.New("insuredEntityId must be a nonempty label without surrounding whitespace or control characters"))
	}
	if r.OwnerEntityID != "" && !inventoryLabel(r.OwnerEntityID) {
		return contractjson.At("ownerEntityId", errors.New("ownerEntityId must be a nonempty label without surrounding whitespace or control characters"))
	}
	return nil
}

// ArchiveInsurancePolicyRequest tombstones an active InsurancePolicy using C0
// optimistic concurrency and optional provenance metadata.
type ArchiveInsurancePolicyRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

func (r *ArchiveInsurancePolicyRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID               string   `json:"id"`
		EffectiveAt      string   `json:"effectiveAt"`
		ExpectedRevision Revision `json:"expectedRevision"`
		ActorEntityID    *string  `json:"actorEntityId,omitempty"`
		SourceDocID      *string  `json:"sourceDocId,omitempty"`
		ProposalID       *string  `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	actorID, err := decodeOtherAssetOptionalString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOtherAssetOptionalString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = ArchiveInsurancePolicyRequest{
		ID:               wire.ID,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks ArchiveInsurancePolicyRequest fields without mutating r.
func (r ArchiveInsurancePolicyRequest) Validate() error {
	if err := ValidateInsurancePolicyID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", err)
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}

func normalizeInsurancePolicyCarrier(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errors.New("carrier must be valid UTF-8")
	}
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", errors.New("carrier must not contain control characters")
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", errors.New("carrier must be nonblank")
	}
	if len(trimmed) > insurancePolicyMaxCarrierBytes {
		return "", fmt.Errorf("carrier must be at most %d UTF-8 bytes", insurancePolicyMaxCarrierBytes)
	}
	return trimmed, nil
}

func normalizeInsurancePolicyNumber(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", contractjson.At("policyNumber", errors.New("policyNumber must be valid UTF-8"))
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) <= insurancePolicySecretScanLimitBytes {
		if err := ValidateNoSecretMaterial("policyNumber", trimmed); err != nil {
			return "", err
		}
	}
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", contractjson.At("policyNumber", errors.New("policyNumber must not contain control characters"))
	}
	if len(trimmed) == 0 {
		return "", contractjson.At("policyNumber", errors.New("policyNumber must be nonblank"))
	}
	if len(trimmed) > insurancePolicyMaxPolicyNumberBytes {
		return "", contractjson.At("policyNumber", fmt.Errorf("policyNumber must be at most %d UTF-8 bytes", insurancePolicyMaxPolicyNumberBytes))
	}
	return trimmed, nil
}

func validateInsurancePolicyLinkedAssetRef(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	canonical, err := ParseAssetRef(raw)
	if err != nil {
		return "", contractjson.At("linkedAssetRef", err)
	}
	switch canonical.Kind() {
	case AssetRefProperty, AssetRefOther, AssetRefAccount, AssetRefGrant:
		return string(canonical), nil
	default:
		return "", contractjson.At("linkedAssetRef", fmt.Errorf("linkedAssetRef prefix %q must be property, other, account, or grant", canonical.Kind()))
	}
}

func validateInsurancePolicyCivilDate(field, date string) error {
	t, err := parseStrictISODate(date)
	if err != nil {
		return err
	}
	if t.Year() < insurancePolicyMinCivilYear || t.Year() > insurancePolicyMaxCivilYear {
		return fmt.Errorf("%s year must be between %d and %d", field, insurancePolicyMinCivilYear, insurancePolicyMaxCivilYear)
	}
	return nil
}
