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
	// OtherAssetSchemaVersion is the current VersionedEnvelope schemaVersion for OtherAsset payloads.
	OtherAssetSchemaVersion = 1

	otherAssetCollection         = "otherasset"
	otherAssetCurrentCollection  = "v1/otherasset"
	otherAssetRevisionCollection = "v1/otherassetrev"

	// OtherAssetMaxAmountCents is the inclusive upper bound ($1,000,000,000.00)
	// for exact-cent USD valuation and cost-basis fields on OtherAsset.
	OtherAssetMaxAmountCents int64 = 100_000_000_000

	otherAssetMaxNameBytes        = 160
	otherAssetMaxCustodyNoteBytes = 2048
	otherAssetMaxDocumentRefIDs   = 100
	otherAssetMaxExternalIDRunes  = 128
	otherAssetMinCivilYear        = 1900
	otherAssetMaxCivilYear        = 2199
)

// OtherAssetKind identifies the supported classification of an alternative,
// private, or tangible household asset tracked outside brokerage and real estate.
type OtherAssetKind string

const (
	OtherAssetPrivateBusiness OtherAssetKind = "private_business"
	OtherAssetVehicle         OtherAssetKind = "vehicle"
	OtherAssetBoat            OtherAssetKind = "boat"
	OtherAssetCollectible     OtherAssetKind = "collectible"
	OtherAssetCryptoCustody   OtherAssetKind = "crypto_custody"
	OtherAssetNote            OtherAssetKind = "note"
)

