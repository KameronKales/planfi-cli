package factorycontrol

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	CriterionImplementedVerified   = "implemented_and_verified"
	CriterionImplementedUnverified = "implemented_unverified"
	CriterionPartiallyImplemented  = "partially_implemented"
	CriterionNotImplemented        = "not_implemented"
	CriterionDeferredOrExcluded    = "deferred_or_excluded"
)

// CriterionEvidence records concrete verification evidence for one parent AC.
type CriterionEvidence struct {
	Criterion   string `json:"criterion"`
	Status      string `json:"status"`
	Evidence    string `json:"evidence"`
	VerifiedSHA string `json:"verified_sha,omitempty"`
}

// BlockingGap describes a missing or partially implemented requirement found
// during independent capability completeness verification.
type BlockingGap struct {
	Criterion        string `json:"criterion"`
	Description      string `json:"description"`
	Severity         string `json:"severity"` // "blocking" or "non_blocking"
	Evidence         string `json:"evidence"`
	RecommendedSlice string `json:"recommended_slice,omitempty"`
}

// CompletenessReport is the machine-readable capability verification artifact.
type CompletenessReport struct {
	CapabilityIssue  int                 `json:"capability_issue"`
	VerificationSHA  string              `json:"verification_sha"`
	Verdict          string              `json:"verdict"` // "complete" or "incomplete"
	CriteriaTotal    int                 `json:"criteria_total"`
	CriteriaVerified int                 `json:"criteria_verified"`
	CriteriaPartial  int                 `json:"criteria_partial"`
	CriteriaMissing  int                 `json:"criteria_missing"`
	Criteria         []CriterionEvidence `json:"criteria,omitempty"`
	BlockingGaps     []BlockingGap       `json:"blocking_gaps,omitempty"`
	NonBlockingGaps  []BlockingGap       `json:"non_blocking_gaps,omitempty"`
	Invalidated      bool                `json:"invalidated,omitempty"`
	VerifiedAt       time.Time           `json:"verified_at,omitempty"`
}

// CompletenessValidationResult reports whether a CompletenessReport is structurally
// valid, fresh for the expected repository revision, and covers all parent criteria.
type CompletenessValidationResult struct {
	Valid           bool     `json:"valid"`
	CapabilityIssue int      `json:"capability_issue"`
	StaleRevision   bool     `json:"stale_revision,omitempty"`
	MissingCriteria []string `json:"missing_criteria,omitempty"`
	Errors          []string `json:"errors,omitempty"`
}

// RemediationPlan describes targeted corrective child slices or a needs-human
// escalation when completeness verification finds blocking gaps.
type RemediationPlan struct {
	CapabilityIssue       int              `json:"capability_issue"`
	EscalateNeedsHuman    bool             `json:"escalate_needs_human,omitempty"`
	EscalationReason      string           `json:"escalation_reason,omitempty"`
	DecisionRequest       string           `json:"decision_request,omitempty"`
	CorrectiveSlices      []ChildIssueSpec `json:"corrective_slices,omitempty"`
	AlreadyExists         map[string]int   `json:"already_exists,omitempty"`
	NonBlockingFollowUps  []BlockingGap    `json:"non_blocking_follow_ups,omitempty"`
}

