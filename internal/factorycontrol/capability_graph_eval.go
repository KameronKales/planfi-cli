package factorycontrol

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Scheduling entry points, dispatch actions, job statuses, and defaults for
// pure capability-graph/v1 evaluation and restart-safe dispatch reconciliation
// (ADR-0005 INV-0005-01, INV-0005-02, INV-0005-05, INV-0005-06).
const (
	CapabilityStageVerify = "verify"

	CapabilityScheduleEntryOrdinaryStage2 = "stage2_drain"
	CapabilityScheduleEntryPriorityP0     = "priority_p0_drain"
	CapabilityScheduleEntryManualVerify   = "manual_stage_verify"

	CapabilityDispatchActionDispatchVerify  = "dispatch_verify"
	CapabilityDispatchActionRecoverExisting = "recover_existing"
	CapabilityDispatchActionHoldVisible     = "hold_visible"
	CapabilityDispatchActionAlreadyVerified = "already_verified"
	CapabilityDispatchActionNotReady        = "not_ready"

	CapabilityJobStatusPending   = "pending"
	CapabilityJobStatusRunning   = "running"
	CapabilityJobStatusSucceeded = "succeeded"
	CapabilityJobStatusFailed    = "failed"
	CapabilityJobStatusUnknown   = "unknown"

	DefaultCapabilityDispatchReservationLeaseSeconds = 60
)

// ErrInvalidCapabilityGraphInput is returned when a CapabilityGraphInput or
// dispatch reconciliation input violates capability-graph/v1 contract rules.
var ErrInvalidCapabilityGraphInput = errors.New("invalid capability graph input")

// CapabilityGraphVerifierCandidate describes an eligible verifier principal and
// independence group for independent StageVerify assignment.
type CapabilityGraphVerifierCandidate struct {
	Principal         string `json:"principal"`
	ModelFamily       string `json:"model_family,omitempty"`
	IndependenceGroup string `json:"independence_group,omitempty"`
}

// CapabilityGraphEvalOptions configures optional evidence, architecture,
// refresh-state, verifier-independence, retry-budget, and scheduling parameters
// for EvaluateCapabilityGraphWithOptions.
type CapabilityGraphEvalOptions struct {
	EvidenceOptions         CapabilityGraphEvidenceOptions
	Config                  *Config
	RetryPolicy             *WorkItemRetryPolicy
	RefreshState            *CapabilityGraphRefreshState
	GlobalGates             *CapabilityGraphGlobalGates
	AvailableVerifiers      []CapabilityGraphVerifierCandidate
	BuilderGroupsByParent   map[CapabilityGraphRepoIssueRef][]string
	CooldownUntilByParent   map[CapabilityGraphRepoIssueRef]time.Time
	MaxConcurrentVerifyJobs int
	EntryPoint              string
	KnownSecrets            []string
}

// CapabilityGraphScheduleOptions configures uniform evidence-gated scheduling
// and restart-safe dispatch reconciliation across ordinary Stage 2 drain,
// priority:p0 drain, and manual stage:verify entry points.
type CapabilityGraphScheduleOptions struct {
	EntryPoint                 string                                    `json:"entry_point,omitempty"`
	Config                     *Config                                   `json:"config,omitempty"`
	RetryPolicy                *WorkItemRetryPolicy                      `json:"retry_policy,omitempty"`
	GlobalGates                *CapabilityGraphGlobalGates               `json:"global_gates,omitempty"`
	AvailableVerifiers         []CapabilityGraphVerifierCandidate        `json:"available_verifiers,omitempty"`
	BuilderGroupsByParent      map[CapabilityGraphRepoIssueRef][]string  `json:"-"`
	CooldownUntilByParent      map[CapabilityGraphRepoIssueRef]time.Time `json:"-"`
	MaxConcurrentVerifyJobs    int                                       `json:"max_concurrent_verify_jobs,omitempty"`
	ActiveVerifyJobs           int                                       `json:"active_verify_jobs,omitempty"`
	ReservationLeaseSeconds    int                                       `json:"reservation_lease_seconds,omitempty"`
	ReconcileStaleReservations bool                                      `json:"reconcile_stale_reservations,omitempty"`
	KnownSecrets               []string                                  `json:"-"`
}

// CapabilityDispatchJobRecord represents an observed job in the controller job
// store bound to an ADR-0004 WorkItemKey and exact capability closure_digest.
type CapabilityDispatchJobRecord struct {
	JobID         string      `json:"job_id"`
	Key           WorkItemKey `json:"key"`
	ClosureDigest string      `json:"closure_digest"`
	DispatchKey   string      `json:"dispatch_key,omitempty"`
	Status        string      `json:"status"`
	GenerationID  string      `json:"generation_id,omitempty"`
	SubmittedAt   *time.Time  `json:"submitted_at,omitempty"`
	CompletedAt   *time.Time  `json:"completed_at,omitempty"`
	Verifier      string      `json:"verifier,omitempty"`
	VerifierGroup string      `json:"verifier_group,omitempty"`
}

// CapabilityDispatchReconcileInput supplies the evaluated capability graph,
// optional original input (for labels, PR authors, and controller export),
// durable persisted dispatch receipts, observed job store state, and scheduling
// options for one atomic ReconcileCapabilityDispatch pass.
type CapabilityDispatchReconcileInput struct {
	Result           CapabilityGraphResult            `json:"result"`
	Input            *CapabilityGraphInput            `json:"input,omitempty"`
	ExistingReceipts []CapabilityGraphDispatchReceipt `json:"existing_receipts,omitempty"`
	JobStore         []CapabilityDispatchJobRecord    `json:"job_store,omitempty"`
	Now              time.Time                        `json:"now"`
	EntryPoint       string                           `json:"entry_point,omitempty"`
	ScheduleOptions  CapabilityGraphScheduleOptions   `json:"schedule_options,omitempty"`
}

// CapabilityDispatchDecision records the deterministic per-parent scheduling
// and dispatch-reconciliation verdict. AutoCloseParent is always false.
type CapabilityDispatchDecision struct {
	Parent                CapabilityGraphRepoIssueRef     `json:"parent"`
	EntryPoint            string                          `json:"entry_point"`
	Key                   WorkItemKey                     `json:"key"`
	ClosureDigest         string                          `json:"closure_digest,omitempty"`
	DispatchKey           string                          `json:"dispatch_key,omitempty"`
	Action                string                          `json:"action"`
	SubmitNewJob          bool                            `json:"submit_new_job"`
	RecoveredExistingJob  bool                            `json:"recovered_existing_job,omitempty"`
	SuspendedPriorReceipt bool                            `json:"suspended_prior_receipt,omitempty"`
	AutoCloseParent       bool                            `json:"auto_close_parent"`
	JobID                 string                          `json:"job_id,omitempty"`
	VerifierPrincipal     string                          `json:"verifier_principal,omitempty"`
	VerifierGroup         string                          `json:"verifier_group,omitempty"`
	GapCode               string                          `json:"gap_code,omitempty"`
	HoldReason            string                          `json:"hold_reason,omitempty"`
	RecoveryAction        string                          `json:"recovery_action,omitempty"`
	RetryAfter            *time.Time                      `json:"retry_after,omitempty"`
	RetryAttemptsUsed     int                             `json:"retry_attempts_used"`
	RetryBudgetLimit      int                             `json:"retry_budget_limit"`
	Receipt               *CapabilityGraphDispatchReceipt `json:"receipt,omitempty"`
}

// CapabilityDispatchReconcileResult is the deterministic output of
// ReconcileCapabilityDispatch containing the updated durable dispatch receipts
// and per-parent scheduling/recovery decisions.
type CapabilityDispatchReconcileResult struct {
	Project                string                           `json:"project"`
	GenerationID           string                           `json:"generation_id"`
	EntryPoint             string                           `json:"entry_point"`
	SchedulerStatus        string                           `json:"scheduler_status"`
	Decisions              []CapabilityDispatchDecision     `json:"decisions"`
	Receipts               []CapabilityGraphDispatchReceipt `json:"receipts"`
	NewDispatchesCount     int                              `json:"new_dispatches_count"`
	RecoveredJobsCount     int                              `json:"recovered_jobs_count"`
	SuspendedReceiptsCount int                              `json:"suspended_receipts_count"`
}

// BuildCapabilityVerifyWorkItemKey returns the canonical ADR-0004 WorkItemKey
// (repository, target_key, stage) for a parent capability's StageVerify work.
func BuildCapabilityVerifyWorkItemKey(parent CapabilityGraphRepoIssueRef) WorkItemKey {
	norm := parent.Normalized()
	return NormalizeWorkItemKey(WorkItemKey{
		Repository: norm.Repository,
		TargetKey:  fmt.Sprintf("issue-%d", norm.Number),
		Stage:      CapabilityStageVerify,
	})
}

// BuildCapabilityVerifyJobID computes a deterministic, collision-resistant job
// identifier bound to (repository, target_key, stage, closure_digest) so
// multi-repo collisions and crash-before/after-submission recovery map to a
// single job ID.
func BuildCapabilityVerifyJobID(key WorkItemKey, closureDigest string) string {
	norm := NormalizeWorkItemKey(key)
	dispatchKey := BuildCapabilityDispatchKey(norm, closureDigest)
	sum := sha256.Sum256([]byte(dispatchKey))
	shortHash := hex.EncodeToString(sum[:])[:12]
	targetToken := sanitizeGenerationProjectSlug(norm.TargetKey)
	if targetToken == "" {
		targetToken = "capability"
	}
	return fmt.Sprintf("pf-verify-%s-%s", targetToken, shortHash)
}

// EvaluateCapabilityGraph is the pure, deterministic capability-graph/v1
// evaluator composing authoritative merge/closure evidence, RFC 8785
// closure_digest, bounded coverage/staleness/generation state, and uniform
// evidence gating while reusing CapabilityStatus and
// ValidateCompletenessReportWithOptions (ADR-0005).
func EvaluateCapabilityGraph(input CapabilityGraphInput) (CapabilityGraphResult, error) {
	return EvaluateCapabilityGraphWithOptions(input, CapabilityGraphEvalOptions{})
}

