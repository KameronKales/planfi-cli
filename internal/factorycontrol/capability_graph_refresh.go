package factorycontrol

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Request kind, target role, and hold-escalation incident constants for the
// pure capability-graph/v1 bounded refresh and liveness state machine
// (ADR-0005 INV-0005-03, ADR-0004 INV-0004-02 / INV-0004-04).
const (
	CapabilityGraphRequestRootPage          = "root_page"
	CapabilityGraphRequestIssue             = "issue"
	CapabilityGraphRequestCommentPage       = "comment_page"
	CapabilityGraphRequestAssociationPage   = "association_page"
	CapabilityGraphRequestPullRequest       = "pull_request"
	CapabilityGraphRequestMembershipRecheck = "membership_recheck"

	CapabilityGraphTargetRoleParent       = "parent"
	CapabilityGraphTargetRoleChild        = "child"
	CapabilityGraphTargetRolePrerequisite = "prerequisite"

	CapabilityGraphIncidentStatusNone     = "none"
	CapabilityGraphIncidentStatusOpen     = "open"
	CapabilityGraphIncidentStatusResolved = "resolved"

	CapabilityGraphIncidentActionResolve = "resolve_incident"

	DefaultCapabilityGraphExemptBaseBackoffSeconds = 60
)

var (
	// ErrCapabilityGraphBudgetExceeded is returned when an executed refresh pass
	// reports more source requests (including conditional 304 checks and retries)
	// than CapabilityGraphPolicy.MaxRequestsPerPass permits.
	ErrCapabilityGraphBudgetExceeded = errors.New("capability graph refresh pass exceeded max_requests_per_pass")

	// ErrInvalidCapabilityGraphRefreshState is returned when a refresh state or
	// exempt hold policy violates required capability-graph/v1 invariants.
	ErrInvalidCapabilityGraphRefreshState = errors.New("invalid capability graph refresh state")
)

// CapabilityGraphExemptPolicy configures ADR-0004 INV-0004-02 / INV-0004-04
// budget-exempt hold backoff, caps, and strictly non-P0 escalation priority
// for discovery holds.
type CapabilityGraphExemptPolicy struct {
	MaxConsecutiveExemptAttempts   int    `json:"max_consecutive_exempt_attempts"`
	MaxTotalExemptAttemptsPerEpoch int    `json:"max_total_exempt_attempts_per_epoch"`
	BaseBackoffSeconds             int    `json:"base_backoff_seconds"`
	BackoffMultiplier              int    `json:"backoff_multiplier"`
	MaxBackoffSeconds              int    `json:"max_backoff_seconds"`
	BoundAction                    string `json:"bound_action"`
	IncidentPriority               string `json:"incident_priority"`
}

// DefaultCapabilityGraphExemptPolicy returns the ADR-0004-aligned default
// budget-exempt hold policy for capability-graph discovery holds.
func DefaultCapabilityGraphExemptPolicy() CapabilityGraphExemptPolicy {
	return CapabilityGraphExemptPolicy{
		MaxConsecutiveExemptAttempts:   DefaultMaxConsecutiveExemptAttempts,
		MaxTotalExemptAttemptsPerEpoch: DefaultMaxTotalExemptAttemptsPerEpoch,
		BaseBackoffSeconds:             DefaultCapabilityGraphExemptBaseBackoffSeconds,
		BackoffMultiplier:              DefaultExemptCooldownBackoffMultiplier,
		MaxBackoffSeconds:              DefaultMaxExemptCooldownSeconds,
		BoundAction:                    DefaultExemptBoundAction,
		IncidentPriority:               DefaultQuarantineIncidentPriority,
	}
}

// ValidateCapabilityGraphExemptPolicy verifies that exempt hold bounds and
// escalation incident priority obey ADR-0004 INV-0004-02 and INV-0004-04.
func ValidateCapabilityGraphExemptPolicy(p CapabilityGraphExemptPolicy) error {
	if p.MaxConsecutiveExemptAttempts < 1 {
		return fmt.Errorf("%w: max_consecutive_exempt_attempts must be >= 1, got %d",
			ErrInvalidCapabilityGraphRefreshState, p.MaxConsecutiveExemptAttempts)
	}
	if p.MaxTotalExemptAttemptsPerEpoch < p.MaxConsecutiveExemptAttempts {
		return fmt.Errorf("%w: max_total_exempt_attempts_per_epoch (%d) must be >= max_consecutive_exempt_attempts (%d)",
			ErrInvalidCapabilityGraphRefreshState, p.MaxTotalExemptAttemptsPerEpoch, p.MaxConsecutiveExemptAttempts)
	}
	if p.BaseBackoffSeconds < 1 {
		return fmt.Errorf("%w: base_backoff_seconds must be >= 1, got %d",
			ErrInvalidCapabilityGraphRefreshState, p.BaseBackoffSeconds)
	}
	if p.BackoffMultiplier < MinExemptCooldownBackoffMultiplier || p.BackoffMultiplier > MaxExemptCooldownBackoffMultiplier {
		return fmt.Errorf("%w: backoff_multiplier must be in [%d,%d], got %d",
			ErrInvalidCapabilityGraphRefreshState, MinExemptCooldownBackoffMultiplier, MaxExemptCooldownBackoffMultiplier, p.BackoffMultiplier)
	}
	if p.MaxBackoffSeconds < p.BaseBackoffSeconds {
		return fmt.Errorf("%w: max_backoff_seconds (%d) must be >= base_backoff_seconds (%d)",
			ErrInvalidCapabilityGraphRefreshState, p.MaxBackoffSeconds, p.BaseBackoffSeconds)
	}
	if !IsValidExemptBoundAction(p.BoundAction) {
		return fmt.Errorf("%w: invalid bound_action %q", ErrInvalidCapabilityGraphRefreshState, p.BoundAction)
	}
	prio := strings.TrimSpace(p.IncidentPriority)
	if prio == "" || !IsValidQuarantineIncidentPriority(prio) {
		return fmt.Errorf("%w: incident_priority %q must be a non-P0 priority (priority:p1..priority:p3)",
			ErrInvalidCapabilityGraphRefreshState, p.IncidentPriority)
	}
	return nil
}

// CapabilityGraphContinuation is one persisted pagination or direct-fetch unit
// carried fairly across bounded passes and controller restarts.
type CapabilityGraphContinuation struct {
	ID           string                       `json:"id"`
	Kind         string                       `json:"kind"`
	Repository   string                       `json:"repository"`
	Page         int                          `json:"page,omitempty"`
	Issue        int                          `json:"issue,omitempty"`
	PR           int                          `json:"pr,omitempty"`
	Role         string                       `json:"role,omitempty"`
	ParentRef    *CapabilityGraphRepoIssueRef `json:"parent_ref,omitempty"`
	SliceKey     string                       `json:"slice_key,omitempty"`
	IfNoneMatch  string                       `json:"if_none_match,omitempty"`
	Source       string                       `json:"source"`
	RetryAfter   *time.Time                   `json:"retry_after,omitempty"`
	AttemptCount int                          `json:"attempt_count,omitempty"`
	RootCycleID  int64                        `json:"root_cycle_id,omitempty"`
	EnqueueOrder int64                        `json:"enqueue_order"`
}

// CapabilityGraphSourceRequest is one bounded source request emitted by
// PlanCapabilityGraphRefresh. Every emitted request (including conditional
// ETag checks and retries) counts 1 toward MaxRequestsPerPass.
type CapabilityGraphSourceRequest struct {
	ContinuationID string                       `json:"continuation_id"`
	Kind           string                       `json:"kind"`
	Repository     string                       `json:"repository"`
	Page           int                          `json:"page,omitempty"`
	Issue          int                          `json:"issue,omitempty"`
	PR             int                          `json:"pr,omitempty"`
	Role           string                       `json:"role,omitempty"`
	ParentRef      *CapabilityGraphRepoIssueRef `json:"parent_ref,omitempty"`
	SliceKey       string                       `json:"slice_key,omitempty"`
	IfNoneMatch    string                       `json:"if_none_match,omitempty"`
	IsConditional  bool                         `json:"is_conditional,omitempty"`
	IsRetry        bool                         `json:"is_retry,omitempty"`
	Source         string                       `json:"source"`
	RootCycleID    int64                        `json:"root_cycle_id,omitempty"`
}

// CapabilityGraphRefreshPlan is the pure output of PlanCapabilityGraphRefresh.
type CapabilityGraphRefreshPlan struct {
	Project                string                         `json:"project"`
	PlannedAt              time.Time                      `json:"planned_at"`
	Requests               []CapabilityGraphSourceRequest `json:"requests"`
	MaxRequestsPerPass     int                            `json:"max_requests_per_pass"`
	NextFairQueueCursor    int                            `json:"next_fair_queue_cursor"`
	FullReconcileTriggered bool                           `json:"full_reconcile_triggered,omitempty"`
	RootCycleID            int64                          `json:"root_cycle_id"`
	Coalesced              bool                           `json:"coalesced,omitempty"`
	CoalesceReason         string                         `json:"coalesce_reason,omitempty"`
	DeferredCount          int                            `json:"deferred_count,omitempty"`
	RateLimitedCount       int                            `json:"rate_limited_count,omitempty"`
	EarliestRetryAfter     *time.Time                     `json:"earliest_retry_after,omitempty"`
	HoldCeilingExceeded    bool                           `json:"hold_ceiling_exceeded,omitempty"`
	PlannedContinuations   []CapabilityGraphContinuation  `json:"planned_continuations,omitempty"`
}

// CapabilityGraphSourceResponse carries the outcome of executing one
// CapabilityGraphSourceRequest against GitHub or a test fake.
type CapabilityGraphSourceResponse struct {
	Request     CapabilityGraphSourceRequest     `json:"request"`
	StatusCode  int                              `json:"status_code,omitempty"`
	NotModified bool                             `json:"not_modified,omitempty"`
	RateLimited bool                             `json:"rate_limited,omitempty"`
	NotFound    bool                             `json:"not_found,omitempty"`
	RetryAfter  *time.Time                       `json:"retry_after,omitempty"`
	ETag        string                           `json:"etag,omitempty"`
	Error       string                           `json:"error,omitempty"`
	ObservedAt  *time.Time                       `json:"observed_at,omitempty"`
	HasNextPage bool                             `json:"has_next_page,omitempty"`
	NextPage    int                              `json:"next_page,omitempty"`
	PageMoved   bool                             `json:"page_moved,omitempty"`
	RootIssues  []CapabilityGraphRepoIssueRef    `json:"root_issues,omitempty"`
	Issue       *CapabilityGraphIssueObservation `json:"issue,omitempty"`
	Comments    []Comment                        `json:"comments,omitempty"`
	Edges       []CapabilityGraphEdge            `json:"edges,omitempty"`
	PullRequest *CapabilityGraphPRObservation    `json:"pull_request,omitempty"`

	// Optional discovery hints returned from an issue/root observation to enqueue
	// bounded follow-up pagination or direct lookups.
	NeedsCommentPages     bool                          `json:"needs_comment_pages,omitempty"`
	NeedsAssociationPages bool                          `json:"needs_association_pages,omitempty"`
	DeclaredChildren      []CapabilityGraphChildTarget  `json:"declared_children,omitempty"`
	DeclaredPrerequisites []CapabilityGraphRepoIssueRef `json:"declared_prerequisites,omitempty"`
	CandidatePRs          []CapabilityGraphRepoIssueRef `json:"candidate_prs,omitempty"`
	StillOpenParent       *bool                         `json:"still_open_parent,omitempty"`
}

// CapabilityGraphChildTarget identifies a child slice issue to expand directly.
type CapabilityGraphChildTarget struct {
	Ref      CapabilityGraphRepoIssueRef `json:"ref"`
	SliceKey string                      `json:"slice_key,omitempty"`
}

// CapabilityGraphGlobalGates reports whether each project-wide scheduling gate
// has been independently proved for global vs per-parent isolation.
type CapabilityGraphGlobalGates struct {
	ProjectControlProved bool `json:"project_control_proved"`
	P0CoverageProved     bool `json:"p0_coverage_proved"`
	ActiveJobsProved     bool `json:"active_jobs_proved"`
	CapacityProved       bool `json:"capacity_proved"`
	HasActiveP0          bool `json:"has_active_p0,omitempty"`
}

// CapabilityGraphGateDecision records global vs per-parent hold isolation.
// GlobalHold holds all capability parents. For incomplete_root_enumeration,
// independent non-capability work can still proceed if all global gates are
// proved and no P0 is active. ReleasedParents applies only to capabilities.
type CapabilityGraphGateDecision struct {
	GlobalGatesProved      bool                          `json:"global_gates_proved"`
	RootCanProveP0Absence  bool                          `json:"root_can_prove_p0_absence"`
	GlobalHold             bool                          `json:"global_hold"`
	GlobalHoldReason       string                        `json:"global_hold_reason,omitempty"`
	LowerPriorityWorkHeld  bool                          `json:"lower_priority_work_held"`
	UnaffectedWorkReleased bool                          `json:"unaffected_work_released"`
	HeldParents            []CapabilityGraphRepoIssueRef `json:"held_parents,omitempty"`
	ReleasedParents        []CapabilityGraphRepoIssueRef `json:"released_parents,omitempty"`
	HeldReasonsByParent    map[string]string             `json:"held_reasons_by_parent,omitempty"`
}

// CapabilityGraphEscalationIncident represents the single deduplicated non-P0
// escalation incident emitted at MaxHoldSeconds and resolved only on fresh
// proved recovery (ADR-0004 INV-0004-04, ADR-0005 INV-0005-03).
type CapabilityGraphEscalationIncident struct {
	DedupeKey           string     `json:"dedupe_key"`
	Scope               string     `json:"scope"`
	ScopeKey            string     `json:"scope_key"`
	Project             string     `json:"project"`
	Repository          string     `json:"repository,omitempty"`
	Issue               int        `json:"issue,omitempty"`
	Priority            string     `json:"priority"`
	Status              string     `json:"status"`
	BlockerStatus       string     `json:"blocker_status"`
	Action              string     `json:"action"`
	Epoch               int        `json:"epoch"`
	FirstGapAt          time.Time  `json:"first_gap_at"`
	OpenedAt            *time.Time `json:"opened_at,omitempty"`
	ResolvedAt          *time.Time `json:"resolved_at,omitempty"`
	EmissionCount       int        `json:"emission_count"`
	ObservedGapCodes    []string   `json:"observed_gap_codes,omitempty"`
	HoldDurationSeconds int64      `json:"hold_duration_seconds"`
	NextRetryAfter      *time.Time `json:"next_retry_after,omitempty"`
	Summary             string     `json:"summary"`
}

// CapabilityGraphHoldLivenessState persists budget-exempt hold accounting and
// first_gap_at across restarts and changing gap codes.
type CapabilityGraphHoldLivenessState struct {
	Scope                          string                             `json:"scope"`
	ScopeKey                       string                             `json:"scope_key"`
	Repository                     string                             `json:"repository,omitempty"`
	Issue                          int                                `json:"issue,omitempty"`
	HoldEpoch                      int                                `json:"hold_epoch"`
	FirstGapAt                     *time.Time                         `json:"first_gap_at,omitempty"`
	LastGapCodes                   []string                           `json:"last_gap_codes,omitempty"`
	HoldDurationSeconds            int64                              `json:"hold_duration_seconds"`
	HoldCeilingExceeded            bool                               `json:"hold_ceiling_exceeded"`
	BudgetExempt                   bool                               `json:"budget_exempt"`
	ConsumesWorkerNoProgressBudget bool                               `json:"consumes_worker_no_progress_budget"`
	ResetsWorkerNoProgressBudget   bool                               `json:"resets_worker_no_progress_budget"`
	ConsecutiveExemptHolds         int                                `json:"consecutive_exempt_holds"`
	TotalExemptHoldsInEpoch        int                                `json:"total_exempt_holds_in_epoch"`
	ExemptBackoffSeconds           int                                `json:"exempt_backoff_seconds"`
	ExemptCapReached               bool                               `json:"exempt_cap_reached"`
	ExemptBoundAction              string                             `json:"exempt_bound_action,omitempty"`
	NextEligibleExemptAt           *time.Time                         `json:"next_eligible_exempt_at,omitempty"`
	Incident                       *CapabilityGraphEscalationIncident `json:"incident,omitempty"`
}

// CapabilityGraphCachedRootPage stores one cached open-parent enumeration page.
type CapabilityGraphCachedRootPage struct {
	Repository  string                        `json:"repository"`
	Page        int                           `json:"page"`
	NextPage    int                           `json:"next_page,omitempty"`
	HasNextPage bool                          `json:"has_next_page,omitempty"`
	ETag        string                        `json:"etag,omitempty"`
	ObservedAt  time.Time                     `json:"observed_at"`
	Issues      []CapabilityGraphRepoIssueRef `json:"issues,omitempty"`
}

// CapabilityGraphRootCycleState tracks paginated root enumeration state for one
// repository across passes and restarts.
type CapabilityGraphRootCycleState struct {
	Repository      string                                 `json:"repository"`
	CycleID         int64                                  `json:"cycle_id"`
	Exhausted       bool                                   `json:"exhausted"`
	OverlapDetected bool                                   `json:"overlap_detected,omitempty"`
	MovingDetected  bool                                   `json:"moving_detected,omitempty"`
	SeenPages       map[int]bool                           `json:"seen_pages,omitempty"`
	SeenParents     map[string]bool                        `json:"seen_parents,omitempty"`
	FailedPages     map[int]string                         `json:"failed_pages,omitempty"`
	CachedPages     map[int]*CapabilityGraphCachedRootPage `json:"cached_pages,omitempty"`
	LastCompletedAt *time.Time                             `json:"last_completed_at,omitempty"`
}

// CapabilityGraphCachedParent stores a retained open capability parent with its
// original observed_at timestamp preserved across partial scans.
type CapabilityGraphCachedParent struct {
	Ref                CapabilityGraphRepoIssueRef   `json:"ref"`
	ObservedAt         time.Time                     `json:"observed_at"`
	LastRootCycleSeen  int64                         `json:"last_root_cycle_seen"`
	ConfirmedOpen      bool                          `json:"confirmed_open"`
	ETag               string                        `json:"etag,omitempty"`
	KnownChildren      []CapabilityGraphRepoIssueRef `json:"known_children,omitempty"`
	KnownPrerequisites []CapabilityGraphRepoIssueRef `json:"known_prerequisites,omitempty"`
	PendingRecheck     bool                          `json:"pending_recheck,omitempty"`
}

