package factorycontrol

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Canonical schema identifiers and policy defaults for evidence-bound factory
// review escalation contracts (ADR-0001).
const (
	FactoryEscalationSchemaV1           = "factory-escalation/v1"
	FactoryAdjudicationSchemaV1         = "factory-adjudication/v1"
	ControllerObservationExportSchemaV1 = "controller-observation-export/v1"
	PriorityP0DiagnosticsSchemaV1       = "p0-diagnostics/v1"
	EscalationGoldenCorpusSchemaV1      = "escalation-golden-corpus/v1"

	DefaultEscalationPolicyVersion   = "adaptive-v3"
	DefaultMaxCorrectiveRetries      = 2
	DefaultMaxAdjudicationCycles     = 1
	DefaultMaxPRLifecyclesPerEpoch   = 3
	DefaultMaxProvenanceFindings     = 5
	DefaultMaxProvenanceFindingBytes = 240
)

// Action vocabulary for factory-escalation/v1 decisions.
const (
	EscalationActionNone               = "none"
	EscalationActionAwaitReview        = "await_review"
	EscalationActionHoldIncomplete     = "hold_incomplete"
	EscalationActionRetryTransient     = "retry_transient"
	EscalationActionCorrectiveRetry    = "corrective_retry"
	EscalationActionRouteAdjudicator   = "route_adjudicator"
	EscalationActionReplanSpec         = "replan_spec"
	EscalationActionEscalateNeedsHuman = "escalate_needs_human"
)

// Evidence completeness states for factory-escalation/v1 and p0-diagnostics/v1.
const (
	EvidenceStatusComplete      = "complete"
	EvidenceStatusIndeterminate = "indeterminate"
)

// Head review status values for a tracked PR head commit.
const (
	HeadStatusNone             = "none"
	HeadStatusPendingReview    = "pending_review"
	HeadStatusApproved         = "approved"
	HeadStatusChangesRequested = "changes_requested"
	HeadStatusCIFailed         = "ci_failed"
	HeadStatusIndeterminate    = "indeterminate"
)

// Machine-verifiable failure classes for factory-escalation/v1 routing.
const (
	FailureClassNone                        = ""
	FailureClassInfraOrQuotaTransient       = "infra_or_quota_transient"
	FailureClassCIOrTestDefect              = "ci_or_test_defect"
	FailureClassImplementationDefect        = "implementation_defect"
	FailureClassProductOrFinancialAmbiguity = "product_or_financial_ambiguity"
	FailureClassSecurityOrIrreversibleGate  = "security_or_irreversible_gate"
)

// Priority P0 gate states for p0-diagnostics/v1.
const (
	P0GateStateInactive       = "inactive"
	P0GateStateActiveRunnable = "active_runnable"
	P0GateStateDeadlocked     = "deadlocked"
	P0GateStateIndeterminate  = "indeterminate"
)

// Ownership attribution sources for canonical PR-to-issue linking.
const (
	PROwnershipSourceClosingRef  = "closing_ref"
	PROwnershipSourceBranch      = "branch"
	PROwnershipSourceConflicting = "conflicting"
)

// PR lifecycle states within an issue's escalation evidence history.
const (
	PRLifecycleActive     = "active"
	PRLifecycleReopened   = "reopened"
	PRLifecycleSuperseded = "superseded"
	PRLifecycleMerged     = "merged"
	PRLifecycleUnknown    = "unknown"
)

// Work-item retry and exempt-hold authority hold kinds (ADR-0004, extending ADR-0001).
const (
	AuthorityHoldKindWorkItemQuarantine = "work_item_quarantine"
	AuthorityHoldKindWorkItemExemptHold = "work_item_exempt_hold"
)

// Work-item retry and recovery receipt kinds for ControllerDecisionReceipt.Kind (ADR-0004).
const (
	DecisionReceiptKindQuarantineOverride          = "quarantine_override"
	DecisionReceiptKindVerifiedRemediationRecovery = "verified_remediation_recovery"
	DecisionReceiptKindExemptSignalRecovery        = "exempt_signal_recovery"
)

var (
	// ErrInvalidEscalationPolicy is returned when an EscalationPolicy violates
	// positive-integer budget or policy-version invariants.
	ErrInvalidEscalationPolicy = errors.New("invalid escalation policy")

	// ErrInvalidEscalationRecord is returned when a factory-escalation/v1 or
	// factory-adjudication/v1 record violates required schema invariants.
	ErrInvalidEscalationRecord = errors.New("invalid escalation record")

	fullCommitSHARe = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
)

