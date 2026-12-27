package factorycontrol

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

type archParentGapEntry struct {
	gap       BlockingGap
	checkCats map[string]string
}

type archIssueAnalysis struct {
	issue                   Issue
	isSlice                 bool
	isCapability            bool
	sliceMeta               *SliceMeta
	scopeAssessment         *ScopeAssessment
	trustedReviews          []observedArchReview
	trustedExemption        *ArchExemption
	latestValidRemediation  *ArchRemediationEnvelope
	replanSpecProvenance    bool
	replanSpecAdjudication  bool
	hasSpecLock             bool
	lockTime                time.Time
	hadStageArchReview      bool
	hasStageReturnToSpec    bool
	hasPostLockSpecMetaEdit bool
	prProvenanceClasses     map[int]string
	ignoredUntrusted        int
}

// EvaluateArchMetrics runs the pure, read-only (dry_run: true) architectural
// rework, contract churn, duplicate-primitive, corrective-work, and
// gate-latency evaluator over a Snapshot and explicit ArchMetricsOptions
// (ADR-0003). It performs zero wall-clock, filesystem, git, or network I/O.
func EvaluateArchMetrics(snap Snapshot, opts ArchMetricsOptions) (ArchMetricsReport, error) {
	win, err := resolveArchMetricsWindow(snap, opts)
	if err != nil {
		return ArchMetricsReport{}, err
	}

	issuesMissing := collectArchIssuesMissingEvidence(snap)
	prsMissing := collectArchPRsMissingEvidence(snap)
	supersededMissing := unionDedupSortedStrings(issuesMissing, prsMissing)

	// Sort copies of issues and PRs for deterministic evaluation without mutating snap.
	issues := append([]Issue(nil), snap.Issues...)
	sort.Slice(issues, func(i, j int) bool {
		return issues[i].Number < issues[j].Number
	})
	prs := append([]PullRequest(nil), snap.PullRequests...)
	sort.Slice(prs, func(i, j int) bool {
		return prs[i].Number < prs[j].Number
	})

	controllerExport := opts.ControllerExport
	if controllerExport == nil {
		controllerExport = snap.ControllerExport
	}

	// Pre-index PRs via canonical ResolvePROwnership (reusing escalation_evidence.go).
	prsByIssue := make(map[int][]PullRequest)
	mergedPRByIssue := make(map[int]bool)
	ignoredUntrusted := 0
	for _, pr := range prs {
		own := ResolvePROwnership(pr, snap.Repository)
		if own.Fork || own.CrossRepo {
			if prTimestampInWindowOrZero(pr, win) {
				ignoredUntrusted++
			}
			continue
		}
		if own.Conflicting || len(own.Issues) != 1 {
			continue
		}
		owner := own.Issues[0]
		prsByIssue[owner] = append(prsByIssue[owner], pr)
		if isMergedPR(pr) {
			mergedPRByIssue[owner] = true
		}
	}

	// Single-pass analysis of each issue's comments, events, and metadata so
	// untrusted events are never double-counted across outcomes.
	analyses := make([]archIssueAnalysis, len(issues))
	analysisByNum := make(map[int]*archIssueAnalysis, len(issues))
	for i, iss := range issues {
		analyses[i] = analyzeArchIssue(iss, win, mergedPRByIssue[iss.Number])
		ignoredUntrusted += analyses[i].ignoredUntrusted
		analysisByNum[iss.Number] = &analyses[i]
	}

	// Build parent capability CompletenessReport blocking-gap lookup and collect
	// verified ADR invariant gaps from parent reports.
	parentGapIndex := make(map[string]archParentGapEntry)
	adrInvGapKeys := make(map[string]bool)
	for _, a := range analyses {
		reports := ResolveCompletenessReports(a.issue)
		for _, rep := range reports {
			checkCats := checkCategoryByNormID(rep.ArchitecturalChecks)
			reportInWin := inArchWindow(rep.VerifiedAt, win) ||
				(rep.VerifiedAt.IsZero() && issueActiveInWindow(a.issue, win))
			for _, g := range rep.BlockingGaps {
				normCrit := strings.ToUpper(strings.TrimSpace(g.Criterion))
				if normCrit != "" {
					key := fmt.Sprintf("%d:%s", a.issue.Number, normCrit)
					parentGapIndex[key] = archParentGapEntry{gap: g, checkCats: checkCats}
				}
				if reportInWin && effectiveGapCategory(g, checkCats) == ArchCheckCategoryADRInvariant && normCrit != "" {
					adrInvGapKeys[fmt.Sprintf("%d:%s", a.issue.Number, normCrit)] = true
				}
			}
		}
	}

	postSpec := evaluatePostSpecRedesigns(analyses, win, issuesMissing, controllerExport, snap.Repository)
	superseded := evaluateSupersededSlices(analyses, prs, analysisByNum, prsByIssue, mergedPRByIssue, win, supersededMissing, controllerExport, snap.Repository)
	contractChurn := evaluatePublicContractChurn(opts.GitContractWindow)
	dupPrims := evaluateDuplicatePrimitives(opts.StructuralDuplicateScan)
	corrective := evaluateArchCorrectiveWork(analyses, parentGapIndex, adrInvGapKeys, win, issuesMissing)
	gateLatency := evaluateGateLatencyAndOverhead(analyses, win, issuesMissing, controllerExport, snap)

	reportMissing := make([]string, 0)
	overallStatus := EvidenceStatusComplete
	outcomesStatus := []struct {
		status  string
		missing []string
	}{
		{postSpec.EvidenceStatus, postSpec.MissingEvidence},
		{superseded.EvidenceStatus, superseded.MissingEvidence},
		{contractChurn.EvidenceStatus, contractChurn.MissingEvidence},
		{dupPrims.EvidenceStatus, dupPrims.MissingEvidence},
		{corrective.EvidenceStatus, corrective.MissingEvidence},
		{gateLatency.EvidenceStatus, gateLatency.MissingEvidence},
	}
	for _, os := range outcomesStatus {
		if os.status != EvidenceStatusComplete {
			overallStatus = EvidenceStatusIndeterminate
			reportMissing = append(reportMissing, os.missing...)
		}
	}
	reportMissing = nonNilDedupSortedStrings(reportMissing)

	return ArchMetricsReport{
		Schema:                 FactoryArchMetricsSchemaV1,
		DryRun:                 true,
		Repository:             strings.TrimSpace(snap.Repository),
		Window:                 win,
		EvidenceStatus:         overallStatus,
		MissingEvidence:        reportMissing,
		IgnoredUntrustedEvents: ignoredUntrusted,
		Outcomes: ArchMetricsOutcomes{
			PostSpecRedesigns:      postSpec,
			SupersededSlices:       superseded,
			PublicContractChurn:    contractChurn,
			DuplicatePrimitives:    dupPrims,
			ArchCorrectiveWork:     corrective,
			GateLatencyAndOverhead: gateLatency,
		},
	}, nil
}