// CapabilityGraphCachedIssue stores a cached direct issue observation together
// with merged paginated comments and associations.
type CapabilityGraphCachedIssue struct {
	Ref                      CapabilityGraphRepoIssueRef        `json:"ref"`
	Role                     string                             `json:"role"`
	ParentRef                *CapabilityGraphRepoIssueRef       `json:"parent_ref,omitempty"`
	SliceKey                 string                             `json:"slice_key,omitempty"`
	Observation              CapabilityGraphIssueObservation    `json:"observation"`
	ObservedAt               time.Time                          `json:"observed_at"`
	ETag                     string                             `json:"etag,omitempty"`
	CommentPages             map[int]CapabilityGraphCommentPage `json:"comment_pages,omitempty"`
	CommentPagesComplete     bool                               `json:"comment_pages_complete"`
	AssociationPages         map[int][]CapabilityGraphEdge      `json:"association_pages,omitempty"`
	AssociationPageObserved  map[int]time.Time                  `json:"association_page_observed,omitempty"`
	AssociationPageETags     map[int]string                     `json:"association_page_etags,omitempty"`
	AssociationPagesComplete bool                               `json:"association_pages_complete"`
}

// CapabilityGraphCachedPR stores a cached direct pull-request observation.
type CapabilityGraphCachedPR struct {
	Ref         CapabilityGraphRepoIssueRef  `json:"ref"`
	ParentRef   *CapabilityGraphRepoIssueRef `json:"parent_ref,omitempty"`
	Observation CapabilityGraphPRObservation `json:"observation"`
	ObservedAt  time.Time                    `json:"observed_at"`
	ETag        string                       `json:"etag,omitempty"`
}

// CapabilityGraphObservedParentSnapshot is one parent entry in an immutable
// published generation, preserving its original observed_at timestamp.
type CapabilityGraphObservedParentSnapshot struct {
	Ref        CapabilityGraphRepoIssueRef `json:"ref"`
	ObservedAt time.Time                   `json:"observed_at"`
	Stale      bool                        `json:"stale"`
	Gaps       []CapabilityGraphGap        `json:"gaps,omitempty"`
}

// CapabilityGraphPublishedGeneration is the immutable, atomically published
// generation read identically by scheduler and read-only management surfaces.
type CapabilityGraphPublishedGeneration struct {
	Generation              CapabilityGraphGeneration               `json:"generation"`
	SchedulerStatus         string                                  `json:"scheduler_status"`
	RootEnumerationComplete bool                                    `json:"root_enumeration_complete"`
	ObservedParentCount     int                                     `json:"observed_parent_count"`
	KnownTotalParents       *int                                    `json:"known_total_parents,omitempty"`
	CountsObservedOnly      bool                                    `json:"counts_observed_only"`
	Parents                 []CapabilityGraphObservedParentSnapshot `json:"parents"`
	GateDecision            *CapabilityGraphGateDecision            `json:"gate_decision,omitempty"`
	HoldLiveness            CapabilityGraphHoldLivenessState        `json:"hold_liveness"`
	ParentHoldLiveness      []CapabilityGraphHoldLivenessState      `json:"parent_hold_liveness,omitempty"`
}

// CapabilityGraphReadView is the zero-source-request read-only management view
// over the latest atomically published generation.
type CapabilityGraphReadView struct {
	Published            CapabilityGraphPublishedGeneration `json:"published"`
	ReadAt               time.Time                          `json:"read_at"`
	FreshnessSeconds     int64                              `json:"freshness_seconds"`
	StaleAtReadTime      bool                               `json:"stale_at_read_time"`
	SourceRequestsIssued int                                `json:"source_requests_issued"`
}

// CapabilityGraphRefreshState is the JSON-serializable persisted state for the
// pure bounded refresh and atomic generation state machine.
type CapabilityGraphRefreshState struct {
	Project              string                                       `json:"project"`
	Repositories         []string                                     `json:"repositories"`
	Policy               CapabilityGraphPolicy                        `json:"policy"`
	ExemptPolicy         *CapabilityGraphExemptPolicy                 `json:"exempt_policy,omitempty"`
	GenerationSeq        int64                                        `json:"generation_seq"`
	HasUsableObservation bool                                         `json:"has_usable_observation"`
	RootCycleID          int64                                        `json:"root_cycle_id"`
	LastFullReconcileAt  *time.Time                                   `json:"last_full_reconcile_at,omitempty"`
	ForceFullReconcile   bool                                         `json:"force_full_reconcile,omitempty"`
	InFlightPassID       string                                       `json:"in_flight_pass_id,omitempty"`
	FairQueueCursor      int                                          `json:"fair_queue_cursor"`
	NextEnqueueSeq       int64                                        `json:"next_enqueue_seq"`
	PendingContinuations []CapabilityGraphContinuation                `json:"pending_continuations,omitempty"`
	RootCycles           map[string]*CapabilityGraphRootCycleState    `json:"root_cycles,omitempty"`
	ObservedParents      map[string]*CapabilityGraphCachedParent      `json:"observed_parents,omitempty"`
	CachedIssues         map[string]*CapabilityGraphCachedIssue       `json:"cached_issues,omitempty"`
	CachedPRs            map[string]*CapabilityGraphCachedPR          `json:"cached_prs,omitempty"`
	PersistentGaps       map[string]CapabilityGraphGap                `json:"persistent_gaps,omitempty"`
	HoldState            CapabilityGraphHoldLivenessState             `json:"hold_state"`
	ParentHoldStates     map[string]*CapabilityGraphHoldLivenessState `json:"parent_hold_states,omitempty"`
	PublishedGeneration  *CapabilityGraphPublishedGeneration          `json:"published_generation,omitempty"`
	TotalSourceRequests  int64                                        `json:"total_source_requests"`
}

// CapabilityGraphPassInput supplies the executed responses and optional context
// for one bounded ApplyCapabilityGraphPass transition.
type CapabilityGraphPassInput struct {
	Now                time.Time                                                     `json:"now"`
	Plan               *CapabilityGraphRefreshPlan                                   `json:"plan,omitempty"`
	Responses          []CapabilityGraphSourceResponse                               `json:"responses,omitempty"`
	GlobalGates        *CapabilityGraphGlobalGates                                   `json:"global_gates,omitempty"`
	ParentDependencies map[CapabilityGraphRepoIssueRef][]CapabilityGraphRepoIssueRef `json:"parent_dependencies,omitempty"`
	KnownSecrets       []string                                                      `json:"known_secrets,omitempty"`
	CompleteInFlight   bool                                                          `json:"complete_in_flight,omitempty"`
}

// CapabilityGraphPassResult reports the deterministic transition outputs of
// ApplyCapabilityGraphPass.
type CapabilityGraphPassResult struct {
	Published               CapabilityGraphPublishedGeneration  `json:"published"`
	RequestsExecuted        int                                 `json:"requests_executed"`
	ConditionalNotModified  int                                 `json:"conditional_not_modified"`
	RetriesExecuted         int                                 `json:"retries_executed"`
	BudgetRemaining         int                                 `json:"budget_remaining"`
	DeduplicatedRootParents int                                 `json:"deduplicated_root_parents"`
	DeduplicatedComments    int                                 `json:"deduplicated_comments"`
	MembershipRechecksAdded int                                 `json:"membership_rechecks_added"`
	PendingContinuations    int                                 `json:"pending_continuations"`
	EmittedIncidents        []CapabilityGraphEscalationIncident `json:"emitted_incidents,omitempty"`
	ResolvedIncidents       []CapabilityGraphEscalationIncident `json:"resolved_incidents,omitempty"`
}

// NewCapabilityGraphRefreshState constructs a validated cold-start refresh
// state with an initial unavailable generation (never complete).
func NewCapabilityGraphRefreshState(project string, repositories []string, policy CapabilityGraphPolicy) (CapabilityGraphRefreshState, error) {
	normProject := strings.TrimSpace(project)
	if normProject == "" {
		return CapabilityGraphRefreshState{}, fmt.Errorf("%w: project must be non-empty", ErrInvalidCapabilityGraphRefreshState)
	}
	normRepos, err := normalizeRefreshRepositories(repositories)
	if err != nil {
		return CapabilityGraphRefreshState{}, err
	}
	if err := ValidateCapabilityGraphPolicyForProject(policy, normRepos); err != nil {
		return CapabilityGraphRefreshState{}, err
	}
	ep := DefaultCapabilityGraphExemptPolicy()
	if err := ValidateCapabilityGraphExemptPolicy(ep); err != nil {
		return CapabilityGraphRefreshState{}, err
	}

	state := CapabilityGraphRefreshState{
		Project:          normProject,
		Repositories:     normRepos,
		Policy:           policy,
		ExemptPolicy:     &ep,
		RootCycles:       make(map[string]*CapabilityGraphRootCycleState, len(normRepos)),
		ObservedParents:  make(map[string]*CapabilityGraphCachedParent),
		CachedIssues:     make(map[string]*CapabilityGraphCachedIssue),
		CachedPRs:        make(map[string]*CapabilityGraphCachedPR),
		PersistentGaps:   make(map[string]CapabilityGraphGap),
		ParentHoldStates: make(map[string]*CapabilityGraphHoldLivenessState),
		HoldState: newEmptyHoldLivenessState(
			"project",
			projectHoldScopeKey(normProject),
			"",
			0,
			ep.BoundAction,
		),
	}
	for _, r := range normRepos {
		state.RootCycles[r] = &CapabilityGraphRootCycleState{
			Repository:  r,
			SeenPages:   make(map[int]bool),
			SeenParents: make(map[string]bool),
			FailedPages: make(map[int]string),
			CachedPages: make(map[int]*CapabilityGraphCachedRootPage),
		}
	}
	return state, nil
}

// ReadCapabilityGraphGeneration returns a read-only view of the latest
// atomically published generation with strictly zero source requests issued.
// On cold start (before any usable observation), it always exposes
// completeness=unavailable (never complete).
func ReadCapabilityGraphGeneration(state CapabilityGraphRefreshState, now time.Time) CapabilityGraphReadView {
	evalNow := now.UTC()
	var pub CapabilityGraphPublishedGeneration
	if state.PublishedGeneration != nil {
		pub = clonePublishedGeneration(*state.PublishedGeneration)
	} else {
		pub = buildColdStartUnavailableGeneration(state, evalNow)
	}

	var freshness int64
	staleAtRead := false
	if !pub.Generation.ObservedAt.IsZero() && !evalNow.IsZero() {
		diff := evalNow.Sub(pub.Generation.ObservedAt)
		if diff > 0 {
			freshness = int64(diff.Seconds())
		}
		if state.Policy.FreshnessTTLSeconds > 0 && diff > time.Duration(state.Policy.FreshnessTTLSeconds)*time.Second {
			staleAtRead = true
		}
	}
	pub.Generation.Provenance.FreshnessSeconds = freshness

	return CapabilityGraphReadView{
		Published:            pub,
		ReadAt:               evalNow,
		FreshnessSeconds:     freshness,
		StaleAtReadTime:      staleAtRead,
		SourceRequestsIssued: 0,
	}
}

// PlanCapabilityGraphRefresh computes the next bounded pass of source requests
// without mutating state. It enforces MaxRequestsPerPass (counting conditional
// ETag checks and retries), honors server Retry-After timestamps, schedules
// persisted continuations fairly across repositories and parents, coalesces
// fresh or in-flight refreshes to zero requests, enforces MaxCommentPages and
// MaxAssociationPages limits, and triggers periodic full-root reconciliation
// at FullReconcileIntervalSeconds.
func PlanCapabilityGraphRefresh(state CapabilityGraphRefreshState, now time.Time) (CapabilityGraphRefreshPlan, error) {
	if err := validateRefreshState(state); err != nil {
		return CapabilityGraphRefreshPlan{}, err
	}
	evalNow := now.UTC()
	working := cloneRefreshState(state)

	plan := CapabilityGraphRefreshPlan{
		Project:             working.Project,
		PlannedAt:           evalNow,
		Requests:            []CapabilityGraphSourceRequest{},
		MaxRequestsPerPass:  working.Policy.MaxRequestsPerPass,
		NextFairQueueCursor: working.FairQueueCursor,
		RootCycleID:         working.RootCycleID,
		HoldCeilingExceeded: isHoldCeilingExceededAt(working, evalNow),
	}

	// Coalesce concurrent refresh requests when a pass is already in flight.
	if strings.TrimSpace(working.InFlightPassID) != "" {
		plan.Coalesced = true
		plan.CoalesceReason = "inflight_pass_coalesced"
		plan.DeferredCount = len(working.PendingContinuations)
		return plan, nil
	}

	// 1. Determine whether a full-root reconciliation cycle must start.
	fullReconcileInterval := time.Duration(working.Policy.FullReconcileIntervalSeconds) * time.Second
	freshnessTTL := time.Duration(working.Policy.FreshnessTTLSeconds) * time.Second

	needFullReconcile := shouldStartFullRootReconcile(&working, evalNow, fullReconcileInterval)

	// Don't start a duplicate root cycle while the current root cycle still has
	// pending root_page or membership_recheck work.
	if needFullReconcile && !hasActiveRootCycleWork(&working) {
		working.RootCycleID++
		plan.FullReconcileTriggered = true
		plan.RootCycleID = working.RootCycleID
		for _, repo := range working.Repositories {
			etag := ""
			if rc := working.RootCycles[repo]; rc != nil {
				if cp := rc.CachedPages[1]; cp != nil {
					etag = cp.ETag
				}
			}
			cont := CapabilityGraphContinuation{
				ID:          rootPageContinuationID(repo, 1),
				Kind:        CapabilityGraphRequestRootPage,
				Repository:  repo,
				Page:        1,
				IfNoneMatch: etag,
				Source:      rootPageSource(1),
				RootCycleID: working.RootCycleID,
			}
			enqueueContinuation(&working, cont)
		}
	}

	// 2. Enqueue conditional refreshes for any cached observations expired past
	//    FreshnessTTLSeconds (unless already pending or covered by an active root cycle).
	enqueueStaleRefreshes(&working, evalNow, freshnessTTL, plan.FullReconcileTriggered)

	// 3. Enforce MaxCommentPages / MaxAssociationPages: never schedule out-of-bounds pages.
	filtered := make([]CapabilityGraphContinuation, 0, len(working.PendingContinuations))
	for _, c := range working.PendingContinuations {
		if c.Kind == CapabilityGraphRequestCommentPage && c.Page > working.Policy.MaxCommentPages {
			continue
		}
		if c.Kind == CapabilityGraphRequestAssociationPage && c.Page > working.Policy.MaxAssociationPages {
			continue
		}
		filtered = append(filtered, c)
	}
	working.PendingContinuations = filtered

	// 4. Coalesce to zero source requests when complete, fresh, and nothing pending.
	if len(working.PendingContinuations) == 0 &&
		working.PublishedGeneration != nil &&
		working.PublishedGeneration.Generation.Completeness.Status == CapabilityGraphCompletenessComplete &&
		!hasAnyStaleObservation(&working, evalNow, freshnessTTL) {
		plan.Coalesced = true
		plan.CoalesceReason = "fresh_generation_coalesced"
		return plan, nil
	}

	if len(working.PendingContinuations) == 0 {
		plan.Coalesced = true
		plan.CoalesceReason = "no_pending_work"
		return plan, nil
	}

	// 5. Fair round-robin selection across persisted fairness buckets, honoring
	//    Retry-After and capping strictly at MaxRequestsPerPass.
	buckets, bucketKeys := groupContinuationsIntoFairBuckets(working.PendingContinuations)
	selectedIDs := make(map[string]bool)
	var earliestRetry *time.Time
	rateLimited := 0

	// Pre-scan rate-limited items to compute EarliestRetryAfter accurately.
	for _, c := range working.PendingContinuations {
		if c.RetryAfter != nil && evalNow.Before(c.RetryAfter.UTC()) {
			rateLimited++
			ra := c.RetryAfter.UTC()
			if earliestRetry == nil || ra.Before(*earliestRetry) {
				cp := ra
				earliestRetry = &cp
			}
		}
	}

	numBuckets := len(bucketKeys)
	cursor := 0
	if numBuckets > 0 {
		cursor = working.FairQueueCursor % numBuckets
		if cursor < 0 {
			cursor = 0
		}
	}

	// Track per-bucket next index during round-robin selection.
	bucketIdx := make(map[string]int, numBuckets)
	budget := working.Policy.MaxRequestsPerPass
	for len(plan.Requests) < budget && numBuckets > 0 {
		pickedInRound := false
		startCursor := cursor
		for step := 0; step < numBuckets && len(plan.Requests) < budget; step++ {
			bPos := (startCursor + step) % numBuckets
			bKey := bucketKeys[bPos]
			items := buckets[bKey]
			idx := bucketIdx[bKey]

			// Advance past rate-limited continuations in this bucket.
			for idx < len(items) && items[idx].RetryAfter != nil && evalNow.Before(items[idx].RetryAfter.UTC()) {
				idx++
			}
			bucketIdx[bKey] = idx
			if idx >= len(items) {
				continue
			}

			c := items[idx]
			bucketIdx[bKey] = idx + 1
			selectedIDs[c.ID] = true
			plan.Requests = append(plan.Requests, continuationToSourceRequest(c))
			cursor = (bPos + 1) % numBuckets
			pickedInRound = true
		}
		if !pickedInRound {
			break
		}
	}

	plan.NextFairQueueCursor = cursor
	plan.RateLimitedCount = rateLimited
	plan.EarliestRetryAfter = earliestRetry
	plan.DeferredCount = len(working.PendingContinuations) - len(plan.Requests)
	if len(working.PendingContinuations) > 0 {
		plan.PlannedContinuations = append([]CapabilityGraphContinuation(nil), working.PendingContinuations...)
	}

	return plan, nil
}