// EscalationPolicy defines explicit, data-driven retry, adjudication, and PR
// lifecycle budgets for factory-escalation/v1 evaluation.
type EscalationPolicy struct {
	PolicyVersion           string `json:"policy_version"`
	MaxCorrectiveRetries    int    `json:"max_corrective_retries"`
	MaxAdjudicationCycles   int    `json:"max_adjudication_cycles"`
	MaxPRLifecyclesPerEpoch int    `json:"max_pr_lifecycles_per_epoch"`
}

// DefaultEscalationPolicy returns the adaptive-v3 baseline policy defaults.
func DefaultEscalationPolicy() EscalationPolicy {
	return EscalationPolicy{
		PolicyVersion:           DefaultEscalationPolicyVersion,
		MaxCorrectiveRetries:    DefaultMaxCorrectiveRetries,
		MaxAdjudicationCycles:   DefaultMaxAdjudicationCycles,
		MaxPRLifecyclesPerEpoch: DefaultMaxPRLifecyclesPerEpoch,
	}
}

// ValidateEscalationPolicy verifies that policy_version is non-empty and every
// retry, adjudication, and PR lifecycle budget is a positive integer (>= 1).
func ValidateEscalationPolicy(p EscalationPolicy) error {
	if strings.TrimSpace(p.PolicyVersion) == "" {
		return fmt.Errorf("%w: policy_version must be non-empty", ErrInvalidEscalationPolicy)
	}
	if p.MaxCorrectiveRetries < 1 {
		return fmt.Errorf("%w: max_corrective_retries must be >= 1, got %d", ErrInvalidEscalationPolicy, p.MaxCorrectiveRetries)
	}
	if p.MaxAdjudicationCycles < 1 {
		return fmt.Errorf("%w: max_adjudication_cycles must be >= 1, got %d", ErrInvalidEscalationPolicy, p.MaxAdjudicationCycles)
	}
	if p.MaxPRLifecyclesPerEpoch < 1 {
		return fmt.Errorf("%w: max_pr_lifecycles_per_epoch must be >= 1, got %d", ErrInvalidEscalationPolicy, p.MaxPRLifecyclesPerEpoch)
	}
	return nil
}

// IsValidEscalationAction reports whether action belongs to the canonical
// factory-escalation/v1 action vocabulary.
func IsValidEscalationAction(action string) bool {
	switch action {
	case EscalationActionNone,
		EscalationActionAwaitReview,
		EscalationActionHoldIncomplete,
		EscalationActionRetryTransient,
		EscalationActionCorrectiveRetry,
		EscalationActionRouteAdjudicator,
		EscalationActionReplanSpec,
		EscalationActionEscalateNeedsHuman:
		return true
	default:
		return false
	}
}

// IsValidFailureClass reports whether failureClass belongs to the canonical
// factory-escalation/v1 failure-class taxonomy (including empty when none).
func IsValidFailureClass(failureClass string) bool {
	switch failureClass {
	case FailureClassNone,
		FailureClassInfraOrQuotaTransient,
		FailureClassCIOrTestDefect,
		FailureClassImplementationDefect,
		FailureClassProductOrFinancialAmbiguity,
		FailureClassSecurityOrIrreversibleGate:
		return true
	default:
		return false
	}
}

// CIAttemptEvidence identifies a single completed CI workflow run attempt on a
// full commit SHA for CI-only or combined review+CI escalation provenance.
type CIAttemptEvidence struct {
	WorkflowRunID int64  `json:"workflow_run_id"`
	RunAttempt    int    `json:"run_attempt"`
	HeadSHA       string `json:"head_sha,omitempty"`
	JobName       string `json:"job_name,omitempty"`
	Conclusion    string `json:"conclusion,omitempty"`
}

// EscalationProvenance is the canonical factory-escalation/v1 provenance record
// bound to a specific repository, issue, PR, full head SHA, epoch, policy,
// typed evidence IDs, and redacted bounded findings. ReviewWaived is always
// false.
type EscalationProvenance struct {
	Schema             string              `json:"schema"`
	Repository         string              `json:"repository"`
	Issue              int                 `json:"issue"`
	PR                 *int                `json:"pr"`
	PRNumbers          []int               `json:"pr_numbers,omitempty"`
	HeadSHA            string              `json:"head_sha"`
	Epoch              *int                `json:"epoch"`
	PolicyVersion      string              `json:"policy_version"`
	FailureClass       string              `json:"failure_class"`
	RoutingAction      string              `json:"routing_action"`
	ReasonCode         string              `json:"reason_code"`
	ActionKey          string              `json:"action_key"`
	ReviewIDs          []int64             `json:"review_ids"`
	CIAttempts         []CIAttemptEvidence `json:"ci_attempts"`
	ActionableFindings []string            `json:"actionable_findings"`
	ReviewWaived       bool                `json:"review_waived"`
}

