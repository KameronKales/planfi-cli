package factorycontrol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	ScopeSingleSlice             = "single-slice"
	ScopeMultiSliceCapability    = "multi-slice-capability"
	LabelTypeCapability          = "type:capability"
	LabelTypeSlice               = "type:slice"
	LabelScopeSingleSlice        = "scope:single-slice"
	LabelScopeMultiSlice         = "scope:multi-slice-capability"
	LabelStageArchReview         = "stage:arch-review"
	LabelStageDecompose          = "stage:decompose"
	LabelStageVerify             = "stage:verify"
	LabelArchReviewRequired      = "arch-review:required"
	DefaultVerticalSliceMaxLOC   = 400
	DefaultMaxArchReviewAttempts = 3
)

var (
	parentRefRe      = regexp.MustCompile(`(?im)^\s*(?:parent|parent\s+capability)\s*:\s*#([1-9][0-9]*)\b`)
	dependsOnLineRe  = regexp.MustCompile(`(?im)^\s*depends[-_\s]?on\s*:\s*(.+)$`)
	issueNumTokenRe  = regexp.MustCompile(`#([1-9][0-9]*)\b`)
	sliceKeyMarkerRe = regexp.MustCompile(`<!--\s*planfi-slice-key\s*:\s*([^\s>]+)\s*-->`)
)

// AcceptanceCriterion defines a single numbered parent capability acceptance criterion.
type AcceptanceCriterion struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
	Deferred    bool   `json:"deferred,omitempty"`
}

// CapabilityMeta stores structured metadata for a parent capability issue.
type CapabilityMeta struct {
	DependsOn                   []int                 `json:"depends_on,omitempty"`
	AcceptanceCriteria          []AcceptanceCriterion `json:"acceptance_criteria,omitempty"`
	ApprovedADRIDs              []string              `json:"approved_adr_ids,omitempty"`
	SharedContracts             []string              `json:"shared_contracts,omitempty"`
	Exclusions                  []string              `json:"exclusions,omitempty"`
	VerificationAttempts        int                   `json:"verification_attempts,omitempty"`
	FollowUpSlicesGenerated     int                   `json:"follow_up_slices_generated,omitempty"`
	TotalWorkerExecutions       int                   `json:"total_worker_executions,omitempty"`
	CumulativeDurationSeconds   int                   `json:"cumulative_duration_seconds,omitempty"`
	TotalTokens                 int                   `json:"total_tokens,omitempty"`
	RequiresDecompositionReview bool                  `json:"requires_decomposition_review,omitempty"`
}

// SliceMeta stores structured metadata for a child implementation slice issue.
type SliceMeta struct {
	ParentCapability     int      `json:"parent_capability"`
	SliceKey             string   `json:"slice_key,omitempty"`
	DependsOn            []int    `json:"depends_on,omitempty"`
	DependsOnKeys        []string `json:"depends_on_keys,omitempty"`
	SatisfiesCriteria    []string `json:"satisfies_criteria,omitempty"`
	SatisfiesInvariants  []string `json:"satisfies_invariants,omitempty"`
	IsCorrective         bool     `json:"is_corrective,omitempty"`
	RemediationCriterion string   `json:"remediation_criterion,omitempty"`
	Complexity           string   `json:"complexity,omitempty"`
}

// ScopeAssessment captures the structured scope estimate produced during
// product specification to classify single-slice vs multi-slice-capability work.
type ScopeAssessment struct {
	Classification         string   `json:"classification,omitempty"`
	Complexity             string   `json:"complexity,omitempty"`
	EstimatedLOC           int      `json:"estimated_loc,omitempty"`
	AffectedDomains        []string `json:"affected_domains,omitempty"`
	NewOrModifiedContracts []string `json:"new_or_modified_contracts,omitempty"`
	FinancialRisk          string   `json:"financial_risk,omitempty"`
	IntegrationPoints      []string `json:"integration_points,omitempty"`
	TestingRequirements    []string `json:"testing_requirements,omitempty"`
	ExternalDependencies   []string `json:"external_dependencies,omitempty"`
	MultipleUserOutcomes   bool     `json:"multiple_user_outcomes,omitempty"`
	MultipleEngines        bool     `json:"multiple_engines,omitempty"`
	JurisdictionRules      bool     `json:"jurisdiction_rules,omitempty"`
	StorageMigration       bool     `json:"storage_migration,omitempty"`
	SecurityBoundary       bool     `json:"security_boundary,omitempty"`
	BreakingContract       bool     `json:"breaking_contract,omitempty"`
	PriorScopeTimeouts     int      `json:"prior_scope_timeouts,omitempty"`
	Reasons                []string `json:"reasons,omitempty"`
}