// ApplyCapabilityGraphPass applies the results of one bounded refresh pass (or
// a clock-advance / liveness-check tick with zero responses), updating cached
// observations with original observed_at preservation, deduplicating pages,
// enqueuing moving-page membership rechecks, evaluating global vs per-parent
// gate isolation, updating ADR-0004 budget-exempt hold liveness and
// deduplicated non-P0 escalation incidents, and atomically publishing the new
// immutable generation.
func ApplyCapabilityGraphPass(
	state CapabilityGraphRefreshState,
	pass CapabilityGraphPassInput,
) (CapabilityGraphRefreshState, CapabilityGraphPassResult, error) {
	if err := validateRefreshState(state); err != nil {
		return CapabilityGraphRefreshState{}, CapabilityGraphPassResult{}, err
	}

	next := cloneRefreshState(state)
	evalNow := pass.Now.UTC()
	if evalNow.IsZero() {
		return CapabilityGraphRefreshState{}, CapabilityGraphPassResult{}, fmt.Errorf("%w: pass.Now must be non-zero", ErrInvalidCapabilityGraphRefreshState)
	}

	// Enforce MaxRequestsPerPass strictly, counting every source request
	// including conditional 304 checks and retries.
	if len(pass.Responses) > next.Policy.MaxRequestsPerPass {
		return CapabilityGraphRefreshState{}, CapabilityGraphPassResult{}, fmt.Errorf(
			"%w: executed %d requests, policy max_requests_per_pass is %d",
			ErrCapabilityGraphBudgetExceeded, len(pass.Responses), next.Policy.MaxRequestsPerPass,
		)
	}

	if pass.CompleteInFlight {
		next.InFlightPassID = ""
	}

	// Adopt planned continuations & full-reconcile cycle trigger when supplied.
	if pass.Plan != nil {
		if pass.Plan.FullReconcileTriggered && pass.Plan.RootCycleID > next.RootCycleID {
			next.RootCycleID = pass.Plan.RootCycleID
			next.ForceFullReconcile = false
			for _, repo := range next.Repositories {
				rc := ensureRootCycleState(&next, repo)
				rc.CycleID = next.RootCycleID
				rc.Exhausted = false
				rc.OverlapDetected = false
				rc.MovingDetected = false
				rc.SeenPages = make(map[int]bool)
				rc.SeenParents = make(map[string]bool)
				rc.FailedPages = make(map[int]string)
			}
		}
		for _, c := range pass.Plan.PlannedContinuations {
			enqueueContinuation(&next, c)
		}
		next.FairQueueCursor = pass.Plan.NextFairQueueCursor
	}

	result := CapabilityGraphPassResult{
		RequestsExecuted: len(pass.Responses),
		BudgetRemaining:  next.Policy.MaxRequestsPerPass - len(pass.Responses),
	}
	next.TotalSourceRequests += int64(len(pass.Responses))

	// Process each executed response deterministically.
	for _, resp := range pass.Responses {
		req := normalizeSourceRequest(resp.Request)
		if resp.NotModified || resp.StatusCode == 304 {
			result.ConditionalNotModified++
		}
		if req.IsRetry {
			result.RetriesExecuted++
		}

		obsAt := evalNow
		if resp.ObservedAt != nil && !resp.ObservedAt.IsZero() {
			obsAt = resp.ObservedAt.UTC()
		}

		switch req.Kind {
		case CapabilityGraphRequestRootPage:
			applyRootPageResponse(&next, req, resp, evalNow, obsAt, pass.KnownSecrets, &result)
		case CapabilityGraphRequestMembershipRecheck:
			applyMembershipRecheckResponse(&next, req, resp, evalNow, obsAt, pass.KnownSecrets)
		case CapabilityGraphRequestIssue:
			applyIssueResponse(&next, req, resp, evalNow, obsAt, pass.KnownSecrets)
		case CapabilityGraphRequestCommentPage:
			applyCommentPageResponse(&next, req, resp, evalNow, obsAt, pass.KnownSecrets, &result)
		case CapabilityGraphRequestAssociationPage:
			applyAssociationPageResponse(&next, req, resp, evalNow, obsAt, pass.KnownSecrets)
		case CapabilityGraphRequestPullRequest:
			applyPullRequestResponse(&next, req, resp, evalNow, obsAt, pass.KnownSecrets)
		default:
			removeContinuationByID(&next, req.ContinuationID)
		}
	}

	// Recompute root exhaustion & check whether all configured repositories
	// completed full root enumeration cleanly.
	rootComplete := recomputeRootEnumerationStatus(&next, evalNow)

	// Build scoped gaps, stale/missing sources, and completeness status.
	gaps, missingSources, staleSources, faultedScopes := collectRefreshCoverageGaps(&next, evalNow, rootComplete)

	completenessStatus := CapabilityGraphCompletenessUnavailable
	countsObservedOnly := true
	var knownTotalParents *int
	schedulerStatus := SchedulerStatusCapabilityEligibilityUnknown

	switch {
	case !next.HasUsableObservation:
		completenessStatus = CapabilityGraphCompletenessUnavailable
		countsObservedOnly = true
		knownTotalParents = nil
		schedulerStatus = SchedulerStatusCapabilityEligibilityUnknown
	case rootComplete && len(gaps) == 0 && len(next.PendingContinuations) == 0 && len(staleSources) == 0 && len(missingSources) == 0:
		completenessStatus = CapabilityGraphCompletenessComplete
		countsObservedOnly = false
		total := len(next.ObservedParents)
		knownTotalParents = &total
		if total == 0 {
			schedulerStatus = SchedulerStatusIdleNoEligibleWork
		} else {
			schedulerStatus = SchedulerStatusWorkAvailable
		}
		ts := evalNow
		next.LastFullReconcileAt = &ts
		next.ForceFullReconcile = false
	default:
		completenessStatus = CapabilityGraphCompletenessPartial
		countsObservedOnly = true
		knownTotalParents = nil
		schedulerStatus = SchedulerStatusCapabilityEligibilityUnknown
	}

	// Compute generation observed_at:
	// - On complete fresh scan: evalNow (all observations freshly proved)
	// - On partial scan: preserve oldest/relevant retained observation timestamp
	//   so stale proof is never turned into fresh proof.
	// - On cold start unavailable: evalNow (with status=unavailable).
	genObservedAt := computeGenerationObservedAt(&next, completenessStatus, evalNow)

	// Evaluate global vs per-parent gate isolation when global gates are supplied.
	var gateDecision *CapabilityGraphGateDecision
	if pass.GlobalGates != nil {
		gd := evaluateGateIsolationFromCoverage(
			&next,
			*pass.GlobalGates,
			pass.ParentDependencies,
			rootComplete,
			completenessStatus,
			gaps,
		)
		gateDecision = &gd
	}

	// Update ADR-0004-aligned budget-exempt hold liveness and deduplicated non-P0
	// escalation incidents (project/root scope + per-parent isolated scopes).
	updateHoldLivenessAndIncidents(
		&next,
		evalNow,
		completenessStatus,
		rootComplete,
		gaps,
		faultedScopes,
		gateDecision,
		&result,
	)

	// Atomically publish the immutable generation.
	next.GenerationSeq++
	genID := fmt.Sprintf("capgraph-%s-gen-%06d", sanitizeGenerationProjectSlug(next.Project), next.GenerationSeq)

	freshnessSec := int64(0)
	if !genObservedAt.IsZero() && evalNow.After(genObservedAt) {
		freshnessSec = int64(evalNow.Sub(genObservedAt).Seconds())
	}

	parentSnapshots := buildParentSnapshots(&next, evalNow, gaps)
	parentHolds := sortedParentHoldSnapshots(&next)

	published := CapabilityGraphPublishedGeneration{
		Generation: CapabilityGraphGeneration{
			GenerationID: genID,
			Project:      next.Project,
			ObservedAt:   genObservedAt,
			Completeness: CapabilityGraphCompleteness{
				Status:             completenessStatus,
				CountsObservedOnly: countsObservedOnly,
				StaleSources:       staleSources,
				MissingSources:     missingSources,
				Gaps:               gaps,
			},
			Provenance: CapabilityGraphProvenance{
				Source:           CapabilityGraphProvenanceSource,
				ArtifactRef:      genID,
				ObservedAt:       genObservedAt,
				FreshnessSeconds: freshnessSec,
			},
		},
		SchedulerStatus:         schedulerStatus,
		RootEnumerationComplete: rootComplete,
		ObservedParentCount:     len(parentSnapshots),
		KnownTotalParents:       knownTotalParents,
		CountsObservedOnly:      countsObservedOnly,
		Parents:                 parentSnapshots,
		GateDecision:            gateDecision,
		HoldLiveness:            cloneHoldLivenessState(next.HoldState),
		ParentHoldLiveness:      parentHolds,
	}

	next.PublishedGeneration = &published
	result.Published = clonePublishedGeneration(published)
	result.PendingContinuations = len(next.PendingContinuations)

	return next, result, nil
}

// EvaluateCapabilityGraphGateIsolation evaluates global vs per-parent gate
// isolation for a refresh state given independently proved global gates and a
// parent dependency graph (dependent -> prerequisites).
func EvaluateCapabilityGraphGateIsolation(
	state CapabilityGraphRefreshState,
	gates CapabilityGraphGlobalGates,
	parentDependencies map[CapabilityGraphRepoIssueRef][]CapabilityGraphRepoIssueRef,
	now time.Time,
) (CapabilityGraphGateDecision, error) {
	if err := validateRefreshState(state); err != nil {
		return CapabilityGraphGateDecision{}, err
	}
	evalNow := now.UTC()
	working := cloneRefreshState(state)
	rootComplete := recomputeRootEnumerationStatus(&working, evalNow)
	gaps, missingSources, staleSources, _ := collectRefreshCoverageGaps(&working, evalNow, rootComplete)

	status := CapabilityGraphCompletenessUnavailable
	if working.HasUsableObservation {
		if rootComplete && len(gaps) == 0 && len(working.PendingContinuations) == 0 && len(staleSources) == 0 && len(missingSources) == 0 {
			status = CapabilityGraphCompletenessComplete
		} else {
			status = CapabilityGraphCompletenessPartial
		}
	}
	return evaluateGateIsolationFromCoverage(&working, gates, parentDependencies, rootComplete, status, gaps), nil
}

// BuildCapabilityGraphInputFromRefreshState materializes a normalized
// CapabilityGraphInput from the persisted refresh state for downstream pure
// evaluation (e.g., EvaluateCapabilityGraph).
func BuildCapabilityGraphInputFromRefreshState(state CapabilityGraphRefreshState, now time.Time) CapabilityGraphInput {
	evalNow := now.UTC()
	in := CapabilityGraphInput{
		Schema:          CapabilityGraphSchemaV1,
		ContractVersion: CapabilityGraphContractVersionV1,
		Project:         state.Project,
		Repositories:    append([]string(nil), state.Repositories...),
		EvaluatedAt:     evalNow,
		LiveMode:        true,
		Policy:          state.Policy,
	}

	for _, repo := range state.Repositories {
		rc := state.RootCycles[repo]
		if rc == nil {
			continue
		}
		pageNums := make([]int, 0, len(rc.CachedPages))
		for p := range rc.CachedPages {
			pageNums = append(pageNums, p)
		}
		sort.Ints(pageNums)
		for _, p := range pageNums {
			cp := rc.CachedPages[p]
			if cp == nil {
				continue
			}
			ts := cp.ObservedAt.UTC()
			in.RootPages = append(in.RootPages, CapabilityGraphRootPage{
				Repository:  cp.Repository,
				Page:        cp.Page,
				NextPage:    cp.NextPage,
				HasNextPage: cp.HasNextPage,
				ETag:        cp.ETag,
				ObservedAt:  &ts,
				Issues:      append([]CapabilityGraphRepoIssueRef(nil), cp.Issues...),
			})
		}
	}

	issueKeys := make([]string, 0, len(state.CachedIssues))
	for k := range state.CachedIssues {
		issueKeys = append(issueKeys, k)
	}
	sort.Strings(issueKeys)
	for _, k := range issueKeys {
		ci := state.CachedIssues[k]
		if ci == nil {
			continue
		}
		obs := ci.Observation
		ts := ci.ObservedAt.UTC()
		obs.ObservedAt = &ts
		obs.ETag = ci.ETag
		if len(ci.CommentPages) > 0 {
			pNums := make([]int, 0, len(ci.CommentPages))
			for p := range ci.CommentPages {
				pNums = append(pNums, p)
			}
			sort.Ints(pNums)
			obs.CommentPages = make([]CapabilityGraphCommentPage, 0, len(pNums))
			for _, p := range pNums {
				obs.CommentPages = append(obs.CommentPages, ci.CommentPages[p])
			}
		}
		if len(ci.AssociationPages) > 0 {
			pNums := make([]int, 0, len(ci.AssociationPages))
			for p := range ci.AssociationPages {
				pNums = append(pNums, p)
			}
			sort.Ints(pNums)
			var edges []CapabilityGraphEdge
			for _, p := range pNums {
				edges = append(edges, ci.AssociationPages[p]...)
			}
			obs.Edges = deduplicateGraphEdges(edges)
			obs.AssociationPagesRead = len(pNums)
		}
		in.Issues = append(in.Issues, obs)
	}

	prKeys := make([]string, 0, len(state.CachedPRs))
	for k := range state.CachedPRs {
		prKeys = append(prKeys, k)
	}
	sort.Strings(prKeys)
	for _, k := range prKeys {
		cpr := state.CachedPRs[k]
		if cpr == nil {
			continue
		}
		obs := cpr.Observation
		ts := cpr.ObservedAt.UTC()
		obs.ObservedAt = &ts
		obs.ETag = cpr.ETag
		in.PullRequests = append(in.PullRequests, obs)
	}

	return in
}

// --- Internal response application helpers ---

func applyRootPageResponse(
	state *CapabilityGraphRefreshState,
	req CapabilityGraphSourceRequest,
	resp CapabilityGraphSourceResponse,
	evalNow time.Time,
	obsAt time.Time,
	knownSecrets []string,
	result *CapabilityGraphPassResult,
) {
	rc := ensureRootCycleState(state, req.Repository)
	if req.RootCycleID > 0 && req.RootCycleID > rc.CycleID {
		rc.CycleID = req.RootCycleID
		rc.Exhausted = false
		rc.OverlapDetected = false
		rc.MovingDetected = false
		rc.SeenPages = make(map[int]bool)
		rc.SeenParents = make(map[string]bool)
		rc.FailedPages = make(map[int]string)
	}
	if rc.CycleID == 0 {
		if state.RootCycleID == 0 {
			state.RootCycleID = 1
		}
		rc.CycleID = state.RootCycleID
	}

	src := rootPageSource(req.Page)
	gapKey := fmt.Sprintf("root:%s:page:%d", req.Repository, req.Page)

	// 429 Rate-Limited: retain continuation with Retry-After, preserve prior parents.
	if resp.RateLimited || resp.StatusCode == 429 {
		var retryAt *time.Time
		if resp.RetryAfter != nil && !resp.RetryAfter.IsZero() {
			t := resp.RetryAfter.UTC()
			retryAt = &t
		}
		updatePendingContinuationOnFailure(state, req, retryAt)
		rc.FailedPages[req.Page] = CapabilityGraphGapRateLimited
		recovery := "Wait until retry_after and resume paginated open-parent discovery without dropping retained parents."
		if retryAt != nil {
			recovery = fmt.Sprintf("Wait until %s (retry_after) and resume open-parent pagination from page %d.", retryAt.Format(time.RFC3339), req.Page)
		}
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("open-parent enumeration rate-limited on page %d", req.Page), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapRateLimited,
			Scope:           "root",
			Repository:      req.Repository,
			Source:          src,
			Message:         msg,
			RecoveryAction:  recovery,
			RetryAfter:      retryAt,
			FirstObservedAt: &evalNow,
		})
		return
	}

	// Non-429 error (5xx / network / unreadable page): retain continuation & prior parents.
	if (!resp.NotModified && resp.StatusCode >= 400) || strings.TrimSpace(resp.Error) != "" {
		updatePendingContinuationOnFailure(state, req, copyTimePtrUTC(resp.RetryAfter))
		rc.FailedPages[req.Page] = CapabilityGraphGapRootPageFailed
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("open-parent enumeration failed on page %d", req.Page), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapRootPageFailed,
			Scope:           "root",
			Repository:      req.Repository,
			Source:          src,
			Message:         msg,
			RecoveryAction:  fmt.Sprintf("Retry open-parent pagination from page %d once GitHub API availability recovers.", req.Page),
			RetryAfter:      copyTimePtrUTC(resp.RetryAfter),
			FirstObservedAt: &evalNow,
		})
		return
	}

	// Successful 200 or conditional 304 NotModified.
	removeContinuationByID(state, req.ContinuationID)
	delete(rc.FailedPages, req.Page)
	delete(state.PersistentGaps, gapKey)
	state.HasUsableObservation = true

	var pageIssues []CapabilityGraphRepoIssueRef
	hasNext := resp.HasNextPage
	nextPage := resp.NextPage
	etag := strings.TrimSpace(resp.ETag)

	if resp.NotModified || resp.StatusCode == 304 {
		if prev := rc.CachedPages[req.Page]; prev != nil {
			pageIssues = append([]CapabilityGraphRepoIssueRef(nil), prev.Issues...)
			hasNext = prev.HasNextPage
			nextPage = prev.NextPage
			if etag == "" {
				etag = prev.ETag
			}
		} else {
			// 304 without cached baseline cannot prove page contents; fail closed.
			updatePendingContinuationOnFailure(state, req, nil)
			rc.FailedPages[req.Page] = CapabilityGraphGapRootPageFailed
			setPersistentGap(state, gapKey, CapabilityGraphGap{
				Code:            CapabilityGraphGapRootPageFailed,
				Scope:           "root",
				Repository:      req.Repository,
				Source:          src,
				Message:         "received 304 not-modified without cached root page contents",
				RecoveryAction:  fmt.Sprintf("Re-fetch open-parent page %d unconditionally without If-None-Match.", req.Page),
				FirstObservedAt: &evalNow,
			})
			return
		}
	} else {
		pageIssues = normalizeUniqueIssueRefs(resp.RootIssues, req.Repository)
	}

	if resp.PageMoved {
		rc.MovingDetected = true
	}

	// Deduplicate across overlapping pages in the current root cycle.
	for _, ref := range pageIssues {
		key := ref.String()
		if rc.SeenParents[key] {
			rc.OverlapDetected = true
			result.DeduplicatedRootParents++
		}
		rc.SeenParents[key] = true

		prevParent, existed := state.ObservedParents[key]
		if !existed {
			state.ObservedParents[key] = &CapabilityGraphCachedParent{
				Ref:               ref,
				ObservedAt:        obsAt,
				LastRootCycleSeen: rc.CycleID,
				ConfirmedOpen:     true,
			}
			// Enqueue direct issue lookup for newly discovered parent if not already cached fresh.
			enqueueIssueLookupIfNeeded(state, ref, CapabilityGraphTargetRoleParent, &ref, "")
		} else {
			prevParent.LastRootCycleSeen = rc.CycleID
			prevParent.ConfirmedOpen = true
			prevParent.PendingRecheck = false
			// Only update parent root ObservedAt when this page directly observed it freshly.
			prevParent.ObservedAt = obsAt
		}
	}

	rc.SeenPages[req.Page] = true
	rc.CachedPages[req.Page] = &CapabilityGraphCachedRootPage{
		Repository:  req.Repository,
		Page:        req.Page,
		NextPage:    nextPage,
		HasNextPage: hasNext,
		ETag:        etag,
		ObservedAt:  obsAt,
		Issues:      pageIssues,
	}

	// Continue pagination or finalize cycle with moving-page membership rechecks.
	if hasNext {
		if nextPage <= req.Page {
			nextPage = req.Page + 1
		}
		nextETag := ""
		if prevNext := rc.CachedPages[nextPage]; prevNext != nil {
			nextETag = prevNext.ETag
		}
		enqueueContinuation(state, CapabilityGraphContinuation{
			ID:          rootPageContinuationID(req.Repository, nextPage),
			Kind:        CapabilityGraphRequestRootPage,
			Repository:  req.Repository,
			Page:        nextPage,
			IfNoneMatch: nextETag,
			Source:      rootPageSource(nextPage),
			RootCycleID: rc.CycleID,
		})
	} else {
		// Remove any stale cached pages beyond the exhausted final page.
		for p := range rc.CachedPages {
			if p > req.Page {
				delete(rc.CachedPages, p)
			}
		}
		rc.Exhausted = true
		ts := obsAt
		rc.LastCompletedAt = &ts

		// Recheck membership for any previously observed open parent in this repo
		// that did not appear in the paginated listing (protects against moving
		// pages skipping a parent across page boundaries!). Never delete unseen
		// parents without direct confirmation!
		if len(rc.FailedPages) == 0 {
			missingKeys := make([]string, 0)
			for pKey, parent := range state.ObservedParents {
				if parent.Ref.Repository != req.Repository {
					continue
				}
				if !rc.SeenParents[pKey] {
					missingKeys = append(missingKeys, pKey)
				}
			}
			sort.Strings(missingKeys)
			for _, pKey := range missingKeys {
				parent := state.ObservedParents[pKey]
				parent.PendingRecheck = true
				refCopy := parent.Ref
				if enqueueContinuation(state, CapabilityGraphContinuation{
					ID:          membershipRecheckContinuationID(parent.Ref),
					Kind:        CapabilityGraphRequestMembershipRecheck,
					Repository:  parent.Ref.Repository,
					Issue:       parent.Ref.Number,
					Role:        CapabilityGraphTargetRoleParent,
					ParentRef:   &refCopy,
					IfNoneMatch: parent.ETag,
					Source:      issueSource(parent.Ref),
					RootCycleID: rc.CycleID,
				}) {
					result.MembershipRechecksAdded++
				}
			}
		}
	}
}