var (
	provenanceRequiredJSONFields = []string{
		"schema",
		"repository",
		"issue",
		"pr",
		"head_sha",
		"epoch",
		"policy_version",
		"failure_class",
		"routing_action",
		"reason_code",
		"action_key",
		"review_ids",
		"ci_attempts",
		"actionable_findings",
		"review_waived",
	}
	provenanceNullableJSONFields = map[string]bool{
		"pr": true,
	}
	adjudicationRequiredJSONFields = []string{
		"schema",
		"repository",
		"issue",
		"pr",
		"head_sha",
		"epoch",
		"policy_version",
		"assignment_id",
		"evidence_digest",
		"verdict",
		"rationale",
	}
)

// UnmarshalJSON enforces required field presence and non-null typed arrays /
// explicit zero values at the factory-escalation/v1 wire boundary.
func (p *EscalationProvenance) UnmarshalJSON(data []byte) error {
	if err := checkRequiredJSONFields(data, provenanceRequiredJSONFields, provenanceNullableJSONFields); err != nil {
		return err
	}
	type alias EscalationProvenance
	var aux alias
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*p = EscalationProvenance(aux)
	return nil
}

// BuildEscalationActionKey constructs a deterministic, collision-resistant
// action key scoped to repository, issue, PR (or "none"), epoch, attempt,
// full head SHA (or "none"), and routing action.
func BuildEscalationActionKey(repo string, issue int, pr *int, epoch int, attempt int, headSHA string, action string) string {
	repoPart := strings.ToLower(strings.TrimSpace(repo))
	prPart := "none"
	if pr != nil && *pr > 0 {
		prPart = fmt.Sprintf("%d", *pr)
	}
	headPart := strings.ToLower(strings.TrimSpace(headSHA))
	if headPart == "" {
		headPart = "none"
	}
	if attempt < 1 {
		attempt = 1
	}
	return fmt.Sprintf("%s:issue=%d:pr=%s:epoch=%d:attempt=%d:head=%s:action=%s",
		repoPart, issue, prPart, epoch, attempt, headPart, strings.TrimSpace(action))
}

// ValidateEscalationProvenance checks required factory-escalation/v1 provenance
// invariants, including explicit epoch, action_key, non-nil typed evidence
// arrays, and ReviewWaived == false.
func ValidateEscalationProvenance(p EscalationProvenance) error {
	if p.Schema != FactoryEscalationSchemaV1 {
		return fmt.Errorf("%w: schema must be %q, got %q", ErrInvalidEscalationRecord, FactoryEscalationSchemaV1, p.Schema)
	}
	if strings.TrimSpace(p.Repository) == "" {
		return fmt.Errorf("%w: repository must be non-empty", ErrInvalidEscalationRecord)
	}
	if p.Issue <= 0 {
		return fmt.Errorf("%w: issue must be positive, got %d", ErrInvalidEscalationRecord, p.Issue)
	}
	if p.PR != nil && *p.PR <= 0 {
		return fmt.Errorf("%w: pr must be positive when set, got %d", ErrInvalidEscalationRecord, *p.PR)
	}
	if p.PR != nil && !isFullCommitSHA(p.HeadSHA) {
		return fmt.Errorf("%w: head_sha must be a 40-char hex SHA when pr is set, got %q", ErrInvalidEscalationRecord, p.HeadSHA)
	}
	if p.PR == nil && strings.TrimSpace(p.HeadSHA) != "" {
		return fmt.Errorf("%w: head_sha must be empty when pr is null, got %q", ErrInvalidEscalationRecord, p.HeadSHA)
	}
	if p.Epoch == nil {
		return fmt.Errorf("%w: epoch is required", ErrInvalidEscalationRecord)
	}
	if *p.Epoch < 0 {
		return fmt.Errorf("%w: epoch must be >= 0 when set, got %d", ErrInvalidEscalationRecord, *p.Epoch)
	}
	if strings.TrimSpace(p.PolicyVersion) == "" {
		return fmt.Errorf("%w: policy_version must be non-empty", ErrInvalidEscalationRecord)
	}
	if !IsValidFailureClass(p.FailureClass) {
		return fmt.Errorf("%w: unsupported failure_class %q", ErrInvalidEscalationRecord, p.FailureClass)
	}
	if !IsValidEscalationAction(p.RoutingAction) {
		return fmt.Errorf("%w: unsupported routing_action %q", ErrInvalidEscalationRecord, p.RoutingAction)
	}
	if strings.TrimSpace(p.ReasonCode) == "" {
		return fmt.Errorf("%w: reason_code must be non-empty", ErrInvalidEscalationRecord)
	}
	if strings.TrimSpace(p.ActionKey) == "" {
		return fmt.Errorf("%w: action_key must be non-empty", ErrInvalidEscalationRecord)
	}
	if p.ReviewIDs == nil {
		return fmt.Errorf("%w: review_ids must be a non-nil array", ErrInvalidEscalationRecord)
	}
	if p.CIAttempts == nil {
		return fmt.Errorf("%w: ci_attempts must be a non-nil array", ErrInvalidEscalationRecord)
	}
	if p.ActionableFindings == nil {
		return fmt.Errorf("%w: actionable_findings must be a non-nil array", ErrInvalidEscalationRecord)
	}
	if p.ReviewWaived {
		return fmt.Errorf("%w: review_waived must always be false", ErrInvalidEscalationRecord)
	}
	if (p.RoutingAction == EscalationActionCorrectiveRetry || p.RoutingAction == EscalationActionRouteAdjudicator) &&
		len(p.ReviewIDs) == 0 && len(p.CIAttempts) == 0 {
		return fmt.Errorf("%w: %s provenance requires at least one verified review_id or ci_attempt", ErrInvalidEscalationRecord, p.RoutingAction)
	}
	for _, rid := range p.ReviewIDs {
		if rid <= 0 {
			return fmt.Errorf("%w: review_ids must contain only positive upstream IDs, got %d", ErrInvalidEscalationRecord, rid)
		}
	}
	for _, ci := range p.CIAttempts {
		if ci.WorkflowRunID <= 0 || ci.RunAttempt <= 0 {
			return fmt.Errorf("%w: ci_attempts require positive workflow_run_id and run_attempt, got %+v", ErrInvalidEscalationRecord, ci)
		}
		if ci.HeadSHA != "" && !isFullCommitSHA(ci.HeadSHA) {
			return fmt.Errorf("%w: ci_attempt head_sha must be a 40-char hex SHA, got %q", ErrInvalidEscalationRecord, ci.HeadSHA)
		}
	}
	return nil
}