// IsValid reports whether k is one of the six supported OtherAssetKind values.
func (k OtherAssetKind) IsValid() bool {
	switch k {
	case OtherAssetPrivateBusiness,
		OtherAssetVehicle,
		OtherAssetBoat,
		OtherAssetCollectible,
		OtherAssetCryptoCustody,
		OtherAssetNote:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for k.
func (k OtherAssetKind) String() string { return string(k) }

// OtherAsset is the v1 domain payload for a household alternative, private, or
// tangible asset persisted inside a C0 VersionedEnvelope.
//
// ValuationUSD and ValuedAsOf must be supplied together or omitted together:
// an explicit $0.00 ValuationUSD is observable as a known zero, whereas omitted
// fields represent an unvalued asset tracked for continuity and ownership.
type OtherAsset struct {
	ID             string         `json:"id"`
	Kind           OtherAssetKind `json:"kind"`
	Name           string         `json:"name"`
	ValuationUSD   *USD           `json:"valuationUsd,omitempty"`
	ValuedAsOf     string         `json:"valuedAsOf,omitempty"`
	CostBasisUSD   *USD           `json:"costBasisUsd,omitempty"`
	CustodyNote    string         `json:"custodyNote,omitempty"`
	DocumentRefIDs []string       `json:"documentRefIds,omitempty"`
}

// UnmarshalJSON strictly decodes an OtherAsset JSON object, rejecting unknown
// fields (such as privateKey, seedPhrase, mnemonic, wif, or attachments),
// duplicate keys, null values, and explicit empty valuedAsOf strings with
// RFC 6901 JSON Pointer errors.
func (a *OtherAsset) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID             string         `json:"id"`
		Kind           OtherAssetKind `json:"kind"`
		Name           string         `json:"name"`
		ValuationUSD   *USD           `json:"valuationUsd,omitempty"`
		ValuedAsOf     *string        `json:"valuedAsOf,omitempty"`
		CostBasisUSD   *USD           `json:"costBasisUsd,omitempty"`
		CustodyNote    string         `json:"custodyNote,omitempty"`
		DocumentRefIDs []string       `json:"documentRefIds,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	valuedAsOf := ""
	if wire.ValuedAsOf != nil {
		if strings.TrimSpace(*wire.ValuedAsOf) == "" {
			return contractjson.At("valuedAsOf", errors.New("valuedAsOf must be a valid YYYY-MM-DD date when supplied"))
		}
		valuedAsOf = *wire.ValuedAsOf
	}
	*a = OtherAsset{
		ID:             wire.ID,
		Kind:           wire.Kind,
		Name:           wire.Name,
		ValuationUSD:   wire.ValuationUSD,
		ValuedAsOf:     valuedAsOf,
		CostBasisUSD:   wire.CostBasisUSD,
		CustodyNote:    wire.CustodyNote,
		DocumentRefIDs: wire.DocumentRefIDs,
	}
	return nil
}

// Ref returns the canonical C1 other:<encoded-id> AssetRef for a.
func (a OtherAsset) Ref() (AssetRef, error) {
	if err := ValidateOtherAssetID(a.ID); err != nil {
		return "", err
	}
	return FormatAssetRef(AssetRefOther, a.ID)
}

// Validate checks all OtherAsset domain invariants and secret-rejection rules
// without mutating a.
func (a OtherAsset) Validate() error {
	_, err := a.Canonical()
	return err
}

// Canonical validates a and returns a cloned copy with trimmed name, cloned
// optional USD pointers, and documentRefIds sorted in ascending byte order.
func (a OtherAsset) Canonical() (OtherAsset, error) {
	if err := ValidateOtherAssetID(a.ID); err != nil {
		return OtherAsset{}, contractjson.At("id", err)
	}
	if !a.Kind.IsValid() {
		return OtherAsset{}, contractjson.At("kind", errors.New("kind must be private_business, vehicle, boat, collectible, crypto_custody, or note"))
	}
	name, err := normalizeOtherAssetName(a.Name)
	if err != nil {
		return OtherAsset{}, contractjson.At("name", err)
	}
	if err := ValidateNoSecretMaterial("name", name); err != nil {
		return OtherAsset{}, err
	}

	var valuationCopy *USD
	valuedAsOf := a.ValuedAsOf
	switch {
	case a.ValuationUSD != nil && valuedAsOf == "":
		return OtherAsset{}, contractjson.At("valuedAsOf", errors.New("valuedAsOf is required when valuationUsd is supplied"))
	case a.ValuationUSD == nil && valuedAsOf != "":
		return OtherAsset{}, contractjson.At("valuationUsd", errors.New("valuationUsd is required when valuedAsOf is supplied"))
	case a.ValuationUSD != nil && valuedAsOf != "":
		cents := a.ValuationUSD.Cents()
		if cents < 0 || cents > OtherAssetMaxAmountCents {
			return OtherAsset{}, contractjson.At("valuationUsd", errors.New("valuationUsd must be between $0.00 and $1,000,000,000.00"))
		}
		if err := validateOtherAssetValuedAsOf(valuedAsOf); err != nil {
			return OtherAsset{}, contractjson.At("valuedAsOf", err)
		}
		valuationCopy = cloneOtherAssetUSD(a.ValuationUSD)
	}

	var costBasisCopy *USD
	if a.CostBasisUSD != nil {
		cents := a.CostBasisUSD.Cents()
		if cents < 0 || cents > OtherAssetMaxAmountCents {
			return OtherAsset{}, contractjson.At("costBasisUsd", errors.New("costBasisUsd must be between $0.00 and $1,000,000,000.00"))
		}
		costBasisCopy = cloneOtherAssetUSD(a.CostBasisUSD)
	}

	if err := validateOtherAssetCustodyNote(a.CustodyNote); err != nil {
		return OtherAsset{}, err
	}

	docRefIDs, err := canonicalizeOtherAssetDocumentRefIDs(a.DocumentRefIDs)
	if err != nil {
		return OtherAsset{}, err
	}

	return OtherAsset{
		ID:             a.ID,
		Kind:           a.Kind,
		Name:           name,
		ValuationUSD:   valuationCopy,
		ValuedAsOf:     valuedAsOf,
		CostBasisUSD:   costBasisCopy,
		CustodyNote:    a.CustodyNote,
		DocumentRefIDs: docRefIDs,
	}, nil
}

// ValidateOtherAssetID checks that id matches ^[a-z0-9][a-z0-9._-]{0,63}$.
func ValidateOtherAssetID(id string) error {
	if !equitySlugRe.MatchString(id) {
		return contractjson.Invalid(errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	return nil
}

// SaveOtherAssetRequest creates (expectedRevision omitted) or replaces
// (expectedRevision set to the observed C0 revision) a versioned OtherAsset.
type SaveOtherAssetRequest struct {
	Payload          OtherAsset `json:"payload"`
	EffectiveAt      string     `json:"effectiveAt"`
	ExpectedRevision Revision   `json:"expectedRevision,omitempty"`
	ActorEntityID    string     `json:"actorEntityId,omitempty"`
	SourceDocID      string     `json:"sourceDocId,omitempty"`
	ProposalID       string     `json:"proposalId,omitempty"`
}

func (r *SaveOtherAssetRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          OtherAsset `json:"payload"`
		EffectiveAt      string     `json:"effectiveAt"`
		ExpectedRevision *Revision  `json:"expectedRevision,omitempty"`
		ActorEntityID    *string    `json:"actorEntityId,omitempty"`
		SourceDocID      *string    `json:"sourceDocId,omitempty"`
		ProposalID       *string    `json:"proposalId,omitempty"`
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
	*r = SaveOtherAssetRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks SaveOtherAssetRequest fields without mutating r.
func (r SaveOtherAssetRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveOtherAssetRequest) Canonical() (SaveOtherAssetRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveOtherAssetRequest{}, contractjson.At("payload", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return SaveOtherAssetRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveOtherAssetRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SaveOtherAssetRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SaveOtherAssetRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return SaveOtherAssetRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// ListOtherAssetsRequest lists active OtherAsset envelopes, optionally filtered
// by one exact OtherAssetKind.
type ListOtherAssetsRequest struct {
	Kind OtherAssetKind `json:"kind,omitempty"`
}

func (r *ListOtherAssetsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Kind *OtherAssetKind `json:"kind,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var kind OtherAssetKind
	if wire.Kind != nil {
		if strings.TrimSpace(string(*wire.Kind)) == "" {
			return contractjson.At("kind", errors.New("kind must be private_business, vehicle, boat, collectible, crypto_custody, or note when supplied"))
		}
		kind = *wire.Kind
	}
	*r = ListOtherAssetsRequest{Kind: kind}
	return nil
}

// Validate checks the optional kind filter on ListOtherAssetsRequest.
func (r ListOtherAssetsRequest) Validate() error {
	if r.Kind != "" && !r.Kind.IsValid() {
		return contractjson.At("kind", errors.New("kind must be private_business, vehicle, boat, collectible, crypto_custody, or note"))
	}
	return nil
}

// ArchiveOtherAssetRequest tombstones an active OtherAsset using C0 optimistic
// concurrency and optional provenance metadata.
type ArchiveOtherAssetRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

func (r *ArchiveOtherAssetRequest) UnmarshalJSON(raw []byte) error {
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
	*r = ArchiveOtherAssetRequest{
		ID:               wire.ID,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks ArchiveOtherAssetRequest fields without mutating r.
func (r ArchiveOtherAssetRequest) Validate() error {
	if err := ValidateOtherAssetID(r.ID); err != nil {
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

func normalizeOtherAssetName(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errors.New("name must be valid UTF-8")
	}
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", errors.New("name must not contain control characters")
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", errors.New("name must be nonblank")
	}
	if len(trimmed) > otherAssetMaxNameBytes {
		return "", fmt.Errorf("name must be at most %d UTF-8 bytes", otherAssetMaxNameBytes)
	}
	return trimmed, nil
}

func validateOtherAssetCustodyNote(note string) error {
	if note == "" {
		return nil
	}
	if !utf8.ValidString(note) {
		return contractjson.At("custodyNote", errors.New("custodyNote must be valid UTF-8"))
	}
	if len(note) > otherAssetMaxCustodyNoteBytes {
		return contractjson.At("custodyNote", fmt.Errorf("custodyNote must be at most %d UTF-8 bytes", otherAssetMaxCustodyNoteBytes))
	}
	for _, r := range note {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return contractjson.At("custodyNote", errors.New("custodyNote must not contain control characters other than newline and tab"))
		}
	}
	return ValidateNoSecretMaterial("custodyNote", note)
}

func validateOtherAssetValuedAsOf(date string) error {
	t, err := parseStrictISODate(date)
	if err != nil {
		return err
	}
	if t.Year() < otherAssetMinCivilYear || t.Year() > otherAssetMaxCivilYear {
		return fmt.Errorf("valuedAsOf year must be between %d and %d", otherAssetMinCivilYear, otherAssetMaxCivilYear)
	}
	return nil
}

func validateOtherAssetEffectiveAt(date string) error {
	if err := storage.ValidateEffectiveAt(date); err != nil {
		return contractjson.Invalid(err)
	}
	return nil
}

func validateOtherAssetDocumentRefID(id string) error {
	if id == "" {
		return errors.New("documentRefId must be nonempty")
	}
	if !utf8.ValidString(id) {
		return errors.New("documentRefId must be valid UTF-8")
	}
	if strings.TrimSpace(id) != id {
		return errors.New("documentRefId must not have surrounding whitespace")
	}
	if strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return errors.New("documentRefId must not contain control characters")
	}
	if utf8.RuneCountInString(id) > otherAssetMaxExternalIDRunes {
		return fmt.Errorf("documentRefId must be at most %d characters", otherAssetMaxExternalIDRunes)
	}
	return nil
}

func canonicalizeOtherAssetDocumentRefIDs(ids []string) ([]string, error) {
	if len(ids) > otherAssetMaxDocumentRefIDs {
		return nil, contractjson.At("documentRefIds", fmt.Errorf("documentRefIds exceeds maximum of %d entries", otherAssetMaxDocumentRefIDs))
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

func decodeOtherAssetOptionalString(field string, ptr *string) (string, error) {
	if ptr == nil {
		return "", nil
	}
	if strings.TrimSpace(*ptr) == "" {
		return "", contractjson.At(field, fmt.Errorf("%s must be nonblank when supplied", field))
	}
	return *ptr, nil
}

func decodeOtherAssetOptionalRevision(field string, ptr *Revision) (Revision, error) {
	if ptr == nil {
		return "", nil
	}
	if strings.TrimSpace(ptr.String()) == "" {
		return "", contractjson.At(field, fmt.Errorf("%s must be nonblank when supplied", field))
	}
	return *ptr, nil
}

func validateOtherAssetProvenanceID(field, value string) error {
	if value == "" {
		return nil
	}
	if !utf8.ValidString(value) {
		return contractjson.At(field, fmt.Errorf("%s must be valid UTF-8", field))
	}
	if strings.TrimSpace(value) != value {
		return contractjson.At(field, fmt.Errorf("%s must not have surrounding whitespace", field))
	}
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return contractjson.At(field, fmt.Errorf("%s must not contain control characters", field))
	}
	if utf8.RuneCountInString(value) > otherAssetMaxExternalIDRunes {
		return contractjson.At(field, fmt.Errorf("%s must be at most %d characters", field, otherAssetMaxExternalIDRunes))
	}
	return nil
}

func cloneOtherAssetUSD(p *USD) *USD {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}
