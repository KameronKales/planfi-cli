package factorycontrol

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// EscalationIssueDecision is an alias for the canonical EscalationIssueRow.
type EscalationIssueDecision = EscalationIssueRow

const maxControllerSnapshotSkew = 15 * time.Minute

// P0PreemptedStages returns a fresh copy of the canonical 8 unrelated factory
// stages preempted while the exclusive priority:p0 gate is active (including
// Stage 1 PR review/rebase and Stage 2 capability verification).
func P0PreemptedStages() []string {
	return []string{
		"review",
		"verify",
		"ready",
		"arch-review",
		"decompose",
		"spec",
		"research",
		"nightly",
	}
}

// EvaluatePriorityP0Gate distinguishes inactive, active_runnable, deadlocked,
// and indeterminate priority:p0 queues without ever bypassing P0 exclusivity.
// Unknown runnable/in-flight/blocked counts remain nil (JSON null) whenever
// same-snapshot controller job or eligibility observations are absent or stale.
func EvaluatePriorityP0Gate(snap Snapshot, export *ControllerObservationExport, decisions []EscalationIssueRow) PriorityP0Diagnostics {
	return evaluatePriorityP0Gate(snap, export, decisions, false)
}

// EvaluatePriorityP0GateWithPreemption extends EvaluatePriorityP0Gate with
// ADR-0004 full-stage preemption diagnostics (including Stage 1 PR review/rebase
// and Stage 2 capability verification), graceful non-P0 drain tracking via
// ControllerObservationExport.ActiveNonP0Jobs, P0 self-gate eligibility across
// all runnable stages, fail-closed indeterminate handling on absent/incomplete/stale
// controller observations, and observable auto_resume_ready when complete
// same-snapshot evidence confirms zero open priority:p0 issues.
func EvaluatePriorityP0GateWithPreemption(snap Snapshot, export *ControllerObservationExport, decisions []EscalationIssueRow) PriorityP0Diagnostics {
	return evaluatePriorityP0Gate(snap, export, decisions, true)
}

