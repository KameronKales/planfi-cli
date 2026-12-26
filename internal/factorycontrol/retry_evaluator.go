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

var (
	targetKeyIssueNumRe       = regexp.MustCompile(`^issue-([1-9][0-9]*)$`)
	quarantineIncidentMarkRe  = regexp.MustCompile(`(?s)<!--\s*planfi-quarantine-incident\s*:\s*(\{.*?\})\s*-->`)
	genericIncidentMarkRe     = regexp.MustCompile(`(?s)<!--\s*planfi-incident\s*:\s*(\{.*?\})\s*-->`)
	explicitIssueHashRefRe    = regexp.MustCompile(`(?i)(?:([a-z0-9._-]+/[a-z0-9._-]+))?#([1-9][0-9]*)\b`)
	explicitIssueURLPathRefRe = regexp.MustCompile(`(?i)(?:([a-z0-9._-]+/[a-z0-9._-]+)/)?issues/([1-9][0-9]*)\b`)
)

type quarantineIncidentMarker struct {
	IncidentDedupeKey string `json:"incident_dedupe_key,omitempty"`
	Repository        string `json:"repository,omitempty"`
	TargetKey         string `json:"target_key,omitempty"`
	TargetIssue       int    `json:"target_issue,omitempty"`
	Issue             int    `json:"issue,omitempty"`
	Stage             string `json:"stage,omitempty"`
}

// EvaluateWorkItemRetries runs the pure, deterministic work-item-retry/v1 state
// machine over controller-observed work-item executions, ADR-0001 epochs,
// authorized actor permissions, single-use CAS recovery receipts, and snapshot
// issues. It never mutates its inputs, always sets DryRun=true and
// ReviewWaived=false, and produces identical output across duplicate job_id
// reconciliations, out-of-order replays, and JSON persistence round-trips.
func EvaluateWorkItemRetries(snap Snapshot, opts WorkItemRetryOptions) (WorkItemRetryReport, error) {
	policy := DefaultWorkItemRetryPolicy()
	if opts.Policy != nil {
		policy = *opts.Policy
	}
	if err := ValidateWorkItemRetryPolicy(policy); err != nil {
		return WorkItemRetryReport{}, err
	}

	export := opts.Export
	if export == nil {
		export = snap.ControllerExport
	}

	repo := strings.TrimSpace(snap.Repository)
	if repo == "" && export != nil {
		repo = strings.TrimSpace(export.Repository)
	}

	report := WorkItemRetryReport{
		Schema:        WorkItemRetrySchemaV1,
		DryRun:        true,
		Repository:    repo,
		PolicyVersion: policy.PolicyVersion,
		Policy:        policy,
		Decisions:     []WorkItemRetryDecision{},
		Blockers:      []WorkItemBlockerStatus{},
	}

	if opts.IncludeP0 {
		p0 := EvaluatePriorityP0GateWithPreemption(snap, export, nil)
		report.PriorityP0 = &p0
	}

	issuesIncomplete := snap.ObservationCompleteness != nil &&
		snap.ObservationCompleteness.Issues != nil &&
		snap.ObservationCompleteness.Issues.Complete != nil &&
		!*snap.ObservationCompleteness.Issues.Complete

	missingEvidence := collectRetryMissingEvidence(snap, export, issuesIncomplete)

	issueByNum := make(map[int]Issue, len(snap.Issues))
	hasActiveP0 := false
	for _, iss := range snap.Issues {
		if iss.Number > 0 {
			issueByNum[iss.Number] = iss
		}
		if isOpenIssueState(iss.State) && hasLabel(iss.Labels, "priority:p0") {
			hasActiveP0 = true
		}
	}

	// Group executions, epoch observations, and retry recovery receipts by
	// canonical WorkItemKey{Repository, TargetKey, Stage}.
	execsByKey := make(map[WorkItemKey][]ControllerWorkItemExecution)
	epochsByKey := make(map[WorkItemKey][]ControllerEpochObservation)
	receiptsByKey := make(map[WorkItemKey][]ControllerDecisionReceipt)
	keySet := make(map[WorkItemKey]bool)
	issueForKey := make(map[WorkItemKey]int)

	registerKey := func(k WorkItemKey, issueNum int) WorkItemKey {
		nk := NormalizeWorkItemKey(k)
		if !nk.Valid() {
			return nk
		}
		keySet[nk] = true
		if issueNum > 0 {
			issueForKey[nk] = issueNum
		} else if parsed := parseIssueNumFromTargetKey(nk.TargetKey); parsed > 0 {
			issueForKey[nk] = parsed
		}
		return nk
	}

	if export != nil {
		for _, exec := range export.WorkItemExecutions {
			execRepo := strings.TrimSpace(exec.Repository)
			if execRepo == "" {
				execRepo = repo
			}
			tKey := strings.TrimSpace(exec.TargetKey)
			if tKey == "" && exec.Issue > 0 {
				tKey = fmt.Sprintf("issue-%d", exec.Issue)
			}
			stage := strings.TrimSpace(exec.Stage)
			if stage == "" {
				if iss, ok := issueByNum[exec.Issue]; ok {
					stage = extractIssueStage(iss.Labels)
				}
			}
			if stage == "" {
				stage = "ready"
			}
			nk := registerKey(WorkItemKey{Repository: execRepo, TargetKey: tKey, Stage: stage}, exec.Issue)
			if !nk.Valid() {
				continue
			}
			execsByKey[nk] = append(execsByKey[nk], exec)
		}

		for _, ep := range export.Epochs {
			if ep.Issue <= 0 {
				continue
			}
			epRepo := strings.TrimSpace(ep.Repository)
			if epRepo == "" {
				epRepo = repo
			}
			stage := strings.TrimSpace(ep.Stage)
			if stage == "" {
				if iss, ok := issueByNum[ep.Issue]; ok {
					stage = extractIssueStage(iss.Labels)
				}
			}
			if stage == "" && (isWorkItemHoldKind(ep.HoldKind) || strings.TrimSpace(ep.BaselineWIPSHA) != "") {
				stage = "ready"
			}
			if stage == "" {
				continue
			}
			tKey := fmt.Sprintf("issue-%d", ep.Issue)
			nk := NormalizeWorkItemKey(WorkItemKey{Repository: epRepo, TargetKey: tKey, Stage: stage})
			if !nk.Valid() {
				continue
			}
			// Include epoch-only keys when they carry explicit stage, work-item hold,
			// baseline WIP SHA, or already have executions.
			if keySet[nk] || strings.TrimSpace(ep.Stage) != "" || isWorkItemHoldKind(ep.HoldKind) || strings.TrimSpace(ep.BaselineWIPSHA) != "" {
				registerKey(nk, ep.Issue)
				epochsByKey[nk] = append(epochsByKey[nk], ep)
			}
		}

		for _, rcpt := range export.DecisionReceipts {
			if !isWorkItemRetryReceiptKind(rcpt.Kind) || rcpt.Issue <= 0 {
				continue
			}
			rcptRepo := strings.TrimSpace(rcpt.Repository)
			if rcptRepo == "" {
				rcptRepo = repo
			}
			stage := strings.TrimSpace(rcpt.Stage)
			if stage == "" {
				if iss, ok := issueByNum[rcpt.Issue]; ok {
					stage = extractIssueStage(iss.Labels)
				}
			}
			if stage == "" {
				stage = "ready"
			}
			tKey := fmt.Sprintf("issue-%d", rcpt.Issue)
			nk := registerKey(WorkItemKey{Repository: rcptRepo, TargetKey: tKey, Stage: stage}, rcpt.Issue)
			if !nk.Valid() {
				continue
			}
			receiptsByKey[nk] = append(receiptsByKey[nk], rcpt)
		}
	}

	// Target key filtering and synthesis for missing/fresh targets.
	targetFilter := make(map[string]bool, len(opts.TargetKeys))
	for _, tk := range opts.TargetKeys {
		norm := strings.ToLower(strings.TrimSpace(tk))
		if norm != "" {
			targetFilter[norm] = true
		}
	}

	if len(targetFilter) > 0 {
		for tk := range targetFilter {
			found := false
			for k := range keySet {
				if k.TargetKey == tk {
					found = true
					break
				}
			}
			if !found {
				issNum := parseIssueNumFromTargetKey(tk)
				stage := "ready"
				if iss, ok := issueByNum[issNum]; ok {
					if s := extractIssueStage(iss.Labels); s != "" {
						stage = s
					}
				}
				if repo != "" {
					registerKey(WorkItemKey{Repository: repo, TargetKey: tk, Stage: stage}, issNum)
				}
			}
		}
	} else if len(keySet) == 0 && len(missingEvidence) > 0 && repo != "" {
		// When controller observations are absent/incomplete and no executions
		// were supplied, surface open factory-stage issues as indeterminate
		// rather than returning an empty report that hides active uncertainty.
		for _, iss := range snap.Issues {
			if iss.Number <= 0 || !isOpenIssueState(iss.State) {
				continue
			}
			stage := extractIssueStage(iss.Labels)
			if stage == "" {
				continue
			}
			issRepo := strings.TrimSpace(iss.Repository)
			if issRepo == "" {
				issRepo = repo
			}
			registerKey(WorkItemKey{
				Repository: issRepo,
				TargetKey:  fmt.Sprintf("issue-%d", iss.Number),
				Stage:      stage,
			}, iss.Number)
		}
	}

	keys := make([]WorkItemKey, 0, len(keySet))
	for k := range keySet {
		if len(targetFilter) > 0 && !targetFilter[k.TargetKey] {
			continue
		}
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Repository != keys[j].Repository {
			return keys[i].Repository < keys[j].Repository
		}
		if keys[i].TargetKey != keys[j].TargetKey {
			return keys[i].TargetKey < keys[j].TargetKey
		}
		return keys[i].Stage < keys[j].Stage
	})

	for _, key := range keys {
		issNum := issueForKey[key]
		var iss *Issue
		if issNum > 0 {
			if found, ok := issueByNum[issNum]; ok {
				cp := found
				iss = &cp
			}
		}
		dec := evaluateSingleWorkItem(
			key,
			issNum,
			iss,
			snap,
			export,
			policy,
			opts.Now,
			missingEvidence,
			issuesIncomplete,
			hasActiveP0,
			execsByKey[key],
			epochsByKey[key],
			receiptsByKey[key],
		)
		report.Decisions = append(report.Decisions, dec)
		report.Blockers = append(report.Blockers, dec.Blocker)
	}

	return report, nil
}

