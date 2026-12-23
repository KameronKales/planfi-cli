package factorycontrol

import (
	"fmt"
	"sort"
	"strings"
)

// EscalationReport is an alias for the canonical EscalationEvaluationReport.
type EscalationReport = EscalationEvaluationReport

// EscalationEvaluationOptions configures EvaluateEscalation.
type EscalationEvaluationOptions struct {
	Policy       EscalationPolicy
	Export       *ControllerObservationExport
	TargetIssues []int
	IncludeP0    bool
}

// EvaluateEscalation runs the canonical read-only escalation pipeline shared by
// the factory-control CLI and cross-repo contract harness:
// EvaluateReviewEscalation -> optional target issue filtering -> optional
// EvaluatePriorityP0Gate. DryRun is always true and ReviewWaived is always false.
func EvaluateEscalation(snap Snapshot, opts EscalationEvaluationOptions) (EscalationReport, error) {
	report, err := EvaluateReviewEscalation(snap, opts.Export, opts.Policy)
	if err != nil {
		return EscalationReport{}, err
	}
	report.DryRun = true

	allRows := report.Issues
	if len(opts.TargetIssues) > 0 {
		want := make(map[int]bool, len(opts.TargetIssues))
		for _, n := range opts.TargetIssues {
			want[n] = true
		}
		filtered := make([]EscalationIssueRow, 0, len(opts.TargetIssues))
		for _, row := range allRows {
			if want[row.Issue] {
				filtered = append(filtered, row)
			}
		}
		report.Issues = filtered
	}

	if opts.IncludeP0 {
		p0 := EvaluatePriorityP0Gate(snap, opts.Export, allRows)
		report.PriorityP0 = &p0
	}
	return report, nil
}

