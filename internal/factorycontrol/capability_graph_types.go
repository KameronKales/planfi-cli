package factorycontrol

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Canonical schema identifiers, contract versions, provenance constants, and
// default policy bounds for capability-graph/v1 and capability-graph-corpus/v1
// (ADR-0005).
const (
	CapabilityGraphSchemaV1             = "capability-graph/v1"
	CapabilityGraphCorpusSchemaV1       = "capability-graph-corpus/v1"
	CapabilityGraphContractVersionV1    = "1.0"
	DefaultCapabilityGraphPolicyVersion = "capability-graph-v1"
	CapabilityGraphProvenanceSource     = "capability_graph"
	CapabilityGraphClosureDigestDomain  = "capability-graph-closure/v1"

	// Default policy bounds (ADR-0005 / #1158).
	DefaultCapabilityGraphMaxRequestsPerPass           = 50
	DefaultCapabilityGraphFreshnessTTLSeconds          = 300  // 5 minutes
	DefaultCapabilityGraphFullReconcileIntervalSeconds = 900  // 15 minutes
	DefaultCapabilityGraphMaxHoldSeconds               = 1800 // 30 minutes (>= FullReconcileIntervalSeconds)
	DefaultCapabilityGraphMaxGraphDepth                = 8
	DefaultCapabilityGraphMaxGraphNodes                = 256
	DefaultCapabilityGraphMaxCommentPages              = 20
	DefaultCapabilityGraphMaxAssociationPages          = 20

	// Finite upper ceilings enforced by ValidateCapabilityGraphPolicy.
	MaxAllowedCapabilityGraphRequestsPerPass           = 500
	MaxAllowedCapabilityGraphFreshnessTTLSeconds       = 86400  // 24 hours
	MaxAllowedCapabilityGraphFullReconcileIntervalSecs = 86400  // 24 hours
	MaxAllowedCapabilityGraphMaxHoldSeconds            = 604800 // 7 days
	MaxAllowedCapabilityGraphDepth                     = 32
	MaxAllowedCapabilityGraphNodes                     = 4096
	MaxAllowedCapabilityGraphCommentPages              = 100
	MaxAllowedCapabilityGraphAssociationPages          = 100

	// Legacy controller recent-activity window bounds pinned for the C8
	// negative control (SimulateLegacyActivityWindow).
	LegacyRecentIssuesPageLimit = 100
	LegacyRecentPRsPageLimit    = 50
	LegacyStage2WindowDays      = 90
	LegacyManagementWindowDays  = 120
	LegacyCommentPageLimit      = 1
)

// Closed v1 gap-code enum for capability-graph/v1 (ADR-0005).
// Consumers encountering any unrecognized future gap code MUST classify it as
// indeterminate (never healthy).
const (
	CapabilityGraphGapRootPageFailed        = "root_page_failed"
	CapabilityGraphGapChildMissing          = "child_missing"
	CapabilityGraphGapAssociationAmbiguous  = "association_ambiguous"
	CapabilityGraphGapCommentPageUnreadable = "comment_page_unreadable"
	CapabilityGraphGapPrerequisiteAbsent    = "prerequisite_absent"
	CapabilityGraphGapRateLimited           = "rate_limited"
	CapabilityGraphGapStale                 = "stale"
	CapabilityGraphGapAuthorityUnproved     = "authority_unproved"
	CapabilityGraphGapRevisionUnproved      = "revision_unproved"
	CapabilityGraphGapDependencyCycle       = "dependency_cycle"
	CapabilityGraphGapSourceUnavailable     = "source_unavailable"
)

// Scheduler status vocabulary including the additive capability-graph/v1
// unknown-eligibility status (ADR-0005).
const (
	SchedulerStatusIdleNoEligibleWork           = "idle_no_eligible_work"
	SchedulerStatusWorkAvailable                = "work_available"
	SchedulerStatusP0Active                     = "p0_active"
	SchedulerStatusCapabilityEligibilityUnknown = "capability_eligibility_unknown"
)

// Management v2 completeness envelope status values shared across capabilities,
// status, roadmap, and blockers projections.
const (
	CapabilityGraphCompletenessComplete    = "complete"
	CapabilityGraphCompletenessPartial     = "partial"
	CapabilityGraphCompletenessUnavailable = "unavailable"
)

// Closed v1 qualifying merge edge-source enum (ADR-0005).
// Pluggable edge-source interfaces and config DSLs are intentionally excluded
// from v1.
const (
	CapabilityGraphEdgeSourceClosingIssueRelation          = "closing_issue_relation"
	CapabilityGraphEdgeSourceFactoryMaterializationReceipt = "factory_materialization_receipt"
)

// Consumer health classification vocabulary for forward-compatible handling of
// known and unknown gap codes, scheduler statuses, and completeness values.
const (
	ConsumerHealthHealthy       = "healthy"
	ConsumerHealthDegraded      = "degraded"
	ConsumerHealthIndeterminate = "indeterminate"
)

// Slice role and dispatch receipt status vocabularies for capability-graph/v1.
const (
	CapabilityGraphSliceRoleRequired   = "required"
	CapabilityGraphSliceRoleCorrective = "corrective"

	CapabilityGraphDispatchStatusReserved    = "reserved"
	CapabilityGraphDispatchStatusSubmitted   = "submitted"
	CapabilityGraphDispatchStatusRunning     = "running"
	CapabilityGraphDispatchStatusCompleted   = "completed"
	CapabilityGraphDispatchStatusInvalidated = "invalidated"
)

// ErrInvalidCapabilityGraphPolicy is returned when a CapabilityGraphPolicy
// violates positive finite bounds, hold-ceiling ordering, closed edge-source
// rules, target branch rules, or project repository scope invariants.
var ErrInvalidCapabilityGraphPolicy = errors.New("invalid capability graph policy")

var (
	capabilityGraphRepoSlugRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)
	capabilityGraphBranchNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	capabilityGraphSemverMinor  = regexp.MustCompile(`^([0-9]+)\.([0-9]+)$`)

	canonicalCapabilityGraphGapCodes = []string{
		CapabilityGraphGapRootPageFailed,
		CapabilityGraphGapChildMissing,
		CapabilityGraphGapAssociationAmbiguous,
		CapabilityGraphGapCommentPageUnreadable,
		CapabilityGraphGapPrerequisiteAbsent,
		CapabilityGraphGapRateLimited,
		CapabilityGraphGapStale,
		CapabilityGraphGapAuthorityUnproved,
		CapabilityGraphGapRevisionUnproved,
		CapabilityGraphGapDependencyCycle,
		CapabilityGraphGapSourceUnavailable,
	}

	canonicalCapabilityGraphEdgeSources = []string{
		CapabilityGraphEdgeSourceClosingIssueRelation,
		CapabilityGraphEdgeSourceFactoryMaterializationReceipt,
	}
)

// CanonicalCapabilityGraphGapCodes returns a copy of all 11 closed v1 gap codes.
func CanonicalCapabilityGraphGapCodes() []string {
	out := make([]string, len(canonicalCapabilityGraphGapCodes))
	copy(out, canonicalCapabilityGraphGapCodes)
	return out
}