type retryTimelineEvent struct {
	isReceipt bool
	timestamp time.Time
	hasTime   bool
	exec      ControllerWorkItemExecution
	receipt   ControllerDecisionReceipt
}

func evaluateSingleWorkItem(
	key WorkItemKey,
	issueNum int,
	iss *Issue,
	snap Snapshot,
	export *ControllerObservationExport,
	policy WorkItemRetryPolicy,
	now *time.Time,
	missingEvidence []string,
	issuesIncomplete bool,
	hasActiveP0 bool,
	rawExecs []ControllerWorkItemExecution,
	rawEpochs []ControllerEpochObservation,
	rawReceipts []ControllerDecisionReceipt,
) WorkItemRetryDecision {
	dedupedExecs := deduplicateAndSortExecutions(rawExecs)

	var activeEpochObs *ControllerEpochObservation
	if len(rawEpochs) > 0 {
		ep := selectLatestEpochObservation(rawEpochs)
		activeEpochObs = &ep
	}

	dec := WorkItemRetryDecision{
		Key:                            key,
		Issue:                          issueNum,
		Epoch:                          0,
		EvidenceStatus:                 EvidenceStatusComplete,
		TotalExecutions:                len(dedupedExecs),
		MaxUnproductiveAttempts:        policy.MaxUnproductiveAttempts,
		MaxWIPCheckpointExtensions:     policy.MaxWIPCheckpointExtensions,
		MaxConsecutiveExemptAttempts:   policy.MaxConsecutiveExemptAttempts,
		MaxTotalExemptAttemptsPerEpoch: policy.MaxTotalExemptAttemptsPerEpoch,
		NextAction:                     WorkItemActionDispatchNormal,
		ReasonCode:                     "no_prior_failures",
		ReviewWaived:                   false,
		IncidentAction:                 IncidentActionNone,
	}

	// Capture PR link from latest execution or epoch observation if available.
	for i := len(dedupedExecs) - 1; i >= 0; i-- {
		if dedupedExecs[i].PR != nil && *dedupedExecs[i].PR > 0 {
			dec.PR = intPtr(*dedupedExecs[i].PR)
			break
		}
	}
	if dec.PR == nil && activeEpochObs != nil && activeEpochObs.PR != nil && *activeEpochObs.PR > 0 {
		dec.PR = intPtr(*activeEpochObs.PR)
	}

	if activeEpochObs != nil {
		dec.Epoch = activeEpochObs.Epoch
	}

	// Count and ignore untrusted override/resume comments on the target issue.
	appliedSourceIDs := make(map[int64]bool)
	if export != nil {
		for _, r := range rawReceipts {
			if r.SourceID > 0 {
				appliedSourceIDs[r.SourceID] = true
			}
		}
	}
	if iss != nil {
		dec.IgnoredUntrustedComments = countIgnoredUntrustedComments(key.Repository, *iss, export, appliedSourceIDs)
	}

	// Fail closed on missing, incomplete, or stale controller observations.
	if len(missingEvidence) > 0 {
		dec.EvidenceStatus = EvidenceStatusIndeterminate
		dec.MissingEvidence = append([]string(nil), missingEvidence...)
		dec.NextAction = WorkItemActionHoldIncomplete
		dec.ReasonCode = indeterminateReasonCode(missingEvidence)
		dec.Held = true
		dec.Quarantined = false
		dec.WorkItemEligible = false
		dec.IncidentEligible = false
		dec.UnrelatedWorkEligible = !hasActiveP0 && !issuesIncomplete
		dec.ReviewWaived = false
		if len(dedupedExecs) > 0 {
			last := dedupedExecs[len(dedupedExecs)-1]
			dec.LastJobID = strings.TrimSpace(last.JobID)
			dec.LastOutcome = strings.TrimSpace(last.Outcome)
			dec.LastExitCode = copyIntPtr(last.ExitCode)
			if last.WIPPushed && isFullCommitSHA(last.WIPSHA) {
				dec.LastWIPSHA = strings.ToLower(strings.TrimSpace(last.WIPSHA))
			}
		}
		dec.Blocker = WorkItemBlockerStatus{
			Key:             key,
			Issue:           issueNum,
			Status:          WorkItemBlockerStatusIndeterminate,
			BlockerState:    WorkItemBlockerStateNone,
			EvidenceStatus:  EvidenceStatusIndeterminate,
			MissingEvidence: append([]string(nil), missingEvidence...),
			LastJobID:       dec.LastJobID,
			Reason:          fmt.Sprintf("controller observation indeterminate: %s", strings.Join(missingEvidence, ", ")),
		}
		return dec
	}

	// Initialize per-epoch state.
	epoch := 0
	var epochWatermark *time.Time
	seenWIPSet := make(map[string]bool)
	var seenWIPSHAs []string
	var baselineHold bool
	var baselineHoldKind string

	if activeEpochObs != nil {
		epoch = activeEpochObs.Epoch
		if activeEpochObs.EpochStartedAt != nil && !activeEpochObs.EpochStartedAt.IsZero() {
			t := activeEpochObs.EpochStartedAt.UTC()
			epochWatermark = &t
		}
		if baseSHA := strings.ToLower(strings.TrimSpace(activeEpochObs.BaselineWIPSHA)); isFullCommitSHA(baseSHA) {
			seenWIPSet[baseSHA] = true
			seenWIPSHAs = append(seenWIPSHAs, baseSHA)
		}
		if activeEpochObs.ActiveHold {
			baselineHold = true
			baselineHoldKind = strings.ToLower(strings.TrimSpace(activeEpochObs.HoldKind))
		}
	}

	consecutiveUnproductive := 0
	wipExtensionsUsed := 0
	consecutiveExempt := 0
	totalExemptInEpoch := 0
	exemptBoundTriggered := false
	held := false
	quarantined := false
	immediateEscalated := false
	holdKind := ""
	holdReason := ""
	nextAction := WorkItemActionDispatchNormal
	reasonCode := "no_prior_failures"
	effectiveCooldown := 0
	var earliestRetryAt *time.Time
	lastJobID := ""
	lastOutcome := ""
	var lastExitCode *int
	lastWIPSHA := ""
	lastFailureClass := ""
	lastFailureSubcode := ""
	lastFailureFingerprint := ""
	lastProgressClass := ""
	lastSummaryExcerpt := ""
	lastDiagnosticArtifactID := ""
	injectedBrief := ""
	effMaxConsecExempt := policy.MaxConsecutiveExemptAttempts
	succeededInCurrentEpoch := false
	hadEventInCurrentEpoch := false
	var appliedReceiptIDs []string
	var warnings []string

	// Apply persisted hold state across restarts when no newer execution or
	// CAS recovery receipt supersedes it.
	if baselineHold {
		switch baselineHoldKind {
		case AuthorityHoldKindWorkItemQuarantine:
			held = true
			quarantined = true
			holdKind = AuthorityHoldKindWorkItemQuarantine
			holdReason = "persisted_quarantine_hold"
			nextAction = WorkItemActionQuarantineWorkItem
			reasonCode = "persisted_quarantine_hold"
		case AuthorityHoldKindWorkItemExemptHold:
			held = true
			quarantined = false
			exemptBoundTriggered = true
			holdKind = AuthorityHoldKindWorkItemExemptHold
			holdReason = HoldReasonExemptConsecutiveLimitReached
			nextAction = WorkItemActionHoldUntilSignal
			reasonCode = HoldReasonExemptConsecutiveLimitReached
		case AuthorityHoldKindFinancialAmbiguity, AuthorityHoldKindSecurityGate:
			held = true
			quarantined = false
			immediateEscalated = true
			holdKind = baselineHoldKind
			holdReason = immediateEscalateReason(baselineHoldKind)
			nextAction = WorkItemActionEscalateNeedsHuman
			reasonCode = holdReason
		}
	}

	sortedReceipts := deduplicateAndSortReceipts(rawReceipts)
	if activeEpochObs != nil && epoch > 0 && epochWatermark == nil {
		for i := len(sortedReceipts) - 1; i >= 0; i-- {
			if sortedReceipts[i].ToEpoch == epoch && sortedReceipts[i].AppliedAt != nil && !sortedReceipts[i].AppliedAt.IsZero() {
				t := sortedReceipts[i].AppliedAt.UTC()
				epochWatermark = &t
				break
			}
		}
	}

	// Build unified chronological timeline of deduplicated executions (at or
	// after the persisted epoch watermark) and candidate CAS receipts.
	events := make([]retryTimelineEvent, 0, len(dedupedExecs)+len(rawReceipts))
	for _, exec := range dedupedExecs {
		ts, hasTS := executionTimestamp(exec)
		if epochWatermark != nil && hasTS {
			if epoch > 0 && !ts.After(*epochWatermark) {
				// Belongs to an already-superseded epoch prior to EpochStartedAt.
				continue
			}
			if epoch == 0 && ts.Before(*epochWatermark) {
				continue
			}
		}
		events = append(events, retryTimelineEvent{
			isReceipt: false,
			timestamp: ts,
			hasTime:   hasTS,
			exec:      exec,
		})
	}

	var untimedReceipts []ControllerDecisionReceipt
	for _, rcpt := range sortedReceipts {
		if rcpt.AppliedAt != nil && !rcpt.AppliedAt.IsZero() {
			events = append(events, retryTimelineEvent{
				isReceipt: true,
				timestamp: rcpt.AppliedAt.UTC(),
				hasTime:   true,
				receipt:   rcpt,
			})
		} else {
			untimedReceipts = append(untimedReceipts, rcpt)
		}
	}

	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if a.hasTime != b.hasTime {
			return a.hasTime
		}
		if a.hasTime && !a.timestamp.Equal(b.timestamp) {
			return a.timestamp.Before(b.timestamp)
		}
		// At identical timestamps, process executions before receipts so a
		// receipt at the same instant can recover from the completed failure.
		if a.isReceipt != b.isReceipt {
			return !a.isReceipt
		}
		if a.isReceipt {
			if a.receipt.FromEpoch != b.receipt.FromEpoch {
				return a.receipt.FromEpoch < b.receipt.FromEpoch
			}
			return strings.TrimSpace(a.receipt.ReceiptID) < strings.TrimSpace(b.receipt.ReceiptID)
		}
		return compareExecutions(a.exec, b.exec)
	})

	// Append untimed receipts at the end (in FromEpoch, ReceiptID order).
	for _, rcpt := range untimedReceipts {
		events = append(events, retryTimelineEvent{
			isReceipt: true,
			hasTime:   false,
			receipt:   rcpt,
		})
	}

	seenAppliedReceiptIDs := make(map[string]bool)

	resetEpochState := func(newEpoch int, receiptID string) {
		epoch = newEpoch
		consecutiveUnproductive = 0
		wipExtensionsUsed = 0
		seenWIPSet = make(map[string]bool)
		seenWIPSHAs = nil
		consecutiveExempt = 0
		totalExemptInEpoch = 0
		exemptBoundTriggered = false
		held = false
		quarantined = false
		immediateEscalated = false
		holdKind = ""
		holdReason = ""
		nextAction = WorkItemActionDispatchNormal
		reasonCode = "cas_recovery_epoch_advanced"
		effectiveCooldown = 0
		earliestRetryAt = nil
		injectedBrief = ""
		effMaxConsecExempt = policy.MaxConsecutiveExemptAttempts
		succeededInCurrentEpoch = false
		hadEventInCurrentEpoch = false
		appliedReceiptIDs = append(appliedReceiptIDs, receiptID)
	}

	tryApplyReceipt := func(rcpt ControllerDecisionReceipt) {
		rid := strings.TrimSpace(rcpt.ReceiptID)
		if rid == "" {
			warnings = appendUniqueString(warnings, "ignored receipt with empty receipt_id")
			return
		}
		if seenAppliedReceiptIDs[rid] {
			return
		}
		if rcpt.FromEpoch < 0 || rcpt.ToEpoch != rcpt.FromEpoch+1 {
			warnings = appendUniqueString(warnings, fmt.Sprintf("ignored receipt %s with invalid epoch transition %d->%d", rid, rcpt.FromEpoch, rcpt.ToEpoch))
			return
		}
		// Compare-and-set on exact current epoch: already-applied or stale
		// receipts produce zero additional transition.
		if rcpt.FromEpoch != epoch {
			return
		}
		// Enforce receipt-kind and actor authorization boundaries.
		if reason := validateRecoveryReceipt(rcpt, key.Repository, export, held, quarantined, holdKind, immediateEscalated); reason != "" {
			warnings = appendUniqueString(warnings, fmt.Sprintf("ignored receipt %s: %s", rid, reason))
			return
		}
		seenAppliedReceiptIDs[rid] = true
		resetEpochState(rcpt.ToEpoch, rid)
	}

	for _, ev := range events {
		if ev.isReceipt {
			tryApplyReceipt(ev.receipt)
			continue
		}

		exec := ev.exec
		hadEventInCurrentEpoch = true
		lastJobID = strings.TrimSpace(exec.JobID)
		lastOutcome = strings.TrimSpace(exec.Outcome)
		lastExitCode = copyIntPtr(exec.ExitCode)
		lastDiagnosticArtifactID = strings.TrimSpace(exec.DiagnosticArtifactID)
		lastSummaryExcerpt = sanitizeWorkItemSummary(exec.SummaryExcerpt)
		if exec.WIPPushed && isFullCommitSHA(exec.WIPSHA) {
			lastWIPSHA = strings.ToLower(strings.TrimSpace(exec.WIPSHA))
		}

		// 1. Durable success resets ALL four per-epoch counters and clears holds.
		if isDurableSuccessExecution(exec) {
			consecutiveUnproductive = 0
			wipExtensionsUsed = 0
			seenWIPSet = make(map[string]bool)
			seenWIPSHAs = nil
			consecutiveExempt = 0
			totalExemptInEpoch = 0
			exemptBoundTriggered = false
			held = false
			quarantined = false
			immediateEscalated = false
			holdKind = ""
			holdReason = ""
			lastFailureClass = FailureClassNone
			lastFailureSubcode = FailureSubcodeNone
			lastFailureFingerprint = ""
			lastProgressClass = ProgressClassificationSuccess
			nextAction = WorkItemActionDispatchNormal
			reasonCode = "durable_success"
			effectiveCooldown = 0
			earliestRetryAt = nil
			injectedBrief = ""
			effMaxConsecExempt = policy.MaxConsecutiveExemptAttempts
			succeededInCurrentEpoch = true
			continue
		}

		succeededInCurrentEpoch = false

		// Classify failure into canonical ADR-0001 failure_class + orthogonal failure_subcode.
		fClass, fSubcode := classifyWorkItemExecutionFailure(exec)
		rule, err := ResolveFailureRule(policy, fClass, fSubcode)
		if err != nil {
			// Fallback defensively to canonical implementation_defect if a custom
			// input carried an unrecognized class/subcode.
			fClass = FailureClassImplementationDefect
			fSubcode = FailureSubcodeHardExitMissingSummary
			rule, _ = ResolveFailureRule(policy, fClass, fSubcode)
		}

		fp := strings.ToLower(strings.TrimSpace(exec.FailureFingerprint))
		if fp == "" {
			rootErr := exec.SummaryExcerpt
			if strings.TrimSpace(rootErr) == "" {
				rootErr = exec.TerminationReason
			}
			if strings.TrimSpace(rootErr) == "" {
				rootErr = rule.FailureSubcode
			}
			fp = ComputeWorkItemFailureFingerprint(key.Stage, rule.FailureClass, rule.FailureSubcode, exec.ExitCode, exec.TerminationReason, rootErr)
		}

		lastFailureClass = rule.FailureClass
		lastFailureSubcode = rule.FailureSubcode
		lastFailureFingerprint = fp

		// 2. Immediate escalation rules (e.g., product_or_financial_ambiguity,
		//    security_or_irreversible_gate) escalate on attempt 1 without looping.
		if rule.ImmediateEscalate {
			if rule.ConsumesBudget {
				consecutiveExempt = 0
				consecutiveUnproductive++
			}
			immediateEscalated = true
			held = true
			quarantined = false
			holdKind = rule.FailureClass
			holdReason = immediateEscalateReason(rule.FailureClass)
			nextAction = WorkItemActionEscalateNeedsHuman
			reasonCode = holdReason
			lastProgressClass = ProgressClassificationUnproductiveNoWIP
			effectiveCooldown = 0
			earliestRetryAt = nil
			injectedBrief = buildInjectedFailureBrief(lastJobID, rule.FailureClass, rule.FailureSubcode, fp, lastWIPSHA, lastSummaryExcerpt)
			continue
		}

		// 3. Budget-exempt failure (consumes_budget == false).
		if !rule.ConsumesBudget {
			consecutiveExempt++
			totalExemptInEpoch++
			lastProgressClass = ProgressClassificationExemptAttempt
			effMaxConsecExempt = rule.MaxConsecutiveExemptAttempts

			// Once already quarantined or immediate-escalated in this epoch,
			// an exempt failure never downgrades or clears the active hold.
			if quarantined || immediateEscalated {
				continue
			}

			consecHit := consecutiveExempt >= rule.MaxConsecutiveExemptAttempts
			epochHit := totalExemptInEpoch >= policy.MaxTotalExemptAttemptsPerEpoch
			if consecHit || epochHit {
				exemptBoundTriggered = true
				if consecHit {
					holdReason = HoldReasonExemptConsecutiveLimitReached
				} else {
					holdReason = HoldReasonExemptEpochLimitReached
				}
				effectiveCooldown = 0
				earliestRetryAt = nil
				switch rule.ExemptBoundAction {
				case ExemptBoundActionQuarantineWorkItem:
					nextAction = WorkItemActionQuarantineWorkItem
					reasonCode = holdReason
					held = true
					quarantined = true
					holdKind = AuthorityHoldKindWorkItemQuarantine
				case ExemptBoundActionEscalateNeedsHuman:
					nextAction = WorkItemActionEscalateNeedsHuman
					reasonCode = holdReason
					held = true
					quarantined = false
					holdKind = AuthorityHoldKindWorkItemExemptHold
				default:
					nextAction = WorkItemActionHoldUntilSignal
					reasonCode = holdReason
					held = true
					quarantined = false
					holdKind = AuthorityHoldKindWorkItemExemptHold
				}
				continue
			}

			// Below exempt bounds: compute overflow-safe capped exponential backoff.
			cd := computeExemptBackoffSeconds(
				rule.CooldownSeconds,
				policy.ExemptCooldownBackoffMultiplier,
				consecutiveExempt,
				policy.MaxExemptCooldownSeconds,
			)
			effectiveCooldown = cd
			earliestRetryAt = computeEarliestRetryAt(exec, cd)
			nextAction = WorkItemActionRetryExemptCooldown
			reasonCode = "budget_exempt_cooldown"
			// Preserve any prior injectedBrief from earlier consuming attempts.
			continue
		}

		// 4. Budget-consuming failure (consumes_budget == true):
		//    - Resets consecutive_exempt_attempts to 0
		//    - Leaves total_exempt_attempts_in_epoch unchanged
		consecutiveExempt = 0

		hasValidWIP := exec.WIPPushed && isFullCommitSHA(exec.WIPSHA)
		normWIP := strings.ToLower(strings.TrimSpace(exec.WIPSHA))

		switch {
		case hasValidWIP && !seenWIPSet[normWIP] && wipExtensionsUsed < policy.MaxWIPCheckpointExtensions:
			// Case A: Verified new unseen WIP SHA with extension budget remaining.
			seenWIPSet[normWIP] = true
			seenWIPSHAs = append(seenWIPSHAs, normWIP)
			wipExtensionsUsed++
			consecutiveUnproductive = 0
			lastProgressClass = ProgressClassificationWIPCheckpointExtension
		case hasValidWIP && seenWIPSet[normWIP]:
			// Case B: Alternating or repeated already-seen WIP SHA (e.g., A -> B -> A).
			consecutiveUnproductive++
			lastProgressClass = ProgressClassificationUnproductiveRepeatedWIPSHA
		case hasValidWIP && !seenWIPSet[normWIP] && wipExtensionsUsed >= policy.MaxWIPCheckpointExtensions:
			// Case C: New unseen WIP SHA after extension budget exhausted.
			seenWIPSet[normWIP] = true
			seenWIPSHAs = append(seenWIPSHAs, normWIP)
			consecutiveUnproductive++
			lastProgressClass = ProgressClassificationWIPCheckpointExtensionsSpent
		default:
			// Case D: Missing, invalid, or unpushed WIP (includes reconciled hard exits).
			consecutiveUnproductive++
			lastProgressClass = ProgressClassificationUnproductiveNoWIP
		}

		injectedBrief = buildInjectedFailureBrief(lastJobID, rule.FailureClass, rule.FailureSubcode, fp, lastWIPSHA, lastSummaryExcerpt)

		// Already quarantined or immediate-escalated in this epoch stays held.
		if quarantined || immediateEscalated {
			continue
		}
		// An active exempt hold cannot be cleared by a consuming failure;
		// only reaching quarantine threshold upgrades it to quarantine.
		if held {
			if consecutiveUnproductive >= policy.MaxUnproductiveAttempts {
				nextAction = WorkItemActionQuarantineWorkItem
				reasonCode = "unproductive_budget_exhausted"
				quarantined = true
				holdKind = AuthorityHoldKindWorkItemQuarantine
				holdReason = "unproductive_budget_exhausted"
				effectiveCooldown = 0
				earliestRetryAt = nil
			}
			continue
		}

		// 3-step consuming escalation.
		switch {
		case consecutiveUnproductive >= policy.MaxUnproductiveAttempts:
			nextAction = WorkItemActionQuarantineWorkItem
			reasonCode = "unproductive_budget_exhausted"
			held = true
			quarantined = true
			holdKind = AuthorityHoldKindWorkItemQuarantine
			holdReason = "unproductive_budget_exhausted"
			effectiveCooldown = 0
			earliestRetryAt = nil
		case consecutiveUnproductive >= policy.DiagnoseAfterAttempt:
			nextAction = WorkItemActionDiagnoseAndAdapt
			reasonCode = "unproductive_diagnose_and_adapt"
			effectiveCooldown = resolveConsumingCooldown(policy, rule, true)
			earliestRetryAt = computeEarliestRetryAt(exec, effectiveCooldown)
		case consecutiveUnproductive > 0:
			nextAction = WorkItemActionRetryWithContext
			reasonCode = "unproductive_retry_with_context"
			effectiveCooldown = resolveConsumingCooldown(policy, rule, false)
			earliestRetryAt = computeEarliestRetryAt(exec, effectiveCooldown)
		default:
			// Case A WIP extension reset consecutiveUnproductive to 0.
			nextAction = WorkItemActionDispatchNormal
			reasonCode = "wip_checkpoint_extension_granted"
			effectiveCooldown = 0
			earliestRetryAt = nil
		}
	}

	// Populate evaluated decision fields.
	dec.Epoch = epoch
	dec.ConsecutiveUnproductive = consecutiveUnproductive
	dec.WIPExtensionsUsed = wipExtensionsUsed
	if len(seenWIPSHAs) > 0 {
		dec.SeenWIPSHAs = append([]string(nil), seenWIPSHAs...)
	}
	dec.ConsecutiveExemptAttempts = consecutiveExempt
	dec.MaxConsecutiveExemptAttempts = effMaxConsecExempt
	dec.TotalExemptAttemptsInEpoch = totalExemptInEpoch
	dec.ExemptBoundTriggered = exemptBoundTriggered
	dec.LastJobID = lastJobID
	dec.LastOutcome = lastOutcome
	dec.LastExitCode = lastExitCode
	dec.LastWIPSHA = lastWIPSHA
	dec.FailureClass = lastFailureClass
	dec.FailureSubcode = lastFailureSubcode
	dec.FailureFingerprint = lastFailureFingerprint
	dec.ProgressClassification = lastProgressClass
	dec.LastSummaryExcerpt = lastSummaryExcerpt
	dec.DiagnosticArtifactID = lastDiagnosticArtifactID
	dec.NextAction = nextAction
	dec.ReasonCode = reasonCode
	dec.Held = held
	dec.Quarantined = quarantined
	dec.HoldKind = holdKind
	dec.HoldReason = holdReason
	dec.EffectiveCooldownSeconds = effectiveCooldown
	dec.EarliestRetryAt = earliestRetryAt
	dec.ReviewWaived = false
	if len(appliedReceiptIDs) > 0 {
		dec.AppliedReceiptIDs = appliedReceiptIDs
	}
	if len(warnings) > 0 {
		dec.Warnings = warnings
	}
	if nextAction == WorkItemActionRetryWithContext ||
		nextAction == WorkItemActionDiagnoseAndAdapt ||
		nextAction == WorkItemActionRetryExemptCooldown ||
		nextAction == WorkItemActionQuarantineWorkItem ||
		nextAction == WorkItemActionEscalateNeedsHuman {
		dec.InjectedFailureBrief = injectedBrief
	}

	// Quarantine incident deduplication (automated marker + open manual incidents)
	// and strictly non-P0 priority enforcement.
	var existingIncident *int
	if quarantined {
		dedupeKey := BuildQuarantineIncidentDedupeKey(key, epoch, lastFailureFingerprint)
		dec.IncidentDedupeKey = dedupeKey
		dec.IncidentPriority = policy.QuarantineIncidentPriority
		if strings.EqualFold(strings.TrimSpace(dec.IncidentPriority), "priority:p0") {
			dec.IncidentPriority = DefaultQuarantineIncidentPriority
		}
		if matched := findOpenMatchingIncident(snap.Issues, key, issueNum, dedupeKey); matched > 0 {
			existingIncident = intPtr(matched)
			dec.ExistingIncidentIssue = existingIncident
			dec.OpenIncident = false
			dec.IncidentAction = IncidentActionReuseExistingIncident
		} else {
			dec.OpenIncident = true
			dec.IncidentAction = IncidentActionOpenIncident
		}
	} else {
		dec.OpenIncident = false
		dec.IncidentAction = IncidentActionNone
	}

	// Post-quarantine / post-hold eligibility computation.
	issueClosed := iss != nil && !isOpenIssueState(iss.State)
	targetIsP0 := iss != nil && hasLabel(iss.Labels, "priority:p0")
	dec.UnrelatedWorkEligible = !hasActiveP0 && !issuesIncomplete

	switch {
	case issueClosed:
		dec.WorkItemEligible = false
		dec.IncidentEligible = false
	case quarantined:
		dec.WorkItemEligible = false
		dec.IncidentEligible = (!hasActiveP0 || targetIsP0) && !issuesIncomplete
	case held:
		dec.WorkItemEligible = false
		dec.IncidentEligible = (!hasActiveP0 || targetIsP0) && !issuesIncomplete
	default:
		if hasActiveP0 && !targetIsP0 {
			dec.WorkItemEligible = false
		} else if now != nil && earliestRetryAt != nil && now.UTC().Before(earliestRetryAt.UTC()) {
			dec.WorkItemEligible = false
		} else {
			dec.WorkItemEligible = true
		}
		dec.IncidentEligible = false
	}

	// Compute accurate WorkItemBlockerStatus.
	// Invariant: an open actively looping, exempt-held, escalated, or quarantined
	// work item NEVER reports status="resolved".
	dec.Blocker = computeWorkItemBlockerStatus(
		key,
		issueNum,
		issueClosed,
		succeededInCurrentEpoch,
		hadEventInCurrentEpoch,
		quarantined,
		held,
		holdKind,
		nextAction,
		lastFailureClass,
		lastFailureSubcode,
		lastFailureFingerprint,
		lastJobID,
		consecutiveUnproductive,
		consecutiveExempt,
		existingIncident,
		reasonCode,
	)

	return dec
}