// EvaluateCapabilityGraphWithOptions runs EvaluateCapabilityGraph with optional
// ADR documents, refresh state, global gates, verifier candidates, retry
// policy, cooldowns, and concurrency configuration.
func EvaluateCapabilityGraphWithOptions(input CapabilityGraphInput, opts CapabilityGraphEvalOptions) (CapabilityGraphResult, error) {
	schema := strings.TrimSpace(input.Schema)
	if schema == "" {
		schema = CapabilityGraphSchemaV1
	}
	if schema != CapabilityGraphSchemaV1 {
		return CapabilityGraphResult{}, fmt.Errorf("%w: unsupported schema %q (expected %q)", ErrInvalidCapabilityGraphInput, schema, CapabilityGraphSchemaV1)
	}

	contractVersion := strings.TrimSpace(input.ContractVersion)
	if contractVersion == "" {
		contractVersion = CapabilityGraphContractVersionV1
	}
	if !IsCompatibleCapabilityGraphContractVersion(contractVersion) {
		return CapabilityGraphResult{}, fmt.Errorf("%w: incompatible contract_version %q (expected 1.x)", ErrInvalidCapabilityGraphInput, contractVersion)
	}

	project := strings.TrimSpace(input.Project)
	if project == "" {
		return CapabilityGraphResult{}, fmt.Errorf("%w: project must be non-empty", ErrInvalidCapabilityGraphInput)
	}

	rawRepos := input.Repositories
	if len(rawRepos) == 0 {
		rawRepos = input.Policy.ProjectRepositories
	}
	normRepos, err := normalizeRefreshRepositories(rawRepos)
	if err != nil {
		return CapabilityGraphResult{}, fmt.Errorf("%w: %v", ErrInvalidCapabilityGraphInput, err)
	}
	if err := ValidateCapabilityGraphPolicyForProject(input.Policy, normRepos); err != nil {
		return CapabilityGraphResult{}, err
	}

	retryPolicy := DefaultWorkItemRetryPolicy()
	if opts.RetryPolicy != nil {
		retryPolicy = *opts.RetryPolicy
	}
	if err := ValidateWorkItemRetryPolicy(retryPolicy); err != nil {
		return CapabilityGraphResult{}, err
	}

	cfg := DefaultConfig()
	if opts.Config != nil {
		cfg = normalizeConfig(*opts.Config)
	}
	cfg.EnableCapabilities = true

	entryPoint := normalizeCapabilityScheduleEntryPoint(opts.EntryPoint)
	evalAt := input.EvaluatedAt.UTC()
	freshnessTTL := time.Duration(input.Policy.FreshnessTTLSeconds) * time.Second
	allowedRepos := allowedRepositorySet(input)

	// Index issues and PRs deterministically by normalized repository-qualified ref.
	issueByRef := make(map[CapabilityGraphRepoIssueRef]CapabilityGraphIssueObservation, len(input.Issues))
	defaultFallbackRepo := ""
	if len(normRepos) == 1 {
		defaultFallbackRepo = normRepos[0]
	}
	for _, iss := range input.Issues {
		ref, ok := normalizeIssueRefWithMode(iss.Repository, iss.Number, defaultFallbackRepo, input.LiveMode)
		if !ok {
			continue
		}
		if prev, exists := issueByRef[ref]; !exists || iss.UpdatedAt.After(prev.UpdatedAt) {
			issueByRef[ref] = iss
		}
	}

	prByRef := make(map[CapabilityGraphRepoIssueRef]CapabilityGraphPRObservation, len(input.PullRequests))
	for _, pr := range input.PullRequests {
		repo := strings.ToLower(strings.TrimSpace(pr.Repository))
		if repo == "" && !input.LiveMode {
			repo = strings.ToLower(strings.TrimSpace(pr.BaseRepoFullName))
		}
		if repo == "" && !input.LiveMode {
			repo = defaultFallbackRepo
		}
		ref := CapabilityGraphRepoIssueRef{Repository: repo, Number: pr.Number}
		if ref.Valid() {
			prByRef[ref] = pr
		}
	}

	// Step 1: Evaluate root-page enumeration, coverage, staleness, and optional refresh state.
	var topGaps []CapabilityGraphGap
	missingSourceSet := make(map[string]bool)
	staleSourceSet := make(map[string]bool)
	addTopGap := func(g CapabilityGraphGap) {
		topGaps = appendUniqueCapabilityGraphGap(topGaps, g)
		if src := strings.TrimSpace(g.Source); src != "" {
			if g.Code == CapabilityGraphGapStale {
				staleSourceSet[src] = true
			} else if isCoverageMissingGapCode(g.Code) {
				missingSourceSet[src] = true
			}
		}
	}

	var oldestObserved time.Time
	considerObserved := func(ts *time.Time) {
		if ts == nil || ts.IsZero() {
			return
		}
		u := ts.UTC()
		if oldestObserved.IsZero() || u.Before(oldestObserved) {
			oldestObserved = u
		}
	}

	parentSet := make(map[CapabilityGraphRepoIssueRef]bool)
	rootComplete := true
	hasUsableObservation := len(input.RootPages) > 0 || len(input.Issues) > 0 || len(input.PullRequests) > 0

	var publishedGenID string
	var publishedObservedAt time.Time
	var refreshGateDecision *CapabilityGraphGateDecision

	if opts.RefreshState != nil {
		readView := ReadCapabilityGraphGeneration(*opts.RefreshState, evalAt)
		pub := readView.Published
		publishedGenID = pub.Generation.GenerationID
		publishedObservedAt = pub.Generation.ObservedAt.UTC()
		rootComplete = pub.RootEnumerationComplete
		hasUsableObservation = opts.RefreshState.HasUsableObservation || hasUsableObservation
		refreshGateDecision = pub.GateDecision
		for _, s := range pub.Generation.Completeness.MissingSources {
			if strings.TrimSpace(s) != "" {
				missingSourceSet[strings.TrimSpace(s)] = true
			}
		}
		for _, s := range pub.Generation.Completeness.StaleSources {
			if strings.TrimSpace(s) != "" {
				staleSourceSet[strings.TrimSpace(s)] = true
			}
		}
		for _, g := range pub.Generation.Completeness.Gaps {
			addTopGap(g)
		}
		for _, p := range pub.Parents {
			norm := p.Ref.Normalized()
			if norm.Valid() && (len(allowedRepos) == 0 || allowedRepos[norm.Repository]) {
				parentSet[norm] = true
			}
			ts := p.ObservedAt
			considerObserved(&ts)
		}
	}

	// Evaluate RootPages directly from input (always checked when provided, and
	// authoritative when RefreshState is absent).
	rootPagesByRepo := make(map[string][]CapabilityGraphRootPage, len(normRepos))
	for _, rp := range input.RootPages {
		repo := strings.ToLower(strings.TrimSpace(rp.Repository))
		if repo == "" && !input.LiveMode {
			repo = defaultFallbackRepo
		}
		if repo == "" {
			rootComplete = false
			addTopGap(CapabilityGraphGap{
				Code:           CapabilityGraphGapRootPageFailed,
				Scope:          "root",
				Source:         rootPageSource(rp.Page),
				Message:        "root page observation missing explicit repository identity",
				RecoveryAction: "Populate repository on root open-parent enumeration pages.",
			})
			continue
		}
		if len(allowedRepos) > 0 && !allowedRepos[repo] {
			continue
		}
		rp.Repository = repo
		rootPagesByRepo[repo] = append(rootPagesByRepo[repo], rp)
	}

	if opts.RefreshState == nil {
		if len(input.RootPages) == 0 {
			rootComplete = false
			for _, repo := range normRepos {
				src := fmt.Sprintf("github/%s/%s", repo, rootPageSource(1))
				missingSourceSet[src] = true
				addTopGap(CapabilityGraphGap{
					Code:           CapabilityGraphGapSourceUnavailable,
					Scope:          "root",
					Repository:     repo,
					Source:         src,
					Message:        fmt.Sprintf("cold start or missing root open-parent enumeration for %s", repo),
					RecoveryAction: "Complete paginated open-parent discovery for all configured repositories before scheduling.",
				})
			}
		} else {
			for _, repo := range normRepos {
				pages := append([]CapabilityGraphRootPage(nil), rootPagesByRepo[repo]...)
				if len(pages) == 0 {
					rootComplete = false
					src := fmt.Sprintf("github/%s/%s", repo, rootPageSource(1))
					missingSourceSet[src] = true
					addTopGap(CapabilityGraphGap{
						Code:           CapabilityGraphGapRootPageFailed,
						Scope:          "root",
						Repository:     repo,
						Source:         src,
						Message:        fmt.Sprintf("missing open-parent root page 1 for configured repository %s", repo),
						RecoveryAction: fmt.Sprintf("Fetch open-parent enumeration pages for %s before scheduling.", repo),
					})
					continue
				}
				sort.Slice(pages, func(i, j int) bool { return pages[i].Page < pages[j].Page })
				pageSet := make(map[int]bool, len(pages))
				for _, p := range pages {
					pageSet[p.Page] = true
				}
				if !pageSet[1] {
					rootComplete = false
					src := fmt.Sprintf("github/%s/%s", repo, rootPageSource(1))
					missingSourceSet[src] = true
					addTopGap(CapabilityGraphGap{
						Code:           CapabilityGraphGapRootPageFailed,
						Scope:          "root",
						Repository:     repo,
						Source:         src,
						Message:        fmt.Sprintf("open-parent enumeration for %s is missing page 1", repo),
						RecoveryAction: fmt.Sprintf("Fetch page 1 of open capability parents for %s.", repo),
					})
				}
				for _, p := range pages {
					src := fmt.Sprintf("github/%s/%s", repo, rootPageSource(p.Page))
					considerObserved(p.ObservedAt)

					if p.RateLimited {
						rootComplete = false
						missingSourceSet[src] = true
						addTopGap(CapabilityGraphGap{
							Code:           CapabilityGraphGapRateLimited,
							Scope:          "root",
							Repository:     repo,
							Source:         src,
							Message:        sanitizeRefreshMessage(p.ReadError, fmt.Sprintf("open-parent root page %d rate-limited for %s", p.Page, repo), opts.KnownSecrets),
							RecoveryAction: fmt.Sprintf("Wait until retry_after and retry open-parent page %d for %s.", p.Page, repo),
							RetryAfter:     copyTimePtrUTC(p.RetryAfter),
						})
						continue
					}
					if strings.TrimSpace(p.ReadError) != "" {
						rootComplete = false
						missingSourceSet[src] = true
						addTopGap(CapabilityGraphGap{
							Code:           CapabilityGraphGapRootPageFailed,
							Scope:          "root",
							Repository:     repo,
							Source:         src,
							Message:        sanitizeRefreshMessage(p.ReadError, fmt.Sprintf("open-parent root page %d failed for %s", p.Page, repo), opts.KnownSecrets),
							RecoveryAction: fmt.Sprintf("Retry open-parent root page %d for %s before scheduling.", p.Page, repo),
							RetryAfter:     copyTimePtrUTC(p.RetryAfter),
						})
						continue
					}
					if p.ObservedAt != nil && !p.ObservedAt.IsZero() && !evalAt.IsZero() && evalAt.Sub(p.ObservedAt.UTC()) > freshnessTTL {
						rootComplete = false
						staleSourceSet[src] = true
						addTopGap(CapabilityGraphGap{
							Code:           CapabilityGraphGapStale,
							Scope:          "root",
							Repository:     repo,
							Source:         src,
							Message:        fmt.Sprintf("open-parent root page %d observed at %s exceeds freshness_ttl_seconds (%d)", p.Page, p.ObservedAt.UTC().Format(time.RFC3339), input.Policy.FreshnessTTLSeconds),
							RecoveryAction: fmt.Sprintf("Revalidate open-parent root page %d for %s with conditional ETag request.", p.Page, repo),
						})
					}
					if p.HasNextPage {
						nextPage := p.NextPage
						if nextPage <= p.Page {
							nextPage = p.Page + 1
						}
						if !pageSet[nextPage] {
							rootComplete = false
							nextSrc := fmt.Sprintf("github/%s/%s", repo, rootPageSource(nextPage))
							missingSourceSet[nextSrc] = true
							addTopGap(CapabilityGraphGap{
								Code:           CapabilityGraphGapRootPageFailed,
								Scope:          "root",
								Repository:     repo,
								Source:         nextSrc,
								Message:        fmt.Sprintf("open-parent enumeration truncated after page %d (missing page %d) for %s", p.Page, nextPage, repo),
								RecoveryAction: fmt.Sprintf("Continue open-parent pagination for %s from page %d.", repo, nextPage),
							})
						}
					}
					for _, ref := range p.Issues {
						norm := ref.Normalized()
						if norm.Repository == "" && !input.LiveMode {
							norm.Repository = repo
						}
						if norm.Valid() && (len(allowedRepos) == 0 || allowedRepos[norm.Repository]) {
							parentSet[norm] = true
						}
					}
				}
			}
		}
	} else {
		// Still collect any explicit parents present in input.RootPages.
		for _, pages := range rootPagesByRepo {
			for _, p := range pages {
				considerObserved(p.ObservedAt)
				for _, ref := range p.Issues {
					norm := ref.Normalized()
					if norm.Repository == "" && !input.LiveMode {
						norm.Repository = p.Repository
					}
					if norm.Valid() && (len(allowedRepos) == 0 || allowedRepos[norm.Repository]) {
						parentSet[norm] = true
					}
				}
			}
		}
	}

	// Include any open metadata-only capability parent present in input.Issues
	// within permitted repositories (closed prerequisites are NOT open parents
	// unless explicitly listed in RootPages).
	for ref, iss := range issueByRef {
		if len(allowedRepos) > 0 && !allowedRepos[ref.Repository] {
			continue
		}
		if !isOpen(iss.State) {
			continue
		}
		if isOpenParentCapabilityObservation(iss) {
			parentSet[ref] = true
		}
	}

	parentRefs := make([]CapabilityGraphRepoIssueRef, 0, len(parentSet))
	for ref := range parentSet {
		parentRefs = append(parentRefs, ref)
	}
	sort.Slice(parentRefs, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(parentRefs[i], parentRefs[j]) < 0
	})

	// Normalize input dispatch receipts so we can attach/suspend them per parent.
	normalizedReceipts := normalizeDispatchReceipts(input.DispatchReceipts)

	// Count currently active verify jobs for concurrency enforcement.
	activeVerifyJobs := countActiveVerifyJobsFromSources(normalizedReceipts, nil, input.ControllerExport)

	// Step 2: Evaluate each parent deterministically.
	parentResults := make([]CapabilityGraphParentResult, 0, len(parentRefs))
	parentEvidences := make(map[CapabilityGraphRepoIssueRef]CapabilityGraphParentEvidence, len(parentRefs))
	parentDepGraph := make(map[CapabilityGraphRepoIssueRef][]CapabilityGraphRepoIssueRef, len(parentRefs))

	for _, parentRef := range parentRefs {
		ev := ResolveParentCapabilityEvidence(input, parentRef, opts.EvidenceOptions)
		parentEvidences[parentRef] = ev

		parentObs, hasParentObs := issueByRef[parentRef]
		if hasParentObs {
			considerObserved(parentObs.ObservedAt)
		}

		var parentGaps []CapabilityGraphGap
		addParentGap := func(g CapabilityGraphGap) {
			parentGaps = appendUniqueCapabilityGraphGap(parentGaps, g)
		}
		for _, g := range ev.Gaps {
			addParentGap(g)
		}

		// Surface any root-level refresh gaps already tied to this parent.
		for _, g := range topGaps {
			if g.Scope != "root" && g.Scope != "global" {
				gRef := CapabilityGraphRepoIssueRef{Repository: g.Repository, Number: g.Issue}.Normalized()
				if gRef == parentRef {
					addParentGap(g)
				}
			}
		}

		// Freshness check on parent, declared slices, prerequisites, and proved PRs
		// (preserving original observed_at timestamps without mutating them).
		checkObsFreshness := func(obsAt *time.Time, scope, src, label, sliceKey string) {
			considerObserved(obsAt)
			if obsAt == nil || obsAt.IsZero() || evalAt.IsZero() {
				return
			}
			if evalAt.Sub(obsAt.UTC()) > freshnessTTL {
				staleSourceSet[src] = true
				addParentGap(CapabilityGraphGap{
					Code:           CapabilityGraphGapStale,
					Scope:          scope,
					Repository:     parentRef.Repository,
					Issue:          parentRef.Number,
					SliceKey:       sliceKey,
					Source:         src,
					Message:        fmt.Sprintf("%s observed at %s exceeds freshness_ttl_seconds (%d)", label, obsAt.UTC().Format(time.RFC3339), input.Policy.FreshnessTTLSeconds),
					RecoveryAction: fmt.Sprintf("Revalidate %s with a fresh conditional read before scheduling.", label),
				})
			}
		}
		if hasParentObs {
			checkObsFreshness(parentObs.ObservedAt, "parent", issueSource(parentRef), fmt.Sprintf("parent %s", parentRef), "")
			for _, cp := range parentObs.CommentPages {
				checkObsFreshness(cp.ObservedAt, "parent", fmt.Sprintf("github/%s/issues/%d/comments/page/%d", parentRef.Repository, parentRef.Number, cp.Page), fmt.Sprintf("parent %s comment page %d", parentRef, cp.Page), "")
			}
		}
		for _, sl := range ev.Slices {
			if sl.Issue.Valid() {
				if cObs, ok := issueByRef[sl.Issue.Normalized()]; ok {
					checkObsFreshness(cObs.ObservedAt, "slice", issueSource(sl.Issue.Normalized()), fmt.Sprintf("slice %s (%s)", sl.SliceKey, sl.Issue), sl.SliceKey)
				}
			}
			for _, pr := range sl.ProvedPRs {
				prRef := CapabilityGraphRepoIssueRef{Repository: pr.Repository, Number: pr.Number}.Normalized()
				if pObs, ok := prByRef[prRef]; ok {
					checkObsFreshness(pObs.ObservedAt, "slice", pullRequestSource(prRef), fmt.Sprintf("PR %s", prRef), sl.SliceKey)
				}
			}
		}
		for _, prq := range ev.Prerequisites {
			pRef := prq.Prerequisite.Normalized()
			parentDepGraph[parentRef] = append(parentDepGraph[parentRef], pRef)
			if pObs, ok := issueByRef[pRef]; ok {
				checkObsFreshness(pObs.ObservedAt, "prerequisite", issueSource(pRef), fmt.Sprintf("prerequisite %s", pRef), "")
			}
		}

		// Evaluate parent's own architecture approval and completeness reports.
		var parentComments []Comment
		var combinedParent Issue
		if hasParentObs {
			parentComments, _ = collectIssueComments(parentObs, "parent", parentRef, input.Policy)
			combinedParent = parentObs.Issue
			combinedParent.Comments = filterTrustedComments(parentComments, input.LiveMode)
		}

		archHoldReason, archGap := evaluateParentArchitectureGate(
			parentRef,
			parentObs,
			combinedParent,
			hasParentObs,
			ev,
			opts.EvidenceOptions,
			cfg,
			input.LiveMode,
		)
		if archGap != nil {
			addParentGap(*archGap)
		}

		// Build CapabilityStatus reusing ValidateCompletenessReportWithOptions
		// and checkRemediationLimits without altering BuildCapabilityStatuses.
		capStatus, completenessEval := buildEvaluatedCapabilityStatus(
			parentRef,
			parentObs,
			combinedParent,
			parentComments,
			hasParentObs,
			ev,
			issueByRef,
			prByRef,
			opts.EvidenceOptions,
			cfg,
			input.LiveMode,
		)
		for _, g := range completenessEval.extraGaps {
			addParentGap(g)
		}

		// Record prerequisite refs sorted deterministically.
		prereqRefs := make([]CapabilityGraphRepoIssueRef, 0, len(ev.Prerequisites))
		for _, prq := range ev.Prerequisites {
			prereqRefs = append(prereqRefs, prq.Prerequisite.Normalized())
		}
		sort.Slice(prereqRefs, func(i, j int) bool {
			return CompareCapabilityGraphRepoIssueRef(prereqRefs[i], prereqRefs[j]) < 0
		})

		sortCapabilityGraphGaps(parentGaps)
		for _, g := range parentGaps {
			addTopGap(g)
		}

		// Evaluate uniform eligibility gates (evidence, architecture, completeness,
		// human holds, cooldowns, retry budgets, independent verifier, concurrency,
		// P0/manual parity).
		hasManualVerify := hasParentObs && hasLabel(parentObs.Labels, LabelStageVerify)
		isP0Parent := hasParentObs && hasLabel(parentObs.Labels, "priority:p0")
		hasNeedsHuman := hasParentObs && hasLabel(parentObs.Labels, "needs-human")

		// Check ADR-0001/0004 authority hold, retry budget, and cooldowns.
		workKey := BuildCapabilityVerifyWorkItemKey(parentRef)
		retryState := inspectCapabilityVerifyRetryState(
			workKey,
			parentRef,
			capStatus,
			normalizedReceipts,
			nil,
			input.ControllerExport,
			cfg,
			retryPolicy,
			evalAt,
			opts.CooldownUntilByParent[parentRef],
		)

		// Suspend any prior receipts for this parent if proof is suspended.
		if ev.Suspended {
			suspendReceiptsForWorkKey(normalizedReceipts, workKey)
		}

		// Check independent verifier availability if configured.
		builderGroups := collectParentBuilderGroups(parentObs, hasParentObs, ev, prByRef, input.ControllerExport, opts.BuilderGroupsByParent[parentRef])
		verifierOK, _, _, verifierHoldReason := selectIndependentVerifier(
			opts.AvailableVerifiers,
			input.ControllerExport,
			builderGroups,
			parentRef.Repository,
		)

		// Determine per-parent completeness status.
		parentCompleteness := CapabilityGraphCompletenessComplete
		if !hasParentObs || parentObs.LookupFailed {
			parentCompleteness = CapabilityGraphCompletenessUnavailable
		} else if len(parentGaps) > 0 {
			parentCompleteness = CapabilityGraphCompletenessPartial
		}

		// Determine uniform VerifyEligible, HoldReason, and RecoveryAction.
		totalDeclared := ev.DeclaredRequiredCount + ev.DeclaredCorrectiveCount
		totalProved := ev.ProvedMergedCount + ev.ProvedCorrectiveMergedCount
		closureDigest := ""
		if ev.ClosureDigest.Actionable {
			closureDigest = ev.ClosureDigest.Digest
		}

		verifyEligible := false
		holdReason := ""
		recoveryAction := ""

		switch {
		case hasParentObs && !isOpen(parentObs.State):
			// Closed parent is never dispatched for verification; if valid complete
			// report exists it stays "verified" and satisfies dependents with zero jobs.
			verifyEligible = false
			if capStatus.VerificationStatus != "verified" && len(parentGaps) > 0 {
				holdReason = fmt.Sprintf("gap:%s", parentGaps[0].Code)
				recoveryAction = sanitizeRefreshMessage(parentGaps[0].RecoveryAction, "Re-verify closed capability before relying on it.", opts.KnownSecrets)
			}
		case capStatus.VerificationStatus == "verified" && !ev.Suspended && len(parentGaps) == 0:
			// Already verified on unchanged closure (survives unrelated branch commits).
			verifyEligible = false
		case ev.Suspended:
			verifyEligible = false
			holdReason = fmt.Sprintf("proof_suspended:%s", CapabilityGraphGapRevisionUnproved)
			recoveryAction = "Revalidate capability evidence after trusted reopen or revocation event before dispatching verification."
		case hasNeedsHuman:
			verifyEligible = false
			holdReason = "human_hold_needs_human"
			recoveryAction = "Resolve the needs-human hold with an explicit trusted maintainer decision before verification."
		case retryState.authorityHoldActive:
			verifyEligible = false
			holdReason = "authority_hold_active"
			recoveryAction = "Clear the active controller authority hold via a trusted recovery receipt before verification."
		case capStatus.VerificationStatus == "needs_human" || capStatus.RemediationLimitExceeded:
			verifyEligible = false
			holdReason = "remediation_limit_or_needs_human"
			recoveryAction = sanitizeRefreshMessage(nonEmptyOrDefault(capStatus.EscalationReason, capStatus.RemediationLimitReason), "Escalate to needs-human for maintainer review.", opts.KnownSecrets)
		case archHoldReason != "":
			verifyEligible = false
			holdReason = archHoldReason
			if archGap != nil {
				recoveryAction = sanitizeRefreshMessage(archGap.RecoveryAction, "Obtain valid independent architecture approval for the current spec and ADR digest.", opts.KnownSecrets)
			} else {
				recoveryAction = "Obtain valid independent architecture approval for the current spec and ADR digest."
			}
		case len(parentGaps) > 0:
			verifyEligible = false
			holdReason = fmt.Sprintf("gap:%s", parentGaps[0].Code)
			recoveryAction = sanitizeRefreshMessage(parentGaps[0].RecoveryAction, "Resolve reported evidence gaps before verification.", opts.KnownSecrets)
		case !rootComplete:
			verifyEligible = false
			rootCode := firstRootGapCode(topGaps)
			holdReason = fmt.Sprintf("root_coverage_incomplete:%s", rootCode)
			recoveryAction = "Complete bounded root open-parent enumeration for all project repositories before dispatching verification."
		case capStatus.VerificationStatus == "incomplete":
			// Unchanged incomplete evidence yields zero redispatches.
			verifyEligible = false
			holdReason = "incomplete_verification_unchanged_closure"
			recoveryAction = "Materialize and merge required corrective slice(s) addressing blocking gaps before re-verifying."
		case !ev.ClosureProved || !ev.ClosureDigest.Actionable:
			// Known outstanding merge(s) (e.g. 9/10 open PR) or zero declared slices.
			verifyEligible = false
			if hasManualVerify || entryPoint == CapabilityScheduleEntryManualVerify {
				holdReason = fmt.Sprintf("manual_stage_verify_incomplete_evidence:%s", CapabilityGraphGapRevisionUnproved)
				recoveryAction = fmt.Sprintf("Merge all remaining required/corrective child slice PRs (%d/%d proved merged) before requesting stage:verify.", totalProved, totalDeclared)
			}
		case retryState.budgetExhausted:
			verifyEligible = false
			holdReason = "retry_budget_exhausted"
			recoveryAction = fmt.Sprintf("Verification retry budget exhausted (%d/%d attempts across closures); escalate to needs-human or issue an authorized recovery receipt.", retryState.attemptsUsed, retryState.budgetLimit)
		case retryState.cooldownActive:
			verifyEligible = false
			holdReason = "cooldown_active"
			recoveryAction = fmt.Sprintf("Wait until cooldown expires at %s before retrying verification.", retryState.cooldownUntil.UTC().Format(time.RFC3339))
		case !verifierOK:
			verifyEligible = false
			holdReason = verifierHoldReason
			recoveryAction = "Assign an independent verifier from a distinct independence group than the slice builders."
		case opts.MaxConcurrentVerifyJobs > 0 && activeVerifyJobs >= opts.MaxConcurrentVerifyJobs:
			verifyEligible = false
			holdReason = "concurrency_limit_reached"
			recoveryAction = fmt.Sprintf("Wait for active verification jobs (%d/%d) to complete before dispatching.", activeVerifyJobs, opts.MaxConcurrentVerifyJobs)
		case entryPoint == CapabilityScheduleEntryPriorityP0 && !isP0Parent:
			verifyEligible = false
			holdReason = "preempted_by_priority_p0_drain"
			recoveryAction = "Drain active priority:p0 work before scheduling non-P0 capability verification."
		default:
			verifyEligible = true
			if capStatus.VerificationStatus != "eligible" {
				capStatus.VerificationStatus = "eligible"
				capStatus.SummaryText = FormatCapabilitySummary(capStatus)
			}
		}

		// Manual stage:verify with incomplete/ineligible evidence MUST produce a
		// visible hold carrying concrete gap code and recovery action (never
		// silent ignore, never bypass, never auto-close).
		if (hasManualVerify || entryPoint == CapabilityScheduleEntryManualVerify) && !verifyEligible && capStatus.VerificationStatus != "verified" {
			gapCode := primaryGapCodeForHold(parentGaps, topGaps, holdReason)
			if holdReason == "" {
				holdReason = fmt.Sprintf("manual_stage_verify_incomplete_evidence:%s", gapCode)
			} else if !strings.HasPrefix(holdReason, "manual_stage_verify_") {
				holdReason = fmt.Sprintf("manual_stage_verify_hold:%s:%s", gapCode, holdReason)
			}
			if recoveryAction == "" {
				recoveryAction = "Resolve incomplete capability evidence and all blocking gates before requesting stage:verify."
			}
		}

		latestReceipt := findRelevantReceiptForParent(normalizedReceipts, workKey, closureDigest)

		parentResults = append(parentResults, CapabilityGraphParentResult{
			Parent:                parentRef,
			CapabilityStatus:      capStatus,
			CompletenessStatus:    parentCompleteness,
			ClosureDigest:         closureDigest,
			DeclaredRequiredCount: totalDeclared,
			ProvedMergedCount:     totalProved,
			Slices:                ev.Slices,
			Prerequisites:         prereqRefs,
			Gaps:                  parentGaps,
			VerifyEligible:        verifyEligible,
			HoldReason:            holdReason,
			RecoveryAction:        recoveryAction,
			DispatchReceipt:       latestReceipt,
		})
	}

	// Step 3: Apply global vs per-parent gate isolation when GlobalGates are supplied.
	if opts.GlobalGates != nil {
		if opts.RefreshState != nil {
			if gd, err := EvaluateCapabilityGraphGateIsolation(*opts.RefreshState, *opts.GlobalGates, parentDepGraph, evalAt); err == nil {
				refreshGateDecision = &gd
			}
		} else {
			gd := evaluateStaticGlobalGateIsolation(*opts.GlobalGates, rootComplete, hasUsableObservation, topGaps, parentRefs, parentDepGraph)
			refreshGateDecision = &gd
		}
		if refreshGateDecision != nil {
			for i := range parentResults {
				pr := &parentResults[i]
				if !pr.VerifyEligible {
					continue
				}
				if reason, held := refreshGateDecision.HeldReasonsByParent[pr.Parent.String()]; held {
					pr.VerifyEligible = false
					pr.HoldReason = reason
					pr.RecoveryAction = "Restore proved global scheduling gates and resolve held prerequisite/root gaps before dispatching verification."
				} else if refreshGateDecision.GlobalHold {
					pr.VerifyEligible = false
					pr.HoldReason = nonEmptyOrDefault(refreshGateDecision.GlobalHoldReason, "global_hold_active")
					pr.RecoveryAction = "Restore proved global scheduling gates before dispatching verification."
				}
			}
		}
	}

	sortCapabilityGraphGaps(topGaps)
	missingSources := sortedMapKeys(missingSourceSet)
	staleSources := sortedMapKeys(staleSourceSet)

	// Step 4: Derive top-level completeness, observed-only flag, and scheduler status.
	completenessStatus := CapabilityGraphCompletenessUnavailable
	countsObservedOnly := true
	switch {
	case !hasUsableObservation:
		completenessStatus = CapabilityGraphCompletenessUnavailable
		countsObservedOnly = true
	case rootComplete && len(topGaps) == 0 && len(missingSources) == 0 && len(staleSources) == 0:
		completenessStatus = CapabilityGraphCompletenessComplete
		countsObservedOnly = false
	default:
		completenessStatus = CapabilityGraphCompletenessPartial
		countsObservedOnly = true
	}

	anyEligible := false
	anyP0Eligible := false
	for _, pr := range parentResults {
		if pr.VerifyEligible {
			anyEligible = true
			if iss, ok := issueByRef[pr.Parent]; ok && hasLabel(iss.Labels, "priority:p0") {
				anyP0Eligible = true
			}
		}
	}

	schedulerStatus := SchedulerStatusCapabilityEligibilityUnknown
	switch {
	case anyP0Eligible:
		schedulerStatus = SchedulerStatusP0Active
	case anyEligible:
		schedulerStatus = SchedulerStatusWorkAvailable
	case completenessStatus == CapabilityGraphCompletenessComplete:
		schedulerStatus = SchedulerStatusIdleNoEligibleWork
	default:
		// ADR-0005 INV-0005-04: partial/unavailable coverage NEVER emits idle_no_eligible_work.
		schedulerStatus = SchedulerStatusCapabilityEligibilityUnknown
	}

	// Step 5: Compute deterministic Generation metadata (ID, ObservedAt, Provenance).
	genObservedAt := evalAt
	if !publishedObservedAt.IsZero() {
		genObservedAt = publishedObservedAt
	} else if completenessStatus != CapabilityGraphCompletenessUnavailable && !oldestObserved.IsZero() {
		genObservedAt = oldestObserved
	}
	var freshnessSeconds int64
	if !genObservedAt.IsZero() && !evalAt.IsZero() && evalAt.After(genObservedAt) {
		freshnessSeconds = int64(evalAt.Sub(genObservedAt).Seconds())
	}

	genID := publishedGenID
	if genID == "" {
		genID = computeDeterministicGenerationID(project, genObservedAt, completenessStatus, parentResults, topGaps)
	}

	return CapabilityGraphResult{
		Schema:          schema,
		ContractVersion: contractVersion,
		Project:         project,
		PolicyVersion:   input.Policy.PolicyVersion,
		Generation: CapabilityGraphGeneration{
			GenerationID: genID,
			Project:      project,
			ObservedAt:   genObservedAt,
			Completeness: CapabilityGraphCompleteness{
				Status:             completenessStatus,
				CountsObservedOnly: countsObservedOnly,
				StaleSources:       staleSources,
				MissingSources:     missingSources,
				Gaps:               topGaps,
			},
			Provenance: CapabilityGraphProvenance{
				Source:           CapabilityGraphProvenanceSource,
				ArtifactRef:      genID,
				ObservedAt:       genObservedAt,
				FreshnessSeconds: freshnessSeconds,
			},
		},
		SchedulerStatus:         schedulerStatus,
		RootEnumerationComplete: rootComplete,
		ObservedParentCount:     len(parentResults),
		CountsObservedOnly:      countsObservedOnly,
		Parents:                 parentResults,
		Gaps:                    topGaps,
		DispatchReceipts:        cloneDispatchReceipts(normalizedReceipts),
	}, nil
}

