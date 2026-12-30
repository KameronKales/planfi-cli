package planning

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// MissingEvidencePriority ranks missing-evidence discovery findings.
type MissingEvidencePriority string

const (
	MissingEvidencePriorityCritical MissingEvidencePriority = "critical"
	MissingEvidencePriorityHigh     MissingEvidencePriority = "high"
	MissingEvidencePriorityMedium   MissingEvidencePriority = "medium"
	MissingEvidencePriorityLow      MissingEvidencePriority = "low"
)

// IsValid reports whether p is critical, high, medium, or low.
func (p MissingEvidencePriority) IsValid() bool {
	switch p {
	case MissingEvidencePriorityCritical,
		MissingEvidencePriorityHigh,
		MissingEvidencePriorityMedium,
		MissingEvidencePriorityLow:
		return true
	default:
		return false
	}
}

// Rank returns the deterministic sort order (1 = critical .. 4 = low).
func (p MissingEvidencePriority) Rank() int {
	switch p {
	case MissingEvidencePriorityCritical:
		return 1
	case MissingEvidencePriorityHigh:
		return 2
	case MissingEvidencePriorityMedium:
		return 3
	case MissingEvidencePriorityLow:
		return 4
	default:
		return 99
	}
}

// String returns the canonical wire value for p.
func (p MissingEvidencePriority) String() string { return string(p) }

// MissingEvidenceCode classifies each finding returned by DiscoverMissingEvidence.
type MissingEvidenceCode string

const (
	MissingEvidenceCodeMissing             MissingEvidenceCode = "missing_evidence"
	MissingEvidenceCodeUnverifiedReview    MissingEvidenceCode = "unverified_extraction_requires_review"
	MissingEvidenceCodeConflictingResolve  MissingEvidenceCode = "conflicting_evidence_requires_resolution"
	MissingEvidenceCodeDocumentChanged     MissingEvidenceCode = "source_document_changed"
	MissingEvidenceCodeStaleSourceCoverage MissingEvidenceCode = "stale_source_coverage"
)