// EscalationAdjudicationRecord is the canonical factory-adjudication/v1 record
// emitted by an assigned independent adjudicator. Controller-authenticated
// sender identity and assignment verification are supplied out-of-band.
type EscalationAdjudicationRecord struct {
	Schema         string `json:"schema"`
	Repository     string `json:"repository"`
	Issue          int    `json:"issue"`
	PR             int    `json:"pr"`
	HeadSHA        string `json:"head_sha"`
	Epoch          *int   `json:"epoch"`
	PolicyVersion  string `json:"policy_version"`
	AssignmentID   string `json:"assignment_id"`
	EvidenceDigest string `json:"evidence_digest"`
	Verdict        string `json:"verdict"`
	Rationale      string `json:"rationale"`
}

// UnmarshalJSON enforces required field presence and explicit epoch (preserving
// explicit zero while rejecting omitted or null) at the factory-adjudication/v1
// wire boundary.
func (r *EscalationAdjudicationRecord) UnmarshalJSON(data []byte) error {
	if err := checkRequiredJSONFields(data, adjudicationRequiredJSONFields, nil); err != nil {
		return err
	}
	type alias EscalationAdjudicationRecord
	var aux alias
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*r = EscalationAdjudicationRecord(aux)
	return nil
}

// ValidateEscalationAdjudicationRecord checks required factory-adjudication/v1
// schema invariants.
func ValidateEscalationAdjudicationRecord(r EscalationAdjudicationRecord) error {
	if r.Schema != FactoryAdjudicationSchemaV1 {
		return fmt.Errorf("%w: schema must be %q, got %q", ErrInvalidEscalationRecord, FactoryAdjudicationSchemaV1, r.Schema)
	}
	if strings.TrimSpace(r.Repository) == "" {
		return fmt.Errorf("%w: repository must be non-empty", ErrInvalidEscalationRecord)
	}
	if r.Issue <= 0 {
		return fmt.Errorf("%w: issue must be positive, got %d", ErrInvalidEscalationRecord, r.Issue)
	}
	if r.PR <= 0 {
		return fmt.Errorf("%w: pr must be positive, got %d", ErrInvalidEscalationRecord, r.PR)
	}
	if !isFullCommitSHA(r.HeadSHA) {
		return fmt.Errorf("%w: head_sha must be a 40-char hex SHA, got %q", ErrInvalidEscalationRecord, r.HeadSHA)
	}
	if r.Epoch == nil {
		return fmt.Errorf("%w: epoch is required", ErrInvalidEscalationRecord)
	}
	if *r.Epoch < 0 {
		return fmt.Errorf("%w: epoch must be >= 0, got %d", ErrInvalidEscalationRecord, *r.Epoch)
	}
	if strings.TrimSpace(r.PolicyVersion) == "" {
		return fmt.Errorf("%w: policy_version must be non-empty", ErrInvalidEscalationRecord)
	}
	if strings.TrimSpace(r.AssignmentID) == "" {
		return fmt.Errorf("%w: assignment_id must be non-empty", ErrInvalidEscalationRecord)
	}
	if strings.TrimSpace(r.EvidenceDigest) == "" {
		return fmt.Errorf("%w: evidence_digest must be non-empty", ErrInvalidEscalationRecord)
	}
	switch r.Verdict {
	case "REMEDIATE", "REPLAN_SPEC", "NEEDS_HUMAN":
	default:
		return fmt.Errorf("%w: unsupported adjudication verdict %q", ErrInvalidEscalationRecord, r.Verdict)
	}
	if strings.TrimSpace(r.Rationale) == "" {
		return fmt.Errorf("%w: rationale must be non-empty", ErrInvalidEscalationRecord)
	}
	return nil
}

