package factorycontrol

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	mixBuckets      = []string{"feature", "dx", "hygiene"}
	openStages      = []string{"research", "spec", "arch-review", "decompose", "ready", "review", "verify", "incident", "needs_human"}
	opsDomainRe     = regexp.MustCompile(`cli/ops_([a-z0-9_]+)\.go`)
	issueRefRe      = regexp.MustCompile(`(?i)\b(?:closes|fixes|resolves)\s+#([1-9][0-9]*)\b`)
	branchNumRe     = regexp.MustCompile(`(?:^|[/-])([1-9][0-9]*)(?:[/-]|$)`)
	reviewVerdictRe = regexp.MustCompile(`(?i)\bVerdict\s*[:—-]\s*` + "`?" + `(APPROVE|REQUEST_CHANGES)` + "`?")
	reviewSHARe     = regexp.MustCompile(`\b([0-9a-f]{7,40})\b`)
)

// Evaluate runs the deterministic factory control-plane state machine against a
// Snapshot and Config.
func Evaluate(snap Snapshot, cfg Config) (Decision, error) {
	cfg = normalizeConfig(cfg)
	if err := validateSnapshot(snap); err != nil {
		return Decision{}, err
	}

	mainGreen, mainReasons := evaluateMainRuns(snap.MainRuns)
	openIncidents := openIncidentIssues(snap.Issues)
	repeatFailure, repeatCause := consecutivePRFailure(snap.PullRequests)

	var cbReasons []string
	if !mainGreen {
		cbReasons = append(cbReasons, mainReasons...)
	}
	if len(openIncidents) > 0 {
		nums := make([]string, len(openIncidents))
		for i, iss := range openIncidents {
			nums[i] = fmt.Sprintf("#%d", iss.Number)
		}
		cbReasons = append(cbReasons, fmt.Sprintf("open incident issue(s): %s", strings.Join(nums, ", ")))
	}
	if repeatFailure {
		cbReasons = append(cbReasons, fmt.Sprintf("2 consecutive PRs failed CI with same root cause: %s", repeatCause))
	}

	cbOpen := len(cbReasons) > 0
	cbState := "closed"
	if cbOpen {
		cbState = "open"
	}

	workMix := computeWorkMix(snap.Issues, cfg)
	activeDomainPRs, contentionLocks := analyzeOpenPRs(snap.PullRequests, cfg.ContentionFiles, snap.Repository)
	activeDomains := sortedKeys(activeDomainPRs)

	var capStatuses []CapabilityStatus
	var capTelemetry *CapabilityTelemetry
	var blockedByNums map[int][]int
	var blockedByKeys map[int][]string
	if cfg.EnableCapabilities {
		capStatuses, capTelemetry, blockedByNums, blockedByKeys = BuildCapabilityStatuses(snap, cfg)
	}

	metrics := computeMetrics(snap, cfg, cbOpen, mainGreen, workMix, capTelemetry)

	dec := Decision{
		Repository:            snap.Repository,
		CircuitBreaker:        cbState,
		CircuitBreakerReasons: cbReasons,
		MainGreen:             mainGreen,
		WorkMix:               workMix,
		ActiveDomains:         activeDomains,
		ContentionLocks:       contentionLocks,
		Capabilities:          capStatuses,
		CapabilitySummary:     capTelemetry,
		Metrics:               metrics,
	}

	if cbOpen {
		dec.Action = "incident_triage"
		for _, iss := range snap.Issues {
			if !isOpen(iss.State) || hasLabel(iss.Labels, "incident") {
				continue
			}
			if hasLabel(iss.Labels, "stage:ready") || hasLabel(iss.Labels, "stage:spec") {
				dec.Blocked = append(dec.Blocked, BlockedIssue{
					Number: iss.Number,
					Title:  iss.Title,
					Reason: "circuit breaker open: feature intake paused for incident triage",
				})
			}
		}
		if len(openIncidents) > 0 {
			inc := openIncidents[0]
			dec.SelectedIssue = &SelectedIssue{
				Number:        inc.Number,
				Title:         inc.Title,
				Stage:         "incident",
				MixBucket:     mixBucket(inc.Labels),
				Domains:       issueDomains(inc, cfg.ContentionFiles),
				DispatchBrief: fmt.Sprintf("Incident triage required for #%d (%s): %s", inc.Number, inc.Title, strings.Join(cbReasons, "; ")),
			}
		}
		sortBlockedAndEscalations(&dec)
		return dec, nil
	}

	// Build map of open PRs linked to issue numbers for resume-in-place checks.
	openPRByIssue := mapOpenPRsByIssue(snap.PullRequests, snap.Repository)

	type candidate struct {
		issue         Issue
		stage         string
		bucket        string
		domains       []string
		existingPR    *PullRequest
		humanDecision string
	}

	type drainCandidate struct {
		issue   Issue
		bucket  string
		domains []string
		pr      PullRequest
		action  string
		brief   string
	}

	type archCandidate struct {
		issue      Issue
		bucket     string
		domains    []string
		archResult ArchApprovalResult
	}

	var resumeCandidates []candidate
	var mergeCandidates []drainCandidate
	var reviewCandidates []drainCandidate
	var fixCandidates []drainCandidate
	var verifyCandidates []candidate
	var archReviewCandidates []archCandidate
	var reviseSpecCandidates []archCandidate
	var reviewDecompCandidates []candidate
	var materializeCandidates []candidate
	var decomposeCandidates []candidate
	var readyCandidates []candidate
	var specCandidates []candidate

	evaluateArchGate := func(iss Issue, hasOpenPR, hasChildren bool) (ArchApprovalResult, bool) {
		if cfg.DisableArchitectureApproval {
			return ArchApprovalResult{Issue: iss.Number, GateRequired: false, Status: "exempt"}, false
		}
		res := ValidateArchApproval(iss, ArchApprovalOptions{
			ADRRootDir:              cfg.ADRRootDir,
			MaxArchReviewAttempts:   cfg.MaxArchReviewAttempts,
			OpenPR:                  hasOpenPR,
			HasMaterializedChildren: hasChildren,
		})
		return res, res.GateRequired && !res.Approved
	}

	routeArchGateFailure := func(iss Issue, archRes ArchApprovalResult) {
		bucket := mixBucket(iss.Labels)
		domains := issueDomains(iss, cfg.ContentionFiles)
		switch archRes.Status {
		case "needs_human":
			reason := fmt.Sprintf("architecture review requires human decision for #%d", iss.Number)
			if archRes.ArchReviewAttempts >= archRes.MaxArchReviewAttempts {
				reason = fmt.Sprintf("architecture review reached max attempts (%d/%d); escalate to needs-human", archRes.ArchReviewAttempts, archRes.MaxArchReviewAttempts)
			} else if len(archRes.BlockingFindings) > 0 {
				reason = fmt.Sprintf("architecture review returned NEEDS_HUMAN (%s); escalate to needs-human", strings.Join(archRes.BlockingFindings, "; "))
			}
			dec.Blocked = append(dec.Blocked, BlockedIssue{
				Number: iss.Number,
				Title:  iss.Title,
				Reason: reason,
			})
			dec.Escalations = append(dec.Escalations, Escalation{
				Number:   iss.Number,
				Title:    iss.Title,
				Reason:   reason,
				Attempts: archRes.ArchReviewAttempts,
			})
		case "revise":
			reviseSpecCandidates = append(reviseSpecCandidates, archCandidate{
				issue:      iss,
				bucket:     bucket,
				domains:    domains,
				archResult: archRes,
			})
		default:
			archReviewCandidates = append(archReviewCandidates, archCandidate{
				issue:      iss,
				bucket:     bucket,
				domains:    domains,
				archResult: archRes,
			})
		}
	}

	capStatusByIssue := make(map[int]CapabilityStatus, len(capStatuses))
	for _, st := range capStatuses {
		capStatusByIssue[st.CapabilityIssue] = st
	}

	for _, iss := range snap.Issues {
		if !isOpen(iss.State) {
			continue
		}
		if hasLabel(iss.Labels, "needs-human") {
			dec.Blocked = append(dec.Blocked, BlockedIssue{
				Number: iss.Number,
				Title:  iss.Title,
				Reason: "blocked by needs-human label; awaiting maintainer direction",
			})
			dec.Escalations = append(dec.Escalations, Escalation{
				Number:   iss.Number,
				Title:    iss.Title,
				Reason:   "needs-human boundary active",
				Attempts: iss.Attempts,
			})
			continue
		}

		stage := issueStage(iss.Labels)

		// Safety invariant: parent capabilities are never dispatched directly to an
		// engineering worker, regardless of whether capability orchestration is enabled.
		isCap := IsCapabilityIssue(iss)
		if !cfg.EnableCapabilities && isCap {
			if stage == "ready" || stage == "spec" || stage == "arch-review" || stage == "decompose" || stage == "verify" {
				dec.Blocked = append(dec.Blocked, BlockedIssue{
					Number: iss.Number,
					Title:  iss.Title,
					Reason: "parent capability cannot be dispatched directly to an engineering worker (enable_capabilities=false)",
				})
			}
			continue
		}

		if cfg.EnableCapabilities {
			sa := ResolveScopeAssessment(iss)
			isMultiSliceSpec := false
			if sa != nil && (stage == "spec" || stage == "arch-review" || stage == "decompose") {
				cls, _ := AssessScope(*sa)
				isMultiSliceSpec = cls == ScopeMultiSliceCapability
			}
			if isCap || isMultiSliceSpec || stage == "decompose" || stage == "verify" {
				st, hasStatus := capStatusByIssue[iss.Number]
				if hasStatus && (st.RemediationLimitExceeded || st.VerificationStatus == "needs_human") {
					reason := strings.TrimSpace(st.EscalationReason)
					if reason == "" {
						reason = strings.TrimSpace(st.RemediationLimitReason)
					}
					if reason == "" {
						reason = fmt.Sprintf("capability #%d verification requires human decision", iss.Number)
					}
					dec.Blocked = append(dec.Blocked, BlockedIssue{
						Number: iss.Number,
						Title:  iss.Title,
						Reason: reason,
					})
					dec.Escalations = append(dec.Escalations, Escalation{
						Number:   iss.Number,
						Title:    iss.Title,
						Reason:   reason,
						Attempts: st.VerificationAttempts,
					})
					continue
				}
				if hasStatus && st.VerificationStatus == "verified" {
					// Aggregate verification succeeded; parent is ready to close.
					continue
				}
				if hasStatus && (st.DependencyCycle || len(st.BlockedBy) > 0) {
					parts := make([]string, 0, len(st.BlockedBy))
					for _, depNum := range st.BlockedBy {
						parts = append(parts, fmt.Sprintf("#%d", depNum))
					}
					reason := fmt.Sprintf("blocked by open prerequisite capability %s", strings.Join(parts, ", "))
					if st.DependencyCycle {
						reason = fmt.Sprintf("blocked by circular capability dependency %s", strings.Join(parts, ", "))
					}
					dec.Blocked = append(dec.Blocked, BlockedIssue{
						Number: iss.Number,
						Title:  iss.Title,
						Reason: reason,
					})
					continue
				}
				if hasStatus && st.VerificationStatus == "eligible" {
					verifyCandidates = append(verifyCandidates, candidate{
						issue:   iss,
						stage:   "verify",
						bucket:  mixBucket(iss.Labels),
						domains: issueDomains(iss, cfg.ContentionFiles),
					})
					continue
				}
				if hasStatus && st.VerificationStatus == "incomplete" {
					dec.Blocked = append(dec.Blocked, BlockedIssue{
						Number: iss.Number,
						Title:  iss.Title,
						Reason: fmt.Sprintf("capability #%d completeness verification incomplete (%d blocking gap(s)); waiting on corrective slices", iss.Number, len(st.BlockingGaps)),
					})
					continue
				}
				if !hasStatus || st.ChildrenTotal == 0 {
					if iss.Attempts > cfg.MaxAttempts {
						reason := fmt.Sprintf("exceeded max attempts (%d > %d); escalate to needs-human", iss.Attempts, cfg.MaxAttempts)
						dec.Blocked = append(dec.Blocked, BlockedIssue{Number: iss.Number, Title: iss.Title, Reason: reason})
						dec.Escalations = append(dec.Escalations, Escalation{Number: iss.Number, Title: iss.Title, Reason: reason, Attempts: iss.Attempts})
						continue
					}
					hasOpenPR := openPRByIssue[iss.Number] != nil
					hasChildren := hasStatus && st.ChildrenTotal > 0
					if archRes, blocked := evaluateArchGate(iss, hasOpenPR, hasChildren); blocked {
						routeArchGateFailure(iss, archRes)
						continue
					}
					if plan := ResolveDecompositionPlan(iss); plan != nil {
						val := ValidateDecompositionWithOptions(iss, *plan, ArchApprovalOptions{
							ADRRootDir:              cfg.ADRRootDir,
							MaxArchReviewAttempts:   cfg.MaxArchReviewAttempts,
							OpenPR:                  hasOpenPR,
							HasMaterializedChildren: hasChildren,
						})
						if val.Valid {
							if val.RequiresIndependentReview && !strings.EqualFold(strings.TrimSpace(plan.ReviewVerdict), "APPROVE") {
								reviewDecompCandidates = append(reviewDecompCandidates, candidate{
									issue:   iss,
									stage:   "decompose",
									bucket:  mixBucket(iss.Labels),
									domains: issueDomains(iss, cfg.ContentionFiles),
								})
								continue
							}
							materializeCandidates = append(materializeCandidates, candidate{
								issue:   iss,
								stage:   "decompose",
								bucket:  mixBucket(iss.Labels),
								domains: issueDomains(iss, cfg.ContentionFiles),
							})
							continue
						}
					}
					decomposeCandidates = append(decomposeCandidates, candidate{
						issue:   iss,
						stage:   "decompose",
						bucket:  mixBucket(iss.Labels),
						domains: issueDomains(iss, cfg.ContentionFiles),
					})
					continue
				}
				// Parent capability has active/blocked children; never dispatch parent directly.
				continue
			}
		}

		if stage == "review" {
			linkedPR := openPRByIssue[iss.Number]
			if linkedPR == nil || linkedPR.HeadRef == "changeset-release/main" {
				continue
			}
			ciState := classifyPRChecks(*linkedPR)
			verdict := classifyPRReview(*linkedPR)
			domains := issueDomains(iss, cfg.ContentionFiles)
			bucket := mixBucket(iss.Labels)
			switch {
			case ciState == "failed" || verdict == "changes_requested":
				if iss.Attempts > cfg.MaxAttempts {
					reason := fmt.Sprintf("PR #%d exceeded max attempts (%d > %d); escalate to needs-human", linkedPR.Number, iss.Attempts, cfg.MaxAttempts)
					dec.Blocked = append(dec.Blocked, BlockedIssue{Number: iss.Number, Title: iss.Title, Reason: reason})
					dec.Escalations = append(dec.Escalations, Escalation{Number: iss.Number, Title: iss.Title, Reason: reason, Attempts: iss.Attempts})
					continue
				}
				cause := "failing CI checks"
				if verdict == "changes_requested" {
					cause = "REQUEST_CHANGES review feedback"
				}
				fixCandidates = append(fixCandidates, drainCandidate{
					issue:   iss,
					bucket:  bucket,
					domains: domains,
					pr:      *linkedPR,
					action:  "fix_pr",
					brief:   fmt.Sprintf("Fix %s on open PR #%d (branch %s) for issue #%d (%s) before starting new work.", cause, linkedPR.Number, linkedPR.HeadRef, iss.Number, iss.Title),
				})
			case ciState == "pending":
				// CI still running; do not prematurely review or merge.
				continue
			case verdict == "approved":
				mergeCandidates = append(mergeCandidates, drainCandidate{
					issue:   iss,
					bucket:  bucket,
					domains: domains,
					pr:      *linkedPR,
					action:  "merge_pr",
					brief:   fmt.Sprintf("Merge approved green PR #%d (branch %s) for issue #%d (%s) to drain review queue and release contention locks.", linkedPR.Number, linkedPR.HeadRef, iss.Number, iss.Title),
				})
			default:
				reviewCandidates = append(reviewCandidates, drainCandidate{
					issue:   iss,
					bucket:  bucket,
					domains: domains,
					pr:      *linkedPR,
					action:  "review_pr",
					brief:   fmt.Sprintf("Run independent planfi-pr-reviewer pass on green PR #%d (branch %s, head %s) for issue #%d (%s) before starting new work.", linkedPR.Number, linkedPR.HeadRef, shortSHA(linkedPR.HeadSHA), iss.Number, iss.Title),
				})
			}
			continue
		}
		if stage != "ready" && stage != "spec" && stage != "arch-review" {
			continue
		}

		// Dependency-aware child scheduling: keep dependency-blocked slices out of the runnable queue.
		if cfg.EnableCapabilities {
			depNums := blockedByNums[iss.Number]
			depKeys := blockedByKeys[iss.Number]
			if len(depNums) > 0 || len(depKeys) > 0 {
				var parts []string
				for _, n := range depNums {
					parts = append(parts, fmt.Sprintf("#%d", n))
				}
				for _, k := range depKeys {
					parts = append(parts, k)
				}
				dec.Blocked = append(dec.Blocked, BlockedIssue{
					Number: iss.Number,
					Title:  iss.Title,
					Reason: fmt.Sprintf("blocked by unmerged dependency %s", strings.Join(parts, ", ")),
				})
				continue
			}
		}

		if iss.Attempts > cfg.MaxAttempts {
			reason := fmt.Sprintf("exceeded max attempts (%d > %d); escalate to needs-human", iss.Attempts, cfg.MaxAttempts)
			dec.Blocked = append(dec.Blocked, BlockedIssue{
				Number: iss.Number,
				Title:  iss.Title,
				Reason: reason,
			})
			dec.Escalations = append(dec.Escalations, Escalation{
				Number:   iss.Number,
				Title:    iss.Title,
				Reason:   reason,
				Attempts: iss.Attempts,
			})
			continue
		}

		domains := issueDomains(iss, cfg.ContentionFiles)
		linkedPR := openPRByIssue[iss.Number]

		// Enforce independent pre-build architecture approval on stage:arch-review
		// and triggered stage:ready issues without an active in-flight PR.
		if stage == "arch-review" || (stage == "ready" && linkedPR == nil) {
			if archRes, blocked := evaluateArchGate(iss, linkedPR != nil, false); blocked {
				routeArchGateFailure(iss, archRes)
				continue
			}
			if stage == "arch-review" {
				stage = "ready"
			}
		}

		// Check domain WIP & contention locks against OTHER open PRs.
		if conflict := domainConflict(domains, activeDomainPRs, linkedPR); conflict != "" {
			dec.Blocked = append(dec.Blocked, BlockedIssue{
				Number: iss.Number,
				Title:  iss.Title,
				Reason: conflict,
			})
			continue
		}

		cand := candidate{
			issue:   iss,
			stage:   stage,
			bucket:  mixBucket(iss.Labels),
			domains: domains,
		}

		if stage == "ready" && linkedPR != nil {
			hd := latestHumanDecision(iss)
			cand.existingPR = linkedPR
			cand.humanDecision = hd
			resumeCandidates = append(resumeCandidates, cand)
			continue
		}

		if stage == "ready" {
			readyCandidates = append(readyCandidates, cand)
		} else {
			specCandidates = append(specCandidates, cand)
		}
	}

	sortBlockedAndEscalations(&dec)

	// Priority 1: Resume an unblocked in-flight PR ahead of starting new tickets.
	if len(resumeCandidates) > 0 {
		sort.Slice(resumeCandidates, func(i, j int) bool {
			// Prefer candidates with an explicit post-pause human decision, then lowest issue number.
			hi := resumeCandidates[i].humanDecision != ""
			hj := resumeCandidates[j].humanDecision != ""
			if hi != hj {
				return hi
			}
			return resumeCandidates[i].issue.Number < resumeCandidates[j].issue.Number
		})
		chosen := resumeCandidates[0]
		brief := buildResumeBrief(chosen.issue, *chosen.existingPR, chosen.humanDecision)
		dec.Action = "resume_pr"
		dec.SelectedIssue = &SelectedIssue{
			Number:        chosen.issue.Number,
			Title:         chosen.issue.Title,
			Stage:         chosen.stage,
			MixBucket:     chosen.bucket,
			Domains:       chosen.domains,
			ExistingPR:    chosen.existingPR.Number,
			ResumeBranch:  chosen.existingPR.HeadRef,
			HumanDecision: chosen.humanDecision,
			DispatchBrief: brief,
		}
		return dec, nil
	}

	// Priority 2: Drain open stage:review PRs ahead of starting new tickets
	// (merge_pr -> review_pr -> fix_pr, FIFO by lowest PR number).
	for _, tier := range [][]drainCandidate{mergeCandidates, reviewCandidates, fixCandidates} {
		if len(tier) == 0 {
			continue
		}
		sort.Slice(tier, func(i, j int) bool {
			return tier[i].pr.Number < tier[j].pr.Number
		})
		chosen := tier[0]
		dec.Action = chosen.action
		dec.SelectedIssue = &SelectedIssue{
			Number:        chosen.issue.Number,
			Title:         chosen.issue.Title,
			Stage:         "review",
			MixBucket:     chosen.bucket,
			Domains:       chosen.domains,
			ExistingPR:    chosen.pr.Number,
			ResumeBranch:  chosen.pr.HeadRef,
			DispatchBrief: chosen.brief,
		}
		return dec, nil
	}

	// Priority 3 (when capabilities enabled): Finish aggregate verification first.
	if cfg.EnableCapabilities && len(verifyCandidates) > 0 {
		sort.Slice(verifyCandidates, func(i, j int) bool { return verifyCandidates[i].issue.Number < verifyCandidates[j].issue.Number })
		chosen := verifyCandidates[0]
		dec.Action = "verify_capability"
		dec.SelectedIssue = &SelectedIssue{
			Number:        chosen.issue.Number,
			Title:         chosen.issue.Title,
			Stage:         "verify",
			MixBucket:     chosen.bucket,
			Domains:       chosen.domains,
			DispatchBrief: fmt.Sprintf("Run independent capability completeness verification for #%d (%s); inspect implementation and test evidence against all parent acceptance criteria.", chosen.issue.Number, chosen.issue.Title),
		}
		return dec, nil
	}

	// Priority 3b: Drain independent pre-decomposition / pre-build architecture
	// reviews and rejected spec revisions before starting decomposition or builds.
	if len(archReviewCandidates) > 0 {
		sort.Slice(archReviewCandidates, func(i, j int) bool {
			return archReviewCandidates[i].issue.Number < archReviewCandidates[j].issue.Number
		})
		chosen := archReviewCandidates[0]
		dec.Action = "arch_review"
		dec.SelectedIssue = &SelectedIssue{
			Number:        chosen.issue.Number,
			Title:         chosen.issue.Title,
			Stage:         "arch-review",
			MixBucket:     chosen.bucket,
			Domains:       chosen.domains,
			DispatchBrief: fmt.Sprintf("Run independent planfi-principal-architect review for #%d (%s) [status=%s, triggers=%s, spec_digest=%s].", chosen.issue.Number, chosen.issue.Title, chosen.archResult.Status, strings.Join(chosen.archResult.TriggerReasons, ","), chosen.archResult.CurrentSpecDigestSHA256),
		}
		return dec, nil
	}
	if len(reviseSpecCandidates) > 0 {
		sort.Slice(reviseSpecCandidates, func(i, j int) bool {
			return reviseSpecCandidates[i].issue.Number < reviseSpecCandidates[j].issue.Number
		})
		chosen := reviseSpecCandidates[0]
		dec.Action = "revise_spec"
		dec.SelectedIssue = &SelectedIssue{
			Number:        chosen.issue.Number,
			Title:         chosen.issue.Title,
			Stage:         "spec",
			MixBucket:     chosen.bucket,
			Domains:       chosen.domains,
			DispatchBrief: fmt.Sprintf("Revise specification for #%d (%s) to address blocking architecture review findings (attempt %d/%d): %s", chosen.issue.Number, chosen.issue.Title, chosen.archResult.ArchReviewAttempts, chosen.archResult.MaxArchReviewAttempts, strings.Join(chosen.archResult.BlockingFindings, "; ")),
		}
		return dec, nil
	}

	// Priority 3c (when capabilities enabled): Conditional decomposition review,
	// child materialization, or decomposition for approved capabilities.
	if cfg.EnableCapabilities {
		if len(reviewDecompCandidates) > 0 {
			sort.Slice(reviewDecompCandidates, func(i, j int) bool {
				return reviewDecompCandidates[i].issue.Number < reviewDecompCandidates[j].issue.Number
			})
			chosen := reviewDecompCandidates[0]
			dec.Action = "review_decomposition"
			dec.SelectedIssue = &SelectedIssue{
				Number:        chosen.issue.Number,
				Title:         chosen.issue.Title,
				Stage:         "decompose",
				MixBucket:     chosen.bucket,
				Domains:       chosen.domains,
				DispatchBrief: fmt.Sprintf("Run targeted independent decomposition review for #%d (%s) before materializing child slices.", chosen.issue.Number, chosen.issue.Title),
			}
			return dec, nil
		}
		if len(materializeCandidates) > 0 {
			sort.Slice(materializeCandidates, func(i, j int) bool {
				return materializeCandidates[i].issue.Number < materializeCandidates[j].issue.Number
			})
			chosen := materializeCandidates[0]
			dec.Action = "materialize_children"
			dec.SelectedIssue = &SelectedIssue{
				Number:        chosen.issue.Number,
				Title:         chosen.issue.Title,
				Stage:         "decompose",
				MixBucket:     chosen.bucket,
				Domains:       chosen.domains,
				DispatchBrief: fmt.Sprintf("Materialize validated child slice issues idempotently for capability #%d (%s).", chosen.issue.Number, chosen.issue.Title),
			}
			return dec, nil
		}
		if len(decomposeCandidates) > 0 {
			sort.Slice(decomposeCandidates, func(i, j int) bool { return decomposeCandidates[i].issue.Number < decomposeCandidates[j].issue.Number })
			chosen := decomposeCandidates[0]
			dec.Action = "decompose_capability"
			dec.SelectedIssue = &SelectedIssue{
				Number:        chosen.issue.Number,
				Title:         chosen.issue.Title,
				Stage:         "decompose",
				MixBucket:     chosen.bucket,
				Domains:       chosen.domains,
				DispatchBrief: fmt.Sprintf("Run capability decomposition agent for #%d (%s) to produce a validated dependency-aware vertical-slice plan.", chosen.issue.Number, chosen.issue.Title),
			}
			return dec, nil
		}
	}

	// Priority 4: Dispatch eligible stage:ready issue from mix bucket furthest below target.
	pool := readyCandidates
	if len(pool) == 0 {
		pool = specCandidates
	}
	if len(pool) == 0 {
		if len(dec.Blocked) > 0 {
			dec.Action = "hold"
		} else {
			dec.Action = "idle"
		}
		return dec, nil
	}

	sort.Slice(pool, func(i, j int) bool {
		di := bucketDeficit(pool[i].bucket, workMix.Deficits)
		dj := bucketDeficit(pool[j].bucket, workMix.Deficits)
		if math.Abs(di-dj) > 1e-9 {
			return di > dj
		}
		pi := bucketPriority(pool[i].bucket)
		pj := bucketPriority(pool[j].bucket)
		if pi != pj {
			return pi < pj
		}
		return pool[i].issue.Number < pool[j].issue.Number
	})

	chosen := pool[0]
	dec.Action = "dispatch_issue"
	dec.SelectedIssue = &SelectedIssue{
		Number:        chosen.issue.Number,
		Title:         chosen.issue.Title,
		Stage:         chosen.stage,
		MixBucket:     chosen.bucket,
		Domains:       chosen.domains,
		DispatchBrief: fmt.Sprintf("Dispatch #%d (%s) [stage:%s, mix:%s]", chosen.issue.Number, chosen.issue.Title, chosen.stage, chosen.bucket),
	}
	return dec, nil
}