func applyMembershipRecheckResponse(
	state *CapabilityGraphRefreshState,
	req CapabilityGraphSourceRequest,
	resp CapabilityGraphSourceResponse,
	evalNow time.Time,
	obsAt time.Time,
	knownSecrets []string,
) {
	ref := CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.Issue}.Normalized()
	pKey := ref.String()
	gapKey := fmt.Sprintf("recheck:%s", pKey)

	if resp.RateLimited || resp.StatusCode == 429 {
		retryAt := copyTimePtrUTC(resp.RetryAfter)
		updatePendingContinuationOnFailure(state, req, retryAt)
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("membership recheck rate-limited for %s", pKey), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapRateLimited,
			Scope:           "parent",
			Repository:      ref.Repository,
			Issue:           ref.Number,
			Source:          issueSource(ref),
			Message:         msg,
			RecoveryAction:  fmt.Sprintf("Wait until retry_after and recheck open-parent membership for %s.", pKey),
			RetryAfter:      retryAt,
			FirstObservedAt: &evalNow,
		})
		return
	}

	if (!resp.NotModified && resp.StatusCode >= 400 && !resp.NotFound && resp.StatusCode != 404) || strings.TrimSpace(resp.Error) != "" {
		updatePendingContinuationOnFailure(state, req, copyTimePtrUTC(resp.RetryAfter))
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("membership recheck failed for %s", pKey), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapSourceUnavailable,
			Scope:           "parent",
			Repository:      ref.Repository,
			Issue:           ref.Number,
			Source:          issueSource(ref),
			Message:         msg,
			RecoveryAction:  fmt.Sprintf("Retry direct issue lookup for %s to confirm open-parent membership.", pKey),
			RetryAfter:      copyTimePtrUTC(resp.RetryAfter),
			FirstObservedAt: &evalNow,
		})
		return
	}

	removeContinuationByID(state, req.ContinuationID)
	delete(state.PersistentGaps, gapKey)
	state.HasUsableObservation = true

	stillOpen := false
	if resp.StillOpenParent != nil {
		stillOpen = *resp.StillOpenParent
	} else if resp.NotFound || resp.StatusCode == 404 {
		stillOpen = false
	} else if resp.Issue != nil {
		stillOpen = isOpenIssueState(resp.Issue.State)
	} else if resp.NotModified || resp.StatusCode == 304 {
		if existing, ok := state.ObservedParents[pKey]; ok {
			stillOpen = existing.ConfirmedOpen
		}
	}

	if !stillOpen {
		// Confirmed closed/no longer an open capability parent: safe to remove.
		delete(state.ObservedParents, pKey)
		delete(state.ParentHoldStates, pKey)
		clearGapsForParent(state, ref)
		return
	}

	// Still open (it moved across pages during enumeration!): retain with fresh timestamp.
	parent := state.ObservedParents[pKey]
	if parent == nil {
		parent = &CapabilityGraphCachedParent{Ref: ref}
		state.ObservedParents[pKey] = parent
	}
	parent.ObservedAt = obsAt
	parent.ConfirmedOpen = true
	parent.PendingRecheck = false
	if rc := state.RootCycles[ref.Repository]; rc != nil {
		parent.LastRootCycleSeen = rc.CycleID
		rc.SeenParents[pKey] = true
	}
	if strings.TrimSpace(resp.ETag) != "" {
		parent.ETag = strings.TrimSpace(resp.ETag)
	}
	if resp.Issue != nil {
		upsertCachedIssue(state, ref, CapabilityGraphTargetRoleParent, &ref, "", *resp.Issue, obsAt, resp.ETag)
	}
}

func applyIssueResponse(
	state *CapabilityGraphRefreshState,
	req CapabilityGraphSourceRequest,
	resp CapabilityGraphSourceResponse,
	evalNow time.Time,
	obsAt time.Time,
	knownSecrets []string,
) {
	ref := CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.Issue}.Normalized()
	iKey := ref.String()
	gapKey := fmt.Sprintf("issue:%s", iKey)

	parentRef := ref
	if req.ParentRef != nil && req.ParentRef.Valid() {
		parentRef = req.ParentRef.Normalized()
	}

	if resp.RateLimited || resp.StatusCode == 429 {
		retryAt := copyTimePtrUTC(resp.RetryAfter)
		updatePendingContinuationOnFailure(state, req, retryAt)
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("issue lookup rate-limited for %s", iKey), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapRateLimited,
			Scope:           "parent",
			Repository:      parentRef.Repository,
			Issue:           parentRef.Number,
			SliceKey:        req.SliceKey,
			Source:          issueSource(ref),
			Message:         msg,
			RecoveryAction:  fmt.Sprintf("Wait until retry_after and re-fetch %s.", iKey),
			RetryAfter:      retryAt,
			FirstObservedAt: &evalNow,
		})
		return
	}

	if resp.NotFound || resp.StatusCode == 404 {
		removeContinuationByID(state, req.ContinuationID)
		code := CapabilityGraphGapSourceUnavailable
		recovery := fmt.Sprintf("Restore or verify issue %s before retrying capability evaluation.", iKey)
		switch req.Role {
		case CapabilityGraphTargetRoleChild:
			code = CapabilityGraphGapChildMissing
			recovery = fmt.Sprintf("Verify declared child issue %s exists in repository %s and re-run discovery.", iKey, ref.Repository)
		case CapabilityGraphTargetRolePrerequisite:
			code = CapabilityGraphGapPrerequisiteAbsent
			recovery = fmt.Sprintf("Verify prerequisite capability issue %s exists and re-run discovery.", iKey)
		}
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("declared %s issue %s not found", nonEmptyOrDefault(req.Role, "target"), iKey), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            code,
			Scope:           "parent",
			Repository:      parentRef.Repository,
			Issue:           parentRef.Number,
			SliceKey:        req.SliceKey,
			Source:          issueSource(ref),
			Message:         msg,
			RecoveryAction:  recovery,
			FirstObservedAt: &evalNow,
		})
		return
	}

	if (!resp.NotModified && resp.StatusCode >= 400) || strings.TrimSpace(resp.Error) != "" {
		updatePendingContinuationOnFailure(state, req, copyTimePtrUTC(resp.RetryAfter))
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("issue lookup failed for %s", iKey), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapSourceUnavailable,
			Scope:           "parent",
			Repository:      parentRef.Repository,
			Issue:           parentRef.Number,
			SliceKey:        req.SliceKey,
			Source:          issueSource(ref),
			Message:         msg,
			RecoveryAction:  fmt.Sprintf("Retry direct issue fetch for %s once source availability recovers.", iKey),
			RetryAfter:      copyTimePtrUTC(resp.RetryAfter),
			FirstObservedAt: &evalNow,
		})
		return
	}

	// Success (200 or 304 NotModified).
	removeContinuationByID(state, req.ContinuationID)
	delete(state.PersistentGaps, gapKey)
	state.HasUsableObservation = true

	if resp.NotModified || resp.StatusCode == 304 {
		existing := state.CachedIssues[iKey]
		if existing == nil {
			updatePendingContinuationOnFailure(state, req, nil)
			setPersistentGap(state, gapKey, CapabilityGraphGap{
				Code:            CapabilityGraphGapSourceUnavailable,
				Scope:           "parent",
				Repository:      parentRef.Repository,
				Issue:           parentRef.Number,
				SliceKey:        req.SliceKey,
				Source:          issueSource(ref),
				Message:         fmt.Sprintf("received 304 not-modified without cached issue baseline for %s", iKey),
				RecoveryAction:  fmt.Sprintf("Re-fetch issue %s unconditionally without If-None-Match.", iKey),
				FirstObservedAt: &evalNow,
			})
			return
		}
		existing.ObservedAt = obsAt
		if strings.TrimSpace(resp.ETag) != "" {
			existing.ETag = strings.TrimSpace(resp.ETag)
		}
		if req.Role == CapabilityGraphTargetRoleParent {
			if p := state.ObservedParents[iKey]; p != nil {
				p.ObservedAt = obsAt
				if strings.TrimSpace(resp.ETag) != "" {
					p.ETag = strings.TrimSpace(resp.ETag)
				}
			}
		}
		return
	}

	var obs CapabilityGraphIssueObservation
	if resp.Issue != nil {
		obs = *resp.Issue
	} else {
		obs = CapabilityGraphIssueObservation{
			Issue: Issue{Repository: ref.Repository, Number: ref.Number, State: "open"},
		}
	}
	if strings.TrimSpace(obs.Repository) == "" {
		obs.Repository = ref.Repository
	}
	if obs.Number <= 0 {
		obs.Number = ref.Number
	}

	upsertCachedIssue(state, ref, req.Role, &parentRef, req.SliceKey, obs, obsAt, resp.ETag)

	if req.Role == CapabilityGraphTargetRoleParent {
		p := state.ObservedParents[iKey]
		if p == nil {
			p = &CapabilityGraphCachedParent{Ref: ref, ConfirmedOpen: true}
			state.ObservedParents[iKey] = p
		}
		p.ObservedAt = obsAt
		if strings.TrimSpace(resp.ETag) != "" {
			p.ETag = strings.TrimSpace(resp.ETag)
		}
	}

	// Enqueue comment / association / child / prerequisite / PR continuations.
	if resp.NeedsCommentPages {
		enqueueContinuation(state, CapabilityGraphContinuation{
			ID:         commentPageContinuationID(ref, 1),
			Kind:       CapabilityGraphRequestCommentPage,
			Repository: ref.Repository,
			Issue:      ref.Number,
			Page:       1,
			Role:       req.Role,
			ParentRef:  &parentRef,
			SliceKey:   req.SliceKey,
			Source:     commentPageSource(ref, 1),
		})
	}
	if resp.NeedsAssociationPages {
		enqueueContinuation(state, CapabilityGraphContinuation{
			ID:         associationPageContinuationID(ref, 1),
			Kind:       CapabilityGraphRequestAssociationPage,
			Repository: ref.Repository,
			Issue:      ref.Number,
			Page:       1,
			Role:       req.Role,
			ParentRef:  &parentRef,
			SliceKey:   req.SliceKey,
			Source:     associationPageSource(ref, 1),
		})
	}
	for _, ch := range resp.DeclaredChildren {
		cRef := ch.Ref.Normalized()
		if !cRef.Valid() {
			continue
		}
		if p := state.ObservedParents[parentRef.String()]; p != nil {
			p.KnownChildren = appendUniqueIssueRef(p.KnownChildren, cRef)
		}
		enqueueIssueLookupIfNeeded(state, cRef, CapabilityGraphTargetRoleChild, &parentRef, ch.SliceKey)
	}
	for _, pre := range resp.DeclaredPrerequisites {
		preRef := pre.Normalized()
		if !preRef.Valid() {
			continue
		}
		if p := state.ObservedParents[parentRef.String()]; p != nil {
			p.KnownPrerequisites = appendUniqueIssueRef(p.KnownPrerequisites, preRef)
		}
		enqueueIssueLookupIfNeeded(state, preRef, CapabilityGraphTargetRolePrerequisite, &parentRef, "")
	}
	for _, prRef := range resp.CandidatePRs {
		normPR := prRef.Normalized()
		if !normPR.Valid() {
			continue
		}
		enqueuePRLookupIfNeeded(state, normPR, &parentRef)
	}
}

func applyCommentPageResponse(
	state *CapabilityGraphRefreshState,
	req CapabilityGraphSourceRequest,
	resp CapabilityGraphSourceResponse,
	evalNow time.Time,
	obsAt time.Time,
	knownSecrets []string,
	result *CapabilityGraphPassResult,
) {
	ref := CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.Issue}.Normalized()
	parentRef := ref
	if req.ParentRef != nil && req.ParentRef.Valid() {
		parentRef = req.ParentRef.Normalized()
	}
	src := commentPageSource(ref, req.Page)
	gapKey := fmt.Sprintf("comments:%s:page:%d", ref.String(), req.Page)

	if req.Page > state.Policy.MaxCommentPages {
		removeContinuationByID(state, req.ContinuationID)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapCommentPageUnreadable,
			Scope:           "parent",
			Repository:      parentRef.Repository,
			Issue:           parentRef.Number,
			SliceKey:        req.SliceKey,
			Source:          src,
			Message:         fmt.Sprintf("comment page %d exceeds policy max_comment_pages (%d)", req.Page, state.Policy.MaxCommentPages),
			RecoveryAction:  "Increase max_comment_pages within policy bounds or archive noisy comments before retrying.",
			FirstObservedAt: &evalNow,
		})
		return
	}

	if resp.RateLimited || resp.StatusCode == 429 {
		retryAt := copyTimePtrUTC(resp.RetryAfter)
		updatePendingContinuationOnFailure(state, req, retryAt)
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("comment page %d rate-limited for %s", req.Page, ref.String()), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapRateLimited,
			Scope:           "parent",
			Repository:      parentRef.Repository,
			Issue:           parentRef.Number,
			SliceKey:        req.SliceKey,
			Source:          src,
			Message:         msg,
			RecoveryAction:  fmt.Sprintf("Wait until retry_after and resume comment pagination for %s at page %d.", ref.String(), req.Page),
			RetryAfter:      retryAt,
			FirstObservedAt: &evalNow,
		})
		return
	}

	if (!resp.NotModified && resp.StatusCode >= 400) || strings.TrimSpace(resp.Error) != "" {
		updatePendingContinuationOnFailure(state, req, copyTimePtrUTC(resp.RetryAfter))
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("comment page %d unreadable for %s", req.Page, ref.String()), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapCommentPageUnreadable,
			Scope:           "parent",
			Repository:      parentRef.Repository,
			Issue:           parentRef.Number,
			SliceKey:        req.SliceKey,
			Source:          src,
			Message:         msg,
			RecoveryAction:  fmt.Sprintf("Re-fetch comment page %d for %s once source availability recovers.", req.Page, ref.String()),
			RetryAfter:      copyTimePtrUTC(resp.RetryAfter),
			FirstObservedAt: &evalNow,
		})
		return
	}

	removeContinuationByID(state, req.ContinuationID)
	delete(state.PersistentGaps, gapKey)
	state.HasUsableObservation = true

	ci := ensureCachedIssue(state, ref, req.Role, &parentRef, req.SliceKey, obsAt)

	hasNext := resp.HasNextPage
	nextPage := resp.NextPage
	etag := strings.TrimSpace(resp.ETag)

	if resp.NotModified || resp.StatusCode == 304 {
		if prev, ok := ci.CommentPages[req.Page]; ok {
			hasNext = prev.HasNextPage
			nextPage = prev.NextPage
			if etag == "" {
				etag = prev.ETag
			}
			ts := obsAt
			prev.ObservedAt = &ts
			prev.ETag = etag
			ci.CommentPages[req.Page] = prev
		}
	} else {
		// Deduplicate overlapping comments by Comment.ID across pages.
		seenIDs := make(map[int64]bool)
		for pNum, existingPage := range ci.CommentPages {
			if pNum == req.Page {
				continue
			}
			for _, c := range existingPage.Comments {
				if c.ID > 0 {
					seenIDs[c.ID] = true
				}
			}
		}
		deduped := make([]Comment, 0, len(resp.Comments))
		localSeen := make(map[int64]bool)
		for _, c := range resp.Comments {
			if c.ID > 0 && (seenIDs[c.ID] || localSeen[c.ID]) {
				result.DeduplicatedComments++
				continue
			}
			if c.ID > 0 {
				localSeen[c.ID] = true
			}
			deduped = append(deduped, c)
		}
		ts := obsAt
		ci.CommentPages[req.Page] = CapabilityGraphCommentPage{
			Page:        req.Page,
			NextPage:    nextPage,
			HasNextPage: hasNext,
			ETag:        etag,
			ObservedAt:  &ts,
			Comments:    deduped,
		}
	}

	if hasNext {
		if nextPage <= req.Page {
			nextPage = req.Page + 1
		}
		if nextPage > state.Policy.MaxCommentPages {
			overrunKey := fmt.Sprintf("comments:%s:overrun:%d", ref.String(), nextPage)
			setPersistentGap(state, overrunKey, CapabilityGraphGap{
				Code:            CapabilityGraphGapCommentPageUnreadable,
				Scope:           "parent",
				Repository:      parentRef.Repository,
				Issue:           parentRef.Number,
				SliceKey:        req.SliceKey,
				Source:          commentPageSource(ref, nextPage),
				Message:         fmt.Sprintf("comment pagination exceeded max_comment_pages (%d) at page %d", state.Policy.MaxCommentPages, nextPage),
				RecoveryAction:  "Increase max_comment_pages within policy bounds before retrying capability verification.",
				FirstObservedAt: &evalNow,
			})
			ci.CommentPagesComplete = false
			return
		}
		nextETag := ""
		if prevNext, ok := ci.CommentPages[nextPage]; ok {
			nextETag = prevNext.ETag
		}
		enqueueContinuation(state, CapabilityGraphContinuation{
			ID:          commentPageContinuationID(ref, nextPage),
			Kind:        CapabilityGraphRequestCommentPage,
			Repository:  ref.Repository,
			Issue:       ref.Number,
			Page:        nextPage,
			Role:        req.Role,
			ParentRef:   &parentRef,
			SliceKey:    req.SliceKey,
			IfNoneMatch: nextETag,
			Source:      commentPageSource(ref, nextPage),
		})
	} else {
		ci.CommentPagesComplete = true
		clearCommentOverrunGaps(state, ref)
	}
}