func computeWorkItemBlockerStatus(
	key WorkItemKey,
	issueNum int,
	issueClosed bool,
	succeededInCurrentEpoch bool,
	hadEventInCurrentEpoch bool,
	quarantined bool,
	held bool,
	holdKind string,
	nextAction string,
	failureClass string,
	failureSubcode string,
	failureFingerprint string,
	lastJobID string,
	consecutiveUnproductive int,
	consecutiveExempt int,
	existingIncident *int,
	reasonCode string,
) WorkItemBlockerStatus {
	b := WorkItemBlockerStatus{
		Key:                       key,
		Issue:                     issueNum,
		EvidenceStatus:            EvidenceStatusComplete,
		HoldKind:                  holdKind,
		FailureClass:              failureClass,
		FailureSubcode:            failureSubcode,
		FailureFingerprint:        failureFingerprint,
		LastJobID:                 lastJobID,
		ConsecutiveUnproductive:   consecutiveUnproductive,
		ConsecutiveExemptAttempts: consecutiveExempt,
		ExistingIncidentIssue:     existingIncident,
	}

	switch {
	case issueClosed:
		b.Status = WorkItemBlockerStatusResolved
		b.BlockerState = WorkItemBlockerStateNone
		b.Reason = "issue closed"
	case succeededInCurrentEpoch && hadEventInCurrentEpoch:
		b.Status = WorkItemBlockerStatusResolved
		b.BlockerState = WorkItemBlockerStateNone
		b.Reason = "later execution succeeded"
	case quarantined:
		b.Status = WorkItemBlockerStatusActive
		b.BlockerState = WorkItemBlockerStateQuarantined
		b.Reason = fmt.Sprintf("work item quarantined (%s)", reasonCode)
	case held && nextAction == WorkItemActionHoldUntilSignal:
		b.Status = WorkItemBlockerStatusActive
		b.BlockerState = WorkItemBlockerStateHeldExemptExhausted
		b.Reason = fmt.Sprintf("work item held pending recovery signal (%s)", reasonCode)
	case nextAction == WorkItemActionEscalateNeedsHuman:
		b.Status = WorkItemBlockerStatusActive
		b.BlockerState = WorkItemBlockerStateEscalatedNeedsHuman
		b.Reason = fmt.Sprintf("work item escalated to needs-human (%s)", reasonCode)
	case consecutiveUnproductive >= 1 || consecutiveExempt >= 1:
		b.Status = WorkItemBlockerStatusActive
		b.BlockerState = WorkItemBlockerStateFailingRetrying
		b.Reason = fmt.Sprintf("work item actively failing and retrying (%s)", reasonCode)
	default:
		b.Status = WorkItemBlockerStatusResolved
		b.BlockerState = WorkItemBlockerStateNone
		b.Reason = "no active failure or hold"
	}
	return b
}