// FormatPrometheus renders the factory health metrics in valid Prometheus
// text exposition format without exposing secrets or household data.
func FormatPrometheus(m Metrics) string {
	var b strings.Builder
	b.WriteString("# HELP planfi_factory_circuit_breaker_open Whether the factory circuit breaker is open (1) or closed (0).\n")
	b.WriteString("# TYPE planfi_factory_circuit_breaker_open gauge\n")
	fmt.Fprintf(&b, "planfi_factory_circuit_breaker_open %d\n", m.CircuitBreakerOpen)

	b.WriteString("# HELP planfi_factory_main_green Whether the latest main branch CI workflows are green (1) or red (0).\n")
	b.WriteString("# TYPE planfi_factory_main_green gauge\n")
	fmt.Fprintf(&b, "planfi_factory_main_green %d\n", m.MainGreen)

	b.WriteString("# HELP planfi_factory_first_pass_ci_ratio Fraction of recent PRs passing CI on their first commit.\n")
	b.WriteString("# TYPE planfi_factory_first_pass_ci_ratio gauge\n")
	fmt.Fprintf(&b, "planfi_factory_first_pass_ci_ratio %.4f\n", m.FirstPassCIRatio)

	b.WriteString("# HELP planfi_factory_retries_to_merge_avg Average CI/review retry cycles before merge over recent PRs.\n")
	b.WriteString("# TYPE planfi_factory_retries_to_merge_avg gauge\n")
	fmt.Fprintf(&b, "planfi_factory_retries_to_merge_avg %.4f\n", m.RetriesToMergeAvg)

	b.WriteString("# HELP planfi_factory_retry_repeat_failure_total Total consecutive-attempt repeat failure classes detected across factory tickets.\n")
	b.WriteString("# TYPE planfi_factory_retry_repeat_failure_total counter\n")
	fmt.Fprintf(&b, "planfi_factory_retry_repeat_failure_total %d\n", m.RetryRepeatFailureTotal)

	b.WriteString("# HELP planfi_factory_work_mix_ratio Rolling work-mix ratio by bucket.\n")
	b.WriteString("# TYPE planfi_factory_work_mix_ratio gauge\n")
	for _, bucket := range mixBuckets {
		fmt.Fprintf(&b, "planfi_factory_work_mix_ratio{bucket=%q} %.4f\n", bucket, m.WorkMixRatio[bucket])
	}

	b.WriteString("# HELP planfi_factory_open_issues Count of open issues by factory stage.\n")
	b.WriteString("# TYPE planfi_factory_open_issues gauge\n")
	for _, stage := range openStages {
		fmt.Fprintf(&b, "planfi_factory_open_issues{stage=%q} %d\n", stage, m.OpenIssues[stage])
	}

	b.WriteString("# HELP planfi_factory_capabilities_active Number of active parent capabilities.\n")
	b.WriteString("# TYPE planfi_factory_capabilities_active gauge\n")
	fmt.Fprintf(&b, "planfi_factory_capabilities_active %d\n", m.CapabilitiesActive)

	b.WriteString("# HELP planfi_factory_capabilities_verified_total Number of verified complete parent capabilities.\n")
	b.WriteString("# TYPE planfi_factory_capabilities_verified_total counter\n")
	fmt.Fprintf(&b, "planfi_factory_capabilities_verified_total %d\n", m.CapabilitiesVerifiedTotal)

	b.WriteString("# HELP planfi_factory_capability_children_runnable Number of runnable child implementation slices.\n")
	b.WriteString("# TYPE planfi_factory_capability_children_runnable gauge\n")
	fmt.Fprintf(&b, "planfi_factory_capability_children_runnable %d\n", m.CapabilityChildrenRunnable)

	b.WriteString("# HELP planfi_factory_capability_children_blocked Number of dependency-blocked child implementation slices.\n")
	b.WriteString("# TYPE planfi_factory_capability_children_blocked gauge\n")
	fmt.Fprintf(&b, "planfi_factory_capability_children_blocked %d\n", m.CapabilityChildrenBlocked)

	b.WriteString("# HELP planfi_factory_capability_blocking_gaps Outstanding blocking gaps across active capabilities.\n")
	b.WriteString("# TYPE planfi_factory_capability_blocking_gaps gauge\n")
	fmt.Fprintf(&b, "planfi_factory_capability_blocking_gaps %d\n", m.CapabilityBlockingGaps)

	b.WriteString("# HELP planfi_factory_capability_corrective_slices_total Total corrective follow-up slices generated for capabilities.\n")
	b.WriteString("# TYPE planfi_factory_capability_corrective_slices_total counter\n")
	fmt.Fprintf(&b, "planfi_factory_capability_corrective_slices_total %d\n", m.CapabilityCorrectiveSlices)

	b.WriteString("# HELP planfi_factory_capability_tokens_total Cumulative worker tokens recorded across capabilities.\n")
	b.WriteString("# TYPE planfi_factory_capability_tokens_total counter\n")
	fmt.Fprintf(&b, "planfi_factory_capability_tokens_total %d\n", m.CapabilityTokensTotal)

	b.WriteString("# HELP planfi_factory_capability_duration_seconds_total Cumulative worker duration in seconds across capabilities.\n")
	b.WriteString("# TYPE planfi_factory_capability_duration_seconds_total counter\n")
	fmt.Fprintf(&b, "planfi_factory_capability_duration_seconds_total %d\n", m.CapabilityDurationSeconds)
	return b.String()
}