func applyAssociationPageResponse(
	state *CapabilityGraphRefreshState,
	req CapabilityGraphSourceRequest,
	resp CapabilityGraphSourceResponse,
	evalNow time.Time,
	obsAt time.Time,
	knownSecrets []string,
) {
	ref := CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.Issue}.Normalized()
	parentRef := ref
	if req.ParentRef != nil && req.ParentRef.Valid() {
		parentRef = req.ParentRef.Normalized()
	}
	src := associationPageSource(ref, req.Page)
	gapKey := fmt.Sprintf("assoc:%s:page:%d", ref.String(), req.Page)

	if req.Page > state.Policy.MaxAssociationPages {
		removeContinuationByID(state, req.ContinuationID)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapSourceUnavailable,
			Scope:           "parent",
			Repository:      parentRef.Repository,
			Issue:           parentRef.Number,
			SliceKey:        req.SliceKey,
			Source:          src,
			Message:         fmt.Sprintf("association page %d exceeds policy max_association_pages (%d)", req.Page, state.Policy.MaxAssociationPages),
			RecoveryAction:  "Increase max_association_pages within policy bounds before retrying capability evaluation.",
			FirstObservedAt: &evalNow,
		})
		return
	}

	if resp.RateLimited || resp.StatusCode == 429 {
		retryAt := copyTimePtrUTC(resp.RetryAfter)
		updatePendingContinuationOnFailure(state, req, retryAt)
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("association page %d rate-limited for %s", req.Page, ref.String()), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapRateLimited,
			Scope:           "parent",
			Repository:      parentRef.Repository,
			Issue:           parentRef.Number,
			SliceKey:        req.SliceKey,
			Source:          src,
			Message:         msg,
			RecoveryAction:  fmt.Sprintf("Wait until retry_after and resume association pagination for %s at page %d.", ref.String(), req.Page),
			RetryAfter:      retryAt,
			FirstObservedAt: &evalNow,
		})
		return
	}

	if (!resp.NotModified && resp.StatusCode >= 400) || strings.TrimSpace(resp.Error) != "" {
		updatePendingContinuationOnFailure(state, req, copyTimePtrUTC(resp.RetryAfter))
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("association page %d failed for %s", req.Page, ref.String()), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapSourceUnavailable,
			Scope:           "parent",
			Repository:      parentRef.Repository,
			Issue:           parentRef.Number,
			SliceKey:        req.SliceKey,
			Source:          src,
			Message:         msg,
			RecoveryAction:  fmt.Sprintf("Re-fetch association page %d for %s once source availability recovers.", req.Page, ref.String()),
			RetryAfter:      copyTimePtrUTC(resp.RetryAfter),
			FirstObservedAt: &evalNow,
		})
		return
	}

	removeContinuationByID(state, req.ContinuationID)
	delete(state.PersistentGaps, gapKey)
	state.HasUsableObservation = true

	ci := ensureCachedIssue(state, ref, req.Role, &parentRef, req.SliceKey, obsAt)
	if ci.AssociationPages == nil {
		ci.AssociationPages = make(map[int][]CapabilityGraphEdge)
	}
	if ci.AssociationPageObserved == nil {
		ci.AssociationPageObserved = make(map[int]time.Time)
	}
	if ci.AssociationPageETags == nil {
		ci.AssociationPageETags = make(map[int]string)
	}

	if !resp.NotModified && resp.StatusCode != 304 {
		ci.AssociationPages[req.Page] = deduplicateGraphEdges(resp.Edges)
	}
	ci.AssociationPageObserved[req.Page] = obsAt
	if strings.TrimSpace(resp.ETag) != "" {
		ci.AssociationPageETags[req.Page] = strings.TrimSpace(resp.ETag)
	}

	// Enqueue direct PR lookups for candidate PRs discovered on this page.
	for _, prRef := range resp.CandidatePRs {
		normPR := prRef.Normalized()
		if normPR.Valid() {
			enqueuePRLookupIfNeeded(state, normPR, &parentRef)
		}
	}

	if resp.HasNextPage {
		nextPage := resp.NextPage
		if nextPage <= req.Page {
			nextPage = req.Page + 1
		}
		if nextPage > state.Policy.MaxAssociationPages {
			overrunKey := fmt.Sprintf("assoc:%s:overrun:%d", ref.String(), nextPage)
			setPersistentGap(state, overrunKey, CapabilityGraphGap{
				Code:            CapabilityGraphGapSourceUnavailable,
				Scope:           "parent",
				Repository:      parentRef.Repository,
				Issue:           parentRef.Number,
				SliceKey:        req.SliceKey,
				Source:          associationPageSource(ref, nextPage),
				Message:         fmt.Sprintf("association pagination exceeded max_association_pages (%d) at page %d", state.Policy.MaxAssociationPages, nextPage),
				RecoveryAction:  "Increase max_association_pages within policy bounds before retrying capability verification.",
				FirstObservedAt: &evalNow,
			})
			ci.AssociationPagesComplete = false
			return
		}
		enqueueContinuation(state, CapabilityGraphContinuation{
			ID:          associationPageContinuationID(ref, nextPage),
			Kind:        CapabilityGraphRequestAssociationPage,
			Repository:  ref.Repository,
			Issue:       ref.Number,
			Page:        nextPage,
			Role:        req.Role,
			ParentRef:   &parentRef,
			SliceKey:    req.SliceKey,
			IfNoneMatch: ci.AssociationPageETags[nextPage],
			Source:      associationPageSource(ref, nextPage),
		})
	} else {
		ci.AssociationPagesComplete = true
		clearAssociationOverrunGaps(state, ref)
	}
}

func applyPullRequestResponse(
	state *CapabilityGraphRefreshState,
	req CapabilityGraphSourceRequest,
	resp CapabilityGraphSourceResponse,
	evalNow time.Time,
	obsAt time.Time,
	knownSecrets []string,
) {
	ref := CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.PR}.Normalized()
	parentRef := ref
	if req.ParentRef != nil && req.ParentRef.Valid() {
		parentRef = req.ParentRef.Normalized()
	}
	pKey := ref.String()
	gapKey := fmt.Sprintf("pr:%s", pKey)

	if resp.RateLimited || resp.StatusCode == 429 {
		retryAt := copyTimePtrUTC(resp.RetryAfter)
		updatePendingContinuationOnFailure(state, req, retryAt)
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("pull request lookup rate-limited for %s", pKey), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapRateLimited,
			Scope:           "parent",
			Repository:      parentRef.Repository,
			Issue:           parentRef.Number,
			SliceKey:        req.SliceKey,
			Source:          pullRequestSource(ref),
			Message:         msg,
			RecoveryAction:  fmt.Sprintf("Wait until retry_after and re-fetch PR %s.", pKey),
			RetryAfter:      retryAt,
			FirstObservedAt: &evalNow,
		})
		return
	}

	if (!resp.NotModified && resp.StatusCode >= 400) || resp.NotFound || strings.TrimSpace(resp.Error) != "" {
		if resp.NotFound || resp.StatusCode == 404 {
			removeContinuationByID(state, req.ContinuationID)
		} else {
			updatePendingContinuationOnFailure(state, req, copyTimePtrUTC(resp.RetryAfter))
		}
		msg := sanitizeRefreshMessage(resp.Error, fmt.Sprintf("pull request lookup failed for %s", pKey), knownSecrets)
		setPersistentGap(state, gapKey, CapabilityGraphGap{
			Code:            CapabilityGraphGapSourceUnavailable,
			Scope:           "parent",
			Repository:      parentRef.Repository,
			Issue:           parentRef.Number,
			SliceKey:        req.SliceKey,
			Source:          pullRequestSource(ref),
			Message:         msg,
			RecoveryAction:  fmt.Sprintf("Retry direct PR lookup for %s once source availability recovers.", pKey),
			RetryAfter:      copyTimePtrUTC(resp.RetryAfter),
			FirstObservedAt: &evalNow,
		})
		return
	}

	removeContinuationByID(state, req.ContinuationID)
	delete(state.PersistentGaps, gapKey)
	state.HasUsableObservation = true

	if resp.NotModified || resp.StatusCode == 304 {
		existing := state.CachedPRs[pKey]
		if existing == nil {
			updatePendingContinuationOnFailure(state, req, nil)
			setPersistentGap(state, gapKey, CapabilityGraphGap{
				Code:            CapabilityGraphGapSourceUnavailable,
				Scope:           "parent",
				Repository:      parentRef.Repository,
				Issue:           parentRef.Number,
				SliceKey:        req.SliceKey,
				Source:          pullRequestSource(ref),
				Message:         fmt.Sprintf("received 304 not-modified without cached PR baseline for %s", pKey),
				RecoveryAction:  fmt.Sprintf("Re-fetch PR %s unconditionally without If-None-Match.", pKey),
				FirstObservedAt: &evalNow,
			})
			return
		}
		existing.ObservedAt = obsAt
		if strings.TrimSpace(resp.ETag) != "" {
			existing.ETag = strings.TrimSpace(resp.ETag)
		}
		return
	}

	var obs CapabilityGraphPRObservation
	if resp.PullRequest != nil {
		obs = *resp.PullRequest
	} else {
		obs = CapabilityGraphPRObservation{
			PullRequest: PullRequest{Repository: ref.Repository, Number: ref.Number},
		}
	}
	if strings.TrimSpace(obs.Repository) == "" {
		obs.Repository = ref.Repository
	}
	if obs.Number <= 0 {
		obs.Number = ref.Number
	}
	pCopy := parentRef
	state.CachedPRs[pKey] = &CapabilityGraphCachedPR{
		Ref:         ref,
		ParentRef:   &pCopy,
		Observation: obs,
		ObservedAt:  obsAt,
		ETag:        strings.TrimSpace(resp.ETag),
	}
}

// --- Coverage, staleness, gate isolation, and hold liveness helpers ---

func recomputeRootEnumerationStatus(state *CapabilityGraphRefreshState, evalNow time.Time) bool {
	if !state.HasUsableObservation {
		return false
	}
	freshnessTTL := time.Duration(state.Policy.FreshnessTTLSeconds) * time.Second
	for _, repo := range state.Repositories {
		rc := state.RootCycles[repo]
		if rc == nil || !rc.Exhausted || len(rc.FailedPages) > 0 {
			return false
		}
		if len(rc.CachedPages) == 0 {
			return false
		}
		for _, cp := range rc.CachedPages {
			if cp == nil || cp.ObservedAt.IsZero() || evalNow.Sub(cp.ObservedAt.UTC()) > freshnessTTL {
				return false
			}
		}
	}
	for _, c := range state.PendingContinuations {
		if c.Kind == CapabilityGraphRequestRootPage || c.Kind == CapabilityGraphRequestMembershipRecheck {
			return false
		}
	}
	for _, p := range state.ObservedParents {
		if p != nil && p.PendingRecheck {
			return false
		}
	}
	return true
}

func collectRefreshCoverageGaps(
	state *CapabilityGraphRefreshState,
	evalNow time.Time,
	rootComplete bool,
) (gaps []CapabilityGraphGap, missingSources []string, staleSources []string, faultedScopes map[CapabilityGraphRepoIssueRef]bool) {
	missingSet := make(map[string]bool)
	staleSet := make(map[string]bool)

	// Queued pages still gate dispatch, but only an observed fault charges
	// an exempt attempt. Root faults have no issue number.
	faultedScopes = make(map[CapabilityGraphRepoIssueRef]bool)
	addFault := func(g CapabilityGraphGap) {
		ref := CapabilityGraphRepoIssueRef{Repository: g.Repository, Number: g.Issue}
		faultedScopes[ref.Normalized()] = true
		gaps = appendUniqueCapabilityGraphGap(gaps, g)
	}

	// 1. Include all active persistent gaps (429 rate_limited, root_page_failed,
	//    child_missing, comment_page_unreadable, source_unavailable, etc.).
	pKeys := make([]string, 0, len(state.PersistentGaps))
	for k := range state.PersistentGaps {
		pKeys = append(pKeys, k)
	}
	sort.Strings(pKeys)
	for _, k := range pKeys {
		g := state.PersistentGaps[k]
		addFault(g)
		if strings.TrimSpace(g.Source) != "" {
			if g.Code == CapabilityGraphGapStale {
				staleSet[g.Source] = true
			} else {
				missingSet[g.Source] = true
			}
		}
	}

	// 2. Surface pending continuations that do not already have a persistent gap
	//    as explicit missing sources / partial coverage.
	coveredSources := make(map[string]bool, len(gaps))
	for _, g := range gaps {
		if g.Source != "" {
			coveredSources[g.Source] = true
		}
	}
	for _, c := range state.PendingContinuations {
		if c.Source != "" {
			missingSet[c.Source] = true
		}
		if coveredSources[c.Source] {
			continue
		}
		scope := "parent"
		issueNum := c.Issue
		repo := c.Repository
		if c.ParentRef != nil && c.ParentRef.Valid() {
			repo = c.ParentRef.Repository
			issueNum = c.ParentRef.Number
		}
		if c.Kind == CapabilityGraphRequestRootPage {
			scope = "root"
			issueNum = 0
		}
		code := CapabilityGraphGapSourceUnavailable
		if c.RetryAfter != nil && evalNow.Before(c.RetryAfter.UTC()) {
			code = CapabilityGraphGapRateLimited
		}
		g := CapabilityGraphGap{
			Code:            code,
			Scope:           scope,
			Repository:      repo,
			Issue:           issueNum,
			SliceKey:        c.SliceKey,
			Source:          c.Source,
			Message:         fmt.Sprintf("pending %s continuation not yet completed", c.Kind),
			RecoveryAction:  "Continue bounded refresh passes until all pending continuations complete.",
			RetryAfter:      copyTimePtrUTC(c.RetryAfter),
			FirstObservedAt: &evalNow,
		}
		if c.AttemptCount > 0 || c.RetryAfter != nil {
			addFault(g)
		} else {
			gaps = appendUniqueCapabilityGraphGap(gaps, g)
		}
	}

	// 3. Detect stale cached observations past FreshnessTTLSeconds without
	//    mutating their original observed_at timestamps!
	freshnessTTL := time.Duration(state.Policy.FreshnessTTLSeconds) * time.Second
	if state.HasUsableObservation {
		for _, repo := range state.Repositories {
			rc := state.RootCycles[repo]
			if rc == nil {
				continue
			}
			pNums := make([]int, 0, len(rc.CachedPages))
			for p := range rc.CachedPages {
				pNums = append(pNums, p)
			}
			sort.Ints(pNums)
			for _, p := range pNums {
				cp := rc.CachedPages[p]
				if cp == nil || cp.ObservedAt.IsZero() {
					continue
				}
				if evalNow.Sub(cp.ObservedAt.UTC()) > freshnessTTL {
					src := rootPageSource(p)
					staleSet[src] = true
					if !coveredSources[src] {
						orig := cp.ObservedAt.UTC()
						addFault(CapabilityGraphGap{
							Code:            CapabilityGraphGapStale,
							Scope:           "root",
							Repository:      repo,
							Source:          src,
							Message:         fmt.Sprintf("cached open-parent page %d observed at %s exceeds freshness_ttl_seconds (%d)", p, orig.Format(time.RFC3339), state.Policy.FreshnessTTLSeconds),
							RecoveryAction:  fmt.Sprintf("Revalidate open-parent page %d with conditional ETag request.", p),
							FirstObservedAt: &evalNow,
						})
					}
				}
			}
		}

		parentKeys := make([]string, 0, len(state.ObservedParents))
		for k := range state.ObservedParents {
			parentKeys = append(parentKeys, k)
		}
		sort.Strings(parentKeys)
		for _, k := range parentKeys {
			p := state.ObservedParents[k]
			if p == nil || p.ObservedAt.IsZero() {
				continue
			}
			if evalNow.Sub(p.ObservedAt.UTC()) > freshnessTTL {
				src := issueSource(p.Ref)
				staleSet[src] = true
				if !coveredSources[src] {
					orig := p.ObservedAt.UTC()
					addFault(CapabilityGraphGap{
						Code:            CapabilityGraphGapStale,
						Scope:           "parent",
						Repository:      p.Ref.Repository,
						Issue:           p.Ref.Number,
						Source:          src,
						Message:         fmt.Sprintf("cached parent %s observed at %s exceeds freshness_ttl_seconds (%d)", p.Ref.String(), orig.Format(time.RFC3339), state.Policy.FreshnessTTLSeconds),
						RecoveryAction:  fmt.Sprintf("Revalidate parent %s with conditional ETag request.", p.Ref.String()),
						FirstObservedAt: &evalNow,
					})
				}
			}
		}

		issueKeys := make([]string, 0, len(state.CachedIssues))
		for k := range state.CachedIssues {
			issueKeys = append(issueKeys, k)
		}
		sort.Strings(issueKeys)
		for _, k := range issueKeys {
			ci := state.CachedIssues[k]
			if ci == nil || ci.ObservedAt.IsZero() {
				continue
			}
			if evalNow.Sub(ci.ObservedAt.UTC()) > freshnessTTL {
				src := issueSource(ci.Ref)
				staleSet[src] = true
				if !coveredSources[src] {
					parentRef := ci.Ref
					if ci.ParentRef != nil && ci.ParentRef.Valid() {
						parentRef = ci.ParentRef.Normalized()
					}
					orig := ci.ObservedAt.UTC()
					addFault(CapabilityGraphGap{
						Code:            CapabilityGraphGapStale,
						Scope:           "parent",
						Repository:      parentRef.Repository,
						Issue:           parentRef.Number,
						SliceKey:        ci.SliceKey,
						Source:          src,
						Message:         fmt.Sprintf("cached issue %s observed at %s exceeds freshness_ttl_seconds (%d)", ci.Ref.String(), orig.Format(time.RFC3339), state.Policy.FreshnessTTLSeconds),
						RecoveryAction:  fmt.Sprintf("Revalidate issue %s with conditional ETag request.", ci.Ref.String()),
						FirstObservedAt: &evalNow,
					})
				}
			}
		}
		prKeys := make([]string, 0, len(state.CachedPRs))
		for k := range state.CachedPRs {
			prKeys = append(prKeys, k)
		}
		sort.Strings(prKeys)
		for _, k := range prKeys {
			cpr := state.CachedPRs[k]
			if cpr == nil || cpr.ObservedAt.IsZero() {
				continue
			}
			if evalNow.Sub(cpr.ObservedAt.UTC()) > freshnessTTL {
				src := pullRequestSource(cpr.Ref)
				staleSet[src] = true
				if !coveredSources[src] {
					parentRef := cpr.Ref
					if cpr.ParentRef != nil && cpr.ParentRef.Valid() {
						parentRef = cpr.ParentRef.Normalized()
					}
					orig := cpr.ObservedAt.UTC()
					addFault(CapabilityGraphGap{
						Code:            CapabilityGraphGapStale,
						Scope:           "parent",
						Repository:      parentRef.Repository,
						Issue:           parentRef.Number,
						Source:          src,
						Message:         fmt.Sprintf("cached PR %s observed at %s exceeds freshness_ttl_seconds (%d)", cpr.Ref.String(), orig.Format(time.RFC3339), state.Policy.FreshnessTTLSeconds),
						RecoveryAction:  fmt.Sprintf("Revalidate PR %s with conditional ETag request.", cpr.Ref.String()),
						FirstObservedAt: &evalNow,
					})
				}
			}
		}
	} else if len(gaps) == 0 {
		// Cold start with zero usable observations and no explicit error yet.
		for _, repo := range state.Repositories {
			src := rootPageSource(1)
			missingSet[src] = true
			addFault(CapabilityGraphGap{
				Code:            CapabilityGraphGapSourceUnavailable,
				Scope:           "root",
				Repository:      repo,
				Source:          src,
				Message:         "cold start with zero usable capability-graph observations",
				RecoveryAction:  "Complete initial paginated open-parent discovery before scheduling.",
				FirstObservedAt: &evalNow,
			})
		}
	}

	// Suppress unused param warning while keeping explicit rootComplete check.
	if !rootComplete && state.HasUsableObservation && len(gaps) == 0 {
		src := rootPageSource(1)
		missingSet[src] = true
		addFault(CapabilityGraphGap{
			Code:            CapabilityGraphGapSourceUnavailable,
			Scope:           "root",
			Source:          src,
			Message:         "root open-parent enumeration is not yet complete",
			RecoveryAction:  "Complete full paginated open-parent discovery for all configured repositories.",
			FirstObservedAt: &evalNow,
		})
	}

	sortCapabilityGraphGaps(gaps)
	for s := range missingSet {
		missingSources = append(missingSources, s)
	}
	sort.Strings(missingSources)
	for s := range staleSet {
		staleSources = append(staleSources, s)
	}
	sort.Strings(staleSources)
	return gaps, missingSources, staleSources, faultedScopes
}

