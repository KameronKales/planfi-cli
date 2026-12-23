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

	// Required architectural verification categories.
	ArchCheckCategoryADRInvariant           = "adr_invariant"
	ArchCheckCategoryCrossDomainComposition = "cross_domain_composition"
	ArchCheckCategoryExtensionUseCase       = "extension_use_case"
	ArchCheckCategoryTrustBoundary          = "trust_boundary"

	// Allowed architectural check statuses.
	ArchCheckVerified    = "verified"
	ArchCheckPartial     = "partial"
	ArchCheckViolated    = "violated"
	ArchCheckNotVerified = "not_verified"
	ArchCheckDeferred    = "deferred_or_excluded"

	// Blocking gap remediation disposition.
	RemediationCodeFix      = "code_fix"
	RemediationADRAmendment = "adr_amendment"
)

// CriterionEvidence records concrete verification evidence for one parent AC.
type CriterionEvidence struct {
	Criterion   string `json:"criterion"`
	Status      string `json:"status"`
	Evidence    string `json:"evidence"`
	VerifiedSHA string `json:"verified_sha,omitempty"`
}

// ArchitecturalCheckEvidence records structured verification evidence for an
// approved ADR invariant, cross-domain composition, extension use case, or
// trust-boundary check.
type ArchitecturalCheckEvidence struct {
	ID          string `json:"id"`                     // e.g. "INV-0001-01", "COMP-1", "EXT-1", "TRUST-1"
	Category    string `json:"category"`               // adr_invariant | cross_domain_composition | extension_use_case | trust_boundary
	ADRID       string `json:"adr_id,omitempty"`       // required when category == "adr_invariant" (e.g. "ADR-0001")
	Status      string `json:"status"`                 // verified | partial | violated | not_verified | deferred_or_excluded
	Severity    string `json:"severity,omitempty"`     // "blocking" (default for non-verified) or "non_blocking" (disallowed for adr_invariant & trust_boundary)
	Evidence    string `json:"evidence"`               // concrete test/command/code proof
	VerifiedSHA string `json:"verified_sha,omitempty"` // optional per-check commit SHA; if set, must match report.VerificationSHA
	ADRRevision string `json:"adr_revision,omitempty"` // optional per-ADR normalized content SHA-256 or revision tag
}

// BlockingGap describes a missing or partially implemented requirement found
// during independent capability completeness verification.
type BlockingGap struct {
	Criterion         string `json:"criterion"`
	Description       string `json:"description"`
	Severity          string `json:"severity"` // "blocking" or "non_blocking"
	Evidence          string `json:"evidence"`
	RecommendedSlice  string `json:"recommended_slice,omitempty"`
	Category          string `json:"category,omitempty"`           // "" / "ac" (default), "adr_invariant", "cross_domain_composition", "extension_use_case", "trust_boundary"
	ADRID             string `json:"adr_id,omitempty"`             // e.g. "ADR-0001"
	RemediationAction string `json:"remediation_action,omitempty"` // "" / "code_fix" (default) or "adr_amendment"
}

// CompletenessReport is the machine-readable capability verification artifact.
type CompletenessReport struct {
	CapabilityIssue      int                          `json:"capability_issue"`
	VerificationSHA      string                       `json:"verification_sha"`
	Verdict              string                       `json:"verdict"` // "complete" or "incomplete"
	CriteriaTotal        int                          `json:"criteria_total"`
	CriteriaVerified     int                          `json:"criteria_verified"`
	CriteriaPartial      int                          `json:"criteria_partial"`
	CriteriaMissing      int                          `json:"criteria_missing"`
	Criteria             []CriterionEvidence          `json:"criteria,omitempty"`
	ADRIDs               []string                     `json:"adr_ids,omitempty"`
	ADRDigestSHA256      string                       `json:"adr_digest_sha256,omitempty"`
	ArchitecturalChecks  []ArchitecturalCheckEvidence `json:"architectural_checks,omitempty"`
	BlockingGaps         []BlockingGap                `json:"blocking_gaps,omitempty"`
	NonBlockingGaps      []BlockingGap                `json:"non_blocking_gaps,omitempty"`
	OptionalImprovements []BlockingGap                `json:"optional_improvements,omitempty"`
	Invalidated          bool                         `json:"invalidated,omitempty"`
	VerifiedAt           time.Time                    `json:"verified_at,omitempty"`
}