func evaluatePriorityP0Gate(snap Snapshot, export *ControllerObservationExport, decisions []EscalationIssueRow, withPreemption bool) PriorityP0Diagnostics {
	if export == nil {
		export = snap.ControllerExport
	}

	diag := PriorityP0Diagnostics{
		Schema:             PriorityP0DiagnosticsSchemaV1,
		Repository:         strings.TrimSpace(snap.Repository),
		ActionableBlockers: []PriorityP0Blocker{},
	}

	issuesIncomplete := snap.ObservationCompleteness != nil &&
		snap.ObservationCompleteness.Issues != nil &&
		snap.ObservationCompleteness.Issues.Complete != nil &&
		!*snap.ObservationCompleteness.Issues.Complete

	issueByNum := make(map[int]Issue, len(snap.Issues))
	sliceKeyToNum := make(map[string]int)
	childrenByParent := make(map[int][]int)
	var directOpenP0s []int

	for _, iss := range snap.Issues {
		issueByNum[iss.Number] = iss
		if sm := ResolveSliceMeta(iss); sm != nil {
			if sm.SliceKey != "" {
				sliceKeyToNum[sm.SliceKey] = iss.Number
			}
			if sm.ParentCapability > 0 && isOpenIssueState(iss.State) {
				childrenByParent[sm.ParentCapability] = appendUniqueInt(childrenByParent[sm.ParentCapability], iss.Number)
			}
		} else if iss.ParentIssue > 0 && isOpenIssueState(iss.State) {
			childrenByParent[iss.ParentIssue] = appendUniqueInt(childrenByParent[iss.ParentIssue], iss.Number)
		}
		if isOpenIssueState(iss.State) && hasLabel(iss.Labels, "priority:p0") {
			directOpenP0s = append(directOpenP0s, iss.Number)
		}
	}
	sort.Ints(directOpenP0s)

	if len(directOpenP0s) == 0 {
		if withPreemption {
			missingEvidence := collectP0MissingEvidence(snap, export, issuesIncomplete)
			if len(missingEvidence) > 0 || export == nil {
				diag.GateState = P0GateStateIndeterminate
				diag.EvidenceStatus = EvidenceStatusIndeterminate
				diag.MissingEvidence = missingEvidence
				if !issuesIncomplete {
					diag.OpenP0Count = intPtr(0)
				}
				diag.RunnableCount = nil
				diag.InFlightCount = nil
				diag.BlockedCount = nil
				diag.InFlightNonP0Count = nil
				diag.AutoResumeReady = false
				diag.Summary = fmt.Sprintf("priority:p0 gate state indeterminate (missing %s); auto-resume withheld", strings.Join(missingEvidence, ", "))
				return diag
			}
			inFlightNonP0 := countActiveNonP0Jobs(export, nil, snap.Repository)
			diag.GateState = P0GateStateInactive
			diag.EvidenceStatus = EvidenceStatusComplete
			diag.OpenP0Count = intPtr(0)
			diag.RunnableCount = intPtr(0)
			diag.InFlightCount = intPtr(0)
			diag.BlockedCount = intPtr(0)
			diag.InFlightNonP0Count = intPtr(inFlightNonP0)
			diag.AutoResumeReady = true
			diag.Summary = fmt.Sprintf("no open priority:p0 issues; exclusive priority:p0 gate inactive (auto_resume_ready=true, %d non-P0 in-flight)", inFlightNonP0)
			return diag
		}
		if issuesIncomplete {
			diag.GateState = P0GateStateIndeterminate
			diag.EvidenceStatus = EvidenceStatusIndeterminate
			diag.MissingEvidence = []string{"issues_snapshot_incomplete"}
			diag.Summary = "priority:p0 gate state indeterminate: issues snapshot is incomplete"
			return diag
		}
		diag.GateState = P0GateStateInactive
		diag.EvidenceStatus = EvidenceStatusComplete
		diag.OpenP0Count = intPtr(0)
		diag.RunnableCount = intPtr(0)
		diag.InFlightCount = intPtr(0)
		diag.BlockedCount = intPtr(0)
		diag.Summary = "no open priority:p0 issues; exclusive priority:p0 gate inactive"
		return diag
	}

	// Build capability and slice dependency graphs via existing capability.go primitives.
	capStatuses, _, sliceBlockedBy, _ := BuildCapabilityStatuses(snap, DefaultConfig())
	capStatusByNum := make(map[int]CapabilityStatus, len(capStatuses))
	for _, cs := range capStatuses {
		capStatusByNum[cs.CapabilityIssue] = cs
	}

	// Expand direct open priority:p0 issues transitively across capability and slice dependencies.
	p0Set := make(map[int]bool, len(directOpenP0s))
	queue := append([]int(nil), directOpenP0s...)
	for _, n := range directOpenP0s {
		p0Set[n] = true
	}
	enqueueOpen := func(n int) {
		if n <= 0 || p0Set[n] {
			return
		}
		iss, ok := issueByNum[n]
		if ok && !isOpenIssueState(iss.State) {
			return
		}
		p0Set[n] = true
		queue = append(queue, n)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		iss, ok := issueByNum[cur]
		if !ok {
			continue
		}
		if IsCapabilityIssue(iss) {
			if cm := ResolveCapabilityMeta(iss); cm != nil {
				for _, dep := range cm.DependsOn {
					enqueueOpen(dep)
				}
			}
			for _, child := range childrenByParent[cur] {
				enqueueOpen(child)
			}
			for _, child := range iss.SubIssues {
				enqueueOpen(child)
			}
		}
		if sm := ResolveSliceMeta(iss); sm != nil {
			for _, dep := range sm.DependsOn {
				enqueueOpen(dep)
			}
			for _, key := range sm.DependsOnKeys {
				if depNum, found := sliceKeyToNum[key]; found {
					enqueueOpen(depNum)
				}
			}
		}
		for _, dep := range sliceBlockedBy[cur] {
			enqueueOpen(dep)
		}
	}

	p0Nums := make([]int, 0, len(p0Set))
	for n := range p0Set {
		p0Nums = append(p0Nums, n)
	}
	sort.Ints(p0Nums)

	// Determine completeness of same-snapshot controller job & eligibility observations.
	missingEvidence := collectP0MissingEvidence(snap, export, issuesIncomplete)
	hasCompleteControllerObs := len(missingEvidence) == 0 && export != nil

	// Index decisions, open PRs, controller pending jobs, and controller epoch holds.
	decisionByIssue := make(map[int]EscalationIssueRow, len(decisions))
	for _, row := range decisions {
		decisionByIssue[row.Issue] = row
	}
	openPRByIssue := make(map[int]int)
	for _, pr := range snap.PullRequests {
		if !strings.EqualFold(strings.TrimSpace(pr.State), "open") {
			continue
		}
		for _, issNum := range linkedIssuesForPR(pr) {
			if _, exists := openPRByIssue[issNum]; !exists || pr.Number < openPRByIssue[issNum] {
				openPRByIssue[issNum] = pr.Number
			}
		}
	}
	activeJobByIssue := make(map[int]ControllerPendingJob)
	activeHoldsByIssue := make(map[int][]ControllerEpochObservation)
	if export != nil {
		for _, job := range export.PendingJobs {
			if !isActiveControllerJobStatus(job.Status) {
				continue
			}
			if withPreemption && !jobMatchesRepo(job.Repository, snap.Repository) {
				continue
			}
			if job.Issue > 0 {
				activeJobByIssue[job.Issue] = job
			}
		}
		for _, ep := range export.Epochs {
			if ep.ActiveHold && ep.Issue > 0 {
				if withPreemption && !jobMatchesRepo(ep.Repository, snap.Repository) {
					continue
				}
				activeHoldsByIssue[ep.Issue] = append(activeHoldsByIssue[ep.Issue], ep)
			}
		}
	}

	inFlightCount := 0
	runnableCount := 0
	blockers := make([]PriorityP0Blocker, 0)

	for _, num := range p0Nums {
		iss, exists := issueByNum[num]
		if !exists {
			blockers = append(blockers, PriorityP0Blocker{
				Issue:              num,
				BlockerCode:        "missing_dependency_issue",
				Reason:             fmt.Sprintf("referenced prerequisite #%d is absent from snapshot", num),
				NextOperatorAction: fmt.Sprintf("Inspect #%d in GitHub and ensure the prerequisite is open or closed cleanly", num),
			})
			continue
		}

		stage := extractIssueStage(iss.Labels)
		row, hasDecision := decisionByIssue[num]
		var linkedPR *int
		if hasDecision && row.ActivePR != nil && *row.ActivePR > 0 {
			v := *row.ActivePR
			linkedPR = &v
		} else if prNum, ok := openPRByIssue[num]; ok && prNum > 0 {
			v := prNum
			linkedPR = &v
		}
		var prov *EscalationProvenance
		if hasDecision && row.Provenance != nil {
			cp := *row.Provenance
			prov = &cp
		}

		if _, inFlight := activeJobByIssue[num]; inFlight {
			inFlightCount++
			continue
		}

		if hasLabel(iss.Labels, "needs-human") {
			blockers = append(blockers, PriorityP0Blocker{
				Issue:              num,
				Title:              iss.Title,
				Stage:              stage,
				BlockerCode:        "needs_human_hold",
				Reason:             "issue is labeled needs-human and held awaiting explicit human decision",
				LinkedPR:           linkedPR,
				Provenance:         prov,
				NextOperatorAction: fmt.Sprintf("Review #%d and post a targeted /resume command or remove needs-human once resolved", num),
			})
			continue
		}

		if ep, held := activeHoldForIssueStage(activeHoldsByIssue[num], stage, withPreemption); held {
			code := "controller_hold"
			if strings.TrimSpace(ep.HoldKind) != "" {
				code = strings.TrimSpace(ep.HoldKind)
			}
			blockers = append(blockers, PriorityP0Blocker{
				Issue:              num,
				Title:              iss.Title,
				Stage:              stage,
				BlockerCode:        code,
				Reason:             fmt.Sprintf("controller epoch %d holds #%d (%s)", ep.Epoch, num, code),
				LinkedPR:           linkedPR,
				Provenance:         prov,
				NextOperatorAction: fmt.Sprintf("Resolve active hold (%s) on #%d before resuming dispatch", code, num),
			})
			continue
		}

		if hasDecision && isBlockingP0Decision(iss, row, len(childrenByParent[num]) > 0) {
			code := row.ReasonCode
			if strings.TrimSpace(code) == "" {
				code = row.RoutingAction
			}
			blockers = append(blockers, PriorityP0Blocker{
				Issue:              num,
				Title:              iss.Title,
				Stage:              stage,
				BlockerCode:        code,
				Reason:             fmt.Sprintf("escalation evaluator routed #%d to %s (%s)", num, row.RoutingAction, code),
				LinkedPR:           linkedPR,
				Provenance:         prov,
				NextOperatorAction: operatorActionForDecision(num, row),
			})
			continue
		}

		if IsCapabilityIssue(iss) {
			cs := capStatusByNum[num]
			if cs.DependencyCycle {
				blockers = append(blockers, PriorityP0Blocker{
					Issue:              num,
					Title:              iss.Title,
					Stage:              stage,
					BlockerCode:        "dependency_cycle",
					Reason:             fmt.Sprintf("parent capability #%d is in a circular dependency graph %v", num, cs.BlockedBy),
					Dependencies:       sortedUniqueInts(cs.BlockedBy),
					LinkedPR:           linkedPR,
					Provenance:         prov,
					NextOperatorAction: fmt.Sprintf("Break circular Depends-on cycle involving #%d", num),
				})
				continue
			}
			if len(cs.BlockedBy) > 0 {
				deps := sortedUniqueInts(cs.BlockedBy)
				blockers = append(blockers, PriorityP0Blocker{
					Issue:              num,
					Title:              iss.Title,
					Stage:              stage,
					BlockerCode:        "dependency_not_satisfied",
					Reason:             fmt.Sprintf("parent capability #%d blocked by open prerequisite capability %v", num, deps),
					Dependencies:       deps,
					LinkedPR:           linkedPR,
					Provenance:         prov,
					NextOperatorAction: fmt.Sprintf("Complete prerequisite capability %v to unblock #%d", deps, num),
				})
				continue
			}
			// Parent capabilities with open child slices track their children rather than dispatching to builders.
			if len(childrenByParent[num]) > 0 && (stage == "" || stage == "ready") {
				continue
			}
			if isRunnableStage(stage) && stage != "ready" {
				runnableCount++
				continue
			}
			if stage == "ready" {
				blockers = append(blockers, PriorityP0Blocker{
					Issue:              num,
					Title:              iss.Title,
					Stage:              stage,
					BlockerCode:        "parent_capability_not_builder_dispatchable",
					Reason:             fmt.Sprintf("parent capability #%d is labeled stage:ready without child slices", num),
					NextOperatorAction: fmt.Sprintf("Move #%d to stage:arch-review or stage:decompose so child slices are materialized", num),
				})
			}
			continue
		}

		// Non-parent (slice or single-slice) issue.
		if deps := sortedUniqueInts(sliceBlockedBy[num]); len(deps) > 0 {
			blockers = append(blockers, PriorityP0Blocker{
				Issue:              num,
				Title:              iss.Title,
				Stage:              stage,
				BlockerCode:        "dependency_not_satisfied",
				Reason:             fmt.Sprintf("slice #%d blocked by unmerged dependency slice(s) %v", num, deps),
				Dependencies:       deps,
				LinkedPR:           linkedPR,
				Provenance:         prov,
				NextOperatorAction: fmt.Sprintf("Complete and merge blocking slice(s) %v to unblock #%d", deps, num),
			})
			continue
		}

		if isRunnableStage(stage) {
			runnableCount++
			continue
		}

		blockers = append(blockers, PriorityP0Blocker{
			Issue:              num,
			Title:              iss.Title,
			Stage:              stage,
			BlockerCode:        "unenrolled_stage",
			Reason:             fmt.Sprintf("issue #%d has no runnable factory stage label", num),
			LinkedPR:           linkedPR,
			Provenance:         prov,
			NextOperatorAction: fmt.Sprintf("Apply a factory stage label (stage:research, stage:spec, stage:arch-review, or stage:ready) to #%d", num),
		})
	}

	sort.Slice(blockers, func(i, j int) bool {
		if blockers[i].Issue != blockers[j].Issue {
			return blockers[i].Issue < blockers[j].Issue
		}
		return blockers[i].BlockerCode < blockers[j].BlockerCode
	})
	diag.ActionableBlockers = blockers

	if !issuesIncomplete {
		diag.OpenP0Count = intPtr(len(directOpenP0s))
	}

	if withPreemption {
		if !hasCompleteControllerObs {
			diag.GateState = P0GateStateIndeterminate
			diag.EvidenceStatus = EvidenceStatusIndeterminate
			diag.MissingEvidence = missingEvidence
			diag.RunnableCount = nil
			diag.InFlightCount = nil
			diag.BlockedCount = nil
			diag.InFlightNonP0Count = nil
			diag.AutoResumeReady = false
			diag.Summary = fmt.Sprintf("exclusive priority:p0 gate indeterminate (%d open P0; missing %s); P0 exclusivity remains enforced",
				len(directOpenP0s), strings.Join(missingEvidence, ", "))
			return diag
		}

		inFlightNonP0 := countActiveNonP0Jobs(export, p0Set, snap.Repository)
		diag.PreemptedStages = P0PreemptedStages()
		diag.InFlightNonP0Count = intPtr(inFlightNonP0)
		diag.AutoResumeReady = false

		if inFlightCount > 0 || runnableCount > 0 {
			diag.GateState = P0GateStateActiveRunnable
			diag.EvidenceStatus = EvidenceStatusComplete
			diag.RunnableCount = intPtr(runnableCount)
			diag.InFlightCount = intPtr(inFlightCount)
			diag.BlockedCount = intPtr(len(blockers))
			diag.Summary = fmt.Sprintf("exclusive priority:p0 gate active_runnable (%d open P0, %d in-flight, %d runnable, %d blocked, %d non-P0 draining)",
				len(directOpenP0s), inFlightCount, runnableCount, len(blockers), inFlightNonP0)
			return diag
		}

		diag.GateState = P0GateStateDeadlocked
		diag.EvidenceStatus = EvidenceStatusComplete
		diag.RunnableCount = intPtr(0)
		diag.InFlightCount = intPtr(0)
		diag.BlockedCount = intPtr(len(blockers))
		diag.Summary = fmt.Sprintf("exclusive priority:p0 gate deadlocked (%d open P0, 0 in-flight, 0 runnable, %d actionable blocker(s), %d non-P0 draining)",
			len(directOpenP0s), len(blockers), inFlightNonP0)
		return diag
	}

	// Positive in-flight observation or complete same-snapshot runnable confirmation -> active_runnable.
	if inFlightCount > 0 || (hasCompleteControllerObs && runnableCount > 0) {
		diag.GateState = P0GateStateActiveRunnable
		if hasCompleteControllerObs {
			diag.EvidenceStatus = EvidenceStatusComplete
			diag.RunnableCount = intPtr(runnableCount)
			diag.InFlightCount = intPtr(inFlightCount)
			diag.BlockedCount = intPtr(len(blockers))
			diag.Summary = fmt.Sprintf("exclusive priority:p0 gate active_runnable (%d open P0, %d in-flight, %d runnable, %d blocked)",
				len(directOpenP0s), inFlightCount, runnableCount, len(blockers))
		} else {
			diag.EvidenceStatus = EvidenceStatusIndeterminate
			diag.MissingEvidence = missingEvidence
			diag.InFlightCount = intPtr(inFlightCount)
			diag.Summary = fmt.Sprintf("exclusive priority:p0 gate active_runnable (%d in-flight observed; partial controller evidence: %s)",
				inFlightCount, strings.Join(missingEvidence, ", "))
		}
		return diag
	}

	// Without complete same-snapshot controller job/eligibility observations and no
	// positive runnable/in-flight confirmation, fail closed as indeterminate with
	// JSON null unknown counts (never fabricating zeros).
	if !hasCompleteControllerObs {
		diag.GateState = P0GateStateIndeterminate
		diag.EvidenceStatus = EvidenceStatusIndeterminate
		diag.MissingEvidence = missingEvidence
		diag.RunnableCount = nil
		diag.InFlightCount = nil
		diag.BlockedCount = nil
		diag.Summary = fmt.Sprintf("exclusive priority:p0 gate indeterminate (%d open P0; missing %s); P0 exclusivity remains enforced",
			len(directOpenP0s), strings.Join(missingEvidence, ", "))
		return diag
	}

	// Complete same-snapshot evidence confirms 0 runnable and 0 in-flight P0 work -> deadlocked.
	diag.GateState = P0GateStateDeadlocked
	diag.EvidenceStatus = EvidenceStatusComplete
	diag.RunnableCount = intPtr(0)
	diag.InFlightCount = intPtr(0)
	diag.BlockedCount = intPtr(len(blockers))
	diag.Summary = fmt.Sprintf("exclusive priority:p0 gate deadlocked (%d open P0, 0 in-flight, 0 runnable, %d actionable blocker(s))",
		len(directOpenP0s), len(blockers))
	return diag
}