func checkRequiredJSONFields(data []byte, required []string, nullableAllowed map[string]bool) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == nil {
		return fmt.Errorf("%w: expected JSON object, got null", ErrInvalidEscalationRecord)
	}
	for _, key := range required {
		val, ok := raw[key]
		if !ok {
			return fmt.Errorf("%w: missing required field %q", ErrInvalidEscalationRecord, key)
		}
		if !nullableAllowed[key] && strings.TrimSpace(string(val)) == "null" {
			return fmt.Errorf("%w: required field %q must not be null", ErrInvalidEscalationRecord, key)
		}
	}
	return nil
}

// IgnoredReviewRecord explains why a review entry on a PR was ignored rather
// than counted as a verified review verdict.
type IgnoredReviewRecord struct {
	ReviewID          int64  `json:"review_id,omitempty"`
	Author            string `json:"author,omitempty"`
	AuthorAssociation string `json:"author_association,omitempty"`
	State             string `json:"state,omitempty"`
	Reason            string `json:"reason"`
}

// EscalationPREvidenceRow captures verified evidence, completeness, and counts
// for a single PR canonically linked to an issue.
type EscalationPREvidenceRow struct {
	PRNumber                        int                   `json:"pr_number"`
	State                           string                `json:"state"`
	Merged                          bool                  `json:"merged,omitempty"`
	Draft                           *bool                 `json:"draft"`
	HeadRef                         string                `json:"head_ref,omitempty"`
	HeadSHA                         string                `json:"head_sha"`
	OwnershipSource                 string                `json:"ownership_source"`
	LifecycleStatus                 string                `json:"lifecycle_status"`
	Epoch                           *int                  `json:"epoch"`
	EvidenceStatus                  string                `json:"evidence_status"`
	MissingEvidence                 []string              `json:"missing_evidence,omitempty"`
	CurrentHeadStatus               string                `json:"current_head_status"`
	BounceCount                     *int                  `json:"bounce_count"`
	VerifiedRejectedHeadsLowerBound int                   `json:"verified_rejected_heads_lower_bound,omitempty"`
	CorrectiveRetriesUsed           *int                  `json:"corrective_retries_used"`
	CurrentHeadReviewIDs            []int64               `json:"current_head_review_ids"`
	VerifiedReviewIDs               []int64               `json:"verified_review_ids"`
	RejectedHeadSHAs                []string              `json:"rejected_head_shas,omitempty"`
	StaleHeadReviewIDs              []int64               `json:"stale_head_review_ids,omitempty"`
	IgnoredReviews                  []IgnoredReviewRecord `json:"ignored_reviews,omitempty"`
	IgnoredUntrustedReviews         int                   `json:"ignored_untrusted_reviews,omitempty"`
	CIAttempts                      []CIAttemptEvidence   `json:"ci_attempts"`
	FailureClass                    string                `json:"failure_class,omitempty"`
	ActionableFindings              []string              `json:"actionable_findings,omitempty"`
	RoutingAction                   string                `json:"routing_action,omitempty"`
	ReasonCode                      string                `json:"reason_code,omitempty"`
	Warnings                        []string              `json:"warnings,omitempty"`
}

// EscalationIssueRow is the canonical per-issue row in a factory-escalation/v1
// report. Unknown decision counts are serialized as JSON null.
type EscalationIssueRow struct {
	Issue                    int                       `json:"issue"`
	Title                    string                    `json:"title,omitempty"`
	Stage                    string                    `json:"stage,omitempty"`
	Risk                     string                    `json:"risk,omitempty"`
	LinkedPRs                []int                     `json:"linked_prs"`
	LinkedOpenPRs            []int                     `json:"linked_open_prs"`
	SupersededPRs            []int                     `json:"superseded_prs,omitempty"`
	ActivePR                 *int                      `json:"active_pr"`
	RequiresExplicitTarget   bool                      `json:"requires_explicit_target,omitempty"`
	HeadSHA                  string                    `json:"head_sha"`
	Epoch                    *int                      `json:"epoch"`
	EvidenceStatus           string                    `json:"evidence_status"`
	MissingEvidence          []string                  `json:"missing_evidence,omitempty"`
	CurrentHeadStatus        string                    `json:"current_head_status"`
	BounceCount              *int                      `json:"bounce_count"`
	VerifiedBounceLowerBound int                       `json:"verified_bounce_lower_bound,omitempty"`
	CorrectiveRetriesUsed    *int                      `json:"corrective_retries_used"`
	FailureClass             string                    `json:"failure_class,omitempty"`
	RoutingAction            string                    `json:"routing_action"`
	ReasonCode               string                    `json:"reason_code"`
	ActionKey                string                    `json:"action_key,omitempty"`
	ReviewWaived             bool                      `json:"review_waived"`
	IgnoredUntrustedReviews  int                       `json:"ignored_untrusted_reviews,omitempty"`
	Warnings                 []string                  `json:"warnings,omitempty"`
	PRs                      []EscalationPREvidenceRow `json:"prs"`
	Provenance               *EscalationProvenance     `json:"provenance,omitempty"`
}

