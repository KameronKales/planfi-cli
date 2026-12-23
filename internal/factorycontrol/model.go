package factorycontrol

import "time"

// Snapshot captures the repository state needed to make a deterministic
// factory scheduling and circuit-breaker decision.
type Snapshot struct {
	Repository   string        `json:"repository"`
	GeneratedAt  time.Time     `json:"generated_at,omitempty"`
	MainRuns     []WorkflowRun `json:"main_runs"`
	Issues       []Issue       `json:"issues"`
	PullRequests []PullRequest `json:"pull_requests"`
}

// WorkflowRun describes a GitHub Actions run on the default branch.
type WorkflowRun struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Path       string    `json:"path,omitempty"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	HeadSHA    string    `json:"head_sha,omitempty"`
	HTMLURL    string    `json:"html_url,omitempty"`
	CreatedAt  time.Time `json:"created_at,omitempty"`
}

// Issue describes a factory-tracked GitHub issue.
type Issue struct {
	Number                int                  `json:"number"`
	Title                 string               `json:"title"`
	Body                  string               `json:"body,omitempty"`
	State                 string               `json:"state"`
	Author                string               `json:"author,omitempty"`
	AuthorAssociation     string               `json:"author_association,omitempty"`
	Labels                []string             `json:"labels"`
	Domains               []string             `json:"domains,omitempty"`
	Attempts              int                  `json:"attempts,omitempty"`
	ParentIssue           int                  `json:"parent_issue,omitempty"`
	SubIssues             []int                `json:"sub_issues,omitempty"`
	Capability            *CapabilityMeta      `json:"capability,omitempty"`
	Slice                 *SliceMeta           `json:"slice,omitempty"`
	ScopeAssessment       *ScopeAssessment     `json:"scope_assessment,omitempty"`
	Decomposition         *DecompositionPlan   `json:"decomposition,omitempty"`
	CompletenessReports   []CompletenessReport `json:"completeness_reports,omitempty"`
	WorkerTokens          int                  `json:"worker_tokens,omitempty"`
	WorkerDurationSeconds int                  `json:"worker_duration_seconds,omitempty"`
	CreatedAt             time.Time            `json:"created_at,omitempty"`
	UpdatedAt             time.Time            `json:"updated_at,omitempty"`
	ClosedAt              *time.Time           `json:"closed_at,omitempty"`
	Comments              []Comment            `json:"comments,omitempty"`
	Events                []IssueEvent         `json:"events,omitempty"`
}

// Comment describes an issue comment.
type Comment struct {
	ID                int64     `json:"id,omitempty"`
	Author            string    `json:"author,omitempty"`
	AuthorAssociation string    `json:"author_association,omitempty"`
	Body              string    `json:"body"`
	CreatedAt         time.Time `json:"created_at,omitempty"`
}

// IssueEvent describes a label transition on an issue.
type IssueEvent struct {
	Event     string    `json:"event"`
	Label     string    `json:"label,omitempty"`
	CreatedAt time.Time `json:"created_at,omitempty"`
}

// PullRequest describes an open or recently closed pull request.
type PullRequest struct {
	Number            int             `json:"number"`
	Title             string          `json:"title"`
	Body              string          `json:"body,omitempty"`
	State             string          `json:"state"`
	Merged            bool            `json:"merged,omitempty"`
	Author            string          `json:"author,omitempty"`
	AuthorAssociation string          `json:"author_association,omitempty"`
	HeadRef           string          `json:"head_ref,omitempty"`
	HeadSHA           string          `json:"head_sha,omitempty"`
	HeadRepoFullName  string          `json:"head_repo_full_name,omitempty"`
	BaseRef           string          `json:"base_ref,omitempty"`
	BaseRepoFullName  string          `json:"base_repo_full_name,omitempty"`
	HTMLURL           string          `json:"html_url,omitempty"`
	LinkedIssues      []int           `json:"linked_issues,omitempty"`
	ChangedFiles      []string        `json:"changed_files,omitempty"`
	FirstPassCI       *bool           `json:"first_pass_ci,omitempty"`
	Retries           int             `json:"retries,omitempty"`
	FailureCause      string          `json:"failure_cause,omitempty"`
	CheckRuns         []CheckRun      `json:"check_runs,omitempty"`
	Reviews           []ReviewComment `json:"reviews,omitempty"`
	CreatedAt         time.Time       `json:"created_at,omitempty"`
	MergedAt          *time.Time      `json:"merged_at,omitempty"`
	ClosedAt          *time.Time      `json:"closed_at,omitempty"`
}

// CheckRun describes a GitHub Actions check run or job result on a PR commit.
type CheckRun struct {
	Name       string   `json:"name"`
	Step       string   `json:"step,omitempty"`
	Conclusion string   `json:"conclusion"`
	HeadSHA    string   `json:"head_sha,omitempty"`
	ErrorLines []string `json:"error_lines,omitempty"`
	RawLog     string   `json:"raw_log,omitempty"`
}

// ReviewComment describes a PR review or structured planfi-pr-reviewer comment.
type ReviewComment struct {
	ID                int64             `json:"id,omitempty"`
	Author            string            `json:"author,omitempty"`
	AuthorAssociation string            `json:"author_association,omitempty"`
	Verdict           string            `json:"verdict,omitempty"`
	HeadSHA           string            `json:"head_sha,omitempty"`
	Body              string            `json:"body,omitempty"`
	Findings          []BlockingFinding `json:"findings,omitempty"`
	CreatedAt         time.Time         `json:"created_at,omitempty"`
}

// BlockingFinding is a structured reviewer rejection item.
type BlockingFinding struct {
	File        string `json:"file,omitempty"`
	Line        int    `json:"line,omitempty"`
	FailureMode string `json:"failure_mode"`
	MinimalFix  string `json:"minimal_fix,omitempty"`
}

// AttemptSummary captures a compact, bounded record of one prior attempt.
type AttemptSummary struct {
	Attempt          int               `json:"attempt"`
	PRNumber         int               `json:"pr_number"`
	HeadSHA          string            `json:"head_sha,omitempty"`
	Branch           string            `json:"branch,omitempty"`
	FailedJobs       []string          `json:"failed_jobs,omitempty"`
	ErrorLines       []string          `json:"error_lines,omitempty"`
	ReviewerVerdict  string            `json:"reviewer_verdict,omitempty"`
	BlockingFindings []BlockingFinding `json:"blocking_findings,omitempty"`
}

// FailureBrief is the bounded handoff summary for retry dispatches.
type FailureBrief struct {
	IssueNumber            int              `json:"issue_number"`
	AttemptCount           int              `json:"attempt_count"`
	BriefBytes             int              `json:"brief_bytes"`
	RepeatedFailureClasses []string         `json:"repeated_failure_classes,omitempty"`
	PriorAttempts          []AttemptSummary `json:"prior_attempts"`
	Markdown               string           `json:"markdown,omitempty"`
}

// Config tunes control-plane limits and target ratios.
type Config struct {
	MaxAttempts                  int                `json:"max_attempts"`
	WorkMixWindow                int                `json:"work_mix_window"`
	MetricsWindow                int                `json:"metrics_window"`
	TargetMix                    map[string]float64 `json:"target_mix"`
	ContentionFiles              []string           `json:"contention_files"`
	EnableCapabilities           bool               `json:"enable_capabilities,omitempty"`
	DisableArchitectureApproval  bool               `json:"disable_architecture_approval,omitempty"`
	MaxArchReviewAttempts        int                `json:"max_arch_review_attempts,omitempty"`
	ADRRootDir                   string             `json:"adr_root_dir,omitempty"`
	MaxVerificationAttempts      int                `json:"max_verification_attempts,omitempty"`
	MaxFollowUpSlices            int                `json:"max_follow_up_slices,omitempty"`
	MaxCapabilityExecutions      int                `json:"max_capability_executions,omitempty"`
	MaxCapabilityDurationSeconds int                `json:"max_capability_duration_seconds,omitempty"`
}

// DefaultConfig returns the standard 60/20/20 PlanFi factory configuration.
func DefaultConfig() Config {
	return Config{
		MaxAttempts:   3,
		WorkMixWindow: 10,
		MetricsWindow: 20,
		TargetMix: map[string]float64{
			"feature": 0.60,
			"dx":      0.20,
			"hygiene": 0.20,
		},
		ContentionFiles: []string{
			"cli/ops.go",
			"cli/ops_schema.go",
		},
		EnableCapabilities:           false,
		DisableArchitectureApproval:  false,
		MaxArchReviewAttempts:        DefaultMaxArchReviewAttempts,
		MaxVerificationAttempts:      3,
		MaxFollowUpSlices:            5,
		MaxCapabilityExecutions:      25,
		MaxCapabilityDurationSeconds: 0,
	}
}

// Decision is the machine-readable output of evaluating a Snapshot.
type Decision struct {
	Repository            string               `json:"repository"`
	CircuitBreaker        string               `json:"circuit_breaker"`
	CircuitBreakerReasons []string             `json:"circuit_breaker_reasons,omitempty"`
	MainGreen             bool                 `json:"main_green"`
	Action                string               `json:"action"`
	SelectedIssue         *SelectedIssue       `json:"selected_issue,omitempty"`
	WorkMix               WorkMixSummary       `json:"work_mix"`
	ActiveDomains         []string             `json:"active_domains,omitempty"`
	ContentionLocks       []ContentionLock     `json:"contention_locks,omitempty"`
	Capabilities          []CapabilityStatus   `json:"capabilities,omitempty"`
	CapabilitySummary     *CapabilityTelemetry `json:"capability_summary,omitempty"`
	Blocked               []BlockedIssue       `json:"blocked,omitempty"`
	Escalations           []Escalation         `json:"escalations,omitempty"`
	Metrics               Metrics              `json:"metrics"`
}

// SelectedIssue describes the next ticket selected for dispatch or resume.
type SelectedIssue struct {
	Number        int      `json:"number"`
	Title         string   `json:"title"`
	Stage         string   `json:"stage"`
	MixBucket     string   `json:"mix_bucket,omitempty"`
	Domains       []string `json:"domains,omitempty"`
	ExistingPR    int      `json:"existing_pr,omitempty"`
	ResumeBranch  string   `json:"resume_branch,omitempty"`
	HumanDecision string   `json:"human_decision,omitempty"`
	DispatchBrief string   `json:"dispatch_brief,omitempty"`
}

// WorkMixSummary reports actual vs target 60/20/20 ratios over the rolling window.
type WorkMixSummary struct {
	Window          int                `json:"window"`
	SampleSize      int                `json:"sample_size"`
	Counts          map[string]int     `json:"counts"`
	ActualRatios    map[string]float64 `json:"actual_ratios"`
	TargetRatios    map[string]float64 `json:"target_ratios"`
	Deficits        map[string]float64 `json:"deficits"`
	PreferredBucket string             `json:"preferred_bucket"`
}

// ContentionLock records a high-contention file currently modified by open PRs.
type ContentionLock struct {
	File string `json:"file"`
	PRs  []int  `json:"prs"`
}

// BlockedIssue records an eligible-stage issue held back by a control-plane guard.
type BlockedIssue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

// Escalation records an issue that cannot be dispatched autonomously.
type Escalation struct {
	Number   int    `json:"number"`
	Title    string `json:"title"`
	Reason   string `json:"reason"`
	Attempts int    `json:"attempts,omitempty"`
}

// Metrics holds the factory health telemetry gauges/counters.
type Metrics struct {
	CircuitBreakerOpen         int                `json:"planfi_factory_circuit_breaker_open"`
	MainGreen                  int                `json:"planfi_factory_main_green"`
	FirstPassCIRatio           float64            `json:"planfi_factory_first_pass_ci_ratio"`
	RetriesToMergeAvg          float64            `json:"planfi_factory_retries_to_merge_avg"`
	RetryRepeatFailureTotal    int                `json:"planfi_factory_retry_repeat_failure_total"`
	WorkMixRatio               map[string]float64 `json:"planfi_factory_work_mix_ratio"`
	OpenIssues                 map[string]int     `json:"planfi_factory_open_issues"`
	CapabilitiesActive         int                `json:"planfi_factory_capabilities_active,omitempty"`
	CapabilitiesVerifiedTotal  int                `json:"planfi_factory_capabilities_verified_total,omitempty"`
	CapabilityChildrenRunnable int                `json:"planfi_factory_capability_children_runnable,omitempty"`
	CapabilityChildrenBlocked  int                `json:"planfi_factory_capability_children_blocked,omitempty"`
	CapabilityBlockingGaps     int                `json:"planfi_factory_capability_blocking_gaps,omitempty"`
	CapabilityCorrectiveSlices int                `json:"planfi_factory_capability_corrective_slices_total,omitempty"`
	CapabilityTokensTotal      int                `json:"planfi_factory_capability_tokens_total,omitempty"`
	CapabilityDurationSeconds  int                `json:"planfi_factory_capability_duration_seconds_total,omitempty"`
}