func normalizeConfig(cfg Config) Config {
	def := DefaultConfig()
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = def.MaxAttempts
	}
	if cfg.WorkMixWindow <= 0 {
		cfg.WorkMixWindow = def.WorkMixWindow
	}
	if cfg.MetricsWindow <= 0 {
		cfg.MetricsWindow = def.MetricsWindow
	}
	if len(cfg.TargetMix) == 0 {
		cfg.TargetMix = def.TargetMix
	}
	if len(cfg.ContentionFiles) == 0 {
		cfg.ContentionFiles = def.ContentionFiles
	}
	if cfg.MaxVerificationAttempts <= 0 {
		cfg.MaxVerificationAttempts = def.MaxVerificationAttempts
	}
	if cfg.MaxFollowUpSlices <= 0 {
		cfg.MaxFollowUpSlices = def.MaxFollowUpSlices
	}
	if cfg.MaxCapabilityExecutions <= 0 {
		cfg.MaxCapabilityExecutions = def.MaxCapabilityExecutions
	}
	if cfg.MaxArchReviewAttempts <= 0 {
		cfg.MaxArchReviewAttempts = def.MaxArchReviewAttempts
	}
	return cfg
}

func validateSnapshot(snap Snapshot) error {
	for _, iss := range snap.Issues {
		if iss.Number <= 0 {
			return fmt.Errorf("invalid issue number: %d", iss.Number)
		}
		if iss.Attempts < 0 {
			return fmt.Errorf("issue #%d has negative attempts: %d", iss.Number, iss.Attempts)
		}
		state := strings.ToLower(strings.TrimSpace(iss.State))
		if state != "" && state != "open" && state != "closed" {
			return fmt.Errorf("issue #%d has invalid state %q", iss.Number, iss.State)
		}
	}
	for _, pr := range snap.PullRequests {
		if pr.Number <= 0 {
			return fmt.Errorf("invalid pull request number: %d", pr.Number)
		}
		if pr.Retries < 0 {
			return fmt.Errorf("PR #%d has negative retries: %d", pr.Number, pr.Retries)
		}
		state := strings.ToLower(strings.TrimSpace(pr.State))
		if state != "" && state != "open" && state != "closed" {
			return fmt.Errorf("PR #%d has invalid state %q", pr.Number, pr.State)
		}
	}
	return nil
}