// ResolveArchMetricsWindow deterministically resolves the UTC evaluation window
// from explicit ArchMetricsOptions and Snapshot timestamps without wall-clock I/O.
func ResolveArchMetricsWindow(snap Snapshot, opts ArchMetricsOptions) (ArchMetricsWindow, error) {
	return resolveArchMetricsWindow(snap, opts)
}

func resolveArchMetricsWindow(snap Snapshot, opts ArchMetricsOptions) (ArchMetricsWindow, error) {
	if opts.WindowDays < 0 || opts.WindowDays > 365 {
		return ArchMetricsWindow{}, fmt.Errorf("window_days must be in 1..365, got %d", opts.WindowDays)
	}

	var end time.Time
	switch {
	case !opts.Until.IsZero():
		end = opts.Until.UTC()
	case snap.ObservedAt != nil && !snap.ObservedAt.IsZero():
		end = snap.ObservedAt.UTC()
	case !snap.GeneratedAt.IsZero():
		end = snap.GeneratedAt.UTC()
	case opts.GitContractWindow != nil && !opts.GitContractWindow.Window.End.IsZero():
		end = opts.GitContractWindow.Window.End.UTC()
	case !opts.Since.IsZero():
		days := opts.WindowDays
		if days == 0 {
			days = DefaultArchMetricsWindowDays
		}
		end = opts.Since.UTC().Add(time.Duration(days) * 24 * time.Hour)
	default:
		return ArchMetricsWindow{}, fmt.Errorf("arch-metrics requires explicit Since/Until or snapshot ObservedAt/GeneratedAt timestamp")
	}

	var start time.Time
	days := opts.WindowDays
	if !opts.Since.IsZero() {
		start = opts.Since.UTC()
		if !start.Before(end) {
			return ArchMetricsWindow{}, fmt.Errorf("arch-metrics window start (%s) must be before end (%s)", start.Format(time.RFC3339), end.Format(time.RFC3339))
		}
		if days == 0 {
			d := int(math.Round(end.Sub(start).Hours() / 24.0))
			if d < 1 {
				d = 1
			}
			days = d
		}
	} else {
		if days == 0 {
			days = DefaultArchMetricsWindowDays
		}
		start = end.Add(-time.Duration(days) * 24 * time.Hour)
	}

	return ArchMetricsWindow{
		Start: start,
		End:   end,
		Days:  days,
	}, nil
}

func collectArchIssuesMissingEvidence(snap Snapshot) []string {
	var missing []string
	if strings.TrimSpace(snap.Repository) == "" {
		missing = append(missing, "snapshot_repository_missing")
	}
	if snap.ObservationCompleteness == nil {
		missing = append(missing, "issues_incomplete")
	} else {
		oc := snap.ObservationCompleteness
		if oc.Issues == nil {
			missing = append(missing, "issues_incomplete")
		} else {
			missing = append(missing, checkCollectionCompleteness(oc.Issues, "issues")...)
		}
		missing = append(missing, oc.MissingSources...)
	}
	for _, iss := range snap.Issues {
		if iss.Observation == nil {
			continue
		}
		obs := iss.Observation
		if obs.Complete != nil && !*obs.Complete {
			missing = append(missing, "issue_observation_incomplete")
		}
		missing = append(missing, checkCollectionCompleteness(obs.Timeline, "issue_timeline")...)
		missing = append(missing, checkCollectionCompleteness(obs.Comments, "issue_comments")...)
		missing = append(missing, obs.MissingSources...)
	}
	return nonNilDedupSortedStrings(missing)
}

func collectArchPRsMissingEvidence(snap Snapshot) []string {
	var missing []string
	if strings.TrimSpace(snap.Repository) == "" {
		missing = append(missing, "snapshot_repository_missing")
	}
	if snap.ObservationCompleteness == nil {
		missing = append(missing, "pull_requests_incomplete")
	} else {
		oc := snap.ObservationCompleteness
		missing = append(missing, checkCollectionCompleteness(oc.PullRequests, "pull_requests")...)
		missing = append(missing, checkCollectionCompleteness(oc.OpenPullRequests, "open_pull_requests")...)
		missing = append(missing, checkCollectionCompleteness(oc.ClosedPullRequests, "closed_pull_requests")...)
		if oc.PullRequests == nil {
			switch {
			case oc.OpenPullRequests == nil && oc.ClosedPullRequests == nil:
				missing = append(missing, "pull_requests_incomplete")
			case oc.OpenPullRequests == nil:
				missing = append(missing, "open_pull_requests_incomplete")
			case oc.ClosedPullRequests == nil:
				missing = append(missing, "closed_pull_requests_incomplete")
			}
		}
		missing = append(missing, oc.MissingSources...)
	}
	for _, pr := range snap.PullRequests {
		if pr.Observation == nil {
			continue
		}
		obs := pr.Observation
		if obs.Complete != nil && !*obs.Complete {
			missing = append(missing, "pr_observation_incomplete")
		}
		missing = append(missing, checkCollectionCompleteness(obs.Reviews, "pr_reviews")...)
		missing = append(missing, checkCollectionCompleteness(obs.CheckRuns, "pr_check_runs")...)
		missing = append(missing, checkCollectionCompleteness(obs.ClosingRefs, "pr_closing_refs")...)
		missing = append(missing, obs.MissingSources...)
	}
	return nonNilDedupSortedStrings(missing)
}