func collectRetryMissingEvidence(snap Snapshot, export *ControllerObservationExport, issuesIncomplete bool) []string {
	var missing []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		missing = appendUniqueString(missing, s)
	}
	if issuesIncomplete {
		add("issues_snapshot_incomplete")
	}
	if snap.ObservationCompleteness != nil {
		for _, s := range snap.ObservationCompleteness.MissingSources {
			add(s)
		}
		if snap.ObservationCompleteness.ControllerExport != nil &&
			snap.ObservationCompleteness.ControllerExport.Complete != nil &&
			!*snap.ObservationCompleteness.ControllerExport.Complete {
			add("controller_observation_export")
		}
	}
	if export == nil {
		add("controller_observation_export")
		add("work_item_executions")
	} else {
		if strings.TrimSpace(export.Schema) != "" && strings.TrimSpace(export.Schema) != ControllerObservationExportSchemaV1 {
			add("controller_export_schema_invalid")
		}
		if strings.TrimSpace(export.Repository) != "" && strings.TrimSpace(snap.Repository) != "" &&
			!strings.EqualFold(strings.TrimSpace(export.Repository), strings.TrimSpace(snap.Repository)) {
			add("controller_export_repository_mismatch")
		}
		if export.Complete != nil && !*export.Complete {
			add("controller_export_incomplete")
		}
		if export.ReceiptHistoryComplete != nil && !*export.ReceiptHistoryComplete {
			add("controller_receipt_history_incomplete")
		}
		if export.TimelineComplete != nil && !*export.TimelineComplete {
			add("controller_timeline_incomplete")
		}
		if snap.ObservedAt != nil && export.ObservedAt != nil {
			diff := snap.ObservedAt.Sub(*export.ObservedAt)
			if diff < 0 {
				diff = -diff
			}
			if diff > maxControllerSnapshotSkew {
				add("controller_export_stale")
			}
		} else if snap.ObservedAt != nil && export.ObservedAt == nil {
			add("controller_export_observed_at_missing")
		}
		for _, s := range export.MissingSources {
			add(s)
		}
	}
	sort.Strings(missing)
	return missing
}