func evaluateMainRuns(runs []WorkflowRun) (bool, []string) {
	// Track latest completed, non-cancelled run per workflow name/path,
	// excluding the factory control plane's own workflow to avoid feedback loops.
	latest := make(map[string]WorkflowRun)
	for _, run := range runs {
		if isControlPlaneWorkflow(run.Name, run.Path) {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(run.Status))
		if status != "" && status != "completed" {
			continue
		}
		conc := strings.ToLower(strings.TrimSpace(run.Conclusion))
		if conc == "cancelled" {
			continue
		}
		key := run.Name
		if key == "" {
			key = run.Path
		}
		if key == "" {
			key = fmt.Sprintf("workflow-%d", run.ID)
		}
		prev, ok := latest[key]
		if !ok || run.CreatedAt.After(prev.CreatedAt) || (run.CreatedAt.Equal(prev.CreatedAt) && run.ID > prev.ID) {
			latest[key] = run
		}
	}
	var names []string
	for name := range latest {
		names = append(names, name)
	}
	sort.Strings(names)

	var reasons []string
	for _, name := range names {
		run := latest[name]
		conc := strings.ToLower(strings.TrimSpace(run.Conclusion))
		if conc != "success" && conc != "skipped" && conc != "neutral" {
			reasons = append(reasons, fmt.Sprintf("main workflow %q concluded %q (run %d)", name, run.Conclusion, run.ID))
		}
	}
	return len(reasons) == 0, reasons
}