// ReconcileCapabilityDispatch reconciles evaluated capability verification
// eligibility against durable dispatch receipts bound to
// (repository, target_key, stage, closure_digest) and the controller job store
// (ADR-0005 INV-0005-05 and INV-0005-06).
//
// Guarantees:
//   - Uniform evidence gating across ordinary Stage 2 drain, priority:p0 drain,
//     and manual stage:verify requests (zero bypasses, zero parent auto-closure).
//   - Atomic reservation and job-store reconciliation so duplicate ticks,
//     overlapping passes, and crashes before/after submission recover the single
//     existing job.
//   - Previously verified still-valid closed capabilities satisfy dependents with
//     zero new jobs; valid older verifications survive unrelated branch commits.
//   - Reopen or proof revocation immediately suspends prior receipts and holds
//     dependents.
//   - Unchanged incomplete evidence produces zero redispatches.
//   - Newly merged required corrective slices produce a new closure_digest
//     eligible for at most one verification within existing retry budgets
//     (new digest never resets retry budgets).
func ReconcileCapabilityDispatch(in CapabilityDispatchReconcileInput) (CapabilityDispatchReconcileResult, error) {
	now := in.Now.UTC()
	if now.IsZero() && in.Input != nil && !in.Input.EvaluatedAt.IsZero() {
		now = in.Input.EvaluatedAt.UTC()
	}

	entryPoint := normalizeCapabilityScheduleEntryPoint(in.EntryPoint)
	if strings.TrimSpace(in.EntryPoint) == "" && strings.TrimSpace(in.ScheduleOptions.EntryPoint) != "" {
		entryPoint = normalizeCapabilityScheduleEntryPoint(in.ScheduleOptions.EntryPoint)
	}

	retryPolicy := DefaultWorkItemRetryPolicy()
	if in.ScheduleOptions.RetryPolicy != nil {
		retryPolicy = *in.ScheduleOptions.RetryPolicy
	}
	if err := ValidateWorkItemRetryPolicy(retryPolicy); err != nil {
		return CapabilityDispatchReconcileResult{}, err
	}

	cfg := DefaultConfig()
	if in.ScheduleOptions.Config != nil {
		cfg = normalizeConfig(*in.ScheduleOptions.Config)
	}
	cfg.EnableCapabilities = true

	leaseSecs := in.ScheduleOptions.ReservationLeaseSeconds
	if leaseSecs == 0 {
		leaseSecs = DefaultCapabilityDispatchReservationLeaseSeconds
	}

	// Merge durable receipts from ExistingReceipts and Result.DispatchReceipts
	// deterministically (ExistingReceipts take precedence on identical dispatch key).
	receiptsByDispatchKey := make(map[string]CapabilityGraphDispatchReceipt)
	upsertReceipt := func(r CapabilityGraphDispatchReceipt, overwrite bool) {
		norm := normalizeDispatchReceipt(r)
		if !norm.Key.Valid() {
			return
		}
		dk := BuildCapabilityDispatchKey(norm.Key, norm.ClosureDigest)
		if prev, exists := receiptsByDispatchKey[dk]; !exists || overwrite || dispatchReceiptStatusRank(norm.Status) > dispatchReceiptStatusRank(prev.Status) {
			receiptsByDispatchKey[dk] = norm
		}
	}
	for _, r := range in.Result.DispatchReceipts {
		upsertReceipt(r, false)
	}
	for _, r := range in.ExistingReceipts {
		upsertReceipt(r, true)
	}

	// Index JobStore records by normalized DispatchKey AND by WorkItemKey.
	jobsByDispatchKey := make(map[string][]CapabilityDispatchJobRecord)
	jobsByWorkKey := make(map[WorkItemKey][]CapabilityDispatchJobRecord)
	for _, rawJob := range in.JobStore {
		job := normalizeDispatchJobRecord(rawJob)
		if !job.Key.Valid() {
			continue
		}
		dk := job.DispatchKey
		if dk == "" {
			dk = BuildCapabilityDispatchKey(job.Key, job.ClosureDigest)
			job.DispatchKey = dk
		}
		jobsByDispatchKey[dk] = append(jobsByDispatchKey[dk], job)
		jobsByWorkKey[job.Key] = append(jobsByWorkKey[job.Key], job)
	}
	for dk := range jobsByDispatchKey {
		sortDispatchJobs(jobsByDispatchKey[dk])
	}
	for wk := range jobsByWorkKey {
		sortDispatchJobs(jobsByWorkKey[wk])
	}

	// Index optional input issues & PRs for labels, authors, and ControllerExport.
	issueByRef := make(map[CapabilityGraphRepoIssueRef]CapabilityGraphIssueObservation)
	prByRef := make(map[CapabilityGraphRepoIssueRef]CapabilityGraphPRObservation)
	var ctrlExport *ControllerObservationExport
	if in.Input != nil {
		ctrlExport = in.Input.ControllerExport
		for _, iss := range in.Input.Issues {
			ref := CapabilityGraphRepoIssueRef{Repository: iss.Repository, Number: iss.Number}.Normalized()
			if ref.Valid() {
				issueByRef[ref] = iss
			}
		}
		for _, pr := range in.Input.PullRequests {
			repo := strings.ToLower(strings.TrimSpace(pr.Repository))
			if repo == "" {
				repo = strings.ToLower(strings.TrimSpace(pr.BaseRepoFullName))
			}
			ref := CapabilityGraphRepoIssueRef{Repository: repo, Number: pr.Number}
			if ref.Valid() {
				prByRef[ref] = pr
			}
		}
	}

	// Sort parents deterministically by (repository, numeric issue).
	parents := append([]CapabilityGraphParentResult(nil), in.Result.Parents...)
	sort.Slice(parents, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(parents[i].Parent, parents[j].Parent) < 0
	})

	// Track active verify job count for concurrency cap enforcement.
	allCurrentReceipts := mapValuesDispatchReceipts(receiptsByDispatchKey)
	activeVerifyCount := in.ScheduleOptions.ActiveVerifyJobs + countActiveVerifyJobsFromSources(allCurrentReceipts, in.JobStore, ctrlExport)

	res := CapabilityDispatchReconcileResult{
		Project:         in.Result.Project,
		GenerationID:    in.Result.Generation.GenerationID,
		EntryPoint:      entryPoint,
		SchedulerStatus: in.Result.SchedulerStatus,
		Decisions:       make([]CapabilityDispatchDecision, 0, len(parents)),
	}

	// Evaluate global gate hold if configured.
	globalHeld := false
	globalHoldReason := ""
	if in.ScheduleOptions.GlobalGates != nil {
		parentRefs := make([]CapabilityGraphRepoIssueRef, 0, len(parents))
		depGraph := make(map[CapabilityGraphRepoIssueRef][]CapabilityGraphRepoIssueRef, len(parents))
		for _, p := range parents {
			parentRefs = append(parentRefs, p.Parent.Normalized())
			depGraph[p.Parent.Normalized()] = p.Prerequisites
		}
		gd := evaluateStaticGlobalGateIsolation(
			*in.ScheduleOptions.GlobalGates,
			in.Result.RootEnumerationComplete,
			in.Result.Generation.Completeness.Status != CapabilityGraphCompletenessUnavailable,
			in.Result.Gaps,
			parentRefs,
			depGraph,
		)
		if gd.GlobalHold {
			globalHeld = true
			globalHoldReason = nonEmptyOrDefault(gd.GlobalHoldReason, "global_hold_active")
		}
	}

	for _, parent := range parents {
		parentRef := parent.Parent.Normalized()
		workKey := BuildCapabilityVerifyWorkItemKey(parentRef)
		closureDigest := strings.ToLower(strings.TrimSpace(parent.ClosureDigest))
		dispatchKey := ""
		if closureDigest != "" {
			dispatchKey = BuildCapabilityDispatchKey(workKey, closureDigest)
		}

		parentObs, hasParentObs := issueByRef[parentRef]
		hasManualVerify := (hasParentObs && hasLabel(parentObs.Labels, LabelStageVerify)) ||
			strings.EqualFold(strings.TrimSpace(parent.CapabilityStatus.Stage), CapabilityStageVerify) ||
			entryPoint == CapabilityScheduleEntryManualVerify
		isP0Parent := hasParentObs && hasLabel(parentObs.Labels, "priority:p0")
		hasNeedsHuman := (hasParentObs && hasLabel(parentObs.Labels, "needs-human")) ||
			parent.CapabilityStatus.VerificationStatus == "needs_human"

		isSuspended := strings.HasPrefix(parent.HoldReason, "proof_suspended:") ||
			strings.Contains(parent.HoldReason, "proof_suspended:") ||
			hasSuspensionGap(parent.Gaps)

		dec := CapabilityDispatchDecision{
			Parent:          parentRef,
			EntryPoint:      entryPoint,
			Key:             workKey,
			ClosureDigest:   closureDigest,
			DispatchKey:     dispatchKey,
			AutoCloseParent: false, // Never auto-close parent capability.
		}

		// 1. Immediately suspend any active/completed receipts if proof was reopened or revoked.
		if isSuspended {
			suspendedCount := invalidateReceiptsInMap(receiptsByDispatchKey, workKey)
			if suspendedCount > 0 {
				dec.SuspendedPriorReceipt = true
				res.SuspendedReceiptsCount += suspendedCount
			}
			dec.Action = CapabilityDispatchActionHoldVisible
			dec.GapCode = primaryGapCodeForHold(parent.Gaps, in.Result.Gaps, parent.HoldReason)
			dec.HoldReason = nonEmptyOrDefault(parent.HoldReason, "proof_suspended:"+CapabilityGraphGapRevisionUnproved)
			dec.RecoveryAction = sanitizeRefreshMessage(parent.RecoveryAction, "Revalidate capability evidence after reopen or revocation before dispatching verification.", in.ScheduleOptions.KnownSecrets)
			dec.Receipt = findReceiptInMap(receiptsByDispatchKey, workKey, closureDigest)
			res.Decisions = append(res.Decisions, dec)
			continue
		}

		// 2. Closed or already-verified parent on unchanged closure: zero new jobs.
		if parent.CapabilityStatus.VerificationStatus == "verified" && len(parent.Gaps) == 0 {
			// Reconcile any matching job-store completion into receipt without dispatching.
			if dispatchKey != "" {
				if existing, ok := receiptsByDispatchKey[dispatchKey]; ok && existing.Status != CapabilityGraphDispatchStatusCompleted && existing.Status != CapabilityGraphDispatchStatusInvalidated {
					existing.Status = CapabilityGraphDispatchStatusCompleted
					if existing.CompletedAt == nil && !now.IsZero() {
						ts := now
						existing.CompletedAt = &ts
					}
					receiptsByDispatchKey[dispatchKey] = existing
				}
			}
			dec.Action = CapabilityDispatchActionAlreadyVerified
			dec.SubmitNewJob = false
			dec.Receipt = findReceiptInMap(receiptsByDispatchKey, workKey, closureDigest)
			if dec.Receipt != nil {
				dec.JobID = dec.Receipt.JobID
			}
			res.Decisions = append(res.Decisions, dec)
			continue
		}

		// Recompute retry state across ALL closure digests for this WorkItemKey
		// (new closure_digest MUST NOT reset retry budgets).
		currentReceipts := mapValuesDispatchReceipts(receiptsByDispatchKey)
		retryState := inspectCapabilityVerifyRetryState(
			workKey,
			parentRef,
			parent.CapabilityStatus,
			currentReceipts,
			jobsByWorkKey[workKey],
			ctrlExport,
			cfg,
			retryPolicy,
			now,
			in.ScheduleOptions.CooldownUntilByParent[parentRef],
		)
		dec.RetryAttemptsUsed = retryState.attemptsUsed
		dec.RetryBudgetLimit = retryState.budgetLimit

		// 3. Reconcile any existing receipt or JobStore entry for the EXACT (key, closure_digest)
		//    BEFORE considering a new submission (duplicate ticks, overlapping passes,
		//    crash after submission, crash before submission).
		if dispatchKey != "" {
			existingRec, hasExistingRec := receiptsByDispatchKey[dispatchKey]
			matchedJob, hasMatchedJob := selectBestMatchingJob(jobsByDispatchKey[dispatchKey], existingRec.JobID)
			if !hasMatchedJob && ctrlExport != nil {
				if pj := findMatchingPendingJob(ctrlExport.PendingJobs, workKey, dispatchKey); pj != nil {
					matchedJob = CapabilityDispatchJobRecord{
						JobID:         pj.JobID,
						Key:           workKey,
						ClosureDigest: closureDigest,
						DispatchKey:   dispatchKey,
						Status:        nonEmptyOrDefault(pj.Status, CapabilityJobStatusRunning),
						SubmittedAt:   copyTimePtrUTC(pj.StartedAt),
					}
					hasMatchedJob = true
				}
			}

			// Case 3a: JobStore already has a live/succeeded/ambiguous job for (key, closure_digest)
			// -> Crash AFTER submission or duplicate tick / overlapping pass -> recover single job!
			if hasMatchedJob && isNonFailedJobStatus(matchedJob.Status) {
				reconciled := existingRec
				if !hasExistingRec {
					reconciled = CapabilityGraphDispatchReceipt{
						Key:           workKey,
						ClosureDigest: closureDigest,
						GenerationID:  in.Result.Generation.GenerationID,
					}
				}
				reconciled.JobID = matchedJob.JobID
				reconciled.GenerationID = nonEmptyOrDefault(reconciled.GenerationID, nonEmptyOrDefault(matchedJob.GenerationID, in.Result.Generation.GenerationID))
				if matchedJob.SubmittedAt != nil {
					reconciled.SubmittedAt = copyTimePtrUTC(matchedJob.SubmittedAt)
				} else if reconciled.SubmittedAt == nil && !now.IsZero() {
					ts := now
					reconciled.SubmittedAt = &ts
				}
				switch strings.ToLower(strings.TrimSpace(matchedJob.Status)) {
				case CapabilityJobStatusSucceeded:
					reconciled.Status = CapabilityGraphDispatchStatusCompleted
					if matchedJob.CompletedAt != nil {
						reconciled.CompletedAt = copyTimePtrUTC(matchedJob.CompletedAt)
					} else if reconciled.CompletedAt == nil && !now.IsZero() {
						ts := now
						reconciled.CompletedAt = &ts
					}
				case CapabilityJobStatusRunning:
					reconciled.Status = CapabilityGraphDispatchStatusRunning
				default:
					reconciled.Status = CapabilityGraphDispatchStatusSubmitted
				}
				receiptsByDispatchKey[dispatchKey] = reconciled
				rcCopy := reconciled
				dec.Action = CapabilityDispatchActionRecoverExisting
				dec.SubmitNewJob = false
				dec.RecoveredExistingJob = true
				dec.JobID = reconciled.JobID
				dec.VerifierPrincipal = matchedJob.Verifier
				dec.VerifierGroup = matchedJob.VerifierGroup
				dec.Receipt = &rcCopy
				res.RecoveredJobsCount++
				res.Decisions = append(res.Decisions, dec)
				continue
			}

			// Case 3b: Durable receipt exists for this exact (key, closure_digest).
			if hasExistingRec && existingRec.Status != CapabilityGraphDispatchStatusInvalidated {
				switch existingRec.Status {
				case CapabilityGraphDispatchStatusSubmitted, CapabilityGraphDispatchStatusRunning:
					// Already submitted/running for this exact closure_digest -> never duplicate.
					rcCopy := existingRec
					dec.Action = CapabilityDispatchActionRecoverExisting
					dec.SubmitNewJob = false
					dec.RecoveredExistingJob = true
					dec.JobID = existingRec.JobID
					dec.Receipt = &rcCopy
					res.RecoveredJobsCount++
					res.Decisions = append(res.Decisions, dec)
					continue

				case CapabilityGraphDispatchStatusCompleted:
					// Already completed for this exact closure_digest (e.g., unchanged incomplete
					// report or completed run awaiting report ingestion) -> zero redispatches!
					rcCopy := existingRec
					dec.Action = CapabilityDispatchActionHoldVisible
					dec.SubmitNewJob = false
					dec.JobID = existingRec.JobID
					dec.HoldReason = nonEmptyOrDefault(parent.HoldReason, "verification_already_completed_for_closure_digest")
					dec.RecoveryAction = sanitizeRefreshMessage(parent.RecoveryAction, "Do not redispatch unchanged closure; merge a corrective slice or record completeness verification.", in.ScheduleOptions.KnownSecrets)
					dec.Receipt = &rcCopy
					res.Decisions = append(res.Decisions, dec)
					continue

				case CapabilityGraphDispatchStatusReserved:
					// Crash BEFORE submission vs active overlapping pass!
					// If the reservation lease is still fresh and we are NOT in explicit
					// restart stale-reservation recovery, treat as active overlapping pass.
					reservationStale := in.ScheduleOptions.ReconcileStaleReservations ||
						leaseSecs < 0 ||
						(existingRec.ReservedAt != nil && !now.IsZero() && now.Sub(existingRec.ReservedAt.UTC()) >= time.Duration(leaseSecs)*time.Second)

					if !reservationStale {
						rcCopy := existingRec
						dec.Action = CapabilityDispatchActionRecoverExisting
						dec.SubmitNewJob = false
						dec.RecoveredExistingJob = true
						dec.JobID = existingRec.JobID
						dec.Receipt = &rcCopy
						res.RecoveredJobsCount++
						res.Decisions = append(res.Decisions, dec)
						continue
					}
					// Stale orphaned reservation with confirmed absence in JobStore:
					// fall through to re-verify all gates and reclaim the SAME deterministic JobID!
				}
			}
		}

		// 4. Enforce uniform evidence & scheduling gates before any new dispatch.
		if !parent.VerifyEligible || closureDigest == "" || globalHeld || hasNeedsHuman || retryState.authorityHoldActive || retryState.budgetExhausted || retryState.cooldownActive || (entryPoint == CapabilityScheduleEntryPriorityP0 && !isP0Parent) {
			holdReason := parent.HoldReason
			recovery := parent.RecoveryAction
			gapCode := primaryGapCodeForHold(parent.Gaps, in.Result.Gaps, holdReason)

			switch {
			case globalHeld:
				holdReason = globalHoldReason
				recovery = "Restore proved global scheduling gates before dispatching verification."
			case hasNeedsHuman:
				holdReason = nonEmptyOrDefault(holdReason, "human_hold_needs_human")
				recovery = nonEmptyOrDefault(recovery, "Resolve the needs-human hold with a trusted maintainer decision before verification.")
			case retryState.authorityHoldActive:
				holdReason = "authority_hold_active"
				recovery = "Clear the active controller authority hold via a trusted recovery receipt before verification."
			case retryState.budgetExhausted:
				holdReason = "retry_budget_exhausted"
				recovery = fmt.Sprintf("Verification retry budget exhausted (%d/%d attempts across closures); new closure_digest does not reset retry budgets.", retryState.attemptsUsed, retryState.budgetLimit)
			case retryState.cooldownActive:
				holdReason = "cooldown_active"
				ts := retryState.cooldownUntil.UTC()
				dec.RetryAfter = &ts
				recovery = fmt.Sprintf("Wait until cooldown expires at %s before retrying verification.", ts.Format(time.RFC3339))
			case entryPoint == CapabilityScheduleEntryPriorityP0 && !isP0Parent:
				holdReason = "preempted_by_priority_p0_drain"
				recovery = "Drain active priority:p0 work before scheduling non-P0 capability verification."
			}

			if hasManualVerify {
				if gapCode == "" {
					gapCode = CapabilityGraphGapRevisionUnproved
				}
				if holdReason == "" {
					holdReason = fmt.Sprintf("manual_stage_verify_incomplete_evidence:%s", gapCode)
				} else if !strings.HasPrefix(holdReason, "manual_stage_verify_") {
					holdReason = fmt.Sprintf("manual_stage_verify_hold:%s:%s", gapCode, holdReason)
				}
				if recovery == "" {
					recovery = fmt.Sprintf("Resolve incomplete capability evidence (%d/%d proved merged) before requesting stage:verify.", parent.ProvedMergedCount, parent.DeclaredRequiredCount)
				}
				dec.Action = CapabilityDispatchActionHoldVisible
			} else if holdReason != "" || len(parent.Gaps) > 0 {
				dec.Action = CapabilityDispatchActionHoldVisible
			} else {
				dec.Action = CapabilityDispatchActionNotReady
			}

			dec.GapCode = gapCode
			dec.HoldReason = holdReason
			dec.RecoveryAction = sanitizeRefreshMessage(recovery, "", in.ScheduleOptions.KnownSecrets)
			dec.Receipt = findReceiptInMap(receiptsByDispatchKey, workKey, closureDigest)
			res.Decisions = append(res.Decisions, dec)
			continue
		}

		// 5. Enforce concurrency cap before reserving a new job.
		if in.ScheduleOptions.MaxConcurrentVerifyJobs > 0 && activeVerifyCount >= in.ScheduleOptions.MaxConcurrentVerifyJobs {
			dec.Action = CapabilityDispatchActionHoldVisible
			dec.HoldReason = "concurrency_limit_reached"
			dec.RecoveryAction = fmt.Sprintf("Wait for active verification jobs (%d/%d) to complete before dispatching.", activeVerifyCount, in.ScheduleOptions.MaxConcurrentVerifyJobs)
			dec.Receipt = findReceiptInMap(receiptsByDispatchKey, workKey, closureDigest)
			res.Decisions = append(res.Decisions, dec)
			continue
		}

		// 6. Enforce independent verifier assignment (never self-verify).
		builderGroups := collectParentBuilderGroupsFromParentResult(parent, parentObs, hasParentObs, prByRef, ctrlExport, in.ScheduleOptions.BuilderGroupsByParent[parentRef])
		verifierOK, verifierPrincipal, verifierGroup, verifierHoldReason := selectIndependentVerifier(
			in.ScheduleOptions.AvailableVerifiers,
			ctrlExport,
			builderGroups,
			parentRef.Repository,
		)
		if !verifierOK {
			dec.Action = CapabilityDispatchActionHoldVisible
			dec.GapCode = CapabilityGraphGapAuthorityUnproved
			dec.HoldReason = verifierHoldReason
			dec.RecoveryAction = "Assign an independent verifier from a distinct independence group than the slice builders."
			dec.Receipt = findReceiptInMap(receiptsByDispatchKey, workKey, closureDigest)
			res.Decisions = append(res.Decisions, dec)
			continue
		}

		// 7. Atomically reserve the single dispatch receipt bound to
		//    (repository, target_key, stage, closure_digest).
		//    When reclaiming a crashed pre-submission reservation, preserve its exact deterministic JobID.
		jobID := BuildCapabilityVerifyJobID(workKey, closureDigest)
		if existing, ok := receiptsByDispatchKey[dispatchKey]; ok && existing.Status == CapabilityGraphDispatchStatusReserved && strings.TrimSpace(existing.JobID) != "" {
			jobID = existing.JobID
		}
		var reservedAt *time.Time
		if !now.IsZero() {
			ts := now
			reservedAt = &ts
		}
		rec := CapabilityGraphDispatchReceipt{
			Key:           workKey,
			ClosureDigest: closureDigest,
			JobID:         jobID,
			GenerationID:  in.Result.Generation.GenerationID,
			Status:        CapabilityGraphDispatchStatusReserved,
			ReservedAt:    reservedAt,
		}
		receiptsByDispatchKey[dispatchKey] = rec
		activeVerifyCount++

		rcCopy := rec
		dec.Action = CapabilityDispatchActionDispatchVerify
		dec.SubmitNewJob = true
		dec.JobID = jobID
		dec.VerifierPrincipal = verifierPrincipal
		dec.VerifierGroup = verifierGroup
		dec.Receipt = &rcCopy
		res.NewDispatchesCount++
		res.Decisions = append(res.Decisions, dec)
	}

	res.Receipts = mapValuesDispatchReceipts(receiptsByDispatchKey)
	return res, nil
}