// EscalationEvaluationReport is the top-level factory-escalation/v1 document.
type EscalationEvaluationReport struct {
	Schema        string                 `json:"schema"`
	DryRun        bool                   `json:"dry_run"`
	Repository    string                 `json:"repository"`
	PolicyVersion string                 `json:"policy_version"`
	Policy        EscalationPolicy       `json:"policy"`
	Issues        []EscalationIssueRow   `json:"issues"`
	PriorityP0    *PriorityP0Diagnostics `json:"priority_p0,omitempty"`
}

// PriorityP0Diagnostics is the canonical p0-diagnostics/v1 contract shared by
// offline dashboards and the live factory controller.
type PriorityP0Diagnostics struct {
	Schema             string              `json:"schema"`
	Repository         string              `json:"repository,omitempty"`
	GateState          string              `json:"gate_state"`
	EvidenceStatus     string              `json:"evidence_status"`
	MissingEvidence    []string            `json:"missing_evidence,omitempty"`
	OpenP0Count        *int                `json:"open_p0_count"`
	RunnableCount      *int                `json:"runnable_count"`
	InFlightCount      *int                `json:"in_flight_count"`
	BlockedCount       *int                `json:"blocked_count"`
	ActionableBlockers []PriorityP0Blocker `json:"actionable_blockers"`
	Summary            string              `json:"summary,omitempty"`
	PreemptedStages    []string            `json:"preempted_stages,omitempty"`
	InFlightNonP0Count *int                `json:"in_flight_non_p0_count,omitempty"`
	AutoResumeReady    bool                `json:"auto_resume_ready,omitempty"`
}

// PriorityP0Blocker describes one blocked P0 or transitive dependency issue.
type PriorityP0Blocker struct {
	Issue              int                   `json:"issue"`
	Title              string                `json:"title,omitempty"`
	Stage              string                `json:"stage,omitempty"`
	BlockerCode        string                `json:"blocker_code"`
	Reason             string                `json:"reason"`
	Dependencies       []int                 `json:"dependencies,omitempty"`
	LinkedPR           *int                  `json:"linked_pr,omitempty"`
	Provenance         *EscalationProvenance `json:"provenance,omitempty"`
	NextOperatorAction string                `json:"next_operator_action,omitempty"`
}

// ControllerObservationExport is the canonical controller-observation-export/v1
// payload supplied by a trusted controller alongside GitHub observations.
type ControllerObservationExport struct {
	Schema                  string                             `json:"schema"`
	Repository              string                             `json:"repository"`
	ObservedAt              *time.Time                         `json:"observed_at,omitempty"`
	SnapshotID              string                             `json:"snapshot_id,omitempty"`
	PolicyVersion           string                             `json:"policy_version,omitempty"`
	Complete                *bool                              `json:"complete,omitempty"`
	ReceiptHistoryComplete  *bool                              `json:"receipt_history_complete,omitempty"`
	TimelineComplete        *bool                              `json:"timeline_complete,omitempty"`
	AssignmentsComplete     *bool                              `json:"assignments_complete,omitempty"`
	QueueCoverageComplete   *bool                              `json:"queue_coverage_complete,omitempty"`
	MissingSources          []string                           `json:"missing_sources,omitempty"`
	Epochs                  []ControllerEpochObservation       `json:"epochs,omitempty"`
	ConsumedAttempts        []ControllerConsumedAttempt        `json:"consumed_attempts,omitempty"`
	PendingJobs             []ControllerPendingJob             `json:"pending_jobs,omitempty"`
	ActiveNonP0Jobs         []ControllerPendingJob             `json:"active_non_p0_jobs,omitempty"`
	WorkItemExecutions      []ControllerWorkItemExecution      `json:"work_item_executions,omitempty"`
	AdjudicationAssignments []ControllerAdjudicationAssignment `json:"adjudication_assignments,omitempty"`
	DecisionReceipts        []ControllerDecisionReceipt        `json:"decision_receipts,omitempty"`
	AuthorizedActors        []ControllerActorPermission        `json:"authorized_actors,omitempty"`
	StageTimings            []ControllerStageTimingObservation `json:"stage_timings,omitempty"`
}