// IsKnownCapabilityGraphGapCode reports whether code belongs to the closed v1
// gap-code enum.
func IsKnownCapabilityGraphGapCode(code string) bool {
	switch strings.TrimSpace(code) {
	case CapabilityGraphGapRootPageFailed,
		CapabilityGraphGapChildMissing,
		CapabilityGraphGapAssociationAmbiguous,
		CapabilityGraphGapCommentPageUnreadable,
		CapabilityGraphGapPrerequisiteAbsent,
		CapabilityGraphGapRateLimited,
		CapabilityGraphGapStale,
		CapabilityGraphGapAuthorityUnproved,
		CapabilityGraphGapRevisionUnproved,
		CapabilityGraphGapDependencyCycle,
		CapabilityGraphGapSourceUnavailable:
		return true
	default:
		return false
	}
}

// CanonicalCapabilityGraphEdgeSources returns a copy of the closed v1 edge
// source identifiers.
func CanonicalCapabilityGraphEdgeSources() []string {
	out := make([]string, len(canonicalCapabilityGraphEdgeSources))
	copy(out, canonicalCapabilityGraphEdgeSources)
	return out
}

// IsValidCapabilityGraphEdgeSource reports whether source belongs to the closed
// v1 edge-source enum.
func IsValidCapabilityGraphEdgeSource(source string) bool {
	switch strings.TrimSpace(source) {
	case CapabilityGraphEdgeSourceClosingIssueRelation,
		CapabilityGraphEdgeSourceFactoryMaterializationReceipt:
		return true
	default:
		return false
	}
}

// CapabilityGraphGapClassification captures forward-compatible consumer
// interpretation of a gap code. Unknown future gap codes always classify as
// indeterminate and block healthy/nominal-idle rendering.
type CapabilityGraphGapClassification struct {
	Code             string `json:"code"`
	Known            bool   `json:"known"`
	Health           string `json:"health"`
	Indeterminate    bool   `json:"indeterminate"`
	BlocksHealthy    bool   `json:"blocks_healthy"`
	AllowNominalIdle bool   `json:"allow_nominal_idle"`
}

// ClassifyCapabilityGraphGapCode classifies a gap code for v1 consumers.
// Known v1 codes classify as degraded (never healthy); empty or unrecognized
// future codes classify as indeterminate (never healthy, never nominal idle).
func ClassifyCapabilityGraphGapCode(code string) CapabilityGraphGapClassification {
	norm := strings.TrimSpace(code)
	if IsKnownCapabilityGraphGapCode(norm) {
		return CapabilityGraphGapClassification{
			Code:             norm,
			Known:            true,
			Health:           ConsumerHealthDegraded,
			Indeterminate:    false,
			BlocksHealthy:    true,
			AllowNominalIdle: false,
		}
	}
	return CapabilityGraphGapClassification{
		Code:             norm,
		Known:            false,
		Health:           ConsumerHealthIndeterminate,
		Indeterminate:    true,
		BlocksHealthy:    true,
		AllowNominalIdle: false,
	}
}

// CapabilityGraphStatusClassification captures forward-compatible consumer
// interpretation of a scheduler status value.
type CapabilityGraphStatusClassification struct {
	Status           string `json:"status"`
	Known            bool   `json:"known"`
	Health           string `json:"health"`
	Indeterminate    bool   `json:"indeterminate"`
	AllowNominalIdle bool   `json:"allow_nominal_idle"`
}

// ClassifyCapabilityGraphSchedulerStatus classifies a scheduler status value
// for v1 consumers. capability_eligibility_unknown and any unrecognized future
// status value classify as indeterminate (never healthy, never nominal idle).
func ClassifyCapabilityGraphSchedulerStatus(status string) CapabilityGraphStatusClassification {
	norm := strings.TrimSpace(status)
	switch norm {
	case SchedulerStatusIdleNoEligibleWork:
		return CapabilityGraphStatusClassification{
			Status:           norm,
			Known:            true,
			Health:           ConsumerHealthHealthy,
			Indeterminate:    false,
			AllowNominalIdle: true,
		}
	case SchedulerStatusWorkAvailable, SchedulerStatusP0Active:
		return CapabilityGraphStatusClassification{
			Status:           norm,
			Known:            true,
			Health:           ConsumerHealthHealthy,
			Indeterminate:    false,
			AllowNominalIdle: false,
		}
	case SchedulerStatusCapabilityEligibilityUnknown:
		return CapabilityGraphStatusClassification{
			Status:           norm,
			Known:            true,
			Health:           ConsumerHealthIndeterminate,
			Indeterminate:    true,
			AllowNominalIdle: false,
		}
	default:
		return CapabilityGraphStatusClassification{
			Status:           norm,
			Known:            false,
			Health:           ConsumerHealthIndeterminate,
			Indeterminate:    true,
			AllowNominalIdle: false,
		}
	}
}

// CapabilityGraphCompletenessClassification captures forward-compatible
// consumer interpretation of a v2 management completeness status.
type CapabilityGraphCompletenessClassification struct {
	Status             string `json:"status"`
	Known              bool   `json:"known"`
	Health             string `json:"health"`
	Complete           bool   `json:"complete"`
	Indeterminate      bool   `json:"indeterminate"`
	CountsObservedOnly bool   `json:"counts_observed_only"`
	AllowTotalDisplay  bool   `json:"allow_total_display"`
}

// ClassifyCapabilityGraphCompleteness classifies a completeness.status value.
// Only "complete" permits total/ratio/nominal-idle display; "partial",
// "unavailable", and any unknown future status classify as indeterminate with
// observed-only counts.
func ClassifyCapabilityGraphCompleteness(status string) CapabilityGraphCompletenessClassification {
	norm := strings.TrimSpace(status)
	switch norm {
	case CapabilityGraphCompletenessComplete:
		return CapabilityGraphCompletenessClassification{
			Status:             norm,
			Known:              true,
			Health:             ConsumerHealthHealthy,
			Complete:           true,
			Indeterminate:      false,
			CountsObservedOnly: false,
			AllowTotalDisplay:  true,
		}
	case CapabilityGraphCompletenessPartial, CapabilityGraphCompletenessUnavailable:
		return CapabilityGraphCompletenessClassification{
			Status:             norm,
			Known:              true,
			Health:             ConsumerHealthIndeterminate,
			Complete:           false,
			Indeterminate:      true,
			CountsObservedOnly: true,
			AllowTotalDisplay:  false,
		}
	default:
		return CapabilityGraphCompletenessClassification{
			Status:             norm,
			Known:              false,
			Health:             ConsumerHealthIndeterminate,
			Complete:           false,
			Indeterminate:      true,
			CountsObservedOnly: true,
			AllowTotalDisplay:  false,
		}
	}
}

// ParseCapabilityGraphContractVersion parses a "<major>.<minor>" contract
// version string for capability-graph/v1 additive versioning.
func ParseCapabilityGraphContractVersion(version string) (major, minor int, err error) {
	m := capabilityGraphSemverMinor.FindStringSubmatch(strings.TrimSpace(version))
	if len(m) != 3 {
		return 0, 0, fmt.Errorf("invalid capability-graph contract version %q (expected <major>.<minor>)", version)
	}
	major, err = strconv.Atoi(m[1])
	if err != nil {
		return 0, 0, fmt.Errorf("invalid capability-graph major version %q: %w", version, err)
	}
	minor, err = strconv.Atoi(m[2])
	if err != nil {
		return 0, 0, fmt.Errorf("invalid capability-graph minor version %q: %w", version, err)
	}
	return major, minor, nil
}