// ChildProgress tracks deterministic progress for a single child slice.
type ChildProgress struct {
	Number            int      `json:"number"`
	Title             string   `json:"title"`
	SliceKey          string   `json:"slice_key,omitempty"`
	State             string   `json:"state"`
	Stage             string   `json:"stage,omitempty"`
	Merged            bool     `json:"merged"`
	MergedPR          int      `json:"merged_pr,omitempty"`
	OpenPR            int      `json:"open_pr,omitempty"`
	Runnable          bool     `json:"runnable"`
	BlockedBy         []int    `json:"blocked_by,omitempty"`
	BlockedByKeys     []string `json:"blocked_by_keys,omitempty"`
	SatisfiesCriteria []string `json:"satisfies_criteria,omitempty"`
	IsCorrective      bool     `json:"is_corrective,omitempty"`
}

// CapabilityStatus is the deterministically derived state of a parent capability.
type CapabilityStatus struct {
	CapabilityIssue             int             `json:"capability_issue"`
	Title                       string          `json:"title"`
	State                       string          `json:"state"`
	Stage                       string          `json:"stage,omitempty"`
	BlockedBy                   []int           `json:"blocked_by,omitempty"`
	DependencyCycle             bool            `json:"dependency_cycle,omitempty"`
	ChildrenTotal               int             `json:"children_total"`
	ChildrenMerged              int             `json:"children_merged"`
	ChildrenInFlight            int             `json:"children_in_flight"`
	ChildrenRunnable            int             `json:"children_runnable"`
	ChildrenBlocked             int             `json:"children_blocked"`
	ChildIssues                 []ChildProgress `json:"child_issues,omitempty"`
	CriteriaTotal               int             `json:"criteria_total"`
	CriteriaCovered             int             `json:"criteria_covered"`
	CriteriaVerified            int             `json:"criteria_verified"`
	ADRIDs                      []string        `json:"adr_ids,omitempty"`
	ADRDigestSHA256             string          `json:"adr_digest_sha256,omitempty"`
	ArchitecturalChecksTotal    int             `json:"architectural_checks_total,omitempty"`
	ArchitecturalChecksVerified int             `json:"architectural_checks_verified,omitempty"`
	VerificationStatus          string          `json:"verification_status"`
	VerificationSHA             string          `json:"verification_sha,omitempty"`
	VerificationAttempts        int             `json:"verification_attempts"`
	CorrectiveSlicesGenerated   int             `json:"corrective_slices_generated"`
	TotalWorkerExecutions       int             `json:"total_worker_executions"`
	TotalTokens                 int             `json:"total_tokens,omitempty"`
	CumulativeDurationSeconds   int             `json:"cumulative_duration_seconds,omitempty"`
	LeadTimeSeconds             int64           `json:"lead_time_seconds,omitempty"`
	BlockingGaps                []BlockingGap   `json:"blocking_gaps,omitempty"`
	RemediationLimitExceeded    bool            `json:"remediation_limit_exceeded,omitempty"`
	RemediationLimitReason      string          `json:"remediation_limit_reason,omitempty"`
	EscalationReason            string          `json:"escalation_reason,omitempty"`
	SummaryText                 string          `json:"summary_text"`
}

// CapabilityTelemetry aggregates capability-level observability across the factory.
type CapabilityTelemetry struct {
	ActiveCapabilities        int `json:"active_capabilities"`
	VerifiedCapabilities      int `json:"verified_capabilities"`
	TotalChildren             int `json:"total_children"`
	MergedChildren            int `json:"merged_children"`
	RunnableChildren          int `json:"runnable_children"`
	BlockedChildren           int `json:"blocked_children"`
	OutstandingBlockingGaps   int `json:"outstanding_blocking_gaps"`
	CorrectiveSlicesGenerated int `json:"corrective_slices_generated"`
	TotalTokens               int `json:"total_tokens,omitempty"`
	CumulativeDurationSeconds int `json:"cumulative_duration_seconds,omitempty"`
}