func collectP0MissingEvidence(snap Snapshot, export *ControllerObservationExport, issuesIncomplete bool) []string {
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
		add("controller_pending_jobs")
		add("controller_queue_coverage")
	} else {
		if strings.TrimSpace(export.Repository) != "" && strings.TrimSpace(snap.Repository) != "" &&
			!strings.EqualFold(strings.TrimSpace(export.Repository), strings.TrimSpace(snap.Repository)) {
			add("controller_export_repository_mismatch")
		}
		if export.Complete != nil && !*export.Complete {
			add("controller_export_incomplete")
		}
		if export.QueueCoverageComplete != nil && !*export.QueueCoverageComplete {
			add("controller_queue_coverage_incomplete")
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

func isOpenIssueState(state string) bool {
	st := strings.TrimSpace(state)
	return st == "" || strings.EqualFold(st, "open")
}

func extractIssueStage(labels []string) string {
	for _, l := range labels {
		low := strings.ToLower(strings.TrimSpace(l))
		if strings.HasPrefix(low, "stage:") {
			return strings.TrimPrefix(low, "stage:")
		}
	}
	return ""
}

func isRunnableStage(stage string) bool {
	switch strings.ToLower(strings.TrimSpace(stage)) {
	case "ready", "review", "verify", "arch-review", "decompose", "spec", "research":
		return true
	default:
		return false
	}
}

func isBlockingDecisionAction(action string) bool {
	switch strings.TrimSpace(action) {
	case EscalationActionEscalateNeedsHuman,
		EscalationActionHoldIncomplete,
		EscalationActionReplanSpec:
		return true
	default:
		return false
	}
}

// isBlockingP0Decision reports whether an issue's escalation row represents an
// actionable blocker for the P0 queue. PR-less upstream completeness warnings
// ("missing_or_indeterminate_evidence" with no linked PRs) reflect queue/PR
// snapshot gaps already reported at the P0 gate level and must not shadow
// parent capability child tracking, dependency_not_satisfied, or runnable checks.
func isBlockingP0Decision(iss Issue, row EscalationIssueRow, hasOpenChildren bool) bool {
	if !isBlockingDecisionAction(row.RoutingAction) {
		return false
	}
	prLess := row.ActivePR == nil && len(row.LinkedPRs) == 0
	if prLess && row.RoutingAction == EscalationActionHoldIncomplete {
		if row.ReasonCode == "missing_or_indeterminate_evidence" {
			return false
		}
		if IsCapabilityIssue(iss) && hasOpenChildren {
			return false
		}
	}
	return true
}

func operatorActionForDecision(issue int, row EscalationIssueRow) string {
	switch row.RoutingAction {
	case EscalationActionEscalateNeedsHuman:
		return fmt.Sprintf("Review #%d escalation (%s) and post targeted /resume once resolved", issue, row.ReasonCode)
	case EscalationActionHoldIncomplete:
		return fmt.Sprintf("Collect complete GitHub/controller evidence for #%d (%s)", issue, row.ReasonCode)
	case EscalationActionReplanSpec:
		return fmt.Sprintf("Update specification for #%d and re-run architecture review", issue)
	default:
		return fmt.Sprintf("Inspect #%d blocker (%s)", issue, row.ReasonCode)
	}
}

func isActiveControllerJobStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "running", "pending", "active", "in_progress", "draining":
		return true
	default:
		return false
	}
}

