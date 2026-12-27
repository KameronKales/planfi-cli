package factorycontrol

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Management API v2 surface identifiers, envelope constants, pagination limits,
// and scheduler tick dispositions for single-generation capability-graph/v1
// parity (ADR-0005 INV-0005-03, INV-0005-04).
const (
	ManagementV2EnvelopeVersion = "2.0"

	CapabilityGraphViewCapabilities = "capabilities"
	CapabilityGraphViewStatus       = "status"
	CapabilityGraphViewRoadmap      = "roadmap"
	CapabilityGraphViewBlockers     = "blockers"

	DefaultManagementPageLimit = 50
	MaxManagementPageLimit     = 200

	SchedulerTickDispositionVerifiedEmpty        = "verified_empty_queue"
	SchedulerTickDispositionVerifiedIdleDeferred = "verified_idle_with_deferrals"
	SchedulerTickDispositionWorkScheduled        = "work_scheduled"
	SchedulerTickDispositionPartialDiscoveryHold = "partial_discovery_unknown_eligibility"
	SchedulerTickDispositionExecutionFailure     = "execution_failure"

	CapabilityGraphBlockerKindCapabilityGap    = "capability_gap"
	CapabilityGraphBlockerKindDependency       = "dependency_blocker"
	CapabilityGraphBlockerKindRootCoverageGap  = "root_coverage_gap"
	CapabilityGraphBlockerKindManualHold       = "manual_hold"
	CapabilityGraphBlockerKindProofSuspended   = "proof_suspended"
	CapabilityGraphBlockerKindPolicyGate       = "policy_gate"
	CapabilityGraphBlockerKindIndeterminateGap = "indeterminate_gap"

	CapabilityGraphCursorErrorCodeInvalid         = "invalid_pagination_cursor"
	CapabilityGraphCursorErrorCodeGenerationStale = "restart_pagination_generation_mismatch"

	capabilityGraphCursorVersionV1 = 1
)

var (
	// ErrUnauthorizedCapabilityGraphReader is returned fail-closed when an
	// unauthenticated or out-of-scope reader requests a project view.
	ErrUnauthorizedCapabilityGraphReader = errors.New("unauthorized capability graph reader")

	// ErrInvalidPaginationCursor is returned when a client pagination cursor is
	// malformed or bound to a different project, surface, or filter set.
	ErrInvalidPaginationCursor = errors.New("invalid pagination cursor")

	// ErrExpiredPaginationCursor is returned when a client pagination cursor
	// references an expired or mismatched capability_graph generation and the
	// caller must restart pagination from the first page without a cursor.
	ErrExpiredPaginationCursor = errors.New("restart pagination: cursor references an expired or mismatched generation")

	// ErrCapabilityGraphProjectNotFound is returned when a project has no
	// published capability_graph generation in a multi-project registry.
	ErrCapabilityGraphProjectNotFound = errors.New("capability graph project not found")
)

// CapabilityGraphCursorError provides structured restart-pagination metadata
// for expired or mismatched generation cursors (ADR-0005 INV-0005-04).
type CapabilityGraphCursorError struct {
	Code                string `json:"code"`
	Message             string `json:"message"`
	RestartRequired     bool   `json:"restart_required"`
	CursorGenerationID  string `json:"cursor_generation_id,omitempty"`
	CurrentGenerationID string `json:"current_generation_id,omitempty"`
	Err                 error  `json:"-"`
}