// --- Internal evaluation, gating, and reconciliation helpers ---

func normalizeCapabilityScheduleEntryPoint(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case CapabilityScheduleEntryPriorityP0, "p0", "priority:p0":
		return CapabilityScheduleEntryPriorityP0
	case CapabilityScheduleEntryManualVerify, "manual", LabelStageVerify:
		return CapabilityScheduleEntryManualVerify
	default:
		return CapabilityScheduleEntryOrdinaryStage2
	}
}

func isOpenParentCapabilityObservation(iss CapabilityGraphIssueObservation) bool {
	if IsCapabilityIssue(iss.Issue) {
		return true
	}
	if iss.Decomposition != nil {
		return true
	}
	for _, cp := range iss.CommentPages {
		for _, c := range cp.Comments {
			if strings.Contains(c.Body, "planfi-decomposition:") || strings.Contains(c.Body, "planfi-capability-meta:") {
				return true
			}
		}
	}
	return false
}

func isCoverageMissingGapCode(code string) bool {
	switch code {
	case CapabilityGraphGapRootPageFailed,
		CapabilityGraphGapChildMissing,
		CapabilityGraphGapCommentPageUnreadable,
		CapabilityGraphGapPrerequisiteAbsent,
		CapabilityGraphGapRateLimited,
		CapabilityGraphGapSourceUnavailable:
		return true
	default:
		return false
	}
}