// EvaluateReviewEscalation combines canonical PR/review/CI evidence attribution
// with controller epoch state, coalesced attempt accounting, action-key
// reservation, validated retry/adjudication/PR-lifecycle budgets, and immediate
// financial/security governance holds. ReviewWaived is always false.
func EvaluateReviewEscalation(snap Snapshot, export *ControllerObservationExport, policy EscalationPolicy) (EscalationReport, error) {
	if policy == (EscalationPolicy{}) {
		policy = DefaultEscalationPolicy()
	}
	if err := ValidateEscalationPolicy(policy); err != nil {
		return EscalationReport{}, err
	}
	if export == nil {
		export = snap.ControllerExport
	}

	snapForEvidence := snap
	snapForEvidence.ControllerExport = export
	report, err := EvaluateEscalationEvidence(snapForEvidence, policy, nil)
	if err != nil {
		return EscalationReport{}, err
	}

	prByNum := make(map[int]PullRequest, len(snap.PullRequests))
	for _, pr := range snap.PullRequests {
		prByNum[pr.Number] = pr
	}

	// Index controller observations canonically (order-independent for replay idempotency).
	epochByTarget := indexControllerEpochs(export)
	attemptsByTarget := indexControllerAttempts(export)
	receiptsByTarget := indexControllerReceipts(export)

	for i := range report.Issues {
		row := &report.Issues[i]
		row.ReviewWaived = false

		// Resolve active epoch for this issue/PR target without fabricating
		// zeros when upstream evidence is indeterminate with an unknown epoch.
		ep, hasEpoch := lookupControllerEpoch(epochByTarget, row.Issue, row.ActivePR)
		upstreamIndeterminate := row.EvidenceStatus == EvidenceStatusIndeterminate && row.RoutingAction == EscalationActionHoldIncomplete
		epochNum := 0
		if row.Epoch != nil {
			epochNum = *row.Epoch
		}
		if hasEpoch {
			epochNum = ep.Epoch
			row.Epoch = intPtr(epochNum)
		} else if row.Epoch == nil && !upstreamIndeterminate {
			row.Epoch = intPtr(0)
		}

		// Collect active PR check runs for CI-only or combined review+CI evaluation.
		var activePR *PullRequest
		if row.ActivePR != nil {
			if pr, ok := prByNum[*row.ActivePR]; ok {
				cp := pr
				activePR = &cp
			}
		}

		attempts := lookupControllerAttempts(attemptsByTarget, row.Issue, row.ActivePR, epochNum)
		receipts := lookupControllerReceipts(receiptsByTarget, row.Issue, row.ActivePR, epochNum)

		// Check for contradictory attempt correlation (fail-closed hold_incomplete).
		if conflictReason := detectContradictoryAttempts(attempts); conflictReason != "" {
			row.EvidenceStatus = EvidenceStatusIndeterminate
			row.MissingEvidence = dedupeSortStrings(append(row.MissingEvidence, conflictReason))
			row.RoutingAction = EscalationActionHoldIncomplete
			row.ReasonCode = "contradictory_attempt_correlation"
			if row.Epoch != nil {
				row.ActionKey = BuildEscalationActionKey(report.Repository, row.Issue, row.ActivePR, epochNum, 1, row.HeadSHA, row.RoutingAction)
				row.Provenance = buildEvaluatedProvenance(report.Repository, policy, row, epochNum, nil, nil, nil)
			}
			continue
		}

		// Preserve incomplete evidence holds from upstream attribution without
		// fabricating unknown epoch/retry counts or synthetic provenance.
		if upstreamIndeterminate {
			continue
		}

		// Count coalesced consumed retry attempts in this epoch.
		consumedRetries := countConsumedRetries(attempts)
		retriesUsed := consumedRetries
		if hasEpoch && ep.CorrectiveRetriesUsed > retriesUsed {
			retriesUsed = ep.CorrectiveRetriesUsed
		}
		row.CorrectiveRetriesUsed = intPtr(retriesUsed)

		// Extract unacknowledged CI attempts and review evidence on the active PR.
		ciFailed, ciTransient, ciFindings := extractPRCheckRunEvidence(activePR, ep)
		unackedReviewIDs, reviewFindings := extractUnackedReviewEvidence(row, ep)

		// Detect review-waiver requests in findings -> immediate security_or_irreversible_gate.
		allFindings := SanitizeActionableFindings(append(append([]string(nil), reviewFindings...), ciFindings...), DefaultMaxProvenanceFindings, DefaultMaxProvenanceFindingBytes)
		if containsReviewWaiverRequest(allFindings) || (activePR != nil && containsReviewWaiverRequest([]string{activePR.Body})) {
			row.FailureClass = FailureClassSecurityOrIrreversibleGate
		}

		// Check if ALL current failing evidence is covered by the union of reserved/consumed attempts
		// for this epoch and head (multi-attempt replay idempotency).
		if reservedKey, covered := findCoveringReservedActionKey(attempts, row.HeadSHA, unackedReviewIDs, ciFailed); covered {
			row.RoutingAction = EscalationActionNone
			row.ReasonCode = "already_reserved"
			row.ActionKey = reservedKey
			if row.ActionKey == "" {
				row.ActionKey = BuildEscalationActionKey(report.Repository, row.Issue, row.ActivePR, epochNum, maxInt(retriesUsed, 1), row.HeadSHA, EscalationActionCorrectiveRetry)
			}
			row.Provenance = buildEvaluatedProvenance(report.Repository, policy, row, epochNum, unackedReviewIDs, ciFailed, allFindings)
			continue
		}

		// Transient infra/quota CI failures route to retry_transient with 0 retries & 0 bounces consumed.
		if len(unackedReviewIDs) == 0 && len(ciFailed) == 0 && len(ciTransient) > 0 {
			row.FailureClass = FailureClassInfraOrQuotaTransient
			row.RoutingAction = EscalationActionRetryTransient
			row.ReasonCode = "transient_infra_or_quota_failure"
			if row.BounceCount == nil {
				row.BounceCount = intPtr(0)
			}
			row.ActionKey = BuildEscalationActionKey(report.Repository, row.Issue, row.ActivePR, epochNum, maxInt(retriesUsed, 1), row.HeadSHA, row.RoutingAction)
			row.Provenance = buildEvaluatedProvenance(report.Repository, policy, row, epochNum, nil, ciTransient, allFindings)
			continue
		}

		hasActiveFailure := len(unackedReviewIDs) > 0 || len(ciFailed) > 0 ||
			row.CurrentHeadStatus == HeadStatusChangesRequested ||
			row.CurrentHeadStatus == HeadStatusCIFailed

		if !hasActiveFailure {
			if row.RoutingAction == "" {
				row.RoutingAction = EscalationActionNone
				row.ReasonCode = "no_active_failure"
			}
			if row.Provenance != nil {
				row.Provenance.ReviewWaived = false
			}
			continue
		}

		// Determine effective failure class.
		if row.FailureClass == FailureClassNone {
			if len(unackedReviewIDs) > 0 {
				row.FailureClass = FailureClassImplementationDefect
			} else if len(ciFailed) > 0 {
				row.FailureClass = FailureClassCIOrTestDefect
				if row.CurrentHeadStatus == HeadStatusNone || row.CurrentHeadStatus == HeadStatusPendingReview {
					row.CurrentHeadStatus = HeadStatusCIFailed
				}
			}
		}

		// Financial/product ambiguity and security/irreversible gates escalate immediately on bounce 1.
		if row.FailureClass == FailureClassProductOrFinancialAmbiguity {
			row.RoutingAction = EscalationActionEscalateNeedsHuman
			row.ReasonCode = "product_or_financial_ambiguity_requires_human"
			row.ActionKey = BuildEscalationActionKey(report.Repository, row.Issue, row.ActivePR, epochNum, retriesUsed+1, row.HeadSHA, row.RoutingAction)
			row.Provenance = buildEvaluatedProvenance(report.Repository, policy, row, epochNum, unackedReviewIDs, ciFailed, allFindings)
			continue
		}
		if row.FailureClass == FailureClassSecurityOrIrreversibleGate {
			row.RoutingAction = EscalationActionEscalateNeedsHuman
			row.ReasonCode = "security_or_irreversible_gate_requires_human"
			row.ActionKey = BuildEscalationActionKey(report.Repository, row.Issue, row.ActivePR, epochNum, retriesUsed+1, row.HeadSHA, row.RoutingAction)
			row.Provenance = buildEvaluatedProvenance(report.Repository, policy, row, epochNum, unackedReviewIDs, ciFailed, allFindings)
			continue
		}

		// Count adjudication cycles & REMEDIATE grants in this epoch.
		remediateGrants := countRemediateReceipts(receipts)
		adjUsed := remediateGrants
		if hasEpoch && ep.AdjudicationCyclesUsed > adjUsed {
			adjUsed = ep.AdjudicationCyclesUsed
		}
		prLifecycles := len(row.SupersededPRs)
		if hasEpoch && ep.SupersededPRCountInEpoch > prLifecycles {
			prLifecycles = ep.SupersededPRCountInEpoch
		}

		nextAttempt := retriesUsed + 1
		grantedBonus := remediateGrants
		if grantedBonus > policy.MaxAdjudicationCycles {
			grantedBonus = policy.MaxAdjudicationCycles
		}
		maxAllowedWithGrants := policy.MaxCorrectiveRetries + grantedBonus

		switch {
		case prLifecycles >= policy.MaxPRLifecyclesPerEpoch && remediateGrants == 0:
			row.RoutingAction = EscalationActionRouteAdjudicator
			row.ReasonCode = "pr_lifecycle_ceiling_requires_adjudication"
		case nextAttempt <= policy.MaxCorrectiveRetries:
			row.RoutingAction = EscalationActionCorrectiveRetry
			row.ReasonCode = "bounded_corrective_retry"
		case nextAttempt <= maxAllowedWithGrants:
			row.RoutingAction = EscalationActionCorrectiveRetry
			row.ReasonCode = "post_adjudication_corrective_retry"
		case adjUsed < policy.MaxAdjudicationCycles:
			row.RoutingAction = EscalationActionRouteAdjudicator
			row.ReasonCode = "corrective_retry_budget_exhausted"
		default:
			row.RoutingAction = EscalationActionEscalateNeedsHuman
			row.ReasonCode = "escalation_budget_exhausted"
		}

		row.ActionKey = BuildEscalationActionKey(report.Repository, row.Issue, row.ActivePR, epochNum, nextAttempt, row.HeadSHA, row.RoutingAction)
		row.Provenance = buildEvaluatedProvenance(report.Repository, policy, row, epochNum, unackedReviewIDs, ciFailed, allFindings)
	}

	// Deterministic issue ordering.
	sort.Slice(report.Issues, func(i, j int) bool {
		return report.Issues[i].Issue < report.Issues[j].Issue
	})
	return report, nil
}