// AssessScope deterministically classifies a specification as single-slice or
// multi-slice-capability based on structured complexity and risk signals.
// LOC is treated as a heuristic, not a hard correctness constraint.
func AssessScope(sa ScopeAssessment) (string, []string) {
	var reasons []string
	if sa.MultipleUserOutcomes {
		reasons = append(reasons, "multiple independently valuable user outcomes")
	}
	if sa.MultipleEngines {
		reasons = append(reasons, "multiple financial calculation engines")
	}
	if len(sa.AffectedDomains) >= 3 {
		reasons = append(reasons, fmt.Sprintf("broad cross-domain scope (%d domains)", len(sa.AffectedDomains)))
	}
	if len(sa.NewOrModifiedContracts) >= 3 {
		reasons = append(reasons, fmt.Sprintf("multiple new or modified public contracts (%d)", len(sa.NewOrModifiedContracts)))
	}
	if sa.JurisdictionRules {
		reasons = append(reasons, "significant jurisdiction-specific financial rules")
	}
	if sa.EstimatedLOC > DefaultVerticalSliceMaxLOC*3/2 {
		reasons = append(reasons, fmt.Sprintf("estimated implementation (%d LOC) substantially exceeds 150-400 LOC vertical-slice target", sa.EstimatedLOC))
	}
	if sa.PriorScopeTimeouts > 0 {
		reasons = append(reasons, fmt.Sprintf("prior execution timeout/token exhaustion attributable to scope (%d)", sa.PriorScopeTimeouts))
	}
	if strings.EqualFold(strings.TrimSpace(sa.Complexity), "high") &&
		(len(sa.AffectedDomains) >= 2 || len(sa.IntegrationPoints) >= 3) {
		reasons = append(reasons, "high complexity across multiple integration points")
	}

	explicit := strings.ToLower(strings.TrimSpace(sa.Classification))
	if explicit == ScopeMultiSliceCapability {
		if len(reasons) == 0 {
			reasons = append(reasons, "explicitly classified as multi-slice-capability")
		}
		return ScopeMultiSliceCapability, reasons
	}
	if len(reasons) > 0 {
		return ScopeMultiSliceCapability, reasons
	}
	return ScopeSingleSlice, nil
}

// IsCapabilityIssue reports whether an issue represents a parent capability.
func IsCapabilityIssue(iss Issue) bool {
	if hasLabel(iss.Labels, LabelTypeCapability) {
		return true
	}
	if iss.Capability != nil {
		return true
	}
	if len(iss.SubIssues) > 0 {
		return true
	}
	if _, ok := extractJSONMarker[CapabilityMeta](iss, "planfi-capability-meta"); ok {
		return true
	}
	return false
}

// ResolveCapabilityMeta returns structured capability metadata from the issue
// struct, embedded machine-readable markers in the body/comments, or plain
// `Depends on: #<N>` lines in the issue body.
func ResolveCapabilityMeta(iss Issue) *CapabilityMeta {
	var meta CapabilityMeta
	found := false
	if iss.Capability != nil {
		meta = *iss.Capability
		meta.DependsOn = append([]int(nil), iss.Capability.DependsOn...)
		found = true
	} else if parsed, ok := extractJSONMarker[CapabilityMeta](iss, "planfi-capability-meta"); ok {
		meta = parsed
		found = true
	}
	if len(meta.DependsOn) == 0 {
		for _, m := range dependsOnLineRe.FindAllStringSubmatch(iss.Body, -1) {
			if len(m) == 2 {
				for _, tok := range issueNumTokenRe.FindAllStringSubmatch(m[1], -1) {
					if n, err := strconv.Atoi(tok[1]); err == nil && n > 0 && n != iss.Number {
						meta.DependsOn = appendUniqueInt(meta.DependsOn, n)
						found = true
					}
				}
			}
		}
	} else {
		var cleaned []int
		for _, n := range meta.DependsOn {
			if n > 0 && n != iss.Number {
				cleaned = appendUniqueInt(cleaned, n)
			}
		}
		meta.DependsOn = cleaned
	}
	if !found {
		return nil
	}
	return &meta
}