func firstRootGapCode(gaps []CapabilityGraphGap) string {
	for _, g := range gaps {
		if g.Scope == "root" || g.Scope == "global" {
			return g.Code
		}
	}
	return CapabilityGraphGapSourceUnavailable
}

func primaryGapCodeForHold(parentGaps, topGaps []CapabilityGraphGap, holdReason string) string {
	if len(parentGaps) > 0 {
		return parentGaps[0].Code
	}
	for _, g := range topGaps {
		if g.Scope == "root" || g.Scope == "global" {
			return g.Code
		}
	}
	switch {
	case strings.Contains(holdReason, "human_hold"),
		strings.Contains(holdReason, "authority_hold"),
		strings.Contains(holdReason, "verifier"):
		return CapabilityGraphGapAuthorityUnproved
	case strings.Contains(holdReason, "arch_"),
		strings.Contains(holdReason, "incomplete"),
		strings.Contains(holdReason, "proof_suspended"):
		return CapabilityGraphGapRevisionUnproved
	default:
		return ""
	}
}

func hasSuspensionGap(gaps []CapabilityGraphGap) bool {
	for _, g := range gaps {
		if g.Code == CapabilityGraphGapRevisionUnproved &&
			(strings.Contains(strings.ToLower(g.Message), "reopen") ||
				strings.Contains(strings.ToLower(g.Message), "revocation") ||
				strings.Contains(strings.ToLower(g.Message), "invalidated")) {
			return true
		}
	}
	return false
}

func evaluateParentArchitectureGate(
	parentRef CapabilityGraphRepoIssueRef,
	parentObs CapabilityGraphIssueObservation,
	combinedParent Issue,
	hasParentObs bool,
	ev CapabilityGraphParentEvidence,
	evOpts CapabilityGraphEvidenceOptions,
	cfg Config,
	liveMode bool,
) (string, *CapabilityGraphGap) {
	if !hasParentObs || cfg.DisableArchitectureApproval {
		return "", nil
	}

	archOpts := ArchApprovalOptions{
		ADRRootDir:              nonEmptyOrDefault(evOpts.ADRRootDir, cfg.ADRRootDir),
		ADRDocuments:            evOpts.ADRDocuments,
		MaxArchReviewAttempts:   cfg.MaxArchReviewAttempts,
		HasMaterializedChildren: ev.DeclaredRequiredCount+ev.DeclaredCorrectiveCount > 0,
	}

	// 1. Check explicit trusted planfi-arch-review comments even when children
	//    are already materialized (catches altered specs/ADRs or REVISE/NEEDS_HUMAN).
	reviews, _ := ResolveArchReviews(combinedParent)
	if len(reviews) > 0 {
		latest := reviews[len(reviews)-1]
		verdict := strings.ToUpper(strings.TrimSpace(latest.Verdict))
		switch verdict {
		case "NEEDS_HUMAN":
			return "arch_approval_needs_human", &CapabilityGraphGap{
				Code:           CapabilityGraphGapAuthorityUnproved,
				Scope:          "parent",
				Repository:     parentRef.Repository,
				Issue:          parentRef.Number,
				Message:        fmt.Sprintf("architecture review for %s returned NEEDS_HUMAN", parentRef),
				RecoveryAction: "Resolve architecture review NEEDS_HUMAN findings with a maintainer before verifying.",
			}
		case "REVISE":
			return "arch_approval_revise", &CapabilityGraphGap{
				Code:           CapabilityGraphGapRevisionUnproved,
				Scope:          "parent",
				Repository:     parentRef.Repository,
				Issue:          parentRef.Number,
				Message:        fmt.Sprintf("architecture review for %s returned REVISE", parentRef),
				RecoveryAction: "Update the specification and obtain independent architecture APPROVE before verifying.",
			}
		case "APPROVE":
			// Enforce structural anti-bypass checks even on grandfathered capabilities
			// that carry an explicit planfi-arch-review comment.
			if latest.Issue != 0 && latest.Issue != parentRef.Number {
				return "arch_approval_invalid", &CapabilityGraphGap{
					Code:           CapabilityGraphGapAuthorityUnproved,
					Scope:          "parent",
					Repository:     parentRef.Repository,
					Issue:          parentRef.Number,
					Message:        fmt.Sprintf("architecture review references #%d instead of %s", latest.Issue, parentRef),
					RecoveryAction: "Record an independent architecture APPROVE targeting this parent capability.",
				}
			}
			if strings.TrimSpace(latest.ReviewerIdentity) == "" || len(nonEmptyTrimmed(latest.BlockingFindings)) > 0 {
				return "arch_approval_invalid", &CapabilityGraphGap{
					Code:           CapabilityGraphGapAuthorityUnproved,
					Scope:          "parent",
					Repository:     parentRef.Repository,
					Issue:          parentRef.Number,
					Message:        fmt.Sprintf("architecture APPROVE on %s is missing reviewer_identity or carries blocking findings", parentRef),
					RecoveryAction: "Record a clean independent architecture APPROVE with reviewer_identity and zero blocking findings.",
				}
			}
			if specAuthor := strings.TrimSpace(latest.SpecAuthorIdentity); specAuthor != "" &&
				NormalizeIndependenceGroup(latest.ReviewerIdentity) == NormalizeIndependenceGroup(specAuthor) {
				return "arch_approval_self_approved", &CapabilityGraphGap{
					Code:           CapabilityGraphGapAuthorityUnproved,
					Scope:          "parent",
					Repository:     parentRef.Repository,
					Issue:          parentRef.Number,
					Message:        fmt.Sprintf("architecture review on %s was self-approved by independence group %q", parentRef, NormalizeIndependenceGroup(latest.ReviewerIdentity)),
					RecoveryAction: "Obtain architecture APPROVE from a distinct independence group.",
				}
			}
			// Validate spec & ADR digest freshness against current parent evidence.
			currentSpec := ev.SpecDigestSHA256
			if currentSpec == "" {
				currentSpec = ComputeSpecDigest(combinedParent)
			}
			revSpec := strings.ToLower(strings.TrimSpace(latest.SpecDigestSHA256))
			if revSpec != "" && currentSpec != "" && revSpec != currentSpec {
				return "arch_approval_stale_spec", &CapabilityGraphGap{
					Code:           CapabilityGraphGapRevisionUnproved,
					Scope:          "parent",
					Repository:     parentRef.Repository,
					Issue:          parentRef.Number,
					Message:        fmt.Sprintf("approved architecture review spec_digest_sha256 %s disagrees with current %s on %s", shortSHA(revSpec), shortSHA(currentSpec), parentRef),
					RecoveryAction: "Re-run independent architecture approval after specification changes.",
				}
			}
			citedIDs := CanonicalizeADRIDs(latest.ADRIDs)
			if len(citedIDs) > 0 {
				docs, missing, conflicts := ResolveADRDocuments(combinedParent, citedIDs, archOpts)
				if len(missing) > 0 || len(conflicts) > 0 {
					return "arch_approval_adr_unreadable", &CapabilityGraphGap{
						Code:           CapabilityGraphGapRevisionUnproved,
						Scope:          "parent",
						Repository:     parentRef.Repository,
						Issue:          parentRef.Number,
						Message:        fmt.Sprintf("cannot resolve governed ADR(s) for %s (missing=%v conflicts=%v)", parentRef, missing, conflicts),
						RecoveryAction: "Restore governed ADR documents before verifying capability.",
					}
				}
				currentADRDigest, _ := ComputeADRDigest(citedIDs, docs)
				revADR := strings.ToLower(strings.TrimSpace(latest.ADRDigestSHA256))
				if currentADRDigest != "" && revADR != "" && revADR != currentADRDigest {
					return "arch_approval_stale_adr", &CapabilityGraphGap{
						Code:           CapabilityGraphGapRevisionUnproved,
						Scope:          "parent",
						Repository:     parentRef.Repository,
						Issue:          parentRef.Number,
						Message:        fmt.Sprintf("approved architecture review adr_digest_sha256 %s disagrees with current ADR digest %s on %s", shortSHA(revADR), shortSHA(currentADRDigest), parentRef),
						RecoveryAction: "Re-approve architecture review against the updated ADR documents before verifying.",
					}
				}
			}
		default:
			return "arch_approval_invalid", &CapabilityGraphGap{
				Code:           CapabilityGraphGapAuthorityUnproved,
				Scope:          "parent",
				Repository:     parentRef.Repository,
				Issue:          parentRef.Number,
				Message:        fmt.Sprintf("architecture review on %s has invalid verdict %q", parentRef, latest.Verdict),
				RecoveryAction: "Record a valid independent architecture APPROVE verdict.",
			}
		}
	}

	// 2. Run ValidateArchApproval for non-exempt capabilities (e.g. zero children
	//    or explicit arch-review:required without materialized children).
	archRes := ValidateArchApproval(combinedParent, archOpts)
	if archRes.GateRequired && !archRes.Approved {
		code := CapabilityGraphGapRevisionUnproved
		if archRes.Status == "missing" || archRes.Status == "invalid" || archRes.Status == "needs_human" {
			code = CapabilityGraphGapAuthorityUnproved
		}
		msg := fmt.Sprintf("architecture approval gate not satisfied for %s (status=%s)", parentRef, archRes.Status)
		if len(archRes.Errors) > 0 {
			msg = archRes.Errors[0].Message
		}
		return "arch_approval_" + archRes.Status, &CapabilityGraphGap{
			Code:           code,
			Scope:          "parent",
			Repository:     parentRef.Repository,
			Issue:          parentRef.Number,
			Message:        msg,
			RecoveryAction: "Obtain valid independent architecture approval before scheduling verification.",
		}
	}

	// 3. Verify explicit parent ApprovedADRIDs against current ADR documents when
	//    documents or ADRRootDir are supplied.
	if len(ev.ApprovedADRIDs) > 0 && (len(evOpts.ADRDocuments) > 0 || strings.TrimSpace(archOpts.ADRRootDir) != "") {
		docs, missing, conflicts := ResolveADRDocuments(combinedParent, ev.ApprovedADRIDs, archOpts)
		if len(missing) > 0 || len(conflicts) > 0 {
			return "governed_adr_unreadable", &CapabilityGraphGap{
				Code:           CapabilityGraphGapRevisionUnproved,
				Scope:          "parent",
				Repository:     parentRef.Repository,
				Issue:          parentRef.Number,
				Message:        fmt.Sprintf("governed ADR(s) for %s unreadable (missing=%v conflicts=%v)", parentRef, missing, conflicts),
				RecoveryAction: "Provide valid governed ADR documents before verifying.",
			}
		}
		computedDigest, _ := ComputeADRDigest(ev.ApprovedADRIDs, docs)
		if computedDigest != "" && ev.ADRDigestSHA256 != "" && computedDigest != ev.ADRDigestSHA256 {
			return "governed_adr_altered", &CapabilityGraphGap{
				Code:           CapabilityGraphGapRevisionUnproved,
				Scope:          "parent",
				Repository:     parentRef.Repository,
				Issue:          parentRef.Number,
				Message:        fmt.Sprintf("governed ADR digest %s disagrees with pinned %s on %s", shortSHA(computedDigest), shortSHA(ev.ADRDigestSHA256), parentRef),
				RecoveryAction: "Re-approve and update pinned ADR digest before verifying.",
			}
		}
	}

	_ = parentObs
	_ = liveMode
	return "", nil
}

