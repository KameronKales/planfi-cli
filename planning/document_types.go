package planning

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// DocumentKind identifies the category of a local household DocumentRef.
type DocumentKind string

const (
	DocumentKindTrust               DocumentKind = "trust"
	DocumentKindWill                DocumentKind = "will"
	DocumentKindPOA                 DocumentKind = "poa"
	DocumentKindDeed                DocumentKind = "deed"
	DocumentKindPolicyDec           DocumentKind = "policy_dec"
	DocumentKind1040                DocumentKind = "1040"
	DocumentKindW2                  DocumentKind = "w2"
	DocumentKindPaystub             DocumentKind = "paystub"
	DocumentKindStatement           DocumentKind = "statement"
	DocumentKindCapitalImprovement  DocumentKind = "capital_improvement"
	DocumentKindK1                  DocumentKind = "k1"
	DocumentKind1099                DocumentKind = "1099"
	DocumentKindEstimatedTaxReceipt DocumentKind = "estimated_tax_receipt"
)

// IsValid reports whether k is a supported DocumentKind.
func (k DocumentKind) IsValid() bool {
	switch k {
	case DocumentKindTrust,
		DocumentKindWill,
		DocumentKindPOA,
		DocumentKindDeed,
		DocumentKindPolicyDec,
		DocumentKind1040,
		DocumentKindW2,
		DocumentKindPaystub,
		DocumentKindStatement,
		DocumentKindCapitalImprovement,
		DocumentKindK1,
		DocumentKind1099,
		DocumentKindEstimatedTaxReceipt:
		return true
	default:
		return false
	}
}

func (k DocumentKind) requiresTaxYear() bool {
	switch k {
	case DocumentKind1040,
		DocumentKindK1,
		DocumentKind1099,
		DocumentKindEstimatedTaxReceipt:
		return true
	default:
		return false
	}
}

func (k DocumentKind) allowsTaxYear() bool {
	if k.requiresTaxYear() {
		return true
	}
	switch k {
	case DocumentKindW2,
		DocumentKindPaystub,
		DocumentKindStatement,
		DocumentKindCapitalImprovement:
		return true
	default:
		return false
	}
}

// IsCoreCheckKind reports whether k is one of the six core document kinds
// supported in CheckDocuments checklists (trust, will, poa, deed, policy_dec, 1040).
func (k DocumentKind) IsCoreCheckKind() bool {
	switch k {
	case DocumentKindTrust,
		DocumentKindWill,
		DocumentKindPOA,
		DocumentKindDeed,
		DocumentKindPolicyDec,
		DocumentKind1040:
		return true
	default:
		return false
	}
}

// String returns the canonical DocumentKind wire value.
func (k DocumentKind) String() string { return string(k) }

// POAType distinguishes financial and medical power-of-attorney documents.
type POAType string

const (
	POATypeFinancial POAType = "financial"
	POATypeMedical   POAType = "medical"
)

// IsValid reports whether p is financial or medical.
func (p POAType) IsValid() bool {
	return p == POATypeFinancial || p == POATypeMedical
}

// String returns the canonical POAType wire value.
func (p POAType) String() string { return string(p) }

// DocumentRef stores validated metadata pointing to a local household source
// document (without binary file bytes) along with its SHA-256 digest, dates,
// kind-specific discriminators, and canonical C1 AssetRef links.
type DocumentRef struct {
	ID            string       `json:"id"`
	Kind          DocumentKind `json:"kind"`
	Title         string       `json:"title"`
	URI           string       `json:"uri"`
	SHA256        string       `json:"sha256"`
	EffectiveDate string       `json:"effectiveDate"`
	ExpiresOn     string       `json:"expiresOn,omitempty"`
	VerifiedAt    string       `json:"verifiedAt,omitempty"`
	TaxYear       int          `json:"taxYear,omitempty"`
	POAType       POAType      `json:"poaType,omitempty"`
	LinkedRefs    []AssetRef   `json:"linkedRefs"`
}