// ResolveSliceMeta returns structured slice metadata from the issue struct,
// native parent_issue field, or embedded machine-readable markers.
func ResolveSliceMeta(iss Issue) *SliceMeta {
	var meta SliceMeta
	found := false
	if iss.Slice != nil {
		meta = *iss.Slice
		found = true
	} else if parsed, ok := extractJSONMarker[SliceMeta](iss, "planfi-slice-meta"); ok {
		meta = parsed
		found = true
	}
	if meta.ParentCapability == 0 && iss.ParentIssue > 0 {
		meta.ParentCapability = iss.ParentIssue
		found = true
	}
	if meta.ParentCapability == 0 {
		if m := parentRefRe.FindStringSubmatch(iss.Body); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				meta.ParentCapability = n
				found = true
			}
		}
	}
	if meta.SliceKey == "" {
		if m := sliceKeyMarkerRe.FindStringSubmatch(iss.Body); len(m) == 2 {
			meta.SliceKey = strings.TrimSpace(m[1])
			found = true
		}
	}
	if len(meta.DependsOn) == 0 {
		for _, m := range dependsOnLineRe.FindAllStringSubmatch(iss.Body, -1) {
			if len(m) == 2 {
				for _, tok := range issueNumTokenRe.FindAllStringSubmatch(m[1], -1) {
					if n, err := strconv.Atoi(tok[1]); err == nil && n > 0 {
						meta.DependsOn = appendUniqueInt(meta.DependsOn, n)
						found = true
					}
				}
			}
		}
	}
	if !found && hasLabel(iss.Labels, LabelTypeSlice) {
		found = true
	}
	if !found {
		return nil
	}
	return &meta
}

// ResolveScopeAssessment returns the structured ScopeAssessment for an issue.
func ResolveScopeAssessment(iss Issue) *ScopeAssessment {
	if iss.ScopeAssessment != nil {
		cp := *iss.ScopeAssessment
		return &cp
	}
	if parsed, ok := extractJSONMarker[ScopeAssessment](iss, "planfi-scope-assessment"); ok {
		return &parsed
	}
	if hasLabel(iss.Labels, LabelScopeMultiSlice) {
		return &ScopeAssessment{Classification: ScopeMultiSliceCapability}
	}
	if hasLabel(iss.Labels, LabelScopeSingleSlice) {
		return &ScopeAssessment{Classification: ScopeSingleSlice}
	}
	return nil
}

// ResolveDecompositionPlan returns the structured DecompositionPlan for an issue.
func ResolveDecompositionPlan(iss Issue) *DecompositionPlan {
	if iss.Decomposition != nil {
		cp := *iss.Decomposition
		return &cp
	}
	if parsed, ok := extractJSONMarker[DecompositionPlan](iss, "planfi-decomposition"); ok {
		return &parsed
	}
	return nil
}

// ResolveCompletenessReports returns all completeness reports attached to a capability.
func ResolveCompletenessReports(iss Issue) []CompletenessReport {
	if len(iss.CompletenessReports) > 0 {
		out := make([]CompletenessReport, len(iss.CompletenessReports))
		copy(out, iss.CompletenessReports)
		return out
	}
	return extractAllJSONMarkers[CompletenessReport](iss, "planfi-completeness-report")
}

func extractJSONMarker[T any](iss Issue, marker string) (T, bool) {
	all := extractAllJSONMarkers[T](iss, marker)
	if len(all) == 0 {
		var zero T
		return zero, false
	}
	// Prefer the latest marker (comments are appended chronologically after body).
	return all[len(all)-1], true
}

func extractAllJSONMarkers[T any](iss Issue, marker string) []T {
	prefix := "<!-- " + marker + ":"
	var texts []string
	if iss.Body != "" {
		texts = append(texts, iss.Body)
	}
	comments := append([]Comment(nil), iss.Comments...)
	sort.Slice(comments, func(i, j int) bool {
		if !comments[i].CreatedAt.Equal(comments[j].CreatedAt) {
			return comments[i].CreatedAt.Before(comments[j].CreatedAt)
		}
		return comments[i].ID < comments[j].ID
	})
	for _, c := range comments {
		if !isTrustedAssociation(c.AuthorAssociation) {
			continue
		}
		if c.Body != "" {
			texts = append(texts, c.Body)
		}
	}

	var out []T
	for _, text := range texts {
		search := text
		for {
			idx := strings.Index(search, prefix)
			if idx < 0 {
				break
			}
			rest := search[idx+len(prefix):]
			end := strings.Index(rest, "-->")
			if end < 0 {
				break
			}
			payload := strings.TrimSpace(rest[:end])
			var val T
			if err := json.Unmarshal([]byte(payload), &val); err == nil {
				out = append(out, val)
			}
			search = rest[end+3:]
		}
	}
	return out
}