type targetKey struct {
	issue int
	pr    int
}

func indexControllerEpochs(export *ControllerObservationExport) map[targetKey]ControllerEpochObservation {
	out := make(map[targetKey]ControllerEpochObservation)
	if export == nil {
		return out
	}
	eps := append([]ControllerEpochObservation(nil), export.Epochs...)
	sort.Slice(eps, func(i, j int) bool {
		if eps[i].Issue != eps[j].Issue {
			return eps[i].Issue < eps[j].Issue
		}
		pi, pj := ptrIntVal(eps[i].PR), ptrIntVal(eps[j].PR)
		if pi != pj {
			return pi < pj
		}
		return eps[i].Epoch < eps[j].Epoch
	})
	for _, ep := range eps {
		k := targetKey{issue: ep.Issue, pr: ptrIntVal(ep.PR)}
		out[k] = ep
	}
	return out
}

func lookupControllerEpoch(m map[targetKey]ControllerEpochObservation, issue int, pr *int) (ControllerEpochObservation, bool) {
	if ep, ok := m[targetKey{issue: issue, pr: ptrIntVal(pr)}]; ok {
		return ep, true
	}
	if ep, ok := m[targetKey{issue: issue, pr: 0}]; ok {
		return ep, true
	}
	return ControllerEpochObservation{}, false
}