type parentCompletenessEvalSummary struct {
	extraGaps []CapabilityGraphGap
}

func buildEvaluatedCapabilityStatus(
	parentRef CapabilityGraphRepoIssueRef,
	parentObs CapabilityGraphIssueObservation,
	combinedParent Issue,
	parentComments []Comment,
	hasParentObs bool,
	ev CapabilityGraphParentEvidence,
	issueByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphIssueObservation,
	prByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphPRObservation,
	evOpts CapabilityGraphEvidenceOptions,
	cfg Config,
	liveMode bool,
) (CapabilityStatus, parentCompletenessEvalSummary) {
	var summary parentCompletenessEvalSummary

	st := CapabilityStatus{
		CapabilityIssue: parentRef.Number,
		Title:           parentObs.Title,
		State:           parentObs.State,
		Stage:           issueStage(parentObs.Labels),
		ADRIDs:          append([]string(nil), ev.ApprovedADRIDs...),
		ADRDigestSHA256: ev.ADRDigestSHA256,
	}

	// Prerequisites & cycle status.
	for _, prq := range ev.Prerequisites {
		if !prq.Verified {
			st.BlockedBy = appendUniqueInt(st.BlockedBy, prq.Prerequisite.Number)
		}
	}
	sort.Ints(st.BlockedBy)
	for _, g := range ev.Gaps {
		if g.Code == CapabilityGraphGapDependencyCycle {
			st.DependencyCycle = true
			if g.Issue > 0 {
				st.BlockedBy = appendUniqueInt(st.BlockedBy, g.Issue)
			}
		}
	}
	sort.Ints(st.BlockedBy)

	// Parent capability metadata & criteria.
	meta := ResolveCapabilityMeta(combinedParent)
	requiredACs := make(map[string]bool)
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

	coveredACs := make(map[string]bool)
	correctiveCount := 0
	totalExecutions := st.TotalWorkerExecutions
	totalTokens := st.TotalTokens
	totalDuration := st.CumulativeDurationSeconds

	// Populate ChildIssues from deterministically sorted ev.Slices.
	for _, sl := range ev.Slices {
		cObs, hasChild := issueByRef[sl.Issue.Normalized()]
		var sm *SliceMeta
		if hasChild {
			cComments, _ := collectIssueComments(cObs, "slice", sl.Issue.Normalized(), CapabilityGraphPolicy{})
			sm = trustedSliceMeta(cObs.Issue, cComments, liveMode)
		}

		cp := ChildProgress{
			Number:       sl.Issue.Number,
			Title:        cObs.Title,
			SliceKey:     sl.SliceKey,
			State:        nonEmptyOrDefault(sl.IssueState, cObs.State),
			Stage:        issueStage(cObs.Labels),
			Merged:       sl.Merged,
			IsCorrective: sl.Role == CapabilityGraphSliceRoleCorrective,
		}
		if len(sl.ProvedPRs) > 0 {
			cp.MergedPR = sl.ProvedPRs[0].Number
		}
		if len(sl.OpenPRs) > 0 {
			cp.OpenPR = sl.OpenPRs[0]
		}
		if sm != nil {
			cp.SatisfiesCriteria = append([]string(nil), sm.SatisfiesCriteria...)
			if sm.IsCorrective {
				cp.IsCorrective = true
			}
		}
		if cp.IsCorrective {
			correctiveCount++
		}

		if hasChild {
			if cObs.WorkerTokens > 0 && (meta == nil || meta.TotalTokens == 0) {
				totalTokens += cObs.WorkerTokens
			}
			if cObs.WorkerDurationSeconds > 0 && (meta == nil || meta.CumulativeDurationSeconds == 0) {
				totalDuration += cObs.WorkerDurationSeconds
			}
			if cObs.Attempts > 0 && (meta == nil || meta.TotalWorkerExecutions == 0) {
				totalExecutions += cObs.Attempts
			}
		}

		st.ChildrenTotal++
		if sl.Merged {
			st.ChildrenMerged++
			if sm != nil {
				for _, acID := range sm.SatisfiesCriteria {
					if len(requiredACs) == 0 || requiredACs[acID] {
						coveredACs[acID] = true
					}
				}
			}
		} else if !hasChild || isOpen(cObs.State) {
			if len(sl.OpenPRs) > 0 {
				st.ChildrenInFlight++
			} else if len(sl.Gaps) > 0 || (hasChild && hasLabel(cObs.Labels, "needs-human")) {
				st.ChildrenBlocked++
			} else if cp.Stage == "ready" {
				cp.Runnable = true
				st.ChildrenRunnable++
			} else {
				st.ChildrenBlocked++
			}
		} else {
			// Closed child issue without proved merge PR!
			st.ChildrenBlocked++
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

	// Extract trusted completeness reports on the parent capability.
	var reports []observedCompletenessReport
	if hasParentObs {
		reports, _ = extractTrustedCompletenessReports(parentObs, parentComments, liveMode)
	}
	if len(reports) > st.VerificationAttempts {
		st.VerificationAttempts = len(reports)
	}

	allChildrenMerged := st.ChildrenTotal > 0 && st.ChildrenMerged == st.ChildrenTotal

	if len(reports) > 0 {
		latest := reports[len(reports)-1]
		verSHA := strings.ToLower(strings.TrimSpace(latest.report.VerificationSHA))
		// Validate using ValidateCompletenessReportWithOptions against the report's
		// own verified revision SHA so unrelated branch commits never invalidate an
		// unchanged verified closure (INV-0005-02 / INV-0005-06).
		// Preserve legacy zero-ADR report compatibility: enforce ExpectedADRDigest
		// whenever governed ADRs are attached or the report itself supplies a digest.
		expectedADRDigest := ""
		if len(ev.ApprovedADRIDs) > 0 || strings.TrimSpace(latest.report.ADRDigestSHA256) != "" {
			expectedADRDigest = ev.ADRDigestSHA256
		}
		val := ValidateCompletenessReportWithOptions(combinedParent, latest.report, verSHA, CompletenessValidationOptions{
			ADRRootDir:        nonEmptyOrDefault(evOpts.ADRRootDir, cfg.ADRRootDir),
			ADRDir:            evOpts.ADRDir,
			ADRDocuments:      evOpts.ADRDocuments,
			ExpectedADRIDs:    ev.ApprovedADRIDs,
			ExpectedADRDigest: expectedADRDigest,
		})
		fullSHAValid := authorityFullSHARe.MatchString(verSHA)

		st.VerificationSHA = latest.report.VerificationSHA
		st.CriteriaVerified = latest.report.CriteriaVerified
		if val.Valid {
			st.BlockingGaps = append([]BlockingGap(nil), latest.report.BlockingGaps...)
		}
		if len(latest.report.ADRIDs) > 0 {
			st.ADRIDs = CanonicalizeADRIDs(latest.report.ADRIDs)
		}
		if strings.TrimSpace(latest.report.ADRDigestSHA256) != "" {
			st.ADRDigestSHA256 = strings.TrimSpace(latest.report.ADRDigestSHA256)
		}
		st.ArchitecturalChecksTotal = len(latest.report.ArchitecturalChecks)
		verifiedArch := 0
		for _, chk := range latest.report.ArchitecturalChecks {
			if strings.EqualFold(strings.TrimSpace(chk.Status), ArchCheckVerified) {
				verifiedArch++
			}
		}
		st.ArchitecturalChecksVerified = verifiedArch

		// Check whether this report binds to the current closure (via closure_digest
		// or legacy merge-timestamp/slice coverage check).
		reportMatchesClosure := doesParentReportCoverCurrentClosure(latest, ev, prByRef)

		// Verify assigned reviewer / reviewer group if configured.
		reviewerOK := true
		if assigned, ok := evOpts.AssignedReviewerByIssue[parentRef]; ok && strings.TrimSpace(assigned) != "" {
			actualReviewer := nonEmptyOrDefault(latest.extras.Reviewer, latest.author)
			if !strings.EqualFold(strings.TrimSpace(actualReviewer), strings.TrimSpace(assigned)) {
				reviewerOK = false
				summary.extraGaps = appendUniqueCapabilityGraphGap(summary.extraGaps, CapabilityGraphGap{
					Code:           CapabilityGraphGapAuthorityUnproved,
					Scope:          "parent",
					Repository:     parentRef.Repository,
					Issue:          parentRef.Number,
					Message:        fmt.Sprintf("parent %s completeness report reviewer %q disagrees with assigned reviewer %q", parentRef, actualReviewer, assigned),
					RecoveryAction: "Obtain completeness verification from the assigned independent verifier.",
				})
			}
		}
		if assignedGroup, ok := evOpts.AssignedGroupByIssue[parentRef]; ok && strings.TrimSpace(assignedGroup) != "" {
			actualGroup := NormalizeIndependenceGroup(nonEmptyOrDefault(latest.extras.ReviewerGroup, nonEmptyOrDefault(latest.extras.Reviewer, latest.author)))
			wantGroup := NormalizeIndependenceGroup(assignedGroup)
			if actualGroup == "" || actualGroup != wantGroup {
				reviewerOK = false
				summary.extraGaps = appendUniqueCapabilityGraphGap(summary.extraGaps, CapabilityGraphGap{
					Code:           CapabilityGraphGapAuthorityUnproved,
					Scope:          "parent",
					Repository:     parentRef.Repository,
					Issue:          parentRef.Number,
					Message:        fmt.Sprintf("parent %s completeness report reviewer group %q disagrees with assigned group %q", parentRef, actualGroup, wantGroup),
					RecoveryAction: "Obtain completeness verification from the assigned independent reviewer group.",
				})
			}
		}

		verdict := strings.ToLower(strings.TrimSpace(latest.report.Verdict))
		if val.Valid && fullSHAValid && reviewerOK && verdict == "complete" && allChildrenMerged && ev.ClosureProved && reportMatchesClosure && !ev.Suspended {
			st.VerificationStatus = "verified"
			if !parentObs.CreatedAt.IsZero() && !latest.report.VerifiedAt.IsZero() && !latest.report.VerifiedAt.Before(parentObs.CreatedAt) {
				st.LeadTimeSeconds = int64(latest.report.VerifiedAt.Sub(parentObs.CreatedAt).Seconds())
			}
		} else if val.Valid && verdict == "incomplete" {
			if amendmentReason := adrAmendmentEscalationReason(parentRef.Number, latest.report); amendmentReason != "" {
				st.VerificationStatus = "needs_human"
				st.EscalationReason = amendmentReason
			} else if reportMatchesClosure || !ev.ClosureProved {
				// Unchanged incomplete closure (or corrective slice still unmerged):
				// keep status "incomplete" -> zero redispatches.
				st.VerificationStatus = "incomplete"
			} else {
				// New proved closure after incomplete report (e.g., corrective slice merged):
				// eligible for one new verification subject to existing retry budgets!
				st.VerificationStatus = "eligible"
			}
		} else {
			if val.StaleADRRevision {
				summary.extraGaps = appendUniqueCapabilityGraphGap(summary.extraGaps, CapabilityGraphGap{
					Code:           CapabilityGraphGapRevisionUnproved,
					Scope:          "parent",
					Repository:     parentRef.Repository,
					Issue:          parentRef.Number,
					Message:        fmt.Sprintf("parent %s completeness report failed ADR validation: %s", parentRef, strings.Join(val.Errors, "; ")),
					RecoveryAction: "Re-verify capability against current approved ADR revision.",
				})
			}
			if allChildrenMerged && ev.ClosureProved && !ev.Suspended {
				st.VerificationStatus = "eligible"
			} else {
				st.VerificationStatus = "pending"
			}
		}
	} else if hasParentObs && hasLabel(parentObs.Labels, "needs-human") {
		st.VerificationStatus = "needs_human"
		st.EscalationReason = "blocked by needs-human label; awaiting maintainer direction"
	} else if allChildrenMerged && ev.ClosureProved && !ev.Suspended {
		st.VerificationStatus = "eligible"
	} else {
		st.VerificationStatus = "pending"
	}

	// Enforce remediation / verification limits (never reset by new closure_digest).
	if reason := checkRemediationLimits(st, cfg); reason != "" {
		st.RemediationLimitExceeded = true
		st.RemediationLimitReason = reason
		if st.VerificationStatus != "verified" {
			st.VerificationStatus = "needs_human"
			st.EscalationReason = reason
		}
	}
	if hasParentObs && hasLabel(parentObs.Labels, "needs-human") && st.VerificationStatus != "verified" {
		st.VerificationStatus = "needs_human"
		if st.EscalationReason == "" {
			st.EscalationReason = "blocked by needs-human label; awaiting maintainer direction"
		}
	}

	st.SummaryText = FormatCapabilitySummary(st)
	return st, summary
}

func doesParentReportCoverCurrentClosure(
	rep observedCompletenessReport,
	ev CapabilityGraphParentEvidence,
	prByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphPRObservation,
) bool {
	repClosure := strings.ToLower(strings.TrimSpace(rep.extras.ClosureDigest))
	if repClosure != "" {
		return ev.ClosureDigest.Actionable && repClosure == ev.ClosureDigest.Digest
	}
	if !ev.ClosureProved {
		return false
	}
	// Legacy report without closure_digest: verify no proved slice PR merged
	// strictly after the report's verified/created timestamp.
	reportTime := rep.report.VerifiedAt
	if reportTime.IsZero() {
		reportTime = rep.createdAt
	}
	if reportTime.IsZero() {
		return true
	}
	for _, sl := range ev.Slices {
		for _, pr := range sl.ProvedPRs {
			prRef := CapabilityGraphRepoIssueRef{Repository: pr.Repository, Number: pr.Number}.Normalized()
			if pObs, ok := prByRef[prRef]; ok && pObs.MergedAt != nil && pObs.MergedAt.After(reportTime) {
				return false
			}
		}
	}
	return true
}

type capabilityVerifyRetryState struct {
	attemptsUsed        int
	budgetLimit         int
	budgetExhausted     bool
	authorityHoldActive bool
	cooldownActive      bool
	cooldownUntil       time.Time
}

func inspectCapabilityVerifyRetryState(
	workKey WorkItemKey,
	parentRef CapabilityGraphRepoIssueRef,
	capStatus CapabilityStatus,
	receipts []CapabilityGraphDispatchReceipt,
	jobs []CapabilityDispatchJobRecord,
	export *ControllerObservationExport,
	cfg Config,
	policy WorkItemRetryPolicy,
	now time.Time,
	explicitCooldown time.Time,
) capabilityVerifyRetryState {
	normKey := NormalizeWorkItemKey(workKey)
	st := capabilityVerifyRetryState{}

	// Determine effective retry budget limit (minimum of non-zero policy/config bounds).
	budgetLimit := policy.MaxUnproductiveAttempts
	if cfg.MaxVerificationAttempts > 0 && (budgetLimit <= 0 || cfg.MaxVerificationAttempts < budgetLimit) {
		budgetLimit = cfg.MaxVerificationAttempts
	}
	if budgetLimit <= 0 {
		budgetLimit = DefaultMaxUnproductiveAttempts
	}
	st.budgetLimit = budgetLimit

	// Determine latest active epoch and its start timestamp for this work item
	// (advanced ONLY by explicit authorized recovery receipts, NEVER by a new
	// closure_digest).
	activeEpoch := 0
	var epochStartAt time.Time
	if export != nil {
		for _, ep := range export.Epochs {
			if !epochMatchesVerifyTarget(ep, normKey, parentRef) {
				continue
			}
			if ep.Epoch > activeEpoch {
				activeEpoch = ep.Epoch
				if ep.EpochStartedAt != nil && !ep.EpochStartedAt.IsZero() {
					epochStartAt = ep.EpochStartedAt.UTC()
				}
			}
		}
		for _, ep := range export.Epochs {
			if !epochMatchesVerifyTarget(ep, normKey, parentRef) {
				continue
			}
			if ep.Epoch == activeEpoch && ep.ActiveHold {
				st.authorityHoldActive = true
			}
		}
		for _, rcpt := range export.DecisionReceipts {
			if !isWorkItemRetryReceiptKind(rcpt.Kind) || rcpt.Issue != parentRef.Number {
				continue
			}
			rcptRepo := strings.ToLower(strings.TrimSpace(rcpt.Repository))
			if rcptRepo != "" && rcptRepo != normKey.Repository {
				continue
			}
			rcptStage := strings.ToLower(strings.TrimSpace(rcpt.Stage))
			if rcptStage != "" && rcptStage != CapabilityStageVerify {
				continue
			}
			if rcpt.ToEpoch > activeEpoch {
				activeEpoch = rcpt.ToEpoch
				st.authorityHoldActive = false
				if rcpt.AppliedAt != nil && !rcpt.AppliedAt.IsZero() {
					epochStartAt = rcpt.AppliedAt.UTC()
				}
			}
		}
	}

	// Count prior verification attempts across ALL closure digests in the current epoch:
	// 1. CapStatus.VerificationAttempts (completeness reports + metadata)
	// 2. Completed/invalidated durable dispatch receipts for this WorkItemKey
	// 3. Budget-consuming failed WorkItemExecutions in ControllerExport for this WorkItemKey
	// 4. Failed JobStore records for this WorkItemKey
	attemptsFromMeta := capStatus.VerificationAttempts
	completedReceiptDigests := make(map[string]bool)
	for _, r := range receipts {
		if NormalizeWorkItemKey(r.Key) != normKey {
			continue
		}
		if r.Status == CapabilityGraphDispatchStatusCompleted {
			completedReceiptDigests[strings.ToLower(strings.TrimSpace(r.ClosureDigest))] = true
		}
	}
	attemptsUsed := attemptsFromMeta
	if len(completedReceiptDigests) > attemptsUsed {
		attemptsUsed = len(completedReceiptDigests)
	}

	var latestCooldown time.Time
	considerCooldown := func(t time.Time) {
		if t.IsZero() {
			return
		}
		u := t.UTC()
		if u.After(latestCooldown) {
			latestCooldown = u
		}
	}
	considerCooldown(explicitCooldown)

	failedExecCount := 0
	if export != nil {
		for _, ex := range export.WorkItemExecutions {
			if !executionMatchesVerifyWorkKey(ex, normKey, parentRef) {
				continue
			}
			if !epochStartAt.IsZero() {
				exAt := ex.CompletedAt
				if exAt == nil {
					exAt = ex.StartedAt
				}
				if exAt != nil && !exAt.IsZero() && exAt.UTC().Before(epochStartAt) {
					continue
				}
			}
			if ex.CooldownUntil != nil && !ex.CooldownUntil.IsZero() {
				considerCooldown(*ex.CooldownUntil)
			}
			outcome := strings.ToLower(strings.TrimSpace(ex.Outcome))
			if outcome == "success" || outcome == "succeeded" || outcome == "completed" {
				continue
			}
			fc := strings.TrimSpace(ex.FailureClass)
			if fc == "" {
				fc = DefaultFailureClassForSubcode(strings.TrimSpace(ex.FailureSubcode))
			}
			if fc == "" {
				fc = FailureClassImplementationDefect
			}
			rule, err := ResolveFailureRule(policy, fc, strings.TrimSpace(ex.FailureSubcode))
			if err == nil {
				if rule.ConsumesBudget {
					failedExecCount++
				}
				if rule.ImmediateEscalate {
					st.authorityHoldActive = true
				}
				if rule.CooldownSeconds > 0 {
					endAt := ex.CompletedAt
					if endAt == nil {
						endAt = ex.StartedAt
					}
					if endAt != nil && !endAt.IsZero() {
						considerCooldown(endAt.UTC().Add(time.Duration(rule.CooldownSeconds) * time.Second))
					}
				}
			} else {
				failedExecCount++
			}
		}
	}

	failedJobCount := 0
	for _, j := range jobs {
		if NormalizeWorkItemKey(j.Key) != normKey {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(j.Status), CapabilityJobStatusFailed) {
			failedJobCount++
			if j.CompletedAt != nil && !j.CompletedAt.IsZero() && policy.RetryCooldownSeconds > 0 {
				considerCooldown(j.CompletedAt.UTC().Add(time.Duration(policy.RetryCooldownSeconds) * time.Second))
			}
		}
	}

	if failedExecCount > failedJobCount {
		attemptsUsed += failedExecCount
	} else {
		attemptsUsed += failedJobCount
	}

	st.attemptsUsed = attemptsUsed
	if attemptsUsed >= budgetLimit {
		st.budgetExhausted = true
	}
	if !latestCooldown.IsZero() && !now.IsZero() && now.Before(latestCooldown) {
		st.cooldownActive = true
		st.cooldownUntil = latestCooldown
	}
	return st
}

func epochMatchesVerifyTarget(ep ControllerEpochObservation, normKey WorkItemKey, parentRef CapabilityGraphRepoIssueRef) bool {
	if ep.Issue != parentRef.Number {
		return false
	}
	repo := strings.ToLower(strings.TrimSpace(ep.Repository))
	if repo != "" && repo != normKey.Repository {
		return false
	}
	stage := strings.ToLower(strings.TrimSpace(ep.Stage))
	return stage == "" || stage == CapabilityStageVerify
}

func executionMatchesVerifyWorkKey(ex ControllerWorkItemExecution, normKey WorkItemKey, parentRef CapabilityGraphRepoIssueRef) bool {
	repo := strings.ToLower(strings.TrimSpace(ex.Repository))
	if repo != "" && repo != normKey.Repository {
		return false
	}
	stage := strings.ToLower(strings.TrimSpace(ex.Stage))
	if stage != "" && stage != CapabilityStageVerify {
		return false
	}
	tk := strings.ToLower(strings.TrimSpace(ex.TargetKey))
	if tk != "" {
		return tk == normKey.TargetKey
	}
	return ex.Issue == parentRef.Number
}

func collectParentBuilderGroups(
	parentObs CapabilityGraphIssueObservation,
	hasParentObs bool,
	ev CapabilityGraphParentEvidence,
	prByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphPRObservation,
	export *ControllerObservationExport,
	explicitGroups []string,
) map[string]bool {
	groups := make(map[string]bool)
	addActorGroups := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		if g := NormalizeIndependenceGroup(trimmed); g != "" {
			groups[g] = true
		}
		if export != nil {
			for _, act := range export.AuthorizedActors {
				if strings.EqualFold(strings.TrimSpace(act.Principal), trimmed) ||
					strings.EqualFold(strings.TrimSpace(act.GitHubLogin), trimmed) {
					if mf := NormalizeIndependenceGroup(act.ModelFamily); mf != "" {
						groups[mf] = true
					}
				}
			}
		}
	}
	for _, g := range explicitGroups {
		addActorGroups(g)
	}
	for _, sl := range ev.Slices {
		for _, pr := range sl.ProvedPRs {
			ref := CapabilityGraphRepoIssueRef{Repository: pr.Repository, Number: pr.Number}.Normalized()
			if pObs, ok := prByRef[ref]; ok && strings.TrimSpace(pObs.Author) != "" {
				addActorGroups(pObs.Author)
			}
		}
	}
	_ = parentObs
	_ = hasParentObs
	return groups
}

func collectParentBuilderGroupsFromParentResult(
	parent CapabilityGraphParentResult,
	parentObs CapabilityGraphIssueObservation,
	hasParentObs bool,
	prByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphPRObservation,
	export *ControllerObservationExport,
	explicitGroups []string,
) map[string]bool {
	groups := make(map[string]bool)
	addActorGroups := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		if g := NormalizeIndependenceGroup(trimmed); g != "" {
			groups[g] = true
		}
		if export != nil {
			for _, act := range export.AuthorizedActors {
				if strings.EqualFold(strings.TrimSpace(act.Principal), trimmed) ||
					strings.EqualFold(strings.TrimSpace(act.GitHubLogin), trimmed) {
					if mf := NormalizeIndependenceGroup(act.ModelFamily); mf != "" {
						groups[mf] = true
					}
				}
			}
		}
	}
	for _, g := range explicitGroups {
		addActorGroups(g)
	}
	for _, sl := range parent.Slices {
		for _, pr := range sl.ProvedPRs {
			ref := CapabilityGraphRepoIssueRef{Repository: pr.Repository, Number: pr.Number}.Normalized()
			if pObs, ok := prByRef[ref]; ok && strings.TrimSpace(pObs.Author) != "" {
				addActorGroups(pObs.Author)
			}
		}
	}
	_ = parentObs
	_ = hasParentObs
	return groups
}