// CompletenessValidationOptions configures ADR-aware and architectural
// invariant verification for ValidateCompletenessReportWithOptions.
type CompletenessValidationOptions struct {
	ADRRootDir                 string            // repo root containing docs/adr/ (optional; safe if docs/adr absent when 0 ADRs)
	ADRDir                     string            // explicit ADR directory override (takes precedence over filepath.Join(ADRRootDir, "docs", "adr"))
	ADRDocuments               map[string]string // optional in-memory ADR-NNNN -> Markdown content (offline fixtures / tests)
	ExpectedADRIDs             []string          // optional explicit override of required ADR-NNNN IDs
	ExpectedADRDigest          string            // optional explicit expected planfi-adr-digest/v1 SHA-256
	RequiredInvariants         []string          // optional additional required INV-NNNN-XX IDs
	RequireArchitecturalChecks bool              // enforce architectural check categories even when 0 ADRs are attached
}

// CompletenessValidationResult reports whether a CompletenessReport is structurally
// valid, fresh for the expected repository revision and ADR digest, and covers
// all required parent criteria and architectural invariants.
type CompletenessValidationResult struct {
	Valid                          bool     `json:"valid"`
	CapabilityIssue                int      `json:"capability_issue"`
	StaleRevision                  bool     `json:"stale_revision,omitempty"`
	StaleADRRevision               bool     `json:"stale_adr_revision,omitempty"`
	ExpectedADRDigestSHA256        string   `json:"expected_adr_digest_sha256,omitempty"`
	MissingCriteria                []string `json:"missing_criteria,omitempty"`
	MissingADRIDs                  []string `json:"missing_adr_ids,omitempty"`
	MissingInvariants              []string `json:"missing_invariants,omitempty"`
	MissingArchitecturalCategories []string `json:"missing_architectural_categories,omitempty"`
	ErrorCodes                     []string `json:"error_codes,omitempty"`
	Errors                         []string `json:"errors,omitempty"`
}

// RemediationPlan describes targeted corrective child slices or a needs-human
// escalation when completeness verification finds blocking gaps.
type RemediationPlan struct {
	CapabilityIssue      int              `json:"capability_issue"`
	EscalateNeedsHuman   bool             `json:"escalate_needs_human,omitempty"`
	EscalationReason     string           `json:"escalation_reason,omitempty"`
	DecisionRequest      string           `json:"decision_request,omitempty"`
	CorrectiveSlices     []ChildIssueSpec `json:"corrective_slices,omitempty"`
	AlreadyExists        map[string]int   `json:"already_exists,omitempty"`
	NonBlockingFollowUps []BlockingGap    `json:"non_blocking_follow_ups,omitempty"`
}

// ValidateCompletenessReport deterministically verifies that a completeness
// report covers every required parent acceptance criterion, matches the verified
// repository revision, and does not claim "complete" with unresolved blocking gaps.
func ValidateCompletenessReport(parent Issue, report CompletenessReport, expectedHeadSHA string) CompletenessValidationResult {
	return ValidateCompletenessReportWithOptions(parent, report, expectedHeadSHA, CompletenessValidationOptions{})
}