func indeterminateReasonCode(missing []string) string {
	for _, m := range missing {
		if m == "controller_export_stale" {
			return "stale_controller_observation"
		}
	}
	return "incomplete_controller_observation"
}

func parseIssueNumFromTargetKey(targetKey string) int {
	m := targetKeyIssueNumRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(targetKey)))
	if len(m) != 2 {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func isWorkItemHoldKind(holdKind string) bool {
	switch strings.ToLower(strings.TrimSpace(holdKind)) {
	case AuthorityHoldKindWorkItemQuarantine, AuthorityHoldKindWorkItemExemptHold:
		return true
	default:
		return false
	}
}

func isWorkItemRetryReceiptKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case DecisionReceiptKindQuarantineOverride,
		DecisionReceiptKindVerifiedRemediationRecovery,
		DecisionReceiptKindExemptSignalRecovery:
		return true
	default:
		return false
	}
}

func executionTimestamp(e ControllerWorkItemExecution) (time.Time, bool) {
	if e.CompletedAt != nil && !e.CompletedAt.IsZero() {
		return e.CompletedAt.UTC(), true
	}
	if e.StartedAt != nil && !e.StartedAt.IsZero() {
		return e.StartedAt.UTC(), true
	}
	return time.Time{}, false
}

// deduplicateAndSortExecutions deduplicates duplicate job_id reconciliations
// deterministically (independent of arrival order) and sorts chronologically.
func deduplicateAndSortExecutions(in []ControllerWorkItemExecution) []ControllerWorkItemExecution {
	if len(in) == 0 {
		return nil
	}
	byJobID := make(map[string][]ControllerWorkItemExecution, len(in))
	var unkeyed []ControllerWorkItemExecution
	for _, e := range in {
		jid := strings.ToLower(strings.TrimSpace(e.JobID))
		if jid == "" {
			unkeyed = append(unkeyed, e)
			continue
		}
		byJobID[jid] = append(byJobID[jid], e)
	}

	out := make([]ControllerWorkItemExecution, 0, len(byJobID)+len(unkeyed))
	for _, group := range byJobID {
		sort.Slice(group, func(i, j int) bool {
			return preferDuplicateExecution(group[i], group[j])
		})
		out = append(out, group[0])
	}
	out = append(out, unkeyed...)

	sort.Slice(out, func(i, j int) bool {
		return compareExecutions(out[i], out[j])
	})
	return out
}