// ValidateCompletenessReport deterministically verifies that a completeness
// report covers every required parent acceptance criterion, matches the verified
// repository revision, and does not claim "complete" with unresolved blocking gaps.
func ValidateCompletenessReport(parent Issue, report CompletenessReport, expectedHeadSHA string) CompletenessValidationResult {
	res := CompletenessValidationResult{
		CapabilityIssue: parent.Number,
	}

	if report.CapabilityIssue != 0 && parent.Number != 0 && report.CapabilityIssue != parent.Number {
		res.Errors = append(res.Errors, fmt.Sprintf("report targets capability #%d, expected #%d", report.CapabilityIssue, parent.Number))
	}
	if report.Invalidated {
		res.StaleRevision = true
		res.Errors = append(res.Errors, "completeness report has been invalidated by subsequent changes")
	}

	sha := strings.TrimSpace(report.VerificationSHA)
	if sha == "" {
		res.Errors = append(res.Errors, "missing verification_sha")
	} else if expectedHeadSHA != "" && !shaMatches(expectedHeadSHA, sha) {
		res.StaleRevision = true
		res.Errors = append(res.Errors, fmt.Sprintf("report verification_sha %s does not match current head %s (stale)", shortSHA(sha), shortSHA(expectedHeadSHA)))
	}

	verdict := strings.ToLower(strings.TrimSpace(report.Verdict))
	if verdict != "complete" && verdict != "incomplete" {
		res.Errors = append(res.Errors, fmt.Sprintf("invalid verdict %q (expected complete or incomplete)", report.Verdict))
	}

	if report.CriteriaTotal < 0 || report.CriteriaVerified < 0 || report.CriteriaPartial < 0 || report.CriteriaMissing < 0 {
		res.Errors = append(res.Errors, "criteria counts must be non-negative")
	}

	// Verify parent acceptance criteria coverage.
	meta := ResolveCapabilityMeta(parent)
	evidenceByID := make(map[string]CriterionEvidence, len(report.Criteria))
	for _, ce := range report.Criteria {
		id := strings.TrimSpace(ce.Criterion)
		if id == "" {
			res.Errors = append(res.Errors, "criterion evidence entry missing criterion ID")
			continue
		}
		evidenceByID[id] = ce
		st := strings.ToLower(strings.TrimSpace(ce.Status))
		switch st {
		case CriterionImplementedVerified, CriterionImplementedUnverified, CriterionPartiallyImplemented, CriterionNotImplemented, CriterionDeferredOrExcluded:
		default:
			res.Errors = append(res.Errors, fmt.Sprintf("criterion %s has invalid status %q", id, ce.Status))
		}
		if st == CriterionImplementedVerified && strings.TrimSpace(ce.Evidence) == "" {
			res.Errors = append(res.Errors, fmt.Sprintf("criterion %s marked implemented_and_verified without concrete evidence", id))
		}
	}

	if meta != nil {
		requiredCount := 0
		for _, ac := range meta.AcceptanceCriteria {
			if !ac.Required || ac.Deferred {
				continue
			}
			requiredCount++
			if len(report.Criteria) > 0 {
				ce, ok := evidenceByID[ac.ID]
				if !ok {
					res.MissingCriteria = append(res.MissingCriteria, ac.ID)
					res.Errors = append(res.Errors, fmt.Sprintf("report omits required parent acceptance criterion %s", ac.ID))
					continue
				}
				if strings.EqualFold(ce.Status, CriterionDeferredOrExcluded) {
					res.Errors = append(res.Errors, fmt.Sprintf("required criterion %s cannot be silently deferred or excluded by verifier", ac.ID))
				}
				if verdict == "complete" && !strings.EqualFold(ce.Status, CriterionImplementedVerified) {
					res.Errors = append(res.Errors, fmt.Sprintf("verdict complete invalid while required criterion %s has status %q", ac.ID, ce.Status))
				}
			}
		}
		if requiredCount > 0 && report.CriteriaTotal < requiredCount {
			res.Errors = append(res.Errors, fmt.Sprintf("report criteria_total (%d) is less than parent required criteria (%d)", report.CriteriaTotal, requiredCount))
		}
		sort.Strings(res.MissingCriteria)
	}

	if verdict == "complete" {
		if len(report.BlockingGaps) > 0 {
			res.Errors = append(res.Errors, fmt.Sprintf("verdict complete is invalid with %d unresolved blocking gap(s)", len(report.BlockingGaps)))
		}
		if report.CriteriaMissing > 0 || report.CriteriaPartial > 0 {
			res.Errors = append(res.Errors, fmt.Sprintf("verdict complete is invalid with criteria_partial=%d and criteria_missing=%d", report.CriteriaPartial, report.CriteriaMissing))
		}
		if report.CriteriaTotal > 0 && report.CriteriaVerified < report.CriteriaTotal {
			res.Errors = append(res.Errors, fmt.Sprintf("verdict complete requires all %d criteria verified (got %d)", report.CriteriaTotal, report.CriteriaVerified))
		}
	}

	if verdict == "incomplete" && len(report.BlockingGaps) == 0 && report.CriteriaMissing == 0 && report.CriteriaPartial == 0 {
		res.Errors = append(res.Errors, "verdict incomplete must identify at least one blocking gap or partial/missing criterion")
	}

	res.Valid = len(res.Errors) == 0
	return res
}