func (e *CapabilityGraphCursorError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *CapabilityGraphCursorError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// CapabilityGraphReaderAuth defines the authenticated reader principal and
// project authorization scope enforced fail-closed on every management view.
type CapabilityGraphReaderAuth struct {
	Principal        string   `json:"principal"`
	Authenticated    bool     `json:"authenticated"`
	AllowedProjects  []string `json:"allowed_projects,omitempty"`
	AllowAllProjects bool     `json:"allow_all_projects,omitempty"`
}

// AuthorizeCapabilityGraphReader enforces fail-closed project authorization.
// Unauthenticated readers, empty principals, empty project names, and readers
// lacking explicit permission for project are denied.
func AuthorizeCapabilityGraphReader(auth CapabilityGraphReaderAuth, project string) error {
	if !auth.Authenticated || strings.TrimSpace(auth.Principal) == "" {
		return fmt.Errorf("%w: authentication required", ErrUnauthorizedCapabilityGraphReader)
	}
	normProject := strings.ToLower(strings.TrimSpace(project))
	if normProject == "" {
		return fmt.Errorf("%w: target project is empty", ErrUnauthorizedCapabilityGraphReader)
	}
	if auth.AllowAllProjects {
		return nil
	}
	for _, allowed := range auth.AllowedProjects {
		if strings.ToLower(strings.TrimSpace(allowed)) == normProject {
			return nil
		}
	}
	return fmt.Errorf("%w: principal %q is not authorized for project %q",
		ErrUnauthorizedCapabilityGraphReader, strings.TrimSpace(auth.Principal), strings.TrimSpace(project))
}

// CapabilityGraphViewQuery carries caller authorization, filters, client
// pagination controls, optional tick observation fields, and secret redaction
// inputs for projecting management v2 surfaces.
type CapabilityGraphViewQuery struct {
	Auth               CapabilityGraphReaderAuth `json:"auth"`
	Project            string                    `json:"project,omitempty"`
	Repository         string                    `json:"repository,omitempty"`
	VerificationStatus string                    `json:"verification_status,omitempty"`
	ParentIssue        int                       `json:"parent_issue,omitempty"`
	OnlyOpen           bool                      `json:"only_open,omitempty"`
	OnlyVerifyEligible bool                      `json:"only_verify_eligible,omitempty"`
	Limit              int                       `json:"limit,omitempty"`
	Cursor             string                    `json:"cursor,omitempty"`
	DeferredCount      int                       `json:"deferred_count,omitempty"`
	ExecutionFailure   bool                      `json:"execution_failure,omitempty"`
	KnownSecrets       []string                  `json:"-"`
}

// ManagementV2Warning represents one scoped gap emitted inside the v2
// completeness envelope with stable code, classification, sanitized recovery
// guidance, and optional retry_after timestamp.
type ManagementV2Warning struct {
	Code            string                           `json:"code"`
	Classification  CapabilityGraphGapClassification `json:"classification"`
	Scope           string                           `json:"scope"`
	Repository      string                           `json:"repository,omitempty"`
	Issue           int                              `json:"issue,omitempty"`
	SliceKey        string                           `json:"slice_key,omitempty"`
	Source          string                           `json:"source,omitempty"`
	Message         string                           `json:"message"`
	RecoveryAction  string                           `json:"recovery_action"`
	RetryAfter      *time.Time                       `json:"retry_after,omitempty"`
	FirstObservedAt *time.Time                       `json:"first_observed_at,omitempty"`
}

// IndeterminateRenderState captures explicit forward-compatible indeterminate
// classification whenever partial/unavailable coverage or unrecognized future
// gap codes, scheduler statuses, or completeness statuses are encountered.
type IndeterminateRenderState struct {
	Indeterminate             bool     `json:"indeterminate"`
	Health                    string   `json:"health"`
	AllowNominalIdle          bool     `json:"allow_nominal_idle"`
	AllowTotalDisplay         bool     `json:"allow_total_display"`
	UnknownGapCodes           []string `json:"unknown_gap_codes,omitempty"`
	UnknownSchedulerStatus    string   `json:"unknown_scheduler_status,omitempty"`
	UnknownCompletenessStatus string   `json:"unknown_completeness_status,omitempty"`
	Summary                   string   `json:"summary"`
}

// ManagementV2Completeness is the shared v2 completeness envelope projected
// identically across capabilities, status, roadmap, and blockers views.
type ManagementV2Completeness struct {
	Status             string                `json:"status"`
	Health             string                `json:"health"`
	Indeterminate      bool                  `json:"indeterminate"`
	CountsObservedOnly bool                  `json:"counts_observed_only"`
	AllowTotalDisplay  bool                  `json:"allow_total_display"`
	StaleSources       []string              `json:"stale_sources,omitempty"`
	MissingSources     []string              `json:"missing_sources,omitempty"`
	Warnings           []ManagementV2Warning `json:"warnings,omitempty"`
	RetryAfter         *time.Time            `json:"retry_after,omitempty"`
}

// ManagementV2Pagination reports client result-page pagination bound strictly
// to the immutable generation ID. ClientTruncated reflects presentation paging
// only and NEVER signals source coverage truncation.
type ManagementV2Pagination struct {
	GenerationID       string `json:"generation_id"`
	Limit              int    `json:"limit"`
	ReturnedCount      int    `json:"returned_count"`
	ObservedTotalCount int    `json:"observed_total_count"`
	CountsObservedOnly bool   `json:"counts_observed_only"`
	HasMore            bool   `json:"has_more"`
	NextCursor         string `json:"next_cursor,omitempty"`
	ClientTruncated    bool   `json:"client_truncated"`
}

// ManagementV2Envelope is the common metadata header carried by all four
// management v2 views projecting from one immutable capability_graph generation.
type ManagementV2Envelope struct {
	EnvelopeVersion     string                      `json:"envelope_version"`
	Schema              string                      `json:"schema"`
	ContractVersion     string                      `json:"contract_version"`
	Surface             string                      `json:"surface"`
	Project             string                      `json:"project"`
	GenerationID        string                      `json:"generation_id"`
	Provenance          []CapabilityGraphProvenance `json:"provenance"`
	Completeness        ManagementV2Completeness    `json:"completeness"`
	IndeterminateRender IndeterminateRenderState    `json:"indeterminate_render"`
	Pagination          *ManagementV2Pagination     `json:"pagination,omitempty"`
}

// CapabilityCountSummary summarizes parent and slice counts with explicit
// observed-only and total-display gating.
//
// Semantics: counts are filter-scoped over the query's matched capability set
// from the frozen generation (which equals the full generation when no filters
// are applied) and are computed identically across all four management v2
// surfaces (capabilities, status, roadmap, blockers) so totals always agree
// with the filtered rows and status maps.
type CapabilityCountSummary struct {
	ObservedParents       int  `json:"observed_parents"`
	OpenParents           int  `json:"open_parents"`
	VerifyEligibleParents int  `json:"verify_eligible_parents"`
	VerifiedParents       int  `json:"verified_parents"`
	BlockedParents        int  `json:"blocked_parents"`
	TotalDeclaredRequired int  `json:"total_declared_required"`
	TotalProvedMerged     int  `json:"total_proved_merged"`
	CountsObservedOnly    bool `json:"counts_observed_only"`
	AllowTotalDisplay     bool `json:"allow_total_display"`
}

// CapabilityMergedCount records proved/declared slice counts for one capability.
type CapabilityMergedCount struct {
	DeclaredRequiredCount int  `json:"declared_required_count"`
	ProvedMergedCount     int  `json:"proved_merged_count"`
	CountsObservedOnly    bool `json:"counts_observed_only"`
}

// SchedulerTickDisposition explicitly distinguishes a zero-deferred tick during
// partial discovery from both a verified empty queue and an execution failure
// (ADR-0005 AC-4 / AC-6).
type SchedulerTickDisposition struct {
	Disposition          string `json:"disposition"`
	SchedulerStatus      string `json:"scheduler_status"`
	CompletenessStatus   string `json:"completeness_status"`
	DeferredCount        int    `json:"deferred_count"`
	IsVerifiedEmptyQueue bool   `json:"is_verified_empty_queue"`
	IsPartialDiscovery   bool   `json:"is_partial_discovery"`
	IsExecutionFailure   bool   `json:"is_execution_failure"`
	Summary              string `json:"summary"`
}

// CapabilityV2Item is one capability row in the management v2 capabilities view.
type CapabilityV2Item struct {
	CapabilityID          string                          `json:"capability_id"`
	Parent                CapabilityGraphRepoIssueRef     `json:"parent"`
	Title                 string                          `json:"title,omitempty"`
	State                 string                          `json:"state,omitempty"`
	Stage                 string                          `json:"stage,omitempty"`
	CompletenessStatus    string                          `json:"completeness_status"`
	VerificationStatus    string                          `json:"verification_status"`
	VerifyEligible        bool                            `json:"verify_eligible"`
	ClosureDigest         string                          `json:"closure_digest,omitempty"`
	DeclaredRequiredCount int                             `json:"declared_required_count"`
	ProvedMergedCount     int                             `json:"proved_merged_count"`
	CountsObservedOnly    bool                            `json:"counts_observed_only"`
	Prerequisites         []CapabilityGraphRepoIssueRef   `json:"prerequisites,omitempty"`
	DependencyBlockers    []CapabilityGraphRepoIssueRef   `json:"dependency_blockers,omitempty"`
	GapCodes              []string                        `json:"gap_codes,omitempty"`
	Gaps                  []ManagementV2Warning           `json:"gaps,omitempty"`
	HoldReason            string                          `json:"hold_reason,omitempty"`
	RecoveryAction        string                          `json:"recovery_action,omitempty"`
	DispatchReceipt       *CapabilityGraphDispatchReceipt `json:"dispatch_receipt,omitempty"`
}

// CapabilitiesV2View is the management v2 projection for
// GET /api/v2/projects/{project}/capabilities.
type CapabilitiesV2View struct {
	Envelope                      ManagementV2Envelope                `json:"envelope"`
	SchedulerStatus               string                              `json:"scheduler_status"`
	SchedulerStatusClassification CapabilityGraphStatusClassification `json:"scheduler_status_classification"`
	Summary                       CapabilityCountSummary              `json:"summary"`
	Capabilities                  []CapabilityV2Item                  `json:"capabilities"`
}

// StatusV2View is the management v2 projection for
// GET /api/v2/projects/{project}/status.
//
// Unlike the paginated list surfaces (capabilities, roadmap, blockers), status
// returns a single-document summary snapshot of all matching capabilities for
// the frozen generation (Envelope.Pagination is nil; Limit and Cursor are not
// applied to status).
type StatusV2View struct {
	Envelope                       ManagementV2Envelope                     `json:"envelope"`
	SchedulerStatus                string                                   `json:"scheduler_status"`
	SchedulerStatusClassification  CapabilityGraphStatusClassification      `json:"scheduler_status_classification"`
	TickDisposition                SchedulerTickDisposition                 `json:"tick_disposition"`
	Counts                         CapabilityCountSummary                   `json:"counts"`
	CapabilityIDs                  []string                                 `json:"capability_ids"`
	VerifyEligibleIDs              []string                                 `json:"verify_eligible_ids"`
	BlockedCapabilityIDs           []string                                 `json:"blocked_capability_ids"`
	MergedCountsByCapability       map[string]CapabilityMergedCount         `json:"merged_counts_by_capability"`
	DependencyBlockersByCapability map[string][]CapabilityGraphRepoIssueRef `json:"dependency_blockers_by_capability"`
	GapCount                       int                                      `json:"gap_count"`
	Gaps                           []ManagementV2Warning                    `json:"gaps,omitempty"`
}

// RoadmapV2Item is one capability milestone row in the management v2 roadmap view.
type RoadmapV2Item struct {
	CapabilityID          string                        `json:"capability_id"`
	Parent                CapabilityGraphRepoIssueRef   `json:"parent"`
	Title                 string                        `json:"title,omitempty"`
	State                 string                        `json:"state,omitempty"`
	CompletenessStatus    string                        `json:"completeness_status"`
	VerificationStatus    string                        `json:"verification_status"`
	VerifyEligible        bool                          `json:"verify_eligible"`
	ReadyForVerification  bool                          `json:"ready_for_verification"`
	DeclaredRequiredCount int                           `json:"declared_required_count"`
	ProvedMergedCount     int                           `json:"proved_merged_count"`
	CountsObservedOnly    bool                          `json:"counts_observed_only"`
	Prerequisites         []CapabilityGraphRepoIssueRef `json:"prerequisites,omitempty"`
	DependencyBlockers    []CapabilityGraphRepoIssueRef `json:"dependency_blockers,omitempty"`
	BlockingGapCodes      []string                      `json:"blocking_gap_codes,omitempty"`
	HoldReason            string                        `json:"hold_reason,omitempty"`
	RecoveryAction        string                        `json:"recovery_action,omitempty"`
}

// RoadmapV2View is the management v2 projection for
// GET /api/v2/projects/{project}/roadmap.
type RoadmapV2View struct {
	Envelope                      ManagementV2Envelope                `json:"envelope"`
	SchedulerStatus               string                              `json:"scheduler_status"`
	SchedulerStatusClassification CapabilityGraphStatusClassification `json:"scheduler_status_classification"`
	Summary                       CapabilityCountSummary              `json:"summary"`
	Items                         []RoadmapV2Item                     `json:"items"`
}

// BlockerV2Item is one surfaced dependency, coverage, policy, or indeterminate
// blocker row in the management v2 blockers view.
type BlockerV2Item struct {
	BlockerID             string                            `json:"blocker_id"`
	Kind                  string                            `json:"kind"`
	CapabilityID          string                            `json:"capability_id,omitempty"`
	Parent                *CapabilityGraphRepoIssueRef      `json:"parent,omitempty"`
	DeclaredRequiredCount int                               `json:"declared_required_count,omitempty"`
	ProvedMergedCount     int                               `json:"proved_merged_count,omitempty"`
	CountsObservedOnly    bool                              `json:"counts_observed_only"`
	VerifyEligible        bool                              `json:"verify_eligible"`
	DependencyBlockers    []CapabilityGraphRepoIssueRef     `json:"dependency_blockers,omitempty"`
	GapCode               string                            `json:"gap_code,omitempty"`
	GapClassification     *CapabilityGraphGapClassification `json:"gap_classification,omitempty"`
	Source                string                            `json:"source,omitempty"`
	Message               string                            `json:"message"`
	RecoveryAction        string                            `json:"recovery_action"`
	RetryAfter            *time.Time                        `json:"retry_after,omitempty"`
	HoldReason            string                            `json:"hold_reason,omitempty"`
}

// BlockersV2View is the management v2 projection for
// GET /api/v2/projects/{project}/blockers.
type BlockersV2View struct {
	Envelope                      ManagementV2Envelope                `json:"envelope"`
	SchedulerStatus               string                              `json:"scheduler_status"`
	SchedulerStatusClassification CapabilityGraphStatusClassification `json:"scheduler_status_classification"`
	Summary                       CapabilityCountSummary              `json:"summary"`
	Blockers                      []BlockerV2Item                     `json:"blockers"`
}

// CapabilityGraphManagementBundle holds all four management v2 projections
// derived atomically from one immutable capability_graph generation.
type CapabilityGraphManagementBundle struct {
	Generation   CapabilityGraphGeneration `json:"generation"`
	Capabilities CapabilitiesV2View        `json:"capabilities"`
	Status       StatusV2View              `json:"status"`
	Roadmap      RoadmapV2View             `json:"roadmap"`
	Blockers     BlockersV2View            `json:"blockers"`
}

// CapabilityGraphProjectRegistry holds one immutable published
// CapabilityGraphResult per project with strict project isolation and
// fail-closed authorization across all four management v2 surfaces.
type CapabilityGraphProjectRegistry struct {
	mu       sync.RWMutex
	projects map[string]CapabilityGraphResult
}

// NewCapabilityGraphProjectRegistry constructs an empty multi-project registry.
func NewCapabilityGraphProjectRegistry() *CapabilityGraphProjectRegistry {
	return &CapabilityGraphProjectRegistry{
		projects: make(map[string]CapabilityGraphResult),
	}
}

// PublishProjectGeneration stores a deep immutable copy of result under its
// normalized project key.
func (r *CapabilityGraphProjectRegistry) PublishProjectGeneration(result CapabilityGraphResult) error {
	normProject := strings.ToLower(strings.TrimSpace(result.Project))
	if normProject == "" {
		return fmt.Errorf("%w: project must be non-empty", ErrInvalidCapabilityGraphInput)
	}
	if strings.TrimSpace(result.Generation.GenerationID) == "" {
		return fmt.Errorf("%w: generation_id must be non-empty", ErrInvalidCapabilityGraphInput)
	}
	cloned, err := cloneCapabilityGraphResult(result)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.projects == nil {
		r.projects = make(map[string]CapabilityGraphResult)
	}
	r.projects[normProject] = cloned
	return nil
}

// Snapshot returns an immutable copy of the currently published generation for
// project after verifying reader authorization.
func (r *CapabilityGraphProjectRegistry) Snapshot(project string, auth CapabilityGraphReaderAuth) (CapabilityGraphResult, error) {
	if err := AuthorizeCapabilityGraphReader(auth, project); err != nil {
		return CapabilityGraphResult{}, err
	}
	normProject := strings.ToLower(strings.TrimSpace(project))
	r.mu.RLock()
	res, ok := r.projects[normProject]
	r.mu.RUnlock()
	if !ok {
		return CapabilityGraphResult{}, fmt.Errorf("%w: %q", ErrCapabilityGraphProjectNotFound, strings.TrimSpace(project))
	}
	return cloneCapabilityGraphResult(res)
}

// ProjectCapabilities projects GET /api/v2/projects/{project}/capabilities.
func (r *CapabilityGraphProjectRegistry) ProjectCapabilities(project string, query CapabilityGraphViewQuery) (CapabilitiesV2View, error) {
	snap, err := r.Snapshot(project, query.Auth)
	if err != nil {
		return CapabilitiesV2View{}, err
	}
	query.Project = snap.Project
	return ProjectCapabilitiesView(snap, query)
}

// ProjectStatus projects GET /api/v2/projects/{project}/status.
func (r *CapabilityGraphProjectRegistry) ProjectStatus(project string, query CapabilityGraphViewQuery) (StatusV2View, error) {
	snap, err := r.Snapshot(project, query.Auth)
	if err != nil {
		return StatusV2View{}, err
	}
	query.Project = snap.Project
	return ProjectStatusView(snap, query)
}

// ProjectRoadmap projects GET /api/v2/projects/{project}/roadmap.
func (r *CapabilityGraphProjectRegistry) ProjectRoadmap(project string, query CapabilityGraphViewQuery) (RoadmapV2View, error) {
	snap, err := r.Snapshot(project, query.Auth)
	if err != nil {
		return RoadmapV2View{}, err
	}
	query.Project = snap.Project
	return ProjectRoadmapView(snap, query)
}

// ProjectBlockers projects GET /api/v2/projects/{project}/blockers.
func (r *CapabilityGraphProjectRegistry) ProjectBlockers(project string, query CapabilityGraphViewQuery) (BlockersV2View, error) {
	snap, err := r.Snapshot(project, query.Auth)
	if err != nil {
		return BlockersV2View{}, err
	}
	query.Project = snap.Project
	return ProjectBlockersView(snap, query)
}

// ProjectAllViews projects all four management v2 surfaces atomically from a
// single frozen generation snapshot for project.
func (r *CapabilityGraphProjectRegistry) ProjectAllViews(project string, query CapabilityGraphViewQuery) (CapabilityGraphManagementBundle, error) {
	snap, err := r.Snapshot(project, query.Auth)
	if err != nil {
		return CapabilityGraphManagementBundle{}, err
	}
	query.Project = snap.Project
	return ProjectAllManagementViews(snap, query)
}

// ProjectAllManagementViews projects capabilities, status, roadmap, and
// blockers from one immutable CapabilityGraphResult.
func ProjectAllManagementViews(result CapabilityGraphResult, query CapabilityGraphViewQuery) (CapabilityGraphManagementBundle, error) {
	caps, err := ProjectCapabilitiesView(result, query)
	if err != nil {
		return CapabilityGraphManagementBundle{}, err
	}
	status, err := ProjectStatusView(result, query)
	if err != nil {
		return CapabilityGraphManagementBundle{}, err
	}
	roadmap, err := ProjectRoadmapView(result, query)
	if err != nil {
		return CapabilityGraphManagementBundle{}, err
	}
	blockers, err := ProjectBlockersView(result, query)
	if err != nil {
		return CapabilityGraphManagementBundle{}, err
	}
	return CapabilityGraphManagementBundle{
		Generation:   result.Generation,
		Capabilities: caps,
		Status:       status,
		Roadmap:      roadmap,
		Blockers:     blockers,
	}, nil
}

// DeriveCapabilityGraphSchedulerStatus enforces ADR-0005 INV-0005-04 and
// forward-compatible indeterminate semantics across scheduler and management
// consumers:
//   - Any unrecognized future scheduler status is preserved and classified as
//     indeterminate (never healthy, never nominal idle).
//   - Incomplete, unavailable, or indeterminate coverage NEVER emits
//     idle_no_eligible_work; it emits capability_eligibility_unknown unless
//     verified work_available or p0_active is explicitly established.
func DeriveCapabilityGraphSchedulerStatus(result CapabilityGraphResult) (string, CapabilityGraphStatusClassification) {
	rawStatus := strings.TrimSpace(result.SchedulerStatus)
	indet := RenderIndeterminateCapabilityGraphState(result)

	if rawStatus != "" {
		cls := ClassifyCapabilityGraphSchedulerStatus(rawStatus)
		if !cls.Known {
			// Preserve unknown future scheduler status and classify indeterminate.
			return rawStatus, cls
		}
		if rawStatus == SchedulerStatusIdleNoEligibleWork && indet.Indeterminate {
			return SchedulerStatusCapabilityEligibilityUnknown, ClassifyCapabilityGraphSchedulerStatus(SchedulerStatusCapabilityEligibilityUnknown)
		}
		return rawStatus, cls
	}

	if indet.Indeterminate {
		return SchedulerStatusCapabilityEligibilityUnknown, ClassifyCapabilityGraphSchedulerStatus(SchedulerStatusCapabilityEligibilityUnknown)
	}
	for _, p := range result.Parents {
		if p.VerifyEligible {
			return SchedulerStatusWorkAvailable, ClassifyCapabilityGraphSchedulerStatus(SchedulerStatusWorkAvailable)
		}
	}
	return SchedulerStatusIdleNoEligibleWork, ClassifyCapabilityGraphSchedulerStatus(SchedulerStatusIdleNoEligibleWork)
}

// ClassifySchedulerTickDisposition explicitly distinguishes a zero-deferred
// tick during partial discovery from both a verified empty queue and an
// execution failure (ADR-0005 AC-4 / AC-6).
func ClassifySchedulerTickDisposition(result CapabilityGraphResult, deferredCount int, executionFailure bool) SchedulerTickDisposition {
	if deferredCount < 0 {
		deferredCount = 0
	}
	schedStatus, schedCls := DeriveCapabilityGraphSchedulerStatus(result)
	indet := RenderIndeterminateCapabilityGraphState(result)
	compStatus := strings.TrimSpace(result.Generation.Completeness.Status)
	if compStatus == "" {
		compStatus = CapabilityGraphCompletenessUnavailable
	}

	out := SchedulerTickDisposition{
		SchedulerStatus:    schedStatus,
		CompletenessStatus: compStatus,
		DeferredCount:      deferredCount,
	}

	switch {
	case executionFailure:
		out.Disposition = SchedulerTickDispositionExecutionFailure
		out.IsExecutionFailure = true
		out.Summary = "Tick recorded an execution failure; inspect job diagnostics rather than treating as an empty queue or discovery hold."
	case schedStatus == SchedulerStatusP0Active || schedStatus == SchedulerStatusWorkAvailable:
		out.Disposition = SchedulerTickDispositionWorkScheduled
		out.Summary = fmt.Sprintf("Eligible work available (%s) with %d deferred item(s).", schedStatus, deferredCount)
	case indet.Indeterminate || schedCls.Indeterminate || compStatus != CapabilityGraphCompletenessComplete:
		out.Disposition = SchedulerTickDispositionPartialDiscoveryHold
		out.IsPartialDiscovery = true
		out.Summary = fmt.Sprintf("Discovery coverage is %s (%s) with %d deferred item(s); neither a verified empty queue nor an execution failure.",
			compStatus, schedStatus, deferredCount)
	case deferredCount == 0:
		out.Disposition = SchedulerTickDispositionVerifiedEmpty
		out.IsVerifiedEmptyQueue = true
		out.Summary = "Complete capability graph verified zero eligible and zero deferred work items."
	default:
		out.Disposition = SchedulerTickDispositionVerifiedIdleDeferred
		out.Summary = fmt.Sprintf("Complete capability graph verified zero eligible work with %d explicitly deferred item(s).", deferredCount)
	}
	return out
}

// RenderIndeterminateCapabilityGraphState evaluates forward-compatible consumer
// health across completeness status, scheduler status, and all scoped gap codes.
// Any unrecognized future gap code, scheduler status, or completeness status
// forces Indeterminate=true, Health="indeterminate", AllowNominalIdle=false,
// and AllowTotalDisplay=false (ADR-0005 INV-0005-03).
func RenderIndeterminateCapabilityGraphState(result CapabilityGraphResult) IndeterminateRenderState {
	compStatus := strings.TrimSpace(result.Generation.Completeness.Status)
	compCls := ClassifyCapabilityGraphCompleteness(compStatus)

	schedStatus := strings.TrimSpace(result.SchedulerStatus)
	var schedCls CapabilityGraphStatusClassification
	if schedStatus != "" {
		schedCls = ClassifyCapabilityGraphSchedulerStatus(schedStatus)
	}

	unknownGapSet := make(map[string]bool)
	inspectGaps := func(gaps []CapabilityGraphGap) {
		for _, g := range gaps {
			cls := ClassifyCapabilityGraphGapCode(g.Code)
			if !cls.Known {
				code := strings.TrimSpace(g.Code)
				if code == "" {
					code = "<empty>"
				}
				unknownGapSet[code] = true
			}
		}
	}
	inspectGaps(result.Gaps)
	inspectGaps(result.Generation.Completeness.Gaps)
	for _, p := range result.Parents {
		inspectGaps(p.Gaps)
	}

	unknownGaps := sortedMapKeys(unknownGapSet)
	unknownComp := ""
	if !compCls.Known {
		unknownComp = compStatus
		if unknownComp == "" {
			unknownComp = "<empty>"
		}
	}
	unknownSched := ""
	if schedStatus != "" && !schedCls.Known {
		unknownSched = schedStatus
	}

	indeterminate := !compCls.Complete ||
		compCls.Indeterminate ||
		len(unknownGaps) > 0 ||
		unknownComp != "" ||
		unknownSched != "" ||
		(schedStatus != "" && schedCls.Indeterminate) ||
		!result.RootEnumerationComplete

	health := ConsumerHealthHealthy
	allowTotal := true
	allowNominalIdle := true
	summary := "Complete capability graph generation; totals and nominal idle status are authorized."
	if indeterminate {
		health = ConsumerHealthIndeterminate
		allowTotal = false
		allowNominalIdle = false
		reasons := make([]string, 0, 4)
		if unknownComp != "" {
			reasons = append(reasons, fmt.Sprintf("unrecognized completeness status %q", unknownComp))
		} else if !compCls.Complete {
			reasons = append(reasons, fmt.Sprintf("completeness status is %q", compStatus))
		}
		if unknownSched != "" {
			reasons = append(reasons, fmt.Sprintf("unrecognized scheduler status %q", unknownSched))
		} else if schedStatus == SchedulerStatusCapabilityEligibilityUnknown {
			reasons = append(reasons, "scheduler eligibility is unknown")
		}
		if len(unknownGaps) > 0 {
			reasons = append(reasons, fmt.Sprintf("unrecognized gap code(s): %s", strings.Join(unknownGaps, ", ")))
		}
		if !result.RootEnumerationComplete {
			reasons = append(reasons, "root open-parent enumeration is incomplete")
		}
		summary = "Indeterminate capability graph state (counts observed-only; nominal idle withheld): " + strings.Join(reasons, "; ")
	}

	return IndeterminateRenderState{
		Indeterminate:             indeterminate,
		Health:                    health,
		AllowNominalIdle:          allowNominalIdle,
		AllowTotalDisplay:         allowTotal,
		UnknownGapCodes:           unknownGaps,
		UnknownSchedulerStatus:    unknownSched,
		UnknownCompletenessStatus: unknownComp,
		Summary:                   summary,
	}
}

// ProjectCapabilitiesView projects GET /api/v2/projects/{project}/capabilities
// from one immutable CapabilityGraphResult.
func ProjectCapabilitiesView(result CapabilityGraphResult, query CapabilityGraphViewQuery) (CapabilitiesV2View, error) {
	if err := authorizeViewQuery(result, query); err != nil {
		return CapabilitiesV2View{}, err
	}
	schedStatus, schedCls := DeriveCapabilityGraphSchedulerStatus(result)
	indet := RenderIndeterminateCapabilityGraphState(result)
	allItems := buildCapabilityV2Items(result, indet, query.KnownSecrets)
	filtered := filterCapabilityV2Items(allItems, query)
	summary := computeCapabilityCountSummary(result, filtered, indet)
	filterHash := computeViewFilterHash(CapabilityGraphViewCapabilities, query)
	pageItems, pagination, err := paginateSlice(filtered, result.Project, CapabilityGraphViewCapabilities, result.Generation.GenerationID, filterHash, query.Limit, query.Cursor, indet.Indeterminate)
	if err != nil {
		return CapabilitiesV2View{}, err
	}

	env := buildManagementV2Envelope(result, CapabilityGraphViewCapabilities, indet, pagination, query.KnownSecrets)
	return CapabilitiesV2View{
		Envelope:                      env,
		SchedulerStatus:               schedStatus,
		SchedulerStatusClassification: schedCls,
		Summary:                       summary,
		Capabilities:                  pageItems,
	}, nil
}

// ProjectStatusView projects GET /api/v2/projects/{project}/status from one
// immutable CapabilityGraphResult. Status returns a single-document summary
// snapshot of all matching capabilities (Limit and Cursor are ignored and
// Envelope.Pagination is nil); Counts is computed over the same filter-scoped
// capability set as capabilities, roadmap, and blockers.
func ProjectStatusView(result CapabilityGraphResult, query CapabilityGraphViewQuery) (StatusV2View, error) {
	if err := authorizeViewQuery(result, query); err != nil {
		return StatusV2View{}, err
	}
	schedStatus, schedCls := DeriveCapabilityGraphSchedulerStatus(result)
	indet := RenderIndeterminateCapabilityGraphState(result)
	allItems := buildCapabilityV2Items(result, indet, query.KnownSecrets)
	filtered := filterCapabilityV2Items(allItems, query)
	summary := computeCapabilityCountSummary(result, filtered, indet)
	env := buildManagementV2Envelope(result, CapabilityGraphViewStatus, indet, nil, query.KnownSecrets)

	capIDs := make([]string, 0, len(filtered))
	eligibleIDs := make([]string, 0)
	blockedIDs := make([]string, 0)
	mergedCounts := make(map[string]CapabilityMergedCount, len(filtered))
	depBlockers := make(map[string][]CapabilityGraphRepoIssueRef, len(filtered))

	for _, item := range filtered {
		capIDs = append(capIDs, item.CapabilityID)
		if item.VerifyEligible {
			eligibleIDs = append(eligibleIDs, item.CapabilityID)
		}
		if isCapabilityItemBlocked(item) {
			blockedIDs = append(blockedIDs, item.CapabilityID)
		}
		mergedCounts[item.CapabilityID] = CapabilityMergedCount{
			DeclaredRequiredCount: item.DeclaredRequiredCount,
			ProvedMergedCount:     item.ProvedMergedCount,
			CountsObservedOnly:    item.CountsObservedOnly,
		}
		if len(item.DependencyBlockers) > 0 {
			depBlockers[item.CapabilityID] = append([]CapabilityGraphRepoIssueRef(nil), item.DependencyBlockers...)
		} else {
			depBlockers[item.CapabilityID] = []CapabilityGraphRepoIssueRef{}
		}
	}

	return StatusV2View{
		Envelope:                       env,
		SchedulerStatus:                schedStatus,
		SchedulerStatusClassification:  schedCls,
		TickDisposition:                ClassifySchedulerTickDisposition(result, query.DeferredCount, query.ExecutionFailure),
		Counts:                         summary,
		CapabilityIDs:                  capIDs,
		VerifyEligibleIDs:              eligibleIDs,
		BlockedCapabilityIDs:           blockedIDs,
		MergedCountsByCapability:       mergedCounts,
		DependencyBlockersByCapability: depBlockers,
		GapCount:                       len(env.Completeness.Warnings),
		Gaps:                           append([]ManagementV2Warning(nil), env.Completeness.Warnings...),
	}, nil
}

// ProjectRoadmapView projects GET /api/v2/projects/{project}/roadmap from one
// immutable CapabilityGraphResult.
func ProjectRoadmapView(result CapabilityGraphResult, query CapabilityGraphViewQuery) (RoadmapV2View, error) {
	if err := authorizeViewQuery(result, query); err != nil {
		return RoadmapV2View{}, err
	}
	schedStatus, schedCls := DeriveCapabilityGraphSchedulerStatus(result)
	indet := RenderIndeterminateCapabilityGraphState(result)
	allItems := buildCapabilityV2Items(result, indet, query.KnownSecrets)
	filtered := filterCapabilityV2Items(allItems, query)
	summary := computeCapabilityCountSummary(result, filtered, indet)

	roadmapRows := make([]RoadmapV2Item, 0, len(filtered))
	for _, item := range filtered {
		roadmapRows = append(roadmapRows, RoadmapV2Item{
			CapabilityID:          item.CapabilityID,
			Parent:                item.Parent,
			Title:                 item.Title,
			State:                 item.State,
			CompletenessStatus:    item.CompletenessStatus,
			VerificationStatus:    item.VerificationStatus,
			VerifyEligible:        item.VerifyEligible,
			ReadyForVerification:  item.VerifyEligible,
			DeclaredRequiredCount: item.DeclaredRequiredCount,
			ProvedMergedCount:     item.ProvedMergedCount,
			CountsObservedOnly:    item.CountsObservedOnly,
			Prerequisites:         append([]CapabilityGraphRepoIssueRef(nil), item.Prerequisites...),
			DependencyBlockers:    append([]CapabilityGraphRepoIssueRef(nil), item.DependencyBlockers...),
			BlockingGapCodes:      append([]string(nil), item.GapCodes...),
			HoldReason:            item.HoldReason,
			RecoveryAction:        item.RecoveryAction,
		})
	}

	filterHash := computeViewFilterHash(CapabilityGraphViewRoadmap, query)
	pageItems, pagination, err := paginateSlice(roadmapRows, result.Project, CapabilityGraphViewRoadmap, result.Generation.GenerationID, filterHash, query.Limit, query.Cursor, indet.Indeterminate)
	if err != nil {
		return RoadmapV2View{}, err
	}

	env := buildManagementV2Envelope(result, CapabilityGraphViewRoadmap, indet, pagination, query.KnownSecrets)
	return RoadmapV2View{
		Envelope:                      env,
		SchedulerStatus:               schedStatus,
		SchedulerStatusClassification: schedCls,
		Summary:                       summary,
		Items:                         pageItems,
	}, nil
}

// ProjectBlockersView projects GET /api/v2/projects/{project}/blockers from one
// immutable CapabilityGraphResult.
func ProjectBlockersView(result CapabilityGraphResult, query CapabilityGraphViewQuery) (BlockersV2View, error) {
	if err := authorizeViewQuery(result, query); err != nil {
		return BlockersV2View{}, err
	}
	schedStatus, schedCls := DeriveCapabilityGraphSchedulerStatus(result)
	indet := RenderIndeterminateCapabilityGraphState(result)
	allItems := buildCapabilityV2Items(result, indet, query.KnownSecrets)
	filtered := filterCapabilityV2Items(allItems, query)
	summary := computeCapabilityCountSummary(result, filtered, indet)

	blockers := buildBlockerV2Items(result, filtered, indet, query)
	filterHash := computeViewFilterHash(CapabilityGraphViewBlockers, query)
	pageItems, pagination, err := paginateSlice(blockers, result.Project, CapabilityGraphViewBlockers, result.Generation.GenerationID, filterHash, query.Limit, query.Cursor, indet.Indeterminate)
	if err != nil {
		return BlockersV2View{}, err
	}

	env := buildManagementV2Envelope(result, CapabilityGraphViewBlockers, indet, pagination, query.KnownSecrets)
	return BlockersV2View{
		Envelope:                      env,
		SchedulerStatus:               schedStatus,
		SchedulerStatusClassification: schedCls,
		Summary:                       summary,
		Blockers:                      pageItems,
	}, nil
}

// FormatCapabilityGraphMarkdown renders a deterministic, bounded, sanitized
// Markdown summary of a capability-graph/v1 evaluation result for offline CLI
// replay and operator diagnostics.
func FormatCapabilityGraphMarkdown(result CapabilityGraphResult) string {
	schedStatus, schedCls := DeriveCapabilityGraphSchedulerStatus(result)
	indet := RenderIndeterminateCapabilityGraphState(result)
	warnings := collectSanitizedWarnings(result, nil)

	var b strings.Builder
	fmt.Fprintf(&b, "# Capability Graph Evaluation (`%s`)\n\n",
		formatRetryMarkdownText(nonEmptyOrDefault(result.Schema, CapabilityGraphSchemaV1), DefaultMaxRetryMarkdownFieldBytes))
	fmt.Fprintf(&b, "- **Project:** `%s`\n", formatRetryMarkdownText(result.Project, DefaultMaxRetryMarkdownFieldBytes))
	fmt.Fprintf(&b, "- **Contract Version:** `%s`\n", formatRetryMarkdownText(nonEmptyOrDefault(result.ContractVersion, CapabilityGraphContractVersionV1), DefaultMaxRetryMarkdownFieldBytes))
	fmt.Fprintf(&b, "- **Policy Version:** `%s`\n", formatRetryMarkdownText(result.PolicyVersion, DefaultMaxRetryMarkdownFieldBytes))
	fmt.Fprintf(&b, "- **Generation ID:** `%s`\n", formatRetryMarkdownText(result.Generation.GenerationID, DefaultMaxRetryMarkdownFieldBytes))
	fmt.Fprintf(&b, "- **Observed At (UTC):** `%s` (freshness=%ds)\n",
		result.Generation.Provenance.ObservedAt.UTC().Format(time.RFC3339),
		result.Generation.Provenance.FreshnessSeconds)
	fmt.Fprintf(&b, "- **Completeness:** `%s` (health=`%s`, counts_observed_only=`%t`, root_enumeration_complete=`%t`)\n",
		formatRetryMarkdownText(result.Generation.Completeness.Status, DefaultMaxRetryMarkdownFieldBytes),
		formatRetryMarkdownText(indet.Health, DefaultMaxRetryMarkdownFieldBytes),
		indet.Indeterminate || result.CountsObservedOnly,
		result.RootEnumerationComplete)
	fmt.Fprintf(&b, "- **Scheduler Status:** `%s` (known=`%t`, indeterminate=`%t`)\n",
		formatRetryMarkdownText(schedStatus, DefaultMaxRetryMarkdownFieldBytes),
		schedCls.Known,
		schedCls.Indeterminate)
	fmt.Fprintf(&b, "- **Observed Parents:** `%d`\n", result.ObservedParentCount)
	if indet.Indeterminate {
		fmt.Fprintf(&b, "- **Indeterminate Notice:** %s\n",
			formatRetryMarkdownText(indet.Summary, DefaultMaxRetryMarkdownBriefBytes))
	}
	b.WriteByte('\n')

	b.WriteString("## Capabilities\n\n")
	if len(result.Parents) == 0 {
		if indet.Indeterminate {
			b.WriteString("_No parents observed (total unknown due to incomplete/unavailable coverage)._\n\n")
		} else {
			b.WriteString("_No open capabilities observed (verified known zero)._\n\n")
		}
	} else {
		b.WriteString("| Capability | Verification | Completeness | Merged/Declared | Verify Eligible | Closure Digest | Dependency Blockers | Hold / Gaps |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- |\n")
		for _, p := range result.Parents {
			depBlockers := deriveParentDependencyBlockers(p)
			depTokens := make([]string, 0, len(depBlockers))
			for _, d := range depBlockers {
				depTokens = append(depTokens, d.String())
			}
			depStr := "none"
			if len(depTokens) > 0 {
				depStr = strings.Join(depTokens, ", ")
			}
			digestStr := "none"
			if strings.TrimSpace(p.ClosureDigest) != "" {
				digestStr = p.ClosureDigest
				if len(digestStr) > 16 {
					digestStr = digestStr[:16] + "..."
				}
			}
			holdParts := make([]string, 0, len(p.Gaps)+1)
			if strings.TrimSpace(p.HoldReason) != "" {
				holdParts = append(holdParts, p.HoldReason)
			}
			for _, g := range p.Gaps {
				holdParts = append(holdParts, g.Code)
			}
			holdStr := "none"
			if len(holdParts) > 0 {
				holdStr = strings.Join(holdParts, "; ")
			}
			fmt.Fprintf(&b, "| `%s` | `%s` | `%s` | `%d/%d` | `%t` | `%s` | `%s` | %s |\n",
				formatRetryMarkdownText(p.Parent.Normalized().String(), DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(nonEmptyOrDefault(p.CapabilityStatus.VerificationStatus, "pending"), DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(p.CompletenessStatus, DefaultMaxRetryMarkdownFieldBytes),
				p.ProvedMergedCount,
				p.DeclaredRequiredCount,
				p.VerifyEligible,
				formatRetryMarkdownText(digestStr, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(depStr, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(holdStr, DefaultMaxRetryMarkdownFieldBytes),
			)
		}
		b.WriteByte('\n')
	}

	b.WriteString("## Scoped Gaps\n\n")
	if len(warnings) == 0 {
		b.WriteString("_No scoped gaps recorded._\n")
		return b.String()
	}
	b.WriteString("| Code | Health | Scope | Source | Retry After | Recovery Action |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	for _, w := range warnings {
		retryStr := "none"
		if w.RetryAfter != nil && !w.RetryAfter.IsZero() {
			retryStr = w.RetryAfter.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(&b, "| `%s` | `%s` | `%s` | `%s` | `%s` | %s |\n",
			formatRetryMarkdownText(w.Code, DefaultMaxRetryMarkdownFieldBytes),
			formatRetryMarkdownText(w.Classification.Health, DefaultMaxRetryMarkdownFieldBytes),
			formatRetryMarkdownText(w.Scope, DefaultMaxRetryMarkdownFieldBytes),
			formatRetryMarkdownText(nonEmptyOrDefault(w.Source, "n/a"), DefaultMaxRetryMarkdownFieldBytes),
			formatRetryMarkdownText(retryStr, DefaultMaxRetryMarkdownFieldBytes),
			formatRetryMarkdownText(w.RecoveryAction, DefaultMaxRetryMarkdownFieldBytes),
		)
	}
	return b.String()
}

// --- Internal view projection, cursor, and cloning helpers ---

func authorizeViewQuery(result CapabilityGraphResult, query CapabilityGraphViewQuery) error {
	targetProject := strings.TrimSpace(result.Project)
	if targetProject == "" {
		return fmt.Errorf("%w: generation missing project identity", ErrInvalidCapabilityGraphInput)
	}
	if reqProj := strings.TrimSpace(query.Project); reqProj != "" {
		if err := AuthorizeCapabilityGraphReader(query.Auth, reqProj); err != nil {
			return err
		}
		if !strings.EqualFold(reqProj, targetProject) {
			return fmt.Errorf("%w: requested project %q does not match generation project %q",
				ErrUnauthorizedCapabilityGraphReader, reqProj, targetProject)
		}
	}
	return AuthorizeCapabilityGraphReader(query.Auth, targetProject)
}

func buildManagementV2Envelope(
	result CapabilityGraphResult,
	surface string,
	indet IndeterminateRenderState,
	pagination *ManagementV2Pagination,
	knownSecrets []string,
) ManagementV2Envelope {
	warnings := collectSanitizedWarnings(result, knownSecrets)
	var earliestRetry *time.Time
	for _, w := range warnings {
		if w.RetryAfter != nil && !w.RetryAfter.IsZero() {
			u := w.RetryAfter.UTC()
			if earliestRetry == nil || u.Before(*earliestRetry) {
				cp := u
				earliestRetry = &cp
			}
		}
	}

	prov := result.Generation.Provenance
	if strings.TrimSpace(prov.Source) == "" {
		prov.Source = CapabilityGraphProvenanceSource
	}
	if strings.TrimSpace(prov.ArtifactRef) == "" {
		prov.ArtifactRef = result.Generation.GenerationID
	}
	if prov.ObservedAt.IsZero() && !result.Generation.ObservedAt.IsZero() {
		prov.ObservedAt = result.Generation.ObservedAt.UTC()
	} else if !prov.ObservedAt.IsZero() {
		prov.ObservedAt = prov.ObservedAt.UTC()
	}

	stale := make([]string, 0, len(result.Generation.Completeness.StaleSources))
	for _, s := range result.Generation.Completeness.StaleSources {
		stale = append(stale, sanitizeRefreshMessage(s, "source", knownSecrets))
	}
	sort.Strings(stale)

	missing := make([]string, 0, len(result.Generation.Completeness.MissingSources))
	for _, s := range result.Generation.Completeness.MissingSources {
		missing = append(missing, sanitizeRefreshMessage(s, "source", knownSecrets))
	}
	sort.Strings(missing)

	compStatus := strings.TrimSpace(result.Generation.Completeness.Status)
	if compStatus == "" {
		compStatus = CapabilityGraphCompletenessUnavailable
	}

	return ManagementV2Envelope{
		EnvelopeVersion: ManagementV2EnvelopeVersion,
		Schema:          nonEmptyOrDefault(result.Schema, CapabilityGraphSchemaV1),
		ContractVersion: nonEmptyOrDefault(result.ContractVersion, CapabilityGraphContractVersionV1),
		Surface:         surface,
		Project:         result.Project,
		GenerationID:    result.Generation.GenerationID,
		Provenance:      []CapabilityGraphProvenance{prov},
		Completeness: ManagementV2Completeness{
			Status:             compStatus,
			Health:             indet.Health,
			Indeterminate:      indet.Indeterminate,
			CountsObservedOnly: indet.Indeterminate || result.Generation.Completeness.CountsObservedOnly || result.CountsObservedOnly,
			AllowTotalDisplay:  indet.AllowTotalDisplay,
			StaleSources:       stale,
			MissingSources:     missing,
			Warnings:           warnings,
			RetryAfter:         earliestRetry,
		},
		IndeterminateRender: indet,
		Pagination:          pagination,
	}
}

func collectSanitizedWarnings(result CapabilityGraphResult, knownSecrets []string) []ManagementV2Warning {
	var rawGaps []CapabilityGraphGap
	for _, g := range result.Generation.Completeness.Gaps {
		rawGaps = appendUniqueCapabilityGraphGap(rawGaps, g)
	}
	for _, g := range result.Gaps {
		rawGaps = appendUniqueCapabilityGraphGap(rawGaps, g)
	}
	for _, p := range result.Parents {
		for _, g := range p.Gaps {
			rawGaps = appendUniqueCapabilityGraphGap(rawGaps, g)
		}
	}
	sortCapabilityGraphGaps(rawGaps)

	warnings := make([]ManagementV2Warning, 0, len(rawGaps))
	for _, g := range rawGaps {
		warnings = append(warnings, sanitizeGapToWarning(g, knownSecrets))
	}
	return warnings
}

func sanitizeGapToWarning(g CapabilityGraphGap, knownSecrets []string) ManagementV2Warning {
	cls := ClassifyCapabilityGraphGapCode(g.Code)
	defaultMsg := fmt.Sprintf("capability graph gap %q in scope %q", strings.TrimSpace(g.Code), nonEmptyOrDefault(g.Scope, "unknown"))
	defaultRecovery := "Inspect capability graph evidence and rerun bounded reconciliation."
	if !cls.Known {
		defaultRecovery = "Upgrade management consumer to recognize this additive capability-graph gap code; treat state as indeterminate."
	}
	return ManagementV2Warning{
		Code:            strings.TrimSpace(g.Code),
		Classification:  cls,
		Scope:           nonEmptyOrDefault(strings.TrimSpace(g.Scope), "project"),
		Repository:      strings.ToLower(strings.TrimSpace(g.Repository)),
		Issue:           g.Issue,
		SliceKey:        strings.TrimSpace(g.SliceKey),
		Source:          sanitizeRefreshMessage(g.Source, "", knownSecrets),
		Message:         sanitizeRefreshMessage(g.Message, defaultMsg, knownSecrets),
		RecoveryAction:  sanitizeRefreshMessage(g.RecoveryAction, defaultRecovery, knownSecrets),
		RetryAfter:      copyTimePtrUTC(g.RetryAfter),
		FirstObservedAt: copyTimePtrUTC(g.FirstObservedAt),
	}
}

func deriveParentDependencyBlockers(parent CapabilityGraphParentResult) []CapabilityGraphRepoIssueRef {
	refByNum := make(map[int]CapabilityGraphRepoIssueRef, len(parent.Prerequisites))
	for _, prq := range parent.Prerequisites {
		norm := prq.Normalized()
		if norm.Valid() {
			refByNum[norm.Number] = norm
		}
	}
	seen := make(map[CapabilityGraphRepoIssueRef]bool)
	addRef := func(ref CapabilityGraphRepoIssueRef) {
		norm := ref.Normalized()
		if norm.Repository == "" {
			norm.Repository = parent.Parent.Normalized().Repository
		}
		if norm.Valid() && !seen[norm] {
			seen[norm] = true
		}
	}

	for _, num := range parent.CapabilityStatus.BlockedBy {
		if num <= 0 {
			continue
		}
		if ref, ok := refByNum[num]; ok {
			addRef(ref)
		} else {
			addRef(CapabilityGraphRepoIssueRef{
				Repository: parent.Parent.Normalized().Repository,
				Number:     num,
			})
		}
	}
	for _, g := range parent.Gaps {
		if g.Scope == "prerequisite" || g.Code == CapabilityGraphGapPrerequisiteAbsent || g.Code == CapabilityGraphGapDependencyCycle {
			if g.Issue > 0 {
				repo := g.Repository
				if strings.TrimSpace(repo) == "" {
					if ref, ok := refByNum[g.Issue]; ok {
						repo = ref.Repository
					} else {
						repo = parent.Parent.Normalized().Repository
					}
				}
				addRef(CapabilityGraphRepoIssueRef{Repository: repo, Number: g.Issue})
			}
		}
	}

	if len(seen) == 0 {
		return nil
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

func buildCapabilityV2Items(result CapabilityGraphResult, indet IndeterminateRenderState, knownSecrets []string) []CapabilityV2Item {
	parents := append([]CapabilityGraphParentResult(nil), result.Parents...)
	sort.Slice(parents, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(parents[i].Parent, parents[j].Parent) < 0
	})

	items := make([]CapabilityV2Item, 0, len(parents))
	for _, p := range parents {
		normParent := p.Parent.Normalized()
		depBlockers := deriveParentDependencyBlockers(p)

		sortedGaps := append([]CapabilityGraphGap(nil), p.Gaps...)
		sortCapabilityGraphGaps(sortedGaps)
		warnings := make([]ManagementV2Warning, 0, len(sortedGaps))
		gapCodeSet := make(map[string]bool, len(sortedGaps))
		for _, g := range sortedGaps {
			w := sanitizeGapToWarning(g, knownSecrets)
			warnings = append(warnings, w)
			if w.Code != "" {
				gapCodeSet[w.Code] = true
			}
		}
		gapCodes := sortedMapKeys(gapCodeSet)

		parentCompCls := ClassifyCapabilityGraphCompleteness(p.CompletenessStatus)
		countsObservedOnly := indet.Indeterminate || !parentCompCls.Complete

		prereqs := make([]CapabilityGraphRepoIssueRef, 0, len(p.Prerequisites))
		for _, prq := range p.Prerequisites {
			prereqs = append(prereqs, prq.Normalized())
		}
		sort.Slice(prereqs, func(i, j int) bool {
			return CompareCapabilityGraphRepoIssueRef(prereqs[i], prereqs[j]) < 0
		})

		var receiptCopy *CapabilityGraphDispatchReceipt
		if p.DispatchReceipt != nil {
			cp := *p.DispatchReceipt
			receiptCopy = &cp
		}

		items = append(items, CapabilityV2Item{
			CapabilityID:          normParent.String(),
			Parent:                normParent,
			Title:                 sanitizeRefreshMessage(p.CapabilityStatus.Title, "", knownSecrets),
			State:                 strings.TrimSpace(p.CapabilityStatus.State),
			Stage:                 strings.TrimSpace(p.CapabilityStatus.Stage),
			CompletenessStatus:    nonEmptyOrDefault(strings.TrimSpace(p.CompletenessStatus), CapabilityGraphCompletenessUnavailable),
			VerificationStatus:    nonEmptyOrDefault(strings.TrimSpace(p.CapabilityStatus.VerificationStatus), "pending"),
			VerifyEligible:        p.VerifyEligible,
			ClosureDigest:         strings.TrimSpace(p.ClosureDigest),
			DeclaredRequiredCount: p.DeclaredRequiredCount,
			ProvedMergedCount:     p.ProvedMergedCount,
			CountsObservedOnly:    countsObservedOnly,
			Prerequisites:         prereqs,
			DependencyBlockers:    depBlockers,
			GapCodes:              gapCodes,
			Gaps:                  warnings,
			HoldReason:            sanitizeRefreshMessage(p.HoldReason, "", knownSecrets),
			RecoveryAction:        sanitizeRefreshMessage(p.RecoveryAction, "", knownSecrets),
			DispatchReceipt:       receiptCopy,
		})
	}
	return items
}

func filterCapabilityV2Items(items []CapabilityV2Item, query CapabilityGraphViewQuery) []CapabilityV2Item {
	repoFilter := strings.ToLower(strings.TrimSpace(query.Repository))
	verifFilter := strings.ToLower(strings.TrimSpace(query.VerificationStatus))

	out := make([]CapabilityV2Item, 0, len(items))
	for _, item := range items {
		if repoFilter != "" && item.Parent.Repository != repoFilter {
			continue
		}
		if query.ParentIssue > 0 && item.Parent.Number != query.ParentIssue {
			continue
		}
		if query.OnlyOpen && strings.EqualFold(item.State, "closed") {
			continue
		}
		if query.OnlyVerifyEligible && !item.VerifyEligible {
			continue
		}
		if verifFilter != "" && !strings.EqualFold(item.VerificationStatus, verifFilter) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func isCapabilityItemBlocked(item CapabilityV2Item) bool {
	return len(item.DependencyBlockers) > 0 || len(item.Gaps) > 0 || len(item.GapCodes) > 0 || strings.TrimSpace(item.HoldReason) != ""
}

func computeCapabilityCountSummary(result CapabilityGraphResult, items []CapabilityV2Item, indet IndeterminateRenderState) CapabilityCountSummary {
	summary := CapabilityCountSummary{
		ObservedParents:    len(items),
		CountsObservedOnly: indet.Indeterminate || result.CountsObservedOnly,
		AllowTotalDisplay:  indet.AllowTotalDisplay,
	}
	for _, item := range items {
		if !strings.EqualFold(item.State, "closed") {
			summary.OpenParents++
		}
		if item.VerifyEligible {
			summary.VerifyEligibleParents++
		}
		if strings.EqualFold(item.VerificationStatus, "verified") {
			summary.VerifiedParents++
		}
		if isCapabilityItemBlocked(item) {
			summary.BlockedParents++
		}
		summary.TotalDeclaredRequired += item.DeclaredRequiredCount
		summary.TotalProvedMerged += item.ProvedMergedCount
	}
	return summary
}

func buildBlockerV2Items(
	result CapabilityGraphResult,
	items []CapabilityV2Item,
	indet IndeterminateRenderState,
	query CapabilityGraphViewQuery,
) []BlockerV2Item {
	var blockers []BlockerV2Item

	// 1. Project/root-level coverage or indeterminate gaps (not tied to a single parent).
	allWarnings := collectSanitizedWarnings(result, query.KnownSecrets)
	repoFilter := strings.ToLower(strings.TrimSpace(query.Repository))
	for idx, w := range allWarnings {
		if w.Scope != "root" && w.Scope != "global" && w.Scope != "project" {
			continue
		}
		if repoFilter != "" && w.Repository != "" && w.Repository != repoFilter {
			continue
		}
		if query.ParentIssue > 0 {
			continue
		}
		kind := CapabilityGraphBlockerKindRootCoverageGap
		if !w.Classification.Known {
			kind = CapabilityGraphBlockerKindIndeterminateGap
		}
		cls := w.Classification
		blockers = append(blockers, BlockerV2Item{
			BlockerID:          fmt.Sprintf("root:%s:%s:%d", w.Code, nonEmptyOrDefault(w.Repository, result.Project), idx),
			Kind:               kind,
			CountsObservedOnly: true,
			VerifyEligible:     false,
			GapCode:            w.Code,
			GapClassification:  &cls,
			Source:             w.Source,
			Message:            w.Message,
			RecoveryAction:     w.RecoveryAction,
			RetryAfter:         copyTimePtrUTC(w.RetryAfter),
		})
	}

	// 2. Per-capability blockers (gaps, dependency blockers, manual/policy holds).
	for _, item := range items {
		if !isCapabilityItemBlocked(item) {
			continue
		}
		parentCopy := item.Parent
		if len(item.Gaps) > 0 {
			for idx, w := range item.Gaps {
				kind := CapabilityGraphBlockerKindCapabilityGap
				switch {
				case !w.Classification.Known:
					kind = CapabilityGraphBlockerKindIndeterminateGap
				case w.Scope == "prerequisite" || w.Code == CapabilityGraphGapPrerequisiteAbsent || w.Code == CapabilityGraphGapDependencyCycle:
					kind = CapabilityGraphBlockerKindDependency
				case strings.HasPrefix(item.HoldReason, "proof_suspended:"):
					kind = CapabilityGraphBlockerKindProofSuspended
				case strings.HasPrefix(item.HoldReason, "manual_stage_verify_"):
					kind = CapabilityGraphBlockerKindManualHold
				}
				cls := w.Classification
				blockers = append(blockers, BlockerV2Item{
					BlockerID:             fmt.Sprintf("%s:gap:%s:%d", item.CapabilityID, w.Code, idx),
					Kind:                  kind,
					CapabilityID:          item.CapabilityID,
					Parent:                &parentCopy,
					DeclaredRequiredCount: item.DeclaredRequiredCount,
					ProvedMergedCount:     item.ProvedMergedCount,
					CountsObservedOnly:    item.CountsObservedOnly || indet.Indeterminate,
					VerifyEligible:        item.VerifyEligible,
					DependencyBlockers:    append([]CapabilityGraphRepoIssueRef(nil), item.DependencyBlockers...),
					GapCode:               w.Code,
					GapClassification:     &cls,
					Source:                w.Source,
					Message:               w.Message,
					RecoveryAction:        w.RecoveryAction,
					RetryAfter:            copyTimePtrUTC(w.RetryAfter),
					HoldReason:            item.HoldReason,
				})
			}
			continue
		}

		// Capability has a dependency blocker or hold without a structured gap entry.
		kind := CapabilityGraphBlockerKindPolicyGate
		if len(item.DependencyBlockers) > 0 {
			kind = CapabilityGraphBlockerKindDependency
		} else if strings.HasPrefix(item.HoldReason, "manual_stage_verify_") {
			kind = CapabilityGraphBlockerKindManualHold
		} else if strings.HasPrefix(item.HoldReason, "proof_suspended:") {
			kind = CapabilityGraphBlockerKindProofSuspended
		}
		msg := nonEmptyOrDefault(item.HoldReason, "capability blocked by unverified prerequisites")
		rec := nonEmptyOrDefault(item.RecoveryAction, "Resolve blocking prerequisites and gates before dispatching verification.")
		blockers = append(blockers, BlockerV2Item{
			BlockerID:             fmt.Sprintf("%s:hold:%s", item.CapabilityID, kind),
			Kind:                  kind,
			CapabilityID:          item.CapabilityID,
			Parent:                &parentCopy,
			DeclaredRequiredCount: item.DeclaredRequiredCount,
			ProvedMergedCount:     item.ProvedMergedCount,
			CountsObservedOnly:    item.CountsObservedOnly || indet.Indeterminate,
			VerifyEligible:        item.VerifyEligible,
			DependencyBlockers:    append([]CapabilityGraphRepoIssueRef(nil), item.DependencyBlockers...),
			Message:               msg,
			RecoveryAction:        rec,
			HoldReason:            item.HoldReason,
		})
	}

	sort.SliceStable(blockers, func(i, j int) bool {
		if blockers[i].CapabilityID != blockers[j].CapabilityID {
			if blockers[i].CapabilityID == "" {
				return true
			}
			if blockers[j].CapabilityID == "" {
				return false
			}
			return blockers[i].CapabilityID < blockers[j].CapabilityID
		}
		return blockers[i].BlockerID < blockers[j].BlockerID
	})
	return blockers
}

type capabilityGraphCursorPayload struct {
	Version      int    `json:"v"`
	Project      string `json:"p"`
	Surface      string `json:"s"`
	GenerationID string `json:"g"`
	Offset       int    `json:"o"`
	FilterHash   string `json:"f"`
}

func computeViewFilterHash(surface string, query CapabilityGraphViewQuery) string {
	raw := fmt.Sprintf("surface=%s|repo=%s|verif=%s|parent=%d|open=%t|elig=%t",
		strings.ToLower(strings.TrimSpace(surface)),
		strings.ToLower(strings.TrimSpace(query.Repository)),
		strings.ToLower(strings.TrimSpace(query.VerificationStatus)),
		query.ParentIssue,
		query.OnlyOpen,
		query.OnlyVerifyEligible,
	)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:8])
}

func encodeCapabilityGraphCursor(project, surface, generationID, filterHash string, offset int) string {
	payload := capabilityGraphCursorPayload{
		Version:      capabilityGraphCursorVersionV1,
		Project:      strings.ToLower(strings.TrimSpace(project)),
		Surface:      strings.ToLower(strings.TrimSpace(surface)),
		GenerationID: strings.TrimSpace(generationID),
		Offset:       offset,
		FilterHash:   filterHash,
	}
	raw, _ := json.Marshal(payload)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCapabilityGraphCursor(cursor, project, surface, currentGenerationID, filterHash string) (int, error) {
	trimmed := strings.TrimSpace(cursor)
	if trimmed == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return 0, &CapabilityGraphCursorError{
			Code:    CapabilityGraphCursorErrorCodeInvalid,
			Message: "pagination cursor is malformed",
			Err:     ErrInvalidPaginationCursor,
		}
	}
	var payload capabilityGraphCursorPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return 0, &CapabilityGraphCursorError{
			Code:    CapabilityGraphCursorErrorCodeInvalid,
			Message: "pagination cursor payload is invalid JSON",
			Err:     ErrInvalidPaginationCursor,
		}
	}
	if payload.Version != capabilityGraphCursorVersionV1 || payload.Offset < 0 || strings.TrimSpace(payload.GenerationID) == "" {
		return 0, &CapabilityGraphCursorError{
			Code:    CapabilityGraphCursorErrorCodeInvalid,
			Message: "pagination cursor version, generation_id, or offset is invalid",
			Err:     ErrInvalidPaginationCursor,
		}
	}
	normProject := strings.ToLower(strings.TrimSpace(project))
	normSurface := strings.ToLower(strings.TrimSpace(surface))
	if payload.Project != normProject || payload.Surface != normSurface || payload.FilterHash != filterHash {
		return 0, &CapabilityGraphCursorError{
			Code:    CapabilityGraphCursorErrorCodeInvalid,
			Message: fmt.Sprintf("pagination cursor does not match project %q, surface %q, or active filters", project, surface),
			Err:     ErrInvalidPaginationCursor,
		}
	}
	curGen := strings.TrimSpace(currentGenerationID)
	if payload.GenerationID != curGen {
		return 0, &CapabilityGraphCursorError{
			Code:                CapabilityGraphCursorErrorCodeGenerationStale,
			Message:             fmt.Sprintf("pagination cursor references expired or mismatched generation %q (current generation is %q); restart pagination without a cursor", payload.GenerationID, curGen),
			RestartRequired:     true,
			CursorGenerationID:  payload.GenerationID,
			CurrentGenerationID: curGen,
			Err:                 ErrExpiredPaginationCursor,
		}
	}
	return payload.Offset, nil
}

func paginateSlice[T any](
	rows []T,
	project, surface, generationID, filterHash string,
	limit int,
	cursor string,
	countsObservedOnly bool,
) ([]T, *ManagementV2Pagination, error) {
	if limit <= 0 {
		limit = DefaultManagementPageLimit
	}
	if limit > MaxManagementPageLimit {
		limit = MaxManagementPageLimit
	}
	offset, err := decodeCapabilityGraphCursor(cursor, project, surface, generationID, filterHash)
	if err != nil {
		return nil, nil, err
	}
	total := len(rows)
	if offset > total {
		return nil, nil, &CapabilityGraphCursorError{
			Code:    CapabilityGraphCursorErrorCodeInvalid,
			Message: fmt.Sprintf("pagination cursor offset %d exceeds observed total %d", offset, total),
			Err:     ErrInvalidPaginationCursor,
		}
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page := make([]T, end-offset)
	copy(page, rows[offset:end])

	hasMore := end < total
	nextCursor := ""
	if hasMore {
		nextCursor = encodeCapabilityGraphCursor(project, surface, generationID, filterHash, end)
	}
	return page, &ManagementV2Pagination{
		GenerationID:       generationID,
		Limit:              limit,
		ReturnedCount:      len(page),
		ObservedTotalCount: total,
		CountsObservedOnly: countsObservedOnly,
		HasMore:            hasMore,
		NextCursor:         nextCursor,
		ClientTruncated:    hasMore,
	}, nil
}

func cloneCapabilityGraphResult(res CapabilityGraphResult) (CapabilityGraphResult, error) {
	raw, err := json.Marshal(res)
	if err != nil {
		return CapabilityGraphResult{}, fmt.Errorf("clone capability graph result: %w", err)
	}
	var out CapabilityGraphResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return CapabilityGraphResult{}, fmt.Errorf("clone capability graph result: %w", err)
	}
	return out, nil
}