func evaluateGateIsolationFromCoverage(
	state *CapabilityGraphRefreshState,
	gates CapabilityGraphGlobalGates,
	parentDependencies map[CapabilityGraphRepoIssueRef][]CapabilityGraphRepoIssueRef,
	rootComplete bool,
	completenessStatus string,
	gaps []CapabilityGraphGap,
) CapabilityGraphGateDecision {
	decision := CapabilityGraphGateDecision{
		HeldReasonsByParent: make(map[string]string),
	}

	hasRootOrGlobalGap := !rootComplete || completenessStatus == CapabilityGraphCompletenessUnavailable
	heldSet := make(map[CapabilityGraphRepoIssueRef]string)
	for _, g := range gaps {
		if g.Scope == "root" || g.Scope == "global" {
			hasRootOrGlobalGap = true
			continue
		}
		ref := CapabilityGraphRepoIssueRef{Repository: g.Repository, Number: g.Issue}.Normalized()
		if _, seen := heldSet[ref]; ref.Valid() && !seen {
			heldSet[ref] = fmt.Sprintf("parent_gap:%s", g.Code)
		}
	}

	// Can root coverage + global P0 gate prove absence of hidden P0 work?
	// If root inventory is incomplete and P0 coverage is NOT independently proved,
	// root cannot prove P0 absence -> hold lower-priority work.
	decision.RootCanProveP0Absence = !hasRootOrGlobalGap || gates.P0CoverageProved
	decision.GlobalGatesProved = gates.ProjectControlProved &&
		gates.P0CoverageProved &&
		gates.ActiveJobsProved &&
		gates.CapacityProved

	// Collect all known parents (sorted deterministically).
	parentSet := make(map[CapabilityGraphRepoIssueRef]bool)
	for ref := range heldSet {
		parentSet[ref] = true
	}
	for _, p := range state.ObservedParents {
		if p != nil && p.Ref.Valid() {
			parentSet[p.Ref.Normalized()] = true
		}
	}
	for dep, prereqs := range parentDependencies {
		if dep.Valid() {
			parentSet[dep.Normalized()] = true
		}
		for _, pre := range prereqs {
			if pre.Valid() {
				parentSet[pre.Normalized()] = true
			}
		}
	}
	allParents := make([]CapabilityGraphRepoIssueRef, 0, len(parentSet))
	for ref := range parentSet {
		allParents = append(allParents, ref)
	}
	sort.Slice(allParents, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(allParents[i], allParents[j]) < 0
	})

	holdAll := func(reason string) CapabilityGraphGateDecision {
		decision.GlobalHold = true
		decision.GlobalHoldReason = reason
		decision.LowerPriorityWorkHeld = true
		decision.HeldParents = allParents
		for _, p := range allParents {
			decision.HeldReasonsByParent[p.String()] = reason
		}
		return decision
	}
	switch {
	case !gates.ProjectControlProved:
		return holdAll("global_gate_project_control_unproved")
	case !gates.P0CoverageProved && hasRootOrGlobalGap:
		return holdAll("incomplete_inventory_cannot_prove_p0_absence")
	case !gates.P0CoverageProved:
		return holdAll("global_gate_p0_coverage_unproved")
	case !gates.ActiveJobsProved:
		return holdAll("global_gate_active_jobs_unproved")
	case !gates.CapacityProved:
		return holdAll("global_gate_capacity_unproved")
	}

	if len(heldSet) > state.Policy.MaxGraphNodes {
		return holdAll("dependency_closure_bound_exceeded")
	}

	// Build reverse dependency index: prereq -> []dependents (bounded & cycle-safe).
	dependentsByPrereq := make(map[CapabilityGraphRepoIssueRef][]CapabilityGraphRepoIssueRef)
	for dependent, prereqs := range parentDependencies {
		normDep := dependent.Normalized()
		if !normDep.Valid() {
			continue
		}
		for _, pre := range prereqs {
			normPre := pre.Normalized()
			if !normPre.Valid() {
				continue
			}
			dependentsByPrereq[normPre] = append(dependentsByPrereq[normPre], normDep)
		}
	}

	queue := make([]CapabilityGraphRepoIssueRef, 0, len(heldSet))
	for ref := range heldSet {
		queue = append(queue, ref)
	}
	for depth := 0; len(queue) > 0; depth++ {
		// Stable layer order also stabilizes the reason for a dependent with
		// multiple held prerequisites.
		sort.Slice(queue, func(i, j int) bool {
			return CompareCapabilityGraphRepoIssueRef(queue[i], queue[j]) < 0
		})
		layer := queue
		queue = nil
		for _, curr := range layer {
			for _, dep := range dependentsByPrereq[curr] {
				if _, already := heldSet[dep]; already {
					continue
				}
				if len(heldSet) >= state.Policy.MaxGraphNodes || depth >= state.Policy.MaxGraphDepth {
					return holdAll("dependency_closure_bound_exceeded")
				}
				heldSet[dep] = fmt.Sprintf("dependent_of_held_parent:%s", curr.String())
				queue = append(queue, dep)
			}
		}
	}

	// If root itself is incomplete (even with independent P0 proof), hold all
	// capability parents whose root completeness is unproved; otherwise release
	// every non-held parent and unaffected work!
	if hasRootOrGlobalGap {
		decision.GlobalHold = true
		decision.GlobalHoldReason = "incomplete_root_enumeration"
		decision.LowerPriorityWorkHeld = gates.HasActiveP0
		decision.UnaffectedWorkReleased = !gates.HasActiveP0
		decision.HeldParents = append([]CapabilityGraphRepoIssueRef(nil), allParents...)
		for _, p := range allParents {
			if r, ok := heldSet[p]; ok {
				decision.HeldReasonsByParent[p.String()] = r
			} else {
				decision.HeldReasonsByParent[p.String()] = "incomplete_root_enumeration"
			}
		}
		return decision
	}

	decision.GlobalHold = false
	decision.LowerPriorityWorkHeld = gates.HasActiveP0
	decision.UnaffectedWorkReleased = !gates.HasActiveP0
	for _, p := range allParents {
		if r, ok := heldSet[p]; ok {
			decision.HeldParents = append(decision.HeldParents, p)
			decision.HeldReasonsByParent[p.String()] = r
		} else {
			decision.ReleasedParents = append(decision.ReleasedParents, p)
		}
	}
	return decision
}

func updateHoldLivenessAndIncidents(
	state *CapabilityGraphRefreshState,
	evalNow time.Time,
	completenessStatus string,
	rootComplete bool,
	gaps []CapabilityGraphGap,
	faultedScopes map[CapabilityGraphRepoIssueRef]bool,
	gateDecision *CapabilityGraphGateDecision,
	result *CapabilityGraphPassResult,
) {
	ep := effectiveExemptPolicy(state.ExemptPolicy)
	maxHoldSec := int64(state.Policy.MaxHoldSeconds)

	// Collect earliest RetryAfter among active gaps (for diagnostics/incident metadata).
	var latestRetryAfter *time.Time
	for _, g := range gaps {
		if g.RetryAfter != nil && !g.RetryAfter.IsZero() {
			ra := g.RetryAfter.UTC()
			if latestRetryAfter == nil || ra.After(*latestRetryAfter) {
				cp := ra
				latestRetryAfter = &cp
			}
		}
	}

	// 1. Project/global hold liveness: active whenever completeness != complete.
	projectHasGap := completenessStatus != CapabilityGraphCompletenessComplete || len(gaps) > 0
	gapCodes := uniqueGapCodes(gaps)

	// When global gates are proved and all gaps are strictly isolated to specific
	// parent(s) (root enumeration is complete), we still track project-level
	// first_gap_at while emitting scoped parent incidents OR project incident
	// depending on scope.
	hasRootGap := !rootComplete || completenessStatus == CapabilityGraphCompletenessUnavailable
	for _, g := range gaps {
		if g.Scope == "root" || g.Scope == "global" {
			hasRootGap = true
			break
		}
	}

	// Determine parent-scoped gaps.
	parentGapsByKey := make(map[string][]CapabilityGraphGap)
	for _, g := range gaps {
		if g.Scope == "root" || g.Scope == "global" {
			continue
		}
		ref := CapabilityGraphRepoIssueRef{Repository: g.Repository, Number: g.Issue}.Normalized()
		if ref.Valid() {
			parentGapsByKey[ref.String()] = append(parentGapsByKey[ref.String()], g)
		}
	}

	// Update project-level hold liveness state.
	// Emit project-level incident if root/global is gapped, if a project-level
	// incident is already open (to avoid orphaning it during gap-code transitions),
	// or if no parent-only isolation applies.
	projectIncidentAlreadyOpen := state.HoldState.Incident != nil && state.HoldState.Incident.Status == CapabilityGraphIncidentStatusOpen
	emitProjectIncident := hasRootGap || projectIncidentAlreadyOpen || gateDecision == nil || gateDecision.GlobalHold || len(parentGapsByKey) == 0
	prevProjectFirstGap := copyTimePtrUTC(state.HoldState.FirstGapAt)
	if emitted, resolved := stepHoldLivenessState(
		&state.HoldState,
		state.Project,
		evalNow,
		projectHasGap,
		len(faultedScopes) > 0,
		gapCodes,
		latestRetryAfter,
		maxHoldSec,
		ep,
		emitProjectIncident,
	); emitted != nil {
		result.EmittedIncidents = append(result.EmittedIncidents, *emitted)
	} else if resolved != nil {
		result.ResolvedIncidents = append(result.ResolvedIncidents, *resolved)
	}

	// 2. Update per-parent isolated hold liveness states.
	if state.ParentHoldStates == nil {
		state.ParentHoldStates = make(map[string]*CapabilityGraphHoldLivenessState)
	}
	parentKeysSet := make(map[string]CapabilityGraphRepoIssueRef)
	for pKey := range parentGapsByKey {
		for _, g := range parentGapsByKey[pKey] {
			parentKeysSet[pKey] = CapabilityGraphRepoIssueRef{Repository: g.Repository, Number: g.Issue}.Normalized()
			break
		}
	}
	for pKey, hs := range state.ParentHoldStates {
		if hs != nil {
			parentKeysSet[pKey] = CapabilityGraphRepoIssueRef{Repository: hs.Repository, Number: hs.Issue}.Normalized()
		}
	}

	sortedParentKeys := make([]string, 0, len(parentKeysSet))
	for k := range parentKeysSet {
		sortedParentKeys = append(sortedParentKeys, k)
	}
	sort.Strings(sortedParentKeys)

	for _, pKey := range sortedParentKeys {
		pRef := parentKeysSet[pKey]
		hs := state.ParentHoldStates[pKey]
		if hs == nil {
			fresh := newEmptyHoldLivenessState("parent", parentHoldScopeKey(state.Project, pRef), pRef.Repository, pRef.Number, ep.BoundAction)
			hs = &fresh
			state.ParentHoldStates[pKey] = hs
		}
		pGaps := parentGapsByKey[pKey]
		pHasGap := len(pGaps) > 0
		var pRetryAfter *time.Time
		for _, g := range pGaps {
			if g.RetryAfter != nil && !g.RetryAfter.IsZero() {
				ra := g.RetryAfter.UTC()
				if pRetryAfter == nil || ra.After(*pRetryAfter) {
					cp := ra
					pRetryAfter = &cp
				}
			}
		}
		// Preserve continuous unbroken hold deadline if transitioning from an active
		// project/root hold into a parent-only hold without fresh proved recovery.
		if pHasGap && hs.FirstGapAt == nil && prevProjectFirstGap != nil {
			hs.FirstGapAt = copyTimePtrUTC(prevProjectFirstGap)
		}
		// Emit parent-scoped incident when isolated (global gates proved, no root gap).
		emitParentIncident := !emitProjectIncident
		emitted, resolved := stepHoldLivenessState(
			hs,
			state.Project,
			evalNow,
			pHasGap,
			faultedScopes[pRef],
			uniqueGapCodes(pGaps),
			pRetryAfter,
			maxHoldSec,
			ep,
			emitParentIncident,
		)
		if emitted != nil {
			result.EmittedIncidents = append(result.EmittedIncidents, *emitted)
		}
		if resolved != nil {
			result.ResolvedIncidents = append(result.ResolvedIncidents, *resolved)
		}
	}
}

func stepHoldLivenessState(
	hs *CapabilityGraphHoldLivenessState,
	project string,
	evalNow time.Time,
	hasGap, hasFault bool,
	gapCodes []string,
	retryAfter *time.Time,
	maxHoldSec int64,
	ep CapabilityGraphExemptPolicy,
	allowIncidentEmit bool,
) (emitted *CapabilityGraphEscalationIncident, resolved *CapabilityGraphEscalationIncident) {
	hs.BudgetExempt = true
	hs.ConsumesWorkerNoProgressBudget = false
	hs.ResetsWorkerNoProgressBudget = false

	if !hasGap {
		// Fresh proved recovery: resolve any open incident, clear first_gap_at,
		// reset exempt counters, and advance HoldEpoch.
		if hs.Incident != nil && hs.Incident.Status == CapabilityGraphIncidentStatusOpen {
			ts := evalNow
			hs.Incident.Status = CapabilityGraphIncidentStatusResolved
			hs.Incident.BlockerStatus = WorkItemBlockerStatusResolved
			hs.Incident.Action = CapabilityGraphIncidentActionResolve
			hs.Incident.ResolvedAt = &ts
			hs.Incident.Summary = fmt.Sprintf("capability-graph hold for %s resolved on fresh proved recovery", hs.ScopeKey)
			cp := cloneEscalationIncident(*hs.Incident)
			resolved = &cp
		}
		if hs.FirstGapAt != nil || hs.ConsecutiveExemptHolds > 0 || hs.TotalExemptHoldsInEpoch > 0 {
			hs.HoldEpoch++
		}
		hs.FirstGapAt = nil
		hs.LastGapCodes = nil
		hs.HoldDurationSeconds = 0
		hs.HoldCeilingExceeded = false
		hs.ConsecutiveExemptHolds = 0
		hs.TotalExemptHoldsInEpoch = 0
		hs.ExemptBackoffSeconds = 0
		hs.ExemptCapReached = false
		hs.ExemptBoundAction = ""
		hs.NextEligibleExemptAt = nil
		return nil, resolved
	}

	// Active gap: persist original FirstGapAt across restarts and changing gap codes!
	if hs.FirstGapAt == nil || hs.FirstGapAt.IsZero() {
		ts := evalNow
		hs.FirstGapAt = &ts
	}
	hs.LastGapCodes = mergeSortedUniqueStrings(hs.LastGapCodes, gapCodes)

	// The wall-clock ceiling covers all unproved coverage, including pending
	// pagination. Only a faulted pass counts toward attempt caps and backoff.
	if hasFault {
		chargeExemptHold(hs, ep, evalNow, retryAfter)
	}

	holdSec := int64(evalNow.Sub(hs.FirstGapAt.UTC()).Seconds())
	if holdSec < 0 {
		holdSec = 0
	}
	hs.HoldDurationSeconds = holdSec
	hs.HoldCeilingExceeded = holdSec >= maxHoldSec

	// At MaxHoldSeconds (even if next retry_after is later!), emit exactly one
	// deduplicated non-P0 escalation incident per (scope, hold_epoch).
	if hs.HoldCeilingExceeded && allowIncidentEmit {
		prio := strings.TrimSpace(ep.IncidentPriority)
		if prio == "" || !IsValidQuarantineIncidentPriority(prio) {
			prio = DefaultQuarantineIncidentPriority
		}
		dedupeKey := fmt.Sprintf("capgraph-hold:%s:epoch=%d", hs.ScopeKey, hs.HoldEpoch)
		if hs.Incident == nil || hs.Incident.Status != CapabilityGraphIncidentStatusOpen || hs.Incident.DedupeKey != dedupeKey {
			ts := evalNow
			inc := &CapabilityGraphEscalationIncident{
				DedupeKey:           dedupeKey,
				Scope:               hs.Scope,
				ScopeKey:            hs.ScopeKey,
				Project:             project,
				Repository:          hs.Repository,
				Issue:               hs.Issue,
				Priority:            prio,
				Status:              CapabilityGraphIncidentStatusOpen,
				BlockerStatus:       WorkItemBlockerStatusActive,
				Action:              IncidentActionOpenIncident,
				Epoch:               hs.HoldEpoch,
				FirstGapAt:          hs.FirstGapAt.UTC(),
				OpenedAt:            &ts,
				EmissionCount:       1,
				ObservedGapCodes:    append([]string(nil), hs.LastGapCodes...),
				HoldDurationSeconds: holdSec,
				NextRetryAfter:      copyTimePtrUTC(retryAfter),
				Summary: fmt.Sprintf(
					"capability-graph discovery hold for %s exceeded max_hold_seconds (%ds >= %ds) with gap codes [%s]",
					hs.ScopeKey, holdSec, maxHoldSec, strings.Join(hs.LastGapCodes, ", "),
				),
			}
			hs.Incident = inc
			cp := cloneEscalationIncident(*inc)
			emitted = &cp
		} else {
			// Deduplicate: reuse existing open incident without incrementing EmissionCount.
			hs.Incident.Action = IncidentActionReuseExistingIncident
			hs.Incident.Status = CapabilityGraphIncidentStatusOpen
			hs.Incident.BlockerStatus = WorkItemBlockerStatusActive
			hs.Incident.ObservedGapCodes = append([]string(nil), hs.LastGapCodes...)
			hs.Incident.HoldDurationSeconds = holdSec
			hs.Incident.NextRetryAfter = copyTimePtrUTC(retryAfter)
			hs.Incident.Summary = fmt.Sprintf(
				"capability-graph discovery hold for %s remains above max_hold_seconds (%ds >= %ds) with gap codes [%s]",
				hs.ScopeKey, holdSec, maxHoldSec, strings.Join(hs.LastGapCodes, ", "),
			)
		}
	}

	return emitted, nil
}