// mapMergedPRsByIssue maps each issue number to the highest-numbered merged PR
// that closes/links it.
func mapMergedPRsByIssue(prs []PullRequest) map[int]*PullRequest {
	out := map[int]*PullRequest{}
	for i := range prs {
		pr := &prs[i]
		if !pr.Merged {
			continue
		}
		linked := linkedIssuesForPR(*pr)
		for _, issueNum := range linked {
			if prev, ok := out[issueNum]; !ok || pr.Number > prev.Number {
				out[issueNum] = pr
			}
		}
	}
	return out
}

func linkedIssuesForPR(pr PullRequest) []int {
	linked := append([]int(nil), pr.LinkedIssues...)
	for _, m := range issueRefRe.FindAllStringSubmatch(pr.Body, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			linked = appendUniqueInt(linked, n)
		}
	}
	if len(linked) == 0 && pr.HeadRef != "" {
		if m := branchNumRe.FindStringSubmatch(pr.HeadRef); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				linked = appendUniqueInt(linked, n)
			}
		}
	}
	return linked
}

// latestMainHeadSHA returns the most recent head SHA seen across completed
// main workflow runs or merged PRs (for completeness report freshness checks).
func latestMainHeadSHA(snap Snapshot) string {
	var bestTime time.Time
	var bestID int64
	var sha string
	for _, run := range snap.MainRuns {
		if isControlPlaneWorkflow(run.Name, run.Path) || strings.TrimSpace(run.HeadSHA) == "" {
			continue
		}
		if sha == "" || run.CreatedAt.After(bestTime) || (run.CreatedAt.Equal(bestTime) && run.ID > bestID) {
			bestTime = run.CreatedAt
			bestID = run.ID
			sha = strings.TrimSpace(run.HeadSHA)
		}
	}
	return sha
}