func jobMatchesRepo(jobRepo, snapRepo string) bool {
	jr := strings.TrimSpace(jobRepo)
	sr := strings.TrimSpace(snapRepo)
	if jr == "" || sr == "" {
		return true
	}
	return strings.EqualFold(jr, sr)
}

func countActiveNonP0Jobs(export *ControllerObservationExport, p0Set map[int]bool, repo string) int {
	if export == nil {
		return 0
	}
	seenJobID := make(map[string]bool, len(export.ActiveNonP0Jobs))
	count := 0
	for _, job := range export.ActiveNonP0Jobs {
		if !isActiveControllerJobStatus(job.Status) {
			continue
		}
		if !jobMatchesRepo(job.Repository, repo) {
			continue
		}
		if job.Issue > 0 && p0Set[job.Issue] {
			continue
		}
		if id := strings.ToLower(strings.TrimSpace(job.JobID)); id != "" {
			if seenJobID[id] {
				continue
			}
			seenJobID[id] = true
		}
		count++
	}
	return count
}

func activeHoldForIssueStage(holds []ControllerEpochObservation, stage string, stageScoped bool) (ControllerEpochObservation, bool) {
	if len(holds) == 0 {
		return ControllerEpochObservation{}, false
	}
	if !stageScoped {
		return holds[len(holds)-1], true
	}
	normStage := strings.TrimSpace(stage)
	var matched ControllerEpochObservation
	found := false
	for _, ep := range holds {
		epStage := strings.TrimSpace(ep.Stage)
		if epStage == "" || normStage == "" || strings.EqualFold(epStage, normStage) {
			matched = ep
			found = true
		}
	}
	return matched, found
}

func sortedUniqueInts(in []int) []int {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[int]bool, len(in))
	out := make([]int, 0, len(in))
	for _, v := range in {
		if v <= 0 || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Ints(out)
	return out
}
