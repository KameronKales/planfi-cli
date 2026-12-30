package planning

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// VerifyEvidenceAction classifies a human verification decision on an EvidenceRef.
type VerifyEvidenceAction string

const (
	VerifyEvidenceActionVerify VerifyEvidenceAction = "verify"
	VerifyEvidenceActionReject VerifyEvidenceAction = "reject"
)

// IsValid reports whether a is verify or reject.
func (a VerifyEvidenceAction) IsValid() bool {
	return a == VerifyEvidenceActionVerify || a == VerifyEvidenceActionReject
}

// String returns the canonical wire value for a.
func (a VerifyEvidenceAction) String() string { return string(a) }

// EvidenceLocator pinpoints where a fact appeared inside a referenced source
// document (page range, section heading, tax/form line or box, anchor label,
// and/or character span).
type EvidenceLocator struct {
	PageStart     *int   `json:"pageStart,omitempty"`
	PageEnd       *int   `json:"pageEnd,omitempty"`
	Section       string `json:"section,omitempty"`
	LineOrBox     string `json:"lineOrBox,omitempty"`
	AnchorLabel   string `json:"anchorLabel,omitempty"`
	CharacterSpan string `json:"characterSpan,omitempty"`
}

// UnmarshalJSON strictly decodes EvidenceLocator.
func (l *EvidenceLocator) UnmarshalJSON(raw []byte) error {
	var wire struct {
		PageStart     *int    `json:"pageStart,omitempty"`
		PageEnd       *int    `json:"pageEnd,omitempty"`
		Section       *string `json:"section,omitempty"`
		LineOrBox     *string `json:"lineOrBox,omitempty"`
		AnchorLabel   *string `json:"anchorLabel,omitempty"`
		CharacterSpan *string `json:"characterSpan,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	section, err := decodeOptionalNonblankString("section", wire.Section)
	if err != nil {
		return err
	}
	lineOrBox, err := decodeOptionalNonblankString("lineOrBox", wire.LineOrBox)
	if err != nil {
		return err
	}
	anchorLabel, err := decodeOptionalNonblankString("anchorLabel", wire.AnchorLabel)
	if err != nil {
		return err
	}
	charSpan, err := decodeOptionalNonblankString("characterSpan", wire.CharacterSpan)
	if err != nil {
		return err
	}
	decoded := EvidenceLocator{
		PageStart:     wire.PageStart,
		PageEnd:       wire.PageEnd,
		Section:       section,
		LineOrBox:     lineOrBox,
		AnchorLabel:   anchorLabel,
		CharacterSpan: charSpan,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*l = canon
	return nil
}

// Validate checks EvidenceLocator invariants without mutating l.
func (l EvidenceLocator) Validate() error {
	_, err := l.Canonical()
	return err
}

// Canonical validates l and returns a deep-cloned normalized copy.
func (l EvidenceLocator) Canonical() (EvidenceLocator, error) {
	if l.PageStart != nil && *l.PageStart < 1 {
		return EvidenceLocator{}, contractjson.At("pageStart", errors.New("pageStart must be at least 1"))
	}
	if l.PageEnd != nil {
		if l.PageStart == nil {
			return EvidenceLocator{}, contractjson.At("pageEnd", errors.New("pageEnd requires pageStart"))
		}
		if *l.PageEnd < *l.PageStart {
			return EvidenceLocator{}, contractjson.At("pageEnd", errors.New("pageEnd must be greater than or equal to pageStart"))
		}
	}
	var section, lineOrBox, anchorLabel string
	var err error
	if l.Section != "" {
		section, err = normalizeBoundedSingleLine("section", l.Section, EvidenceMaxLocatorSectionBytes)
		if err != nil {
			return EvidenceLocator{}, err
		}
		if err := ValidateNoCredentialMaterial("section", section); err != nil {
			return EvidenceLocator{}, err
		}
	}
	if l.LineOrBox != "" {
		lineOrBox, err = normalizeBoundedSingleLine("lineOrBox", l.LineOrBox, EvidenceMaxLocatorLineOrBoxBytes)
		if err != nil {
			return EvidenceLocator{}, err
		}
		if err := ValidateNoCredentialMaterial("lineOrBox", lineOrBox); err != nil {
			return EvidenceLocator{}, err
		}
	}
	if l.AnchorLabel != "" {
		anchorLabel, err = normalizeBoundedSingleLine("anchorLabel", l.AnchorLabel, EvidenceMaxLocatorAnchorBytes)
		if err != nil {
			return EvidenceLocator{}, err
		}
		if err := ValidateNoCredentialMaterial("anchorLabel", anchorLabel); err != nil {
			return EvidenceLocator{}, err
		}
	}
	if l.CharacterSpan != "" {
		if !characterSpanRe.MatchString(l.CharacterSpan) {
			return EvidenceLocator{}, contractjson.At("characterSpan", errors.New("characterSpan must match ^[0-9]+:[0-9]+$"))
		}
		startStr, endStr, _ := strings.Cut(l.CharacterSpan, ":")
		startOff, errStart := strconv.ParseInt(startStr, 10, 64)
		endOff, errEnd := strconv.ParseInt(endStr, 10, 64)
		if errStart != nil || errEnd != nil || startOff < 0 || endOff < startOff {
			return EvidenceLocator{}, contractjson.At("characterSpan", errors.New("characterSpan start must be less than or equal to end"))
		}
	}
	if l.PageStart == nil && section == "" && lineOrBox == "" && anchorLabel == "" && l.CharacterSpan == "" {
		return EvidenceLocator{}, contractjson.Invalid(errors.New("locator must specify at least one of pageStart, section, lineOrBox, anchorLabel, or characterSpan"))
	}
	return EvidenceLocator{
		PageStart:     cloneIntPtr(l.PageStart),
		PageEnd:       cloneIntPtr(l.PageEnd),
		Section:       section,
		LineOrBox:     lineOrBox,
		AnchorLabel:   anchorLabel,
		CharacterSpan: l.CharacterSpan,
	}, nil
}

// EvidenceRelatedRevision links an EvidenceRef to a specific C0 revision of a
// related household record.
type EvidenceRelatedRevision struct {
	TargetRef AuditLogTargetRef `json:"targetRef"`
	Revision  Revision          `json:"revision"`
}

// UnmarshalJSON strictly decodes EvidenceRelatedRevision.
func (r *EvidenceRelatedRevision) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef AuditLogTargetRef `json:"targetRef"`
		Revision  Revision          `json:"revision"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	decoded := EvidenceRelatedRevision{
		TargetRef: wire.TargetRef,
		Revision:  wire.Revision,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks EvidenceRelatedRevision invariants without mutating r.
func (r EvidenceRelatedRevision) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a deep-cloned copy.
func (r EvidenceRelatedRevision) Canonical() (EvidenceRelatedRevision, error) {
	if err := r.TargetRef.Validate(); err != nil {
		return EvidenceRelatedRevision{}, contractjson.At("targetRef", err)
	}
	if err := ValidateNoCredentialMaterial("domain", r.TargetRef.Domain); err != nil {
		return EvidenceRelatedRevision{}, contractjson.At("targetRef", err)
	}
	for i, part := range r.TargetRef.KeyParts {
		if err := ValidateNoCredentialMaterial("", part); err != nil {
			return EvidenceRelatedRevision{}, contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At(strconv.Itoa(i), err)))
		}
	}
	if _, err := storage.ParseCanonicalRevision(r.Revision.String()); err != nil {
		return EvidenceRelatedRevision{}, contractjson.At("revision", contractjson.Invalid(err))
	}
	return EvidenceRelatedRevision{
		TargetRef: AuditLogTargetRef{
			Domain:   r.TargetRef.Domain,
			KeyParts: slices.Clone(r.TargetRef.KeyParts),
		},
		Revision: r.Revision,
	}, nil
}

func compareEvidenceRelatedRevision(a, b EvidenceRelatedRevision) int {
	if c := strings.Compare(a.TargetRef.Domain, b.TargetRef.Domain); c != 0 {
		return c
	}
	if c := slices.Compare(a.TargetRef.KeyParts, b.TargetRef.KeyParts); c != 0 {
		return c
	}
	ra, errA := storage.ParseCanonicalRevision(a.Revision.String())
	rb, errB := storage.ParseCanonicalRevision(b.Revision.String())
	if errA == nil && errB == nil {
		return cmp.Compare(ra, rb)
	}
	return strings.Compare(a.Revision.String(), b.Revision.String())
}

func canonicalizeEvidenceRelatedRevisions(revs []EvidenceRelatedRevision) ([]EvidenceRelatedRevision, error) {
	if len(revs) == 0 {
		return nil, nil
	}
	if len(revs) > EvidenceMaxRelatedRevisions {
		return nil, contractjson.At("relatedRevisions", fmt.Errorf("relatedRevisions exceeds maximum of %d entries", EvidenceMaxRelatedRevisions))
	}
	out := make([]EvidenceRelatedRevision, 0, len(revs))
	for i, rev := range revs {
		canon, err := rev.Canonical()
		if err != nil {
			return nil, contractjson.At("relatedRevisions", contractjson.At(strconv.Itoa(i), err))
		}
		out = append(out, canon)
	}
	slices.SortFunc(out, compareEvidenceRelatedRevision)
	for i := 1; i < len(out); i++ {
		if compareEvidenceRelatedRevision(out[i-1], out[i]) == 0 {
			return nil, contractjson.At("relatedRevisions", errors.New("relatedRevisions must not contain duplicate entries"))
		}
	}
	return slices.Clip(out), nil
}

// EvidenceRef is the v1 C0 field-level financial evidence payload persisted
// inside VersionedEnvelope[EvidenceRef] under v1/evidenceref and v1/evidencerefrev.
type EvidenceRef struct {
	ID                     string                     `json:"id"`
	TargetRef              EvidenceTargetRef          `json:"targetRef"`
	FieldPath              string                     `json:"fieldPath"`
	Value                  EvidenceValue              `json:"value"`
	CanonicalValue         string                     `json:"canonicalValue"`
	DocumentRefID          string                     `json:"documentRefId,omitempty"`
	DocumentSHA256         string                     `json:"documentSha256,omitempty"`
	DataSourceID           string                     `json:"dataSourceId,omitempty"`
	DataSourceDomain       DataSourceDomain           `json:"dataSourceDomain,omitempty"`
	SourceRecordID         string                     `json:"sourceRecordId,omitempty"`
	Locator                *EvidenceLocator           `json:"locator,omitempty"`
	EffectiveDate          string                     `json:"effectiveDate"`
	ObservedAt             string                     `json:"observedAt"`
	ExtractionMethod       EvidenceExtractionMethod   `json:"extractionMethod"`
	QualityState           EvidenceQualityState       `json:"qualityState"`
	VerificationStatus     EvidenceVerificationStatus `json:"verificationStatus"`
	AuthorityRank          *int                       `json:"authorityRank,omitempty"`
	ModelConfidenceBps     *int                       `json:"modelConfidenceBps,omitempty"`
	ExtractionAgent        string                     `json:"extractionAgent,omitempty"`
	IntakeID               string                     `json:"intakeId,omitempty"`
	VerifiedAt             string                     `json:"verifiedAt,omitempty"`
	VerifiedByEntityID     string                     `json:"verifiedByEntityId,omitempty"`
	VerificationNote       string                     `json:"verificationNote,omitempty"`
	SupersededByEvidenceID string                     `json:"supersededByEvidenceId,omitempty"`
	RelatedRevisions       []EvidenceRelatedRevision  `json:"relatedRevisions,omitempty"`
	EvidenceDigest         string                     `json:"evidenceDigest"`
	Notes                  string                     `json:"notes,omitempty"`
}

// UnmarshalJSON strictly decodes EvidenceRef, rejecting unknown fields
// (including raw binary/base64 attachment fields), nulls, explicit blank
// optional strings, invalid enums/paths/refs, and credential/secret material.
func (e *EvidenceRef) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                     string                     `json:"id"`
		TargetRef              EvidenceTargetRef          `json:"targetRef"`
		FieldPath              string                     `json:"fieldPath"`
		Value                  EvidenceValue              `json:"value"`
		CanonicalValue         *string                    `json:"canonicalValue,omitempty"`
		DocumentRefID          *string                    `json:"documentRefId,omitempty"`
		DocumentSHA256         *string                    `json:"documentSha256,omitempty"`
		DataSourceID           *string                    `json:"dataSourceId,omitempty"`
		DataSourceDomain       *DataSourceDomain          `json:"dataSourceDomain,omitempty"`
		SourceRecordID         *string                    `json:"sourceRecordId,omitempty"`
		Locator                *EvidenceLocator           `json:"locator,omitempty"`
		EffectiveDate          string                     `json:"effectiveDate"`
		ObservedAt             string                     `json:"observedAt"`
		ExtractionMethod       EvidenceExtractionMethod   `json:"extractionMethod"`
		QualityState           EvidenceQualityState       `json:"qualityState"`
		VerificationStatus     EvidenceVerificationStatus `json:"verificationStatus"`
		AuthorityRank          *int                       `json:"authorityRank,omitempty"`
		ModelConfidenceBps     *int                       `json:"modelConfidenceBps,omitempty"`
		ExtractionAgent        *string                    `json:"extractionAgent,omitempty"`
		IntakeID               *string                    `json:"intakeId,omitempty"`
		VerifiedAt             *string                    `json:"verifiedAt,omitempty"`
		VerifiedByEntityID     *string                    `json:"verifiedByEntityId,omitempty"`
		VerificationNote       *string                    `json:"verificationNote,omitempty"`
		SupersededByEvidenceID *string                    `json:"supersededByEvidenceId,omitempty"`
		RelatedRevisions       json.RawMessage            `json:"relatedRevisions,omitempty"`
		EvidenceDigest         *string                    `json:"evidenceDigest,omitempty"`
		Notes                  *string                    `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	canonicalValue, err := decodeOptionalNonblankString("canonicalValue", wire.CanonicalValue)
	if err != nil {
		return err
	}
	docRefID, err := decodeOptionalNonblankString("documentRefId", wire.DocumentRefID)
	if err != nil {
		return err
	}
	docSHA256, err := decodeOptionalNonblankString("documentSha256", wire.DocumentSHA256)
	if err != nil {
		return err
	}
	dataSourceID, err := decodeOptionalNonblankString("dataSourceId", wire.DataSourceID)
	if err != nil {
		return err
	}
	var dataSourceDomain DataSourceDomain
	if wire.DataSourceDomain != nil {
		if strings.TrimSpace(string(*wire.DataSourceDomain)) == "" {
			return contractjson.At("dataSourceDomain", errors.New("dataSourceDomain must be nonblank when supplied"))
		}
		dataSourceDomain = *wire.DataSourceDomain
	}
	sourceRecordID, err := decodeOptionalNonblankString("sourceRecordId", wire.SourceRecordID)
	if err != nil {
		return err
	}
	extractionAgent, err := decodeOptionalNonblankString("extractionAgent", wire.ExtractionAgent)
	if err != nil {
		return err
	}
	intakeID, err := decodeOptionalNonblankString("intakeId", wire.IntakeID)
	if err != nil {
		return err
	}
	verifiedAt, err := decodeOptionalNonblankString("verifiedAt", wire.VerifiedAt)
	if err != nil {
		return err
	}
	verifiedByEntityID, err := decodeOptionalNonblankString("verifiedByEntityId", wire.VerifiedByEntityID)
	if err != nil {
		return err
	}
	verificationNote, err := decodeOptionalNonblankString("verificationNote", wire.VerificationNote)
	if err != nil {
		return err
	}
	supersededBy, err := decodeOptionalNonblankString("supersededByEvidenceId", wire.SupersededByEvidenceID)
	if err != nil {
		return err
	}
	relatedRevs, err := decodeStrictObjectSlice[EvidenceRelatedRevision](wire.RelatedRevisions)
	if err != nil {
		return contractjson.At("relatedRevisions", err)
	}
	evidenceDigest, err := decodeOptionalNonblankString("evidenceDigest", wire.EvidenceDigest)
	if err != nil {
		return err
	}
	notes, err := decodeOptionalNonblankString("notes", wire.Notes)
	if err != nil {
		return err
	}
	decoded := EvidenceRef{
		ID:                     wire.ID,
		TargetRef:              wire.TargetRef,
		FieldPath:              wire.FieldPath,
		Value:                  wire.Value,
		CanonicalValue:         canonicalValue,
		DocumentRefID:          docRefID,
		DocumentSHA256:         docSHA256,
		DataSourceID:           dataSourceID,
		DataSourceDomain:       dataSourceDomain,
		SourceRecordID:         sourceRecordID,
		Locator:                wire.Locator,
		EffectiveDate:          wire.EffectiveDate,
		ObservedAt:             wire.ObservedAt,
		ExtractionMethod:       wire.ExtractionMethod,
		QualityState:           wire.QualityState,
		VerificationStatus:     wire.VerificationStatus,
		AuthorityRank:          wire.AuthorityRank,
		ModelConfidenceBps:     wire.ModelConfidenceBps,
		ExtractionAgent:        extractionAgent,
		IntakeID:               intakeID,
		VerifiedAt:             verifiedAt,
		VerifiedByEntityID:     verifiedByEntityID,
		VerificationNote:       verificationNote,
		SupersededByEvidenceID: supersededBy,
		RelatedRevisions:       relatedRevs,
		EvidenceDigest:         evidenceDigest,
		Notes:                  notes,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*e = canon
	return nil
}

// Validate checks EvidenceRef/v1 pure-domain invariants without mutating e.
func (e EvidenceRef) Validate() error {
	_, err := e.Canonical()
	return err
}

// ValidateStored enforces all pure-domain EvidenceRef invariants plus the
// stored-record requirements that canonicalValue, evidenceDigest, and
// documentSha256 (when documentRefId is set) are populated and exact.
func (e EvidenceRef) ValidateStored() error {
	canon, err := e.Canonical()
	if err != nil {
		return err
	}
	if e.CanonicalValue == "" {
		return contractjson.At("canonicalValue", errors.New("canonicalValue is required on stored EvidenceRef"))
	}
	if canon.DocumentRefID != "" && canon.DocumentSHA256 == "" {
		return contractjson.At("documentSha256", errors.New("documentSha256 is required on stored document-backed EvidenceRef"))
	}
	if e.EvidenceDigest == "" {
		return contractjson.At("evidenceDigest", errors.New("evidenceDigest is required on stored EvidenceRef"))
	}
	wantDigest, err := ComputeEvidenceDigest(canon)
	if err != nil {
		return err
	}
	if e.EvidenceDigest != wantDigest {
		return contractjson.At("evidenceDigest", errors.New("evidenceDigest does not match canonical digest"))
	}
	return nil
}

// Canonical validates e and returns a deep-cloned, canonically normalized copy
// with CanonicalValue populated, RelatedRevisions sorted, and EvidenceDigest
// populated whenever DocumentRefID is empty or DocumentSHA256 is set.
func (e EvidenceRef) Canonical() (EvidenceRef, error) {
	if err := ValidateEvidenceID(e.ID); err != nil {
		return EvidenceRef{}, contractjson.At("id", err)
	}
	canonTarget, err := ParseEvidenceTargetRef(string(e.TargetRef))
	if err != nil {
		return EvidenceRef{}, contractjson.At("targetRef", err)
	}
	if err := ValidateEvidenceFieldPath(e.FieldPath); err != nil {
		return EvidenceRef{}, contractjson.At("fieldPath", err)
	}
	canonVal, err := e.Value.Canonical()
	if err != nil {
		return EvidenceRef{}, contractjson.At("value", err)
	}
	wantCanonicalValue, err := canonVal.CanonicalValue()
	if err != nil {
		return EvidenceRef{}, contractjson.At("value", err)
	}
	if e.CanonicalValue != "" && e.CanonicalValue != wantCanonicalValue {
		return EvidenceRef{}, contractjson.At("canonicalValue", fmt.Errorf("canonicalValue %q does not match value encoding %q", e.CanonicalValue, wantCanonicalValue))
	}

	if e.DocumentRefID != "" {
		if err := ValidateDocumentID(e.DocumentRefID); err != nil {
			return EvidenceRef{}, contractjson.At("documentRefId", err)
		}
		if err := ValidateNoCredentialMaterial("documentRefId", e.DocumentRefID); err != nil {
			return EvidenceRef{}, err
		}
	}
	if e.DocumentSHA256 != "" {
		if e.DocumentRefID == "" {
			return EvidenceRef{}, contractjson.At("documentSha256", errors.New("documentSha256 requires documentRefId"))
		}
		if err := ValidateDocumentSHA256(e.DocumentSHA256); err != nil {
			return EvidenceRef{}, contractjson.At("documentSha256", err)
		}
	}

	if e.DataSourceID != "" {
		if err := ValidateDataSourceID(e.DataSourceID); err != nil {
			return EvidenceRef{}, contractjson.At("dataSourceId", err)
		}
		if !e.DataSourceDomain.IsValid() {
			return EvidenceRef{}, contractjson.At("dataSourceDomain", errors.New("dataSourceDomain is required and must be a valid A1 domain when dataSourceId is set"))
		}
	} else {
		if e.DataSourceDomain != "" {
			return EvidenceRef{}, contractjson.At("dataSourceDomain", errors.New("dataSourceDomain requires dataSourceId"))
		}
		if e.SourceRecordID != "" {
			return EvidenceRef{}, contractjson.At("sourceRecordId", errors.New("sourceRecordId requires dataSourceId"))
		}
	}
	if e.SourceRecordID != "" {
		if err := validateExternalRecordID(e.SourceRecordID, EvidenceMaxSourceRecordIDBytes); err != nil {
			return EvidenceRef{}, contractjson.At("sourceRecordId", err)
		}
		if err := ValidateNoCredentialMaterial("sourceRecordId", e.SourceRecordID); err != nil {
			return EvidenceRef{}, err
		}
	}

	if !e.ExtractionMethod.IsValid() {
		return EvidenceRef{}, contractjson.At("extractionMethod", errors.New("extractionMethod must be a valid C11 extraction method"))
	}
	if e.DocumentRefID == "" && e.DataSourceID == "" &&
		e.ExtractionMethod != EvidenceMethodManualEntry &&
		e.ExtractionMethod != EvidenceMethodDerivedCalculation {
		return EvidenceRef{}, contractjson.Invalid(errors.New("evidenceRef requires documentRefId, dataSourceId, or manual_entry/derived_calculation extractionMethod"))
	}

	var canonLocator *EvidenceLocator
	if e.Locator != nil {
		loc, err := e.Locator.Canonical()
		if err != nil {
			return EvidenceRef{}, contractjson.At("locator", err)
		}
		canonLocator = &loc
	} else if e.DocumentRefID != "" && e.ExtractionMethod.RequiresLocatorWithDocument() {
		return EvidenceRef{}, contractjson.At("locator", fmt.Errorf("locator is required for document-backed %s evidence", e.ExtractionMethod))
	}

	if err := validateDocumentCivilDate(e.EffectiveDate); err != nil {
		return EvidenceRef{}, contractjson.At("effectiveDate", err)
	}
	if _, err := ValidateDocumentUTCInstant(e.ObservedAt); err != nil {
		return EvidenceRef{}, contractjson.At("observedAt", err)
	}

	if !e.QualityState.IsValid() {
		return EvidenceRef{}, contractjson.At("qualityState", errors.New("qualityState must be authoritative_observed, manual_attested, inferred, estimated, or unverified_extraction"))
	}
	if !e.VerificationStatus.IsValid() {
		return EvidenceRef{}, contractjson.At("verificationStatus", errors.New("verificationStatus must be unverified, verified, rejected, or superseded"))
	}

	if e.AuthorityRank != nil && (*e.AuthorityRank < EvidenceMinAuthorityRank || *e.AuthorityRank > EvidenceMaxAuthorityRank) {
		return EvidenceRef{}, contractjson.At("authorityRank", fmt.Errorf("authorityRank must be between %d and %d", EvidenceMinAuthorityRank, EvidenceMaxAuthorityRank))
	}
	if e.ModelConfidenceBps != nil && (*e.ModelConfidenceBps < EvidenceMinModelConfidenceBps || *e.ModelConfidenceBps > EvidenceMaxModelConfidenceBps) {
		return EvidenceRef{}, contractjson.At("modelConfidenceBps", fmt.Errorf("modelConfidenceBps must be between %d and %d", EvidenceMinModelConfidenceBps, EvidenceMaxModelConfidenceBps))
	}

	var extractionAgent string
	if e.ExtractionAgent != "" {
		extractionAgent, err = normalizeBoundedSingleLine("extractionAgent", e.ExtractionAgent, EvidenceMaxExtractionAgentBytes)
		if err != nil {
			return EvidenceRef{}, err
		}
		if err := ValidateNoCredentialMaterial("extractionAgent", extractionAgent); err != nil {
			return EvidenceRef{}, err
		}
	}
	if e.IntakeID != "" {
		if err := ValidateExtractionIntakeID(e.IntakeID); err != nil {
			return EvidenceRef{}, contractjson.At("intakeId", err)
		}
	}
	if e.VerifiedAt != "" {
		if _, err := ValidateDocumentUTCInstant(e.VerifiedAt); err != nil {
			return EvidenceRef{}, contractjson.At("verifiedAt", err)
		}
	}
	if e.VerifiedByEntityID != "" {
		if err := ValidateDocumentID(e.VerifiedByEntityID); err != nil {
			return EvidenceRef{}, contractjson.At("verifiedByEntityId", err)
		}
		if err := ValidateNoCredentialMaterial("verifiedByEntityId", e.VerifiedByEntityID); err != nil {
			return EvidenceRef{}, err
		}
	}
	if err := validateBoundedMultilineNote("verificationNote", e.VerificationNote, EvidenceMaxNoteBytes); err != nil {
		return EvidenceRef{}, err
	}
	if err := validateBoundedMultilineNote("notes", e.Notes, EvidenceMaxNoteBytes); err != nil {
		return EvidenceRef{}, err
	}

	// Enforce qualityState <-> verificationStatus <-> extractionMethod invariants.
	if (e.VerifiedAt != "") != (e.VerifiedByEntityID != "") {
		if e.VerifiedAt == "" {
			return EvidenceRef{}, contractjson.At("verifiedAt", errors.New("verifiedAt is required when verifiedByEntityId is set"))
		}
		return EvidenceRef{}, contractjson.At("verifiedByEntityId", errors.New("verifiedByEntityId is required when verifiedAt is set"))
	}
	hasHumanVerification := e.VerifiedAt != "" && e.VerifiedByEntityID != ""
	if e.VerificationStatus == EvidenceVerificationUnverified && hasHumanVerification {
		return EvidenceRef{}, contractjson.At("verifiedAt", errors.New("verifiedAt and verifiedByEntityId must be omitted when verificationStatus is unverified"))
	}
	if e.VerificationStatus == EvidenceVerificationSuperseded {
		if e.SupersededByEvidenceID == "" {
			return EvidenceRef{}, contractjson.At("supersededByEvidenceId", errors.New("supersededByEvidenceId is required when verificationStatus is superseded"))
		}
		if err := ValidateEvidenceID(e.SupersededByEvidenceID); err != nil {
			return EvidenceRef{}, contractjson.At("supersededByEvidenceId", err)
		}
		if e.SupersededByEvidenceID == e.ID {
			return EvidenceRef{}, contractjson.At("supersededByEvidenceId", errors.New("supersededByEvidenceId must not reference self"))
		}
	} else if e.SupersededByEvidenceID != "" {
		return EvidenceRef{}, contractjson.At("supersededByEvidenceId", errors.New("supersededByEvidenceId is only allowed when verificationStatus is superseded"))
	}

	if e.VerificationStatus == EvidenceVerificationRejected && !hasHumanVerification {
		return EvidenceRef{}, contractjson.At("verifiedByEntityId", errors.New("rejected evidence requires both verifiedByEntityId and verifiedAt"))
	}
	if e.QualityState == EvidenceQualityUnverifiedExtraction && e.VerificationStatus == EvidenceVerificationVerified {
		return EvidenceRef{}, contractjson.At("verificationStatus", errors.New("unverified_extraction cannot have verificationStatus verified"))
	}
	if e.ExtractionMethod.IsAutomatedExtraction() && e.VerificationStatus == EvidenceVerificationVerified && !hasHumanVerification {
		return EvidenceRef{}, contractjson.At("verifiedByEntityId", errors.New("automated extractions require explicit human verification (verifiedByEntityId and verifiedAt) to be verified"))
	}
	if e.QualityState == EvidenceQualityAuthoritativeObserved {
		if e.VerificationStatus == EvidenceVerificationUnverified {
			return EvidenceRef{}, contractjson.At("verificationStatus", errors.New("authoritative_observed cannot have verificationStatus unverified"))
		}
		if e.DataSourceID == "" && !(e.DocumentRefID != "" && hasHumanVerification) {
			return EvidenceRef{}, contractjson.At("qualityState", errors.New("authoritative_observed requires an active dataSourceId or a documentRefId with explicit human verification"))
		}
	}
	if e.QualityState == EvidenceQualityManualAttested {
		if e.VerificationStatus == EvidenceVerificationUnverified {
			return EvidenceRef{}, contractjson.At("verificationStatus", errors.New("manual_attested cannot have verificationStatus unverified"))
		}
		if !hasHumanVerification {
			return EvidenceRef{}, contractjson.At("verifiedByEntityId", errors.New("manual_attested requires both verifiedByEntityId and verifiedAt"))
		}
	}
	if e.VerificationStatus == EvidenceVerificationVerified && e.DataSourceID == "" && !hasHumanVerification {
		return EvidenceRef{}, contractjson.At("verifiedByEntityId", errors.New("verified evidence without dataSourceId requires both verifiedByEntityId and verifiedAt"))
	}

	relatedRevs, err := canonicalizeEvidenceRelatedRevisions(e.RelatedRevisions)
	if err != nil {
		return EvidenceRef{}, err
	}

	out := EvidenceRef{
		ID:                     e.ID,
		TargetRef:              canonTarget,
		FieldPath:              e.FieldPath,
		Value:                  canonVal,
		CanonicalValue:         wantCanonicalValue,
		DocumentRefID:          e.DocumentRefID,
		DocumentSHA256:         e.DocumentSHA256,
		DataSourceID:           e.DataSourceID,
		DataSourceDomain:       e.DataSourceDomain,
		SourceRecordID:         e.SourceRecordID,
		Locator:                canonLocator,
		EffectiveDate:          e.EffectiveDate,
		ObservedAt:             e.ObservedAt,
		ExtractionMethod:       e.ExtractionMethod,
		QualityState:           e.QualityState,
		VerificationStatus:     e.VerificationStatus,
		AuthorityRank:          cloneIntPtr(e.AuthorityRank),
		ModelConfidenceBps:     cloneIntPtr(e.ModelConfidenceBps),
		ExtractionAgent:        extractionAgent,
		IntakeID:               e.IntakeID,
		VerifiedAt:             e.VerifiedAt,
		VerifiedByEntityID:     e.VerifiedByEntityID,
		VerificationNote:       e.VerificationNote,
		SupersededByEvidenceID: e.SupersededByEvidenceID,
		RelatedRevisions:       relatedRevs,
		EvidenceDigest:         e.EvidenceDigest,
		Notes:                  e.Notes,
	}

	if out.EvidenceDigest != "" && !isLowerHex64(out.EvidenceDigest) {
		return EvidenceRef{}, contractjson.At("evidenceDigest", errors.New("evidenceDigest must be a 64-character lowercase hexadecimal SHA-256 digest"))
	}
	if out.DocumentRefID == "" || out.DocumentSHA256 != "" {
		wantDigest, err := ComputeEvidenceDigest(out)
		if err != nil {
			return EvidenceRef{}, err
		}
		if out.EvidenceDigest != "" && out.EvidenceDigest != wantDigest {
			return EvidenceRef{}, contractjson.At("evidenceDigest", errors.New("evidenceDigest does not match canonical digest"))
		}
		out.EvidenceDigest = wantDigest
	} else if out.EvidenceDigest != "" {
		return EvidenceRef{}, contractjson.At("documentSha256", errors.New("documentSha256 is required when evidenceDigest is pre-supplied for document-backed evidence"))
	}

	return out, nil
}

// ComputeEvidenceDigest computes the deterministic 64-character lowercase hex
// SHA-256 digest over canonical (targetRef, fieldPath, canonicalValue,
// documentRefId, documentSha256, dataSourceId, sourceRecordId, locator,
// effectiveDate, observedAt, extractionMethod). Advisory modelConfidenceBps,
// verification lifecycle fields, and notes are intentionally excluded so
// verification/replay preserves an identical tamper-evident digest.
func ComputeEvidenceDigest(e EvidenceRef) (string, error) {
	canonTarget, err := ParseEvidenceTargetRef(string(e.TargetRef))
	if err != nil {
		return "", contractjson.At("targetRef", err)
	}
	if err := ValidateEvidenceFieldPath(e.FieldPath); err != nil {
		return "", contractjson.At("fieldPath", err)
	}
	canonValue, err := e.Value.CanonicalValue()
	if err != nil {
		return "", contractjson.At("value", err)
	}
	if err := validateDocumentCivilDate(e.EffectiveDate); err != nil {
		return "", contractjson.At("effectiveDate", err)
	}
	obsTime, err := ValidateDocumentUTCInstant(e.ObservedAt)
	if err != nil {
		return "", contractjson.At("observedAt", err)
	}
	if !e.ExtractionMethod.IsValid() {
		return "", contractjson.At("extractionMethod", errors.New("extractionMethod must be valid"))
	}
	var canonLocator *EvidenceLocator
	if e.Locator != nil {
		loc, err := e.Locator.Canonical()
		if err != nil {
			return "", contractjson.At("locator", err)
		}
		canonLocator = &loc
	}

	h := sha256.New()
	writeDigestPart(h, "domain", evidenceRefDigestDomain)
	writeDigestPart(h, "targetRef", string(canonTarget))
	writeDigestPart(h, "fieldPath", e.FieldPath)
	writeDigestPart(h, "canonicalValue", canonValue)
	writeDigestPart(h, "documentRefId", e.DocumentRefID)
	writeDigestPart(h, "documentSha256", e.DocumentSHA256)
	writeDigestPart(h, "dataSourceId", e.DataSourceID)
	writeDigestPart(h, "sourceRecordId", e.SourceRecordID)
	writeLocatorDigestParts(h, canonLocator)
	writeDigestPart(h, "effectiveDate", e.EffectiveDate)
	writeDigestPart(h, "observedAt", obsTime.UTC().Format(time.RFC3339Nano))
	writeDigestPart(h, "extractionMethod", string(e.ExtractionMethod))
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeDigestPart(h interface{ Write([]byte) (int, error) }, label, val string) {
	fmt.Fprintf(h, "%s:%d:%s\x00", label, len(val), val)
}

func writeLocatorDigestParts(h interface{ Write([]byte) (int, error) }, loc *EvidenceLocator) {
	if loc == nil {
		writeDigestPart(h, "locator", "none")
		return
	}
	writeDigestPart(h, "locator", "set")
	if loc.PageStart != nil {
		writeDigestPart(h, "pageStart", strconv.Itoa(*loc.PageStart))
	} else {
		writeDigestPart(h, "pageStart", "")
	}
	if loc.PageEnd != nil {
		writeDigestPart(h, "pageEnd", strconv.Itoa(*loc.PageEnd))
	} else {
		writeDigestPart(h, "pageEnd", "")
	}
	writeDigestPart(h, "section", loc.Section)
	writeDigestPart(h, "lineOrBox", loc.LineOrBox)
	writeDigestPart(h, "anchorLabel", loc.AnchorLabel)
	writeDigestPart(h, "characterSpan", loc.CharacterSpan)
}

// canonicalJSONBytes parses raw JSON using json.Number and re-encodes it with
// recursively sorted object keys so digest computation is invariant to JSON
// object key order.
func canonicalJSONBytes(raw json.RawMessage) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := contractjson.ReadValue(dec)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := writeCanonicalJSONValue(&buf, val); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonicalJSONValue(buf *bytes.Buffer, v any) error {
	switch tv := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if tv {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case json.Number:
		buf.WriteString(tv.String())
	case string:
		b, err := json.Marshal(tv)
		if err != nil {
			return err
		}
		buf.Write(b)
	case []any:
		buf.WriteByte('[')
		for i, elem := range tv {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalJSONValue(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(tv))
		for k := range tv {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, err := json.Marshal(k)
			if err != nil {
				return err
			}
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonicalJSONValue(buf, tv[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		b, err := json.Marshal(tv)
		if err != nil {
			return err
		}
		buf.Write(b)
	}
	return nil
}

// --- 11 C11 Operation Request & Result Types ---

// 1. save-evidence-ref

// SaveEvidenceRefRequest creates (expectedRevision omitted) or updates
// (expectedRevision set) a versioned C11 EvidenceRef.
type SaveEvidenceRefRequest struct {
	Payload          EvidenceRef `json:"payload"`
	EffectiveAt      string      `json:"effectiveAt"`
	ExpectedRevision Revision    `json:"expectedRevision,omitempty"`
	ActorEntityID    string      `json:"actorEntityId,omitempty"`
	SourceDocID      string      `json:"sourceDocId,omitempty"`
	ProposalID       string      `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SaveEvidenceRefRequest.
func (r *SaveEvidenceRefRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          EvidenceRef `json:"payload"`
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
	decoded := SaveEvidenceRefRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks SaveEvidenceRefRequest invariants without mutating r.
func (r SaveEvidenceRefRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveEvidenceRefRequest) Canonical() (SaveEvidenceRefRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveEvidenceRefRequest{}, contractjson.At("payload", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return SaveEvidenceRefRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveEvidenceRefRequest{}, contractjson.At("expectedRevision", contractjson.Invalid(err))
		}
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return SaveEvidenceRefRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return SaveEvidenceRefRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return SaveEvidenceRefRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// 2. get-evidence-ref

// GetEvidenceRefRequest fetches an EvidenceRef envelope by ID, optionally
// evaluated bi-temporally as of civil date AsOf.
type GetEvidenceRefRequest struct {
	ID   string `json:"id"`
	AsOf string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetEvidenceRefRequest.
func (r *GetEvidenceRefRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID   string  `json:"id"`
		AsOf *string `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf, err := decodeOptionalNonblankString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	decoded := GetEvidenceRefRequest{ID: wire.ID, AsOf: asOf}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks GetEvidenceRefRequest invariants.
func (r GetEvidenceRefRequest) Validate() error {
	if err := ValidateEvidenceID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// 3. list-evidence-refs

// ListEvidenceRefsRequest lists EvidenceRef envelopes filtered conjunctively
// by optional target, field path, document, data source, intake, quality state,
// verification status, and bi-temporal asOf date.
type ListEvidenceRefsRequest struct {
	TargetRef          EvidenceTargetRef          `json:"targetRef,omitempty"`
	FieldPath          string                     `json:"fieldPath,omitempty"`
	DocumentRefID      string                     `json:"documentRefId,omitempty"`
	DataSourceID       string                     `json:"dataSourceId,omitempty"`
	IntakeID           string                     `json:"intakeId,omitempty"`
	QualityState       EvidenceQualityState       `json:"qualityState,omitempty"`
	VerificationStatus EvidenceVerificationStatus `json:"verificationStatus,omitempty"`
	AsOf               string                     `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes ListEvidenceRefsRequest.
func (r *ListEvidenceRefsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef          *EvidenceTargetRef          `json:"targetRef,omitempty"`
		FieldPath          *string                     `json:"fieldPath,omitempty"`
		DocumentRefID      *string                     `json:"documentRefId,omitempty"`
		DataSourceID       *string                     `json:"dataSourceId,omitempty"`
		IntakeID           *string                     `json:"intakeId,omitempty"`
		QualityState       *EvidenceQualityState       `json:"qualityState,omitempty"`
		VerificationStatus *EvidenceVerificationStatus `json:"verificationStatus,omitempty"`
		AsOf               *string                     `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var targetRef EvidenceTargetRef
	if wire.TargetRef != nil {
		targetRef = *wire.TargetRef
	}
	fieldPath, err := decodeOptionalNonblankString("fieldPath", wire.FieldPath)
	if err != nil {
		return err
	}
	docRefID, err := decodeOptionalNonblankString("documentRefId", wire.DocumentRefID)
	if err != nil {
		return err
	}
	dataSourceID, err := decodeOptionalNonblankString("dataSourceId", wire.DataSourceID)
	if err != nil {
		return err
	}
	intakeID, err := decodeOptionalNonblankString("intakeId", wire.IntakeID)
	if err != nil {
		return err
	}
	var qualityState EvidenceQualityState
	if wire.QualityState != nil {
		if strings.TrimSpace(string(*wire.QualityState)) == "" {
			return contractjson.At("qualityState", errors.New("qualityState must be nonblank when supplied"))
		}
		qualityState = *wire.QualityState
	}
	var verStatus EvidenceVerificationStatus
	if wire.VerificationStatus != nil {
		if strings.TrimSpace(string(*wire.VerificationStatus)) == "" {
			return contractjson.At("verificationStatus", errors.New("verificationStatus must be nonblank when supplied"))
		}
		verStatus = *wire.VerificationStatus
	}
	asOf, err := decodeOptionalNonblankString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	decoded := ListEvidenceRefsRequest{
		TargetRef:          targetRef,
		FieldPath:          fieldPath,
		DocumentRefID:      docRefID,
		DataSourceID:       dataSourceID,
		IntakeID:           intakeID,
		QualityState:       qualityState,
		VerificationStatus: verStatus,
		AsOf:               asOf,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks ListEvidenceRefsRequest invariants.
func (r ListEvidenceRefsRequest) Validate() error {
	if !r.TargetRef.IsEmpty() {
		if _, err := ParseEvidenceTargetRef(string(r.TargetRef)); err != nil {
			return contractjson.At("targetRef", err)
		}
	}
	if r.FieldPath != "" {
		if err := ValidateEvidenceFieldPath(r.FieldPath); err != nil {
			return contractjson.At("fieldPath", err)
		}
	}
	if r.DocumentRefID != "" {
		if err := ValidateDocumentID(r.DocumentRefID); err != nil {
			return contractjson.At("documentRefId", err)
		}
		if err := ValidateNoCredentialMaterial("documentRefId", r.DocumentRefID); err != nil {
			return err
		}
	}
	if r.DataSourceID != "" {
		if err := ValidateDataSourceID(r.DataSourceID); err != nil {
			return contractjson.At("dataSourceId", err)
		}
	}
	if r.IntakeID != "" {
		if err := ValidateExtractionIntakeID(r.IntakeID); err != nil {
			return contractjson.At("intakeId", err)
		}
	}
	if r.QualityState != "" && !r.QualityState.IsValid() {
		return contractjson.At("qualityState", errors.New("qualityState must be authoritative_observed, manual_attested, inferred, estimated, or unverified_extraction"))
	}
	if r.VerificationStatus != "" && !r.VerificationStatus.IsValid() {
		return contractjson.At("verificationStatus", errors.New("verificationStatus must be unverified, verified, rejected, or superseded"))
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// 4. archive-evidence-ref

// ArchiveEvidenceRefRequest tombstones an active EvidenceRef using C0
// optimistic concurrency and optional provenance metadata.
type ArchiveEvidenceRefRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes ArchiveEvidenceRefRequest.
func (r *ArchiveEvidenceRefRequest) UnmarshalJSON(raw []byte) error {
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
	decoded := ArchiveEvidenceRefRequest{
		ID:               wire.ID,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks ArchiveEvidenceRefRequest invariants.
func (r ArchiveEvidenceRefRequest) Validate() error {
	if err := ValidateEvidenceID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", contractjson.Invalid(err))
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}

// 5. verify-evidence-ref

// VerifyEvidenceRefRequest records an explicit human verify or reject decision
// against an active EvidenceRef using optimistic concurrency.
type VerifyEvidenceRefRequest struct {
	ID                  string               `json:"id"`
	Action              VerifyEvidenceAction `json:"action"`
	VerifiedByEntityID  string               `json:"verifiedByEntityId"`
	VerifiedAt          string               `json:"verifiedAt"`
	EffectiveAt         string               `json:"effectiveAt,omitempty"`
	PromoteQualityState EvidenceQualityState `json:"promoteQualityState,omitempty"`
	VerificationNote    string               `json:"verificationNote,omitempty"`
	ExpectedRevision    Revision             `json:"expectedRevision"`
	ActorEntityID       string               `json:"actorEntityId,omitempty"`
	SourceDocID         string               `json:"sourceDocId,omitempty"`
	ProposalID          string               `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes VerifyEvidenceRefRequest.
func (r *VerifyEvidenceRefRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                  string                `json:"id"`
		Action              VerifyEvidenceAction  `json:"action"`
		VerifiedByEntityID  string                `json:"verifiedByEntityId"`
		VerifiedAt          string                `json:"verifiedAt"`
		EffectiveAt         *string               `json:"effectiveAt,omitempty"`
		PromoteQualityState *EvidenceQualityState `json:"promoteQualityState,omitempty"`
		VerificationNote    *string               `json:"verificationNote,omitempty"`
		ExpectedRevision    Revision              `json:"expectedRevision"`
		ActorEntityID       *string               `json:"actorEntityId,omitempty"`
		SourceDocID         *string               `json:"sourceDocId,omitempty"`
		ProposalID          *string               `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	effectiveAt, err := decodeOptionalNonblankString("effectiveAt", wire.EffectiveAt)
	if err != nil {
		return err
	}
	var promote EvidenceQualityState
	if wire.PromoteQualityState != nil {
		if strings.TrimSpace(string(*wire.PromoteQualityState)) == "" {
			return contractjson.At("promoteQualityState", errors.New("promoteQualityState must be nonblank when supplied"))
		}
		promote = *wire.PromoteQualityState
	}
	verificationNote, err := decodeOptionalNonblankString("verificationNote", wire.VerificationNote)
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
	decoded := VerifyEvidenceRefRequest{
		ID:                  wire.ID,
		Action:              wire.Action,
		VerifiedByEntityID:  wire.VerifiedByEntityID,
		VerifiedAt:          wire.VerifiedAt,
		EffectiveAt:         effectiveAt,
		PromoteQualityState: promote,
		VerificationNote:    verificationNote,
		ExpectedRevision:    wire.ExpectedRevision,
		ActorEntityID:       actorID,
		SourceDocID:         sourceDocID,
		ProposalID:          proposalID,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks VerifyEvidenceRefRequest invariants.
func (r VerifyEvidenceRefRequest) Validate() error {
	if err := ValidateEvidenceID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if !r.Action.IsValid() {
		return contractjson.At("action", errors.New("action must be verify or reject"))
	}
	if err := ValidateDocumentID(r.VerifiedByEntityID); err != nil {
		return contractjson.At("verifiedByEntityId", err)
	}
	if err := ValidateNoCredentialMaterial("verifiedByEntityId", r.VerifiedByEntityID); err != nil {
		return err
	}
	if _, err := ValidateDocumentUTCInstant(r.VerifiedAt); err != nil {
		return contractjson.At("verifiedAt", err)
	}
	if r.EffectiveAt != "" {
		if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
			return contractjson.At("effectiveAt", err)
		}
	}
	if r.PromoteQualityState != "" {
		if r.Action != VerifyEvidenceActionVerify {
			return contractjson.At("promoteQualityState", errors.New("promoteQualityState is only permitted when action is verify"))
		}
		if r.PromoteQualityState != EvidenceQualityAuthoritativeObserved && r.PromoteQualityState != EvidenceQualityManualAttested {
			return contractjson.At("promoteQualityState", errors.New("promoteQualityState must be authoritative_observed or manual_attested"))
		}
	}
	if err := validateBoundedMultilineNote("verificationNote", r.VerificationNote, EvidenceMaxNoteBytes); err != nil {
		return err
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", contractjson.Invalid(err))
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}