// UnmarshalJSON strictly decodes DocumentRef, rejecting unknown/attachment
// fields, duplicate keys, nulls, explicit empty optional strings, and
// non-positive explicit taxYear values with RFC 6901 JSON Pointer errors.
func (d *DocumentRef) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID            string       `json:"id"`
		Kind          DocumentKind `json:"kind"`
		Title         string       `json:"title"`
		URI           string       `json:"uri"`
		SHA256        string       `json:"sha256"`
		EffectiveDate string       `json:"effectiveDate"`
		ExpiresOn     *string      `json:"expiresOn,omitempty"`
		VerifiedAt    *string      `json:"verifiedAt,omitempty"`
		TaxYear       *int         `json:"taxYear,omitempty"`
		POAType       *POAType     `json:"poaType,omitempty"`
		LinkedRefs    []AssetRef   `json:"linkedRefs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	expiresOn := ""
	if wire.ExpiresOn != nil {
		if strings.TrimSpace(*wire.ExpiresOn) == "" {
			return contractjson.At("expiresOn", errors.New("expiresOn must be nonblank when supplied"))
		}
		expiresOn = *wire.ExpiresOn
	}
	verifiedAt := ""
	if wire.VerifiedAt != nil {
		if strings.TrimSpace(*wire.VerifiedAt) == "" {
			return contractjson.At("verifiedAt", errors.New("verifiedAt must be nonblank when supplied"))
		}
		verifiedAt = *wire.VerifiedAt
	}
	taxYear := 0
	if wire.TaxYear != nil {
		if !wire.Kind.allowsTaxYear() {
			return contractjson.At("taxYear", errors.New("taxYear is only allowed for 1040, k1, 1099, estimated_tax_receipt, w2, paystub, statement, and capital_improvement documents"))
		}
		if err := validateTaxYearValue(*wire.TaxYear); err != nil {
			return contractjson.At("taxYear", err)
		}
		taxYear = *wire.TaxYear
	}
	var poaType POAType
	if wire.POAType != nil {
		if wire.Kind != DocumentKindPOA {
			return contractjson.At("poaType", errors.New("poaType is only allowed for poa documents"))
		}
		if strings.TrimSpace(string(*wire.POAType)) == "" {
			return contractjson.At("poaType", errors.New("poaType must be financial or medical"))
		}
		poaType = *wire.POAType
	}
	*d = DocumentRef{
		ID:            wire.ID,
		Kind:          wire.Kind,
		Title:         wire.Title,
		URI:           wire.URI,
		SHA256:        wire.SHA256,
		EffectiveDate: wire.EffectiveDate,
		ExpiresOn:     expiresOn,
		VerifiedAt:    verifiedAt,
		TaxYear:       taxYear,
		POAType:       poaType,
		LinkedRefs:    wire.LinkedRefs,
	}
	return nil
}

// Ref returns the canonical doc:<encoded-id> AssetRef for d.
func (d DocumentRef) Ref() (AssetRef, error) {
	if err := ValidateDocumentID(d.ID); err != nil {
		return "", contractjson.At("id", err)
	}
	return FormatAssetRef(AssetRefDoc, d.ID)
}

// Validate enforces all DocumentRef/v1 pure-domain invariants without mutating d.
func (d DocumentRef) Validate() error {
	_, err := d.Canonical()
	return err
}

// Canonical validates d and returns a copy with LinkedRefs normalized to a
// non-nil slice sorted in canonical C1 AssetRef byte order.
func (d DocumentRef) Canonical() (DocumentRef, error) {
	if err := ValidateDocumentID(d.ID); err != nil {
		return DocumentRef{}, contractjson.At("id", err)
	}
	if !d.Kind.IsValid() {
		return DocumentRef{}, contractjson.At("kind", errors.New("kind must be trust, will, poa, deed, policy_dec, 1040, w2, paystub, statement, capital_improvement, k1, 1099, or estimated_tax_receipt"))
	}
	if err := validateDocumentText("title", d.Title, true, MaxDocumentTextBytes, false); err != nil {
		return DocumentRef{}, err
	}
	if err := ValidateLocalDocumentURI(d.URI); err != nil {
		return DocumentRef{}, contractjson.At("uri", err)
	}
	if err := ValidateDocumentSHA256(d.SHA256); err != nil {
		return DocumentRef{}, contractjson.At("sha256", err)
	}
	if err := validateDocumentCivilDate(d.EffectiveDate); err != nil {
		return DocumentRef{}, contractjson.At("effectiveDate", err)
	}
	if d.ExpiresOn != "" {
		if err := validateDocumentCivilDate(d.ExpiresOn); err != nil {
			return DocumentRef{}, contractjson.At("expiresOn", err)
		}
		if d.ExpiresOn < d.EffectiveDate {
			return DocumentRef{}, contractjson.At("expiresOn", errors.New("expiresOn must be on or after effectiveDate"))
		}
	}
	if d.VerifiedAt != "" {
		if _, err := ValidateDocumentUTCInstant(d.VerifiedAt); err != nil {
			return DocumentRef{}, contractjson.At("verifiedAt", err)
		}
	}
	switch {
	case d.Kind.requiresTaxYear():
		if d.TaxYear == 0 {
			return DocumentRef{}, contractjson.At("taxYear", fmt.Errorf("taxYear is required for %s documents", d.Kind))
		}
		if err := validateTaxYearValue(d.TaxYear); err != nil {
			return DocumentRef{}, contractjson.At("taxYear", err)
		}
	case d.Kind.allowsTaxYear():
		if d.TaxYear != 0 {
			if err := validateTaxYearValue(d.TaxYear); err != nil {
				return DocumentRef{}, contractjson.At("taxYear", err)
			}
		}
	default:
		if d.TaxYear != 0 {
			return DocumentRef{}, contractjson.At("taxYear", fmt.Errorf("taxYear is not allowed for %s documents", d.Kind))
		}
	}
	if d.Kind == DocumentKindPOA {
		if !d.POAType.IsValid() {
			return DocumentRef{}, contractjson.At("poaType", errors.New("poaType must be financial or medical for poa documents"))
		}
	} else if d.POAType != "" {
		return DocumentRef{}, contractjson.At("poaType", errors.New("poaType is only allowed for poa documents"))
	}
	links, err := canonicalizeDocumentLinkedRefs(d.LinkedRefs)
	if err != nil {
		return DocumentRef{}, err
	}
	out := d
	out.LinkedRefs = links
	return out, nil
}

// AdvisorRole classifies a trusted household advisor contact.
type AdvisorRole string

const (
	AdvisorRoleCPA            AdvisorRole = "cpa"
	AdvisorRoleEstateAttorney AdvisorRole = "estate_attorney"
	AdvisorRoleInsurance      AdvisorRole = "insurance"
	AdvisorRoleAdvisor        AdvisorRole = "advisor"
	AdvisorRoleHR             AdvisorRole = "hr"
)

// IsValid reports whether r is one of the five supported AdvisorRoles.
func (r AdvisorRole) IsValid() bool {
	switch r {
	case AdvisorRoleCPA, AdvisorRoleEstateAttorney, AdvisorRoleInsurance, AdvisorRoleAdvisor, AdvisorRoleHR:
		return true
	default:
		return false
	}
}

// String returns the canonical AdvisorRole wire value.
func (r AdvisorRole) String() string { return string(r) }

// AdvisorContact stores metadata for a household's trusted professional.
// Advisor IDs are distinct from household actor entity IDs, and display names
// may coincide across distinct contacts.
type AdvisorContact struct {
	ID         string      `json:"id"`
	Role       AdvisorRole `json:"role"`
	Name       string      `json:"name"`
	Firm       string      `json:"firm,omitempty"`
	Email      string      `json:"email,omitempty"`
	Phone      string      `json:"phone,omitempty"`
	Notes      string      `json:"notes,omitempty"`
	LinkedRefs []AssetRef  `json:"linkedRefs"`
}

// UnmarshalJSON strictly decodes AdvisorContact, rejecting unknown fields,
// duplicate keys, nulls, and explicit blank optional contact fields.
func (c *AdvisorContact) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID         string      `json:"id"`
		Role       AdvisorRole `json:"role"`
		Name       string      `json:"name"`
		Firm       *string     `json:"firm,omitempty"`
		Email      *string     `json:"email,omitempty"`
		Phone      *string     `json:"phone,omitempty"`
		Notes      *string     `json:"notes,omitempty"`
		LinkedRefs []AssetRef  `json:"linkedRefs"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	firm, err := decodeOptionalNonblankString("firm", wire.Firm)
	if err != nil {
		return err
	}
	email, err := decodeOptionalNonblankString("email", wire.Email)
	if err != nil {
		return err
	}
	phone, err := decodeOptionalNonblankString("phone", wire.Phone)
	if err != nil {
		return err
	}
	notes, err := decodeOptionalNonblankString("notes", wire.Notes)
	if err != nil {
		return err
	}
	*c = AdvisorContact{
		ID:         wire.ID,
		Role:       wire.Role,
		Name:       wire.Name,
		Firm:       firm,
		Email:      email,
		Phone:      phone,
		Notes:      notes,
		LinkedRefs: wire.LinkedRefs,
	}
	return nil
}