func chargeExemptHold(hs *CapabilityGraphHoldLivenessState, ep CapabilityGraphExemptPolicy, evalNow time.Time, retryAfter *time.Time) {
	// Budget-exempt hold accounting (ADR-0004 INV-0004-02).
	hs.ConsecutiveExemptHolds++
	hs.TotalExemptHoldsInEpoch++

	if hs.ConsecutiveExemptHolds >= ep.MaxConsecutiveExemptAttempts ||
		hs.TotalExemptHoldsInEpoch >= ep.MaxTotalExemptAttemptsPerEpoch {
		hs.ExemptCapReached = true
		hs.ExemptBoundAction = ep.BoundAction
	} else {
		hs.ExemptCapReached = false
		hs.ExemptBoundAction = ""
	}

	backoff := computeExemptBackoffSeconds(
		ep.BaseBackoffSeconds,
		ep.BackoffMultiplier,
		hs.ConsecutiveExemptHolds,
		ep.MaxBackoffSeconds,
	)
	hs.ExemptBackoffSeconds = backoff
	nextAt := evalNow.Add(time.Duration(backoff) * time.Second)
	if retryAfter != nil && retryAfter.UTC().After(nextAt) {
		nextAt = retryAfter.UTC()
	}
	hs.NextEligibleExemptAt = &nextAt
}

// --- Pure helpers, validation, cloning, sanitization ---

func validateRefreshState(state CapabilityGraphRefreshState) error {
	if strings.TrimSpace(state.Project) == "" {
		return fmt.Errorf("%w: project must be non-empty", ErrInvalidCapabilityGraphRefreshState)
	}
	normRepos, err := normalizeRefreshRepositories(state.Repositories)
	if err != nil {
		return err
	}
	if err := ValidateCapabilityGraphPolicyForProject(state.Policy, normRepos); err != nil {
		return err
	}
	if state.ExemptPolicy != nil {
		if err := ValidateCapabilityGraphExemptPolicy(*state.ExemptPolicy); err != nil {
			return err
		}
	}
	return nil
}

func normalizeRefreshRepositories(repos []string) ([]string, error) {
	if len(repos) == 0 {
		return nil, fmt.Errorf("%w: repositories must be non-empty", ErrInvalidCapabilityGraphRefreshState)
	}
	seen := make(map[string]bool, len(repos))
	out := make([]string, 0, len(repos))
	for _, r := range repos {
		if !isValidRepoSlug(r) {
			return nil, fmt.Errorf("%w: invalid repository %q", ErrInvalidCapabilityGraphRefreshState, r)
		}
		norm := strings.ToLower(strings.TrimSpace(r))
		if seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	sort.Strings(out)
	return out, nil
}

func effectiveExemptPolicy(p *CapabilityGraphExemptPolicy) CapabilityGraphExemptPolicy {
	if p == nil {
		return DefaultCapabilityGraphExemptPolicy()
	}
	return *p
}

func newEmptyHoldLivenessState(scope, scopeKey, repo string, issue int, boundAction string) CapabilityGraphHoldLivenessState {
	return CapabilityGraphHoldLivenessState{
		Scope:                          scope,
		ScopeKey:                       scopeKey,
		Repository:                     repo,
		Issue:                          issue,
		BudgetExempt:                   true,
		ConsumesWorkerNoProgressBudget: false,
		ResetsWorkerNoProgressBudget:   false,
		ExemptBoundAction:              boundAction,
	}
}

func projectHoldScopeKey(project string) string {
	return fmt.Sprintf("project:%s", strings.ToLower(strings.TrimSpace(project)))
}

func parentHoldScopeKey(project string, ref CapabilityGraphRepoIssueRef) string {
	return fmt.Sprintf("project:%s:parent:%s", strings.ToLower(strings.TrimSpace(project)), ref.Normalized().String())
}

func sanitizeGenerationProjectSlug(project string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(project)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "default"
	}
	return out
}

func sanitizeRefreshMessage(raw, fallback string, knownSecrets []string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	sanitized, err := SanitizeDiagnosticTail(trimmed, SanitizeDiagnosticOptions{
		MaxBytes:     DefaultMaxProvenanceFindingBytes,
		KnownSecrets: knownSecrets,
	})
	if err != nil || strings.TrimSpace(sanitized.Content) == "" {
		return fallback
	}
	return collapseSingleLine(sanitized.Content)
}

func rootPageSource(page int) string {
	return fmt.Sprintf("github/open-capabilities/page/%d", page)
}

func issueSource(ref CapabilityGraphRepoIssueRef) string {
	n := ref.Normalized()
	return fmt.Sprintf("github/%s/issues/%d", n.Repository, n.Number)
}

func commentPageSource(ref CapabilityGraphRepoIssueRef, page int) string {
	n := ref.Normalized()
	return fmt.Sprintf("github/%s/issues/%d/comments/page/%d", n.Repository, n.Number, page)
}

func associationPageSource(ref CapabilityGraphRepoIssueRef, page int) string {
	n := ref.Normalized()
	return fmt.Sprintf("github/%s/issues/%d/associations/page/%d", n.Repository, n.Number, page)
}

func pullRequestSource(ref CapabilityGraphRepoIssueRef) string {
	n := ref.Normalized()
	return fmt.Sprintf("github/%s/pulls/%d", n.Repository, n.Number)
}

func rootPageContinuationID(repo string, page int) string {
	return fmt.Sprintf("root:%s:page:%d", strings.ToLower(strings.TrimSpace(repo)), page)
}

func membershipRecheckContinuationID(ref CapabilityGraphRepoIssueRef) string {
	return fmt.Sprintf("recheck:%s", ref.Normalized().String())
}

func issueContinuationID(ref CapabilityGraphRepoIssueRef) string {
	return fmt.Sprintf("issue:%s", ref.Normalized().String())
}

func commentPageContinuationID(ref CapabilityGraphRepoIssueRef, page int) string {
	return fmt.Sprintf("comments:%s:page:%d", ref.Normalized().String(), page)
}

func associationPageContinuationID(ref CapabilityGraphRepoIssueRef, page int) string {
	return fmt.Sprintf("assoc:%s:page:%d", ref.Normalized().String(), page)
}

func prContinuationID(ref CapabilityGraphRepoIssueRef) string {
	return fmt.Sprintf("pr:%s", ref.Normalized().String())
}

func shouldStartFullRootReconcile(state *CapabilityGraphRefreshState, evalNow time.Time, fullInterval time.Duration) bool {
	if state.ForceFullReconcile || !state.HasUsableObservation || state.RootCycleID == 0 {
		return true
	}
	var oldestCompleted *time.Time
	for _, repo := range state.Repositories {
		rc := state.RootCycles[repo]
		if rc == nil || rc.CycleID == 0 || !rc.Exhausted || rc.LastCompletedAt == nil || rc.LastCompletedAt.IsZero() {
			return true
		}
		t := rc.LastCompletedAt.UTC()
		if oldestCompleted == nil || t.Before(*oldestCompleted) {
			cp := t
			oldestCompleted = &cp
		}
	}
	if oldestCompleted == nil {
		return true
	}
	return !evalNow.Before(oldestCompleted.Add(fullInterval))
}

func hasActiveRootCycleWork(state *CapabilityGraphRefreshState) bool {
	for _, c := range state.PendingContinuations {
		if c.Kind == CapabilityGraphRequestRootPage || c.Kind == CapabilityGraphRequestMembershipRecheck {
			return true
		}
	}
	return false
}

func enqueueContinuation(state *CapabilityGraphRefreshState, c CapabilityGraphContinuation) bool {
	c.Repository = strings.ToLower(strings.TrimSpace(c.Repository))
	if c.ParentRef != nil {
		norm := c.ParentRef.Normalized()
		c.ParentRef = &norm
	}
	for i := range state.PendingContinuations {
		if state.PendingContinuations[i].ID == c.ID {
			if c.IfNoneMatch != "" && state.PendingContinuations[i].IfNoneMatch == "" {
				state.PendingContinuations[i].IfNoneMatch = c.IfNoneMatch
			}
			if c.RootCycleID > state.PendingContinuations[i].RootCycleID {
				state.PendingContinuations[i].RootCycleID = c.RootCycleID
			}
			return false
		}
	}
	state.NextEnqueueSeq++
	if c.EnqueueOrder == 0 {
		c.EnqueueOrder = state.NextEnqueueSeq
	}
	state.PendingContinuations = append(state.PendingContinuations, c)
	return true
}

func removeContinuationByID(state *CapabilityGraphRefreshState, id string) {
	if id == "" {
		return
	}
	out := state.PendingContinuations[:0]
	for _, c := range state.PendingContinuations {
		if c.ID == id {
			continue
		}
		out = append(out, c)
	}
	state.PendingContinuations = out
}

func updatePendingContinuationOnFailure(state *CapabilityGraphRefreshState, req CapabilityGraphSourceRequest, retryAfter *time.Time) {
	for i := range state.PendingContinuations {
		if state.PendingContinuations[i].ID == req.ContinuationID {
			state.PendingContinuations[i].AttemptCount++
			state.PendingContinuations[i].RetryAfter = copyTimePtrUTC(retryAfter)
			return
		}
	}
	// If continuation wasn't in PendingContinuations yet (e.g., direct Apply call), add it.
	enqueueContinuation(state, CapabilityGraphContinuation{
		ID:           req.ContinuationID,
		Kind:         req.Kind,
		Repository:   req.Repository,
		Page:         req.Page,
		Issue:        req.Issue,
		PR:           req.PR,
		Role:         req.Role,
		ParentRef:    req.ParentRef,
		SliceKey:     req.SliceKey,
		IfNoneMatch:  req.IfNoneMatch,
		Source:       req.Source,
		RetryAfter:   copyTimePtrUTC(retryAfter),
		AttemptCount: 1,
		RootCycleID:  req.RootCycleID,
	})
}

func enqueueStaleRefreshes(state *CapabilityGraphRefreshState, evalNow time.Time, ttl time.Duration, fullReconcileTriggered bool) {
	if !state.HasUsableObservation {
		return
	}
	// Stale root pages (skipped when a full-root cycle is already walking pages from page 1).
	if !fullReconcileTriggered && !hasActiveRootCycleWork(state) {
		for _, repo := range state.Repositories {
			rc := state.RootCycles[repo]
			if rc == nil {
				continue
			}
			pNums := make([]int, 0, len(rc.CachedPages))
			for p := range rc.CachedPages {
				pNums = append(pNums, p)
			}
			sort.Ints(pNums)
			for _, p := range pNums {
				cp := rc.CachedPages[p]
				if cp == nil || cp.ObservedAt.IsZero() {
					continue
				}
				if evalNow.Sub(cp.ObservedAt.UTC()) > ttl {
					enqueueContinuation(state, CapabilityGraphContinuation{
						ID:          rootPageContinuationID(repo, p),
						Kind:        CapabilityGraphRequestRootPage,
						Repository:  repo,
						Page:        p,
						IfNoneMatch: cp.ETag,
						Source:      rootPageSource(p),
						RootCycleID: rc.CycleID,
					})
				}
			}
		}
	}
	// Stale cached issues.
	iKeys := make([]string, 0, len(state.CachedIssues))
	for k := range state.CachedIssues {
		iKeys = append(iKeys, k)
	}
	sort.Strings(iKeys)
	for _, k := range iKeys {
		ci := state.CachedIssues[k]
		if ci == nil || ci.ObservedAt.IsZero() {
			continue
		}
		if evalNow.Sub(ci.ObservedAt.UTC()) > ttl {
			enqueueContinuation(state, CapabilityGraphContinuation{
				ID:          issueContinuationID(ci.Ref),
				Kind:        CapabilityGraphRequestIssue,
				Repository:  ci.Ref.Repository,
				Issue:       ci.Ref.Number,
				Role:        ci.Role,
				ParentRef:   ci.ParentRef,
				SliceKey:    ci.SliceKey,
				IfNoneMatch: ci.ETag,
				Source:      issueSource(ci.Ref),
			})
		}
	}
	// Stale cached PRs.
	prKeys := make([]string, 0, len(state.CachedPRs))
	for k := range state.CachedPRs {
		prKeys = append(prKeys, k)
	}
	sort.Strings(prKeys)
	for _, k := range prKeys {
		cpr := state.CachedPRs[k]
		if cpr == nil || cpr.ObservedAt.IsZero() {
			continue
		}
		if evalNow.Sub(cpr.ObservedAt.UTC()) > ttl {
			enqueueContinuation(state, CapabilityGraphContinuation{
				ID:          prContinuationID(cpr.Ref),
				Kind:        CapabilityGraphRequestPullRequest,
				Repository:  cpr.Ref.Repository,
				PR:          cpr.Ref.Number,
				ParentRef:   cpr.ParentRef,
				IfNoneMatch: cpr.ETag,
				Source:      pullRequestSource(cpr.Ref),
			})
		}
	}
}

func hasAnyStaleObservation(state *CapabilityGraphRefreshState, evalNow time.Time, ttl time.Duration) bool {
	for _, repo := range state.Repositories {
		rc := state.RootCycles[repo]
		if rc == nil {
			continue
		}
		for _, cp := range rc.CachedPages {
			if cp != nil && !cp.ObservedAt.IsZero() && evalNow.Sub(cp.ObservedAt.UTC()) > ttl {
				return true
			}
		}
	}
	for _, p := range state.ObservedParents {
		if p != nil && !p.ObservedAt.IsZero() && evalNow.Sub(p.ObservedAt.UTC()) > ttl {
			return true
		}
	}
	for _, ci := range state.CachedIssues {
		if ci != nil && !ci.ObservedAt.IsZero() && evalNow.Sub(ci.ObservedAt.UTC()) > ttl {
			return true
		}
	}
	for _, cpr := range state.CachedPRs {
		if cpr != nil && !cpr.ObservedAt.IsZero() && evalNow.Sub(cpr.ObservedAt.UTC()) > ttl {
			return true
		}
	}
	return false
}

func isHoldCeilingExceededAt(state CapabilityGraphRefreshState, evalNow time.Time) bool {
	maxHold := time.Duration(state.Policy.MaxHoldSeconds) * time.Second
	if state.HoldState.FirstGapAt != nil && !state.HoldState.FirstGapAt.IsZero() {
		if evalNow.Sub(state.HoldState.FirstGapAt.UTC()) >= maxHold {
			return true
		}
	}
	for _, hs := range state.ParentHoldStates {
		if hs != nil && hs.FirstGapAt != nil && !hs.FirstGapAt.IsZero() {
			if evalNow.Sub(hs.FirstGapAt.UTC()) >= maxHold {
				return true
			}
		}
	}
	return false
}

func groupContinuationsIntoFairBuckets(conts []CapabilityGraphContinuation) (map[string][]CapabilityGraphContinuation, []string) {
	buckets := make(map[string][]CapabilityGraphContinuation)
	for _, c := range conts {
		bKey := continuationFairBucketKey(c)
		buckets[bKey] = append(buckets[bKey], c)
	}
	keys := make([]string, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
		items := buckets[k]
		sort.Slice(items, func(i, j int) bool {
			pi, pj := continuationKindOrder(items[i].Kind), continuationKindOrder(items[j].Kind)
			if pi != pj {
				return pi < pj
			}
			if items[i].Page != items[j].Page {
				return items[i].Page < items[j].Page
			}
			if items[i].Issue != items[j].Issue {
				return items[i].Issue < items[j].Issue
			}
			if items[i].PR != items[j].PR {
				return items[i].PR < items[j].PR
			}
			if items[i].EnqueueOrder != items[j].EnqueueOrder {
				return items[i].EnqueueOrder < items[j].EnqueueOrder
			}
			return items[i].ID < items[j].ID
		})
		buckets[k] = items
	}
	sort.Strings(keys)
	return buckets, keys
}

func continuationFairBucketKey(c CapabilityGraphContinuation) string {
	switch c.Kind {
	case CapabilityGraphRequestRootPage, CapabilityGraphRequestMembershipRecheck:
		return fmt.Sprintf("0:root:%s", strings.ToLower(strings.TrimSpace(c.Repository)))
	default:
		if c.ParentRef != nil && c.ParentRef.Valid() {
			return fmt.Sprintf("1:parent:%s", c.ParentRef.Normalized().String())
		}
		if c.Issue > 0 {
			return fmt.Sprintf("1:parent:%s#%d", strings.ToLower(strings.TrimSpace(c.Repository)), c.Issue)
		}
		return fmt.Sprintf("2:other:%s", strings.ToLower(strings.TrimSpace(c.Repository)))
	}
}

func continuationKindOrder(kind string) int {
	switch kind {
	case CapabilityGraphRequestRootPage:
		return 0
	case CapabilityGraphRequestMembershipRecheck:
		return 1
	case CapabilityGraphRequestIssue:
		return 2
	case CapabilityGraphRequestCommentPage:
		return 3
	case CapabilityGraphRequestAssociationPage:
		return 4
	case CapabilityGraphRequestPullRequest:
		return 5
	default:
		return 9
	}
}

func continuationToSourceRequest(c CapabilityGraphContinuation) CapabilityGraphSourceRequest {
	return CapabilityGraphSourceRequest{
		ContinuationID: c.ID,
		Kind:           c.Kind,
		Repository:     c.Repository,
		Page:           c.Page,
		Issue:          c.Issue,
		PR:             c.PR,
		Role:           c.Role,
		ParentRef:      c.ParentRef,
		SliceKey:       c.SliceKey,
		IfNoneMatch:    c.IfNoneMatch,
		IsConditional:  strings.TrimSpace(c.IfNoneMatch) != "",
		IsRetry:        c.AttemptCount > 0,
		Source:         c.Source,
		RootCycleID:    c.RootCycleID,
	}
}