// ValidateCompletenessReportWithOptions extends ValidateCompletenessReport with
// fail-closed approved ADR invariant, revision digest, cross-domain composition,
// extension use case, and trust-boundary verification while preserving 100%
// backward compatibility for legacy zero-ADR capabilities.
func ValidateCompletenessReportWithOptions(parent Issue, report CompletenessReport, expectedHeadSHA string, opts CompletenessValidationOptions) CompletenessValidationResult {
	res := CompletenessValidationResult{
		CapabilityIssue: parent.Number,
	}

	addErr := func(code, msg string) {
		if code != "" {
			res.ErrorCodes = appendUniqueString(res.ErrorCodes, code)
		}
		res.Errors = append(res.Errors, msg)
	}

	if report.CapabilityIssue != 0 && parent.Number != 0 && report.CapabilityIssue != parent.Number {
		addErr("capability_issue_mismatch", fmt.Sprintf("report targets capability #%d, expected #%d", report.CapabilityIssue, parent.Number))
	}
	if report.Invalidated {
		res.StaleRevision = true
		addErr("invalidated_report", "completeness report has been invalidated by subsequent changes")
	}

	sha := strings.TrimSpace(report.VerificationSHA)
	if sha == "" {
		addErr("missing_verification_sha", "missing verification_sha")
	} else if expectedHeadSHA != "" && !shaMatches(expectedHeadSHA, sha) {
		res.StaleRevision = true
		addErr("stale_verification_sha", fmt.Sprintf("report verification_sha %s does not match current head %s (stale)", shortSHA(sha), shortSHA(expectedHeadSHA)))
	}

	verdict := strings.ToLower(strings.TrimSpace(report.Verdict))
	if verdict != "complete" && verdict != "incomplete" {
		addErr("invalid_verdict", fmt.Sprintf("invalid verdict %q (expected complete or incomplete)", report.Verdict))
	}

	if report.CriteriaTotal < 0 || report.CriteriaVerified < 0 || report.CriteriaPartial < 0 || report.CriteriaMissing < 0 {
		addErr("negative_criteria_counts", "criteria counts must be non-negative")
	}

	// Resolve expected approved ADRs and determine whether architectural
	// verification mode is active before checking criteria coverage.
	meta := ResolveCapabilityMeta(parent)
	expectedADRIDs, malformedExpectedADRs, fallbackApprovedDigest := resolveExpectedApprovedADRs(parent, meta, opts)
	for _, bad := range malformedExpectedADRs {
		addErr("invalid_adr_id", fmt.Sprintf("malformed expected ADR ID %q (expected ADR-NNNN)", bad))
	}

	var reportADRIDs []string
	reportADRSet := make(map[string]bool, len(report.ADRIDs))
	for _, rawID := range report.ADRIDs {
		norm := strings.ToUpper(strings.TrimSpace(rawID))
		if norm == "" {
			addErr("invalid_adr_id", "empty ADR ID in report.adr_ids (expected ADR-NNNN)")
			continue
		}
		if !strictADRIDRe.MatchString(norm) {
			addErr("invalid_adr_id", fmt.Sprintf("malformed ADR ID %q in report.adr_ids (expected ADR-NNNN)", rawID))
			continue
		}
		if !reportADRSet[norm] {
			reportADRSet[norm] = true
			reportADRIDs = append(reportADRIDs, norm)
		}
	}
	sort.Strings(reportADRIDs)

	// Union of valid expected and reported ADRs.
	governedSet := make(map[string]bool, len(expectedADRIDs)+len(reportADRIDs))
	var governedADRIDs []string
	for _, id := range expectedADRIDs {
		if !governedSet[id] {
			governedSet[id] = true
			governedADRIDs = append(governedADRIDs, id)
		}
	}
	for _, id := range reportADRIDs {
		if !governedSet[id] {
			governedSet[id] = true
			governedADRIDs = append(governedADRIDs, id)
		}
	}
	sort.Strings(governedADRIDs)

	archModeActive := len(expectedADRIDs) > 0 ||
		len(malformedExpectedADRs) > 0 ||
		len(report.ADRIDs) > 0 ||
		opts.RequireArchitecturalChecks ||
		len(opts.RequiredInvariants) > 0

	// Verify parent acceptance criteria coverage.
	evidenceByID := make(map[string]CriterionEvidence, len(report.Criteria))
	for _, ce := range report.Criteria {
		id := strings.TrimSpace(ce.Criterion)
		if id == "" {
			addErr("missing_criterion_id", "criterion evidence entry missing criterion ID")
			continue
		}
		evidenceByID[id] = ce
		st := strings.ToLower(strings.TrimSpace(ce.Status))
		switch st {
		case CriterionImplementedVerified, CriterionImplementedUnverified, CriterionPartiallyImplemented, CriterionNotImplemented, CriterionDeferredOrExcluded:
		default:
			addErr("invalid_criterion_status", fmt.Sprintf("criterion %s has invalid status %q", id, ce.Status))
		}
		if st == CriterionImplementedVerified && strings.TrimSpace(ce.Evidence) == "" {
			addErr("missing_criterion_evidence", fmt.Sprintf("criterion %s marked implemented_and_verified without concrete evidence", id))
		}
		if cSHA := strings.TrimSpace(ce.VerifiedSHA); cSHA != "" && sha != "" && !shaMatches(sha, cSHA) {
			addErr("mismatched_criterion_sha", fmt.Sprintf("criterion %s verified_sha %s does not match report verification_sha %s", id, shortSHA(cSHA), shortSHA(sha)))
		}
	}

	if meta != nil {
		requiredCount := 0
		for _, ac := range meta.AcceptanceCriteria {
			if !ac.Required || ac.Deferred {
				continue
			}
			requiredCount++
			if len(report.Criteria) > 0 || archModeActive {
				ce, ok := evidenceByID[ac.ID]
				if !ok {
					res.MissingCriteria = append(res.MissingCriteria, ac.ID)
					addErr("missing_criterion", fmt.Sprintf("report omits required parent acceptance criterion %s", ac.ID))
					continue
				}
				if strings.EqualFold(ce.Status, CriterionDeferredOrExcluded) {
					addErr("criterion_deferred", fmt.Sprintf("required criterion %s cannot be silently deferred or excluded by verifier", ac.ID))
				}
				if verdict == "complete" && !strings.EqualFold(ce.Status, CriterionImplementedVerified) {
					addErr("complete_with_unverified_criterion", fmt.Sprintf("verdict complete invalid while required criterion %s has status %q", ac.ID, ce.Status))
				}
			}
		}
		if requiredCount > 0 && report.CriteriaTotal < requiredCount {
			addErr("insufficient_criteria_total", fmt.Sprintf("report criteria_total (%d) is less than parent required criteria (%d)", report.CriteriaTotal, requiredCount))
		}
		sort.Strings(res.MissingCriteria)
	}

	if verdict == "complete" {
		if len(report.BlockingGaps) > 0 {
			addErr("complete_with_blocking_gaps", fmt.Sprintf("verdict complete is invalid with %d unresolved blocking gap(s)", len(report.BlockingGaps)))
		}
		if report.CriteriaMissing > 0 || report.CriteriaPartial > 0 {
			addErr("complete_with_unverified_criterion", fmt.Sprintf("verdict complete is invalid with criteria_partial=%d and criteria_missing=%d", report.CriteriaPartial, report.CriteriaMissing))
		}
		if report.CriteriaTotal > 0 && report.CriteriaVerified < report.CriteriaTotal {
			addErr("complete_with_unverified_criterion", fmt.Sprintf("verdict complete requires all %d criteria verified (got %d)", report.CriteriaTotal, report.CriteriaVerified))
		}
	}

	if verdict == "incomplete" && len(report.BlockingGaps) == 0 && report.CriteriaMissing == 0 && report.CriteriaPartial == 0 {
		addErr("incomplete_without_gaps", "verdict incomplete must identify at least one blocking gap or partial/missing criterion")
	}

	// Validate report.ADRDigestSHA256 format whenever required or supplied.
	rawReportDigest := strings.TrimSpace(report.ADRDigestSHA256)
	reportDigestValid := sha256Hex64Re.MatchString(rawReportDigest)
	if archModeActive || strings.TrimSpace(opts.ExpectedADRDigest) != "" {
		if !reportDigestValid {
			addErr("missing_adr_digest", "architectural completeness report must include a valid 64-character lowercase hex adr_digest_sha256")
		}
	} else if rawReportDigest != "" && !reportDigestValid {
		addErr("missing_adr_digest", "report adr_digest_sha256 must be a valid 64-character lowercase hex SHA-256")
	}

	// Collect required invariants from resolved ADR docs + opts.RequiredInvariants.
	reqInvSet := make(map[string]bool)
	for _, rawInv := range opts.RequiredInvariants {
		inv := strings.ToUpper(strings.TrimSpace(rawInv))
		if inv != "" {
			reqInvSet[inv] = true
		}
	}

	// Resolve ADR documents and validate status, digest freshness, and invariants.
	if len(governedADRIDs) > 0 {
		resolvedDocs, missingADRs, conflictingADRs, hasOverrideDocs := resolveCompletenessADRDocuments(parent, governedADRIDs, opts)
		if len(conflictingADRs) > 0 {
			addErr("conflicting_adr_draft", fmt.Sprintf("conflicting ADR content between docs/adr/ and embedded planfi-adr-draft for %s", strings.Join(conflictingADRs, ", ")))
		}
		if len(missingADRs) > 0 {
			addErr("missing_adr_content", fmt.Sprintf("cannot resolve content for governed ADR(s): %s", strings.Join(missingADRs, ", ")))
		}

		for _, id := range governedADRIDs {
			doc, ok := resolvedDocs[id]
			if !ok {
				continue
			}
			adrMeta := ParseADRMetadata(id, doc)
			if isSupersededOrDeadADRStatus(adrMeta.Status) {
				res.StaleADRRevision = true
				addErr("superseded_adr_revision", fmt.Sprintf("governed %s has non-active status %q and cannot verify capability completion", id, adrMeta.Status))
			}
			for _, inv := range adrMeta.Invariants {
				reqInvSet[inv] = true
			}
		}

		if len(missingADRs) == 0 && len(conflictingADRs) == 0 && len(resolvedDocs) == len(governedADRIDs) {
			expectedDigest, _ := ComputeADRDigest(governedADRIDs, resolvedDocs)
			res.ExpectedADRDigestSHA256 = expectedDigest
			if reportDigestValid && rawReportDigest != expectedDigest {
				res.StaleADRRevision = true
				addErr("stale_adr_revision", fmt.Sprintf("report adr_digest_sha256 %s does not match current ADR digest %s", shortSHA(rawReportDigest), shortSHA(expectedDigest)))
			}
			// In the draft-only path (no disk/in-memory override), compare against
			// both resolved draft content and the trusted approval digest so an
			// edited embedded draft cannot silently supersede the approved digest.
			if !hasOverrideDocs && strings.TrimSpace(opts.ExpectedADRDigest) == "" && fallbackApprovedDigest != "" {
				if expectedDigest != fallbackApprovedDigest || (reportDigestValid && rawReportDigest != fallbackApprovedDigest) {
					res.StaleADRRevision = true
					res.ExpectedADRDigestSHA256 = fallbackApprovedDigest
					addErr("stale_adr_revision", fmt.Sprintf("embedded ADR draft digest %s disagrees with trusted approved ADR digest %s", shortSHA(expectedDigest), shortSHA(fallbackApprovedDigest)))
				}
			}
		} else if strings.TrimSpace(opts.ExpectedADRDigest) == "" && fallbackApprovedDigest != "" {
			res.ExpectedADRDigestSHA256 = fallbackApprovedDigest
			if reportDigestValid && rawReportDigest != fallbackApprovedDigest {
				res.StaleADRRevision = true
				addErr("stale_adr_revision", fmt.Sprintf("report adr_digest_sha256 %s does not match approved ADR digest %s", shortSHA(rawReportDigest), shortSHA(fallbackApprovedDigest)))
			}
		}
	} else if archModeActive && len(malformedExpectedADRs) == 0 && len(report.ADRIDs) == 0 && strings.TrimSpace(opts.ExpectedADRDigest) == "" {
		res.ExpectedADRDigestSHA256 = EmptyADRDigestSHA256
		if reportDigestValid && rawReportDigest != EmptyADRDigestSHA256 {
			res.StaleADRRevision = true
			addErr("stale_adr_revision", fmt.Sprintf("report adr_digest_sha256 %s does not match empty ADR digest %s", shortSHA(rawReportDigest), shortSHA(EmptyADRDigestSHA256)))
		}
	}

	if expDigest := strings.ToLower(strings.TrimSpace(opts.ExpectedADRDigest)); expDigest != "" {
		if res.ExpectedADRDigestSHA256 == "" {
			res.ExpectedADRDigestSHA256 = expDigest
		}
		if reportDigestValid && rawReportDigest != expDigest {
			res.StaleADRRevision = true
			addErr("stale_adr_revision", fmt.Sprintf("report adr_digest_sha256 %s does not match expected ADR digest %s", shortSHA(rawReportDigest), shortSHA(expDigest)))
		}
	}

	var requiredInvariants []string
	for inv := range reqInvSet {
		requiredInvariants = append(requiredInvariants, inv)
	}
	sort.Strings(requiredInvariants)

	// Index architectural check categories so gap severity checks resolve the
	// matching check's category even when a gap omits its own category field.
	checkCats := checkCategoryByNormID(report.ArchitecturalChecks)

	// Validate blocking_gaps, non_blocking_gaps, and optional_improvements.
	blockingGapByNormCriterion := make(map[string]BlockingGap, len(report.BlockingGaps))
	for _, g := range report.BlockingGaps {
		ra := strings.ToLower(strings.TrimSpace(g.RemediationAction))
		if ra != "" && ra != RemediationCodeFix && ra != RemediationADRAmendment {
			addErr("invalid_remediation_action", fmt.Sprintf("blocking gap %q has invalid remediation_action %q (expected code_fix or adr_amendment)", g.Criterion, g.RemediationAction))
		}
		if strings.EqualFold(strings.TrimSpace(g.Severity), "non_blocking") && isNonDowngradableGapWithChecks(g, checkCats) {
			addErr("blocking_violation_misclassified", fmt.Sprintf("blocking gap %q (%s) cannot be downgraded to severity non_blocking", g.Criterion, effectiveGapCategory(g, checkCats)))
		}
		if normCrit := strings.ToUpper(strings.TrimSpace(g.Criterion)); normCrit != "" {
			blockingGapByNormCriterion[normCrit] = g
		}
	}
	for _, g := range report.NonBlockingGaps {
		if isNonDowngradableGapWithChecks(g, checkCats) {
			addErr("blocking_violation_misclassified", fmt.Sprintf("non_blocking_gaps entry %q (%s) cannot downgrade ADR invariant or trust boundary violation", g.Criterion, effectiveGapCategory(g, checkCats)))
		}
	}
	for _, g := range report.OptionalImprovements {
		if isNonDowngradableGapWithChecks(g, checkCats) {
			addErr("blocking_violation_misclassified", fmt.Sprintf("optional_improvements entry %q (%s) cannot downgrade ADR invariant or trust boundary violation", g.Criterion, effectiveGapCategory(g, checkCats)))
		}
	}

	// Validate architectural_checks structure, SHA binding, anti-downgrade, and verdict consistency.
	seenCheckIDs := make(map[string]bool, len(report.ArchitecturalChecks))
	verifiedByCategory := make(map[string]int)
	invPresent := make(map[string]bool)

	for _, chk := range report.ArchitecturalChecks {
		id := strings.TrimSpace(chk.ID)
		if id == "" {
			addErr("invalid_arch_check_id", "architectural check entry missing id")
			continue
		}
		normID := strings.ToUpper(id)
		if seenCheckIDs[normID] {
			addErr("duplicate_arch_check_id", fmt.Sprintf("duplicate architectural check id %q", id))
			continue
		}
		seenCheckIDs[normID] = true

		cat := strings.ToLower(strings.TrimSpace(chk.Category))
		switch cat {
		case ArchCheckCategoryADRInvariant, ArchCheckCategoryCrossDomainComposition, ArchCheckCategoryExtensionUseCase, ArchCheckCategoryTrustBoundary:
		default:
			addErr("invalid_arch_check_category", fmt.Sprintf("architectural check %s has invalid category %q", id, chk.Category))
		}

		st := strings.ToLower(strings.TrimSpace(chk.Status))
		switch st {
		case ArchCheckVerified, ArchCheckPartial, ArchCheckViolated, ArchCheckNotVerified, ArchCheckDeferred:
		default:
			addErr("invalid_arch_check_status", fmt.Sprintf("architectural check %s has invalid status %q", id, chk.Status))
		}

		if cat == ArchCheckCategoryADRInvariant {
			m := strictInvIDRe.FindStringSubmatch(normID)
			if len(m) != 3 {
				addErr("invalid_arch_check_id", fmt.Sprintf("adr_invariant check %q must match INV-NNNN-XX", id))
			} else {
				expectedADR := "ADR-" + m[1]
				gotADR := strings.ToUpper(strings.TrimSpace(chk.ADRID))
				if gotADR == "" || gotADR != expectedADR {
					addErr("missing_arch_check_adr_id", fmt.Sprintf("adr_invariant check %s must declare adr_id %s (got %q)", id, expectedADR, chk.ADRID))
				}
				invPresent[normID] = true
			}
		}

		if st == ArchCheckVerified {
			if strings.TrimSpace(chk.Evidence) == "" {
				addErr("missing_arch_check_evidence", fmt.Sprintf("architectural check %s marked verified without concrete evidence", id))
			} else {
				verifiedByCategory[cat]++
			}
		}

		if chkSHA := strings.TrimSpace(chk.VerifiedSHA); chkSHA != "" && sha != "" && !shaMatches(sha, chkSHA) {
			addErr("mismatched_arch_check_sha", fmt.Sprintf("architectural check %s verified_sha %s does not match report verification_sha %s", id, shortSHA(chkSHA), shortSHA(sha)))
		}

		isProtectedCat := cat == ArchCheckCategoryADRInvariant || cat == ArchCheckCategoryTrustBoundary
		if isProtectedCat && st == ArchCheckDeferred {
			addErr("invariant_cannot_be_deferred", fmt.Sprintf("architectural check %s (%s) cannot have status deferred_or_excluded", id, cat))
		}

		sev := strings.ToLower(strings.TrimSpace(chk.Severity))
		if isProtectedCat && sev == "non_blocking" {
			addErr("blocking_violation_misclassified", fmt.Sprintf("architectural check %s (%s) cannot be downgraded to severity non_blocking", id, cat))
		}

		if verdict == "complete" && st != ArchCheckVerified {
			addErr("complete_with_architectural_violation", fmt.Sprintf("verdict complete is invalid while architectural check %s (%s) has status %q", id, cat, chk.Status))
		}

		if verdict == "incomplete" && st != ArchCheckVerified && (isProtectedCat || sev != "non_blocking") {
			g, ok := blockingGapByNormCriterion[normID]
			if !ok {
				addErr("unreported_architectural_gap", fmt.Sprintf("non-verified blocking architectural check %s (%s) must have a matching blocking_gaps entry", id, cat))
			} else if strings.EqualFold(strings.TrimSpace(g.Severity), "non_blocking") {
				if isProtectedCat {
					addErr("blocking_violation_misclassified", fmt.Sprintf("non-verified %s check %s cannot be matched by a non_blocking gap", cat, id))
				} else {
					addErr("unreported_architectural_gap", fmt.Sprintf("non-verified blocking architectural check %s (%s) cannot be satisfied by a non_blocking gap", id, cat))
				}
			}
		}
	}

	// Coverage enforcement in active architectural verification mode.
	if archModeActive {
		for _, id := range expectedADRIDs {
			if !reportADRSet[id] {
				res.MissingADRIDs = append(res.MissingADRIDs, id)
				addErr("missing_approved_adr", fmt.Sprintf("report omits required approved ADR %s", id))
			}
		}
		sort.Strings(res.MissingADRIDs)

		for _, inv := range requiredInvariants {
			if !invPresent[inv] {
				res.MissingInvariants = append(res.MissingInvariants, inv)
				addErr("missing_invariant_evidence", fmt.Sprintf("report omits required ADR invariant %s", inv))
			}
		}
		sort.Strings(res.MissingInvariants)

		if verdict == "complete" {
			requiredCategories := []string{
				ArchCheckCategoryCrossDomainComposition,
				ArchCheckCategoryExtensionUseCase,
				ArchCheckCategoryTrustBoundary,
			}
			for _, cat := range requiredCategories {
				if verifiedByCategory[cat] == 0 {
					res.MissingArchitecturalCategories = append(res.MissingArchitecturalCategories, cat)
					addErr("missing_architectural_category", fmt.Sprintf("verdict complete requires at least one verified %s architectural check", cat))
				}
			}
			sort.Strings(res.MissingArchitecturalCategories)
		}
	}

	res.Valid = len(res.Errors) == 0
	return res
}