// BuildCapabilityStatuses deterministically computes progress, dependency
// unblocking, acceptance-criteria coverage, and verification status for every
// parent capability in the snapshot.
func BuildCapabilityStatuses(snap Snapshot, cfg Config) ([]CapabilityStatus, *CapabilityTelemetry, map[int][]int, map[int][]string) {
	cfg = normalizeConfig(cfg)
	openPRByIssue := mapOpenPRsByIssue(snap.PullRequests, snap.Repository)
	mergedPRByIssue := mapMergedPRsByIssue(snap.PullRequests)

	issueByNum := make(map[int]Issue, len(snap.Issues))
	sliceByIssue := make(map[int]*SliceMeta)
	childrenByParent := make(map[int][]Issue)
	childByKey := make(map[string]Issue)

	for _, iss := range snap.Issues {
		issueByNum[iss.Number] = iss
		if sm := ResolveSliceMeta(iss); sm != nil {
			sliceByIssue[iss.Number] = sm
			if sm.ParentCapability > 0 {
				childrenByParent[sm.ParentCapability] = append(childrenByParent[sm.ParentCapability], iss)
			}
			if sm.SliceKey != "" {
				childByKey[sm.SliceKey] = iss
			}
		}
	}

	// Also honor native GitHub sub_issues lists on parent capabilities.
	for _, iss := range snap.Issues {
		if !IsCapabilityIssue(iss) {
			continue
		}
		seen := map[int]bool{}
		for _, ch := range childrenByParent[iss.Number] {
			seen[ch.Number] = true
		}
		for _, subNum := range iss.SubIssues {
			if seen[subNum] {
				continue
			}
			if child, ok := issueByNum[subNum]; ok {
				childrenByParent[iss.Number] = append(childrenByParent[iss.Number], child)
				seen[subNum] = true
			}
		}
	}

	blockedByNums := make(map[int][]int)
	blockedByKeys := make(map[int][]string)

	// Evaluate dependency satisfaction for every slice in the snapshot.
	for _, iss := range snap.Issues {
		sm := sliceByIssue[iss.Number]
		if sm == nil {
			continue
		}
		for _, depNum := range sm.DependsOn {
			if mergedPRByIssue[depNum] == nil {
				blockedByNums[iss.Number] = appendUniqueInt(blockedByNums[iss.Number], depNum)
			}
		}
		for _, depKey := range sm.DependsOnKeys {
			depIss, ok := childByKey[depKey]
			if !ok {
				blockedByKeys[iss.Number] = appendUniqueString(blockedByKeys[iss.Number], depKey)
				continue
			}
			if mergedPRByIssue[depIss.Number] == nil {
				blockedByNums[iss.Number] = appendUniqueInt(blockedByNums[iss.Number], depIss.Number)
			}
		}
		sort.Ints(blockedByNums[iss.Number])
		sort.Strings(blockedByKeys[iss.Number])
	}

	mainHead := latestMainHeadSHA(snap)
	var statuses []CapabilityStatus
	telemetry := &CapabilityTelemetry{}

	var parents []Issue
	for _, iss := range snap.Issues {
		if IsCapabilityIssue(iss) {
			parents = append(parents, iss)
		}
	}
	sort.Slice(parents, func(i, j int) bool { return parents[i].Number < parents[j].Number })

	capDepsByIssue := make(map[int][]int, len(parents))
	for _, parent := range parents {
		if meta := ResolveCapabilityMeta(parent); meta != nil && len(meta.DependsOn) > 0 {
			capDepsByIssue[parent.Number] = append([]int(nil), meta.DependsOn...)
		}
	}

	for _, parent := range parents {
		meta := ResolveCapabilityMeta(parent)
		children := append([]Issue(nil), childrenByParent[parent.Number]...)
		sort.Slice(children, func(i, j int) bool { return children[i].Number < children[j].Number })

		st := CapabilityStatus{
			CapabilityIssue: parent.Number,
			Title:           parent.Title,
			State:           parent.State,
			Stage:           issueStage(parent.Labels),
		}
		if deps := capDepsByIssue[parent.Number]; len(deps) > 0 {
			for _, depNum := range deps {
				depIss, ok := issueByNum[depNum]
				if !ok || isOpen(depIss.State) {
					st.BlockedBy = appendUniqueInt(st.BlockedBy, depNum)
				}
			}
			sort.Ints(st.BlockedBy)
			if hasCapabilityDependencyCycle(parent.Number, capDepsByIssue) {
				st.DependencyCycle = true
				if len(st.BlockedBy) == 0 {
					st.BlockedBy = append([]int(nil), deps...)
					sort.Ints(st.BlockedBy)
				}
			}
		}

		requiredACs := map[string]bool{}
		if meta != nil {
			for _, ac := range meta.AcceptanceCriteria {
				if ac.Required && !ac.Deferred {
					requiredACs[ac.ID] = true
				}
			}
			st.VerificationAttempts = meta.VerificationAttempts
			st.CorrectiveSlicesGenerated = meta.FollowUpSlicesGenerated
			st.TotalWorkerExecutions = meta.TotalWorkerExecutions
			st.TotalTokens = meta.TotalTokens
			st.CumulativeDurationSeconds = meta.CumulativeDurationSeconds
		}
		st.CriteriaTotal = len(requiredACs)

		coveredACs := map[string]bool{}
		correctiveCount := 0
		totalExecutions := st.TotalWorkerExecutions
		totalTokens := st.TotalTokens
		totalDuration := st.CumulativeDurationSeconds

		for _, ch := range children {
			sm := sliceByIssue[ch.Number]
			mergedPR := mergedPRByIssue[ch.Number]
			openPR := openPRByIssue[ch.Number]
			isMerged := mergedPR != nil

			cp := ChildProgress{
				Number:        ch.Number,
				Title:         ch.Title,
				State:         ch.State,
				Stage:         issueStage(ch.Labels),
				Merged:        isMerged,
				BlockedBy:     blockedByNums[ch.Number],
				BlockedByKeys: blockedByKeys[ch.Number],
			}
			if sm != nil {
				cp.SliceKey = sm.SliceKey
				cp.SatisfiesCriteria = append([]string(nil), sm.SatisfiesCriteria...)
				cp.IsCorrective = sm.IsCorrective
				if sm.IsCorrective {
					correctiveCount++
				}
			}
			if mergedPR != nil {
				cp.MergedPR = mergedPR.Number
			}
			if openPR != nil {
				cp.OpenPR = openPR.Number
			}

			if ch.WorkerTokens > 0 && (meta == nil || meta.TotalTokens == 0) {
				totalTokens += ch.WorkerTokens
			}
			if ch.WorkerDurationSeconds > 0 && (meta == nil || meta.CumulativeDurationSeconds == 0) {
				totalDuration += ch.WorkerDurationSeconds
			}
			if ch.Attempts > 0 && (meta == nil || meta.TotalWorkerExecutions == 0) {
				totalExecutions += ch.Attempts
			}

			st.ChildrenTotal++
			if isMerged {
				st.ChildrenMerged++
				if sm != nil {
					for _, acID := range sm.SatisfiesCriteria {
						if len(requiredACs) == 0 || requiredACs[acID] {
							coveredACs[acID] = true
						}
					}
				}
			} else if isOpen(ch.State) {
				if openPR != nil {
					st.ChildrenInFlight++
				} else if len(cp.BlockedBy) > 0 || len(cp.BlockedByKeys) > 0 || hasLabel(ch.Labels, "needs-human") {
					st.ChildrenBlocked++
				} else if cp.Stage == "ready" {
					cp.Runnable = true
					st.ChildrenRunnable++
				} else {
					st.ChildrenBlocked++
				}
			}
			st.ChildIssues = append(st.ChildIssues, cp)
		}

		if correctiveCount > st.CorrectiveSlicesGenerated {
			st.CorrectiveSlicesGenerated = correctiveCount
		}
		st.TotalWorkerExecutions = totalExecutions
		st.TotalTokens = totalTokens
		st.CumulativeDurationSeconds = totalDuration
		st.CriteriaCovered = len(coveredACs)

		// Evaluate remediation / verification limits.
		if reason := checkRemediationLimits(st, cfg); reason != "" {
			st.RemediationLimitExceeded = true
			st.RemediationLimitReason = reason
		}

		// Evaluate completeness reports.
		reports := ResolveCompletenessReports(parent)
		if len(reports) > st.VerificationAttempts {
			st.VerificationAttempts = len(reports)
		}
		if reason := checkRemediationLimits(st, cfg); reason != "" {
			st.RemediationLimitExceeded = true
			st.RemediationLimitReason = reason
		}

		allChildrenMerged := st.ChildrenTotal > 0 && st.ChildrenMerged == st.ChildrenTotal
		if len(reports) > 0 {
			latest := reports[len(reports)-1]
			val := ValidateCompletenessReportWithOptions(parent, latest, mainHead, CompletenessValidationOptions{
				ADRRootDir: cfg.ADRRootDir,
			})
			st.VerificationSHA = latest.VerificationSHA
			st.CriteriaVerified = latest.CriteriaVerified
			if val.Valid {
				st.BlockingGaps = append([]BlockingGap(nil), latest.BlockingGaps...)
			}
			if len(latest.ADRIDs) > 0 {
				st.ADRIDs = CanonicalizeADRIDs(latest.ADRIDs)
			}
			st.ADRDigestSHA256 = strings.TrimSpace(latest.ADRDigestSHA256)
			st.ArchitecturalChecksTotal = len(latest.ArchitecturalChecks)
			verifiedArch := 0
			for _, chk := range latest.ArchitecturalChecks {
				if strings.EqualFold(strings.TrimSpace(chk.Status), ArchCheckVerified) {
					verifiedArch++
				}
			}
			st.ArchitecturalChecksVerified = verifiedArch

			if val.Valid && strings.EqualFold(latest.Verdict, "complete") && allChildrenMerged {
				st.VerificationStatus = "verified"
				if !parent.CreatedAt.IsZero() && !latest.VerifiedAt.IsZero() && !latest.VerifiedAt.Before(parent.CreatedAt) {
					st.LeadTimeSeconds = int64(latest.VerifiedAt.Sub(parent.CreatedAt).Seconds())
				}
			} else if val.Valid && strings.EqualFold(latest.Verdict, "incomplete") {
				if amendmentReason := adrAmendmentEscalationReason(parent.Number, latest); amendmentReason != "" {
					st.VerificationStatus = "needs_human"
					st.EscalationReason = amendmentReason
				} else if st.RemediationLimitExceeded || hasLabel(parent.Labels, "needs-human") {
					st.VerificationStatus = "needs_human"
					if st.RemediationLimitExceeded {
						st.EscalationReason = st.RemediationLimitReason
					}
				} else {
					st.VerificationStatus = "incomplete"
				}
			} else if allChildrenMerged {
				if st.RemediationLimitExceeded || hasLabel(parent.Labels, "needs-human") {
					st.VerificationStatus = "needs_human"
					if st.RemediationLimitExceeded {
						st.EscalationReason = st.RemediationLimitReason
					}
				} else {
					st.VerificationStatus = "eligible"
				}
			} else {
				st.VerificationStatus = "pending"
			}
		} else if hasLabel(parent.Labels, "needs-human") || st.RemediationLimitExceeded {
			st.VerificationStatus = "needs_human"
			if st.RemediationLimitExceeded {
				st.EscalationReason = st.RemediationLimitReason
			}
		} else if allChildrenMerged {
			st.VerificationStatus = "eligible"
		} else {
			st.VerificationStatus = "pending"
		}

		st.SummaryText = FormatCapabilitySummary(st)
		statuses = append(statuses, st)

		// Update aggregate telemetry.
		if isOpen(parent.State) {
			telemetry.ActiveCapabilities++
		}
		if st.VerificationStatus == "verified" {
			telemetry.VerifiedCapabilities++
		}
		telemetry.TotalChildren += st.ChildrenTotal
		telemetry.MergedChildren += st.ChildrenMerged
		telemetry.RunnableChildren += st.ChildrenRunnable
		telemetry.BlockedChildren += st.ChildrenBlocked
		telemetry.OutstandingBlockingGaps += len(st.BlockingGaps)
		telemetry.CorrectiveSlicesGenerated += st.CorrectiveSlicesGenerated
		telemetry.TotalTokens += st.TotalTokens
		telemetry.CumulativeDurationSeconds += st.CumulativeDurationSeconds
	}

	if len(statuses) == 0 {
		telemetry = nil
	}
	return statuses, telemetry, blockedByNums, blockedByKeys
}