// preferDuplicateExecution defines a deterministic total order among duplicate
// records for the same job_id so the richest record always wins regardless of
// arrival order.
func preferDuplicateExecution(a, b ControllerWorkItemExecution) bool {
	score := func(e ControllerWorkItemExecution) int {
		s := 0
		src := strings.ToLower(strings.TrimSpace(e.Source))
		if src != "" && src != "k8s-reconcile" {
			s += 16
		}
		if strings.TrimSpace(e.SummaryExcerpt) != "" {
			s += 8
		}
		if e.WIPPushed && isFullCommitSHA(e.WIPSHA) {
			s += 4
		}
		if strings.TrimSpace(e.DiagnosticArtifactID) != "" {
			s += 2
		}
		if strings.TrimSpace(e.FailureClass) != "" || strings.TrimSpace(e.FailureSubcode) != "" {
			s += 1
		}
		return s
	}
	sa, sb := score(a), score(b)
	if sa != sb {
		return sa > sb
	}
	ta, hasA := executionTimestamp(a)
	tb, hasB := executionTimestamp(b)
	if hasA != hasB {
		return hasA
	}
	if hasA && !ta.Equal(tb) {
		return ta.After(tb)
	}
	if (a.ExitCode != nil) != (b.ExitCode != nil) {
		return a.ExitCode != nil
	}
	if a.ExitCode != nil && b.ExitCode != nil && *a.ExitCode != *b.ExitCode {
		return *a.ExitCode < *b.ExitCode
	}
	if a.Outcome != b.Outcome {
		return a.Outcome < b.Outcome
	}
	if a.TerminationReason != b.TerminationReason {
		return a.TerminationReason < b.TerminationReason
	}
	return a.SummaryExcerpt < b.SummaryExcerpt
}

func compareExecutions(a, b ControllerWorkItemExecution) bool {
	ta, hasA := executionTimestamp(a)
	tb, hasB := executionTimestamp(b)
	if hasA != hasB {
		return hasA
	}
	if hasA && !ta.Equal(tb) {
		return ta.Before(tb)
	}
	if a.StartedAt != nil && b.StartedAt != nil && !a.StartedAt.Equal(*b.StartedAt) {
		return a.StartedAt.Before(*b.StartedAt)
	}
	ja := strings.ToLower(strings.TrimSpace(a.JobID))
	jb := strings.ToLower(strings.TrimSpace(b.JobID))
	if ja != jb {
		return ja < jb
	}
	return a.Outcome < b.Outcome
}

func selectLatestEpochObservation(eps []ControllerEpochObservation) ControllerEpochObservation {
	list := append([]ControllerEpochObservation(nil), eps...)
	sort.Slice(list, func(i, j int) bool {
		if list[i].Epoch != list[j].Epoch {
			return list[i].Epoch > list[j].Epoch
		}
		ti, hasI := timePtrUTC(list[i].EpochStartedAt)
		tj, hasJ := timePtrUTC(list[j].EpochStartedAt)
		if hasI != hasJ {
			return hasI
		}
		if hasI && !ti.Equal(tj) {
			return ti.After(tj)
		}
		if list[i].ActiveHold != list[j].ActiveHold {
			return list[i].ActiveHold
		}
		return list[i].HoldKind < list[j].HoldKind
	})
	return list[0]
}