// PlanRemediationSlices creates idempotent, narrowly scoped corrective child
// issues for blocking gaps found during completeness verification, routes
// optional improvements to NonBlockingFollowUps, or escalates the parent
// capability to needs-human when ADR-amendment boundaries (INV-0000-02) or
// configurable remediation limits are hit.
func PlanRemediationSlices(parent Issue, st CapabilityStatus, report CompletenessReport, existingIssues []Issue, cfg Config) RemediationPlan {
	cfg = normalizeConfig(cfg)
	plan := RemediationPlan{
		CapabilityIssue: parent.Number,
	}

	checkCats := checkCategoryByNormID(report.ArchitecturalChecks)

	for _, g := range report.NonBlockingGaps {
		if !isNonDowngradableGapWithChecks(g, checkCats) {
			plan.NonBlockingFollowUps = append(plan.NonBlockingFollowUps, g)
		}
	}
	for _, g := range report.OptionalImprovements {
		if !isNonDowngradableGapWithChecks(g, checkCats) {
			plan.NonBlockingFollowUps = append(plan.NonBlockingFollowUps, g)
		}
	}

	var blocking []BlockingGap
	for _, g := range report.BlockingGaps {
		if strings.EqualFold(strings.TrimSpace(g.Severity), "non_blocking") && !isNonDowngradableGapWithChecks(g, checkCats) {
			plan.NonBlockingFollowUps = append(plan.NonBlockingFollowUps, g)
			continue
		}
		blocking = append(blocking, g)
	}
	if len(blocking) == 0 {
		return plan
	}

	// Immediate needs-human escalation when any blocking gap requires amending
	// an Accepted ADR (INV-0000-02 immutability boundary).
	if reason := adrAmendmentEscalationReason(parent.Number, report); reason != "" {
		plan.EscalateNeedsHuman = true
		plan.EscalationReason = reason
		plan.CorrectiveSlices = nil
		plan.DecisionRequest = fmt.Sprintf(
			"Capability #%d has blocking architectural violation(s) marked remediation_action=adr_amendment (%s). Decide whether to fix the implementation to comply with the Accepted ADR or supersede the ADR with a new ADR.",
			parent.Number, reason,
		)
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

	type plannedGapKey struct {
		crit string
		cat  string
		key  string
	}
	plannedMeta := make([]plannedGapKey, len(blocking))
	baseKeyCounts := make(map[string]int, len(blocking))
	for i, gap := range blocking {
		crit := strings.TrimSpace(gap.Criterion)
		if crit == "" {
			crit = fmt.Sprintf("gap-%d", i+1)
		}
		cat := effectiveGapCategory(gap, checkCats)
		key := buildCorrectiveSliceKey(parent.Number, cat, crit, attempt, "")
		plannedMeta[i] = plannedGapKey{crit: crit, cat: cat, key: key}
		baseKeyCounts[key]++
	}

	usedKeys := make(map[string]bool, len(blocking))
	alreadyExists := make(map[string]int)
	plannedCount := 0
	for i, gap := range blocking {
		crit := plannedMeta[i].crit
		cat := plannedMeta[i].cat
		key := plannedMeta[i].key
		if baseKeyCounts[key] > 1 || usedKeys[key] {
			normCrit := strings.ToLower(strings.TrimSpace(crit))
			disambig := sha256Hex(fmt.Sprintf("planfi-slice-key-collision/v1\n%s\n%s", cat, normCrit))[:8]
			key = buildCorrectiveSliceKey(parent.Number, cat, crit, attempt, disambig)
			for n := 2; usedKeys[key]; n++ {
				key = buildCorrectiveSliceKey(parent.Number, cat, crit, attempt, fmt.Sprintf("%s-%d", disambig, n))
			}
		}
		usedKeys[key] = true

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
			IsCorrective:         true,
			RemediationCriterion: crit,
			Complexity:           "small",
		}
		if cat == ArchCheckCategoryADRInvariant || strictInvIDRe.MatchString(strings.ToUpper(crit)) {
			meta.SatisfiesInvariants = []string{strings.ToUpper(crit)}
		} else if cat == "" || cat == "ac" {
			meta.SatisfiesCriteria = []string{crit}
		}
		metaJSON, _ := json.Marshal(meta)

		var body strings.Builder
		fmt.Fprintf(&body, "Parent capability: #%d\n", parent.Number)
		fmt.Fprintf(&body, "<!-- planfi-slice-key: %s -->\n", key)
		fmt.Fprintf(&body, "<!-- planfi-slice-meta: %s -->\n\n", string(metaJSON))
		if cat != "" && cat != "ac" {
			fmt.Fprintf(&body, "## Failing Architectural Check (`%s`)\n- %s: %s\n", cat, crit, gap.Description)
			if adr := strings.ToUpper(strings.TrimSpace(gap.ADRID)); adr != "" {
				fmt.Fprintf(&body, "- Governing ADR: `%s`\n", adr)
			}
			body.WriteByte('\n')
		} else {
			fmt.Fprintf(&body, "## Failing Acceptance Criterion\n- %s: %s\n\n", crit, gap.Description)
		}
		fmt.Fprintf(&body, "## Verification Evidence (SHA `%s`)\n", shortSHA(report.VerificationSHA))
		if digest := strings.TrimSpace(report.ADRDigestSHA256); digest != "" {
			fmt.Fprintf(&body, "- ADR Digest (`planfi-adr-digest/v1`): `%s`\n", digest)
		}
		fmt.Fprintf(&body, "%s\n\n", gap.Evidence)
		fmt.Fprintf(&body, "## Scope\nAddress only blocking gap `%s` and add targeted regression/integration tests proving the requirement passes. Do not weaken or modify any Accepted ADR (`INV-0000-02`).\n", crit)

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