func indexControllerAttempts(export *ControllerObservationExport) map[targetKey][]ControllerConsumedAttempt {
	out := make(map[targetKey][]ControllerConsumedAttempt)
	if export == nil {
		return out
	}
	list := append([]ControllerConsumedAttempt(nil), export.ConsumedAttempts...)
	sort.Slice(list, func(i, j int) bool {
		if list[i].Issue != list[j].Issue {
			return list[i].Issue < list[j].Issue
		}
		if list[i].Epoch != list[j].Epoch {
			return list[i].Epoch < list[j].Epoch
		}
		if list[i].AttemptID != list[j].AttemptID {
			return list[i].AttemptID < list[j].AttemptID
		}
		return list[i].ActionKey < list[j].ActionKey
	})
	for _, a := range list {
		k := targetKey{issue: a.Issue, pr: ptrIntVal(a.PR)}
		out[k] = append(out[k], a)
	}
	return out
}

func lookupControllerAttempts(m map[targetKey][]ControllerConsumedAttempt, issue int, pr *int, epoch int) []ControllerConsumedAttempt {
	var out []ControllerConsumedAttempt
	for _, a := range m[targetKey{issue: issue, pr: ptrIntVal(pr)}] {
		if a.Epoch == epoch {
			out = append(out, a)
		}
	}
	return out
}

func indexControllerReceipts(export *ControllerObservationExport) map[targetKey][]ControllerDecisionReceipt {
	out := make(map[targetKey][]ControllerDecisionReceipt)
	if export == nil {
		return out
	}
	list := append([]ControllerDecisionReceipt(nil), export.DecisionReceipts...)
	sort.Slice(list, func(i, j int) bool {
		if list[i].Issue != list[j].Issue {
			return list[i].Issue < list[j].Issue
		}
		return list[i].ReceiptID < list[j].ReceiptID
	})
	for _, r := range list {
		k := targetKey{issue: r.Issue, pr: ptrIntVal(r.PR)}
		out[k] = append(out[k], r)
	}
	return out
}

func lookupControllerReceipts(m map[targetKey][]ControllerDecisionReceipt, issue int, pr *int, epoch int) []ControllerDecisionReceipt {
	var out []ControllerDecisionReceipt
	for _, r := range m[targetKey{issue: issue, pr: ptrIntVal(pr)}] {
		if r.ToEpoch == epoch || r.FromEpoch == epoch {
			out = append(out, r)
		}
	}
	return out
}

func detectContradictoryAttempts(attempts []ControllerConsumedAttempt) string {
	byID := make(map[string]ControllerConsumedAttempt)
	for _, a := range attempts {
		id := strings.TrimSpace(a.AttemptID)
		if id == "" {
			return "missing_attempt_id"
		}
		if prev, exists := byID[id]; exists {
			if prev.ActionKey != a.ActionKey || !strings.EqualFold(prev.HeadSHA, a.HeadSHA) {
				return "contradictory_attempt_correlation"
			}
		} else {
			byID[id] = a
		}
	}
	return ""
}

func countConsumedRetries(attempts []ControllerConsumedAttempt) int {
	seenRetryIDs := make(map[string]bool)
	for _, a := range attempts {
		if a.ConsumesRetry {
			seenRetryIDs[strings.TrimSpace(a.AttemptID)] = true
		}
	}
	return len(seenRetryIDs)
}