func analyzeArchIssue(iss Issue, win ArchMetricsWindow, hasMergedPR bool) archIssueAnalysis {
	sm := ResolveSliceMeta(iss)
	isCap := IsCapabilityIssue(iss)
	isSlice := !isCap && (hasLabel(iss.Labels, LabelTypeSlice) || sm != nil)

	a := archIssueAnalysis{
		issue:               iss,
		isSlice:             isSlice,
		isCapability:        isCap,
		sliceMeta:           sm,
		scopeAssessment:     ResolveScopeAssessment(iss),
		trustedExemption:    ResolveArchExemption(iss),
		prProvenanceClasses: make(map[int]string),
	}

	// Reuse resolveObservedArchReviews for trusted planfi-arch-review markers.
	observedReviews, _ := resolveObservedArchReviews(iss)
	for _, ob := range observedReviews {
		if ob.parseErr == nil && (ob.verdict.Issue == 0 || ob.verdict.Issue == iss.Number) {
			a.trustedReviews = append(a.trustedReviews, ob)
		}
	}

	// Single chronological pass over comments for untrusted events,
	// escalation/adjudication replan_spec envelopes, and standalone
	// planfi-arch-remediation envelopes.
	comments := sortedCommentsChronological(iss.Comments)
	for _, c := range comments {
		inWinOrZero := c.CreatedAt.IsZero() || inArchWindow(c.CreatedAt, win)

		// 1. Untrusted planfi-arch-review markers.
		if revMatches := archReviewMarkerRe.FindAllStringSubmatch(c.Body, -1); len(revMatches) > 0 {
			if !isExplicitlyTrustedAssociation(c.AuthorAssociation) && inWinOrZero {
				a.ignoredUntrusted += len(revMatches)
			}
			continue
		}

		// 2. Untrusted planfi-arch-exemption markers.
		if exMatches := archExemptionRe.FindAllStringSubmatch(c.Body, -1); len(exMatches) > 0 {
			if !isExplicitlyOwnerAssociation(c.AuthorAssociation) && inWinOrZero {
				a.ignoredUntrusted += len(exMatches)
			}
			continue
		}

		// 3. Standalone control envelopes (escalation provenance, adjudication, arch-remediation).
		inner, isStandalone := extractSingleHTMLCommentBody(c.Body)
		if isStandalone {
			switch {
			case standaloneArchRemediationPrefixRe.MatchString(inner):
				if !IsDesignatedControlEnvelopeActor(c) {
					if inWinOrZero {
						a.ignoredUntrusted++
					}
					continue
				}
				if env, err := ParseArchRemediationEnvelope(c.Body); err == nil && env.Issue == iss.Number {
					cp := env
					a.latestValidRemediation = &cp
				}
				continue

			case standaloneEscalationProvenancePrefixRe.MatchString(inner):
				if !IsDesignatedControlEnvelopeActor(c) {
					if inWinOrZero {
						a.ignoredUntrusted++
					}
					continue
				}
				if rec, err := ParseEscalationProvenanceEnvelope(c.Body); err == nil && rec.Issue == iss.Number {
					if rec.RoutingAction == EscalationActionReplanSpec && inArchWindow(c.CreatedAt, win) {
						a.replanSpecProvenance = true
					}
					if rec.PR != nil && *rec.PR > 0 && rec.FailureClass != "" {
						a.prProvenanceClasses[*rec.PR] = mergeFailureClass(a.prProvenanceClasses[*rec.PR], rec.FailureClass)
					}
				}
				continue

			case standaloneAdjudicationPrefixRe.MatchString(inner):
				if !IsDesignatedControlEnvelopeActor(c) {
					if inWinOrZero {
						a.ignoredUntrusted++
					}
					continue
				}
				if env, err := ParseAdjudicationEnvelope(c.Body); err == nil && env.Issue == iss.Number {
					if strings.EqualFold(strings.TrimSpace(env.Verdict), "REPLAN_SPEC") && inArchWindow(c.CreatedAt, win) {
						a.replanSpecAdjudication = true
					}
				}
				continue
			}
		}
	}

	// Scan events in causal order to establish spec-lock time, stage:arch-review
	// presence, stage:spec returns, and untrusted event rejections.
	events := orderedIssueEvents(iss.Events)
	for _, ev := range events {
		if !isTrustedIssueEvent(ev) {
			if ev.CreatedAt.IsZero() || inArchWindow(ev.CreatedAt, win) {
				a.ignoredUntrusted++
			}
			continue
		}
		evType := strings.ToLower(strings.TrimSpace(ev.Event))
		label := strings.ToLower(strings.TrimSpace(ev.Label))
		if evType == "labeled" {
			if label == LabelStageArchReview {
				a.hadStageArchReview = true
			}
			if isPostSpecStageLabel(label) {
				if !a.hasSpecLock || (!ev.CreatedAt.IsZero() && (a.lockTime.IsZero() || ev.CreatedAt.Before(a.lockTime))) {
					a.hasSpecLock = true
					if !ev.CreatedAt.IsZero() {
						a.lockTime = ev.CreatedAt
					}
				}
			}
			if label == "stage:spec" && a.hasSpecLock && inArchWindow(ev.CreatedAt, win) {
				a.hasStageReturnToSpec = true
			}
		}
	}

	if hasLabel(iss.Labels, LabelStageArchReview) {
		a.hadStageArchReview = true
	}

	// Trusted planfi-arch-review comments also establish spec-lock if no earlier label event exists.
	for _, ob := range a.trustedReviews {
		ts := observedReviewTimestamp(ob)
		if !a.hasSpecLock {
			a.hasSpecLock = true
			a.lockTime = ts
		} else if !ts.IsZero() && (a.lockTime.IsZero() || ts.Before(a.lockTime)) {
			a.lockTime = ts
		}
	}

	// Fallback spec-lock detection when timeline events are absent in compact snapshots.
	if !a.hasSpecLock {
		if hasPostSpecStageLabel(iss.Labels) || hasMergedPR {
			a.hasSpecLock = true
			a.lockTime = iss.CreatedAt
		}
	}

	// Check for post-lock trusted spec-meta updates (outside initial stage:spec drafting).
	if a.hasSpecLock && !a.lockTime.IsZero() {
		for _, c := range comments {
			if !isExplicitlyTrustedSpecComment(iss.Number, c) {
				continue
			}
			if c.CreatedAt.After(a.lockTime) && inArchWindow(c.CreatedAt, win) && specMetaMarkerRe.MatchString(c.Body) {
				if !a.hasStageReturnToSpec {
					a.hasPostLockSpecMetaEdit = true
				}
			}
		}
	}

	return a
}

func evaluatePostSpecRedesigns(
	analyses []archIssueAnalysis,
	win ArchMetricsWindow,
	issuesMissing []string,
	controllerExport *ControllerObservationExport,
	repo string,
) PostSpecRedesignsOutcome {
	if len(issuesMissing) > 0 {
		return PostSpecRedesignsOutcome{
			EvidenceStatus:  EvidenceStatusIndeterminate,
			MissingEvidence: issuesMissing,
		}
	}

	// Index controller-recorded replan_spec attempts within window.
	controllerReplanByIssue := make(map[int]bool)
	if controllerExportMatchesRepo(controllerExport, repo) {
		for _, att := range controllerExport.ConsumedAttempts {
			if att.Issue <= 0 || att.Action != EscalationActionReplanSpec {
				continue
			}
			if att.Repository != "" && repo != "" && !strings.EqualFold(strings.TrimSpace(att.Repository), strings.TrimSpace(repo)) {
				continue
			}
			if (att.ReservedAt != nil && inArchWindow(*att.ReservedAt, win)) ||
				(att.CompletedAt != nil && inArchWindow(*att.CompletedAt, win)) {
				controllerReplanByIssue[att.Issue] = true
			}
		}
	}

	reviseCount := 0
	returnToSpecCount := 0
	replanSpecCount := 0
	digestChurnCount := 0
	affectedIssues := 0
	specLockedDenom := 0

	for _, a := range analyses {
		if !a.hasSpecLock {
			continue
		}

		// Per-issue deduplicated signal flags.
		hasRevise := false
		for _, ob := range a.trustedReviews {
			if strings.EqualFold(strings.TrimSpace(ob.verdict.Verdict), "REVISE") {
				ts := observedReviewTimestamp(ob)
				if inArchWindow(ts, win) {
					hasRevise = true
					break
				}
			}
		}

		hasReturnToSpec := a.hasStageReturnToSpec
		hasReplanSpec := a.replanSpecProvenance || a.replanSpecAdjudication || controllerReplanByIssue[a.issue.Number]
		hasDigestChurn := detectPostLockDigestChurn(a, win)

		hasAnySignal := hasRevise || hasReturnToSpec || hasReplanSpec || hasDigestChurn

		inWin := hasAnySignal ||
			inArchWindow(a.lockTime, win) ||
			(a.issue.ClosedAt != nil && inArchWindow(*a.issue.ClosedAt, win)) ||
			(a.lockTime.IsZero() && (inArchWindow(a.issue.CreatedAt, win) || inArchWindow(a.issue.UpdatedAt, win)))
		if !inWin {
			continue
		}

		specLockedDenom++
		if hasRevise {
			reviseCount++
		}
		if hasReturnToSpec {
			returnToSpecCount++
		}
		if hasReplanSpec {
			replanSpecCount++
		}
		if hasDigestChurn {
			digestChurnCount++
		}
		if hasAnySignal {
			affectedIssues++
		}
	}

	totalCount := reviseCount + returnToSpecCount + replanSpecCount + digestChurnCount
	var redesignRate *float64
	if specLockedDenom > 0 {
		redesignRate = float64Ptr(round4(float64(affectedIssues) / float64(specLockedDenom)))
	}

	return PostSpecRedesignsOutcome{
		EvidenceStatus:  EvidenceStatusComplete,
		MissingEvidence: []string{},
		TotalCount:      intPtr(totalCount),
		BySignal: PostSpecRedesignSignals{
			ArchReviewRevise:     intPtr(reviseCount),
			StageReturnToSpec:    intPtr(returnToSpecCount),
			EscalationReplanSpec: intPtr(replanSpecCount),
			PostLockDigestChurn:  intPtr(digestChurnCount),
		},
		AffectedIssuesCount:         intPtr(affectedIssues),
		SpecLockedIssuesDenominator: intPtr(specLockedDenom),
		RedesignRate:                redesignRate,
	}
}