func checkRemediationLimits(st CapabilityStatus, cfg Config) string {
	if cfg.MaxVerificationAttempts > 0 && st.VerificationAttempts >= cfg.MaxVerificationAttempts && st.VerificationStatus != "verified" {
		return fmt.Sprintf("capability #%d reached max verification attempts (%d/%d); escalate to needs-human",
			st.CapabilityIssue, st.VerificationAttempts, cfg.MaxVerificationAttempts)
	}
	if cfg.MaxFollowUpSlices > 0 && st.CorrectiveSlicesGenerated >= cfg.MaxFollowUpSlices && st.VerificationStatus != "verified" {
		return fmt.Sprintf("capability #%d reached max follow-up corrective slices (%d/%d); escalate to needs-human",
			st.CapabilityIssue, st.CorrectiveSlicesGenerated, cfg.MaxFollowUpSlices)
	}
	if cfg.MaxCapabilityExecutions > 0 && st.TotalWorkerExecutions >= cfg.MaxCapabilityExecutions && st.VerificationStatus != "verified" {
		return fmt.Sprintf("capability #%d reached max total worker executions (%d/%d); escalate to needs-human",
			st.CapabilityIssue, st.TotalWorkerExecutions, cfg.MaxCapabilityExecutions)
	}
	if cfg.MaxCapabilityDurationSeconds > 0 && st.CumulativeDurationSeconds >= cfg.MaxCapabilityDurationSeconds && st.VerificationStatus != "verified" {
		return fmt.Sprintf("capability #%d reached max cumulative execution duration (%ds/%ds); escalate to needs-human",
			st.CapabilityIssue, st.CumulativeDurationSeconds, cfg.MaxCapabilityDurationSeconds)
	}
	return ""
}