// IsCompatibleCapabilityGraphContractVersion reports whether version is
// additive-compatible with capability-graph/v1 (major == 1, minor >= 0).
// Consumers reading a newer minor version (e.g., "1.1") treat unrecognized
// additive gap codes or statuses as indeterminate via the Classify* helpers.
func IsCompatibleCapabilityGraphContractVersion(version string) bool {
	major, minor, err := ParseCapabilityGraphContractVersion(version)
	return err == nil && major == 1 && minor >= 0
}

// CapabilityGraphPolicy defines explicit, validated bounds and authority filters
// for capability-graph/v1 reconciliation (ADR-0005).
type CapabilityGraphPolicy struct {
	PolicyVersion                string   `json:"policy_version"`
	MaxRequestsPerPass           int      `json:"max_requests_per_pass"`
	FreshnessTTLSeconds          int      `json:"freshness_ttl_seconds"`
	FullReconcileIntervalSeconds int      `json:"full_reconcile_interval_seconds"`
	MaxHoldSeconds               int      `json:"max_hold_seconds"`
	MaxGraphDepth                int      `json:"max_graph_depth"`
	MaxGraphNodes                int      `json:"max_graph_nodes"`
	MaxCommentPages              int      `json:"max_comment_pages"`
	MaxAssociationPages          int      `json:"max_association_pages"`
	ProjectRepositories          []string `json:"project_repositories,omitempty"`
	AllowedRepositories          []string `json:"allowed_repositories,omitempty"`
	AllowedTargetBranches        []string `json:"allowed_target_branches"`
	AllowedEdgeSources           []string `json:"allowed_edge_sources"`
}

// DefaultCapabilityGraphPolicy returns the canonical capability-graph/v1
// baseline policy from ADR-0005. Optional projectRepos populate both
// ProjectRepositories and AllowedRepositories in normalized order.
func DefaultCapabilityGraphPolicy(projectRepos ...string) CapabilityGraphPolicy {
	var proj []string
	var allowed []string
	if len(projectRepos) > 0 {
		proj = make([]string, 0, len(projectRepos))
		allowed = make([]string, 0, len(projectRepos))
		for _, r := range projectRepos {
			norm := strings.ToLower(strings.TrimSpace(r))
			proj = append(proj, norm)
			allowed = append(allowed, norm)
		}
	}
	return CapabilityGraphPolicy{
		PolicyVersion:                DefaultCapabilityGraphPolicyVersion,
		MaxRequestsPerPass:           DefaultCapabilityGraphMaxRequestsPerPass,
		FreshnessTTLSeconds:          DefaultCapabilityGraphFreshnessTTLSeconds,
		FullReconcileIntervalSeconds: DefaultCapabilityGraphFullReconcileIntervalSeconds,
		MaxHoldSeconds:               DefaultCapabilityGraphMaxHoldSeconds,
		MaxGraphDepth:                DefaultCapabilityGraphMaxGraphDepth,
		MaxGraphNodes:                DefaultCapabilityGraphMaxGraphNodes,
		MaxCommentPages:              DefaultCapabilityGraphMaxCommentPages,
		MaxAssociationPages:          DefaultCapabilityGraphMaxAssociationPages,
		ProjectRepositories:          proj,
		AllowedRepositories:          allowed,
		AllowedTargetBranches:        []string{"main"},
		AllowedEdgeSources:           CanonicalCapabilityGraphEdgeSources(),
	}
}

func isValidRepoSlug(repo string) bool {
	trimmed := strings.TrimSpace(repo)
	if !capabilityGraphRepoSlugRe.MatchString(trimmed) {
		return false
	}
	return !strings.Contains(trimmed, "..")
}

func isValidTargetBranch(branch string) bool {
	trimmed := strings.TrimSpace(branch)
	if !capabilityGraphBranchNameRe.MatchString(trimmed) {
		return false
	}
	if strings.Contains(trimmed, "..") || strings.HasSuffix(trimmed, "/") || strings.Contains(trimmed, "//") {
		return false
	}
	return true
}

func validateBoundedPositiveInt(name string, val, maxAllowed int) error {
	if val < 1 || val > maxAllowed {
		return fmt.Errorf("%w: %s must be in [1,%d], got %d", ErrInvalidCapabilityGraphPolicy, name, maxAllowed, val)
	}
	return nil
}

// ValidateCapabilityGraphPolicy enforces all capability-graph/v1 load-time
// policy invariants (INV-0005-03): positive finite bounds,
// MaxHoldSeconds >= FullReconcileIntervalSeconds, bounded graph depth/node/page
// limits, closed v1 edge sources, valid target branches, and project-scoped
// repositories when ProjectRepositories is populated.
func ValidateCapabilityGraphPolicy(p CapabilityGraphPolicy) error {
	if strings.TrimSpace(p.PolicyVersion) == "" {
		return fmt.Errorf("%w: policy_version must be non-empty", ErrInvalidCapabilityGraphPolicy)
	}
	if err := validateBoundedPositiveInt("max_requests_per_pass", p.MaxRequestsPerPass, MaxAllowedCapabilityGraphRequestsPerPass); err != nil {
		return err
	}
	if err := validateBoundedPositiveInt("freshness_ttl_seconds", p.FreshnessTTLSeconds, MaxAllowedCapabilityGraphFreshnessTTLSeconds); err != nil {
		return err
	}
	if err := validateBoundedPositiveInt("full_reconcile_interval_seconds", p.FullReconcileIntervalSeconds, MaxAllowedCapabilityGraphFullReconcileIntervalSecs); err != nil {
		return err
	}
	if err := validateBoundedPositiveInt("max_hold_seconds", p.MaxHoldSeconds, MaxAllowedCapabilityGraphMaxHoldSeconds); err != nil {
		return err
	}
	if p.MaxHoldSeconds < p.FullReconcileIntervalSeconds {
		return fmt.Errorf("%w: max_hold_seconds (%d) must be >= full_reconcile_interval_seconds (%d)",
			ErrInvalidCapabilityGraphPolicy, p.MaxHoldSeconds, p.FullReconcileIntervalSeconds)
	}
	if err := validateBoundedPositiveInt("max_graph_depth", p.MaxGraphDepth, MaxAllowedCapabilityGraphDepth); err != nil {
		return err
	}
	if err := validateBoundedPositiveInt("max_graph_nodes", p.MaxGraphNodes, MaxAllowedCapabilityGraphNodes); err != nil {
		return err
	}
	if err := validateBoundedPositiveInt("max_comment_pages", p.MaxCommentPages, MaxAllowedCapabilityGraphCommentPages); err != nil {
		return err
	}
	if err := validateBoundedPositiveInt("max_association_pages", p.MaxAssociationPages, MaxAllowedCapabilityGraphAssociationPages); err != nil {
		return err
	}

	if len(p.AllowedTargetBranches) == 0 {
		return fmt.Errorf("%w: allowed_target_branches must be non-empty", ErrInvalidCapabilityGraphPolicy)
	}
	seenBranches := make(map[string]bool, len(p.AllowedTargetBranches))
	for _, b := range p.AllowedTargetBranches {
		norm := strings.TrimSpace(b)
		if !isValidTargetBranch(norm) {
			return fmt.Errorf("%w: invalid target branch %q in allowed_target_branches", ErrInvalidCapabilityGraphPolicy, b)
		}
		if seenBranches[norm] {
			return fmt.Errorf("%w: duplicate target branch %q in allowed_target_branches", ErrInvalidCapabilityGraphPolicy, norm)
		}
		seenBranches[norm] = true
	}

	if len(p.AllowedEdgeSources) == 0 {
		return fmt.Errorf("%w: allowed_edge_sources must be non-empty", ErrInvalidCapabilityGraphPolicy)
	}
	seenEdges := make(map[string]bool, len(p.AllowedEdgeSources))
	for _, src := range p.AllowedEdgeSources {
		norm := strings.TrimSpace(src)
		if !IsValidCapabilityGraphEdgeSource(norm) {
			return fmt.Errorf("%w: unsupported edge source %q (closed v1 set: %s)",
				ErrInvalidCapabilityGraphPolicy, src, strings.Join(canonicalCapabilityGraphEdgeSources, ", "))
		}
		if seenEdges[norm] {
			return fmt.Errorf("%w: duplicate edge source %q in allowed_edge_sources", ErrInvalidCapabilityGraphPolicy, norm)
		}
		seenEdges[norm] = true
	}

	projectSet := make(map[string]bool, len(p.ProjectRepositories))
	for _, repo := range p.ProjectRepositories {
		if !isValidRepoSlug(repo) {
			return fmt.Errorf("%w: invalid repository %q in project_repositories", ErrInvalidCapabilityGraphPolicy, repo)
		}
		norm := strings.ToLower(strings.TrimSpace(repo))
		if projectSet[norm] {
			return fmt.Errorf("%w: duplicate repository %q in project_repositories", ErrInvalidCapabilityGraphPolicy, norm)
		}
		projectSet[norm] = true
	}

	seenAllowed := make(map[string]bool, len(p.AllowedRepositories))
	for _, repo := range p.AllowedRepositories {
		if !isValidRepoSlug(repo) {
			return fmt.Errorf("%w: invalid repository %q in allowed_repositories", ErrInvalidCapabilityGraphPolicy, repo)
		}
		norm := strings.ToLower(strings.TrimSpace(repo))
		if seenAllowed[norm] {
			return fmt.Errorf("%w: duplicate repository %q in allowed_repositories", ErrInvalidCapabilityGraphPolicy, norm)
		}
		if len(projectSet) > 0 && !projectSet[norm] {
			return fmt.Errorf("%w: out-of-project repository %q in allowed_repositories", ErrInvalidCapabilityGraphPolicy, repo)
		}
		seenAllowed[norm] = true
	}

	return nil
}