func deduplicateAndSortReceipts(in []ControllerDecisionReceipt) []ControllerDecisionReceipt {
	if len(in) == 0 {
		return nil
	}
	byID := make(map[string][]ControllerDecisionReceipt, len(in))
	var out []ControllerDecisionReceipt
	for _, r := range in {
		rid := strings.TrimSpace(r.ReceiptID)
		if rid == "" {
			out = append(out, r)
			continue
		}
		byID[rid] = append(byID[rid], r)
	}
	for _, group := range byID {
		sort.Slice(group, func(i, j int) bool {
			if group[i].FromEpoch != group[j].FromEpoch {
				return group[i].FromEpoch < group[j].FromEpoch
			}
			ti, hasI := timePtrUTC(group[i].AppliedAt)
			tj, hasJ := timePtrUTC(group[j].AppliedAt)
			if hasI != hasJ {
				return hasI
			}
			if hasI && !ti.Equal(tj) {
				return ti.Before(tj)
			}
			return group[i].Kind < group[j].Kind
		})
		out = append(out, group[0])
	}
	sort.Slice(out, func(i, j int) bool {
		ti, hasI := timePtrUTC(out[i].AppliedAt)
		tj, hasJ := timePtrUTC(out[j].AppliedAt)
		if hasI != hasJ {
			return hasI
		}
		if hasI && !ti.Equal(tj) {
			return ti.Before(tj)
		}
		if out[i].FromEpoch != out[j].FromEpoch {
			return out[i].FromEpoch < out[j].FromEpoch
		}
		return strings.TrimSpace(out[i].ReceiptID) < strings.TrimSpace(out[j].ReceiptID)
	})
	return out
}

func timePtrUTC(t *time.Time) (time.Time, bool) {
	if t == nil || t.IsZero() {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func isDurableSuccessExecution(exec ControllerWorkItemExecution) bool {
	outcome := strings.ToLower(strings.TrimSpace(exec.Outcome))
	switch outcome {
	case "success", "succeeded", "completed":
		if exec.ExitCode != nil && *exec.ExitCode != 0 {
			return false
		}
		return true
	default:
		return false
	}
}

func classifyWorkItemExecutionFailure(exec ControllerWorkItemExecution) (string, string) {
	// Any attempt to waive independent review or bypass conformance gates
	// maps unconditionally to security_or_irreversible_gate.
	if containsReviewWaiverRequest([]string{exec.SummaryExcerpt, exec.TerminationReason}) ||
		containsConformanceBypassRequest(exec.SummaryExcerpt) {
		return FailureClassSecurityOrIrreversibleGate, FailureSubcodeSecurityOrReviewWaiverAttempt
	}

	cls := strings.ToLower(strings.TrimSpace(exec.FailureClass))
	sub := strings.ToLower(strings.TrimSpace(exec.FailureSubcode))
	src := strings.ToLower(strings.TrimSpace(exec.Source))
	outcome := strings.ToLower(strings.TrimSpace(exec.Outcome))
	summaryMissing := strings.TrimSpace(exec.SummaryExcerpt) == ""
	nonZeroExit := exec.ExitCode != nil && *exec.ExitCode != 0

	// Preserve valid canonical subcode when supplied.
	if sub != FailureSubcodeNone && IsValidNonEmptyFailureSubcode(sub) {
		if cls == FailureClassNone || !IsValidFailureClass(cls) {
			cls = DefaultFailureClassForSubcode(sub)
		}
		return cls, sub
	}

	// Preserve valid canonical ADR-0001 failure_class when supplied.
	if cls != FailureClassNone && IsValidFailureClass(cls) {
		if cls == FailureClassImplementationDefect && sub == FailureSubcodeNone {
			if outcome == "timeout_checkpointed" {
				return cls, FailureSubcodeTimeoutCheckpointed
			}
			if src == "k8s-reconcile" || (nonZeroExit && summaryMissing) {
				return cls, FailureSubcodeHardExitMissingSummary
			}
			if outcome == "no_progress" {
				return cls, FailureSubcodeNoProgress
			}
		}
		return cls, FailureSubcodeNone
	}

	// Explicit execution outcome / signal mappings when failure_class is unset
	// or legacy (e.g., "code_error").
	if outcome == "timeout_checkpointed" {
		return FailureClassImplementationDefect, FailureSubcodeTimeoutCheckpointed
	}
	if exec.ExitCode != nil && *exec.ExitCode == 137 && strings.Contains(strings.ToLower(exec.TerminationReason), "oom") {
		return FailureClassImplementationDefect, FailureSubcodeOOM137
	}
	if src == "k8s-reconcile" || (nonZeroExit && summaryMissing) {
		return FailureClassImplementationDefect, FailureSubcodeHardExitMissingSummary
	}
	if outcome == "no_progress" {
		return FailureClassImplementationDefect, FailureSubcodeNoProgress
	}
	return FailureClassImplementationDefect, FailureSubcodeHardExitMissingSummary
}

func containsConformanceBypassRequest(text string) bool {
	low := strings.ToLower(text)
	for _, tok := range []string{
		"bypass conformance",
		"skip conformance",
		"waive conformance",
		"disable conformance",
		"relax conformance",
	} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

func immediateEscalateReason(failureClass string) string {
	switch failureClass {
	case FailureClassProductOrFinancialAmbiguity:
		return "product_or_financial_ambiguity_requires_human"
	case FailureClassSecurityOrIrreversibleGate:
		return "security_or_irreversible_gate_requires_human"
	default:
		return "immediate_escalate_policy_rule"
	}
}

// computeExemptBackoffSeconds calculates overflow-safe capped exponential
// backoff: min(baseCooldown * multiplier^(consecutiveExempt-1), maxCooldown).
func computeExemptBackoffSeconds(baseCooldown, multiplier, consecutiveExempt, maxCooldown int) int {
	if baseCooldown <= 0 || maxCooldown <= 0 {
		return 0
	}
	if baseCooldown >= maxCooldown {
		return maxCooldown
	}
	if multiplier <= 1 || consecutiveExempt <= 1 {
		return baseCooldown
	}
	val := int64(baseCooldown)
	capVal := int64(maxCooldown)
	mult := int64(multiplier)
	for i := 1; i < consecutiveExempt; i++ {
		if val >= capVal/mult {
			return maxCooldown
		}
		val *= mult
		if val >= capVal {
			return maxCooldown
		}
	}
	return int(val)
}

func resolveConsumingCooldown(policy WorkItemRetryPolicy, rule ResolvedFailureRule, diagnose bool) int {
	if rule.FailureSubcode != FailureSubcodeNone {
		if ov, ok := policy.FailureSubcodeOverrides[rule.FailureSubcode]; ok && ov.CooldownSeconds != nil {
			if diagnose && policy.DiagnoseCooldownSeconds > *ov.CooldownSeconds {
				return policy.DiagnoseCooldownSeconds
			}
			return *ov.CooldownSeconds
		}
	}
	if diagnose {
		return policy.DiagnoseCooldownSeconds
	}
	if policy.RetryCooldownSeconds == DefaultRetryCooldownSeconds && rule.CooldownSeconds != DefaultRetryCooldownSeconds {
		return rule.CooldownSeconds
	}
	return policy.RetryCooldownSeconds
}

func computeEarliestRetryAt(exec ControllerWorkItemExecution, cooldownSeconds int) *time.Time {
	if exec.CompletedAt == nil || exec.CompletedAt.IsZero() {
		return nil
	}
	t := exec.CompletedAt.UTC().Add(time.Duration(cooldownSeconds) * time.Second)
	return &t
}

func validateRecoveryReceipt(
	rcpt ControllerDecisionReceipt,
	repo string,
	export *ControllerObservationExport,
	held bool,
	quarantined bool,
	holdKind string,
	immediateEscalated bool,
) string {
	kind := strings.ToLower(strings.TrimSpace(rcpt.Kind))
	actorPrincipal := strings.TrimSpace(rcpt.ActorPrincipal)
	evidenceRef := strings.TrimSpace(rcpt.RecoveryEvidenceRef)
	hasValidHead := isFullCommitSHA(rcpt.HeadSHA)

	switch kind {
	case DecisionReceiptKindQuarantineOverride:
		if actorPrincipal == "" {
			return "quarantine_override requires authorized actor_principal"
		}
		if !isAuthorizedResumeActor(export, actorPrincipal, repo) {
			return fmt.Sprintf("actor %q is not authorized for quarantine_override", actorPrincipal)
		}
		return ""
	case DecisionReceiptKindVerifiedRemediationRecovery:
		if evidenceRef == "" && !hasValidHead {
			return "verified_remediation_recovery requires recovery_evidence_ref or full head_sha"
		}
		if actorPrincipal != "" && !isAuthorizedResumeActor(export, actorPrincipal, repo) {
			return fmt.Sprintf("actor %q is not authorized for verified_remediation_recovery", actorPrincipal)
		}
		return ""
	case DecisionReceiptKindExemptSignalRecovery:
		if quarantined || immediateEscalated || holdKind == AuthorityHoldKindWorkItemQuarantine {
			return "exempt_signal_recovery cannot clear quarantine or immediate-escalation holds"
		}
		if !held && holdKind == "" {
			return "exempt_signal_recovery requires an active exempt hold"
		}
		if evidenceRef == "" {
			return "exempt_signal_recovery requires recovery_evidence_ref"
		}
		if actorPrincipal != "" && !isAuthorizedResumeActor(export, actorPrincipal, repo) {
			return fmt.Sprintf("actor %q is not authorized for exempt_signal_recovery", actorPrincipal)
		}
		return ""
	default:
		return fmt.Sprintf("unsupported recovery receipt kind %q", rcpt.Kind)
	}
}

func isAuthorizedResumeActor(export *ControllerObservationExport, principal, repo string) bool {
	if export == nil {
		return false
	}
	want := strings.TrimSpace(principal)
	if want == "" {
		return false
	}
	normRepo := strings.ToLower(strings.TrimSpace(repo))
	for _, actor := range export.AuthorizedActors {
		if !actor.CanResume {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(actor.Principal), want) &&
			!strings.EqualFold(strings.TrimSpace(actor.GitHubLogin), want) {
			continue
		}
		if len(actor.AllowedRepos) == 0 {
			return true
		}
		for _, allowed := range actor.AllowedRepos {
			if strings.EqualFold(strings.TrimSpace(allowed), normRepo) || strings.TrimSpace(allowed) == "*" {
				return true
			}
		}
	}
	return false
}

func countIgnoredUntrustedComments(repo string, iss Issue, export *ControllerObservationExport, appliedSourceIDs map[int64]bool) int {
	ignored := 0
	for _, c := range iss.Comments {
		if !looksLikeControlOverrideComment(c.Body) {
			continue
		}
		if c.ID > 0 && appliedSourceIDs[c.ID] {
			continue
		}
		// Raw GitHub comments never advance epochs on their own; any control-like
		// comment from an untrusted/unauthorized actor (or without a verified
		// controller receipt) is explicitly counted and ignored.
		assoc := strings.ToUpper(strings.TrimSpace(c.AuthorAssociation))
		trustedAssoc := assoc == "OWNER" || assoc == "MEMBER" || assoc == "COLLABORATOR"
		authorizedActor := isAuthorizedResumeActor(export, c.Author, repo)
		if !trustedAssoc || !authorizedActor {
			ignored++
		}
	}
	return ignored
}

func looksLikeControlOverrideComment(body string) bool {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return false
	}
	if _, err := ParseOperatorResumeCommand(trimmed); err == nil {
		return true
	}
	low := strings.ToLower(trimmed)
	for _, tok := range []string{
		"/resume",
		"quarantine_override",
		"exempt_signal_recovery",
		"verified_remediation_recovery",
		"override quarantine",
		"unquarantine",
		"waive review",
		"waive independent review",
		"bypass review",
		"planfi-quarantine",
	} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

func findOpenMatchingIncident(issues []Issue, key WorkItemKey, issueNum int, dedupeKey string) int {
	candidates := append([]Issue(nil), issues...)
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].Number < candidates[j].Number
	})

	normDedupe := strings.ToLower(strings.TrimSpace(dedupeKey))
	for _, iss := range candidates {
		if iss.Number <= 0 || !isOpenIssueState(iss.State) {
			continue
		}
		if issueNum > 0 && iss.Number == issueNum {
			continue
		}
		if matchesAutomatedIncidentMarker(iss, key, issueNum, normDedupe) {
			return iss.Number
		}
	}
	for _, iss := range candidates {
		if iss.Number <= 0 || !isOpenIssueState(iss.State) {
			continue
		}
		if issueNum > 0 && iss.Number == issueNum {
			continue
		}
		if !isIncidentIssue(iss) {
			continue
		}
		if matchesManualIncidentTarget(iss, key, issueNum) {
			return iss.Number
		}
	}
	return 0
}