// FormatCapabilitySummary renders the concise deterministic capability progress block.
func FormatCapabilitySummary(st CapabilityStatus) string {
	statusLabel := strings.ToUpper(st.VerificationStatus[:1]) + st.VerificationStatus[1:]
	if st.VerificationStatus == "needs_human" {
		statusLabel = "Needs human"
	}
	return fmt.Sprintf(
		"Capability #%d\nChildren: %d\nMerged: %d\nRunnable: %d\nBlocked: %d\nAcceptance criteria covered: %d/%d\nCompletion verification: %s",
		st.CapabilityIssue,
		st.ChildrenTotal,
		st.ChildrenMerged,
		st.ChildrenRunnable,
		st.ChildrenBlocked,
		st.CriteriaCovered,
		st.CriteriaTotal,
		statusLabel,
	)
}

func hasCapabilityDependencyCycle(start int, deps map[int][]int) bool {
	visited := make(map[int]bool)
	var dfs func(int) bool
	dfs = func(curr int) bool {
		for _, next := range deps[curr] {
			if next == start {
				return true
			}
			if visited[next] {
				continue
			}
			visited[next] = true
			if dfs(next) {
				return true
			}
		}
		return false
	}
	return dfs(start)
}

func appendUniqueString(list []string, val string) []string {
	for _, x := range list {
		if x == val {
			return list
		}
	}
	return append(list, val)
}