func isControlPlaneWorkflow(name, path string) bool {
	if strings.EqualFold(strings.TrimSpace(name), "Factory control plane") {
		return true
	}
	return strings.TrimSpace(path) == ".github/workflows/factory-control.yml"
}

func openIncidentIssues(issues []Issue) []Issue {
	var out []Issue
	for _, iss := range issues {
		if isOpen(iss.State) && hasLabel(iss.Labels, "incident") {
			out = append(out, iss)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}

func consecutivePRFailure(prs []PullRequest) (bool, string) {
	sorted := append([]PullRequest(nil), prs...)
	sort.Slice(sorted, func(i, j int) bool {
		if !sorted[i].CreatedAt.Equal(sorted[j].CreatedAt) {
			return sorted[i].CreatedAt.After(sorted[j].CreatedAt)
		}
		return sorted[i].Number > sorted[j].Number
	})
	if len(sorted) < 2 {
		return false, ""
	}
	c0 := strings.TrimSpace(sorted[0].FailureCause)
	c1 := strings.TrimSpace(sorted[1].FailureCause)
	if c0 != "" && strings.EqualFold(c0, c1) {
		return true, c0
	}
	return false, ""
}

func computeWorkMix(issues []Issue, cfg Config) WorkMixSummary {
	var labeled []Issue
	for _, iss := range issues {
		if mixBucket(iss.Labels) != "" {
			labeled = append(labeled, iss)
		}
	}
	sort.Slice(labeled, func(i, j int) bool {
		ti := issueSortTime(labeled[i])
		tj := issueSortTime(labeled[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return labeled[i].Number > labeled[j].Number
	})
	if len(labeled) > cfg.WorkMixWindow {
		labeled = labeled[:cfg.WorkMixWindow]
	}

	counts := map[string]int{"feature": 0, "dx": 0, "hygiene": 0}
	for _, iss := range labeled {
		counts[mixBucket(iss.Labels)]++
	}

	actual := map[string]float64{"feature": 0, "dx": 0, "hygiene": 0}
	target := map[string]float64{}
	deficits := map[string]float64{}
	for _, bucket := range mixBuckets {
		target[bucket] = cfg.TargetMix[bucket]
		if len(labeled) > 0 {
			actual[bucket] = round4(float64(counts[bucket]) / float64(len(labeled)))
		}
		deficits[bucket] = round4(target[bucket] - actual[bucket])
	}

	preferred := mixBuckets[0]
	bestDeficit := deficits[preferred]
	for _, bucket := range mixBuckets[1:] {
		if deficits[bucket] > bestDeficit+1e-9 {
			preferred = bucket
			bestDeficit = deficits[bucket]
		}
	}

	return WorkMixSummary{
		Window:          cfg.WorkMixWindow,
		SampleSize:      len(labeled),
		Counts:          counts,
		ActualRatios:    actual,
		TargetRatios:    target,
		Deficits:        deficits,
		PreferredBucket: preferred,
	}
}

// isTrustedAssociation returns true for trusted repository maintainers/collaborators
// (and empty association in synthetic offline test fixtures; live GitHub REST responses
// always populate author_association such as OWNER, COLLABORATOR, CONTRIBUTOR, or NONE).
func isTrustedAssociation(assoc string) bool {
	switch strings.ToUpper(strings.TrimSpace(assoc)) {
	case "", "OWNER", "MEMBER", "COLLABORATOR":
		return true
	default:
		return false
	}
}

func isTrustedFactoryPR(pr PullRequest, repo string) bool {
	if !isTrustedAssociation(pr.AuthorAssociation) {
		return false
	}
	headRepo := strings.TrimSpace(pr.HeadRepoFullName)
	if headRepo != "" {
		baseRepo := strings.TrimSpace(pr.BaseRepoFullName)
		if baseRepo != "" && !strings.EqualFold(headRepo, baseRepo) {
			return false
		}
		if strings.TrimSpace(repo) != "" && !strings.EqualFold(headRepo, repo) {
			return false
		}
	}
	return true
}

func analyzeOpenPRs(prs []PullRequest, contentionFiles []string, repo string) (map[string][]int, []ContentionLock) {
	activeDomains := map[string][]int{}
	contentionMap := map[string][]int{}
	contentionSet := map[string]bool{}
	for _, f := range contentionFiles {
		contentionSet[f] = true
	}

	for _, pr := range prs {
		if !isOpen(pr.State) || !isTrustedFactoryPR(pr, repo) {
			continue
		}
		seenDomain := map[string]bool{}
		for _, file := range pr.ChangedFiles {
			file = strings.TrimSpace(file)
			if file == "" {
				continue
			}
			if contentionSet[file] {
				contentionMap[file] = appendUniqueInt(contentionMap[file], pr.Number)
				if !seenDomain[file] {
					seenDomain[file] = true
					activeDomains[file] = appendUniqueInt(activeDomains[file], pr.Number)
				}
			}
			for _, dom := range domainsFromFile(file) {
				if !seenDomain[dom] {
					seenDomain[dom] = true
					activeDomains[dom] = appendUniqueInt(activeDomains[dom], pr.Number)
				}
			}
		}
	}

	var locks []ContentionLock
	for _, f := range contentionFiles {
		if prNums := contentionMap[f]; len(prNums) > 0 {
			sort.Ints(prNums)
			locks = append(locks, ContentionLock{File: f, PRs: prNums})
		}
	}
	return activeDomains, locks
}

func domainsFromFile(file string) []string {
	if m := opsDomainRe.FindStringSubmatch(file); len(m) == 2 {
		if m[1] != "schema" && m[1] != "schema_test" {
			return []string{m[1]}
		}
	}
	if strings.HasPrefix(file, "internal/") {
		parts := strings.Split(file, "/")
		if len(parts) >= 2 && parts[1] != "" {
			return []string{parts[1]}
		}
	}
	return nil
}

func issueDomains(iss Issue, contentionFiles []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	for _, d := range iss.Domains {
		add(d)
	}
	for _, label := range iss.Labels {
		if strings.HasPrefix(label, "domain:") {
			add(strings.TrimPrefix(label, "domain:"))
		}
	}
	var textBuilder strings.Builder
	textBuilder.WriteString(iss.Title)
	textBuilder.WriteByte('\n')
	textBuilder.WriteString(iss.Body)
	for _, c := range iss.Comments {
		if !isTrustedAssociation(c.AuthorAssociation) {
			continue
		}
		textBuilder.WriteByte('\n')
		textBuilder.WriteString(c.Body)
	}
	text := textBuilder.String()
	for _, m := range opsDomainRe.FindAllStringSubmatch(text, -1) {
		if len(m) == 2 && m[1] != "schema" && m[1] != "schema_test" {
			add(m[1])
		}
	}
	for _, f := range contentionFiles {
		if strings.Contains(text, f) {
			add(f)
		}
	}
	sort.Strings(out)
	return out
}

func domainConflict(domains []string, activeDomainPRs map[string][]int, ownPR *PullRequest) string {
	ownNum := 0
	if ownPR != nil {
		ownNum = ownPR.Number
	}
	for _, dom := range domains {
		var conflicting []string
		for _, prNum := range activeDomainPRs[dom] {
			if prNum != ownNum {
				conflicting = append(conflicting, fmt.Sprintf("#%d", prNum))
			}
		}
		if len(conflicting) > 0 {
			return fmt.Sprintf("domain/contention lock %q held by open PR %s", dom, strings.Join(conflicting, ", "))
		}
	}
	return ""
}

func mapOpenPRsByIssue(prs []PullRequest, repo string) map[int]*PullRequest {
	out := map[int]*PullRequest{}
	for i := range prs {
		pr := &prs[i]
		if !isOpen(pr.State) || !isTrustedFactoryPR(*pr, repo) {
			continue
		}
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
		for _, issueNum := range linked {
			if prev, ok := out[issueNum]; !ok || pr.Number > prev.Number {
				out[issueNum] = pr
			}
		}
	}
	return out
}

func latestHumanDecision(iss Issue) string {
	var pausedAt time.Time
	for _, ev := range iss.Events {
		if ev.Label == "needs-human" && ev.Event == "labeled" {
			if ev.CreatedAt.After(pausedAt) {
				pausedAt = ev.CreatedAt
			}
		}
	}
	// Prefer the latest trusted comment containing "## Human decision", or the latest
	// trusted comment posted at/after the needs-human label was applied.
	comments := make([]Comment, 0, len(iss.Comments))
	for _, c := range iss.Comments {
		if isTrustedAssociation(c.AuthorAssociation) {
			comments = append(comments, c)
		}
	}
	sort.Slice(comments, func(i, j int) bool {
		if !comments[i].CreatedAt.Equal(comments[j].CreatedAt) {
			return comments[i].CreatedAt.After(comments[j].CreatedAt)
		}
		return comments[i].ID > comments[j].ID
	})
	for _, c := range comments {
		if strings.Contains(strings.ToLower(c.Body), "## human decision") {
			return strings.TrimSpace(c.Body)
		}
	}
	if !pausedAt.IsZero() {
		for _, c := range comments {
			if !c.CreatedAt.Before(pausedAt) && strings.TrimSpace(c.Body) != "" {
				return strings.TrimSpace(c.Body)
			}
		}
		return ""
	}
	if len(comments) > 0 {
		return strings.TrimSpace(comments[0].Body)
	}
	return ""
}

func buildResumeBrief(iss Issue, pr PullRequest, humanDecision string) string {
	var b strings.Builder
	if humanDecision != "" {
		b.WriteString("Authoritative maintainer direction:\n")
		b.WriteString(humanDecision)
		b.WriteString("\n\n")
	}
	fmt.Fprintf(&b, "Resume existing PR #%d on branch %s for issue #%d (%s). Do not open a duplicate branch or PR.",
		pr.Number, pr.HeadRef, iss.Number, iss.Title)
	return b.String()
}

func computeMetrics(snap Snapshot, cfg Config, cbOpen bool, mainGreen bool, workMix WorkMixSummary, capTelemetry *CapabilityTelemetry) Metrics {
	// Rolling PR metrics over the last MetricsWindow merged/closed PRs (or PRs with CI data).
	var recent []PullRequest
	for _, pr := range snap.PullRequests {
		if pr.Merged || pr.FirstPassCI != nil || pr.Retries > 0 {
			recent = append(recent, pr)
		}
	}
	sort.Slice(recent, func(i, j int) bool {
		ti := prSortTime(recent[i])
		tj := prSortTime(recent[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return recent[i].Number > recent[j].Number
	})
	if len(recent) > cfg.MetricsWindow {
		recent = recent[:cfg.MetricsWindow]
	}

	firstPassTotal, firstPassCount := 0, 0
	mergedCount, retriesSum := 0, 0
	for _, pr := range recent {
		if pr.FirstPassCI != nil {
			firstPassTotal++
			if *pr.FirstPassCI {
				firstPassCount++
			}
		}
		if pr.Merged {
			mergedCount++
			retriesSum += pr.Retries
		}
	}

	firstPassRatio := 0.0
	if firstPassTotal > 0 {
		firstPassRatio = round4(float64(firstPassCount) / float64(firstPassTotal))
	}
	retriesAvg := 0.0
	if mergedCount > 0 {
		retriesAvg = round4(float64(retriesSum) / float64(mergedCount))
	}

	openCounts := map[string]int{}
	for _, stage := range openStages {
		openCounts[stage] = 0
	}
	for _, iss := range snap.Issues {
		if !isOpen(iss.State) {
			continue
		}
		if hasLabel(iss.Labels, "incident") {
			openCounts["incident"]++
		}
		if hasLabel(iss.Labels, "needs-human") {
			openCounts["needs_human"]++
		}
		for _, st := range []string{"research", "spec", "arch-review", "decompose", "ready", "review", "verify"} {
			if hasLabel(iss.Labels, "stage:"+st) {
				openCounts[st]++
			}
		}
	}

	cbVal := 0
	if cbOpen {
		cbVal = 1
	}
	mgVal := 0
	if mainGreen {
		mgVal = 1
	}

	mixRatio := map[string]float64{}
	for _, bucket := range mixBuckets {
		mixRatio[bucket] = workMix.ActualRatios[bucket]
	}

	m := Metrics{
		CircuitBreakerOpen:      cbVal,
		MainGreen:               mgVal,
		FirstPassCIRatio:        firstPassRatio,
		RetriesToMergeAvg:       retriesAvg,
		RetryRepeatFailureTotal: CountRetryRepeatFailures(snap),
		WorkMixRatio:            mixRatio,
		OpenIssues:              openCounts,
	}
	if capTelemetry != nil {
		m.CapabilitiesActive = capTelemetry.ActiveCapabilities
		m.CapabilitiesVerifiedTotal = capTelemetry.VerifiedCapabilities
		m.CapabilityChildrenRunnable = capTelemetry.RunnableChildren
		m.CapabilityChildrenBlocked = capTelemetry.BlockedChildren
		m.CapabilityBlockingGaps = capTelemetry.OutstandingBlockingGaps
		m.CapabilityCorrectiveSlices = capTelemetry.CorrectiveSlicesGenerated
		m.CapabilityTokensTotal = capTelemetry.TotalTokens
		m.CapabilityDurationSeconds = capTelemetry.CumulativeDurationSeconds
	}
	return m
}

func isOpen(state string) bool {
	s := strings.ToLower(strings.TrimSpace(state))
	return s == "" || s == "open"
}

func hasLabel(labels []string, target string) bool {
	for _, l := range labels {
		if strings.EqualFold(strings.TrimSpace(l), target) {
			return true
		}
	}
	return false
}

func mixBucket(labels []string) string {
	for _, bucket := range mixBuckets {
		if hasLabel(labels, "mix:"+bucket) {
			return bucket
		}
	}
	return ""
}

func issueStage(labels []string) string {
	for _, st := range []string{"verify", "decompose", "arch-review", "ready", "spec", "review", "research"} {
		if hasLabel(labels, "stage:"+st) {
			return st
		}
	}
	return ""
}

func bucketDeficit(bucket string, deficits map[string]float64) float64 {
	if bucket == "" {
		return -1.0
	}
	return deficits[bucket]
}

func bucketPriority(bucket string) int {
	for i, b := range mixBuckets {
		if b == bucket {
			return i
		}
	}
	return len(mixBuckets)
}

func issueSortTime(iss Issue) time.Time {
	if iss.ClosedAt != nil && !iss.ClosedAt.IsZero() {
		return *iss.ClosedAt
	}
	if !iss.UpdatedAt.IsZero() {
		return iss.UpdatedAt
	}
	return iss.CreatedAt
}

func prSortTime(pr PullRequest) time.Time {
	if pr.MergedAt != nil && !pr.MergedAt.IsZero() {
		return *pr.MergedAt
	}
	if pr.ClosedAt != nil && !pr.ClosedAt.IsZero() {
		return *pr.ClosedAt
	}
	return pr.CreatedAt
}

func appendUniqueInt(list []int, val int) []int {
	for _, x := range list {
		if x == val {
			return list
		}
	}
	return append(list, val)
}

func sortedKeys(m map[string][]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortBlockedAndEscalations(dec *Decision) {
	sort.Slice(dec.Blocked, func(i, j int) bool { return dec.Blocked[i].Number < dec.Blocked[j].Number })
	sort.Slice(dec.Escalations, func(i, j int) bool { return dec.Escalations[i].Number < dec.Escalations[j].Number })
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func classifyPRChecks(pr PullRequest) string {
	hasPending := false
	for _, cr := range pr.CheckRuns {
		if pr.HeadSHA != "" && cr.HeadSHA != "" && !shaMatches(pr.HeadSHA, cr.HeadSHA) {
			continue
		}
		conc := strings.ToLower(strings.TrimSpace(cr.Conclusion))
		switch conc {
		case "":
			hasPending = true
		case "failure", "timed_out", "action_required", "startup_failure":
			return "failed"
		}
	}
	if hasPending {
		return "pending"
	}
	return "green"
}

func classifyPRReview(pr PullRequest) string {
	reviews := append([]ReviewComment(nil), pr.Reviews...)
	sort.Slice(reviews, func(i, j int) bool {
		if !reviews[i].CreatedAt.Equal(reviews[j].CreatedAt) {
			return reviews[i].CreatedAt.Before(reviews[j].CreatedAt)
		}
		return reviews[i].ID < reviews[j].ID
	})
	state := "none"
	for _, r := range reviews {
		if !isTrustedAssociation(r.AuthorAssociation) {
			continue
		}
		verdict := strings.ToUpper(strings.TrimSpace(r.Verdict))
		if verdict == "DISMISSED" || verdict == "PENDING" {
			continue
		}
		resolved := ""
		switch verdict {
		case "APPROVED", "APPROVE":
			resolved = "approved"
		case "CHANGES_REQUESTED", "REQUEST_CHANGES":
			resolved = "changes_requested"
		default:
			if m := reviewVerdictRe.FindStringSubmatch(r.Body); len(m) == 2 {
				if strings.EqualFold(m[1], "APPROVE") {
					resolved = "approved"
				} else if strings.EqualFold(m[1], "REQUEST_CHANGES") {
					resolved = "changes_requested"
				}
			}
		}
		if resolved == "" {
			continue
		}
		if pr.HeadSHA != "" {
			matched := false
			if r.HeadSHA != "" && shaMatches(pr.HeadSHA, r.HeadSHA) {
				matched = true
			} else {
				for _, tok := range reviewSHARe.FindAllString(strings.ToLower(r.Body), -1) {
					if shaMatches(pr.HeadSHA, tok) {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
		}
		state = resolved
	}
	return state
}

func shaMatches(target, candidate string) bool {
	t := strings.ToLower(strings.TrimSpace(target))
	c := strings.ToLower(strings.TrimSpace(candidate))
	if t == "" || c == "" {
		return false
	}
	return strings.HasPrefix(t, c) || strings.HasPrefix(c, t)
}