// findCoveringReservedActionKey builds the union of covered review IDs and CI
// (workflow_run_id, run_attempt) keys across all consumed attempts for the
// target epoch and head. When every unacknowledged failing item is covered, it
// returns the action_key of the attempt covering the newest evidence
// (deterministic by highest CI (run_id, run_attempt), then highest review_id,
// then lexicographic ActionKey—independent of AttemptID string order).
func findCoveringReservedActionKey(attempts []ControllerConsumedAttempt, headSHA string, reviewIDs []int64, ciFailed []CIAttemptEvidence) (string, bool) {
	if len(attempts) == 0 || (len(reviewIDs) == 0 && len(ciFailed) == 0) {
		return "", false
	}
	type ciKey struct {
		runID   int64
		attempt int
	}
	coveredReviews := make(map[int64]bool)
	coveredCI := make(map[ciKey]bool)
	var matching []ControllerConsumedAttempt

	normHead := strings.ToLower(strings.TrimSpace(headSHA))
	for _, a := range attempts {
		aHead := strings.ToLower(strings.TrimSpace(a.HeadSHA))
		if aHead != "" && normHead != "" && aHead != normHead {
			continue
		}
		matching = append(matching, a)
		for _, id := range a.ReviewIDs {
			coveredReviews[id] = true
		}
		for _, c := range a.CIAttempts {
			coveredCI[ciKey{runID: c.WorkflowRunID, attempt: c.RunAttempt}] = true
		}
	}
	for _, id := range reviewIDs {
		if !coveredReviews[id] {
			return "", false
		}
	}
	for _, c := range ciFailed {
		if !coveredCI[ciKey{runID: c.WorkflowRunID, attempt: c.RunAttempt}] {
			return "", false
		}
	}

	// Pick the attempt covering the newest evidence deterministically.
	bestKey := ""
	bestRunID := int64(-1)
	bestRunAttempt := -1
	bestRevID := int64(-1)
	for _, a := range matching {
		var maxRunID int64 = -1
		maxRunAttempt := -1
		for _, c := range a.CIAttempts {
			if c.WorkflowRunID > maxRunID || (c.WorkflowRunID == maxRunID && c.RunAttempt > maxRunAttempt) {
				maxRunID = c.WorkflowRunID
				maxRunAttempt = c.RunAttempt
			}
		}
		var maxRevID int64 = -1
		for _, id := range a.ReviewIDs {
			if id > maxRevID {
				maxRevID = id
			}
		}
		better := false
		switch {
		case maxRunID != bestRunID:
			better = maxRunID > bestRunID
		case maxRunAttempt != bestRunAttempt:
			better = maxRunAttempt > bestRunAttempt
		case maxRevID != bestRevID:
			better = maxRevID > bestRevID
		default:
			better = a.ActionKey > bestKey
		}
		if better {
			bestRunID = maxRunID
			bestRunAttempt = maxRunAttempt
			bestRevID = maxRevID
			bestKey = a.ActionKey
		}
	}
	return bestKey, true
}