func detectPostLockDigestChurn(a archIssueAnalysis, win ArchMetricsWindow) bool {
	currentDigest := ComputeSpecDigest(a.issue)
	comments := sortedCommentsChronological(a.issue.Comments)

	for _, ob := range a.trustedReviews {
		if !strings.EqualFold(strings.TrimSpace(ob.verdict.Verdict), "APPROVE") {
			continue
		}
		reviewedDigest := strings.ToLower(strings.TrimSpace(ob.verdict.SpecDigestSHA256))
		if reviewedDigest == "" || reviewedDigest == currentDigest {
			continue
		}
		approveTS := observedReviewTimestamp(ob)
		// Attribute to window if the approval, a subsequent trusted spec comment,
		// or the issue body update falls within the evaluation window.
		if inArchWindow(approveTS, win) {
			return true
		}
		if !approveTS.IsZero() && a.issue.UpdatedAt.After(approveTS) && inArchWindow(a.issue.UpdatedAt, win) {
			return true
		}
		for _, c := range comments {
			if !isExplicitlyTrustedSpecComment(a.issue.Number, c) {
				continue
			}
			if (approveTS.IsZero() || c.CreatedAt.After(approveTS)) && inArchWindow(c.CreatedAt, win) {
				return true
			}
		}
	}
	return a.hasPostLockSpecMetaEdit
}

func evaluateSupersededSlices(
	analyses []archIssueAnalysis,
	prs []PullRequest,
	analysisByNum map[int]*archIssueAnalysis,
	prsByIssue map[int][]PullRequest,
	mergedPRByIssue map[int]bool,
	win ArchMetricsWindow,
	missing []string,
	controllerExport *ControllerObservationExport,
	repo string,
) SupersededSlicesOutcome {
	if len(missing) > 0 {
		return SupersededSlicesOutcome{
			EvidenceStatus:  EvidenceStatusIndeterminate,
			MissingEvidence: missing,
		}
	}

	// Pre-index controller consumed attempt failure classes by PR number.
	controllerPRClass := make(map[int]string)
	if controllerExportMatchesRepo(controllerExport, repo) {
		for _, att := range controllerExport.ConsumedAttempts {
			if att.PR == nil || *att.PR <= 0 || att.FailureClass == "" {
				continue
			}
			if att.Repository != "" && repo != "" && !strings.EqualFold(strings.TrimSpace(att.Repository), strings.TrimSpace(repo)) {
				continue
			}
			controllerPRClass[*att.PR] = mergeFailureClass(controllerPRClass[*att.PR], att.FailureClass)
		}
	}

	supersededPRs := 0
	excludedTransientPRs := 0

	for _, pr := range prs {
		own := ResolvePROwnership(pr, repo)
		if own.Fork || own.CrossRepo {
			continue
		}
		isClosedUnmerged := strings.EqualFold(strings.TrimSpace(pr.State), "closed") && !pr.Merged
		if !isClosedUnmerged {
			continue
		}
		closedTS := pr.CreatedAt
		if pr.ClosedAt != nil && !pr.ClosedAt.IsZero() {
			closedTS = *pr.ClosedAt
		}
		if !inArchWindow(closedTS, win) {
			continue
		}

		var ownerAnalysis *archIssueAnalysis
		if !own.Conflicting && len(own.Issues) == 1 {
			ownerAnalysis = analysisByNum[own.Issues[0]]
		}
		if isTransientClosedPR(pr, ownerAnalysis, controllerPRClass[pr.Number]) {
			excludedTransientPRs++
			continue
		}
		supersededPRs++
	}

	supersededSlices := 0
	completedSlices := 0
	for _, a := range analyses {
		if !a.isSlice {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(a.issue.State), "closed") {
			continue
		}
		closedTS := a.issue.UpdatedAt
		if a.issue.ClosedAt != nil && !a.issue.ClosedAt.IsZero() {
			closedTS = *a.issue.ClosedAt
		}
		if !inArchWindow(closedTS, win) {
			continue
		}

		completedSlices++
		if !mergedPRByIssue[a.issue.Number] || hasLabel(a.issue.Labels, "superseded") {
			supersededSlices++
		}
	}

	var supersededRate *float64
	if completedSlices > 0 {
		supersededRate = float64Ptr(round4(float64(supersededSlices) / float64(completedSlices)))
	}

	return SupersededSlicesOutcome{
		EvidenceStatus:             EvidenceStatusComplete,
		MissingEvidence:            []string{},
		SupersededPRsCount:         intPtr(supersededPRs),
		SupersededSlicesCount:      intPtr(supersededSlices),
		CompletedSlicesDenominator: intPtr(completedSlices),
		SupersededRate:             supersededRate,
		ExcludedTransientPRsCount:  intPtr(excludedTransientPRs),
	}
}