// PlanRemediationSlices creates idempotent, narrowly scoped corrective child
// issues for blocking gaps found during completeness verification, or escalates
// the parent capability to needs-human when configurable limits are exceeded.
func PlanRemediationSlices(parent Issue, st CapabilityStatus, report CompletenessReport, existingIssues []Issue, cfg Config) RemediationPlan {
	cfg = normalizeConfig(cfg)
	plan := RemediationPlan{
		CapabilityIssue:      parent.Number,
		NonBlockingFollowUps: append([]BlockingGap(nil), report.NonBlockingGaps...),
	}

	var blocking []BlockingGap
	for _, g := range report.BlockingGaps {
		if strings.EqualFold(strings.TrimSpace(g.Severity), "non_blocking") {
			plan.NonBlockingFollowUps = append(plan.NonBlockingFollowUps, g)
			continue
		}
		blocking = append(blocking, g)
	}
	if len(blocking) == 0 {
		return plan
	}

	// Enforce configurable remediation loop limits.
	if reason := checkRemediationLimits(st, cfg); reason != "" {
		plan.EscalateNeedsHuman = true
		plan.EscalationReason = reason
		plan.DecisionRequest = fmt.Sprintf(
			"Capability #%d exceeded autonomous remediation limits (%s) with %d unresolved blocking gap(s). Decide whether to extend limits, descope a criterion via explicit maintainer decision, or intervene manually.",
			parent.Number, reason, len(blocking),
		)
		return plan
	}

	// Check if generating these new slices would exceed MaxFollowUpSlices.
	existingByKey := make(map[string]int)
	for _, iss := range existingIssues {
		if sm := ResolveSliceMeta(iss); sm != nil && sm.SliceKey != "" {
			existingByKey[sm.SliceKey] = iss.Number
		}
	}

	attempt := st.VerificationAttempts
	if attempt <= 0 {
		attempt = 1
	}
	bucket := mixBucket(parent.Labels)
	if bucket == "" {
		bucket = "feature"
	}

	alreadyExists := make(map[string]int)
	plannedCount := 0
	for i, gap := range blocking {
		crit := strings.TrimSpace(gap.Criterion)
		if crit == "" {
			crit = fmt.Sprintf("gap-%d", i+1)
		}
		key := fmt.Sprintf("cap-%d:fix-%s-v%d", parent.Number, strings.ToLower(crit), attempt)
		if num, ok := existingByKey[key]; ok {
			alreadyExists[key] = num
			continue
		}
		if cfg.MaxFollowUpSlices > 0 && st.CorrectiveSlicesGenerated+plannedCount >= cfg.MaxFollowUpSlices {
			plan.EscalateNeedsHuman = true
			plan.EscalationReason = fmt.Sprintf("capability #%d would exceed max follow-up corrective slices (%d)", parent.Number, cfg.MaxFollowUpSlices)
			plan.DecisionRequest = fmt.Sprintf(
				"Capability #%d requires additional corrective slices beyond max_follow_up_slices=%d (remaining gap %s: %s). Approve additional budget or intervene manually.",
				parent.Number, cfg.MaxFollowUpSlices, crit, gap.Description,
			)
			plan.CorrectiveSlices = nil
			return plan
		}

		title := strings.TrimSpace(gap.RecommendedSlice)
		if title == "" {
			title = fmt.Sprintf("Fix %s for capability #%d: %s", crit, parent.Number, gap.Description)
		}

		meta := SliceMeta{
			ParentCapability:     parent.Number,
			SliceKey:             key,
			SatisfiesCriteria:    []string{crit},
			IsCorrective:         true,
			RemediationCriterion: crit,
			Complexity:           "small",
		}
		metaJSON, _ := json.Marshal(meta)

		var body strings.Builder
		fmt.Fprintf(&body, "Parent capability: #%d\n", parent.Number)
		fmt.Fprintf(&body, "<!-- planfi-slice-key: %s -->\n", key)
		fmt.Fprintf(&body, "<!-- planfi-slice-meta: %s -->\n\n", string(metaJSON))
		fmt.Fprintf(&body, "## Failing Acceptance Criterion\n- %s: %s\n\n", crit, gap.Description)
		fmt.Fprintf(&body, "## Verification Evidence (SHA `%s`)\n%s\n\n", shortSHA(report.VerificationSHA), gap.Evidence)
		fmt.Fprintf(&body, "## Scope\nAddress only blocking gap `%s` and add targeted regression/integration tests proving the criterion passes.\n", crit)

		plan.CorrectiveSlices = append(plan.CorrectiveSlices, ChildIssueSpec{
			SliceKey:         key,
			ParentCapability: parent.Number,
			Title:            title,
			Body:             body.String(),
			Labels:           []string{LabelTypeSlice, "stage:ready", "mix:" + bucket},
		})
		plannedCount++
	}

	if len(alreadyExists) > 0 {
		plan.AlreadyExists = alreadyExists
	}
	return plan
}