// IsValid reports whether c is a canonical MissingEvidenceCode.
func (c MissingEvidenceCode) IsValid() bool {
	switch c {
	case MissingEvidenceCodeMissing,
		MissingEvidenceCodeUnverifiedReview,
		MissingEvidenceCodeConflictingResolve,
		MissingEvidenceCodeDocumentChanged,
		MissingEvidenceCodeStaleSourceCoverage:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for c.
func (c MissingEvidenceCode) String() string { return string(c) }

// 11. discover-missing-evidence

// DiscoverMissingEvidenceRequest queries missing, unverified, conflicting, or
// stale financial facts across up to 6 household planning scopes as of AsOf.
type DiscoverMissingEvidenceRequest struct {
	AsOf       string              `json:"asOf"`
	Scopes     []EvidenceScope     `json:"scopes,omitempty"`
	TargetRefs []EvidenceTargetRef `json:"targetRefs,omitempty"`
}

// UnmarshalJSON strictly decodes DiscoverMissingEvidenceRequest.
func (r *DiscoverMissingEvidenceRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf       string          `json:"asOf"`
		Scopes     json.RawMessage `json:"scopes,omitempty"`
		TargetRefs json.RawMessage `json:"targetRefs,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	scopeStrings, err := decodeStrictStringSlice(wire.Scopes)
	if err != nil {
		return contractjson.At("scopes", err)
	}
	var scopes []EvidenceScope
	if len(scopeStrings) > 0 {
		scopes = make([]EvidenceScope, len(scopeStrings))
		for i, s := range scopeStrings {
			scopes[i] = EvidenceScope(s)
		}
	}
	targetRefs, err := decodeStrictSlice[EvidenceTargetRef](wire.TargetRefs)
	if err != nil {
		return contractjson.At("targetRefs", err)
	}
	decoded := DiscoverMissingEvidenceRequest{
		AsOf:       wire.AsOf,
		Scopes:     scopes,
		TargetRefs: targetRefs,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks DiscoverMissingEvidenceRequest invariants without mutating r.
func (r DiscoverMissingEvidenceRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Scopes and TargetRefs sorted
// canonically.
func (r DiscoverMissingEvidenceRequest) Canonical() (DiscoverMissingEvidenceRequest, error) {
	if err := validateDocumentCivilDate(r.AsOf); err != nil {
		return DiscoverMissingEvidenceRequest{}, contractjson.At("asOf", err)
	}
	var scopesOut []EvidenceScope
	if len(r.Scopes) > 0 {
		seen := make(map[EvidenceScope]struct{}, len(r.Scopes))
		scopesOut = make([]EvidenceScope, 0, len(r.Scopes))
		for i, sc := range r.Scopes {
			if !sc.IsValid() {
				return DiscoverMissingEvidenceRequest{}, contractjson.At("scopes", contractjson.At(strconv.Itoa(i), errors.New("scope must be estate_ownership, insurance_risk, real_estate_debt, retirement_tax, cash_ingestion, or payroll_income")))
			}
			if _, dup := seen[sc]; dup {
				return DiscoverMissingEvidenceRequest{}, contractjson.At("scopes", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate scope %q", sc)))
			}
			seen[sc] = struct{}{}
			scopesOut = append(scopesOut, sc)
		}
		slices.Sort(scopesOut)
	}
	targetRefs, err := canonicalizeEvidenceTargetRefs("targetRefs", r.TargetRefs, EvidenceDiscoverMaxTargets)
	if err != nil {
		return DiscoverMissingEvidenceRequest{}, err
	}
	return DiscoverMissingEvidenceRequest{
		AsOf:       r.AsOf,
		Scopes:     slices.Clip(scopesOut),
		TargetRefs: targetRefs,
	}, nil
}

// MissingEvidenceSummary aggregates finding counts for DiscoverMissingEvidenceResult.
type MissingEvidenceSummary struct {
	TotalItems                 int `json:"totalItems"`
	MissingCount               int `json:"missingCount"`
	UnverifiedCount            int `json:"unverifiedCount"`
	ConflictingCount           int `json:"conflictingCount"`
	StaleCount                 int `json:"staleCount"`
	HumanApprovalRequiredCount int `json:"humanApprovalRequiredCount"`
}

// UnmarshalJSON strictly decodes MissingEvidenceSummary.
func (s *MissingEvidenceSummary) UnmarshalJSON(raw []byte) error {
	type wire MissingEvidenceSummary
	return contractjson.Object(raw, (*wire)(s))
}

// MissingEvidenceItem describes one structured missing, unverified, conflicting,
// or stale financial fact returned by DiscoverMissingEvidence. Local document
// URIs and advisor contact PII are strictly omitted.
type MissingEvidenceItem struct {
	Code                    MissingEvidenceCode         `json:"code"`
	Priority                MissingEvidencePriority     `json:"priority"`
	Scope                   EvidenceScope               `json:"scope"`
	TargetRef               EvidenceTargetRef           `json:"targetRef"`
	FieldPath               string                      `json:"fieldPath"`
	CurrentState            EffectiveEvidenceState      `json:"currentState"`
	FactDescription         string                      `json:"factDescription"`
	WhyRequired             string                      `json:"whyRequired"`
	AffectedCalculations    []string                    `json:"affectedCalculations"`
	CandidateProfiles       []ExtractionDocumentProfile `json:"candidateProfiles,omitempty"`
	CandidateDocumentRefIDs []string                    `json:"candidateDocumentRefIds,omitempty"`
	CandidateDataSourceIDs  []string                    `json:"candidateDataSourceIds,omitempty"`
	ExistingEvidenceIDs     []string                    `json:"existingEvidenceIds,omitempty"`
	RequiresVerification    bool                        `json:"requiresVerification"`
	RequiresHumanApproval   bool                        `json:"requiresHumanApproval"`
	SuggestedAction         string                      `json:"suggestedAction"`
}

// UnmarshalJSON strictly decodes MissingEvidenceItem.
func (item *MissingEvidenceItem) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Code                    MissingEvidenceCode     `json:"code"`
		Priority                MissingEvidencePriority `json:"priority"`
		Scope                   EvidenceScope           `json:"scope"`
		TargetRef               EvidenceTargetRef       `json:"targetRef"`
		FieldPath               string                  `json:"fieldPath"`
		CurrentState            EffectiveEvidenceState  `json:"currentState"`
		FactDescription         string                  `json:"factDescription"`
		WhyRequired             string                  `json:"whyRequired"`
		AffectedCalculations    json.RawMessage         `json:"affectedCalculations"`
		CandidateProfiles       json.RawMessage         `json:"candidateProfiles,omitempty"`
		CandidateDocumentRefIDs json.RawMessage         `json:"candidateDocumentRefIds,omitempty"`
		CandidateDataSourceIDs  json.RawMessage         `json:"candidateDataSourceIds,omitempty"`
		ExistingEvidenceIDs     json.RawMessage         `json:"existingEvidenceIds,omitempty"`
		RequiresVerification    bool                    `json:"requiresVerification"`
		RequiresHumanApproval   bool                    `json:"requiresHumanApproval"`
		SuggestedAction         string                  `json:"suggestedAction"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	affectedCalcs, err := decodeStrictStringSlice(wire.AffectedCalculations)
	if err != nil {
		return contractjson.At("affectedCalculations", err)
	}
	profileStrings, err := decodeStrictStringSlice(wire.CandidateProfiles)
	if err != nil {
		return contractjson.At("candidateProfiles", err)
	}
	var profiles []ExtractionDocumentProfile
	if len(profileStrings) > 0 {
		profiles = make([]ExtractionDocumentProfile, len(profileStrings))
		for i, p := range profileStrings {
			profiles[i] = ExtractionDocumentProfile(p)
		}
	}
	docIDs, err := decodeStrictStringSlice(wire.CandidateDocumentRefIDs)
	if err != nil {
		return contractjson.At("candidateDocumentRefIds", err)
	}
	sourceIDs, err := decodeStrictStringSlice(wire.CandidateDataSourceIDs)
	if err != nil {
		return contractjson.At("candidateDataSourceIds", err)
	}
	evIDs, err := decodeStrictStringSlice(wire.ExistingEvidenceIDs)
	if err != nil {
		return contractjson.At("existingEvidenceIds", err)
	}
	*item = MissingEvidenceItem{
		Code:                    wire.Code,
		Priority:                wire.Priority,
		Scope:                   wire.Scope,
		TargetRef:               wire.TargetRef,
		FieldPath:               wire.FieldPath,
		CurrentState:            wire.CurrentState,
		FactDescription:         wire.FactDescription,
		WhyRequired:             wire.WhyRequired,
		AffectedCalculations:    affectedCalcs,
		CandidateProfiles:       profiles,
		CandidateDocumentRefIDs: docIDs,
		CandidateDataSourceIDs:  sourceIDs,
		ExistingEvidenceIDs:     evIDs,
		RequiresVerification:    wire.RequiresVerification,
		RequiresHumanApproval:   wire.RequiresHumanApproval,
		SuggestedAction:         wire.SuggestedAction,
	}
	return nil
}

// Validate checks MissingEvidenceItem invariants including strict credential
// hygiene across all free-text description fields.
func (item MissingEvidenceItem) Validate() error {
	if !item.Code.IsValid() {
		return contractjson.At("code", errors.New("code must be a canonical MissingEvidenceCode"))
	}
	if !item.Priority.IsValid() {
		return contractjson.At("priority", errors.New("priority must be critical, high, medium, or low"))
	}
	if !item.Scope.IsValid() {
		return contractjson.At("scope", errors.New("scope must be a canonical EvidenceScope"))
	}
	if _, err := ParseEvidenceTargetRef(string(item.TargetRef)); err != nil {
		return contractjson.At("targetRef", err)
	}
	if err := ValidateEvidenceFieldPath(item.FieldPath); err != nil {
		return contractjson.At("fieldPath", err)
	}
	if !item.CurrentState.IsValid() {
		return contractjson.At("currentState", errors.New("currentState must be a canonical EffectiveEvidenceState"))
	}
	if _, err := normalizeBoundedSingleLine("factDescription", item.FactDescription, EvidenceMaxNoteBytes); err != nil {
		return err
	}
	if err := ValidateNoCredentialMaterial("factDescription", item.FactDescription); err != nil {
		return err
	}
	if _, err := normalizeBoundedSingleLine("whyRequired", item.WhyRequired, EvidenceMaxNoteBytes); err != nil {
		return err
	}
	if err := ValidateNoCredentialMaterial("whyRequired", item.WhyRequired); err != nil {
		return err
	}
	if _, err := normalizeBoundedSingleLine("suggestedAction", item.SuggestedAction, EvidenceMaxNoteBytes); err != nil {
		return err
	}
	if err := ValidateNoCredentialMaterial("suggestedAction", item.SuggestedAction); err != nil {
		return err
	}
	return nil
}

// (priorityRank, scope, targetRef, fieldPath, code).
func SortMissingEvidenceItems(items []MissingEvidenceItem) {
	slices.SortFunc(items, func(a, b MissingEvidenceItem) int {
		if c := cmp.Compare(a.Priority.Rank(), b.Priority.Rank()); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.Scope), string(b.Scope)); c != 0 {
			return c
		}
		if c := CompareEvidenceTargetRef(a.TargetRef, b.TargetRef); c != 0 {
			return c
		}
		if c := strings.Compare(a.FieldPath, b.FieldPath); c != 0 {
			return c
		}
		return strings.Compare(string(a.Code), string(b.Code))
	})
}

// DiscoverMissingEvidenceResult is returned by DiscoverMissingEvidence.
type DiscoverMissingEvidenceResult struct {
	AsOf     string                 `json:"asOf"`
	Complete bool                   `json:"complete"`
	Summary  MissingEvidenceSummary `json:"summary"`
	Items    []MissingEvidenceItem  `json:"items"`
}

// UnmarshalJSON strictly decodes DiscoverMissingEvidenceResult.
func (r *DiscoverMissingEvidenceResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf     string                 `json:"asOf"`
		Complete bool                   `json:"complete"`
		Summary  MissingEvidenceSummary `json:"summary"`
		Items    json.RawMessage        `json:"items"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	items, err := decodeStrictObjectSlice[MissingEvidenceItem](wire.Items)
	if err != nil {
		return contractjson.At("items", err)
	}
	*r = DiscoverMissingEvidenceResult{
		AsOf:     wire.AsOf,
		Complete: wire.Complete,
		Summary:  wire.Summary,
		Items:    items,
	}
	return nil
}