// ValidateCapabilityGraphPolicyForProject validates p against an authoritative
// non-empty list of repositories belonging to the configured project, rejecting
// any out-of-project repository in AllowedRepositories or ProjectRepositories.
func ValidateCapabilityGraphPolicyForProject(p CapabilityGraphPolicy, projectRepos []string) error {
	if len(projectRepos) == 0 {
		return fmt.Errorf("%w: project repository scope must be non-empty", ErrInvalidCapabilityGraphPolicy)
	}
	scopeSet := make(map[string]bool, len(projectRepos))
	normScope := make([]string, 0, len(projectRepos))
	for _, repo := range projectRepos {
		if !isValidRepoSlug(repo) {
			return fmt.Errorf("%w: invalid project repository %q", ErrInvalidCapabilityGraphPolicy, repo)
		}
		norm := strings.ToLower(strings.TrimSpace(repo))
		if scopeSet[norm] {
			return fmt.Errorf("%w: duplicate project repository %q", ErrInvalidCapabilityGraphPolicy, norm)
		}
		scopeSet[norm] = true
		normScope = append(normScope, norm)
	}
	for _, repo := range p.ProjectRepositories {
		norm := strings.ToLower(strings.TrimSpace(repo))
		if !scopeSet[norm] {
			return fmt.Errorf("%w: out-of-project repository %q in project_repositories", ErrInvalidCapabilityGraphPolicy, repo)
		}
	}
	cp := p
	cp.ProjectRepositories = normScope
	return ValidateCapabilityGraphPolicy(cp)
}

// CapabilityGraphRepoIssueRef uniquely identifies a repository-qualified issue
// or capability parent across multi-project factories.
type CapabilityGraphRepoIssueRef struct {
	Repository string `json:"repository"`
	Number     int    `json:"number"`
}

// Normalized returns the lowercased, trimmed repository-qualified issue ref.
func (r CapabilityGraphRepoIssueRef) Normalized() CapabilityGraphRepoIssueRef {
	return CapabilityGraphRepoIssueRef{
		Repository: strings.ToLower(strings.TrimSpace(r.Repository)),
		Number:     r.Number,
	}
}

// Valid reports whether r has a valid owner/repo slug and positive issue number.
func (r CapabilityGraphRepoIssueRef) Valid() bool {
	n := r.Normalized()
	return isValidRepoSlug(n.Repository) && n.Number > 0
}

// String renders "<repository>#<number>".
func (r CapabilityGraphRepoIssueRef) String() string {
	n := r.Normalized()
	return fmt.Sprintf("%s#%d", n.Repository, n.Number)
}

// CompareCapabilityGraphRepoIssueRef orders two references deterministically by
// lowercased repository ascending, then numeric issue number ascending.
func CompareCapabilityGraphRepoIssueRef(a, b CapabilityGraphRepoIssueRef) int {
	na, nb := a.Normalized(), b.Normalized()
	if na.Repository < nb.Repository {
		return -1
	}
	if na.Repository > nb.Repository {
		return 1
	}
	if na.Number < nb.Number {
		return -1
	}
	if na.Number > nb.Number {
		return 1
	}
	return 0
}

// BuildCapabilityDispatchKey constructs the deterministic dispatch identity
// binding ADR-0004's WorkItemKey (repository, target_key, stage) to an exact
// capability closure_digest: "<repository>:<target_key>:<stage>:<closure_digest>".
func BuildCapabilityDispatchKey(key WorkItemKey, closureDigest string) string {
	n := NormalizeWorkItemKey(key)
	digest := strings.ToLower(strings.TrimSpace(closureDigest))
	if digest == "" {
		digest = "unproved"
	}
	return fmt.Sprintf("%s:%s:%s:%s", n.Repository, n.TargetKey, n.Stage, digest)
}

// CapabilityGraphDeclaredPRRef identifies one proved merged PR contributing to
// a slice in a closure_digest.
type CapabilityGraphDeclaredPRRef struct {
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	MergeSHA   string `json:"merge_sha"`
}

// CapabilityGraphEdge represents one observed issue-to-PR association edge from
// a closed v1 source (closing_issue_relation or factory_materialization_receipt).
type CapabilityGraphEdge struct {
	Source            string                      `json:"source"`
	Issue             CapabilityGraphRepoIssueRef `json:"issue"`
	PRRepository      string                      `json:"pr_repository"`
	PRNumber          int                         `json:"pr_number"`
	Author            string                      `json:"author,omitempty"`
	AuthorAssociation string                      `json:"author_association,omitempty"`
	ReceiptID         string                      `json:"receipt_id,omitempty"`
	SliceKey          string                      `json:"slice_key,omitempty"`
	ObservedAt        *time.Time                  `json:"observed_at,omitempty"`
}

