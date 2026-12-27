package factorycontrol

import "time"

// Canonical schema identifiers and defaults for architectural rework, contract
// churn, and gate-latency telemetry (ADR-0003).
const (
	FactoryArchMetricsSchemaV1             = "factory-arch-metrics/v1"
	FactoryGitContractWindowSchemaV1       = "factory-git-contract-window/v1"
	FactoryStructuralDuplicateScanSchemaV1 = "factory-structural-duplicate-scan/v1"
	ArchMetricsGoldenCorpusSchemaV1        = "arch-metrics-golden-corpus/v1"

	DefaultArchMetricsWindowDays = 30
	DefaultGitContractMaxCommits = 500
	MaxGitContractMaxCommits     = 5000

	ShippedAnchorSourceExplicitRef                 = "explicit_ref"
	ShippedAnchorSourceLatestReleaseTagBeforeSince = "latest_release_tag_before_since"
	ShippedAnchorSourceWindowStartParent           = "window_start_parent"
	ShippedAnchorSourceEmptyRepo                   = "empty_repo"
)

// ArchMetricsOptions configures pure, read-only EvaluateArchMetrics execution.
type ArchMetricsOptions struct {
	Since                   time.Time
	Until                   time.Time
	WindowDays              int
	GitContractWindow       *GitContractWindow
	StructuralDuplicateScan *StructuralDuplicateScan
	ControllerExport        *ControllerObservationExport
}

// ArchMetricsWindow defines the inclusive UTC evaluation window and duration in days.
type ArchMetricsWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	Days  int       `json:"days"`
}

// ArchMetricsReport is the canonical factory-arch-metrics/v1 document.
type ArchMetricsReport struct {
	Schema                 string              `json:"schema"`
	DryRun                 bool                `json:"dry_run"`
	Repository             string              `json:"repository"`
	Window                 ArchMetricsWindow   `json:"window"`
	EvidenceStatus         string              `json:"evidence_status"`
	MissingEvidence        []string            `json:"missing_evidence"`
	IgnoredUntrustedEvents int                 `json:"ignored_untrusted_events"`
	Outcomes               ArchMetricsOutcomes `json:"outcomes"`
}

// ArchMetricsOutcomes groups all 6 architectural governance outcome measurements.
type ArchMetricsOutcomes struct {
	PostSpecRedesigns      PostSpecRedesignsOutcome      `json:"post_spec_redesigns"`
	SupersededSlices       SupersededSlicesOutcome       `json:"superseded_slices"`
	PublicContractChurn    PublicContractChurnOutcome    `json:"public_contract_churn"`
	DuplicatePrimitives    DuplicatePrimitivesOutcome    `json:"duplicate_primitives"`
	ArchCorrectiveWork     ArchCorrectiveWorkOutcome     `json:"arch_corrective_work"`
	GateLatencyAndOverhead GateLatencyAndOverheadOutcome `json:"gate_latency_and_overhead"`
}

// PostSpecRedesignSignals breaks down per-issue deduplicated redesign counts by signal.
// Fields serialize as JSON null when post_spec_redesigns is indeterminate.
type PostSpecRedesignSignals struct {
	ArchReviewRevise     *int `json:"arch_review_revise"`
	StageReturnToSpec    *int `json:"stage_return_to_spec"`
	EscalationReplanSpec *int `json:"escalation_replan_spec"`
	PostLockDigestChurn  *int `json:"post_lock_digest_churn"`
}

// PostSpecRedesignsOutcome measures post-spec-lock architectural redesign activity.
type PostSpecRedesignsOutcome struct {
	EvidenceStatus              string                  `json:"evidence_status"`
	MissingEvidence             []string                `json:"missing_evidence"`
	TotalCount                  *int                    `json:"total_count"`
	BySignal                    PostSpecRedesignSignals `json:"by_signal"`
	AffectedIssuesCount         *int                    `json:"affected_issues_count"`
	SpecLockedIssuesDenominator *int                    `json:"spec_locked_issues_denominator"`
	RedesignRate                *float64                `json:"redesign_rate"`
}

// SupersededSlicesOutcome measures superseded PRs and slices closed without merge,
// excluding fork/cross-repo PRs and infra_or_quota_transient closures.
type SupersededSlicesOutcome struct {
	EvidenceStatus             string   `json:"evidence_status"`
	MissingEvidence            []string `json:"missing_evidence"`
	SupersededPRsCount         *int     `json:"superseded_prs_count"`
	SupersededSlicesCount      *int     `json:"superseded_slices_count"`
	CompletedSlicesDenominator *int     `json:"completed_slices_denominator"`
	SupersededRate             *float64 `json:"superseded_rate"`
	ExcludedTransientPRsCount  *int     `json:"excluded_transient_prs_count"`
}