// Validate enforces all AdvisorContact/v1 pure-domain invariants without mutating c.
func (c AdvisorContact) Validate() error {
	_, err := c.Canonical()
	return err
}

// Canonical validates c and returns a copy with LinkedRefs normalized to a
// non-nil slice sorted in canonical C1 AssetRef byte order.
func (c AdvisorContact) Canonical() (AdvisorContact, error) {
	if err := ValidateDocumentID(c.ID); err != nil {
		return AdvisorContact{}, contractjson.At("id", err)
	}
	if !c.Role.IsValid() {
		return AdvisorContact{}, contractjson.At("role", errors.New("role must be cpa, estate_attorney, insurance, advisor, or hr"))
	}
	if err := validateDocumentText("name", c.Name, true, MaxDocumentTextBytes, false); err != nil {
		return AdvisorContact{}, err
	}
	if err := validateDocumentText("firm", c.Firm, false, MaxDocumentTextBytes, false); err != nil {
		return AdvisorContact{}, err
	}
	if err := validateDocumentText("email", c.Email, false, MaxDocumentTextBytes, false); err != nil {
		return AdvisorContact{}, err
	}
	if err := validateDocumentText("phone", c.Phone, false, MaxDocumentTextBytes, false); err != nil {
		return AdvisorContact{}, err
	}
	if err := validateDocumentText("notes", c.Notes, false, MaxAdvisorNotesBytes, true); err != nil {
		return AdvisorContact{}, err
	}
	links, err := canonicalizeDocumentLinkedRefs(c.LinkedRefs)
	if err != nil {
		return AdvisorContact{}, err
	}
	out := c
	out.LinkedRefs = links
	return out, nil
}

