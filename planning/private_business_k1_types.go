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
	// PrivateBusinessK1SchemaVersion is the current VersionedEnvelope
	// schemaVersion for PrivateBusinessK1 payloads.
	PrivateBusinessK1SchemaVersion = 1

	privateBusinessK1Collection         = "privatebusinessk1"
	privateBusinessK1CurrentCollection  = "v1/privatebusinessk1"
	privateBusinessK1RevisionCollection = "v1/privatebusinessk1rev"

	// PrivateBusinessK1MinTaxYear and PrivateBusinessK1MaxTaxYear bound valid
	// 4-digit Schedule K-1 tax years.
	PrivateBusinessK1MinTaxYear = 1900
	PrivateBusinessK1MaxTaxYear = 2199

	// PrivateBusinessK1MinOwnershipPctBps and PrivateBusinessK1MaxOwnershipPctBps
	// bound optional ownership percentages in basis points (0.01% to 100.00%).
	PrivateBusinessK1MinOwnershipPctBps = 1
	PrivateBusinessK1MaxOwnershipPctBps = 10000

	// PrivateBusinessK1MaxAmountCents is the inclusive magnitude bound
	// ($1,000,000,000.00) for exact-cent USD fields on PrivateBusinessK1.
	PrivateBusinessK1MaxAmountCents int64 = 100_000_000_000

	privateBusinessK1MaxDocumentRefIDs = 25
	privateBusinessK1MaxNotesBytes     = 2048

	// Canonical PrivateBusinessK1 entityForm values.
	PrivateBusinessK1EntityFormPartnership1065 = "partnership_1065"
	PrivateBusinessK1EntityFormSCorp1120S      = "s_corp_1120s"
	PrivateBusinessK1EntityFormTrustEstate1041 = "trust_estate_1041"

	// Canonical PrivateBusinessK1 status values.
	PrivateBusinessK1StatusEstimated = "estimated"
	PrivateBusinessK1StatusFinal     = "final"
	PrivateBusinessK1StatusAmended   = "amended"

	// Canonical PrivateBusinessK1 IRC §469 activityType values.
	PrivateBusinessK1ActivityNonPassive = "non_passive"
	PrivateBusinessK1ActivityPassive    = "passive"

	// Canonical PrivateBusinessCapitalAccount method values.
	PrivateBusinessCapitalMethodTaxBasis        = "tax_basis"
	PrivateBusinessCapitalMethodSCorpStockBasis = "scorp_stock_basis"
)

var validPrivateBusinessK1USStateCodes = map[string]struct{}{
	"AL": {}, "AK": {}, "AZ": {}, "AR": {}, "CA": {}, "CO": {}, "CT": {}, "DE": {}, "DC": {}, "FL": {},
	"GA": {}, "HI": {}, "ID": {}, "IL": {}, "IN": {}, "IA": {}, "KS": {}, "KY": {}, "LA": {}, "ME": {},
	"MD": {}, "MA": {}, "MI": {}, "MN": {}, "MS": {}, "MO": {}, "MT": {}, "NE": {}, "NV": {}, "NH": {},
	"NJ": {}, "NM": {}, "NY": {}, "NC": {}, "ND": {}, "OH": {}, "OK": {}, "OR": {}, "PA": {}, "RI": {},
	"SC": {}, "SD": {}, "TN": {}, "TX": {}, "UT": {}, "VT": {}, "VA": {}, "WA": {}, "WV": {}, "WI": {},
	"WY": {},
}

// IsValidPrivateBusinessK1EntityForm reports whether form is partnership_1065,
// s_corp_1120s, or trust_estate_1041.
func IsValidPrivateBusinessK1EntityForm(form string) bool {
	switch form {
	case PrivateBusinessK1EntityFormPartnership1065,
		PrivateBusinessK1EntityFormSCorp1120S,
		PrivateBusinessK1EntityFormTrustEstate1041:
		return true
	default:
		return false
	}
}

// IsValidPrivateBusinessK1Status reports whether status is estimated, final, or
// amended.
func IsValidPrivateBusinessK1Status(status string) bool {
	switch status {
	case PrivateBusinessK1StatusEstimated,
		PrivateBusinessK1StatusFinal,
		PrivateBusinessK1StatusAmended:
		return true
	default:
		return false
	}
}