// PublicContractChurnOutcome separates healthy additive public ops/migrations
// from post-ship contract modifications, deprecations, and migration rework.
type PublicContractChurnOutcome struct {
	EvidenceStatus              string   `json:"evidence_status"`
	MissingEvidence             []string `json:"missing_evidence"`
	ShippedAnchorRef            string   `json:"shipped_anchor_ref,omitempty"`
	ShippedAnchorSHA            string   `json:"shipped_anchor_sha,omitempty"`
	ShippedAnchorSource         string   `json:"shipped_anchor_source,omitempty"`
	CommitsAnalyzed             *int     `json:"commits_analyzed"`
	CommitsTruncated            bool     `json:"commits_truncated"`
	AdditiveOpsCount            *int     `json:"additive_ops_count"`
	ModifiedShippedOpsCount     *int     `json:"modified_shipped_ops_count"`
	DeprecatedOpsAddedCount     *int     `json:"deprecated_ops_added_count"`
	MigrationReworkCommitsCount *int     `json:"migration_rework_commits_count"`
	RenameOnlyOpsMovesCount     *int     `json:"rename_only_ops_moves_count"`
	ADRRevisionsCount           *int     `json:"adr_revisions_count"`
	ContractChurnRatio          *float64 `json:"contract_churn_ratio"`
}

// DuplicatePrimitivesOutcome tracks count-only longitudinal structural duplicate signals.
type DuplicatePrimitivesOutcome struct {
	EvidenceStatus                   string   `json:"evidence_status"`
	MissingEvidence                  []string `json:"missing_evidence"`
	DeprecatedOpAliasesCount         *int     `json:"deprecated_op_aliases_count"`
	BannedPatternDeclarationsCount   *int     `json:"banned_pattern_declarations_count"`
	DuplicateOpNamesCount            *int     `json:"duplicate_op_names_count"`
	TrackedCohesionRemediationsCount *int     `json:"tracked_cohesion_remediations_count"`
}

// ArchCorrectiveWorkOutcome separates verified architectural corrective slices
// and disjoint trusted remediation issues from routine bug/CI/AC fixes.
type ArchCorrectiveWorkOutcome struct {
	EvidenceStatus                string   `json:"evidence_status"`
	MissingEvidence               []string `json:"missing_evidence"`
	ArchCorrectiveSlicesCount     *int     `json:"arch_corrective_slices_count"`
	ArchRemediationIssuesCount    *int     `json:"arch_remediation_issues_count"`
	TotalArchCorrectiveItemsCount *int     `json:"total_arch_corrective_items_count"`
	TotalCorrectiveSlicesCount    *int     `json:"total_corrective_slices_count"`
	ArchCorrectiveShare           *float64 `json:"arch_corrective_share"`
	MarkerOnlyArchCorrectiveShare *float64 `json:"marker_only_arch_corrective_share"`
	ADRInvariantGapCount          *int     `json:"adr_invariant_gap_count"`
	ExcludedRoutineBugFixesCount  *int     `json:"excluded_routine_bug_fixes_count"`
}

// GateLatencyQuantiles holds deterministic R-7 quantiles for one gate stage.
type GateLatencyQuantiles struct {
	EvidenceStatus          string   `json:"evidence_status"`
	MissingEvidence         []string `json:"missing_evidence"`
	SampleCount             *int     `json:"sample_count"`
	InProgressCount         *int     `json:"in_progress_count"`
	IgnoredInvalidIntervals int      `json:"ignored_invalid_intervals"`
	MedianSeconds           *float64 `json:"median_seconds"`
	P95Seconds              *float64 `json:"p95_seconds"`
	MaxSeconds              *float64 `json:"max_seconds"`
}

// GateLatencyAndOverheadOutcome pairs gate dwell latency quantiles with
// ADR-0000 Reconsideration Trigger #3 counter-metrics.
type GateLatencyAndOverheadOutcome struct {
	EvidenceStatus                 string               `json:"evidence_status"`
	MissingEvidence                []string             `json:"missing_evidence"`
	ArchReviewDwellSeconds         GateLatencyQuantiles `json:"arch_review_dwell_seconds"`
	VerifyDwellSeconds             GateLatencyQuantiles `json:"verify_dwell_seconds"`
	ControllerQueueWaitSeconds     GateLatencyQuantiles `json:"controller_queue_wait_seconds"`
	ArchGateTriggeredCount         *int                 `json:"arch_gate_triggered_count"`
	ArchGateExemptionCount         *int                 `json:"arch_gate_exemption_count"`
	SpecEvaluatedIssuesDenominator *int                 `json:"spec_evaluated_issues_denominator"`
	ArchGateTriggerRate            *float64             `json:"arch_gate_trigger_rate"`
	LowRiskRoutineTriggerCount     *int                 `json:"low_risk_routine_trigger_count"`
	LowRiskRoutineTriggerRate      *float64             `json:"low_risk_routine_trigger_rate"`
}

// GitContractWindowOptions configures bounded local-Git contract churn collection.
// Path fields default to PlanFi's canonical layout and may be overridden by forks/downstream repos.
type GitContractWindowOptions struct {
	Since            time.Time
	Until            time.Time
	MaxCommits       int    // 1..5000, default 500
	ShippedAnchorRef string // optional explicit git ref/SHA; empty => deterministic auto-resolution
	OpsDir           string // default: "cli"
	OpsFilePattern   string // default: "ops*.go" (excluding *_test.go)
	MigrationsDir    string // default: "internal/storage"
	MigrationFileRe  string // default: `^\d{3}\.sql$`
	ADRDir           string // default: "docs/adr"
}