func decodeOptionalNonblankString(field string, ptr *string) (string, error) {
	if ptr == nil {
		return "", nil
	}
	if strings.TrimSpace(*ptr) == "" {
		return "", contractjson.At(field, fmt.Errorf("%s must be nonblank when supplied", field))
	}
	return *ptr, nil
}

func decodeOptionalRevision(field string, ptr *Revision) (Revision, error) {
	if ptr == nil {
		return "", nil
	}
	if strings.TrimSpace(ptr.String()) == "" {
		return "", contractjson.At(field, fmt.Errorf("%s must be nonblank when supplied", field))
	}
	return *ptr, nil
}

// SaveDocumentRefRequest creates (expectedRevision omitted) or replaces
// (expectedRevision set to the current C0 revision) a versioned DocumentRef.
type SaveDocumentRefRequest struct {
	Payload          DocumentRef `json:"payload"`
	EffectiveAt      string      `json:"effectiveAt"`
	ExpectedRevision Revision    `json:"expectedRevision,omitempty"`
	ActorEntityID    string      `json:"actorEntityId,omitempty"`
	SourceDocID      string      `json:"sourceDocId,omitempty"`
	ProposalID       string      `json:"proposalId,omitempty"`
}

func (r *SaveDocumentRefRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          DocumentRef `json:"payload"`
		EffectiveAt      string      `json:"effectiveAt"`
		ExpectedRevision *Revision   `json:"expectedRevision,omitempty"`
		ActorEntityID    *string     `json:"actorEntityId,omitempty"`
		SourceDocID      *string     `json:"sourceDocId,omitempty"`
		ProposalID       *string     `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	expectedRev, err := decodeOptionalRevision("expectedRevision", wire.ExpectedRevision)
	if err != nil {
		return err
	}
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOptionalNonblankString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = SaveDocumentRefRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks SaveDocumentRefRequest fields without mutating r.
func (r SaveDocumentRefRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveDocumentRefRequest) Canonical() (SaveDocumentRefRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveDocumentRefRequest{}, contractjson.At("payload", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return SaveDocumentRefRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveDocumentRefRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateOptionalProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SaveDocumentRefRequest{}, err
	}
	if err := validateOptionalProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SaveDocumentRefRequest{}, err
	}
	if err := validateOptionalProvenanceID("proposalId", r.ProposalID); err != nil {
		return SaveDocumentRefRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetDocumentRefRequest fetches a single active DocumentRef envelope by ID.
type GetDocumentRefRequest struct {
	ID string `json:"id"`
}

func (r *GetDocumentRefRequest) UnmarshalJSON(raw []byte) error {
	type wire GetDocumentRefRequest
	return contractjson.Object(raw, (*wire)(r))
}

func (r GetDocumentRefRequest) Validate() error {
	if err := ValidateDocumentID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	return nil
}

// ListDocumentRefsRequest lists active DocumentRef envelopes filtered
// conjunctively by optional exact canonical C1 AssetRef link and optional
// 4-digit taxYear.
type ListDocumentRefsRequest struct {
	LinkedRef AssetRef `json:"linkedRef,omitempty"`
	TaxYear   int      `json:"taxYear,omitempty"`
}

func (r *ListDocumentRefsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		LinkedRef *AssetRef `json:"linkedRef,omitempty"`
		TaxYear   *int      `json:"taxYear,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var linkedRef AssetRef
	if wire.LinkedRef != nil {
		linkedRef = *wire.LinkedRef
	}
	taxYear := 0
	if wire.TaxYear != nil {
		if err := validateTaxYearValue(*wire.TaxYear); err != nil {
			return contractjson.At("taxYear", err)
		}
		taxYear = *wire.TaxYear
	}
	*r = ListDocumentRefsRequest{
		LinkedRef: linkedRef,
		TaxYear:   taxYear,
	}
	return nil
}