func isTransientClosedPR(pr PullRequest, ownerAnalysis *archIssueAnalysis, controllerClass string) bool {
	if fc := strings.ToLower(strings.TrimSpace(pr.FailureCause)); fc != "" {
		return fc == FailureClassInfraOrQuotaTransient
	}

	mergedClass := ""
	if ownerAnalysis != nil {
		if fc := ownerAnalysis.prProvenanceClasses[pr.Number]; fc != "" {
			mergedClass = mergeFailureClass(mergedClass, fc)
		}
	}
	if controllerClass != "" {
		mergedClass = mergeFailureClass(mergedClass, controllerClass)
	}

	for _, rev := range pr.Reviews {
		if !isExplicitlyTrustedAssociation(rev.AuthorAssociation) {
			continue
		}
		meta := ParseOpeningReviewMetadata(rev.Body)
		if fc := strings.ToLower(strings.TrimSpace(rev.FailureClass)); fc != "" && IsValidFailureClass(fc) {
			mergedClass = mergeFailureClass(mergedClass, fc)
		} else if fc := strings.ToLower(strings.TrimSpace(meta.FailureClass)); fc != "" && IsValidFailureClass(fc) {
			mergedClass = mergeFailureClass(mergedClass, fc)
		} else if strings.EqualFold(strings.TrimSpace(rev.State), "CHANGES_REQUESTED") ||
			strings.EqualFold(strings.TrimSpace(rev.Verdict), "REQUEST_CHANGES") {
			mergedClass = mergeFailureClass(mergedClass, resolveReviewFailureClass(rev, meta))
		}
	}

	if mergedClass != "" {
		return mergedClass == FailureClassInfraOrQuotaTransient
	}

	// Fall back to check-run classification when no explicit cause/review/provenance exists.
	hasTransientCR := false
	for _, cr := range pr.CheckRuns {
		conc := strings.ToLower(strings.TrimSpace(cr.Conclusion))
		if conc == "" || conc == "success" || conc == "skipped" || conc == "neutral" {
			continue
		}
		if isTransientCheckRun(cr, conc) {
			hasTransientCR = true
		} else {
			return false
		}
	}
	return hasTransientCR
}

func evaluatePublicContractChurn(gw *GitContractWindow) PublicContractChurnOutcome {
	if gw == nil {
		return PublicContractChurnOutcome{
			EvidenceStatus:  EvidenceStatusIndeterminate,
			MissingEvidence: []string{"git_contract_window:not_provided"},
		}
	}
	if gw.Schema != "" && gw.Schema != FactoryGitContractWindowSchemaV1 {
		return PublicContractChurnOutcome{
			EvidenceStatus:  EvidenceStatusIndeterminate,
			MissingEvidence: []string{"git_contract_window:invalid_schema"},
		}
	}
	if gw.CommitsTruncated {
		return PublicContractChurnOutcome{
			EvidenceStatus:      EvidenceStatusIndeterminate,
			MissingEvidence:     []string{"git_history:commits_truncated"},
			ShippedAnchorRef:    gw.ShippedAnchorRef,
			ShippedAnchorSHA:    gw.ShippedAnchorSHA,
			ShippedAnchorSource: gw.ShippedAnchorSource,
			CommitsAnalyzed:     intPtr(gw.CommitsAnalyzed),
			CommitsTruncated:    true,
		}
	}

	additive := gw.AdditiveOpsCount
	modified := gw.ModifiedShippedOpsCount
	deprecated := gw.DeprecatedOpsAddedCount
	migRework := gw.MigrationReworkCommitsCount
	renameOnly := gw.RenameOnlyOpsMovesCount
	adrRev := gw.ADRRevisionsCount

	// If summary counts are all zero but structured per-commit deltas are provided,
	// derive exact deduplicated counts from Commits.
	if additive == 0 && modified == 0 && deprecated == 0 && migRework == 0 && renameOnly == 0 && adrRev == 0 && len(gw.Commits) > 0 {
		addedSet := make(map[string]bool)
		modSet := make(map[string]bool)
		depSet := make(map[string]bool)
		for _, c := range gw.Commits {
			for _, op := range c.AddedOps {
				if _, shipped := gw.ShippedOps[op]; !shipped && op != "" {
					addedSet[op] = true
				}
			}
			for _, op := range c.ModifiedShippedOps {
				if op != "" {
					modSet[op] = true
				}
			}
			for _, op := range c.DeprecatedOpsAdded {
				if op != "" {
					depSet[op] = true
				}
			}
			if len(c.ReworkedMigrations) > 0 {
				migRework++
			}
			if c.RenameOnlyOpsMove {
				renameOnly++
			}
			if len(c.RevisedADRs) > 0 {
				adrRev++
			}
		}
		additive = len(addedSet)
		modified = len(modSet)
		deprecated = len(depSet)
	}

	churnNum := modified + deprecated + migRework
	churnDenom := additive + churnNum
	var ratio *float64
	if churnDenom > 0 {
		ratio = float64Ptr(round4(float64(churnNum) / float64(churnDenom)))
	}

	return PublicContractChurnOutcome{
		EvidenceStatus:              EvidenceStatusComplete,
		MissingEvidence:             []string{},
		ShippedAnchorRef:            gw.ShippedAnchorRef,
		ShippedAnchorSHA:            gw.ShippedAnchorSHA,
		ShippedAnchorSource:         gw.ShippedAnchorSource,
		CommitsAnalyzed:             intPtr(gw.CommitsAnalyzed),
		CommitsTruncated:            false,
		AdditiveOpsCount:            intPtr(additive),
		ModifiedShippedOpsCount:     intPtr(modified),
		DeprecatedOpsAddedCount:     intPtr(deprecated),
		MigrationReworkCommitsCount: intPtr(migRework),
		RenameOnlyOpsMovesCount:     intPtr(renameOnly),
		ADRRevisionsCount:           intPtr(adrRev),
		ContractChurnRatio:          ratio,
	}
}

func evaluateDuplicatePrimitives(scan *StructuralDuplicateScan) DuplicatePrimitivesOutcome {
	if scan == nil {
		return DuplicatePrimitivesOutcome{
			EvidenceStatus:  EvidenceStatusIndeterminate,
			MissingEvidence: []string{"structural_duplicate_scan:not_provided"},
		}
	}
	if scan.Schema != "" && scan.Schema != FactoryStructuralDuplicateScanSchemaV1 {
		return DuplicatePrimitivesOutcome{
			EvidenceStatus:  EvidenceStatusIndeterminate,
			MissingEvidence: []string{"structural_duplicate_scan:invalid_schema"},
		}
	}

	cohesionCount := scan.TrackedCohesionRemediationsCount
	if cohesionCount == 0 && len(scan.CohesionIDs) > 0 {
		cohesionCount = len(scan.CohesionIDs)
	}

	return DuplicatePrimitivesOutcome{
		EvidenceStatus:                   EvidenceStatusComplete,
		MissingEvidence:                  []string{},
		DeprecatedOpAliasesCount:         intPtr(scan.DeprecatedOpAliasesCount),
		BannedPatternDeclarationsCount:   intPtr(scan.BannedPatternDeclarationsCount),
		DuplicateOpNamesCount:            intPtr(scan.DuplicateOpNamesCount),
		TrackedCohesionRemediationsCount: intPtr(cohesionCount),
	}
}