func selectIndependentVerifier(
	candidates []CapabilityGraphVerifierCandidate,
	export *ControllerObservationExport,
	builderGroups map[string]bool,
	repo string,
) (ok bool, principal, group, holdReason string) {
	pool := append([]CapabilityGraphVerifierCandidate(nil), candidates...)
	if len(pool) == 0 && export != nil && len(export.AuthorizedActors) > 0 {
		normRepo := strings.ToLower(strings.TrimSpace(repo))
		for _, act := range export.AuthorizedActors {
			if !act.CanAdjudicate {
				continue
			}
			if len(act.AllowedRepos) > 0 && !containsRepoFold(act.AllowedRepos, normRepo) {
				continue
			}
			pool = append(pool, CapabilityGraphVerifierCandidate{
				Principal:         strings.TrimSpace(act.Principal),
				ModelFamily:       strings.TrimSpace(act.ModelFamily),
				IndependenceGroup: NormalizeIndependenceGroup(nonEmptyOrDefault(act.ModelFamily, act.Principal)),
			})
		}
	}

	// When no verifier pool is configured (e.g. pure offline replay), we do not
	// fail closed on missing pool config; live controllers supply AvailableVerifiers
	// or AuthorizedActors so independent assignment is enforced.
	if len(pool) == 0 {
		return true, "", "", ""
	}

	sort.Slice(pool, func(i, j int) bool {
		if pool[i].Principal != pool[j].Principal {
			return pool[i].Principal < pool[j].Principal
		}
		return pool[i].IndependenceGroup < pool[j].IndependenceGroup
	})

	for _, cand := range pool {
		p := strings.TrimSpace(cand.Principal)
		if p == "" {
			continue
		}
		g := NormalizeIndependenceGroup(nonEmptyOrDefault(cand.IndependenceGroup, nonEmptyOrDefault(cand.ModelFamily, p)))
		if g == "" {
			continue
		}
		if builderGroups[g] {
			continue
		}
		return true, p, g, ""
	}
	return false, "", "", "no_independent_verifier_available"
}

func containsRepoFold(repos []string, target string) bool {
	for _, r := range repos {
		if strings.EqualFold(strings.TrimSpace(r), target) {
			return true
		}
	}
	return false
}