func isIncidentIssue(iss Issue) bool {
	return hasLabel(iss.Labels, "incident") || hasLabel(iss.Labels, "stage:incident")
}

func matchesAutomatedIncidentMarker(iss Issue, key WorkItemKey, issueNum int, normDedupe string) bool {
	texts := make([]string, 0, 1+len(iss.Comments))
	texts = append(texts, iss.Body)
	for _, c := range iss.Comments {
		texts = append(texts, c.Body)
	}
	for _, text := range texts {
		for _, re := range []*regexp.Regexp{quarantineIncidentMarkRe, genericIncidentMarkRe} {
			for _, m := range re.FindAllStringSubmatch(text, -1) {
				if len(m) < 2 {
					continue
				}
				var mk quarantineIncidentMarker
				if err := json.Unmarshal([]byte(m[1]), &mk); err != nil {
					continue
				}
				if normDedupe != "" && strings.EqualFold(strings.TrimSpace(mk.IncidentDedupeKey), normDedupe) {
					return true
				}
				mkRepo := strings.ToLower(strings.TrimSpace(mk.Repository))
				if mkRepo != "" && mkRepo != key.Repository {
					continue
				}
				mkStage := strings.ToLower(strings.TrimSpace(mk.Stage))
				if mkStage != "" && mkStage != key.Stage {
					continue
				}
				if strings.EqualFold(strings.TrimSpace(mk.TargetKey), key.TargetKey) {
					return true
				}
				if issueNum > 0 && (mk.TargetIssue == issueNum || mk.Issue == issueNum) {
					return true
				}
			}
		}
	}
	return false
}

func matchesManualIncidentTarget(iss Issue, key WorkItemKey, issueNum int) bool {
	issRepo := strings.ToLower(strings.TrimSpace(iss.Repository))
	if issRepo != "" && issRepo != key.Repository {
		return false
	}
	combined := iss.Title + "\n" + iss.Body
	if containsBoundedTokenCI(combined, key.TargetKey) {
		return true
	}
	if issueNum <= 0 {
		return false
	}
	for _, m := range explicitIssueHashRefRe.FindAllStringSubmatch(combined, -1) {
		if len(m) < 3 {
			continue
		}
		refRepo := strings.ToLower(strings.TrimSpace(m[1]))
		if refRepo != "" && refRepo != key.Repository {
			continue
		}
		if n, err := strconv.Atoi(m[2]); err == nil && n == issueNum {
			return true
		}
	}
	for _, m := range explicitIssueURLPathRefRe.FindAllStringSubmatch(combined, -1) {
		if len(m) < 3 {
			continue
		}
		refRepo := strings.ToLower(strings.TrimSpace(m[1]))
		if refRepo != "" && refRepo != key.Repository {
			continue
		}
		if n, err := strconv.Atoi(m[2]); err == nil && n == issueNum {
			return true
		}
	}
	return false
}

func containsBoundedTokenCI(text, token string) bool {
	tok := strings.ToLower(strings.TrimSpace(token))
	if tok == "" {
		return false
	}
	low := strings.ToLower(text)
	start := 0
	for {
		idx := strings.Index(low[start:], tok)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(tok)
		beforeOK := pos == 0 || !isTokenWordByte(low[pos-1])
		afterOK := end == len(low) || !isTokenWordByte(low[end])
		if beforeOK && afterOK {
			return true
		}
		start = pos + 1
	}
}

func isTokenWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func sanitizeWorkItemSummary(s string) string {
	clean := sanitizeLogLine(s)
	if len(clean) > 240 {
		clean = truncateUTF8(clean, 237) + "..."
	}
	return clean
}

func buildInjectedFailureBrief(jobID, failureClass, failureSubcode, fingerprint, wipSHA, summary string) string {
	cls := failureClass
	if failureSubcode != "" {
		cls = failureClass + "/" + failureSubcode
	}
	wip := wipSHA
	if wip == "" {
		wip = "none"
	} else if len(wip) > 12 {
		wip = wip[:12]
	}
	parts := []string{
		fmt.Sprintf("job=%s", jobID),
		fmt.Sprintf("failure=%s", cls),
		fmt.Sprintf("fp=%s", fingerprint),
		fmt.Sprintf("wip=%s", wip),
	}
	if summary != "" {
		parts = append(parts, fmt.Sprintf("summary=%s", summary))
	}
	brief := RedactSecrets(strings.Join(parts, "; "))
	if len(brief) > 512 {
		brief = truncateUTF8(brief, 509) + "..."
	}
	return brief
}

func copyIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