func evaluateArchCorrectiveWork(
	analyses []archIssueAnalysis,
	parentGapIndex map[string]archParentGapEntry,
	adrInvGapKeys map[string]bool,
	win ArchMetricsWindow,
	issuesMissing []string,
) ArchCorrectiveWorkOutcome {
	if len(issuesMissing) > 0 {
		return ArchCorrectiveWorkOutcome{
			EvidenceStatus:  EvidenceStatusIndeterminate,
			MissingEvidence: issuesMissing,
		}
	}

	archCorrectiveSlices := 0
	archRemediationIssues := 0
	totalCorrectiveSlices := 0
	excludedRoutineBugFixes := 0

	// Copy parent-report invariant gap set so slice-derived invariant gaps merge
	// without double-counting.
	invGapSet := make(map[string]bool, len(adrInvGapKeys))
	for k := range adrInvGapKeys {
		invGapSet[k] = true
	}

	for _, a := range analyses {
		// Strict disjoint precedence: IsCorrective capability slices are governed
		// exclusively by verified CompletenessReport / SatisfiesInvariants attribution.
		// A planfi-arch-remediation comment on an IsCorrective slice NEVER increments
		// arch_remediation_issues_count (preventing double-counting and self-promotion).
		if a.sliceMeta != nil && a.sliceMeta.IsCorrective {
			inWin := (a.issue.ClosedAt != nil && inArchWindow(*a.issue.ClosedAt, win)) ||
				inArchWindow(a.issue.CreatedAt, win)
			if !inWin {
				continue
			}
			totalCorrectiveSlices++
			isArch, invIDs := classifyCorrectiveSliceArch(a.sliceMeta, parentGapIndex)
			if isArch {
				archCorrectiveSlices++
				for _, inv := range invIDs {
					invGapSet[fmt.Sprintf("%d:%s", a.sliceMeta.ParentCapability, inv)] = true
				}
			} else {
				excludedRoutineBugFixes++
			}
			continue
		}

		// Non-IsCorrective closed issues in window: check trusted standalone
		// planfi-arch-remediation envelope (max 1 per issue, edit-immune) vs.
		// routine bug/CI fixes.
		if !strings.EqualFold(strings.TrimSpace(a.issue.State), "closed") {
			continue
		}
		if a.issue.ClosedAt == nil || !inArchWindow(*a.issue.ClosedAt, win) {
			continue
		}

		if a.latestValidRemediation != nil {
			archRemediationIssues++
		} else if isRoutineBugOrCIFix(a.issue) {
			excludedRoutineBugFixes++
		}
	}

	totalArchItems := archCorrectiveSlices + archRemediationIssues
	var archShare *float64
	if totalCorrectiveSlices > 0 {
		archShare = float64Ptr(round4(float64(archCorrectiveSlices) / float64(totalCorrectiveSlices)))
	}
	var markerOnlyShare *float64
	if totalArchItems > 0 {
		markerOnlyShare = float64Ptr(round4(float64(archRemediationIssues) / float64(totalArchItems)))
	}

	return ArchCorrectiveWorkOutcome{
		EvidenceStatus:                EvidenceStatusComplete,
		MissingEvidence:               []string{},
		ArchCorrectiveSlicesCount:     intPtr(archCorrectiveSlices),
		ArchRemediationIssuesCount:    intPtr(archRemediationIssues),
		TotalArchCorrectiveItemsCount: intPtr(totalArchItems),
		TotalCorrectiveSlicesCount:    intPtr(totalCorrectiveSlices),
		ArchCorrectiveShare:           archShare,
		MarkerOnlyArchCorrectiveShare: markerOnlyShare,
		ADRInvariantGapCount:          intPtr(len(invGapSet)),
		ExcludedRoutineBugFixesCount:  intPtr(excludedRoutineBugFixes),
	}
}

// classifyCorrectiveSliceArch reuses completeness.go and completeness_arch.go
// attribution constants and helpers (ArchCheckCategory*, RemediationADRAmendment,
// effectiveGapCategory, strictInvIDRe) without re-declaring them.
func classifyCorrectiveSliceArch(sm *SliceMeta, parentGapIndex map[string]archParentGapEntry) (bool, []string) {
	var invIDs []string
	seenInv := make(map[string]bool)
	addInv := func(raw string) {
		norm := strings.ToUpper(strings.TrimSpace(raw))
		if strictInvIDRe.MatchString(norm) && !seenInv[norm] {
			seenInv[norm] = true
			invIDs = append(invIDs, norm)
		}
	}

	for _, inv := range sm.SatisfiesInvariants {
		addInv(inv)
	}
	addInv(sm.RemediationCriterion)

	if len(invIDs) > 0 {
		return true, invIDs
	}

	normCrit := strings.ToUpper(strings.TrimSpace(sm.RemediationCriterion))
	if normCrit != "" {
		key := fmt.Sprintf("%d:%s", sm.ParentCapability, normCrit)
		if entry, ok := parentGapIndex[key]; ok {
			if strings.EqualFold(strings.TrimSpace(entry.gap.RemediationAction), RemediationADRAmendment) {
				return true, invIDs
			}
			cat := effectiveGapCategory(entry.gap, entry.checkCats)
			if isArchAttributionCategory(cat) {
				if cat == ArchCheckCategoryADRInvariant {
					addInv(entry.gap.Criterion)
				}
				return true, invIDs
			}
			// Explicit parent gap with non-architectural category (e.g. "ac").
			return false, nil
		}
	}

	// Fallback to canonical buildCorrectiveSliceKey naming conventions from completeness_arch.go.
	lowerKey := strings.ToLower(strings.TrimSpace(sm.SliceKey))
	if strings.Contains(lowerKey, ":fix-inv-") || strings.Contains(lowerKey, ":fix-arch-") {
		return true, invIDs
	}
	return false, nil
}

func isArchAttributionCategory(cat string) bool {
	switch strings.ToLower(strings.TrimSpace(cat)) {
	case ArchCheckCategoryADRInvariant,
		ArchCheckCategoryCrossDomainComposition,
		ArchCheckCategoryExtensionUseCase,
		ArchCheckCategoryTrustBoundary,
		RemediationADRAmendment:
		return true
	default:
		return false
	}
}

func isRoutineBugOrCIFix(iss Issue) bool {
	for _, l := range iss.Labels {
		switch strings.ToLower(strings.TrimSpace(l)) {
		case "bug", "type:bug", "kind:bug", "bugfix", "hotfix",
			"incident", "ci", "ci-flake", "flake", "test-flake":
			return true
		}
	}
	lowerTitle := strings.ToLower(strings.TrimSpace(iss.Title))
	if strings.HasPrefix(lowerTitle, "fix:") || strings.HasPrefix(lowerTitle, "fix(") ||
		strings.Contains(lowerTitle, "ci flake") || strings.Contains(lowerTitle, "test flake") {
		return true
	}
	return false
}