func evaluateStaticGlobalGateIsolation(
	gates CapabilityGraphGlobalGates,
	rootComplete bool,
	hasUsableObservation bool,
	gaps []CapabilityGraphGap,
	allParents []CapabilityGraphRepoIssueRef,
	parentDeps map[CapabilityGraphRepoIssueRef][]CapabilityGraphRepoIssueRef,
) CapabilityGraphGateDecision {
	decision := CapabilityGraphGateDecision{
		HeldReasonsByParent: make(map[string]string),
	}
	hasRootGap := !rootComplete || !hasUsableObservation
	heldSet := make(map[CapabilityGraphRepoIssueRef]string)
	for _, g := range gaps {
		if g.Scope == "root" || g.Scope == "global" {
			hasRootGap = true
			continue
		}
		ref := CapabilityGraphRepoIssueRef{Repository: g.Repository, Number: g.Issue}.Normalized()
		if ref.Valid() {
			if _, seen := heldSet[ref]; !seen {
				heldSet[ref] = fmt.Sprintf("parent_gap:%s", g.Code)
			}
		}
	}

	decision.RootCanProveP0Absence = !hasRootGap || gates.P0CoverageProved
	decision.GlobalGatesProved = gates.ProjectControlProved && gates.P0CoverageProved && gates.ActiveJobsProved && gates.CapacityProved

	holdAll := func(reason string) CapabilityGraphGateDecision {
		decision.GlobalHold = true
		decision.GlobalHoldReason = reason
		decision.LowerPriorityWorkHeld = true
		decision.HeldParents = append([]CapabilityGraphRepoIssueRef(nil), allParents...)
		for _, p := range allParents {
			decision.HeldReasonsByParent[p.String()] = reason
		}
		return decision
	}

	switch {
	case !gates.ProjectControlProved:
		return holdAll("global_gate_project_control_unproved")
	case !gates.P0CoverageProved && hasRootGap:
		return holdAll("incomplete_inventory_cannot_prove_p0_absence")
	case !gates.P0CoverageProved:
		return holdAll("global_gate_p0_coverage_unproved")
	case !gates.ActiveJobsProved:
		return holdAll("global_gate_active_jobs_unproved")
	case !gates.CapacityProved:
		return holdAll("global_gate_capacity_unproved")
	}

	// Propagate holds to dependents (cycle-safe BFS).
	dependentsByPrereq := make(map[CapabilityGraphRepoIssueRef][]CapabilityGraphRepoIssueRef)
	for dep, prereqs := range parentDeps {
		for _, pre := range prereqs {
			dependentsByPrereq[pre.Normalized()] = append(dependentsByPrereq[pre.Normalized()], dep.Normalized())
		}
	}
	queue := make([]CapabilityGraphRepoIssueRef, 0, len(heldSet))
	for ref := range heldSet {
		queue = append(queue, ref)
	}
	for len(queue) > 0 {
		sort.Slice(queue, func(i, j int) bool {
			return CompareCapabilityGraphRepoIssueRef(queue[i], queue[j]) < 0
		})
		layer := queue
		queue = nil
		for _, curr := range layer {
			for _, dep := range dependentsByPrereq[curr] {
				if _, seen := heldSet[dep]; !seen {
					heldSet[dep] = fmt.Sprintf("dependent_of_held_parent:%s", curr.String())
					queue = append(queue, dep)
				}
			}
		}
	}

	if hasRootGap {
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

func computeDeterministicGenerationID(
	project string,
	observedAt time.Time,
	completenessStatus string,
	parents []CapabilityGraphParentResult,
	gaps []CapabilityGraphGap,
) string {
	type parentKey struct {
		Parent        string `json:"parent"`
		ClosureDigest string `json:"closure_digest"`
		Status        string `json:"status"`
		Verify        bool   `json:"verify"`
		Proved        int    `json:"proved"`
		Declared      int    `json:"declared"`
	}
	type gapKey struct {
		Code  string `json:"code"`
		Scope string `json:"scope"`
		Repo  string `json:"repo"`
		Issue int    `json:"issue"`
	}
	pKeys := make([]parentKey, 0, len(parents))
	for _, p := range parents {
		pKeys = append(pKeys, parentKey{
			Parent:        p.Parent.String(),
			ClosureDigest: p.ClosureDigest,
			Status:        p.CapabilityStatus.VerificationStatus,
			Verify:        p.VerifyEligible,
			Proved:        p.ProvedMergedCount,
			Declared:      p.DeclaredRequiredCount,
		})
	}
	gKeys := make([]gapKey, 0, len(gaps))
	for _, g := range gaps {
		gKeys = append(gKeys, gapKey{
			Code:  g.Code,
			Scope: g.Scope,
			Repo:  g.Repository,
			Issue: g.Issue,
		})
	}
	obsStr := ""
	if !observedAt.IsZero() {
		obsStr = observedAt.UTC().Format(time.RFC3339Nano)
	}
	payload := map[string]any{
		"project":      project,
		"observed_at":  obsStr,
		"completeness": completenessStatus,
		"parents":      pKeys,
		"gaps":         gKeys,
	}
	raw, err := MarshalCanonicalJSONRFC8785(payload)
	if err != nil {
		raw = []byte(fmt.Sprintf("%s|%s|%s|%d", project, obsStr, completenessStatus, len(parents)))
	}
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("capgraph-%s-%s", sanitizeGenerationProjectSlug(project), hex.EncodeToString(sum[:])[:12])
}

func sortedMapKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func normalizeDispatchReceipt(r CapabilityGraphDispatchReceipt) CapabilityGraphDispatchReceipt {
	out := r
	out.Key = NormalizeWorkItemKey(r.Key)
	out.ClosureDigest = strings.ToLower(strings.TrimSpace(r.ClosureDigest))
	out.JobID = strings.TrimSpace(r.JobID)
	out.GenerationID = strings.TrimSpace(r.GenerationID)
	out.Status = strings.ToLower(strings.TrimSpace(r.Status))
	out.ReservedAt = copyTimePtrUTC(r.ReservedAt)
	out.SubmittedAt = copyTimePtrUTC(r.SubmittedAt)
	out.CompletedAt = copyTimePtrUTC(r.CompletedAt)
	if r.DecisionReceipt != nil {
		cp := *r.DecisionReceipt
		out.DecisionReceipt = &cp
	}
	return out
}

func normalizeDispatchReceipts(receipts []CapabilityGraphDispatchReceipt) []CapabilityGraphDispatchReceipt {
	if len(receipts) == 0 {
		return nil
	}
	byKey := make(map[string]CapabilityGraphDispatchReceipt, len(receipts))
	for _, r := range receipts {
		norm := normalizeDispatchReceipt(r)
		if !norm.Key.Valid() {
			continue
		}
		dk := BuildCapabilityDispatchKey(norm.Key, norm.ClosureDigest)
		if prev, ok := byKey[dk]; !ok || dispatchReceiptStatusRank(norm.Status) >= dispatchReceiptStatusRank(prev.Status) {
			byKey[dk] = norm
		}
	}
	return mapValuesDispatchReceipts(byKey)
}

func cloneDispatchReceipts(receipts []CapabilityGraphDispatchReceipt) []CapabilityGraphDispatchReceipt {
	if len(receipts) == 0 {
		return nil
	}
	out := make([]CapabilityGraphDispatchReceipt, len(receipts))
	for i, r := range receipts {
		out[i] = normalizeDispatchReceipt(r)
	}
	return out
}

func mapValuesDispatchReceipts(m map[string]CapabilityGraphDispatchReceipt) []CapabilityGraphDispatchReceipt {
	if len(m) == 0 {
		return nil
	}
	out := make([]CapabilityGraphDispatchReceipt, 0, len(m))
	for _, r := range m {
		out = append(out, normalizeDispatchReceipt(r))
	}
	sort.Slice(out, func(i, j int) bool {
		ki := BuildCapabilityDispatchKey(out[i].Key, out[i].ClosureDigest)
		kj := BuildCapabilityDispatchKey(out[j].Key, out[j].ClosureDigest)
		if ki != kj {
			return ki < kj
		}
		return out[i].JobID < out[j].JobID
	})
	return out
}

func dispatchReceiptStatusRank(status string) int {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case CapabilityGraphDispatchStatusReserved:
		return 1
	case CapabilityGraphDispatchStatusSubmitted:
		return 2
	case CapabilityGraphDispatchStatusRunning:
		return 3
	case CapabilityGraphDispatchStatusCompleted:
		return 4
	case CapabilityGraphDispatchStatusInvalidated:
		return 5
	default:
		return 0
	}
}

func suspendReceiptsForWorkKey(receipts []CapabilityGraphDispatchReceipt, workKey WorkItemKey) {
	norm := NormalizeWorkItemKey(workKey)
	for i := range receipts {
		if NormalizeWorkItemKey(receipts[i].Key) == norm && receipts[i].Status != CapabilityGraphDispatchStatusInvalidated {
			receipts[i].Status = CapabilityGraphDispatchStatusInvalidated
		}
	}
}

func invalidateReceiptsInMap(m map[string]CapabilityGraphDispatchReceipt, workKey WorkItemKey) int {
	norm := NormalizeWorkItemKey(workKey)
	count := 0
	for k, r := range m {
		if NormalizeWorkItemKey(r.Key) == norm && r.Status != CapabilityGraphDispatchStatusInvalidated {
			r.Status = CapabilityGraphDispatchStatusInvalidated
			m[k] = r
			count++
		}
	}
	return count
}

func findRelevantReceiptForParent(receipts []CapabilityGraphDispatchReceipt, workKey WorkItemKey, closureDigest string) *CapabilityGraphDispatchReceipt {
	norm := NormalizeWorkItemKey(workKey)
	digest := strings.ToLower(strings.TrimSpace(closureDigest))
	var fallback *CapabilityGraphDispatchReceipt
	for i := range receipts {
		r := receipts[i]
		if NormalizeWorkItemKey(r.Key) != norm {
			continue
		}
		if digest != "" && strings.ToLower(strings.TrimSpace(r.ClosureDigest)) == digest {
			cp := normalizeDispatchReceipt(r)
			return &cp
		}
		cp := normalizeDispatchReceipt(r)
		fallback = &cp
	}
	return fallback
}

func findReceiptInMap(m map[string]CapabilityGraphDispatchReceipt, workKey WorkItemKey, closureDigest string) *CapabilityGraphDispatchReceipt {
	norm := NormalizeWorkItemKey(workKey)
	digest := strings.ToLower(strings.TrimSpace(closureDigest))
	if digest != "" {
		dk := BuildCapabilityDispatchKey(norm, digest)
		if r, ok := m[dk]; ok {
			cp := normalizeDispatchReceipt(r)
			return &cp
		}
	}
	all := mapValuesDispatchReceipts(m)
	return findRelevantReceiptForParent(all, norm, digest)
}

func normalizeDispatchJobRecord(j CapabilityDispatchJobRecord) CapabilityDispatchJobRecord {
	out := j
	out.JobID = strings.TrimSpace(j.JobID)
	out.Key = NormalizeWorkItemKey(j.Key)
	out.ClosureDigest = strings.ToLower(strings.TrimSpace(j.ClosureDigest))
	out.DispatchKey = strings.ToLower(strings.TrimSpace(j.DispatchKey))
	if out.DispatchKey == "" && out.Key.Valid() {
		out.DispatchKey = BuildCapabilityDispatchKey(out.Key, out.ClosureDigest)
	}
	out.Status = strings.ToLower(strings.TrimSpace(j.Status))
	if out.Status == "" {
		out.Status = CapabilityJobStatusUnknown
	}
	out.SubmittedAt = copyTimePtrUTC(j.SubmittedAt)
	out.CompletedAt = copyTimePtrUTC(j.CompletedAt)
	return out
}

func sortDispatchJobs(jobs []CapabilityDispatchJobRecord) {
	sort.Slice(jobs, func(i, j int) bool {
		ri, rj := jobStatusPriority(jobs[i].Status), jobStatusPriority(jobs[j].Status)
		if ri != rj {
			return ri > rj
		}
		if jobs[i].SubmittedAt != nil && jobs[j].SubmittedAt != nil && !jobs[i].SubmittedAt.Equal(*jobs[j].SubmittedAt) {
			return jobs[i].SubmittedAt.After(*jobs[j].SubmittedAt)
		}
		return jobs[i].JobID < jobs[j].JobID
	})
}

func jobStatusPriority(status string) int {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case CapabilityJobStatusSucceeded:
		return 5
	case CapabilityJobStatusRunning:
		return 4
	case CapabilityJobStatusPending:
		return 3
	case CapabilityJobStatusUnknown:
		return 2
	case CapabilityJobStatusFailed:
		return 1
	default:
		return 0
	}
}

func isNonFailedJobStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case CapabilityJobStatusPending, CapabilityJobStatusRunning, CapabilityJobStatusSucceeded, CapabilityJobStatusUnknown:
		return true
	default:
		return false
	}
}

func selectBestMatchingJob(jobs []CapabilityDispatchJobRecord, preferredJobID string) (CapabilityDispatchJobRecord, bool) {
	if len(jobs) == 0 {
		return CapabilityDispatchJobRecord{}, false
	}
	pref := strings.TrimSpace(preferredJobID)
	if pref != "" {
		for _, j := range jobs {
			if j.JobID == pref && isNonFailedJobStatus(j.Status) {
				return j, true
			}
		}
	}
	for _, j := range jobs {
		if isNonFailedJobStatus(j.Status) {
			return j, true
		}
	}
	return jobs[0], true
}

func findMatchingPendingJob(pending []ControllerPendingJob, workKey WorkItemKey, dispatchKey string) *ControllerPendingJob {
	normKey := NormalizeWorkItemKey(workKey)
	for i := range pending {
		pj := pending[i]
		if !strings.EqualFold(strings.TrimSpace(pj.Stage), CapabilityStageVerify) {
			continue
		}
		if strings.TrimSpace(pj.ActionKey) != "" && strings.EqualFold(strings.TrimSpace(pj.ActionKey), dispatchKey) {
			cp := pj
			return &cp
		}
		pjRepo := strings.ToLower(strings.TrimSpace(pj.Repository))
		if (pjRepo == "" || pjRepo == normKey.Repository) && fmt.Sprintf("issue-%d", pj.Issue) == normKey.TargetKey && strings.TrimSpace(pj.ActionKey) == "" {
			cp := pj
			return &cp
		}
	}
	return nil
}

func countActiveVerifyJobsFromSources(
	receipts []CapabilityGraphDispatchReceipt,
	jobs []CapabilityDispatchJobRecord,
	export *ControllerObservationExport,
) int {
	activeIDs := make(map[string]bool)
	for _, r := range receipts {
		if r.Key.Stage != CapabilityStageVerify {
			continue
		}
		if r.Status == CapabilityGraphDispatchStatusReserved ||
			r.Status == CapabilityGraphDispatchStatusSubmitted ||
			r.Status == CapabilityGraphDispatchStatusRunning {
			id := nonEmptyOrDefault(r.JobID, BuildCapabilityDispatchKey(r.Key, r.ClosureDigest))
			activeIDs[id] = true
		}
	}
	for _, j := range jobs {
		norm := normalizeDispatchJobRecord(j)
		if norm.Key.Stage != CapabilityStageVerify {
			continue
		}
		if norm.Status == CapabilityJobStatusPending || norm.Status == CapabilityJobStatusRunning || norm.Status == CapabilityJobStatusUnknown {
			id := nonEmptyOrDefault(norm.JobID, norm.DispatchKey)
			activeIDs[id] = true
		}
	}
	if export != nil {
		for _, pj := range export.PendingJobs {
			if strings.EqualFold(strings.TrimSpace(pj.Stage), CapabilityStageVerify) {
				id := nonEmptyOrDefault(strings.TrimSpace(pj.JobID), strings.TrimSpace(pj.ActionKey))
				if id == "" {
					id = fmt.Sprintf("%s:issue-%d:verify", strings.ToLower(strings.TrimSpace(pj.Repository)), pj.Issue)
				}
				activeIDs[id] = true
			}
		}
	}
	return len(activeIDs)
}