// CapabilityGraphCommentPage represents one paginated page of issue comments.
type CapabilityGraphCommentPage struct {
	Page        int        `json:"page"`
	NextPage    int        `json:"next_page,omitempty"`
	HasNextPage bool       `json:"has_next_page,omitempty"`
	ETag        string     `json:"etag,omitempty"`
	ReadError   string     `json:"read_error,omitempty"`
	ObservedAt  *time.Time `json:"observed_at,omitempty"`
	Comments    []Comment  `json:"comments,omitempty"`
}

// CapabilityGraphIssueObservation is a repository-qualified direct issue
// observation reusing Issue alongside paginated comment and edge coverage.
type CapabilityGraphIssueObservation struct {
	Issue
	CommentPages         []CapabilityGraphCommentPage `json:"comment_pages,omitempty"`
	Edges                []CapabilityGraphEdge        `json:"edges,omitempty"`
	AssociationPagesRead int                          `json:"association_pages_read,omitempty"`
	AssociationTruncated bool                         `json:"association_truncated,omitempty"`
	LookupFailed         bool                         `json:"lookup_failed,omitempty"`
	LookupError          string                       `json:"lookup_error,omitempty"`
	ETag                 string                       `json:"etag,omitempty"`
	ObservedAt           *time.Time                   `json:"observed_at,omitempty"`
	SpecDigestSHA256     string                       `json:"spec_digest_sha256,omitempty"`
	ADRDigestSHA256      string                       `json:"adr_digest_sha256,omitempty"`
	ApprovedADRIDs       []string                     `json:"approved_adr_ids,omitempty"`
}

// CapabilityGraphPRObservation is a repository-qualified direct PR observation
// reusing PullRequest alongside merge-commit reachability and lookup status.
type CapabilityGraphPRObservation struct {
	PullRequest
	MergeCommitSHA       string     `json:"merge_commit_sha,omitempty"`
	MergeCommitReachable *bool      `json:"merge_commit_reachable,omitempty"`
	DefaultBranch        string     `json:"default_branch,omitempty"`
	LookupFailed         bool       `json:"lookup_failed,omitempty"`
	LookupError          string     `json:"lookup_error,omitempty"`
	ETag                 string     `json:"etag,omitempty"`
	ObservedAt           *time.Time `json:"observed_at,omitempty"`
}

// CapabilityGraphRootPage captures one paginated open-parent discovery page.
type CapabilityGraphRootPage struct {
	Repository  string                        `json:"repository"`
	Page        int                           `json:"page"`
	NextPage    int                           `json:"next_page,omitempty"`
	HasNextPage bool                          `json:"has_next_page,omitempty"`
	ETag        string                        `json:"etag,omitempty"`
	NotModified bool                          `json:"not_modified,omitempty"`
	ReadError   string                        `json:"read_error,omitempty"`
	RateLimited bool                          `json:"rate_limited,omitempty"`
	RetryAfter  *time.Time                    `json:"retry_after,omitempty"`
	ObservedAt  *time.Time                    `json:"observed_at,omitempty"`
	Issues      []CapabilityGraphRepoIssueRef `json:"issues,omitempty"`
}

// CapabilityGraphGap describes a scoped coverage, authority, or policy gap.
type CapabilityGraphGap struct {
	Code            string     `json:"code"`
	Scope           string     `json:"scope"`
	Repository      string     `json:"repository,omitempty"`
	Issue           int        `json:"issue,omitempty"`
	SliceKey        string     `json:"slice_key,omitempty"`
	Source          string     `json:"source,omitempty"`
	Message         string     `json:"message,omitempty"`
	RecoveryAction  string     `json:"recovery_action,omitempty"`
	RetryAfter      *time.Time `json:"retry_after,omitempty"`
	FirstObservedAt *time.Time `json:"first_observed_at,omitempty"`
}

// CapabilityGraphProvenance is the v2 management provenance[] entry referencing
// the shared immutable capability_graph generation.
type CapabilityGraphProvenance struct {
	Source           string    `json:"source"`
	ArtifactRef      string    `json:"artifact_ref"`
	ObservedAt       time.Time `json:"observed_at"`
	FreshnessSeconds int64     `json:"freshness_seconds"`
}

// CapabilityGraphCompleteness is the v2 management completeness envelope shared
// across scheduler and management projections.
type CapabilityGraphCompleteness struct {
	Status             string               `json:"status"`
	CountsObservedOnly bool                 `json:"counts_observed_only"`
	StaleSources       []string             `json:"stale_sources,omitempty"`
	MissingSources     []string             `json:"missing_sources,omitempty"`
	Gaps               []CapabilityGraphGap `json:"gaps,omitempty"`
}

// CapabilityGraphGeneration identifies one immutable capability_graph
// generation published atomically for a project.
type CapabilityGraphGeneration struct {
	GenerationID string                      `json:"generation_id"`
	Project      string                      `json:"project"`
	ObservedAt   time.Time                   `json:"observed_at"`
	Completeness CapabilityGraphCompleteness `json:"completeness"`
	Provenance   CapabilityGraphProvenance   `json:"provenance"`
}

// CapabilityGraphDispatchReceipt binds a durable capability verification
// dispatch to ADR-0004's WorkItemKey plus closure_digest and optional ADR-0001
// ControllerDecisionReceipt.
type CapabilityGraphDispatchReceipt struct {
	Key             WorkItemKey                `json:"key"`
	ClosureDigest   string                     `json:"closure_digest"`
	JobID           string                     `json:"job_id"`
	GenerationID    string                     `json:"generation_id,omitempty"`
	Status          string                     `json:"status"`
	ReservedAt      *time.Time                 `json:"reserved_at,omitempty"`
	SubmittedAt     *time.Time                 `json:"submitted_at,omitempty"`
	CompletedAt     *time.Time                 `json:"completed_at,omitempty"`
	DecisionReceipt *ControllerDecisionReceipt `json:"decision_receipt,omitempty"`
}

// CapabilityGraphSliceEvidence records proved merge evidence, known outstanding
// merges, or scoped gaps for a single declared child or corrective slice.
type CapabilityGraphSliceEvidence struct {
	SliceKey              string                         `json:"slice_key"`
	Issue                 CapabilityGraphRepoIssueRef    `json:"issue"`
	Role                  string                         `json:"role"`
	IssueState            string                         `json:"issue_state,omitempty"`
	Merged                bool                           `json:"merged"`
	KnownOutstandingMerge bool                           `json:"known_outstanding_merge,omitempty"`
	ProvedPRs             []CapabilityGraphDeclaredPRRef `json:"proved_prs,omitempty"`
	OpenPRs               []int                          `json:"open_prs,omitempty"`
	Gaps                  []CapabilityGraphGap           `json:"gaps,omitempty"`
}