func evaluateGateLatencyAndOverhead(
	analyses []archIssueAnalysis,
	win ArchMetricsWindow,
	issuesMissing []string,
	controllerExport *ControllerObservationExport,
	snap Snapshot,
) GateLatencyAndOverheadOutcome {
	controllerQueue := evaluateControllerQueueWait(controllerExport, snap, win)

	if len(issuesMissing) > 0 {
		return GateLatencyAndOverheadOutcome{
			EvidenceStatus:  EvidenceStatusIndeterminate,
			MissingEvidence: issuesMissing,
			ArchReviewDwellSeconds: GateLatencyQuantiles{
				EvidenceStatus:  EvidenceStatusIndeterminate,
				MissingEvidence: issuesMissing,
			},
			VerifyDwellSeconds: GateLatencyQuantiles{
				EvidenceStatus:  EvidenceStatusIndeterminate,
				MissingEvidence: issuesMissing,
			},
			ControllerQueueWaitSeconds: controllerQueue,
		}
	}

	archReviewDwell := computeLabelDwellQuantiles(analyses, LabelStageArchReview, "arch-review", win)
	verifyDwell := computeLabelDwellQuantiles(analyses, LabelStageVerify, "verify", win)

	// ADR-0000 Trigger #3 counter-metrics reusing ClassifyArchitectureGate and ResolveArchExemption.
	triggeredCount := 0
	exemptionCount := 0
	evaluatedDenom := 0
	lowRiskRoutineTriggers := 0

	for _, a := range analyses {
		// Child slices inherit parent approval unless explicitly carrying arch-review:required.
		if a.isSlice && !hasLabel(a.issue.Labels, LabelArchReviewRequired) && len(a.trustedReviews) == 0 && a.trustedExemption == nil {
			continue
		}

		isSpecEvaluated := a.hasSpecLock ||
			a.scopeAssessment != nil ||
			a.isCapability ||
			len(a.trustedReviews) > 0 ||
			a.trustedExemption != nil ||
			hasLabel(a.issue.Labels, LabelArchReviewRequired) ||
			hasLabel(a.issue.Labels, "stage:spec")
		if !isSpecEvaluated {
			continue
		}

		inWin := inArchWindow(a.lockTime, win) ||
			issueActiveInWindow(a.issue, win) ||
			a.hadStageArchReview
		if !inWin {
			continue
		}

		evaluatedDenom++

		cls := ClassifyArchitectureGate(a.issue, ArchGateContext{
			TrustedExemption: a.trustedExemption,
		})
		if a.trustedExemption != nil {
			exemptionCount++
		}

		triggered := cls.Required || a.hadStageArchReview || len(a.trustedReviews) > 0
		if triggered {
			triggeredCount++
			if isLowRiskRoutineTrigger(a) {
				lowRiskRoutineTriggers++
			}
		}
	}

	var triggerRate *float64
	if evaluatedDenom > 0 {
		triggerRate = float64Ptr(round4(float64(triggeredCount) / float64(evaluatedDenom)))
	}
	var lowRiskRate *float64
	if triggeredCount > 0 {
		lowRiskRate = float64Ptr(round4(float64(lowRiskRoutineTriggers) / float64(triggeredCount)))
	}

	return GateLatencyAndOverheadOutcome{
		EvidenceStatus:                 EvidenceStatusComplete,
		MissingEvidence:                []string{},
		ArchReviewDwellSeconds:         archReviewDwell,
		VerifyDwellSeconds:             verifyDwell,
		ControllerQueueWaitSeconds:     controllerQueue,
		ArchGateTriggeredCount:         intPtr(triggeredCount),
		ArchGateExemptionCount:         intPtr(exemptionCount),
		SpecEvaluatedIssuesDenominator: intPtr(evaluatedDenom),
		ArchGateTriggerRate:            triggerRate,
		LowRiskRoutineTriggerCount:     intPtr(lowRiskRoutineTriggers),
		LowRiskRoutineTriggerRate:      lowRiskRate,
	}
}

func isLowRiskRoutineTrigger(a archIssueAnalysis) bool {
	if !strings.EqualFold(issueRiskLabel(a.issue.Labels), "low") {
		return false
	}
	if a.isCapability || hasLabel(a.issue.Labels, LabelScopeMultiSlice) || hasLabel(a.issue.Labels, LabelArchReviewRequired) {
		return false
	}
	if sa := a.scopeAssessment; sa != nil {
		if strings.EqualFold(strings.TrimSpace(sa.Classification), ScopeMultiSliceCapability) ||
			sa.StorageMigration || sa.SecurityBoundary || sa.BreakingContract {
			return false
		}
	}
	return true
}

func computeLabelDwellQuantiles(analyses []archIssueAnalysis, targetLabel, stageKey string, win ArchMetricsWindow) GateLatencyQuantiles {
	var samples []float64
	inProgress := 0
	invalidIntervals := 0
	var missing []string

	for _, a := range analyses {
		events := orderedIssueEvents(a.issue.Events)
		var openStart *time.Time
		sawTargetEvent := false

		for _, ev := range events {
			if !isTrustedIssueEvent(ev) {
				continue
			}
			if !strings.EqualFold(strings.TrimSpace(ev.Label), targetLabel) {
				continue
			}
			sawTargetEvent = true
			evType := strings.ToLower(strings.TrimSpace(ev.Event))
			switch evType {
			case "labeled":
				if openStart == nil && !ev.CreatedAt.IsZero() {
					ts := ev.CreatedAt
					openStart = &ts
				}
			case "unlabeled":
				if openStart == nil || ev.CreatedAt.IsZero() {
					continue
				}
				if inArchWindow(ev.CreatedAt, win) || inArchWindow(*openStart, win) {
					if ev.CreatedAt.Before(*openStart) {
						invalidIntervals++
						missing = append(missing, stageKey+":clock_skew_interval")
					} else {
						samples = append(samples, ev.CreatedAt.Sub(*openStart).Seconds())
					}
				}
				openStart = nil
			}
		}

		if openStart != nil {
			if !openStart.After(win.End) && (isOpen(a.issue.State) || hasLabel(a.issue.Labels, targetLabel)) {
				inProgress++
			}
		} else if !sawTargetEvent && isOpen(a.issue.State) && hasLabel(a.issue.Labels, targetLabel) && inArchWindow(a.issue.CreatedAt, win) {
			inProgress++
		}
	}

	return buildCompleteLatencyQuantiles(samples, inProgress, invalidIntervals, missing)
}

