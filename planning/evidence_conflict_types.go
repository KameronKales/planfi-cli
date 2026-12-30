package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// EvidenceConflictStatus summarizes the conflict state of a field assessment.
type EvidenceConflictStatus string

const (
	EvidenceConflictStatusNone                  EvidenceConflictStatus = "none"
	EvidenceConflictStatusCorroborated          EvidenceConflictStatus = "corroborated"
	EvidenceConflictStatusAuthorityResolvable   EvidenceConflictStatus = "authority_resolvable"
	EvidenceConflictStatusHumanApprovalRequired EvidenceConflictStatus = "human_approval_required"
)

// IsValid reports whether s is a canonical EvidenceConflictStatus.
func (s EvidenceConflictStatus) IsValid() bool {
	switch s {
	case EvidenceConflictStatusNone,
		EvidenceConflictStatusCorroborated,
		EvidenceConflictStatusAuthorityResolvable,
		EvidenceConflictStatusHumanApprovalRequired:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for s.
func (s EvidenceConflictStatus) String() string { return string(s) }

// EvidenceConflictCode classifies why a field assessment is flagged.
type EvidenceConflictCode string

const (
	EvidenceConflictCodeValueDisagreement          EvidenceConflictCode = "value_disagreement"
	EvidenceConflictCodeUnverifiedPendingSupersede EvidenceConflictCode = "unverified_pending_supersession"
	EvidenceConflictCodeDocumentDigestDrift        EvidenceConflictCode = "document_digest_drift"
)

// IsValid reports whether c is a canonical EvidenceConflictCode.
func (c EvidenceConflictCode) IsValid() bool {
	switch c {
	case EvidenceConflictCodeValueDisagreement,
		EvidenceConflictCodeUnverifiedPendingSupersede,
		EvidenceConflictCodeDocumentDigestDrift:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for c.
func (c EvidenceConflictCode) String() string { return string(c) }

// EvidenceResolutionPolicy selects how ResolveEvidenceConflict resolves a conflict.
type EvidenceResolutionPolicy string

const (
	EvidenceResolutionPolicyAuthorityPrecedence EvidenceResolutionPolicy = "authority_precedence"
	EvidenceResolutionPolicyHumanApproval       EvidenceResolutionPolicy = "human_approval"
)

// IsValid reports whether p is authority_precedence or human_approval.
func (p EvidenceResolutionPolicy) IsValid() bool {
	return p == EvidenceResolutionPolicyAuthorityPrecedence || p == EvidenceResolutionPolicyHumanApproval
}

// String returns the canonical wire value for p.
func (p EvidenceResolutionPolicy) String() string { return string(p) }

// EvidenceLoserAction selects the terminal lifecycle state applied to losing
// observations in ResolveEvidenceConflict.
type EvidenceLoserAction string

const (
	EvidenceLoserActionSuperseded EvidenceLoserAction = "superseded"
	EvidenceLoserActionRejected   EvidenceLoserAction = "rejected"
)

// IsValid reports whether a is superseded or rejected.
func (a EvidenceLoserAction) IsValid() bool {
	return a == EvidenceLoserActionSuperseded || a == EvidenceLoserActionRejected
}

// String returns the canonical wire value for a.
func (a EvidenceLoserAction) String() string { return string(a) }

// 6. assess-evidence-conflicts

// AssessEvidenceConflictsRequest evaluates active evidence quality states,
// multi-source disagreements, and DocumentRef.SHA256 drift as of AsOf.
type AssessEvidenceConflictsRequest struct {
	AsOf                 string              `json:"asOf"`
	TargetRefs           []EvidenceTargetRef `json:"targetRefs,omitempty"`
	FieldPaths           []string            `json:"fieldPaths,omitempty"`
	IncludeSourceRecords *bool               `json:"includeSourceRecords,omitempty"`
	OnlyConflicts        bool                `json:"onlyConflicts,omitempty"`
}

// EffectiveIncludeSourceRecords returns true when IncludeSourceRecords is nil
// or true, matching the AC-2 default.
func (r AssessEvidenceConflictsRequest) EffectiveIncludeSourceRecords() bool {
	return r.IncludeSourceRecords == nil || *r.IncludeSourceRecords
}

// UnmarshalJSON strictly decodes AssessEvidenceConflictsRequest.
func (r *AssessEvidenceConflictsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                 string          `json:"asOf"`
		TargetRefs           json.RawMessage `json:"targetRefs,omitempty"`
		FieldPaths           json.RawMessage `json:"fieldPaths,omitempty"`
		IncludeSourceRecords *bool           `json:"includeSourceRecords,omitempty"`
		OnlyConflicts        bool            `json:"onlyConflicts,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	targetRefs, err := decodeStrictSlice[EvidenceTargetRef](wire.TargetRefs)
	if err != nil {
		return contractjson.At("targetRefs", err)
	}
	fieldPaths, err := decodeStrictStringSlice(wire.FieldPaths)
	if err != nil {
		return contractjson.At("fieldPaths", err)
	}
	decoded := AssessEvidenceConflictsRequest{
		AsOf:                 wire.AsOf,
		TargetRefs:           targetRefs,
		FieldPaths:           fieldPaths,
		IncludeSourceRecords: wire.IncludeSourceRecords,
		OnlyConflicts:        wire.OnlyConflicts,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks AssessEvidenceConflictsRequest invariants without mutating r.
func (r AssessEvidenceConflictsRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with TargetRefs and FieldPaths
// sorted canonically.
func (r AssessEvidenceConflictsRequest) Canonical() (AssessEvidenceConflictsRequest, error) {
	if err := validateDocumentCivilDate(r.AsOf); err != nil {
		return AssessEvidenceConflictsRequest{}, contractjson.At("asOf", err)
	}
	targetRefs, err := canonicalizeEvidenceTargetRefs("targetRefs", r.TargetRefs, EvidenceConflictMaxTargets)
	if err != nil {
		return AssessEvidenceConflictsRequest{}, err
	}
	fieldPaths, err := canonicalizeEvidenceFieldPaths("fieldPaths", r.FieldPaths, EvidenceConflictMaxFieldPaths)
	if err != nil {
		return AssessEvidenceConflictsRequest{}, err
	}
	var inc *bool
	if r.IncludeSourceRecords != nil {
		v := *r.IncludeSourceRecords
		inc = &v
	}
	return AssessEvidenceConflictsRequest{
		AsOf:                 r.AsOf,
		TargetRefs:           targetRefs,
		FieldPaths:           fieldPaths,
		IncludeSourceRecords: inc,
		OnlyConflicts:        r.OnlyConflicts,
	}, nil
}

// EvidenceFieldObservation describes one active observation (either a stored
// EvidenceRef or a read-only A1 SourceRecord.FieldProvenance projection)
// participating in a field assessment.
type EvidenceFieldObservation struct {
	EvidenceID          string                     `json:"evidenceId"`
	Revision            Revision                   `json:"revision,omitempty"`
	CanonicalValue      string                     `json:"canonicalValue"`
	Value               *EvidenceValue             `json:"value,omitempty"`
	EffectiveDate       string                     `json:"effectiveDate"`
	ObservedAt          string                     `json:"observedAt"`
	ExtractionMethod    EvidenceExtractionMethod   `json:"extractionMethod"`
	QualityState        EvidenceQualityState       `json:"qualityState"`
	VerificationStatus  EvidenceVerificationStatus `json:"verificationStatus"`
	DocumentRefID       string                     `json:"documentRefId,omitempty"`
	DataSourceID        string                     `json:"dataSourceId,omitempty"`
	DataSourceDomain    DataSourceDomain           `json:"dataSourceDomain,omitempty"`
	SourceRecordID      string                     `json:"sourceRecordId,omitempty"`
	AuthorityRank       *int                       `json:"authorityRank,omitempty"`
	ModelConfidenceBps  *int                       `json:"modelConfidenceBps,omitempty"`
	PrecedenceTier      int                        `json:"precedenceTier"`
	DocumentDigestDrift bool                       `json:"documentDigestDrift,omitempty"`
	ProjectedFromSource bool                       `json:"projectedFromSource,omitempty"`
}

// UnmarshalJSON strictly decodes EvidenceFieldObservation.
func (o *EvidenceFieldObservation) UnmarshalJSON(raw []byte) error {
	var wire struct {
		EvidenceID          string                     `json:"evidenceId"`
		Revision            *Revision                  `json:"revision,omitempty"`
		CanonicalValue      string                     `json:"canonicalValue"`
		Value               *EvidenceValue             `json:"value,omitempty"`
		EffectiveDate       string                     `json:"effectiveDate"`
		ObservedAt          string                     `json:"observedAt"`
		ExtractionMethod    EvidenceExtractionMethod   `json:"extractionMethod"`
		QualityState        EvidenceQualityState       `json:"qualityState"`
		VerificationStatus  EvidenceVerificationStatus `json:"verificationStatus"`
		DocumentRefID       *string                    `json:"documentRefId,omitempty"`
		DataSourceID        *string                    `json:"dataSourceId,omitempty"`
		DataSourceDomain    *DataSourceDomain          `json:"dataSourceDomain,omitempty"`
		SourceRecordID      *string                    `json:"sourceRecordId,omitempty"`
		AuthorityRank       *int                       `json:"authorityRank,omitempty"`
		ModelConfidenceBps  *int                       `json:"modelConfidenceBps,omitempty"`
		PrecedenceTier      int                        `json:"precedenceTier"`
		DocumentDigestDrift bool                       `json:"documentDigestDrift,omitempty"`
		ProjectedFromSource bool                       `json:"projectedFromSource,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	rev, err := decodeOptionalRevision("revision", wire.Revision)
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
	var domain DataSourceDomain
	if wire.DataSourceDomain != nil {
		if strings.TrimSpace(string(*wire.DataSourceDomain)) == "" {
			return contractjson.At("dataSourceDomain", errors.New("dataSourceDomain must be nonblank when supplied"))
		}
		domain = *wire.DataSourceDomain
	}
	sourceRecordID, err := decodeOptionalNonblankString("sourceRecordId", wire.SourceRecordID)
	if err != nil {
		return err
	}
	*o = EvidenceFieldObservation{
		EvidenceID:          wire.EvidenceID,
		Revision:            rev,
		CanonicalValue:      wire.CanonicalValue,
		Value:               wire.Value,
		EffectiveDate:       wire.EffectiveDate,
		ObservedAt:          wire.ObservedAt,
		ExtractionMethod:    wire.ExtractionMethod,
		QualityState:        wire.QualityState,
		VerificationStatus:  wire.VerificationStatus,
		DocumentRefID:       docRefID,
		DataSourceID:        dataSourceID,
		DataSourceDomain:    domain,
		SourceRecordID:      sourceRecordID,
		AuthorityRank:       wire.AuthorityRank,
		ModelConfidenceBps:  wire.ModelConfidenceBps,
		PrecedenceTier:      wire.PrecedenceTier,
		DocumentDigestDrift: wire.DocumentDigestDrift,
		ProjectedFromSource: wire.ProjectedFromSource,
	}
	return nil
}

// EvidenceFieldAssessment is the deterministic AC-2 evaluation of one
// (targetRef, fieldPath) slice.
type EvidenceFieldAssessment struct {
	TargetRef                   EvidenceTargetRef          `json:"targetRef"`
	FieldPath                   string                     `json:"fieldPath"`
	EffectiveDate               string                     `json:"effectiveDate,omitempty"`
	EffectiveState              EffectiveEvidenceState     `json:"effectiveState"`
	ConflictStatus              EvidenceConflictStatus     `json:"conflictStatus"`
	ConflictCode                EvidenceConflictCode       `json:"conflictCode,omitempty"`
	ConflictCount               int                        `json:"conflictCount"`
	DocumentDigestDrift         bool                       `json:"documentDigestDrift,omitempty"`
	DriftEvidenceIDs            []string                   `json:"driftEvidenceIds,omitempty"`
	CorroboratingEvidenceIDs    []string                   `json:"corroboratingEvidenceIds,omitempty"`
	IncumbentVerifiedEvidenceID string                     `json:"incumbentVerifiedEvidenceId,omitempty"`
	RecommendedWinnerEvidenceID string                     `json:"recommendedWinnerEvidenceId,omitempty"`
	RequiresHumanApproval       bool                       `json:"requiresHumanApproval"`
	HumanApprovalReasons        []string                   `json:"humanApprovalReasons,omitempty"`
	DisagreementDeltaUSD        *USD                       `json:"disagreementDeltaUsd,omitempty"`
	DisagreementDeltaBps        *int                       `json:"disagreementDeltaBps,omitempty"`
	Observations                []EvidenceFieldObservation `json:"observations"`
}

// UnmarshalJSON strictly decodes EvidenceFieldAssessment.
func (a *EvidenceFieldAssessment) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef                   EvidenceTargetRef      `json:"targetRef"`
		FieldPath                   string                 `json:"fieldPath"`
		EffectiveDate               *string                `json:"effectiveDate,omitempty"`
		EffectiveState              EffectiveEvidenceState `json:"effectiveState"`
		ConflictStatus              EvidenceConflictStatus `json:"conflictStatus"`
		ConflictCode                *EvidenceConflictCode  `json:"conflictCode,omitempty"`
		ConflictCount               int                    `json:"conflictCount"`
		DocumentDigestDrift         bool                   `json:"documentDigestDrift,omitempty"`
		DriftEvidenceIDs            json.RawMessage        `json:"driftEvidenceIds,omitempty"`
		CorroboratingEvidenceIDs    json.RawMessage        `json:"corroboratingEvidenceIds,omitempty"`
		IncumbentVerifiedEvidenceID *string                `json:"incumbentVerifiedEvidenceId,omitempty"`
		RecommendedWinnerEvidenceID *string                `json:"recommendedWinnerEvidenceId,omitempty"`
		RequiresHumanApproval       bool                   `json:"requiresHumanApproval"`
		HumanApprovalReasons        json.RawMessage        `json:"humanApprovalReasons,omitempty"`
		DisagreementDeltaUSD        *USD                   `json:"disagreementDeltaUsd,omitempty"`
		DisagreementDeltaBps        *int                   `json:"disagreementDeltaBps,omitempty"`
		Observations                json.RawMessage        `json:"observations"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	effectiveDate, err := decodeOptionalNonblankString("effectiveDate", wire.EffectiveDate)
	if err != nil {
		return err
	}
	var conflictCode EvidenceConflictCode
	if wire.ConflictCode != nil {
		if strings.TrimSpace(string(*wire.ConflictCode)) == "" {
			return contractjson.At("conflictCode", errors.New("conflictCode must be nonblank when supplied"))
		}
		conflictCode = *wire.ConflictCode
	}
	driftIDs, err := decodeStrictStringSlice(wire.DriftEvidenceIDs)
	if err != nil {
		return contractjson.At("driftEvidenceIds", err)
	}
	corrobIDs, err := decodeStrictStringSlice(wire.CorroboratingEvidenceIDs)
	if err != nil {
		return contractjson.At("corroboratingEvidenceIds", err)
	}
	incumbentID, err := decodeOptionalNonblankString("incumbentVerifiedEvidenceId", wire.IncumbentVerifiedEvidenceID)
	if err != nil {
		return err
	}
	winnerID, err := decodeOptionalNonblankString("recommendedWinnerEvidenceId", wire.RecommendedWinnerEvidenceID)
	if err != nil {
		return err
	}
	reasons, err := decodeStrictStringSlice(wire.HumanApprovalReasons)
	if err != nil {
		return contractjson.At("humanApprovalReasons", err)
	}
	obs, err := decodeStrictObjectSlice[EvidenceFieldObservation](wire.Observations)
	if err != nil {
		return contractjson.At("observations", err)
	}
	*a = EvidenceFieldAssessment{
		TargetRef:                   wire.TargetRef,
		FieldPath:                   wire.FieldPath,
		EffectiveDate:               effectiveDate,
		EffectiveState:              wire.EffectiveState,
		ConflictStatus:              wire.ConflictStatus,
		ConflictCode:                conflictCode,
		ConflictCount:               wire.ConflictCount,
		DocumentDigestDrift:         wire.DocumentDigestDrift,
		DriftEvidenceIDs:            driftIDs,
		CorroboratingEvidenceIDs:    corrobIDs,
		IncumbentVerifiedEvidenceID: incumbentID,
		RecommendedWinnerEvidenceID: winnerID,
		RequiresHumanApproval:       wire.RequiresHumanApproval,
		HumanApprovalReasons:        reasons,
		DisagreementDeltaUSD:        wire.DisagreementDeltaUSD,
		DisagreementDeltaBps:        wire.DisagreementDeltaBps,
		Observations:                obs,
	}
	return nil
}

// AssessEvidenceConflictsSummary aggregates counts across evaluated fields.
type AssessEvidenceConflictsSummary struct {
	TotalFields                int `json:"totalFields"`
	ConflictingFields          int `json:"conflictingFields"`
	AuthorityResolvableFields  int `json:"authorityResolvableFields"`
	HumanApprovalRequiredCount int `json:"humanApprovalRequiredCount"`
	CorroboratedFields         int `json:"corroboratedFields"`
	DocumentDigestDriftFields  int `json:"documentDigestDriftFields"`
}

// UnmarshalJSON strictly decodes AssessEvidenceConflictsSummary.
func (s *AssessEvidenceConflictsSummary) UnmarshalJSON(raw []byte) error {
	type wire AssessEvidenceConflictsSummary
	return contractjson.Object(raw, (*wire)(s))
}

// AssessEvidenceConflictsResult is returned by AssessEvidenceConflicts.
type AssessEvidenceConflictsResult struct {
	AsOf    string                         `json:"asOf"`
	Summary AssessEvidenceConflictsSummary `json:"summary"`
	Fields  []EvidenceFieldAssessment      `json:"fields"`
}

// UnmarshalJSON strictly decodes AssessEvidenceConflictsResult.
func (r *AssessEvidenceConflictsResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf    string                         `json:"asOf"`
		Summary AssessEvidenceConflictsSummary `json:"summary"`
		Fields  json.RawMessage                `json:"fields"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	fields, err := decodeStrictObjectSlice[EvidenceFieldAssessment](wire.Fields)
	if err != nil {
		return contractjson.At("fields", err)
	}
	*r = AssessEvidenceConflictsResult{
		AsOf:    wire.AsOf,
		Summary: wire.Summary,
		Fields:  fields,
	}
	return nil
}

// 7. resolve-evidence-conflict

// ResolveEvidenceConflictRequest atomically resolves an active evidence
// conflict using A1 authority precedence or explicit C1/C6 human approval.
type ResolveEvidenceConflictRequest struct {
	TargetRef           EvidenceTargetRef           `json:"targetRef"`
	FieldPath           string                      `json:"fieldPath"`
	EffectiveDate       string                      `json:"effectiveDate"`
	WinningEvidenceID   string                      `json:"winningEvidenceId,omitempty"`
	RejectAll           bool                        `json:"rejectAll,omitempty"`
	ResolutionPolicy    EvidenceResolutionPolicy    `json:"resolutionPolicy"`
	ResolvedByEntityID  string                      `json:"resolvedByEntityId,omitempty"`
	ResolvedAt          string                      `json:"resolvedAt"`
	EffectiveAt         string                      `json:"effectiveAt,omitempty"`
	PromoteQualityState EvidenceQualityState        `json:"promoteQualityState,omitempty"`
	LoserAction         EvidenceLoserAction         `json:"loserAction,omitempty"`
	Reason              string                      `json:"reason"`
	ExpectedRevisions   map[string]Revision         `json:"expectedRevisions"`
	StageProposal       *StageChangeProposalRequest `json:"stageProposal,omitempty"`
	ActorEntityID       string                      `json:"actorEntityId,omitempty"`
	SourceDocID         string                      `json:"sourceDocId,omitempty"`
	ProposalID          string                      `json:"proposalId,omitempty"`
}

// EffectiveLoserAction returns the effective loser transition (superseded by
// default, or rejected when RejectAll is true).
func (r ResolveEvidenceConflictRequest) EffectiveLoserAction() EvidenceLoserAction {
	if r.LoserAction != "" {
		return r.LoserAction
	}
	if r.RejectAll {
		return EvidenceLoserActionRejected
	}
	return EvidenceLoserActionSuperseded
}

// UnmarshalJSON strictly decodes ResolveEvidenceConflictRequest.
func (r *ResolveEvidenceConflictRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef           EvidenceTargetRef           `json:"targetRef"`
		FieldPath           string                      `json:"fieldPath"`
		EffectiveDate       string                      `json:"effectiveDate"`
		WinningEvidenceID   *string                     `json:"winningEvidenceId,omitempty"`
		RejectAll           bool                        `json:"rejectAll,omitempty"`
		ResolutionPolicy    EvidenceResolutionPolicy    `json:"resolutionPolicy"`
		ResolvedByEntityID  *string                     `json:"resolvedByEntityId,omitempty"`
		ResolvedAt          string                      `json:"resolvedAt"`
		EffectiveAt         *string                     `json:"effectiveAt,omitempty"`
		PromoteQualityState *EvidenceQualityState       `json:"promoteQualityState,omitempty"`
		LoserAction         *EvidenceLoserAction        `json:"loserAction,omitempty"`
		Reason              string                      `json:"reason"`
		ExpectedRevisions   json.RawMessage             `json:"expectedRevisions"`
		StageProposal       *StageChangeProposalRequest `json:"stageProposal,omitempty"`
		ActorEntityID       *string                     `json:"actorEntityId,omitempty"`
		SourceDocID         *string                     `json:"sourceDocId,omitempty"`
		ProposalID          *string                     `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	winningID, err := decodeOptionalNonblankString("winningEvidenceId", wire.WinningEvidenceID)
	if err != nil {
		return err
	}
	resolvedByID, err := decodeOptionalNonblankString("resolvedByEntityId", wire.ResolvedByEntityID)
	if err != nil {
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
	var loserAction EvidenceLoserAction
	if wire.LoserAction != nil {
		if strings.TrimSpace(string(*wire.LoserAction)) == "" {
			return contractjson.At("loserAction", errors.New("loserAction must be nonblank when supplied"))
		}
		loserAction = *wire.LoserAction
	}
	expectedRevs, err := decodeStrictMap[Revision](wire.ExpectedRevisions)
	if err != nil {
		return contractjson.At("expectedRevisions", err)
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
	decoded := ResolveEvidenceConflictRequest{
		TargetRef:           wire.TargetRef,
		FieldPath:           wire.FieldPath,
		EffectiveDate:       wire.EffectiveDate,
		WinningEvidenceID:   winningID,
		RejectAll:           wire.RejectAll,
		ResolutionPolicy:    wire.ResolutionPolicy,
		ResolvedByEntityID:  resolvedByID,
		ResolvedAt:          wire.ResolvedAt,
		EffectiveAt:         effectiveAt,
		PromoteQualityState: promote,
		LoserAction:         loserAction,
		Reason:              wire.Reason,
		ExpectedRevisions:   expectedRevs,
		StageProposal:       wire.StageProposal,
		ActorEntityID:       actorID,
		SourceDocID:         sourceDocID,
		ProposalID:          proposalID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks ResolveEvidenceConflictRequest invariants without mutating r.
func (r ResolveEvidenceConflictRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a deep-cloned normalized copy.
func (r ResolveEvidenceConflictRequest) Canonical() (ResolveEvidenceConflictRequest, error) {
	canonTarget, err := ParseEvidenceTargetRef(string(r.TargetRef))
	if err != nil {
		return ResolveEvidenceConflictRequest{}, contractjson.At("targetRef", err)
	}
	if err := ValidateEvidenceFieldPath(r.FieldPath); err != nil {
		return ResolveEvidenceConflictRequest{}, contractjson.At("fieldPath", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveDate); err != nil {
		return ResolveEvidenceConflictRequest{}, contractjson.At("effectiveDate", err)
	}
	if !r.ResolutionPolicy.IsValid() {
		return ResolveEvidenceConflictRequest{}, contractjson.At("resolutionPolicy", errors.New("resolutionPolicy must be authority_precedence or human_approval"))
	}
	if r.RejectAll {
		if r.WinningEvidenceID != "" {
			return ResolveEvidenceConflictRequest{}, contractjson.At("winningEvidenceId", errors.New("winningEvidenceId must be omitted when rejectAll is true"))
		}
		if r.ResolutionPolicy != EvidenceResolutionPolicyHumanApproval {
			return ResolveEvidenceConflictRequest{}, contractjson.At("resolutionPolicy", errors.New("rejectAll requires resolutionPolicy human_approval"))
		}
		if r.PromoteQualityState != "" {
			return ResolveEvidenceConflictRequest{}, contractjson.At("promoteQualityState", errors.New("promoteQualityState must be omitted when rejectAll is true"))
		}
		if r.LoserAction == EvidenceLoserActionSuperseded {
			return ResolveEvidenceConflictRequest{}, contractjson.At("loserAction", errors.New("loserAction cannot be superseded when rejectAll is true"))
		}
	} else {
		if err := ValidateEvidenceID(r.WinningEvidenceID); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("winningEvidenceId", err)
		}
	}
	if r.ResolutionPolicy == EvidenceResolutionPolicyHumanApproval && r.ResolvedByEntityID == "" {
		return ResolveEvidenceConflictRequest{}, contractjson.At("resolvedByEntityId", errors.New("resolvedByEntityId is required when resolutionPolicy is human_approval"))
	}
	if r.ResolvedByEntityID != "" {
		if err := ValidateDocumentID(r.ResolvedByEntityID); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("resolvedByEntityId", err)
		}
		if err := ValidateNoCredentialMaterial("resolvedByEntityId", r.ResolvedByEntityID); err != nil {
			return ResolveEvidenceConflictRequest{}, err
		}
	}
	if _, err := ValidateDocumentUTCInstant(r.ResolvedAt); err != nil {
		return ResolveEvidenceConflictRequest{}, contractjson.At("resolvedAt", err)
	}
	if r.EffectiveAt != "" {
		if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("effectiveAt", err)
		}
	}
	if r.PromoteQualityState != "" {
		if r.ResolutionPolicy != EvidenceResolutionPolicyHumanApproval {
			return ResolveEvidenceConflictRequest{}, contractjson.At("promoteQualityState", errors.New("promoteQualityState requires resolutionPolicy human_approval"))
		}
		if r.PromoteQualityState != EvidenceQualityAuthoritativeObserved && r.PromoteQualityState != EvidenceQualityManualAttested {
			return ResolveEvidenceConflictRequest{}, contractjson.At("promoteQualityState", errors.New("promoteQualityState must be authoritative_observed or manual_attested"))
		}
	}
	if r.LoserAction != "" && !r.LoserAction.IsValid() {
		return ResolveEvidenceConflictRequest{}, contractjson.At("loserAction", errors.New("loserAction must be superseded or rejected"))
	}
	if strings.TrimSpace(r.Reason) == "" {
		return ResolveEvidenceConflictRequest{}, contractjson.At("reason", errors.New("reason must be nonblank"))
	}
	if err := validateBoundedMultilineNote("reason", r.Reason, EvidenceMaxNoteBytes); err != nil {
		return ResolveEvidenceConflictRequest{}, err
	}
	if len(r.ExpectedRevisions) == 0 {
		return ResolveEvidenceConflictRequest{}, contractjson.At("expectedRevisions", errors.New("expectedRevisions must cover every participating active evidence record"))
	}
	revKeys := make([]string, 0, len(r.ExpectedRevisions))
	for k := range r.ExpectedRevisions {
		revKeys = append(revKeys, k)
	}
	slices.Sort(revKeys)
	revsOut := make(map[string]Revision, len(r.ExpectedRevisions))
	for _, k := range revKeys {
		if err := ValidateEvidenceID(k); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("expectedRevisions", contractjson.At(k, err))
		}
		rev := r.ExpectedRevisions[k]
		if _, err := storage.ParseCanonicalRevision(rev.String()); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("expectedRevisions", contractjson.At(k, contractjson.Invalid(err)))
		}
		revsOut[k] = rev
	}
	if r.WinningEvidenceID != "" {
		if _, ok := revsOut[r.WinningEvidenceID]; !ok {
			return ResolveEvidenceConflictRequest{}, contractjson.At("expectedRevisions", fmt.Errorf("expectedRevisions must include winningEvidenceId %q", r.WinningEvidenceID))
		}
	}
	var stageOut *StageChangeProposalRequest
	if r.StageProposal != nil {
		sp, err := r.StageProposal.Canonical()
		if err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("stageProposal", err)
		}
		if err := ValidateNoCredentialMaterial("title", sp.Title); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("stageProposal", err)
		}
		if err := ValidateNoCredentialMaterial("summary", sp.Summary); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("stageProposal", err)
		}
		if err := ValidateNoCredentialMaterial("proposedBy", sp.ProposedBy); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("stageProposal", err)
		}
		stageOut = &sp
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return ResolveEvidenceConflictRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return ResolveEvidenceConflictRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return ResolveEvidenceConflictRequest{}, err
	}
	return ResolveEvidenceConflictRequest{
		TargetRef:           canonTarget,
		FieldPath:           r.FieldPath,
		EffectiveDate:       r.EffectiveDate,
		WinningEvidenceID:   r.WinningEvidenceID,
		RejectAll:           r.RejectAll,
		ResolutionPolicy:    r.ResolutionPolicy,
		ResolvedByEntityID:  r.ResolvedByEntityID,
		ResolvedAt:          r.ResolvedAt,
		EffectiveAt:         r.EffectiveAt,
		PromoteQualityState: r.PromoteQualityState,
		LoserAction:         r.LoserAction,
		Reason:              r.Reason,
		ExpectedRevisions:   revsOut,
		StageProposal:       stageOut,
		ActorEntityID:       r.ActorEntityID,
		SourceDocID:         r.SourceDocID,
		ProposalID:          r.ProposalID,
	}, nil
}

// ResolveEvidenceConflictResult is returned by ResolveEvidenceConflict.
type ResolveEvidenceConflictResult struct {
	TargetRef           EvidenceTargetRef                `json:"targetRef"`
	FieldPath           string                           `json:"fieldPath"`
	EffectiveDate       string                           `json:"effectiveDate"`
	ResolutionPolicy    EvidenceResolutionPolicy         `json:"resolutionPolicy"`
	WinningEvidence     *VersionedEnvelope[EvidenceRef]  `json:"winningEvidence,omitempty"`
	UpdatedLosers       []VersionedEnvelope[EvidenceRef] `json:"updatedLosers"`
	StagedProposal      *StageChangeProposalResult       `json:"stagedProposal,omitempty"`
	RemainingAssessment *EvidenceFieldAssessment         `json:"remainingAssessment,omitempty"`
}

// UnmarshalJSON strictly decodes ResolveEvidenceConflictResult.
func (r *ResolveEvidenceConflictResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef           EvidenceTargetRef          `json:"targetRef"`
		FieldPath           string                     `json:"fieldPath"`
		EffectiveDate       string                     `json:"effectiveDate"`
		ResolutionPolicy    EvidenceResolutionPolicy   `json:"resolutionPolicy"`
		WinningEvidence     json.RawMessage            `json:"winningEvidence,omitempty"`
		UpdatedLosers       json.RawMessage            `json:"updatedLosers"`
		StagedProposal      *StageChangeProposalResult `json:"stagedProposal,omitempty"`
		RemainingAssessment *EvidenceFieldAssessment   `json:"remainingAssessment,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var winner *VersionedEnvelope[EvidenceRef]
	if len(wire.WinningEvidence) > 0 {
		env, err := decodeStrictVersionedEnvelope[EvidenceRef](wire.WinningEvidence)
		if err != nil {
			return contractjson.At("winningEvidence", err)
		}
		winner = &env
	}
	losers, err := decodeStrictVersionedEnvelopeSlice[EvidenceRef](wire.UpdatedLosers)
	if err != nil {
		return contractjson.At("updatedLosers", err)
	}
	*r = ResolveEvidenceConflictResult{
		TargetRef:           wire.TargetRef,
		FieldPath:           wire.FieldPath,
		EffectiveDate:       wire.EffectiveDate,
		ResolutionPolicy:    wire.ResolutionPolicy,
		WinningEvidence:     winner,
		UpdatedLosers:       losers,
		StagedProposal:      wire.StagedProposal,
		RemainingAssessment: wire.RemainingAssessment,
	}
	return nil
}