// ControllerStageTimingObservation records optional controller-observed queue
// wait and stage execution timestamps for gate-latency breakdown (ADR-0003).
type ControllerStageTimingObservation struct {
	Repository   string     `json:"repository,omitempty"`
	Issue        int        `json:"issue"`
	Stage        string     `json:"stage"` // "arch-review" | "verify" | "decompose"
	QueuedAt     *time.Time `json:"queued_at,omitempty"`
	DispatchedAt *time.Time `json:"dispatched_at,omitempty"`
	CompletedAt  *time.Time `json:"completed_at,omitempty"`
}

// ControllerEpochObservation describes a controller-observed escalation epoch
// for an issue/PR target.
type ControllerEpochObservation struct {
	Repository               string              `json:"repository,omitempty"`
	Issue                    int                 `json:"issue"`
	PR                       *int                `json:"pr"`
	Stage                    string              `json:"stage,omitempty"`
	PRLess                   bool                `json:"pr_less,omitempty"`
	Epoch                    int                 `json:"epoch"`
	BaselineWIPSHA           string              `json:"baseline_wip_sha,omitempty"`
	Reopened                 bool                `json:"reopened,omitempty"`
	ActiveHold               bool                `json:"active_hold,omitempty"`
	HoldKind                 string              `json:"hold_kind,omitempty"`
	EpochStartedAt           *time.Time          `json:"epoch_started_at,omitempty"`
	AcknowledgedReviewIDs    []int64             `json:"acknowledged_review_ids,omitempty"`
	AcknowledgedCIAttempts   []CIAttemptEvidence `json:"acknowledged_ci_attempts,omitempty"`
	AcknowledgedHeadSHAs     []string            `json:"acknowledged_head_shas,omitempty"`
	CorrectiveRetriesUsed    int                 `json:"corrective_retries_used,omitempty"`
	AdjudicationCyclesUsed   int                 `json:"adjudication_cycles_used,omitempty"`
	SupersededPRCountInEpoch int                 `json:"superseded_pr_count_in_epoch,omitempty"`
}

// ControllerConsumedAttempt records a controller-durable remediation attempt
// correlated to an action key and evidence set.
type ControllerConsumedAttempt struct {
	AttemptID     string              `json:"attempt_id"`
	ActionKey     string              `json:"action_key"`
	Repository    string              `json:"repository,omitempty"`
	Issue         int                 `json:"issue"`
	PR            *int                `json:"pr"`
	Epoch         int                 `json:"epoch"`
	HeadSHA       string              `json:"head_sha,omitempty"`
	Action        string              `json:"action"`
	ReviewIDs     []int64             `json:"review_ids,omitempty"`
	CIAttempts    []CIAttemptEvidence `json:"ci_attempts,omitempty"`
	ReservedAt    *time.Time          `json:"reserved_at,omitempty"`
	CompletedAt   *time.Time          `json:"completed_at,omitempty"`
	Outcome       string              `json:"outcome,omitempty"`
	FailureClass  string              `json:"failure_class,omitempty"`
	ConsumesRetry bool                `json:"consumes_retry,omitempty"`
}