func evaluateControllerQueueWait(exp *ControllerObservationExport, snap Snapshot, win ArchMetricsWindow) GateLatencyQuantiles {
	if exp == nil {
		return GateLatencyQuantiles{
			EvidenceStatus:  EvidenceStatusIndeterminate,
			MissingEvidence: []string{"controller_export:not_provided"},
		}
	}

	var missing []string
	if exp.Schema != "" && exp.Schema != ControllerObservationExportSchemaV1 {
		missing = append(missing, "controller_export:invalid_schema")
	}
	if !controllerExportMatchesRepo(exp, snap.Repository) {
		missing = append(missing, "controller_export:repository_mismatch")
	}
	if snap.ObservationCompleteness != nil && snap.ObservationCompleteness.ControllerExport != nil {
		if !collectionObservationComplete(snap.ObservationCompleteness.ControllerExport) {
			missing = append(missing, checkCollectionCompleteness(snap.ObservationCompleteness.ControllerExport, "controller_export")...)
		}
	}
	if exp.Complete == nil || !*exp.Complete {
		missing = append(missing, "controller_export:incomplete")
	}
	if exp.TimelineComplete == nil || !*exp.TimelineComplete {
		missing = append(missing, "controller_export:timeline_incomplete")
	}
	if len(exp.MissingSources) > 0 {
		missing = append(missing, exp.MissingSources...)
	}
	if exp.StageTimings == nil {
		missing = append(missing, "controller_export:stage_timings_missing")
	}
	if len(missing) > 0 {
		return GateLatencyQuantiles{
			EvidenceStatus:  EvidenceStatusIndeterminate,
			MissingEvidence: nonNilDedupSortedStrings(missing),
		}
	}

	var samples []float64
	inProgress := 0
	invalidIntervals := 0
	var intervalIssues []string

	for _, st := range exp.StageTimings {
		if st.Repository != "" && snap.Repository != "" && !strings.EqualFold(strings.TrimSpace(st.Repository), strings.TrimSpace(snap.Repository)) {
			continue
		}
		if st.QueuedAt == nil {
			if (st.DispatchedAt != nil && inArchWindow(*st.DispatchedAt, win)) ||
				(st.CompletedAt != nil && inArchWindow(*st.CompletedAt, win)) ||
				(st.DispatchedAt == nil && st.CompletedAt == nil) {
				invalidIntervals++
				intervalIssues = append(intervalIssues, "controller_queue_wait:missing_timestamp")
			}
			continue
		}
		if st.DispatchedAt == nil {
			if st.CompletedAt != nil {
				if inArchWindow(*st.QueuedAt, win) || inArchWindow(*st.CompletedAt, win) {
					invalidIntervals++
					intervalIssues = append(intervalIssues, "controller_queue_wait:missing_timestamp")
				}
			} else if !st.QueuedAt.After(win.End) {
				inProgress++
			}
			continue
		}
		if !inArchWindow(*st.DispatchedAt, win) && !inArchWindow(*st.QueuedAt, win) {
			continue
		}
		if st.DispatchedAt.Before(*st.QueuedAt) {
			invalidIntervals++
			intervalIssues = append(intervalIssues, "controller_queue_wait:clock_skew_interval")
			continue
		}
		samples = append(samples, st.DispatchedAt.Sub(*st.QueuedAt).Seconds())
	}

	return buildCompleteLatencyQuantiles(samples, inProgress, invalidIntervals, intervalIssues)
}

func buildCompleteLatencyQuantiles(samples []float64, inProgress, invalidIntervals int, missing []string) GateLatencyQuantiles {
	q := GateLatencyQuantiles{
		EvidenceStatus:          EvidenceStatusComplete,
		MissingEvidence:         nonNilDedupSortedStrings(missing),
		SampleCount:             intPtr(len(samples)),
		InProgressCount:         intPtr(inProgress),
		IgnoredInvalidIntervals: invalidIntervals,
	}
	if len(samples) == 0 {
		return q
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	q.MedianSeconds = float64Ptr(quantileR7(sorted, 0.50))
	q.P95Seconds = float64Ptr(quantileR7(sorted, 0.95))
	q.MaxSeconds = float64Ptr(round4(sorted[len(sorted)-1]))
	return q
}

// quantileR7 computes deterministic R-7 linear-interpolation quantiles on a
// non-empty sorted ascending slice, rounded to 4 decimal places via round4.
func quantileR7(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return round4(sorted[0])
	}
	idx := p * float64(n-1)
	lo := int(math.Floor(idx))
	hi := int(math.Ceil(idx))
	if lo < 0 {
		lo = 0
	}
	if hi >= n {
		hi = n - 1
	}
	frac := idx - float64(lo)
	return round4(sorted[lo] + frac*(sorted[hi]-sorted[lo]))
}

// orderedIssueEvents preserves causal event order: when positive GitHub event
// IDs are present, it orders stably by ascending ID; otherwise it preserves
// slice order so clock-skewed (end < start) intervals stay detectable.
func orderedIssueEvents(events []IssueEvent) []IssueEvent {
	out := append([]IssueEvent(nil), events...)
	allHaveID := len(out) > 0
	for _, ev := range out {
		if ev.ID <= 0 {
			allHaveID = false
			break
		}
	}
	if allHaveID {
		sort.SliceStable(out, func(i, j int) bool {
			return out[i].ID < out[j].ID
		})
	}
	return out
}

func isTrustedIssueEvent(ev IssueEvent) bool {
	assoc := strings.TrimSpace(ev.ActorAssociation)
	if assoc == "" {
		return true
	}
	return isExplicitlyTrustedAssociation(assoc)
}

func isPostSpecStageLabel(label string) bool {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case LabelStageArchReview, LabelStageDecompose, "stage:ready", "stage:review", LabelStageVerify:
		return true
	default:
		return false
	}
}

func hasPostSpecStageLabel(labels []string) bool {
	for _, l := range labels {
		if isPostSpecStageLabel(l) {
			return true
		}
	}
	return false
}

func observedReviewTimestamp(ob observedArchReview) time.Time {
	if !ob.createdAt.IsZero() {
		return ob.createdAt
	}
	if raw := strings.TrimSpace(ob.verdict.ReviewedAt); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			return t
		}
	}
	return time.Time{}
}

func isMergedPR(pr PullRequest) bool {
	return pr.Merged || strings.EqualFold(strings.TrimSpace(pr.State), "merged")
}

func inArchWindow(ts time.Time, win ArchMetricsWindow) bool {
	if ts.IsZero() {
		return false
	}
	u := ts.UTC()
	return !u.Before(win.Start) && !u.After(win.End)
}

func issueActiveInWindow(iss Issue, win ArchMetricsWindow) bool {
	if inArchWindow(iss.CreatedAt, win) || inArchWindow(iss.UpdatedAt, win) {
		return true
	}
	if iss.ClosedAt != nil && inArchWindow(*iss.ClosedAt, win) {
		return true
	}
	return false
}

func prTimestampInWindowOrZero(pr PullRequest, win ArchMetricsWindow) bool {
	if pr.ClosedAt != nil && !pr.ClosedAt.IsZero() {
		return inArchWindow(*pr.ClosedAt, win)
	}
	if pr.MergedAt != nil && !pr.MergedAt.IsZero() {
		return inArchWindow(*pr.MergedAt, win)
	}
	if !pr.CreatedAt.IsZero() {
		return inArchWindow(pr.CreatedAt, win)
	}
	return true
}

func nonNilDedupSortedStrings(in []string) []string {
	out := dedupeSortedStrings(in)
	if out == nil {
		return []string{}
	}
	return out
}

func unionDedupSortedStrings(a, b []string) []string {
	combined := make([]string, 0, len(a)+len(b))
	combined = append(combined, a...)
	combined = append(combined, b...)
	return nonNilDedupSortedStrings(combined)
}