func extractPRCheckRunEvidence(pr *PullRequest, ep ControllerEpochObservation) (failed []CIAttemptEvidence, transient []CIAttemptEvidence, findings []string) {
	if pr == nil {
		return nil, nil, nil
	}
	type ciKey struct {
		head    string
		runID   int64
		attempt int
	}
	acked := make(map[ciKey]bool, len(ep.AcknowledgedCIAttempts))
	for _, c := range ep.AcknowledgedCIAttempts {
		acked[ciKey{head: strings.ToLower(strings.TrimSpace(c.HeadSHA)), runID: c.WorkflowRunID, attempt: c.RunAttempt}] = true
	}
	seenFail := make(map[ciKey]bool)
	seenTrans := make(map[ciKey]bool)
	head := strings.ToLower(strings.TrimSpace(pr.HeadSHA))

	for _, cr := range pr.CheckRuns {
		conc := strings.ToLower(strings.TrimSpace(cr.Conclusion))
		if conc == "" || conc == "success" || conc == "neutral" || conc == "skipped" {
			continue
		}
		k := ciKey{head: head, runID: cr.WorkflowRunID, attempt: cr.RunAttempt}
		if acked[k] {
			continue
		}
		ev := CIAttemptEvidence{
			WorkflowRunID: cr.WorkflowRunID,
			RunAttempt:    cr.RunAttempt,
			HeadSHA:       pr.HeadSHA,
			JobName:       cr.Name,
			Conclusion:    conc,
		}
		if isTransientCheckRun(cr, conc) {
			if !seenTrans[k] {
				seenTrans[k] = true
				transient = append(transient, ev)
			}
			continue
		}
		if conc == "failure" || conc == "action_required" || conc == "startup_failure" {
			if !seenFail[k] {
				seenFail[k] = true
				failed = append(failed, ev)
			}
			findings = append(findings, fmt.Sprintf("CI job %q failed (run=%d attempt=%d)", cr.Name, cr.WorkflowRunID, cr.RunAttempt))
		}
	}
	sort.Slice(failed, func(i, j int) bool {
		if failed[i].WorkflowRunID != failed[j].WorkflowRunID {
			return failed[i].WorkflowRunID < failed[j].WorkflowRunID
		}
		return failed[i].RunAttempt < failed[j].RunAttempt
	})
	sort.Slice(transient, func(i, j int) bool {
		if transient[i].WorkflowRunID != transient[j].WorkflowRunID {
			return transient[i].WorkflowRunID < transient[j].WorkflowRunID
		}
		return transient[i].RunAttempt < transient[j].RunAttempt
	})
	return failed, transient, findings
}

func isTransientCheckRun(cr CheckRun, conc string) bool {
	if conc == "timed_out" || conc == "cancelled" {
		return true
	}
	low := strings.ToLower(cr.Name + " " + cr.Step)
	for _, tok := range []string{"quota", "rate_limit", "rate-limit", "runner_lost", "infra_transient", "transient"} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

func extractUnackedReviewEvidence(row *EscalationIssueRow, ep ControllerEpochObservation) ([]int64, []string) {
	acked := make(map[int64]bool, len(ep.AcknowledgedReviewIDs))
	for _, id := range ep.AcknowledgedReviewIDs {
		acked[id] = true
	}
	var ids []int64
	var findings []string
	for _, prRow := range row.PRs {
		if row.ActivePR != nil && prRow.PRNumber != *row.ActivePR {
			continue
		}
		for _, id := range prRow.CurrentHeadReviewIDs {
			if !acked[id] {
				ids = append(ids, id)
			}
		}
		findings = append(findings, prRow.ActionableFindings...)
	}
	return dedupeSortInt64(ids), findings
}

func containsReviewWaiverRequest(texts []string) bool {
	for _, t := range texts {
		low := strings.ToLower(t)
		if strings.Contains(low, "waive independent review") ||
			strings.Contains(low, "waive review") ||
			strings.Contains(low, "skip independent review") ||
			strings.Contains(low, "bypass review gate") {
			return true
		}
	}
	return false
}

func countRemediateReceipts(receipts []ControllerDecisionReceipt) int {
	n := 0
	for _, r := range receipts {
		k := strings.ToLower(strings.TrimSpace(r.Kind))
		if k == "adjudication_remediate" || k == "remediate" {
			n++
		}
	}
	return n
}

func buildEvaluatedProvenance(repo string, policy EscalationPolicy, row *EscalationIssueRow, epoch int, reviewIDs []int64, ciAttempts []CIAttemptEvidence, findings []string) *EscalationProvenance {
	if reviewIDs == nil {
		reviewIDs = []int64{}
	}
	if ciAttempts == nil {
		ciAttempts = []CIAttemptEvidence{}
	}
	return &EscalationProvenance{
		Schema:             FactoryEscalationSchemaV1,
		Repository:         repo,
		Issue:              row.Issue,
		PR:                 row.ActivePR,
		PRNumbers:          append([]int(nil), row.LinkedPRs...),
		HeadSHA:            row.HeadSHA,
		Epoch:              intPtr(epoch),
		PolicyVersion:      policy.PolicyVersion,
		FailureClass:       row.FailureClass,
		RoutingAction:      row.RoutingAction,
		ReasonCode:         row.ReasonCode,
		ActionKey:          row.ActionKey,
		ReviewIDs:          reviewIDs,
		CIAttempts:         ciAttempts,
		ActionableFindings: SanitizeActionableFindings(findings, DefaultMaxProvenanceFindings, DefaultMaxProvenanceFindingBytes),
		ReviewWaived:       false,
	}
}

func ptrIntVal(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