func (r ListDocumentRefsRequest) Validate() error {
	if r.LinkedRef != "" {
		if _, err := ParseAssetRef(string(r.LinkedRef)); err != nil {
			return contractjson.At("linkedRef", err)
		}
	}
	if r.TaxYear != 0 {
		if err := validateTaxYearValue(r.TaxYear); err != nil {
			return contractjson.At("taxYear", err)
		}
	}
	return nil
}

// ArchiveDocumentRefRequest tombstones an active DocumentRef using C0
// optimistic concurrency and optional provenance metadata.
type ArchiveDocumentRefRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

func (r *ArchiveDocumentRefRequest) UnmarshalJSON(raw []byte) error {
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
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOptionalNonblankString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = ArchiveDocumentRefRequest{
		ID:               wire.ID,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

func (r ArchiveDocumentRefRequest) Validate() error {
	if err := ValidateDocumentID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", err)
	}
	if err := validateOptionalProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateOptionalProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateOptionalProvenanceID("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}

// SaveAdvisorContactRequest creates (expectedRevision omitted) or replaces
// (expectedRevision set to the current C0 revision) a versioned AdvisorContact.
type SaveAdvisorContactRequest struct {
	Payload          AdvisorContact `json:"payload"`
	EffectiveAt      string         `json:"effectiveAt"`
	ExpectedRevision Revision       `json:"expectedRevision,omitempty"`
	ActorEntityID    string         `json:"actorEntityId,omitempty"`
	SourceDocID      string         `json:"sourceDocId,omitempty"`
	ProposalID       string         `json:"proposalId,omitempty"`
}

func (r *SaveAdvisorContactRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          AdvisorContact `json:"payload"`
		EffectiveAt      string         `json:"effectiveAt"`
		ExpectedRevision *Revision      `json:"expectedRevision,omitempty"`
		ActorEntityID    *string        `json:"actorEntityId,omitempty"`
		SourceDocID      *string        `json:"sourceDocId,omitempty"`
		ProposalID       *string        `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	expectedRev, err := decodeOptionalRevision("expectedRevision", wire.ExpectedRevision)
	if err != nil {
		return err
	}
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOptionalNonblankString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = SaveAdvisorContactRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks SaveAdvisorContactRequest fields without mutating r.
func (r SaveAdvisorContactRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveAdvisorContactRequest) Canonical() (SaveAdvisorContactRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveAdvisorContactRequest{}, contractjson.At("payload", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return SaveAdvisorContactRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveAdvisorContactRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateOptionalProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SaveAdvisorContactRequest{}, err
	}
	if err := validateOptionalProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SaveAdvisorContactRequest{}, err
	}
	if err := validateOptionalProvenanceID("proposalId", r.ProposalID); err != nil {
		return SaveAdvisorContactRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetAdvisorContactRequest fetches a single active AdvisorContact envelope by ID.
type GetAdvisorContactRequest struct {
	ID string `json:"id"`
}

func (r *GetAdvisorContactRequest) UnmarshalJSON(raw []byte) error {
	type wire GetAdvisorContactRequest
	return contractjson.Object(raw, (*wire)(r))
}

func (r GetAdvisorContactRequest) Validate() error {
	if err := ValidateDocumentID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	return nil
}

// ListAdvisorContactsRequest lists active AdvisorContact envelopes filtered
// conjunctively by optional role and canonical C1 AssetRef link.
type ListAdvisorContactsRequest struct {
	Role      AdvisorRole `json:"role,omitempty"`
	LinkedRef AssetRef    `json:"linkedRef,omitempty"`
}

func (r *ListAdvisorContactsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Role      *AdvisorRole `json:"role,omitempty"`
		LinkedRef *AssetRef    `json:"linkedRef,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var role AdvisorRole
	if wire.Role != nil {
		if strings.TrimSpace(string(*wire.Role)) == "" {
			return contractjson.At("role", errors.New("role must be nonblank when supplied"))
		}
		role = *wire.Role
	}
	var linkedRef AssetRef
	if wire.LinkedRef != nil {
		linkedRef = *wire.LinkedRef
	}
	*r = ListAdvisorContactsRequest{
		Role:      role,
		LinkedRef: linkedRef,
	}
	return nil
}

func (r ListAdvisorContactsRequest) Validate() error {
	if r.Role != "" && !r.Role.IsValid() {
		return contractjson.At("role", errors.New("role must be cpa, estate_attorney, insurance, advisor, or hr"))
	}
	if r.LinkedRef != "" {
		if _, err := ParseAssetRef(string(r.LinkedRef)); err != nil {
			return contractjson.At("linkedRef", err)
		}
	}
	return nil
}

// ArchiveAdvisorContactRequest tombstones an active AdvisorContact using C0
// optimistic concurrency and optional provenance metadata.
type ArchiveAdvisorContactRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

func (r *ArchiveAdvisorContactRequest) UnmarshalJSON(raw []byte) error {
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
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOptionalNonblankString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = ArchiveAdvisorContactRequest{
		ID:               wire.ID,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

func (r ArchiveAdvisorContactRequest) Validate() error {
	if err := ValidateDocumentID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", err)
	}
	if err := validateOptionalProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateOptionalProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateOptionalProvenanceID("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}

const (
	// MinCheckDocumentRequirements is the minimum number of checklist requirements.
	MinCheckDocumentRequirements = 1
	// MaxCheckDocumentRequirements is the maximum number of checklist requirements.
	MaxCheckDocumentRequirements = 100
)

// CheckDocumentStatus reports the deterministic freshness evaluation of one
// checklist requirement.
type CheckDocumentStatus string

const (
	CheckDocumentStatusCurrent       CheckDocumentStatus = "current"
	CheckDocumentStatusUnverified    CheckDocumentStatus = "unverified"
	CheckDocumentStatusExpired       CheckDocumentStatus = "expired"
	CheckDocumentStatusMissing       CheckDocumentStatus = "missing"
	CheckDocumentStatusUnknownTarget CheckDocumentStatus = "unknown_target"
)

// IsValid reports whether s is a supported CheckDocumentStatus.
func (s CheckDocumentStatus) IsValid() bool {
	switch s {
	case CheckDocumentStatusCurrent,
		CheckDocumentStatusUnverified,
		CheckDocumentStatusExpired,
		CheckDocumentStatusMissing,
		CheckDocumentStatusUnknownTarget:
		return true
	default:
		return false
	}
}

// String returns the canonical CheckDocumentStatus wire value.
func (s CheckDocumentStatus) String() string { return string(s) }

// CheckDocumentRequirement names one expected core document for a scoped
// household subject.
type CheckDocumentRequirement struct {
	Kind      DocumentKind `json:"kind"`
	LinkedRef AssetRef     `json:"linkedRef"`
	POAType   POAType      `json:"poaType,omitempty"`
	TaxYear   int          `json:"taxYear,omitempty"`
}

func (req *CheckDocumentRequirement) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Kind      DocumentKind `json:"kind"`
		LinkedRef AssetRef     `json:"linkedRef"`
		POAType   *POAType     `json:"poaType,omitempty"`
		TaxYear   *int         `json:"taxYear,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var poaType POAType
	if wire.POAType != nil {
		if wire.Kind != DocumentKindPOA {
			return contractjson.At("poaType", errors.New("poaType is only allowed for poa requirements"))
		}
		if strings.TrimSpace(string(*wire.POAType)) == "" {
			return contractjson.At("poaType", errors.New("poaType must be financial or medical"))
		}
		poaType = *wire.POAType
	}
	taxYear := 0
	if wire.TaxYear != nil {
		if wire.Kind != DocumentKind1040 {
			return contractjson.At("taxYear", errors.New("taxYear is only allowed for 1040 requirements"))
		}
		if err := validateTaxYearValue(*wire.TaxYear); err != nil {
			return contractjson.At("taxYear", err)
		}
		taxYear = *wire.TaxYear
	}
	*req = CheckDocumentRequirement{
		Kind:      wire.Kind,
		LinkedRef: wire.LinkedRef,
		POAType:   poaType,
		TaxYear:   taxYear,
	}
	return nil
}

// Validate checks that req targets one of the six core document kinds with a
// canonical AssetRef and kind-specific poaType/taxYear rules.
func (req CheckDocumentRequirement) Validate() error {
	if !req.Kind.IsCoreCheckKind() {
		return contractjson.At("kind", errors.New("kind must be one of the core check kinds: trust, will, poa, deed, policy_dec, or 1040"))
	}
	if _, err := ParseAssetRef(string(req.LinkedRef)); err != nil {
		return contractjson.At("linkedRef", err)
	}
	if req.Kind == DocumentKindPOA {
		if !req.POAType.IsValid() {
			return contractjson.At("poaType", errors.New("poaType must be financial or medical for poa requirements"))
		}
	} else if req.POAType != "" {
		return contractjson.At("poaType", errors.New("poaType is only allowed for poa requirements"))
	}
	if req.Kind == DocumentKind1040 {
		if req.TaxYear == 0 {
			return contractjson.At("taxYear", errors.New("taxYear is required for 1040 requirements"))
		}
		if err := validateTaxYearValue(req.TaxYear); err != nil {
			return contractjson.At("taxYear", err)
		}
	} else if req.TaxYear != 0 {
		return contractjson.At("taxYear", errors.New("taxYear is only allowed for 1040 requirements"))
	}
	return nil
}

// CheckDocumentsRequest evaluates a household's dated core-document checklist.
type CheckDocumentsRequest struct {
	AsOf         string                     `json:"asOf"`
	Requirements []CheckDocumentRequirement `json:"requirements"`
}

func (r *CheckDocumentsRequest) UnmarshalJSON(raw []byte) error {
	type wire CheckDocumentsRequest
	return contractjson.Object(raw, (*wire)(r))
}

// Validate checks asOf, requirement count (1..100), core-kind rules, and
// uniqueness across all supplied expectations.
func (r CheckDocumentsRequest) Validate() error {
	if err := validateDocumentCivilDate(r.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if len(r.Requirements) < MinCheckDocumentRequirements {
		return contractjson.At("requirements", errors.New("requirements must contain at least 1 expectation"))
	}
	if len(r.Requirements) > MaxCheckDocumentRequirements {
		return contractjson.At("requirements", fmt.Errorf("requirements exceeds maximum of %d expectations", MaxCheckDocumentRequirements))
	}
	seen := make(map[CheckDocumentRequirement]struct{}, len(r.Requirements))
	for i, req := range r.Requirements {
		idx := strconv.Itoa(i)
		if err := req.Validate(); err != nil {
			return contractjson.At("requirements", contractjson.At(idx, err))
		}
		canonicalRef, err := ParseAssetRef(string(req.LinkedRef))
		if err != nil {
			return contractjson.At("requirements", contractjson.At(idx, contractjson.At("linkedRef", err)))
		}
		key := CheckDocumentRequirement{
			Kind:      req.Kind,
			LinkedRef: canonicalRef,
			POAType:   req.POAType,
			TaxYear:   req.TaxYear,
		}
		if _, dup := seen[key]; dup {
			return contractjson.At("requirements", contractjson.At(idx, errors.New("duplicate document requirement")))
		}
		seen[key] = struct{}{}
	}
	return nil
}

// CheckDocumentRow reports the freshness result for one checklist requirement.
// Local URIs and advisor contact details are intentionally omitted.
type CheckDocumentRow struct {
	Requirement CheckDocumentRequirement `json:"requirement"`
	Status      CheckDocumentStatus      `json:"status"`
	DocumentIDs []string                 `json:"documentIds"`
}

func (row *CheckDocumentRow) UnmarshalJSON(raw []byte) error {
	type wire CheckDocumentRow
	return contractjson.Object(raw, (*wire)(row))
}

func (row CheckDocumentRow) Validate() error {
	if err := row.Requirement.Validate(); err != nil {
		return contractjson.At("requirement", err)
	}
	if !row.Status.IsValid() {
		return contractjson.At("status", errors.New("status must be current, unverified, expired, missing, or unknown_target"))
	}
	for i, id := range row.DocumentIDs {
		if err := ValidateDocumentID(id); err != nil {
			return contractjson.At("documentIds", contractjson.At(strconv.Itoa(i), err))
		}
	}
	if (row.Status == CheckDocumentStatusMissing || row.Status == CheckDocumentStatusUnknownTarget) && len(row.DocumentIDs) > 0 {
		return contractjson.At("documentIds", fmt.Errorf("documentIds must be empty when status is %s", row.Status))
	}
	return nil
}

// CheckDocumentsResult is the deterministic output of CheckDocuments.
type CheckDocumentsResult struct {
	AsOf     string             `json:"asOf"`
	Complete bool               `json:"complete"`
	Checks   []CheckDocumentRow `json:"checks"`
}

func (res *CheckDocumentsResult) UnmarshalJSON(raw []byte) error {
	type wire CheckDocumentsResult
	return contractjson.Object(raw, (*wire)(res))
}

func (res CheckDocumentsResult) Validate() error {
	if err := validateDocumentCivilDate(res.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	for i, row := range res.Checks {
		if err := row.Validate(); err != nil {
			return contractjson.At("checks", contractjson.At(strconv.Itoa(i), err))
		}
	}
	return nil
}