// OpContractSignature is the file-path-independent canonical AST signature of a registered op.
type OpContractSignature struct {
	Name        string `json:"name"`
	Domain      string `json:"domain"`
	RequestType string `json:"request_type"`
	ResultType  string `json:"result_type"`
	Access      string `json:"access"`
	Deprecated  bool   `json:"deprecated"`
	Replacement string `json:"replacement,omitempty"`
}

// GitContractCommitSummary captures privacy-safe structured contract deltas for one commit.
// Author emails, commit message prose, and raw diffs are intentionally excluded.
type GitContractCommitSummary struct {
	SHA                string    `json:"sha"`
	CommittedAt        time.Time `json:"committed_at"`
	AddedOps           []string  `json:"added_ops,omitempty"`
	ModifiedShippedOps []string  `json:"modified_shipped_ops,omitempty"`
	DeprecatedOpsAdded []string  `json:"deprecated_ops_added,omitempty"`
	ReworkedMigrations []string  `json:"reworked_migrations,omitempty"`
	RevisedADRs        []string  `json:"revised_adrs,omitempty"`
	RenameOnlyOpsMove  bool      `json:"rename_only_ops_move,omitempty"`
}

// GitContractWindow is the portable, privacy-safe factory-git-contract-window/v1 payload.
type GitContractWindow struct {
	Schema                      string                         `json:"schema"`
	Window                      ArchMetricsWindow              `json:"window"`
	ShippedAnchorRef            string                         `json:"shipped_anchor_ref,omitempty"`
	ShippedAnchorSHA            string                         `json:"shipped_anchor_sha,omitempty"`
	ShippedAnchorSource         string                         `json:"shipped_anchor_source"`
	MaxCommits                  int                            `json:"max_commits"`
	CommitsAnalyzed             int                            `json:"commits_analyzed"`
	CommitsTruncated            bool                           `json:"commits_truncated"`
	ShippedOps                  map[string]OpContractSignature `json:"shipped_ops,omitempty"`
	ShippedMigrations           map[string]string              `json:"shipped_migrations,omitempty"`
	Commits                     []GitContractCommitSummary     `json:"commits,omitempty"`
	AdditiveOpsCount            int                            `json:"additive_ops_count"`
	ModifiedShippedOpsCount     int                            `json:"modified_shipped_ops_count"`
	DeprecatedOpsAddedCount     int                            `json:"deprecated_ops_added_count"`
	MigrationReworkCommitsCount int                            `json:"migration_rework_commits_count"`
	RenameOnlyOpsMovesCount     int                            `json:"rename_only_ops_moves_count"`
	ADRRevisionsCount           int                            `json:"adr_revisions_count"`
}

// StructuralDuplicateScanOptions configures count-only Go AST duplicate-primitive scanning.
type StructuralDuplicateScanOptions struct {
	OpsDir            string // default: "cli"
	OpsFilePattern    string // default: "ops*.go" (excluding *_test.go)
	PlanningDir       string // default: "planning"
	BannedDeclPattern string // default: `(?i)^pre[a-z0-9_]*overalldigest$`
}

// StructuralDuplicateScan is the portable factory-structural-duplicate-scan/v1 payload.
type StructuralDuplicateScan struct {
	Schema                           string   `json:"schema"`
	DeprecatedOpAliasesCount         int      `json:"deprecated_op_aliases_count"`
	BannedPatternDeclarationsCount   int      `json:"banned_pattern_declarations_count"`
	DuplicateOpNamesCount            int      `json:"duplicate_op_names_count"`
	TrackedCohesionRemediationsCount int      `json:"tracked_cohesion_remediations_count"`
	DeprecatedOpAliases              []string `json:"deprecated_op_aliases,omitempty"`
	DuplicateOpNames                 []string `json:"duplicate_op_names,omitempty"`
	BannedPatternDeclarations        []string `json:"banned_pattern_declarations,omitempty"`
	CohesionIDs                      []string `json:"cohesion_ids,omitempty"`
}

// ArchMetricsGoldenFixtureInput wraps a portable offline architectural metrics
// replay case for golden corpus parity and CLI --fixture execution.
type ArchMetricsGoldenFixtureInput struct {
	Schema                  string                       `json:"schema"`
	Fixture                 string                       `json:"fixture"`
	Description             string                       `json:"description,omitempty"`
	Since                   *time.Time                   `json:"since,omitempty"`
	Until                   *time.Time                   `json:"until,omitempty"`
	WindowDays              int                          `json:"window_days,omitempty"`
	Snapshot                Snapshot                     `json:"snapshot"`
	GitContractWindow       *GitContractWindow           `json:"git_contract_window,omitempty"`
	StructuralDuplicateScan *StructuralDuplicateScan     `json:"structural_duplicate_scan,omitempty"`
	ControllerExport        *ControllerObservationExport `json:"controller_export,omitempty"`
}

func float64Ptr(v float64) *float64 {
	return &v
}