// ControllerPendingJob describes an in-flight worker job observed by the
// controller for queue and P0 diagnostics.
type ControllerPendingJob struct {
	JobID      string     `json:"job_id"`
	ActionKey  string     `json:"action_key,omitempty"`
	Repository string     `json:"repository,omitempty"`
	Issue      int        `json:"issue"`
	PR         *int       `json:"pr,omitempty"`
	Stage      string     `json:"stage,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	Status     string     `json:"status,omitempty"`
}

// ControllerAdjudicationAssignment describes a controller-issued independent
// adjudicator assignment bound to a target, head SHA, epoch, and evidence digest.
type ControllerAdjudicationAssignment struct {
	AssignmentID         string     `json:"assignment_id"`
	Repository           string     `json:"repository"`
	Issue                int        `json:"issue"`
	PR                   int        `json:"pr"`
	HeadSHA              string     `json:"head_sha"`
	Epoch                int        `json:"epoch"`
	PolicyVersion        string     `json:"policy_version"`
	EvidenceDigest       string     `json:"evidence_digest"`
	AssignedPrincipal    string     `json:"assigned_principal"`
	AssignedModelFamily  string     `json:"assigned_model_family"`
	BuilderPrincipal     string     `json:"builder_principal"`
	BuilderModelFamily   string     `json:"builder_model_family"`
	Status               string     `json:"status"`
	ConsumedBySubmission string     `json:"consumed_by_submission_id,omitempty"`
	CreatedAt            *time.Time `json:"created_at,omitempty"`
	ExpiresAt            *time.Time `json:"expires_at,omitempty"`
}

// ControllerDecisionReceipt records an applied operator or adjudication decision.
type ControllerDecisionReceipt struct {
	ReceiptID           string     `json:"receipt_id"`
	Kind                string     `json:"kind"`
	Repository          string     `json:"repository,omitempty"`
	Issue               int        `json:"issue"`
	PR                  *int       `json:"pr,omitempty"`
	Stage               string     `json:"stage,omitempty"`
	FromEpoch           int        `json:"from_epoch,omitempty"`
	ToEpoch             int        `json:"to_epoch,omitempty"`
	HeadSHA             string     `json:"head_sha,omitempty"`
	RecoveryEvidenceRef string     `json:"recovery_evidence_ref,omitempty"`
	SourceID            int64      `json:"source_id,omitempty"`
	ActorPrincipal      string     `json:"actor_principal,omitempty"`
	AppliedAt           *time.Time `json:"applied_at,omitempty"`
}

// ControllerActorPermission records controller-authenticated actor privileges.
type ControllerActorPermission struct {
	Principal     string   `json:"principal"`
	GitHubLogin   string   `json:"github_login,omitempty"`
	CanResume     bool     `json:"can_resume,omitempty"`
	CanAdjudicate bool     `json:"can_adjudicate,omitempty"`
	ModelFamily   string   `json:"model_family,omitempty"`
	AllowedRepos  []string `json:"allowed_repos,omitempty"`
}

// EscalationGoldenFixtureInput wraps a portable escalation-golden-corpus/v1
// input fixture consumed identically across repositories.
type EscalationGoldenFixtureInput struct {
	Schema           string            `json:"schema"`
	Fixture          string            `json:"fixture"`
	Description      string            `json:"description,omitempty"`
	ContractVersions map[string]string `json:"contract_versions,omitempty"`
	Policy           *EscalationPolicy `json:"policy,omitempty"`
	TargetIssues     []int             `json:"target_issues,omitempty"`
	Snapshot         Snapshot          `json:"snapshot"`
}

// EscalationGoldenFixtureExpected wraps the expected factory-escalation/v1
// output and optional incident attribution comparison for a golden corpus fixture.
type EscalationGoldenFixtureExpected struct {
	Schema                string                     `json:"schema"`
	Fixture               string                     `json:"fixture"`
	Report                EscalationEvaluationReport `json:"report"`
	AttributionComparison *AttributionComparison     `json:"attribution_comparison,omitempty"`
}

// AttributionDivergence identifies the first issue/PR pair where legacy
// substring matching diverges from canonical PR ownership.
type AttributionDivergence struct {
	Issue               int    `json:"issue"`
	PR                  int    `json:"pr"`
	LegacyMatched       bool   `json:"legacy_matched"`
	CanonicalMatched    bool   `json:"canonical_matched"`
	CanonicalOwnerIssue *int   `json:"canonical_owner_issue,omitempty"`
	Reason              string `json:"reason"`
}

// AttributionComparison contrasts legacy substring bounce counts with canonical
// bounce counts across an ordered list of issue numbers.
type AttributionComparison struct {
	Issues          []int                  `json:"issues"`
	LegacyCounts    []int                  `json:"legacy_counts"`
	CanonicalCounts []*int                 `json:"canonical_counts"`
	FirstDivergence *AttributionDivergence `json:"first_divergence,omitempty"`
}

// SanitizeActionableFindings redacts secrets, strips ANSI codes, trims
// whitespace, deduplicates, and bounds both finding count and per-finding byte
// length while preserving valid UTF-8. Always returns a non-nil slice.
func SanitizeActionableFindings(findings []string, maxCount, maxBytesEach int) []string {
	if maxCount <= 0 {
		maxCount = DefaultMaxProvenanceFindings
	}
	if maxBytesEach <= 0 {
		maxBytesEach = DefaultMaxProvenanceFindingBytes
	}
	out := make([]string, 0)
	seen := make(map[string]bool)
	for _, raw := range findings {
		clean := sanitizeLogLine(raw)
		if clean == "" {
			continue
		}
		if len(clean) > maxBytesEach {
			if maxBytesEach > 3 {
				clean = truncateUTF8(clean, maxBytesEach-3) + "..."
			} else {
				clean = truncateUTF8(clean, maxBytesEach)
			}
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
		if len(out) >= maxCount {
			break
		}
	}
	return out
}

func isFullCommitSHA(sha string) bool {
	return fullCommitSHARe.MatchString(strings.TrimSpace(sha))
}

func intPtr(v int) *int {
	return &v
}