func normalizeSourceRequest(req CapabilityGraphSourceRequest) CapabilityGraphSourceRequest {
	req.Repository = strings.ToLower(strings.TrimSpace(req.Repository))
	if req.ParentRef != nil {
		norm := req.ParentRef.Normalized()
		req.ParentRef = &norm
	}
	if req.ContinuationID == "" {
		switch req.Kind {
		case CapabilityGraphRequestRootPage:
			req.ContinuationID = rootPageContinuationID(req.Repository, req.Page)
		case CapabilityGraphRequestMembershipRecheck:
			req.ContinuationID = membershipRecheckContinuationID(CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.Issue})
		case CapabilityGraphRequestIssue:
			req.ContinuationID = issueContinuationID(CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.Issue})
		case CapabilityGraphRequestCommentPage:
			req.ContinuationID = commentPageContinuationID(CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.Issue}, req.Page)
		case CapabilityGraphRequestAssociationPage:
			req.ContinuationID = associationPageContinuationID(CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.Issue}, req.Page)
		case CapabilityGraphRequestPullRequest:
			req.ContinuationID = prContinuationID(CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.PR})
		}
	}
	if req.Source == "" {
		switch req.Kind {
		case CapabilityGraphRequestRootPage:
			req.Source = rootPageSource(req.Page)
		case CapabilityGraphRequestMembershipRecheck, CapabilityGraphRequestIssue:
			req.Source = issueSource(CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.Issue})
		case CapabilityGraphRequestCommentPage:
			req.Source = commentPageSource(CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.Issue}, req.Page)
		case CapabilityGraphRequestAssociationPage:
			req.Source = associationPageSource(CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.Issue}, req.Page)
		case CapabilityGraphRequestPullRequest:
			req.Source = pullRequestSource(CapabilityGraphRepoIssueRef{Repository: req.Repository, Number: req.PR})
		}
	}
	return req
}

func ensureRootCycleState(state *CapabilityGraphRefreshState, repo string) *CapabilityGraphRootCycleState {
	norm := strings.ToLower(strings.TrimSpace(repo))
	if state.RootCycles == nil {
		state.RootCycles = make(map[string]*CapabilityGraphRootCycleState)
	}
	rc := state.RootCycles[norm]
	if rc == nil {
		rc = &CapabilityGraphRootCycleState{
			Repository:  norm,
			SeenPages:   make(map[int]bool),
			SeenParents: make(map[string]bool),
			FailedPages: make(map[int]string),
			CachedPages: make(map[int]*CapabilityGraphCachedRootPage),
		}
		state.RootCycles[norm] = rc
	}
	if rc.SeenPages == nil {
		rc.SeenPages = make(map[int]bool)
	}
	if rc.SeenParents == nil {
		rc.SeenParents = make(map[string]bool)
	}
	if rc.FailedPages == nil {
		rc.FailedPages = make(map[int]string)
	}
	if rc.CachedPages == nil {
		rc.CachedPages = make(map[int]*CapabilityGraphCachedRootPage)
	}
	return rc
}

func ensureCachedIssue(
	state *CapabilityGraphRefreshState,
	ref CapabilityGraphRepoIssueRef,
	role string,
	parentRef *CapabilityGraphRepoIssueRef,
	sliceKey string,
	obsAt time.Time,
) *CapabilityGraphCachedIssue {
	if state.CachedIssues == nil {
		state.CachedIssues = make(map[string]*CapabilityGraphCachedIssue)
	}
	key := ref.Normalized().String()
	ci := state.CachedIssues[key]
	if ci == nil {
		var pCopy *CapabilityGraphRepoIssueRef
		if parentRef != nil && parentRef.Valid() {
			n := parentRef.Normalized()
			pCopy = &n
		}
		ci = &CapabilityGraphCachedIssue{
			Ref:                     ref.Normalized(),
			Role:                    role,
			ParentRef:               pCopy,
			SliceKey:                sliceKey,
			Observation:             CapabilityGraphIssueObservation{Issue: Issue{Repository: ref.Repository, Number: ref.Number}},
			ObservedAt:              obsAt,
			CommentPages:            make(map[int]CapabilityGraphCommentPage),
			AssociationPages:        make(map[int][]CapabilityGraphEdge),
			AssociationPageObserved: make(map[int]time.Time),
			AssociationPageETags:    make(map[int]string),
		}
		state.CachedIssues[key] = ci
	}
	if ci.CommentPages == nil {
		ci.CommentPages = make(map[int]CapabilityGraphCommentPage)
	}
	if ci.AssociationPages == nil {
		ci.AssociationPages = make(map[int][]CapabilityGraphEdge)
	}
	if ci.AssociationPageObserved == nil {
		ci.AssociationPageObserved = make(map[int]time.Time)
	}
	if ci.AssociationPageETags == nil {
		ci.AssociationPageETags = make(map[int]string)
	}
	return ci
}

func upsertCachedIssue(
	state *CapabilityGraphRefreshState,
	ref CapabilityGraphRepoIssueRef,
	role string,
	parentRef *CapabilityGraphRepoIssueRef,
	sliceKey string,
	obs CapabilityGraphIssueObservation,
	obsAt time.Time,
	etag string,
) {
	ci := ensureCachedIssue(state, ref, role, parentRef, sliceKey, obsAt)
	ci.Observation = obs
	ci.ObservedAt = obsAt
	if strings.TrimSpace(etag) != "" {
		ci.ETag = strings.TrimSpace(etag)
	}
	if role != "" {
		ci.Role = role
	}
	if parentRef != nil && parentRef.Valid() {
		n := parentRef.Normalized()
		ci.ParentRef = &n
	}
	if sliceKey != "" {
		ci.SliceKey = sliceKey
	}
}

func enqueueIssueLookupIfNeeded(
	state *CapabilityGraphRefreshState,
	ref CapabilityGraphRepoIssueRef,
	role string,
	parentRef *CapabilityGraphRepoIssueRef,
	sliceKey string,
) {
	norm := ref.Normalized()
	if !norm.Valid() {
		return
	}
	etag := ""
	if ci := state.CachedIssues[norm.String()]; ci != nil {
		etag = ci.ETag
	}
	var pCopy *CapabilityGraphRepoIssueRef
	if parentRef != nil && parentRef.Valid() {
		n := parentRef.Normalized()
		pCopy = &n
	}
	enqueueContinuation(state, CapabilityGraphContinuation{
		ID:          issueContinuationID(norm),
		Kind:        CapabilityGraphRequestIssue,
		Repository:  norm.Repository,
		Issue:       norm.Number,
		Role:        role,
		ParentRef:   pCopy,
		SliceKey:    sliceKey,
		IfNoneMatch: etag,
		Source:      issueSource(norm),
	})
}

func enqueuePRLookupIfNeeded(
	state *CapabilityGraphRefreshState,
	ref CapabilityGraphRepoIssueRef,
	parentRef *CapabilityGraphRepoIssueRef,
) {
	norm := ref.Normalized()
	if !norm.Valid() {
		return
	}
	etag := ""
	if cpr := state.CachedPRs[norm.String()]; cpr != nil {
		etag = cpr.ETag
	}
	var pCopy *CapabilityGraphRepoIssueRef
	if parentRef != nil && parentRef.Valid() {
		n := parentRef.Normalized()
		pCopy = &n
	}
	enqueueContinuation(state, CapabilityGraphContinuation{
		ID:          prContinuationID(norm),
		Kind:        CapabilityGraphRequestPullRequest,
		Repository:  norm.Repository,
		PR:          norm.Number,
		ParentRef:   pCopy,
		IfNoneMatch: etag,
		Source:      pullRequestSource(norm),
	})
}

func setPersistentGap(state *CapabilityGraphRefreshState, key string, g CapabilityGraphGap) {
	if state.PersistentGaps == nil {
		state.PersistentGaps = make(map[string]CapabilityGraphGap)
	}
	// Preserve FirstObservedAt if a gap for this key already existed.
	if prev, ok := state.PersistentGaps[key]; ok && prev.FirstObservedAt != nil && !prev.FirstObservedAt.IsZero() {
		g.FirstObservedAt = copyTimePtrUTC(prev.FirstObservedAt)
	}
	state.PersistentGaps[key] = g
}

func clearGapsForParent(state *CapabilityGraphRefreshState, ref CapabilityGraphRepoIssueRef) {
	norm := ref.Normalized()
	for k, g := range state.PersistentGaps {
		if g.Scope != "root" && g.Scope != "global" &&
			strings.EqualFold(g.Repository, norm.Repository) && g.Issue == norm.Number {
			delete(state.PersistentGaps, k)
		}
	}
}

func clearCommentOverrunGaps(state *CapabilityGraphRefreshState, ref CapabilityGraphRepoIssueRef) {
	prefix := fmt.Sprintf("comments:%s:overrun:", ref.Normalized().String())
	for k := range state.PersistentGaps {
		if strings.HasPrefix(k, prefix) {
			delete(state.PersistentGaps, k)
		}
	}
}

func clearAssociationOverrunGaps(state *CapabilityGraphRefreshState, ref CapabilityGraphRepoIssueRef) {
	prefix := fmt.Sprintf("assoc:%s:overrun:", ref.Normalized().String())
	for k := range state.PersistentGaps {
		if strings.HasPrefix(k, prefix) {
			delete(state.PersistentGaps, k)
		}
	}
}

func normalizeUniqueIssueRefs(refs []CapabilityGraphRepoIssueRef, fallbackRepo string) []CapabilityGraphRepoIssueRef {
	seen := make(map[CapabilityGraphRepoIssueRef]bool, len(refs))
	out := make([]CapabilityGraphRepoIssueRef, 0, len(refs))
	for _, r := range refs {
		if strings.TrimSpace(r.Repository) == "" {
			r.Repository = fallbackRepo
		}
		n := r.Normalized()
		if !n.Valid() || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(out[i], out[j]) < 0
	})
	return out
}

func appendUniqueIssueRef(slice []CapabilityGraphRepoIssueRef, ref CapabilityGraphRepoIssueRef) []CapabilityGraphRepoIssueRef {
	n := ref.Normalized()
	for _, existing := range slice {
		if existing.Normalized() == n {
			return slice
		}
	}
	slice = append(slice, n)
	sort.Slice(slice, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(slice[i], slice[j]) < 0
	})
	return slice
}

func deduplicateGraphEdges(edges []CapabilityGraphEdge) []CapabilityGraphEdge {
	type edgeKey struct {
		source string
		repo   string
		issue  int
		prRepo string
		prNum  int
		rcpt   string
	}
	seen := make(map[edgeKey]bool, len(edges))
	out := make([]CapabilityGraphEdge, 0, len(edges))
	for _, e := range edges {
		k := edgeKey{
			source: strings.TrimSpace(e.Source),
			repo:   strings.ToLower(strings.TrimSpace(e.Issue.Repository)),
			issue:  e.Issue.Number,
			prRepo: strings.ToLower(strings.TrimSpace(e.PRRepository)),
			prNum:  e.PRNumber,
			rcpt:   strings.TrimSpace(e.ReceiptID),
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, e)
	}
	return out
}

func computeGenerationObservedAt(state *CapabilityGraphRefreshState, status string, evalNow time.Time) time.Time {
	if status == CapabilityGraphCompletenessComplete || status == CapabilityGraphCompletenessUnavailable {
		return evalNow
	}
	// On partial scans, preserve the oldest retained observation timestamp so
	// stale observations are never masqueraded as freshly proved at evalNow.
	var oldest time.Time
	consider := func(t time.Time) {
		if t.IsZero() {
			return
		}
		u := t.UTC()
		if oldest.IsZero() || u.Before(oldest) {
			oldest = u
		}
	}
	for _, p := range state.ObservedParents {
		if p != nil {
			consider(p.ObservedAt)
		}
	}
	for _, rc := range state.RootCycles {
		if rc == nil {
			continue
		}
		for _, cp := range rc.CachedPages {
			if cp != nil {
				consider(cp.ObservedAt)
			}
		}
	}
	if oldest.IsZero() {
		return evalNow
	}
	return oldest
}

func buildParentSnapshots(
	state *CapabilityGraphRefreshState,
	evalNow time.Time,
	gaps []CapabilityGraphGap,
) []CapabilityGraphObservedParentSnapshot {
	freshnessTTL := time.Duration(state.Policy.FreshnessTTLSeconds) * time.Second
	gapsByParent := make(map[string][]CapabilityGraphGap)
	for _, g := range gaps {
		if g.Scope == "root" || g.Scope == "global" {
			continue
		}
		ref := CapabilityGraphRepoIssueRef{Repository: g.Repository, Number: g.Issue}.Normalized()
		if ref.Valid() {
			gapsByParent[ref.String()] = append(gapsByParent[ref.String()], g)
		}
	}

	out := make([]CapabilityGraphObservedParentSnapshot, 0, len(state.ObservedParents))
	for _, p := range state.ObservedParents {
		if p == nil || !p.Ref.Valid() {
			continue
		}
		norm := p.Ref.Normalized()
		stale := p.ObservedAt.IsZero() || evalNow.Sub(p.ObservedAt.UTC()) > freshnessTTL
		out = append(out, CapabilityGraphObservedParentSnapshot{
			Ref:        norm,
			ObservedAt: p.ObservedAt.UTC(),
			Stale:      stale,
			Gaps:       append([]CapabilityGraphGap(nil), gapsByParent[norm.String()]...),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(out[i].Ref, out[j].Ref) < 0
	})
	return out
}

func sortedParentHoldSnapshots(state *CapabilityGraphRefreshState) []CapabilityGraphHoldLivenessState {
	if len(state.ParentHoldStates) == 0 {
		return nil
	}
	keys := make([]string, 0, len(state.ParentHoldStates))
	for k := range state.ParentHoldStates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]CapabilityGraphHoldLivenessState, 0, len(keys))
	for _, k := range keys {
		if hs := state.ParentHoldStates[k]; hs != nil {
			out = append(out, cloneHoldLivenessState(*hs))
		}
	}
	return out
}

func buildColdStartUnavailableGeneration(state CapabilityGraphRefreshState, evalNow time.Time) CapabilityGraphPublishedGeneration {
	genID := fmt.Sprintf("capgraph-%s-gen-000000", sanitizeGenerationProjectSlug(state.Project))
	src := rootPageSource(1)
	gaps := make([]CapabilityGraphGap, 0, len(state.Repositories))
	for _, repo := range state.Repositories {
		gaps = append(gaps, CapabilityGraphGap{
			Code:            CapabilityGraphGapSourceUnavailable,
			Scope:           "root",
			Repository:      repo,
			Source:          src,
			Message:         "cold start with zero usable capability-graph observations",
			RecoveryAction:  "Complete initial paginated open-parent discovery before scheduling.",
			FirstObservedAt: &evalNow,
		})
	}
	return CapabilityGraphPublishedGeneration{
		Generation: CapabilityGraphGeneration{
			GenerationID: genID,
			Project:      state.Project,
			ObservedAt:   evalNow,
			Completeness: CapabilityGraphCompleteness{
				Status:             CapabilityGraphCompletenessUnavailable,
				CountsObservedOnly: true,
				MissingSources:     []string{src},
				Gaps:               gaps,
			},
			Provenance: CapabilityGraphProvenance{
				Source:           CapabilityGraphProvenanceSource,
				ArtifactRef:      genID,
				ObservedAt:       evalNow,
				FreshnessSeconds: 0,
			},
		},
		SchedulerStatus:         SchedulerStatusCapabilityEligibilityUnknown,
		RootEnumerationComplete: false,
		ObservedParentCount:     0,
		KnownTotalParents:       nil,
		CountsObservedOnly:      true,
		Parents:                 []CapabilityGraphObservedParentSnapshot{},
		HoldLiveness:            cloneHoldLivenessState(state.HoldState),
	}
}

func sortCapabilityGraphGaps(gaps []CapabilityGraphGap) {
	sort.Slice(gaps, func(i, j int) bool {
		if gaps[i].Scope != gaps[j].Scope {
			return gaps[i].Scope < gaps[j].Scope
		}
		if gaps[i].Repository != gaps[j].Repository {
			return gaps[i].Repository < gaps[j].Repository
		}
		if gaps[i].Issue != gaps[j].Issue {
			return gaps[i].Issue < gaps[j].Issue
		}
		if gaps[i].Code != gaps[j].Code {
			return gaps[i].Code < gaps[j].Code
		}
		if gaps[i].Source != gaps[j].Source {
			return gaps[i].Source < gaps[j].Source
		}
		return gaps[i].SliceKey < gaps[j].SliceKey
	})
}

func uniqueGapCodes(gaps []CapabilityGraphGap) []string {
	seen := make(map[string]bool, len(gaps))
	out := make([]string, 0, len(gaps))
	for _, g := range gaps {
		c := strings.TrimSpace(g.Code)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func mergeSortedUniqueStrings(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, s := range a {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range b {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func cloneRefreshState(s CapabilityGraphRefreshState) CapabilityGraphRefreshState {
	// Deterministic JSON deep copy guarantees pure state transitions and also
	// exercises JSON persistence symmetry on every call.
	raw, err := json.Marshal(s)
	if err != nil {
		return s
	}
	var out CapabilityGraphRefreshState
	if err := json.Unmarshal(raw, &out); err != nil {
		return s
	}
	if out.RootCycles == nil {
		out.RootCycles = make(map[string]*CapabilityGraphRootCycleState)
	}
	if out.ObservedParents == nil {
		out.ObservedParents = make(map[string]*CapabilityGraphCachedParent)
	}
	if out.CachedIssues == nil {
		out.CachedIssues = make(map[string]*CapabilityGraphCachedIssue)
	}
	if out.CachedPRs == nil {
		out.CachedPRs = make(map[string]*CapabilityGraphCachedPR)
	}
	if out.PersistentGaps == nil {
		out.PersistentGaps = make(map[string]CapabilityGraphGap)
	}
	if out.ParentHoldStates == nil {
		out.ParentHoldStates = make(map[string]*CapabilityGraphHoldLivenessState)
	}
	return out
}

func clonePublishedGeneration(p CapabilityGraphPublishedGeneration) CapabilityGraphPublishedGeneration {
	raw, err := json.Marshal(p)
	if err != nil {
		return p
	}
	var out CapabilityGraphPublishedGeneration
	if err := json.Unmarshal(raw, &out); err != nil {
		return p
	}
	return out
}

func cloneHoldLivenessState(h CapabilityGraphHoldLivenessState) CapabilityGraphHoldLivenessState {
	cp := h
	cp.FirstGapAt = copyTimePtrUTC(h.FirstGapAt)
	cp.NextEligibleExemptAt = copyTimePtrUTC(h.NextEligibleExemptAt)
	if len(h.LastGapCodes) > 0 {
		cp.LastGapCodes = append([]string(nil), h.LastGapCodes...)
	}
	if h.Incident != nil {
		inc := cloneEscalationIncident(*h.Incident)
		cp.Incident = &inc
	}
	return cp
}

func cloneEscalationIncident(inc CapabilityGraphEscalationIncident) CapabilityGraphEscalationIncident {
	cp := inc
	cp.OpenedAt = copyTimePtrUTC(inc.OpenedAt)
	cp.ResolvedAt = copyTimePtrUTC(inc.ResolvedAt)
	cp.NextRetryAfter = copyTimePtrUTC(inc.NextRetryAfter)
	if len(inc.ObservedGapCodes) > 0 {
		cp.ObservedGapCodes = append([]string(nil), inc.ObservedGapCodes...)
	}
	return cp
}
