package planning

import (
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

// ExtractionDocumentProfile is the closed enum of 8 AC-3 document extraction profiles.
type ExtractionDocumentProfile string

const (
	ExtractionProfileTrust              ExtractionDocumentProfile = "trust"
	ExtractionProfileWill               ExtractionDocumentProfile = "will"
	ExtractionProfilePropertyDeed       ExtractionDocumentProfile = "property_deed"
	ExtractionProfileInsurancePolicy    ExtractionDocumentProfile = "insurance_policy"
	ExtractionProfileBrokerageStatement ExtractionDocumentProfile = "brokerage_statement"
	ExtractionProfilePayrollRecord      ExtractionDocumentProfile = "payroll_record"
	ExtractionProfileTaxDocument        ExtractionDocumentProfile = "tax_document"
	ExtractionProfileLoanStatement      ExtractionDocumentProfile = "loan_statement"
)

// IsValid reports whether p is one of the 8 canonical ExtractionDocumentProfile values.
func (p ExtractionDocumentProfile) IsValid() bool {
	switch p {
	case ExtractionProfileTrust,
		ExtractionProfileWill,
		ExtractionProfilePropertyDeed,
		ExtractionProfileInsurancePolicy,
		ExtractionProfileBrokerageStatement,
		ExtractionProfilePayrollRecord,
		ExtractionProfileTaxDocument,
		ExtractionProfileLoanStatement:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for p.
func (p ExtractionDocumentProfile) String() string { return string(p) }

// AllowedDocumentKinds returns the C2 DocumentKind values compatible with p.
func (p ExtractionDocumentProfile) AllowedDocumentKinds() []DocumentKind {
	switch p {
	case ExtractionProfileTrust:
		return []DocumentKind{DocumentKindTrust}
	case ExtractionProfileWill:
		return []DocumentKind{DocumentKindWill}
	case ExtractionProfilePropertyDeed:
		return []DocumentKind{DocumentKindDeed}
	case ExtractionProfileInsurancePolicy:
		return []DocumentKind{DocumentKindPolicyDec}
	case ExtractionProfileBrokerageStatement:
		return []DocumentKind{DocumentKindStatement}
	case ExtractionProfilePayrollRecord:
		return []DocumentKind{DocumentKindPaystub, DocumentKindW2}
	case ExtractionProfileTaxDocument:
		return []DocumentKind{DocumentKind1040, DocumentKindW2}
	case ExtractionProfileLoanStatement:
		return []DocumentKind{DocumentKindStatement}
	default:
		return nil
	}
}

// MatchesDocumentKind reports whether a C2 DocumentRef of kind is compatible
// with extraction profile p.
func (p ExtractionDocumentProfile) MatchesDocumentKind(kind DocumentKind) bool {
	return slices.Contains(p.AllowedDocumentKinds(), kind)
}

// IntakeCompleteness classifies whether an ExtractionIntake captured a partial
// or complete set of expected facts from a document.
type IntakeCompleteness string

const (
	IntakeCompletenessPartial  IntakeCompleteness = "partial"
	IntakeCompletenessComplete IntakeCompleteness = "complete"
)

// IsValid reports whether c is partial or complete.
func (c IntakeCompleteness) IsValid() bool {
	return c == IntakeCompletenessPartial || c == IntakeCompletenessComplete
}

// String returns the canonical wire value for c.
func (c IntakeCompleteness) String() string { return string(c) }

// ExtractionIntakeStatus classifies the outcome of IntakeDocumentExtraction.
type ExtractionIntakeStatus string

const (
	ExtractionIntakeStatusCreated   ExtractionIntakeStatus = "created"
	ExtractionIntakeStatusUpdated   ExtractionIntakeStatus = "updated"
	ExtractionIntakeStatusDuplicate ExtractionIntakeStatus = "duplicate"
	ExtractionIntakeStatusPreview   ExtractionIntakeStatus = "preview"
)

// IsValid reports whether s is created, updated, duplicate, or preview.
func (s ExtractionIntakeStatus) IsValid() bool {
	switch s {
	case ExtractionIntakeStatusCreated,
		ExtractionIntakeStatusUpdated,
		ExtractionIntakeStatusDuplicate,
		ExtractionIntakeStatusPreview:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for s.
func (s ExtractionIntakeStatus) String() string { return string(s) }

// ExtractedFieldFact represents one field-level fact submitted inside
// IntakeDocumentExtractionRequest.
type ExtractedFieldFact struct {
	TargetRef          EvidenceTargetRef `json:"targetRef"`
	FieldPath          string            `json:"fieldPath"`
	Value              EvidenceValue     `json:"value"`
	EffectiveDate      string            `json:"effectiveDate"`
	Locator            EvidenceLocator   `json:"locator"`
	ModelConfidenceBps *int              `json:"modelConfidenceBps,omitempty"`
	Notes              string            `json:"notes,omitempty"`
}

// UnmarshalJSON strictly decodes ExtractedFieldFact.
func (f *ExtractedFieldFact) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef          EvidenceTargetRef `json:"targetRef"`
		FieldPath          string            `json:"fieldPath"`
		Value              EvidenceValue     `json:"value"`
		EffectiveDate      string            `json:"effectiveDate"`
		Locator            EvidenceLocator   `json:"locator"`
		ModelConfidenceBps *int              `json:"modelConfidenceBps,omitempty"`
		Notes              *string           `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	notes, err := decodeOptionalNonblankString("notes", wire.Notes)
	if err != nil {
		return err
	}
	decoded := ExtractedFieldFact{
		TargetRef:          wire.TargetRef,
		FieldPath:          wire.FieldPath,
		Value:              wire.Value,
		EffectiveDate:      wire.EffectiveDate,
		Locator:            wire.Locator,
		ModelConfidenceBps: wire.ModelConfidenceBps,
		Notes:              notes,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*f = canon
	return nil
}

// Validate checks ExtractedFieldFact invariants without mutating f.
func (f ExtractedFieldFact) Validate() error {
	_, err := f.Canonical()
	return err
}

// Canonical validates f and returns a deep-cloned normalized copy.
func (f ExtractedFieldFact) Canonical() (ExtractedFieldFact, error) {
	canonTarget, err := ParseEvidenceTargetRef(string(f.TargetRef))
	if err != nil {
		return ExtractedFieldFact{}, contractjson.At("targetRef", err)
	}
	if err := ValidateEvidenceFieldPath(f.FieldPath); err != nil {
		return ExtractedFieldFact{}, contractjson.At("fieldPath", err)
	}
	canonVal, err := f.Value.Canonical()
	if err != nil {
		return ExtractedFieldFact{}, contractjson.At("value", err)
	}
	if err := validateDocumentCivilDate(f.EffectiveDate); err != nil {
		return ExtractedFieldFact{}, contractjson.At("effectiveDate", err)
	}
	canonLoc, err := f.Locator.Canonical()
	if err != nil {
		return ExtractedFieldFact{}, contractjson.At("locator", err)
	}
	if f.ModelConfidenceBps != nil && (*f.ModelConfidenceBps < EvidenceMinModelConfidenceBps || *f.ModelConfidenceBps > EvidenceMaxModelConfidenceBps) {
		return ExtractedFieldFact{}, contractjson.At("modelConfidenceBps", fmt.Errorf("modelConfidenceBps must be between %d and %d", EvidenceMinModelConfidenceBps, EvidenceMaxModelConfidenceBps))
	}
	if err := validateBoundedMultilineNote("notes", f.Notes, EvidenceMaxNoteBytes); err != nil {
		return ExtractedFieldFact{}, err
	}
	return ExtractedFieldFact{
		TargetRef:          canonTarget,
		FieldPath:          f.FieldPath,
		Value:              canonVal,
		EffectiveDate:      f.EffectiveDate,
		Locator:            canonLoc,
		ModelConfidenceBps: cloneIntPtr(f.ModelConfidenceBps),
		Notes:              f.Notes,
	}, nil
}

// ExtractionStagedProposal describes an optional C6 ChangeProposal staged by
// IntakeDocumentExtraction for C1-C5 household targets without mutating
// canonical records prior to explicit human commit.
type ExtractionStagedProposal struct {
	ID            string                    `json:"id"`
	Title         string                    `json:"title"`
	Summary       string                    `json:"summary,omitempty"`
	ProposedBy    string                    `json:"proposedBy"`
	EffectiveAt   string                    `json:"effectiveAt"`
	Operations    []ChangeProposalOperation `json:"operations"`
	ActorEntityID string                    `json:"actorEntityId,omitempty"`
}

// UnmarshalJSON strictly decodes ExtractionStagedProposal.
func (p *ExtractionStagedProposal) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID            string          `json:"id"`
		Title         string          `json:"title"`
		Summary       *string         `json:"summary,omitempty"`
		ProposedBy    string          `json:"proposedBy"`
		EffectiveAt   string          `json:"effectiveAt"`
		Operations    json.RawMessage `json:"operations"`
		ActorEntityID *string         `json:"actorEntityId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	summary, err := decodeOptionalNonblankString("summary", wire.Summary)
	if err != nil {
		return err
	}
	ops, err := decodeStrictObjectSlice[ChangeProposalOperation](wire.Operations)
	if err != nil {
		return contractjson.At("operations", err)
	}
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	decoded := ExtractionStagedProposal{
		ID:            wire.ID,
		Title:         wire.Title,
		Summary:       summary,
		ProposedBy:    wire.ProposedBy,
		EffectiveAt:   wire.EffectiveAt,
		Operations:    ops,
		ActorEntityID: actorID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*p = canon
	return nil
}

// Validate checks ExtractionStagedProposal invariants without mutating p.
func (p ExtractionStagedProposal) Validate() error {
	_, err := p.Canonical()
	return err
}

// Canonical validates p and returns a deep-cloned normalized copy.
func (p ExtractionStagedProposal) Canonical() (ExtractionStagedProposal, error) {
	if err := ValidateChangeProposalID(p.ID); err != nil {
		return ExtractionStagedProposal{}, contractjson.At("id", err)
	}
	if err := ValidateNoCredentialMaterial("id", p.ID); err != nil {
		return ExtractionStagedProposal{}, err
	}
	title, err := validateDecisionTextField("title", p.Title, true, ChangeProposalMaxTitleBytes)
	if err != nil {
		return ExtractionStagedProposal{}, err
	}
	if err := ValidateNoCredentialMaterial("title", title); err != nil {
		return ExtractionStagedProposal{}, err
	}
	summary, err := validateDecisionTextField("summary", p.Summary, false, ChangeProposalMaxSummaryBytes)
	if err != nil {
		return ExtractionStagedProposal{}, err
	}
	if err := ValidateNoCredentialMaterial("summary", summary); err != nil {
		return ExtractionStagedProposal{}, err
	}
	proposedBy, err := validateDecisionTextField("proposedBy", p.ProposedBy, true, ChangeProposalMaxProposedByBytes)
	if err != nil {
		return ExtractionStagedProposal{}, err
	}
	if err := ValidateNoCredentialMaterial("proposedBy", proposedBy); err != nil {
		return ExtractionStagedProposal{}, err
	}
	if err := validateDocumentCivilDate(p.EffectiveAt); err != nil {
		return ExtractionStagedProposal{}, contractjson.At("effectiveAt", err)
	}
	ops, err := canonicalizeChangeProposalOperations(p.Operations)
	if err != nil {
		return ExtractionStagedProposal{}, err
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", p.ActorEntityID); err != nil {
		return ExtractionStagedProposal{}, err
	}
	return ExtractionStagedProposal{
		ID:            p.ID,
		Title:         title,
		Summary:       summary,
		ProposedBy:    proposedBy,
		EffectiveAt:   p.EffectiveAt,
		Operations:    ops,
		ActorEntityID: p.ActorEntityID,
	}, nil
}

// ToStageRequest converts p into a canonical C6 StageChangeProposalRequest
// linked to documentRefID.
func (p ExtractionStagedProposal) ToStageRequest(documentRefID string) StageChangeProposalRequest {
	return StageChangeProposalRequest{
		ID:                  p.ID,
		Title:               p.Title,
		Summary:             p.Summary,
		SourceDocumentRefID: documentRefID,
		ProposedBy:          p.ProposedBy,
		EffectiveAt:         p.EffectiveAt,
		Operations:          slices.Clone(p.Operations),
		ActorEntityID:       p.ActorEntityID,
	}
}

// ExtractionIntake is the v1 C0 persisted payload under v1/extractionintake
// and v1/extractionintakerev recording one document extraction intake batch.
type ExtractionIntake struct {
	ID                   string                    `json:"id"`
	DocumentRefID        string                    `json:"documentRefId"`
	DocumentSHA256       string                    `json:"documentSha256"`
	DocumentProfile      ExtractionDocumentProfile `json:"documentProfile"`
	DataSourceID         string                    `json:"dataSourceId,omitempty"`
	ExtractionMethod     EvidenceExtractionMethod  `json:"extractionMethod"`
	ExtractionAgent      string                    `json:"extractionAgent"`
	Completeness         IntakeCompleteness        `json:"completeness"`
	ContentDigest        string                    `json:"contentDigest"`
	ExtractedEvidenceIDs []string                  `json:"extractedEvidenceIds"`
	UnextractedFields    []string                  `json:"unextractedFields,omitempty"`
	StagedProposalID     string                    `json:"stagedProposalId,omitempty"`
	ConflictCount        int                       `json:"conflictCount"`
	Warnings             []string                  `json:"warnings,omitempty"`
	ObservedAt           string                    `json:"observedAt"`
	Notes                string                    `json:"notes,omitempty"`
}

// UnmarshalJSON strictly decodes ExtractionIntake.
func (i *ExtractionIntake) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                   string                    `json:"id"`
		DocumentRefID        string                    `json:"documentRefId"`
		DocumentSHA256       string                    `json:"documentSha256"`
		DocumentProfile      ExtractionDocumentProfile `json:"documentProfile"`
		DataSourceID         *string                   `json:"dataSourceId,omitempty"`
		ExtractionMethod     EvidenceExtractionMethod  `json:"extractionMethod"`
		ExtractionAgent      string                    `json:"extractionAgent"`
		Completeness         IntakeCompleteness        `json:"completeness"`
		ContentDigest        string                    `json:"contentDigest"`
		ExtractedEvidenceIDs json.RawMessage           `json:"extractedEvidenceIds"`
		UnextractedFields    json.RawMessage           `json:"unextractedFields,omitempty"`
		StagedProposalID     *string                   `json:"stagedProposalId,omitempty"`
		ConflictCount        int                       `json:"conflictCount"`
		Warnings             json.RawMessage           `json:"warnings,omitempty"`
		ObservedAt           string                    `json:"observedAt"`
		Notes                *string                   `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	dataSourceID, err := decodeOptionalNonblankString("dataSourceId", wire.DataSourceID)
	if err != nil {
		return err
	}
	evIDs, err := decodeStrictStringSlice(wire.ExtractedEvidenceIDs)
	if err != nil {
		return contractjson.At("extractedEvidenceIds", err)
	}
	unextracted, err := decodeStrictStringSlice(wire.UnextractedFields)
	if err != nil {
		return contractjson.At("unextractedFields", err)
	}
	stagedProposalID, err := decodeOptionalNonblankString("stagedProposalId", wire.StagedProposalID)
	if err != nil {
		return err
	}
	warnings, err := decodeStrictStringSlice(wire.Warnings)
	if err != nil {
		return contractjson.At("warnings", err)
	}
	notes, err := decodeOptionalNonblankString("notes", wire.Notes)
	if err != nil {
		return err
	}
	decoded := ExtractionIntake{
		ID:                   wire.ID,
		DocumentRefID:        wire.DocumentRefID,
		DocumentSHA256:       wire.DocumentSHA256,
		DocumentProfile:      wire.DocumentProfile,
		DataSourceID:         dataSourceID,
		ExtractionMethod:     wire.ExtractionMethod,
		ExtractionAgent:      wire.ExtractionAgent,
		Completeness:         wire.Completeness,
		ContentDigest:        wire.ContentDigest,
		ExtractedEvidenceIDs: evIDs,
		UnextractedFields:    unextracted,
		StagedProposalID:     stagedProposalID,
		ConflictCount:        wire.ConflictCount,
		Warnings:             warnings,
		ObservedAt:           wire.ObservedAt,
		Notes:                notes,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*i = canon
	return nil
}

// Validate checks ExtractionIntake invariants without mutating i.
func (i ExtractionIntake) Validate() error {
	_, err := i.Canonical()
	return err
}

// Canonical validates i and returns a deep-cloned normalized copy with sorted
// unique ExtractedEvidenceIDs and UnextractedFields.
func (i ExtractionIntake) Canonical() (ExtractionIntake, error) {
	if err := ValidateExtractionIntakeID(i.ID); err != nil {
		return ExtractionIntake{}, contractjson.At("id", err)
	}
	if err := ValidateDocumentID(i.DocumentRefID); err != nil {
		return ExtractionIntake{}, contractjson.At("documentRefId", err)
	}
	if err := ValidateNoCredentialMaterial("documentRefId", i.DocumentRefID); err != nil {
		return ExtractionIntake{}, err
	}
	if err := ValidateDocumentSHA256(i.DocumentSHA256); err != nil {
		return ExtractionIntake{}, contractjson.At("documentSha256", err)
	}
	if !i.DocumentProfile.IsValid() {
		return ExtractionIntake{}, contractjson.At("documentProfile", errors.New("documentProfile must be one of the 8 supported C11 document profiles"))
	}
	if i.DataSourceID != "" {
		if err := ValidateDataSourceID(i.DataSourceID); err != nil {
			return ExtractionIntake{}, contractjson.At("dataSourceId", err)
		}
	}
	if !i.ExtractionMethod.AllowsIntake() {
		return ExtractionIntake{}, contractjson.At("extractionMethod", errors.New("extractionMethod must be structured_parser, ocr_extraction, llm_extraction, hybrid_extraction, or manual_entry"))
	}
	agent, err := normalizeBoundedSingleLine("extractionAgent", i.ExtractionAgent, EvidenceMaxExtractionAgentBytes)
	if err != nil {
		return ExtractionIntake{}, err
	}
	if err := ValidateNoCredentialMaterial("extractionAgent", agent); err != nil {
		return ExtractionIntake{}, err
	}
	if !i.Completeness.IsValid() {
		return ExtractionIntake{}, contractjson.At("completeness", errors.New("completeness must be partial or complete"))
	}
	if !isLowerHex64(i.ContentDigest) {
		return ExtractionIntake{}, contractjson.At("contentDigest", errors.New("contentDigest must be a 64-character lowercase hexadecimal SHA-256 digest"))
	}
	if len(i.ExtractedEvidenceIDs) < ExtractionIntakeMinFacts {
		return ExtractionIntake{}, contractjson.At("extractedEvidenceIds", errors.New("extractedEvidenceIds must contain at least 1 evidence ID"))
	}
	if len(i.ExtractedEvidenceIDs) > ExtractionIntakeMaxFacts {
		return ExtractionIntake{}, contractjson.At("extractedEvidenceIds", fmt.Errorf("extractedEvidenceIds exceeds maximum of %d entries", ExtractionIntakeMaxFacts))
	}
	seenIDs := make(map[string]struct{}, len(i.ExtractedEvidenceIDs))
	evIDs := make([]string, 0, len(i.ExtractedEvidenceIDs))
	for idx, id := range i.ExtractedEvidenceIDs {
		if err := ValidateEvidenceID(id); err != nil {
			return ExtractionIntake{}, contractjson.At("extractedEvidenceIds", contractjson.At(strconv.Itoa(idx), err))
		}
		if _, dup := seenIDs[id]; dup {
			return ExtractionIntake{}, contractjson.At("extractedEvidenceIds", contractjson.At(strconv.Itoa(idx), fmt.Errorf("duplicate evidence ID %q", id)))
		}
		seenIDs[id] = struct{}{}
		evIDs = append(evIDs, id)
	}
	slices.Sort(evIDs)

	unextracted, err := canonicalizeEvidenceFieldPaths("unextractedFields", i.UnextractedFields, ExtractionIntakeMaxUnextracted)
	if err != nil {
		return ExtractionIntake{}, err
	}
	if i.StagedProposalID != "" {
		if err := ValidateChangeProposalID(i.StagedProposalID); err != nil {
			return ExtractionIntake{}, contractjson.At("stagedProposalId", err)
		}
		if err := ValidateNoCredentialMaterial("stagedProposalId", i.StagedProposalID); err != nil {
			return ExtractionIntake{}, err
		}
	}
	if i.ConflictCount < 0 {
		return ExtractionIntake{}, contractjson.At("conflictCount", errors.New("conflictCount must be nonnegative"))
	}
	warnings, err := canonicalizeEvidenceTextSlice("warnings", i.Warnings, ExtractionIntakeMaxWarnings, ExtractionIntakeMaxWarningBytes)
	if err != nil {
		return ExtractionIntake{}, err
	}
	if _, err := ValidateDocumentUTCInstant(i.ObservedAt); err != nil {
		return ExtractionIntake{}, contractjson.At("observedAt", err)
	}
	if err := validateBoundedMultilineNote("notes", i.Notes, EvidenceMaxNoteBytes); err != nil {
		return ExtractionIntake{}, err
	}
	return ExtractionIntake{
		ID:                   i.ID,
		DocumentRefID:        i.DocumentRefID,
		DocumentSHA256:       i.DocumentSHA256,
		DocumentProfile:      i.DocumentProfile,
		DataSourceID:         i.DataSourceID,
		ExtractionMethod:     i.ExtractionMethod,
		ExtractionAgent:      agent,
		Completeness:         i.Completeness,
		ContentDigest:        i.ContentDigest,
		ExtractedEvidenceIDs: slices.Clip(evIDs),
		UnextractedFields:    unextracted,
		StagedProposalID:     i.StagedProposalID,
		ConflictCount:        i.ConflictCount,
		Warnings:             warnings,
		ObservedAt:           i.ObservedAt,
		Notes:                i.Notes,
	}, nil
}

// ComputeExtractionIntakeContentDigest computes the deterministic 64-character
// lowercase hex SHA-256 content digest for an ExtractionIntake request and its
// snapshotted DocumentRef.SHA256. The digest is invariant to fact/slice/JSON
// object key order and completely independent of advisory modelConfidenceBps.
func ComputeExtractionIntakeContentDigest(req IntakeDocumentExtractionRequest, documentSHA256 string) (string, error) {
	canon, err := req.Canonical()
	if err != nil {
		return "", err
	}
	if err := ValidateDocumentSHA256(documentSHA256); err != nil {
		return "", contractjson.At("documentSha256", err)
	}
	obsTime, err := ValidateDocumentUTCInstant(canon.ObservedAt)
	if err != nil {
		return "", contractjson.At("observedAt", err)
	}

	type digestFact struct {
		targetRef      string
		fieldPath      string
		effectiveDate  string
		canonicalValue string
		locator        EvidenceLocator
		notes          string
	}
	facts := make([]digestFact, 0, len(canon.Facts))
	for i, f := range canon.Facts {
		cv, err := f.Value.CanonicalValue()
		if err != nil {
			return "", contractjson.At("facts", contractjson.At(strconv.Itoa(i), contractjson.At("value", err)))
		}
		facts = append(facts, digestFact{
			targetRef:      string(f.TargetRef),
			fieldPath:      f.FieldPath,
			effectiveDate:  f.EffectiveDate,
			canonicalValue: cv,
			locator:        f.Locator,
			notes:          strings.TrimSpace(f.Notes),
		})
	}
	slices.SortFunc(facts, func(a, b digestFact) int {
		if c := strings.Compare(a.targetRef, b.targetRef); c != 0 {
			return c
		}
		if c := strings.Compare(a.fieldPath, b.fieldPath); c != 0 {
			return c
		}
		if c := strings.Compare(a.effectiveDate, b.effectiveDate); c != 0 {
			return c
		}
		if c := strings.Compare(a.canonicalValue, b.canonicalValue); c != 0 {
			return c
		}
		if c := compareEvidenceLocator(a.locator, b.locator); c != 0 {
			return c
		}
		return strings.Compare(a.notes, b.notes)
	})

	h := sha256.New()
	writeDigestPart(h, "domain", extractionIntakeDigestDomain)
	writeDigestPart(h, "documentRefId", canon.DocumentRefID)
	writeDigestPart(h, "documentSha256", documentSHA256)
	writeDigestPart(h, "documentProfile", string(canon.DocumentProfile))
	writeDigestPart(h, "dataSourceId", canon.DataSourceID)
	writeDigestPart(h, "extractionMethod", string(canon.ExtractionMethod))
	writeDigestPart(h, "extractionAgent", canon.ExtractionAgent)
	writeDigestPart(h, "completeness", string(canon.Completeness))
	writeDigestPart(h, "observedAt", obsTime.UTC().Format(time.RFC3339Nano))
	writeDigestPart(h, "notes", strings.TrimSpace(canon.Notes))

	writeDigestPart(h, "factCount", strconv.Itoa(len(facts)))
	for _, f := range facts {
		writeDigestPart(h, "fact.targetRef", f.targetRef)
		writeDigestPart(h, "fact.fieldPath", f.fieldPath)
		writeDigestPart(h, "fact.effectiveDate", f.effectiveDate)
		writeDigestPart(h, "fact.canonicalValue", f.canonicalValue)
		loc := f.locator
		writeLocatorDigestParts(h, &loc)
		writeDigestPart(h, "fact.notes", f.notes)
	}

	writeDigestPart(h, "unextractedCount", strconv.Itoa(len(canon.UnextractedFields)))
	for _, fp := range canon.UnextractedFields {
		writeDigestPart(h, "unextracted", fp)
	}

	if canon.ProposedChanges == nil {
		writeDigestPart(h, "proposedChanges", "none")
	} else {
		p := canon.ProposedChanges
		writeDigestPart(h, "proposedChanges", "set")
		writeDigestPart(h, "proposal.id", p.ID)
		writeDigestPart(h, "proposal.title", p.Title)
		writeDigestPart(h, "proposal.summary", p.Summary)
		writeDigestPart(h, "proposal.proposedBy", p.ProposedBy)
		writeDigestPart(h, "proposal.effectiveAt", p.EffectiveAt)
		writeDigestPart(h, "proposal.actorEntityId", p.ActorEntityID)
		writeDigestPart(h, "proposal.opCount", strconv.Itoa(len(p.Operations)))
		for i, op := range p.Operations {
			writeDigestPart(h, "proposal.op", op.Op)
			writeDigestPart(h, "proposal.targetDomain", op.TargetRef.Domain)
			writeDigestPart(h, "proposal.targetKeys", strconv.Itoa(len(op.TargetRef.KeyParts)))
			for _, kp := range op.TargetRef.KeyParts {
				writeDigestPart(h, "proposal.targetKey", kp)
			}
			writeDigestPart(h, "proposal.expectedRevision", op.ExpectedRevision.String())
			writeDigestPart(h, "proposal.opEffectiveAt", op.EffectiveAt)
			if len(op.Payload) > 0 {
				canonPayload, err := canonicalJSONBytes(op.Payload)
				if err != nil {
					return "", contractjson.At("proposedChanges", contractjson.At("operations", contractjson.At(strconv.Itoa(i), contractjson.At("payload", err))))
				}
				writeDigestPart(h, "proposal.payload", string(canonPayload))
			} else {
				writeDigestPart(h, "proposal.payload", "")
			}
		}
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

func compareIntPtr(a, b *int) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	default:
		return cmp.Compare(*a, *b)
	}
}

func compareEvidenceLocator(a, b EvidenceLocator) int {
	if c := compareIntPtr(a.PageStart, b.PageStart); c != 0 {
		return c
	}
	if c := compareIntPtr(a.PageEnd, b.PageEnd); c != 0 {
		return c
	}
	if c := strings.Compare(a.Section, b.Section); c != 0 {
		return c
	}
	if c := strings.Compare(a.LineOrBox, b.LineOrBox); c != 0 {
		return c
	}
	if c := strings.Compare(a.AnchorLabel, b.AnchorLabel); c != 0 {
		return c
	}
	return strings.Compare(a.CharacterSpan, b.CharacterSpan)
}

// 8. intake-document-extraction

// IntakeDocumentExtractionRequest submits partial or complete extracted facts
// from a local household DocumentRef under one of the 8 C11 document profiles.
type IntakeDocumentExtractionRequest struct {
	ID                     string                        `json:"id"`
	EffectiveAt            string                        `json:"effectiveAt,omitempty"`
	ExpectedRevision       Revision                      `json:"expectedRevision,omitempty"`
	DocumentRefID          string                        `json:"documentRefId"`
	DocumentProfile        ExtractionDocumentProfile     `json:"documentProfile"`
	DataSourceID           string                        `json:"dataSourceId,omitempty"`
	ExtractionMethod       EvidenceExtractionMethod      `json:"extractionMethod"`
	ExtractionAgent        string                        `json:"extractionAgent"`
	Completeness           IntakeCompleteness            `json:"completeness"`
	ObservedAt             string                        `json:"observedAt"`
	Facts                  []ExtractedFieldFact          `json:"facts"`
	UnextractedFields      []string                      `json:"unextractedFields,omitempty"`
	ProposedChanges        *ExtractionStagedProposal     `json:"proposedChanges,omitempty"`
	PreviewNormalizedBatch *IngestNormalizedBatchRequest `json:"previewNormalizedBatch,omitempty"`
	DryRun                 bool                          `json:"dryRun,omitempty"`
	Notes                  string                        `json:"notes,omitempty"`
	ActorEntityID          string                        `json:"actorEntityId,omitempty"`
	SourceDocID            string                        `json:"sourceDocId,omitempty"`
	ProposalID             string                        `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes IntakeDocumentExtractionRequest, rejecting
// unknown fields (including raw binary/base64 attachment fields), nulls, and
// credential/secret material.
func (r *IntakeDocumentExtractionRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                     string                        `json:"id"`
		EffectiveAt            *string                       `json:"effectiveAt,omitempty"`
		ExpectedRevision       *Revision                     `json:"expectedRevision,omitempty"`
		DocumentRefID          string                        `json:"documentRefId"`
		DocumentProfile        ExtractionDocumentProfile     `json:"documentProfile"`
		DataSourceID           *string                       `json:"dataSourceId,omitempty"`
		ExtractionMethod       EvidenceExtractionMethod      `json:"extractionMethod"`
		ExtractionAgent        string                        `json:"extractionAgent"`
		Completeness           IntakeCompleteness            `json:"completeness"`
		ObservedAt             string                        `json:"observedAt"`
		Facts                  json.RawMessage               `json:"facts"`
		UnextractedFields      json.RawMessage               `json:"unextractedFields,omitempty"`
		ProposedChanges        *ExtractionStagedProposal     `json:"proposedChanges,omitempty"`
		PreviewNormalizedBatch *IngestNormalizedBatchRequest `json:"previewNormalizedBatch,omitempty"`
		DryRun                 bool                          `json:"dryRun,omitempty"`
		Notes                  *string                       `json:"notes,omitempty"`
		ActorEntityID          *string                       `json:"actorEntityId,omitempty"`
		SourceDocID            *string                       `json:"sourceDocId,omitempty"`
		ProposalID             *string                       `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	effectiveAt, err := decodeOptionalNonblankString("effectiveAt", wire.EffectiveAt)
	if err != nil {
		return err
	}
	expectedRev, err := decodeOptionalRevision("expectedRevision", wire.ExpectedRevision)
	if err != nil {
		return err
	}
	dataSourceID, err := decodeOptionalNonblankString("dataSourceId", wire.DataSourceID)
	if err != nil {
		return err
	}
	facts, err := decodeStrictObjectSlice[ExtractedFieldFact](wire.Facts)
	if err != nil {
		return contractjson.At("facts", err)
	}
	unextracted, err := decodeStrictStringSlice(wire.UnextractedFields)
	if err != nil {
		return contractjson.At("unextractedFields", err)
	}
	notes, err := decodeOptionalNonblankString("notes", wire.Notes)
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
	decoded := IntakeDocumentExtractionRequest{
		ID:                     wire.ID,
		EffectiveAt:            effectiveAt,
		ExpectedRevision:       expectedRev,
		DocumentRefID:          wire.DocumentRefID,
		DocumentProfile:        wire.DocumentProfile,
		DataSourceID:           dataSourceID,
		ExtractionMethod:       wire.ExtractionMethod,
		ExtractionAgent:        wire.ExtractionAgent,
		Completeness:           wire.Completeness,
		ObservedAt:             wire.ObservedAt,
		Facts:                  facts,
		UnextractedFields:      unextracted,
		ProposedChanges:        wire.ProposedChanges,
		PreviewNormalizedBatch: wire.PreviewNormalizedBatch,
		DryRun:                 wire.DryRun,
		Notes:                  notes,
		ActorEntityID:          actorID,
		SourceDocID:            sourceDocID,
		ProposalID:             proposalID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks IntakeDocumentExtractionRequest invariants without mutating r.
func (r IntakeDocumentExtractionRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a deep-cloned normalized copy.
func (r IntakeDocumentExtractionRequest) Canonical() (IntakeDocumentExtractionRequest, error) {
	if err := ValidateExtractionIntakeID(r.ID); err != nil {
		return IntakeDocumentExtractionRequest{}, contractjson.At("id", err)
	}
	if r.EffectiveAt != "" {
		if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
			return IntakeDocumentExtractionRequest{}, contractjson.At("effectiveAt", err)
		}
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return IntakeDocumentExtractionRequest{}, contractjson.At("expectedRevision", contractjson.Invalid(err))
		}
	}
	if err := ValidateDocumentID(r.DocumentRefID); err != nil {
		return IntakeDocumentExtractionRequest{}, contractjson.At("documentRefId", err)
	}
	if err := ValidateNoCredentialMaterial("documentRefId", r.DocumentRefID); err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	if !r.DocumentProfile.IsValid() {
		return IntakeDocumentExtractionRequest{}, contractjson.At("documentProfile", errors.New("documentProfile must be one of the 8 supported C11 document profiles"))
	}
	if r.DataSourceID != "" {
		if err := ValidateDataSourceID(r.DataSourceID); err != nil {
			return IntakeDocumentExtractionRequest{}, contractjson.At("dataSourceId", err)
		}
	}
	if !r.ExtractionMethod.AllowsIntake() {
		return IntakeDocumentExtractionRequest{}, contractjson.At("extractionMethod", errors.New("extractionMethod must be structured_parser, ocr_extraction, llm_extraction, hybrid_extraction, or manual_entry"))
	}
	agent, err := normalizeBoundedSingleLine("extractionAgent", r.ExtractionAgent, EvidenceMaxExtractionAgentBytes)
	if err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	if err := ValidateNoCredentialMaterial("extractionAgent", agent); err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	if !r.Completeness.IsValid() {
		return IntakeDocumentExtractionRequest{}, contractjson.At("completeness", errors.New("completeness must be partial or complete"))
	}
	if _, err := ValidateDocumentUTCInstant(r.ObservedAt); err != nil {
		return IntakeDocumentExtractionRequest{}, contractjson.At("observedAt", err)
	}
	if len(r.Facts) < ExtractionIntakeMinFacts {
		return IntakeDocumentExtractionRequest{}, contractjson.At("facts", errors.New("facts must contain between 1 and 500 extracted facts"))
	}
	if len(r.Facts) > ExtractionIntakeMaxFacts {
		return IntakeDocumentExtractionRequest{}, contractjson.At("facts", fmt.Errorf("facts exceeds maximum of %d entries", ExtractionIntakeMaxFacts))
	}
	factsOut := make([]ExtractedFieldFact, 0, len(r.Facts))
	for i, fact := range r.Facts {
		cf, err := fact.Canonical()
		if err != nil {
			return IntakeDocumentExtractionRequest{}, contractjson.At("facts", contractjson.At(strconv.Itoa(i), err))
		}
		factsOut = append(factsOut, cf)
	}
	unextracted, err := canonicalizeEvidenceFieldPaths("unextractedFields", r.UnextractedFields, ExtractionIntakeMaxUnextracted)
	if err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	var proposedOut *ExtractionStagedProposal
	if r.ProposedChanges != nil {
		cp, err := r.ProposedChanges.Canonical()
		if err != nil {
			return IntakeDocumentExtractionRequest{}, contractjson.At("proposedChanges", err)
		}
		proposedOut = &cp
	}
	var previewOut *IngestNormalizedBatchRequest
	if r.PreviewNormalizedBatch != nil {
		if err := r.PreviewNormalizedBatch.Validate(); err != nil {
			return IntakeDocumentExtractionRequest{}, contractjson.At("previewNormalizedBatch", err)
		}
		cb := *r.PreviewNormalizedBatch
		cb.DryRun = true
		previewOut = &cb
	}
	if err := validateBoundedMultilineNote("notes", r.Notes, EvidenceMaxNoteBytes); err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	return IntakeDocumentExtractionRequest{
		ID:                     r.ID,
		EffectiveAt:            r.EffectiveAt,
		ExpectedRevision:       r.ExpectedRevision,
		DocumentRefID:          r.DocumentRefID,
		DocumentProfile:        r.DocumentProfile,
		DataSourceID:           r.DataSourceID,
		ExtractionMethod:       r.ExtractionMethod,
		ExtractionAgent:        agent,
		Completeness:           r.Completeness,
		ObservedAt:             r.ObservedAt,
		Facts:                  slices.Clip(factsOut),
		UnextractedFields:      unextracted,
		ProposedChanges:        proposedOut,
		PreviewNormalizedBatch: previewOut,
		DryRun:                 r.DryRun,
		Notes:                  r.Notes,
		ActorEntityID:          r.ActorEntityID,
		SourceDocID:            r.SourceDocID,
		ProposalID:             r.ProposalID,
	}, nil
}

// IntakeDocumentExtractionResult is returned by IntakeDocumentExtraction.
type IntakeDocumentExtractionResult struct {
	Status               ExtractionIntakeStatus              `json:"status"`
	DryRun               bool                                `json:"dryRun"`
	Intake               VersionedEnvelope[ExtractionIntake] `json:"intake"`
	CreatedEvidenceRefs  []VersionedEnvelope[EvidenceRef]    `json:"createdEvidenceRefs"`
	ReusedEvidenceIDs    []string                            `json:"reusedEvidenceIds,omitempty"`
	CreatedEvidenceCount int                                 `json:"createdEvidenceCount"`
	DuplicateFactCount   int                                 `json:"duplicateFactCount"`
	ConflictDetected     bool                                `json:"conflictDetected"`
	ConflictCount        int                                 `json:"conflictCount"`
	Conflicts            []EvidenceFieldAssessment           `json:"conflicts"`
	StagedProposal       *StageChangeProposalResult          `json:"stagedProposal,omitempty"`
	NormalizedPreview    *IngestNormalizedBatchResult        `json:"normalizedPreview,omitempty"`
	Warnings             []string                            `json:"warnings,omitempty"`
}

// UnmarshalJSON strictly decodes IntakeDocumentExtractionResult.
func (r *IntakeDocumentExtractionResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Status               ExtractionIntakeStatus       `json:"status"`
		DryRun               bool                         `json:"dryRun"`
		Intake               json.RawMessage              `json:"intake"`
		CreatedEvidenceRefs  json.RawMessage              `json:"createdEvidenceRefs"`
		ReusedEvidenceIDs    json.RawMessage              `json:"reusedEvidenceIds,omitempty"`
		CreatedEvidenceCount int                          `json:"createdEvidenceCount"`
		DuplicateFactCount   int                          `json:"duplicateFactCount"`
		ConflictDetected     bool                         `json:"conflictDetected"`
		ConflictCount        int                          `json:"conflictCount"`
		Conflicts            json.RawMessage              `json:"conflicts"`
		StagedProposal       *StageChangeProposalResult   `json:"stagedProposal,omitempty"`
		NormalizedPreview    *IngestNormalizedBatchResult `json:"normalizedPreview,omitempty"`
		Warnings             json.RawMessage              `json:"warnings,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	intake, err := decodeStrictVersionedEnvelope[ExtractionIntake](wire.Intake)
	if err != nil {
		return contractjson.At("intake", err)
	}
	createdRefs, err := decodeStrictVersionedEnvelopeSlice[EvidenceRef](wire.CreatedEvidenceRefs)
	if err != nil {
		return contractjson.At("createdEvidenceRefs", err)
	}
	reusedIDs, err := decodeStrictStringSlice(wire.ReusedEvidenceIDs)
	if err != nil {
		return contractjson.At("reusedEvidenceIds", err)
	}
	conflicts, err := decodeStrictObjectSlice[EvidenceFieldAssessment](wire.Conflicts)
	if err != nil {
		return contractjson.At("conflicts", err)
	}
	warnings, err := decodeStrictStringSlice(wire.Warnings)
	if err != nil {
		return contractjson.At("warnings", err)
	}
	*r = IntakeDocumentExtractionResult{
		Status:               wire.Status,
		DryRun:               wire.DryRun,
		Intake:               intake,
		CreatedEvidenceRefs:  createdRefs,
		ReusedEvidenceIDs:    reusedIDs,
		CreatedEvidenceCount: wire.CreatedEvidenceCount,
		DuplicateFactCount:   wire.DuplicateFactCount,
		ConflictDetected:     wire.ConflictDetected,
		ConflictCount:        wire.ConflictCount,
		Conflicts:            conflicts,
		StagedProposal:       wire.StagedProposal,
		NormalizedPreview:    wire.NormalizedPreview,
		Warnings:             warnings,
	}
	return nil
}

// 9. get-extraction-intake

// GetExtractionIntakeRequest fetches an ExtractionIntake envelope by ID,
// optionally evaluated bi-temporally as of civil date AsOf.
type GetExtractionIntakeRequest struct {
	ID   string `json:"id"`
	AsOf string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetExtractionIntakeRequest.
func (r *GetExtractionIntakeRequest) UnmarshalJSON(raw []byte) error {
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
	decoded := GetExtractionIntakeRequest{ID: wire.ID, AsOf: asOf}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks GetExtractionIntakeRequest invariants.
func (r GetExtractionIntakeRequest) Validate() error {
	if err := ValidateExtractionIntakeID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// 10. list-extraction-intakes

// ListExtractionIntakesRequest lists ExtractionIntake envelopes filtered
// conjunctively by optional documentRefId, documentProfile, dataSourceId,
// completeness, and bi-temporal asOf date.
type ListExtractionIntakesRequest struct {
	DocumentRefID   string                    `json:"documentRefId,omitempty"`
	DocumentProfile ExtractionDocumentProfile `json:"documentProfile,omitempty"`
	DataSourceID    string                    `json:"dataSourceId,omitempty"`
	Completeness    IntakeCompleteness        `json:"completeness,omitempty"`
	AsOf            string                    `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes ListExtractionIntakesRequest.
func (r *ListExtractionIntakesRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		DocumentRefID   *string                    `json:"documentRefId,omitempty"`
		DocumentProfile *ExtractionDocumentProfile `json:"documentProfile,omitempty"`
		DataSourceID    *string                    `json:"dataSourceId,omitempty"`
		Completeness    *IntakeCompleteness        `json:"completeness,omitempty"`
		AsOf            *string                    `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	docRefID, err := decodeOptionalNonblankString("documentRefId", wire.DocumentRefID)
	if err != nil {
		return err
	}
	var profile ExtractionDocumentProfile
	if wire.DocumentProfile != nil {
		if strings.TrimSpace(string(*wire.DocumentProfile)) == "" {
			return contractjson.At("documentProfile", errors.New("documentProfile must be nonblank when supplied"))
		}
		profile = *wire.DocumentProfile
	}
	dataSourceID, err := decodeOptionalNonblankString("dataSourceId", wire.DataSourceID)
	if err != nil {
		return err
	}
	var completeness IntakeCompleteness
	if wire.Completeness != nil {
		if strings.TrimSpace(string(*wire.Completeness)) == "" {
			return contractjson.At("completeness", errors.New("completeness must be nonblank when supplied"))
		}
		completeness = *wire.Completeness
	}
	asOf, err := decodeOptionalNonblankString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	decoded := ListExtractionIntakesRequest{
		DocumentRefID:   docRefID,
		DocumentProfile: profile,
		DataSourceID:    dataSourceID,
		Completeness:    completeness,
		AsOf:            asOf,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks ListExtractionIntakesRequest invariants.
func (r ListExtractionIntakesRequest) Validate() error {
	if r.DocumentRefID != "" {
		if err := ValidateDocumentID(r.DocumentRefID); err != nil {
			return contractjson.At("documentRefId", err)
		}
		if err := ValidateNoCredentialMaterial("documentRefId", r.DocumentRefID); err != nil {
			return err
		}
	}
	if r.DocumentProfile != "" && !r.DocumentProfile.IsValid() {
		return contractjson.At("documentProfile", errors.New("documentProfile must be one of the 8 supported C11 document profiles"))
	}
	if r.DataSourceID != "" {
		if err := ValidateDataSourceID(r.DataSourceID); err != nil {
			return contractjson.At("dataSourceId", err)
		}
	}
	if r.Completeness != "" && !r.Completeness.IsValid() {
		return contractjson.At("completeness", errors.New("completeness must be partial or complete"))
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}