// IsValidPrivateBusinessK1ActivityType reports whether activityType is
// non_passive or passive.
func IsValidPrivateBusinessK1ActivityType(activityType string) bool {
	return activityType == PrivateBusinessK1ActivityNonPassive ||
		activityType == PrivateBusinessK1ActivityPassive
}

// IsValidPrivateBusinessCapitalAccountMethod reports whether method is
// tax_basis or scorp_stock_basis.
func IsValidPrivateBusinessCapitalAccountMethod(method string) bool {
	return method == PrivateBusinessCapitalMethodTaxBasis ||
		method == PrivateBusinessCapitalMethodSCorpStockBasis
}

// ValidatePrivateBusinessK1ID checks that id matches ^[a-z0-9][a-z0-9._-]{0,63}$.
func ValidatePrivateBusinessK1ID(id string) error {
	if !equitySlugRe.MatchString(id) {
		return contractjson.Invalid(errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	return nil
}

// PrivateBusinessK1Items holds exact-cent Schedule K-1 pass-through income,
// deduction, distribution, and withholding line items.
type PrivateBusinessK1Items struct {
	OrdinaryBusinessIncome    USD    `json:"ordinaryBusinessIncome,omitempty"`
	NetRentalRealEstateIncome USD    `json:"netRentalRealEstateIncome,omitempty"`
	OtherNetRentalIncome      USD    `json:"otherNetRentalIncome,omitempty"`
	GuaranteedPayments        USD    `json:"guaranteedPayments,omitempty"`
	InterestIncome            USD    `json:"interestIncome,omitempty"`
	OrdinaryDividends         USD    `json:"ordinaryDividends,omitempty"`
	QualifiedDividends        USD    `json:"qualifiedDividends,omitempty"`
	NetShortTermCapitalGain   USD    `json:"netShortTermCapitalGain,omitempty"`
	NetLongTermCapitalGain    USD    `json:"netLongTermCapitalGain,omitempty"`
	Section1231Gain           USD    `json:"section1231Gain,omitempty"`
	Section179Deduction       USD    `json:"section179Deduction,omitempty"`
	QBISection199AIncome      *USD   `json:"qbiSection199AIncome,omitempty"`
	Distributions             USD    `json:"distributions,omitempty"`
	FederalTaxWithheld        USD    `json:"federalTaxWithheld,omitempty"`
	StateTaxWithheld          USD    `json:"stateTaxWithheld,omitempty"`
	StateCode                 string `json:"stateCode,omitempty"`
}

// UnmarshalJSON strictly decodes PrivateBusinessK1Items, rejecting unknown
// fields, duplicate keys, nulls, and explicit blank stateCode strings with
// RFC 6901 JSON Pointer errors.
func (it *PrivateBusinessK1Items) UnmarshalJSON(raw []byte) error {
	var wire struct {
		OrdinaryBusinessIncome    USD     `json:"ordinaryBusinessIncome,omitempty"`
		NetRentalRealEstateIncome USD     `json:"netRentalRealEstateIncome,omitempty"`
		OtherNetRentalIncome      USD     `json:"otherNetRentalIncome,omitempty"`
		GuaranteedPayments        USD     `json:"guaranteedPayments,omitempty"`
		InterestIncome            USD     `json:"interestIncome,omitempty"`
		OrdinaryDividends         USD     `json:"ordinaryDividends,omitempty"`
		QualifiedDividends        USD     `json:"qualifiedDividends,omitempty"`
		NetShortTermCapitalGain   USD     `json:"netShortTermCapitalGain,omitempty"`
		NetLongTermCapitalGain    USD     `json:"netLongTermCapitalGain,omitempty"`
		Section1231Gain           USD     `json:"section1231Gain,omitempty"`
		Section179Deduction       USD     `json:"section179Deduction,omitempty"`
		QBISection199AIncome      *USD    `json:"qbiSection199AIncome,omitempty"`
		Distributions             USD     `json:"distributions,omitempty"`
		FederalTaxWithheld        USD     `json:"federalTaxWithheld,omitempty"`
		StateTaxWithheld          USD     `json:"stateTaxWithheld,omitempty"`
		StateCode                 *string `json:"stateCode,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	stateCode, err := decodeOtherAssetOptionalString("stateCode", wire.StateCode)
	if err != nil {
		return err
	}
	*it = PrivateBusinessK1Items{
		OrdinaryBusinessIncome:    wire.OrdinaryBusinessIncome,
		NetRentalRealEstateIncome: wire.NetRentalRealEstateIncome,
		OtherNetRentalIncome:      wire.OtherNetRentalIncome,
		GuaranteedPayments:        wire.GuaranteedPayments,
		InterestIncome:            wire.InterestIncome,
		OrdinaryDividends:         wire.OrdinaryDividends,
		QualifiedDividends:        wire.QualifiedDividends,
		NetShortTermCapitalGain:   wire.NetShortTermCapitalGain,
		NetLongTermCapitalGain:    wire.NetLongTermCapitalGain,
		Section1231Gain:           wire.Section1231Gain,
		Section179Deduction:       wire.Section179Deduction,
		QBISection199AIncome:      wire.QBISection199AIncome,
		Distributions:             wire.Distributions,
		FederalTaxWithheld:        wire.FederalTaxWithheld,
		StateTaxWithheld:          wire.StateTaxWithheld,
		StateCode:                 stateCode,
	}
	return nil
}

// PrivateBusinessCapitalAccount tracks the IRS Form 1065 Item L tax-basis
// capital account (partnership_1065) or Form 7203 shareholder stock basis
// (s_corp_1120s) rollforward in exact cents.
type PrivateBusinessCapitalAccount struct {
	Method                   string `json:"method"`
	BeginningCapital         USD    `json:"beginningCapital"`
	Contributions            USD    `json:"contributions"`
	CurrentYearNetIncomeLoss USD    `json:"currentYearNetIncomeLoss"`
	OtherIncreaseDecrease    USD    `json:"otherIncreaseDecrease,omitempty"`
	Distributions            USD    `json:"distributions"`
	EndingCapital            USD    `json:"endingCapital"`
}

// UnmarshalJSON strictly decodes PrivateBusinessCapitalAccount, requiring
// method, beginningCapital, contributions, currentYearNetIncomeLoss,
// distributions, and endingCapital while allowing otherIncreaseDecrease to be
// omitted (defaulting to $0.00).
func (c *PrivateBusinessCapitalAccount) UnmarshalJSON(raw []byte) error {
	type wire PrivateBusinessCapitalAccount
	return contractjson.Object(raw, (*wire)(c))
}

// PrivateBusinessK1 is the v1 domain payload for a pass-through Schedule K-1
// and optional tax-basis/stock-basis capital-account rollforward linked to an
// active OtherAssetPrivateBusiness record and persisted inside a C0
// VersionedEnvelope.
type PrivateBusinessK1 struct {
	ID              string                         `json:"id"`
	AssetID         string                         `json:"assetId"`
	TaxYear         int                            `json:"taxYear"`
	EntityForm      string                         `json:"entityForm"`
	Status          string                         `json:"status"`
	ActivityType    string                         `json:"activityType"`
	OwnershipPctBps *int                           `json:"ownershipPctBps,omitempty"`
	Items           PrivateBusinessK1Items         `json:"items"`
	CapitalAccount  *PrivateBusinessCapitalAccount `json:"capitalAccount,omitempty"`
	DocumentRefIDs  []string                       `json:"documentRefIds,omitempty"`
	Notes           string                         `json:"notes,omitempty"`
}

// UnmarshalJSON strictly decodes a PrivateBusinessK1 JSON object, rejecting
// unknown fields, duplicate keys, null values (including null documentRefIds
// entries), and explicit blank notes strings with RFC 6901 JSON Pointer errors.
func (k *PrivateBusinessK1) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID              string                         `json:"id"`
		AssetID         string                         `json:"assetId"`
		TaxYear         int                            `json:"taxYear"`
		EntityForm      string                         `json:"entityForm"`
		Status          string                         `json:"status"`
		ActivityType    string                         `json:"activityType"`
		OwnershipPctBps *int                           `json:"ownershipPctBps,omitempty"`
		Items           PrivateBusinessK1Items         `json:"items"`
		CapitalAccount  *PrivateBusinessCapitalAccount `json:"capitalAccount,omitempty"`
		DocumentRefIDs  []*string                      `json:"documentRefIds,omitempty"`
		Notes           *string                        `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var docRefIDs []string
	if len(wire.DocumentRefIDs) > 0 {
		docRefIDs = make([]string, len(wire.DocumentRefIDs))
		for i, ptr := range wire.DocumentRefIDs {
			if ptr == nil {
				return contractjson.At("documentRefIds", contractjson.At(strconv.Itoa(i), errors.New("documentRefId cannot be null")))
			}
			docRefIDs[i] = *ptr
		}
	}
	notes, err := decodeOtherAssetOptionalString("notes", wire.Notes)
	if err != nil {
		return err
	}
	*k = PrivateBusinessK1{
		ID:              wire.ID,
		AssetID:         wire.AssetID,
		TaxYear:         wire.TaxYear,
		EntityForm:      wire.EntityForm,
		Status:          wire.Status,
		ActivityType:    wire.ActivityType,
		OwnershipPctBps: wire.OwnershipPctBps,
		Items:           wire.Items,
		CapitalAccount:  wire.CapitalAccount,
		DocumentRefIDs:  docRefIDs,
		Notes:           notes,
	}
	return nil
}

// AssetRef returns the canonical C1 other:<encoded-assetId> AssetRef for the
// linked private business asset.
func (k PrivateBusinessK1) AssetRef() (AssetRef, error) {
	if err := ValidateOtherAssetID(k.AssetID); err != nil {
		return "", contractjson.At("assetId", err)
	}
	return FormatAssetRef(AssetRefOther, k.AssetID)
}

// Validate checks all PrivateBusinessK1 domain invariants, statutory rules,
// exact-cent rollforward identity, and offline secret screening without
// mutating k.
func (k PrivateBusinessK1) Validate() error {
	_, err := k.Canonical()
	return err
}

// Canonical validates k and returns a deep-cloned copy with documentRefIds
// sorted in ascending byte order.
func (k PrivateBusinessK1) Canonical() (PrivateBusinessK1, error) {
	if err := ValidatePrivateBusinessK1ID(k.ID); err != nil {
		return PrivateBusinessK1{}, contractjson.At("id", err)
	}
	if err := ValidateOtherAssetID(k.AssetID); err != nil {
		return PrivateBusinessK1{}, contractjson.At("assetId", err)
	}
	if err := validatePrivateBusinessK1TaxYear(k.TaxYear); err != nil {
		return PrivateBusinessK1{}, contractjson.At("taxYear", err)
	}
	if !IsValidPrivateBusinessK1EntityForm(k.EntityForm) {
		return PrivateBusinessK1{}, contractjson.At("entityForm", errors.New("entityForm must be partnership_1065, s_corp_1120s, or trust_estate_1041"))
	}
	if !IsValidPrivateBusinessK1Status(k.Status) {
		return PrivateBusinessK1{}, contractjson.At("status", errors.New("status must be estimated, final, or amended"))
	}
	if !IsValidPrivateBusinessK1ActivityType(k.ActivityType) {
		return PrivateBusinessK1{}, contractjson.At("activityType", errors.New("activityType must be non_passive or passive"))
	}

	var ownershipCopy *int
	if k.OwnershipPctBps != nil {
		bps := *k.OwnershipPctBps
		if bps < PrivateBusinessK1MinOwnershipPctBps || bps > PrivateBusinessK1MaxOwnershipPctBps {
			return PrivateBusinessK1{}, contractjson.At("ownershipPctBps", fmt.Errorf("ownershipPctBps must be between %d and %d", PrivateBusinessK1MinOwnershipPctBps, PrivateBusinessK1MaxOwnershipPctBps))
		}
		ownershipCopy = &bps
	}

	items, err := canonicalizePrivateBusinessK1Items(k.EntityForm, k.Items)
	if err != nil {
		return PrivateBusinessK1{}, contractjson.At("items", err)
	}

	capAcct, err := canonicalizePrivateBusinessCapitalAccount(k.EntityForm, items.Distributions, k.CapitalAccount)
	if err != nil {
		return PrivateBusinessK1{}, err
	}

	docRefIDs, err := canonicalizePrivateBusinessK1DocumentRefIDs(k.DocumentRefIDs)
	if err != nil {
		return PrivateBusinessK1{}, err
	}

	if err := validatePrivateBusinessK1Notes(k.Notes); err != nil {
		return PrivateBusinessK1{}, err
	}

	return PrivateBusinessK1{
		ID:              k.ID,
		AssetID:         k.AssetID,
		TaxYear:         k.TaxYear,
		EntityForm:      k.EntityForm,
		Status:          k.Status,
		ActivityType:    k.ActivityType,
		OwnershipPctBps: ownershipCopy,
		Items:           items,
		CapitalAccount:  capAcct,
		DocumentRefIDs:  docRefIDs,
		Notes:           k.Notes,
	}, nil
}

// SavePrivateBusinessK1Request creates (expectedRevision omitted) or replaces
// (expectedRevision set to the observed C0 revision) a versioned
// PrivateBusinessK1 record.
type SavePrivateBusinessK1Request struct {
	Payload          PrivateBusinessK1 `json:"payload"`
	EffectiveAt      string            `json:"effectiveAt"`
	ExpectedRevision Revision          `json:"expectedRevision,omitempty"`
	ActorEntityID    string            `json:"actorEntityId,omitempty"`
	SourceDocID      string            `json:"sourceDocId,omitempty"`
	ProposalID       string            `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SavePrivateBusinessK1Request.
func (r *SavePrivateBusinessK1Request) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          PrivateBusinessK1 `json:"payload"`
		EffectiveAt      string            `json:"effectiveAt"`
		ExpectedRevision *Revision         `json:"expectedRevision,omitempty"`
		ActorEntityID    *string           `json:"actorEntityId,omitempty"`
		SourceDocID      *string           `json:"sourceDocId,omitempty"`
		ProposalID       *string           `json:"proposalId,omitempty"`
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
	*r = SavePrivateBusinessK1Request{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks SavePrivateBusinessK1Request fields without mutating r.
func (r SavePrivateBusinessK1Request) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SavePrivateBusinessK1Request) Canonical() (SavePrivateBusinessK1Request, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SavePrivateBusinessK1Request{}, contractjson.At("payload", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return SavePrivateBusinessK1Request{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SavePrivateBusinessK1Request{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SavePrivateBusinessK1Request{}, err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SavePrivateBusinessK1Request{}, err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return SavePrivateBusinessK1Request{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetPrivateBusinessK1Request retrieves one active PrivateBusinessK1 envelope by ID.
type GetPrivateBusinessK1Request struct {
	ID string `json:"id"`
}

// UnmarshalJSON strictly decodes GetPrivateBusinessK1Request.
func (r *GetPrivateBusinessK1Request) UnmarshalJSON(raw []byte) error {
	type wire GetPrivateBusinessK1Request
	return contractjson.Object(raw, (*wire)(r))
}

// Validate checks ID on GetPrivateBusinessK1Request.
func (r GetPrivateBusinessK1Request) Validate() error {
	if err := ValidatePrivateBusinessK1ID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	return nil
}

// ListPrivateBusinessK1sRequest lists active PrivateBusinessK1 envelopes,
// optionally filtered conjunctively by TaxYear and/or AssetID.
type ListPrivateBusinessK1sRequest struct {
	TaxYear int    `json:"taxYear,omitempty"`
	AssetID string `json:"assetId,omitempty"`
}

// UnmarshalJSON strictly decodes ListPrivateBusinessK1sRequest, rejecting
// unknown fields, duplicate keys, nulls, explicit zero/out-of-range taxYear,
// and explicit blank assetId strings.
func (r *ListPrivateBusinessK1sRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TaxYear *int    `json:"taxYear,omitempty"`
		AssetID *string `json:"assetId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	taxYear := 0
	if wire.TaxYear != nil {
		if err := validatePrivateBusinessK1TaxYear(*wire.TaxYear); err != nil {
			return contractjson.At("taxYear", err)
		}
		taxYear = *wire.TaxYear
	}
	assetID, err := decodeOtherAssetOptionalString("assetId", wire.AssetID)
	if err != nil {
		return err
	}
	*r = ListPrivateBusinessK1sRequest{
		TaxYear: taxYear,
		AssetID: assetID,
	}
	return nil
}

// Validate checks optional TaxYear and AssetID filters on ListPrivateBusinessK1sRequest.
func (r ListPrivateBusinessK1sRequest) Validate() error {
	if r.TaxYear != 0 {
		if err := validatePrivateBusinessK1TaxYear(r.TaxYear); err != nil {
			return contractjson.At("taxYear", err)
		}
	}
	if r.AssetID != "" {
		if err := ValidateOtherAssetID(r.AssetID); err != nil {
			return contractjson.At("assetId", err)
		}
	}
	return nil
}

// ArchivePrivateBusinessK1Request tombstones an active PrivateBusinessK1 using
// C0 optimistic concurrency and optional provenance metadata.
type ArchivePrivateBusinessK1Request struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes ArchivePrivateBusinessK1Request.
func (r *ArchivePrivateBusinessK1Request) UnmarshalJSON(raw []byte) error {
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
	*r = ArchivePrivateBusinessK1Request{
		ID:               wire.ID,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks ArchivePrivateBusinessK1Request fields without mutating r.
func (r ArchivePrivateBusinessK1Request) Validate() error {
	if err := ValidatePrivateBusinessK1ID(r.ID); err != nil {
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

func validatePrivateBusinessK1TaxYear(year int) error {
	if year < PrivateBusinessK1MinTaxYear || year > PrivateBusinessK1MaxTaxYear {
		return fmt.Errorf("taxYear must be an integer between %d and %d", PrivateBusinessK1MinTaxYear, PrivateBusinessK1MaxTaxYear)
	}
	return nil
}

func validatePrivateBusinessK1SignedUSD(field string, v USD) error {
	c := v.Cents()
	if c < -PrivateBusinessK1MaxAmountCents || c > PrivateBusinessK1MaxAmountCents {
		return contractjson.At(field, fmt.Errorf("%s must be between -$1,000,000,000.00 and $1,000,000,000.00", field))
	}
	return nil
}

func validatePrivateBusinessK1NonNegUSD(field string, v USD) error {
	c := v.Cents()
	if c < 0 || c > PrivateBusinessK1MaxAmountCents {
		return contractjson.At(field, fmt.Errorf("%s must be between $0.00 and $1,000,000,000.00", field))
	}
	return nil
}

func canonicalizePrivateBusinessK1Items(entityForm string, it PrivateBusinessK1Items) (PrivateBusinessK1Items, error) {
	// Signed USD items: [-$1B, +$1B].
	for _, item := range []struct {
		field string
		val   USD
	}{
		{"ordinaryBusinessIncome", it.OrdinaryBusinessIncome},
		{"netRentalRealEstateIncome", it.NetRentalRealEstateIncome},
		{"otherNetRentalIncome", it.OtherNetRentalIncome},
		{"netShortTermCapitalGain", it.NetShortTermCapitalGain},
		{"netLongTermCapitalGain", it.NetLongTermCapitalGain},
		{"section1231Gain", it.Section1231Gain},
	} {
		if err := validatePrivateBusinessK1SignedUSD(item.field, item.val); err != nil {
			return PrivateBusinessK1Items{}, err
		}
	}
	var qbiCopy *USD
	if it.QBISection199AIncome != nil {
		if err := validatePrivateBusinessK1SignedUSD("qbiSection199AIncome", *it.QBISection199AIncome); err != nil {
			return PrivateBusinessK1Items{}, err
		}
		qbiCopy = cloneOtherAssetUSD(it.QBISection199AIncome)
	}

	// Nonnegative USD items: [$0.00, $1B].
	for _, item := range []struct {
		field string
		val   USD
	}{
		{"guaranteedPayments", it.GuaranteedPayments},
		{"interestIncome", it.InterestIncome},
		{"ordinaryDividends", it.OrdinaryDividends},
		{"qualifiedDividends", it.QualifiedDividends},
		{"section179Deduction", it.Section179Deduction},
		{"distributions", it.Distributions},
		{"federalTaxWithheld", it.FederalTaxWithheld},
		{"stateTaxWithheld", it.StateTaxWithheld},
	} {
		if err := validatePrivateBusinessK1NonNegUSD(item.field, item.val); err != nil {
			return PrivateBusinessK1Items{}, err
		}
	}

	// IRC §707(c): guaranteedPayments > $0.00 allowed only on partnership_1065.
	if it.GuaranteedPayments.Cents() > 0 && entityForm != PrivateBusinessK1EntityFormPartnership1065 {
		return PrivateBusinessK1Items{}, contractjson.At("guaranteedPayments", errors.New("guaranteedPayments is only allowed for partnership_1065"))
	}

	// Form 1041: section1231Gain and section179Deduction are not applicable to trust_estate_1041.
	if entityForm == PrivateBusinessK1EntityFormTrustEstate1041 {
		if it.Section1231Gain.Cents() != 0 {
			return PrivateBusinessK1Items{}, contractjson.At("section1231Gain", errors.New("section1231Gain is not allowed for trust_estate_1041"))
		}
		if it.Section179Deduction.Cents() > 0 {
			return PrivateBusinessK1Items{}, contractjson.At("section179Deduction", errors.New("section179Deduction is not allowed for trust_estate_1041"))
		}
	}

	// IRC §1(h)(11): qualifiedDividends <= ordinaryDividends.
	if it.QualifiedDividends.Cents() > it.OrdinaryDividends.Cents() {
		return PrivateBusinessK1Items{}, contractjson.At("qualifiedDividends", errors.New("qualifiedDividends must not exceed ordinaryDividends"))
	}

	// State withholding: stateCode required iff stateTaxWithheld > $0.00;
	// optional when $0.00, rejected if blank or not a 2-letter US state/DC code.
	if it.StateCode != "" {
		if _, ok := validPrivateBusinessK1USStateCodes[it.StateCode]; !ok {
			return PrivateBusinessK1Items{}, contractjson.At("stateCode", errors.New("stateCode must be a valid 2-letter uppercase US state or DC code"))
		}
	} else if it.StateTaxWithheld.Cents() > 0 {
		return PrivateBusinessK1Items{}, contractjson.At("stateCode", errors.New("stateCode is required when stateTaxWithheld is greater than $0.00"))
	}

	out := it
	out.QBISection199AIncome = qbiCopy
	return out, nil
}

func canonicalizePrivateBusinessCapitalAccount(
	entityForm string,
	itemsDistributions USD,
	capAcct *PrivateBusinessCapitalAccount,
) (*PrivateBusinessCapitalAccount, error) {
	if capAcct == nil {
		return nil, nil
	}
	if entityForm == PrivateBusinessK1EntityFormTrustEstate1041 {
		return nil, contractjson.At("capitalAccount", errors.New("capitalAccount is not allowed for trust_estate_1041"))
	}
	if !IsValidPrivateBusinessCapitalAccountMethod(capAcct.Method) {
		return nil, contractjson.At("capitalAccount", contractjson.At("method", errors.New("method must be tax_basis or scorp_stock_basis")))
	}
	isSCorp := entityForm == PrivateBusinessK1EntityFormSCorp1120S
	if (entityForm == PrivateBusinessK1EntityFormPartnership1065 && capAcct.Method != PrivateBusinessCapitalMethodTaxBasis) ||
		(isSCorp && capAcct.Method != PrivateBusinessCapitalMethodSCorpStockBasis) {
		return nil, contractjson.At("capitalAccount", contractjson.At("method", fmt.Errorf("method %q is incompatible with entityForm %q", capAcct.Method, entityForm)))
	}

	if isSCorp {
		if err := validatePrivateBusinessK1NonNegUSD("beginningCapital", capAcct.BeginningCapital); err != nil {
			return nil, contractjson.At("capitalAccount", err)
		}
	} else {
		if err := validatePrivateBusinessK1SignedUSD("beginningCapital", capAcct.BeginningCapital); err != nil {
			return nil, contractjson.At("capitalAccount", err)
		}
	}
	if err := validatePrivateBusinessK1NonNegUSD("contributions", capAcct.Contributions); err != nil {
		return nil, contractjson.At("capitalAccount", err)
	}
	if err := validatePrivateBusinessK1SignedUSD("currentYearNetIncomeLoss", capAcct.CurrentYearNetIncomeLoss); err != nil {
		return nil, contractjson.At("capitalAccount", err)
	}
	if err := validatePrivateBusinessK1SignedUSD("otherIncreaseDecrease", capAcct.OtherIncreaseDecrease); err != nil {
		return nil, contractjson.At("capitalAccount", err)
	}
	if err := validatePrivateBusinessK1NonNegUSD("distributions", capAcct.Distributions); err != nil {
		return nil, contractjson.At("capitalAccount", err)
	}
	if capAcct.Distributions.Cents() != itemsDistributions.Cents() {
		return nil, contractjson.At("capitalAccount", contractjson.At("distributions", fmt.Errorf("capitalAccount.distributions (%s) must equal items.distributions (%s)", capAcct.Distributions, itemsDistributions)))
	}

	// IRC §1367(a)(2): S-corp shareholder stock basis has a strict $0.00 floor;
	// Form 1065 Item L partnership tax-basis capital accounts may be negative.
	if isSCorp {
		if err := validatePrivateBusinessK1NonNegUSD("endingCapital", capAcct.EndingCapital); err != nil {
			return nil, contractjson.At("capitalAccount", err)
		}
	} else {
		if err := validatePrivateBusinessK1SignedUSD("endingCapital", capAcct.EndingCapital); err != nil {
			return nil, contractjson.At("capitalAccount", err)
		}
	}

	// Exact-cent Form 1065 Item L / Form 7203 rollforward identity:
	// beginning + contributions + currentYearNetIncomeLoss + otherIncreaseDecrease - distributions == ending.
	expectedEndingCents := capAcct.BeginningCapital.Cents() +
		capAcct.Contributions.Cents() +
		capAcct.CurrentYearNetIncomeLoss.Cents() +
		capAcct.OtherIncreaseDecrease.Cents() -
		capAcct.Distributions.Cents()
	if expectedEndingCents != capAcct.EndingCapital.Cents() {
		return nil, contractjson.At("capitalAccount", contractjson.At("endingCapital", fmt.Errorf(
			"endingCapital (%s) must equal beginningCapital + contributions + currentYearNetIncomeLoss + otherIncreaseDecrease - distributions (%s)",
			capAcct.EndingCapital,
			USDFromCents(expectedEndingCents),
		)))
	}

	cp := *capAcct
	return &cp, nil
}

func canonicalizePrivateBusinessK1DocumentRefIDs(ids []string) ([]string, error) {
	if len(ids) > privateBusinessK1MaxDocumentRefIDs {
		return nil, contractjson.At("documentRefIds", fmt.Errorf("documentRefIds exceeds maximum of %d entries", privateBusinessK1MaxDocumentRefIDs))
	}
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for i, id := range ids {
		if err := validateOtherAssetDocumentRefID(id); err != nil {
			return nil, contractjson.At("documentRefIds", contractjson.At(strconv.Itoa(i), err))
		}
		if _, dup := seen[id]; dup {
			return nil, contractjson.At("documentRefIds", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate documentRefId %q", id)))
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

func validatePrivateBusinessK1Notes(notes string) error {
	if notes == "" {
		return nil
	}
	if !utf8.ValidString(notes) {
		return contractjson.At("notes", errors.New("notes must be valid UTF-8"))
	}
	if strings.TrimSpace(notes) == "" {
		return contractjson.At("notes", errors.New("notes must be nonblank when supplied"))
	}
	if len(notes) > privateBusinessK1MaxNotesBytes {
		return contractjson.At("notes", fmt.Errorf("notes must be at most %d UTF-8 bytes", privateBusinessK1MaxNotesBytes))
	}
	for _, r := range notes {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return contractjson.At("notes", errors.New("notes must not contain control characters other than newline and tab"))
		}
	}
	return ValidateNoSecretMaterial("notes", notes)
}