// CapabilityGraphParentResult is the per-parent output row reusing
// CapabilityStatus alongside proved closure counts, gaps, and eligibility.
type CapabilityGraphParentResult struct {
	Parent                CapabilityGraphRepoIssueRef     `json:"parent"`
	CapabilityStatus      CapabilityStatus                `json:"capability_status"`
	CompletenessStatus    string                          `json:"completeness_status"`
	ClosureDigest         string                          `json:"closure_digest,omitempty"`
	DeclaredRequiredCount int                             `json:"declared_required_count"`
	ProvedMergedCount     int                             `json:"proved_merged_count"`
	Slices                []CapabilityGraphSliceEvidence  `json:"slices,omitempty"`
	Prerequisites         []CapabilityGraphRepoIssueRef   `json:"prerequisites,omitempty"`
	Gaps                  []CapabilityGraphGap            `json:"gaps,omitempty"`
	VerifyEligible        bool                            `json:"verify_eligible"`
	HoldReason            string                          `json:"hold_reason,omitempty"`
	RecoveryAction        string                          `json:"recovery_action,omitempty"`
	DispatchReceipt       *CapabilityGraphDispatchReceipt `json:"dispatch_receipt,omitempty"`
}

// LegacyActivityEntry represents a single issue or PR row in GitHub's mixed
// recent-activity feed used by SimulateLegacyActivityWindow.
type LegacyActivityEntry struct {
	Repository    string    `json:"repository"`
	Number        int       `json:"number"`
	IsPullRequest bool      `json:"is_pull_request,omitempty"`
	State         string    `json:"state,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
	Labels        []string  `json:"labels,omitempty"`
}

// LegacyActivityWindowInput supplies synthetic recent-activity feed rows beyond
// the legacy 100-mixed-entry and 50-PR limits for negative-control replay.
type LegacyActivityWindowInput struct {
	MixedEntries []LegacyActivityEntry `json:"mixed_entries,omitempty"`
	PREntries    []LegacyActivityEntry `json:"pr_entries,omitempty"`
}

// CapabilityGraphInput is the normalized pure-evaluator input for
// capability-graph/v1, reusing ADR-0001/0004 ControllerObservationExport.
type CapabilityGraphInput struct {
	Schema             string                            `json:"schema"`
	ContractVersion    string                            `json:"contract_version"`
	Project            string                            `json:"project"`
	Repositories       []string                          `json:"repositories"`
	EvaluatedAt        time.Time                         `json:"evaluated_at"`
	LiveMode           bool                              `json:"live_mode,omitempty"`
	Policy             CapabilityGraphPolicy             `json:"policy"`
	RootPages          []CapabilityGraphRootPage         `json:"root_pages,omitempty"`
	Issues             []CapabilityGraphIssueObservation `json:"issues,omitempty"`
	PullRequests       []CapabilityGraphPRObservation    `json:"pull_requests,omitempty"`
	DispatchReceipts   []CapabilityGraphDispatchReceipt  `json:"dispatch_receipts,omitempty"`
	ControllerExport   *ControllerObservationExport      `json:"controller_export,omitempty"`
	LegacyActivityFeed *LegacyActivityWindowInput        `json:"legacy_activity_feed,omitempty"`
}

// CapabilityGraphResult is the normalized pure-evaluator output for
// capability-graph/v1.
type CapabilityGraphResult struct {
	Schema                  string                           `json:"schema"`
	ContractVersion         string                           `json:"contract_version"`
	Project                 string                           `json:"project"`
	PolicyVersion           string                           `json:"policy_version"`
	Generation              CapabilityGraphGeneration        `json:"generation"`
	SchedulerStatus         string                           `json:"scheduler_status"`
	RootEnumerationComplete bool                             `json:"root_enumeration_complete"`
	ObservedParentCount     int                              `json:"observed_parent_count"`
	CountsObservedOnly      bool                             `json:"counts_observed_only"`
	Parents                 []CapabilityGraphParentResult    `json:"parents"`
	Gaps                    []CapabilityGraphGap             `json:"gaps,omitempty"`
	DispatchReceipts        []CapabilityGraphDispatchReceipt `json:"dispatch_receipts,omitempty"`
}

// CapabilityGraphCorpusFixtureInput wraps a portable capability-graph-corpus/v1
// input fixture consumed identically across repositories.
type CapabilityGraphCorpusFixtureInput struct {
	Schema           string                      `json:"schema"`
	Fixture          string                      `json:"fixture"`
	Description      string                      `json:"description,omitempty"`
	ContractVersions map[string]string           `json:"contract_versions,omitempty"`
	TargetParent     CapabilityGraphRepoIssueRef `json:"target_parent,omitempty"`
	Input            CapabilityGraphInput        `json:"input"`
}

// CapabilityGraphCorpusFixtureExpected wraps the expected capability-graph/v1
// evaluation output for a portable capability-graph-corpus/v1 fixture.
type CapabilityGraphCorpusFixtureExpected struct {
	Schema  string                `json:"schema"`
	Fixture string                `json:"fixture"`
	Result  CapabilityGraphResult `json:"result"`
}

// LegacyActivityWindowResult records the deterministic negative-control outcome
// of running the legacy bounded recent-activity reader (100 mixed entries,
// 50 PRs, 1 comment page, 90-day Stage 2 cutoff, 120-day management cutoff)
// against a CapabilityGraphInput.
type LegacyActivityWindowResult struct {
	TargetParent                   CapabilityGraphRepoIssueRef   `json:"target_parent"`
	EvaluatedAt                    time.Time                     `json:"evaluated_at"`
	TotalMixedEntries              int                           `json:"total_mixed_entries"`
	TotalPREntries                 int                           `json:"total_pr_entries"`
	WindowMixedLimit               int                           `json:"window_mixed_limit"`
	WindowPRLimit                  int                           `json:"window_pr_limit"`
	Stage2CutoffDays               int                           `json:"stage2_cutoff_days"`
	ManagementCutoffDays           int                           `json:"management_cutoff_days"`
	CommentPageLimit               int                           `json:"comment_page_limit"`
	ParentObserved                 bool                          `json:"parent_observed"`
	ParentVisibleInTop100Mixed     bool                          `json:"parent_visible_in_top_100_mixed"`
	ParentVisibleInStage290d       bool                          `json:"parent_visible_in_stage2_90d"`
	ParentVisibleInManagement120d  bool                          `json:"parent_visible_in_management_120d"`
	ParentEvictionReasons          []string                      `json:"parent_eviction_reasons,omitempty"`
	CommentPage2DeclarationsMissed int                           `json:"comment_page_2_declarations_missed"`
	DeclaredChildrenTotal          int                           `json:"declared_children_total"`
	VisibleChildrenCount           int                           `json:"visible_children_count"`
	MissingChildren                []CapabilityGraphRepoIssueRef `json:"missing_children,omitempty"`
	DeclaredMergedPRsTotal         int                           `json:"declared_merged_prs_total"`
	VisibleMergedPRsCount          int                           `json:"visible_merged_prs_count"`
	MissingMergedPRs               []int                         `json:"missing_merged_prs,omitempty"`
	PrerequisitesTotal             int                           `json:"prerequisites_total"`
	VisiblePrerequisitesCount      int                           `json:"visible_prerequisites_count"`
	MissingPrerequisites           []CapabilityGraphRepoIssueRef `json:"missing_prerequisites,omitempty"`
	LegacyMissedTargetOrEvidence   bool                          `json:"legacy_missed_target_or_evidence"`
	LegacyWouldScheduleVerify      bool                          `json:"legacy_would_schedule_verify"`
}

// SimulateLegacyActivityWindow reproduces the legacy controller's bounded
// recent-activity window (100 mixed issue/PR entries before PR filtering,
// 50 recent PRs, page-1-only comments, 90-day Stage 2 cutoff, and 120-day
// management cutoff) as a deterministic negative control for #1158 / C8.
func SimulateLegacyActivityWindow(input CapabilityGraphInput, targetParent CapabilityGraphRepoIssueRef) LegacyActivityWindowResult {
	target := targetParent.Normalized()
	evalAt := input.EvaluatedAt.UTC()
	stage2Cutoff := evalAt.Add(-time.Duration(LegacyStage2WindowDays) * 24 * time.Hour)
	mgmtCutoff := evalAt.Add(-time.Duration(LegacyManagementWindowDays) * 24 * time.Hour)

	res := LegacyActivityWindowResult{
		TargetParent:         target,
		EvaluatedAt:          evalAt,
		WindowMixedLimit:     LegacyRecentIssuesPageLimit,
		WindowPRLimit:        LegacyRecentPRsPageLimit,
		Stage2CutoffDays:     LegacyStage2WindowDays,
		ManagementCutoffDays: LegacyManagementWindowDays,
		CommentPageLimit:     LegacyCommentPageLimit,
	}

	type activityKey struct {
		repo   string
		number int
		isPR   bool
	}
	mixedMap := make(map[activityKey]LegacyActivityEntry)
	prMap := make(map[activityKey]LegacyActivityEntry)

	upsert := func(dst map[activityKey]LegacyActivityEntry, entry LegacyActivityEntry) {
		entry.Repository = strings.ToLower(strings.TrimSpace(entry.Repository))
		if entry.Repository == "" || entry.Number <= 0 {
			return
		}
		k := activityKey{repo: entry.Repository, number: entry.Number, isPR: entry.IsPullRequest}
		if prev, ok := dst[k]; !ok || entry.UpdatedAt.After(prev.UpdatedAt) {
			dst[k] = entry
		}
	}

	// Include direct issues and PRs as part of the repository's GitHub activity stream.
	issueByRef := make(map[CapabilityGraphRepoIssueRef]CapabilityGraphIssueObservation, len(input.Issues))
	for _, iss := range input.Issues {
		ref := CapabilityGraphRepoIssueRef{Repository: iss.Repository, Number: iss.Number}.Normalized()
		issueByRef[ref] = iss
		updated := iss.UpdatedAt
		if updated.IsZero() && iss.ClosedAt != nil {
			updated = *iss.ClosedAt
		}
		if updated.IsZero() {
			updated = iss.CreatedAt
		}
		upsert(mixedMap, LegacyActivityEntry{
			Repository:    ref.Repository,
			Number:        ref.Number,
			IsPullRequest: false,
			State:         iss.State,
			UpdatedAt:     updated.UTC(),
			Labels:        append([]string(nil), iss.Labels...),
		})
	}
	for _, pr := range input.PullRequests {
		repo := strings.ToLower(strings.TrimSpace(pr.Repository))
		if repo == "" {
			repo = strings.ToLower(strings.TrimSpace(pr.BaseRepoFullName))
		}
		updated := pr.CreatedAt
		if pr.MergedAt != nil && pr.MergedAt.After(updated) {
			updated = *pr.MergedAt
		}
		if pr.ClosedAt != nil && pr.ClosedAt.After(updated) {
			updated = *pr.ClosedAt
		}
		e := LegacyActivityEntry{
			Repository:    repo,
			Number:        pr.Number,
			IsPullRequest: true,
			State:         pr.State,
			UpdatedAt:     updated.UTC(),
		}
		upsert(mixedMap, e)
		upsert(prMap, e)
	}
	if input.LegacyActivityFeed != nil {
		for _, e := range input.LegacyActivityFeed.MixedEntries {
			upsert(mixedMap, e)
			if e.IsPullRequest {
				upsert(prMap, e)
			}
		}
		for _, e := range input.LegacyActivityFeed.PREntries {
			e.IsPullRequest = true
			upsert(prMap, e)
		}
	}

	sortEntries := func(m map[activityKey]LegacyActivityEntry) []LegacyActivityEntry {
		out := make([]LegacyActivityEntry, 0, len(m))
		for _, e := range m {
			out = append(out, e)
		}
		sort.Slice(out, func(i, j int) bool {
			if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
				return out[i].UpdatedAt.After(out[j].UpdatedAt)
			}
			if out[i].Repository != out[j].Repository {
				return out[i].Repository < out[j].Repository
			}
			if out[i].Number != out[j].Number {
				return out[i].Number > out[j].Number
			}
			return !out[i].IsPullRequest && out[j].IsPullRequest
		})
		return out
	}

	allMixed := sortEntries(mixedMap)
	allPRs := sortEntries(prMap)
	res.TotalMixedEntries = len(allMixed)
	res.TotalPREntries = len(allPRs)

	// Legacy ListRecentIssues: fetch only the first 100 mixed entries, then drop PRs.
	mixedWindow := allMixed
	if len(mixedWindow) > LegacyRecentIssuesPageLimit {
		mixedWindow = mixedWindow[:LegacyRecentIssuesPageLimit]
	}
	top100Issues := make(map[CapabilityGraphRepoIssueRef]LegacyActivityEntry)
	stage2Issues := make(map[CapabilityGraphRepoIssueRef]LegacyActivityEntry)
	mgmtIssues := make(map[CapabilityGraphRepoIssueRef]LegacyActivityEntry)
	for _, e := range mixedWindow {
		if e.IsPullRequest {
			continue
		}
		ref := CapabilityGraphRepoIssueRef{Repository: e.Repository, Number: e.Number}.Normalized()
		top100Issues[ref] = e
		if !e.UpdatedAt.Before(stage2Cutoff) {
			stage2Issues[ref] = e
		}
		if !e.UpdatedAt.Before(mgmtCutoff) {
			mgmtIssues[ref] = e
		}
	}

	// Legacy ListRecentPRs: fetch only the first 50 updated PRs.
	prWindow := allPRs
	if len(prWindow) > LegacyRecentPRsPageLimit {
		prWindow = prWindow[:LegacyRecentPRsPageLimit]
	}
	top50PRs := make(map[CapabilityGraphRepoIssueRef]LegacyActivityEntry, len(prWindow))
	for _, e := range prWindow {
		ref := CapabilityGraphRepoIssueRef{Repository: e.Repository, Number: e.Number}.Normalized()
		top50PRs[ref] = e
	}

	parentObs, hasParent := issueByRef[target]
	res.ParentObserved = hasParent
	_, res.ParentVisibleInTop100Mixed = top100Issues[target]
	_, res.ParentVisibleInStage290d = stage2Issues[target]
	_, res.ParentVisibleInManagement120d = mgmtIssues[target]

	if !hasParent {
		res.ParentEvictionReasons = append(res.ParentEvictionReasons, "parent_not_in_input")
	} else {
		if !res.ParentVisibleInTop100Mixed {
			res.ParentEvictionReasons = append(res.ParentEvictionReasons, "evicted_by_100_mixed_entry_cap")
		}
		parentUpdated := parentObs.UpdatedAt.UTC()
		if !parentUpdated.IsZero() && parentUpdated.Before(stage2Cutoff) {
			res.ParentEvictionReasons = append(res.ParentEvictionReasons, "older_than_90d_stage2_cutoff")
		}
		if !parentUpdated.IsZero() && parentUpdated.Before(mgmtCutoff) {
			res.ParentEvictionReasons = append(res.ParentEvictionReasons, "older_than_120d_management_cutoff")
		}
	}

	// Check comment page-2+ declarations missed by legacy page-1-only reader.
	if hasParent {
		for _, cp := range parentObs.CommentPages {
			if cp.Page <= LegacyCommentPageLimit {
				continue
			}
			for _, c := range cp.Comments {
				if strings.Contains(c.Body, "planfi-decomposition:") ||
					strings.Contains(c.Body, "planfi-completeness-report:") ||
					strings.Contains(c.Body, "planfi-slice-key:") {
					res.CommentPage2DeclarationsMissed++
				}
			}
		}
	}

	// Collect declared child issues (from parent Issue + all comment pages) and prerequisites.
	childRefs := collectDeclaredChildRefs(target, parentObs, input.Issues)
	res.DeclaredChildrenTotal = len(childRefs)
	for _, cref := range childRefs {
		if _, ok := stage2Issues[cref]; ok {
			res.VisibleChildrenCount++
		} else {
			res.MissingChildren = append(res.MissingChildren, cref)
		}
	}

	// Collect qualifying merged PRs for declared child issues.
	childSet := make(map[CapabilityGraphRepoIssueRef]bool, len(childRefs))
	for _, cref := range childRefs {
		childSet[cref] = true
	}
	prSeen := make(map[CapabilityGraphRepoIssueRef]bool)
	var declaredPRs []CapabilityGraphRepoIssueRef
	for _, childRef := range childRefs {
		cObs, ok := issueByRef[childRef]
		if !ok {
			continue
		}
		for _, edge := range cObs.Edges {
			prRepo := strings.ToLower(strings.TrimSpace(edge.PRRepository))
			if prRepo == "" {
				prRepo = childRef.Repository
			}
			prRef := CapabilityGraphRepoIssueRef{Repository: prRepo, Number: edge.PRNumber}.Normalized()
			if prRef.Number > 0 && !prSeen[prRef] {
				prSeen[prRef] = true
				declaredPRs = append(declaredPRs, prRef)
			}
		}
	}
	for _, pr := range input.PullRequests {
		if !pr.Merged {
			continue
		}
		prRepo := strings.ToLower(strings.TrimSpace(pr.Repository))
		if prRepo == "" {
			prRepo = strings.ToLower(strings.TrimSpace(pr.BaseRepoFullName))
		}
		for _, cr := range pr.ClosingRefs {
			issueRepo := strings.ToLower(strings.TrimSpace(cr.Repository))
			if issueRepo == "" {
				issueRepo = prRepo
			}
			if childSet[CapabilityGraphRepoIssueRef{Repository: issueRepo, Number: cr.Issue}.Normalized()] {
				prRef := CapabilityGraphRepoIssueRef{Repository: prRepo, Number: pr.Number}.Normalized()
				if prRef.Number > 0 && !prSeen[prRef] {
					prSeen[prRef] = true
					declaredPRs = append(declaredPRs, prRef)
				}
			}
		}
	}
	sort.Slice(declaredPRs, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(declaredPRs[i], declaredPRs[j]) < 0
	})
	res.DeclaredMergedPRsTotal = len(declaredPRs)
	for _, prRef := range declaredPRs {
		if _, ok := top50PRs[prRef]; ok {
			res.VisibleMergedPRsCount++
		} else {
			res.MissingMergedPRs = append(res.MissingMergedPRs, prRef.Number)
		}
	}

	// Collect prerequisites declared on the parent capability.
	if hasParent {
		meta := ResolveCapabilityMeta(parentObs.Issue)
		if meta != nil {
			prereqs := make([]CapabilityGraphRepoIssueRef, 0, len(meta.DependsOn))
			for _, depNum := range meta.DependsOn {
				if depNum > 0 {
					prereqs = append(prereqs, CapabilityGraphRepoIssueRef{
						Repository: target.Repository,
						Number:     depNum,
					}.Normalized())
				}
			}
			sort.Slice(prereqs, func(i, j int) bool {
				return CompareCapabilityGraphRepoIssueRef(prereqs[i], prereqs[j]) < 0
			})
			res.PrerequisitesTotal = len(prereqs)
			for _, pRef := range prereqs {
				if _, ok := stage2Issues[pRef]; ok {
					res.VisiblePrerequisitesCount++
				} else {
					res.MissingPrerequisites = append(res.MissingPrerequisites, pRef)
				}
			}
		}
	}

	res.LegacyMissedTargetOrEvidence = !res.ParentVisibleInStage290d ||
		!res.ParentVisibleInManagement120d ||
		res.CommentPage2DeclarationsMissed > 0 ||
		len(res.MissingChildren) > 0 ||
		len(res.MissingMergedPRs) > 0 ||
		len(res.MissingPrerequisites) > 0

	res.LegacyWouldScheduleVerify = !res.LegacyMissedTargetOrEvidence &&
		res.ParentObserved &&
		res.DeclaredChildrenTotal > 0 &&
		res.VisibleChildrenCount == res.DeclaredChildrenTotal &&
		res.VisibleMergedPRsCount == res.DeclaredMergedPRsTotal &&
		res.VisiblePrerequisitesCount == res.PrerequisitesTotal

	return res
}

func collectDeclaredChildRefs(target CapabilityGraphRepoIssueRef, parentObs CapabilityGraphIssueObservation, allIssues []CapabilityGraphIssueObservation) []CapabilityGraphRepoIssueRef {
	seen := make(map[CapabilityGraphRepoIssueRef]bool)
	addRef := func(repo string, num int) {
		r := CapabilityGraphRepoIssueRef{Repository: repo, Number: num}.Normalized()
		if r.Repository == "" {
			r.Repository = target.Repository
		}
		if r.Number > 0 && !seen[r] {
			seen[r] = true
		}
	}

	for _, n := range parentObs.SubIssues {
		addRef(target.Repository, n)
	}
	declaredKeys := make(map[string]bool)
	if parentObs.Decomposition != nil {
		for _, sl := range parentObs.Decomposition.Slices {
			if k := strings.TrimSpace(sl.Key); k != "" {
				declaredKeys[k] = true
			}
		}
	}
	// Also inspect DecompositionPlan embedded in paginated comments (e.g. page 2).
	combined := parentObs.Issue
	for _, cp := range parentObs.CommentPages {
		combined.Comments = append(combined.Comments, cp.Comments...)
	}
	if plan := ResolveDecompositionPlan(combined); plan != nil {
		for _, sl := range plan.Slices {
			if k := strings.TrimSpace(sl.Key); k != "" {
				declaredKeys[k] = true
			}
		}
	}
	for _, iss := range allIssues {
		repo := strings.ToLower(strings.TrimSpace(iss.Repository))
		if repo == "" {
			repo = target.Repository
		}
		if repo != target.Repository {
			continue
		}
		sm := ResolveSliceMeta(iss.Issue)
		if sm == nil {
			continue
		}
		if sm.ParentCapability == target.Number || (sm.SliceKey != "" && declaredKeys[strings.TrimSpace(sm.SliceKey)]) {
			addRef(repo, iss.Number)
		}
	}

	out := make([]CapabilityGraphRepoIssueRef, 0, len(seen))
	for ref := range seen {
		out = append(out, ref)
	}
	sort.Slice(out, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(out[i], out[j]) < 0
	})
	return out
}
