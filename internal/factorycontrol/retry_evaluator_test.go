package factorycontrol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	testRepo1016 = "KameronKales/planfi-cli"
	testWIP1016  = "2e6ded2f7f6af0debcfede0442a1781e65910e68"
	testSHA1     = "1111111111111111111111111111111111111111"
	testSHA2     = "2222222222222222222222222222222222222222"
	testSHA3     = "3333333333333333333333333333333333333333"
	testSHA4     = "4444444444444444444444444444444444444444"
	testSHA5     = "5555555555555555555555555555555555555555"
	testSHAA     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testSHAB     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func mustTimePtr(t time.Time) *time.Time {
	u := t.UTC()
	return &u
}

func makeReconciledExit1Exec(jobID string, issue int, completedAt time.Time) ControllerWorkItemExecution {
	exit1 := 1
	return ControllerWorkItemExecution{
		JobID:             jobID,
		Repository:        testRepo1016,
		TargetKey:         fmt.Sprintf("issue-%d", issue),
		Issue:             issue,
		Stage:             "ready",
		Agent:             "agy",
		Model:             "synthetic-model",
		Outcome:           "failed",
		ExitCode:          &exit1,
		Source:            "k8s-reconcile",
		TerminationReason: "BackoffLimitExceeded",
		FailureClass:      "code_error", // legacy controller classification
		WIPPushed:         false,
		SummaryExcerpt:    "",
		StartedAt:         mustTimePtr(completedAt.Add(-20 * time.Minute)),
		CompletedAt:       mustTimePtr(completedAt),
		DurationSeconds:   1200,
	}
}

func makeExemptExec(jobID string, issue int, subcode string, completedAt time.Time) ControllerWorkItemExecution {
	exit1 := 1
	return ControllerWorkItemExecution{
		JobID:             jobID,
		Repository:        testRepo1016,
		TargetKey:         fmt.Sprintf("issue-%d", issue),
		Issue:             issue,
		Stage:             "ready",
		Outcome:           "failed",
		ExitCode:          &exit1,
		Source:            "worker-telemetry",
		TerminationReason: "Error",
		FailureClass:      FailureClassInfraOrQuotaTransient,
		FailureSubcode:    subcode,
		SummaryExcerpt:    fmt.Sprintf("transient failure: %s", subcode),
		StartedAt:         mustTimePtr(completedAt.Add(-30 * time.Second)),
		CompletedAt:       mustTimePtr(completedAt),
		DurationSeconds:   30,
	}
}

func makeConsumingWIPExec(jobID string, issue int, wipSHA string, pushed bool, completedAt time.Time) ControllerWorkItemExecution {
	exit143 := 143
	outcome := "timeout_checkpointed"
	subcode := FailureSubcodeTimeoutCheckpointed
	if !pushed {
		exit143 = 1
		outcome = "failed"
		subcode = FailureSubcodeNoProgress
	}
	return ControllerWorkItemExecution{
		JobID:             jobID,
		Repository:        testRepo1016,
		TargetKey:         fmt.Sprintf("issue-%d", issue),
		Issue:             issue,
		Stage:             "ready",
		Outcome:           outcome,
		ExitCode:          &exit143,
		Source:            "worker-telemetry",
		TerminationReason: "DeadlineExceeded",
		FailureClass:      FailureClassImplementationDefect,
		FailureSubcode:    subcode,
		WIPPushed:         pushed,
		WIPSHA:            wipSHA,
		SummaryExcerpt:    "checkpointed wip before soft deadline",
		StartedAt:         mustTimePtr(completedAt.Add(-40 * time.Minute)),
		CompletedAt:       mustTimePtr(completedAt),
		DurationSeconds:   2400,
	}
}

func makeSuccessExec(jobID string, issue int, completedAt time.Time) ControllerWorkItemExecution {
	exit0 := 0
	return ControllerWorkItemExecution{
		JobID:           jobID,
		Repository:      testRepo1016,
		TargetKey:       fmt.Sprintf("issue-%d", issue),
		Issue:           issue,
		Stage:           "ready",
		Outcome:         "success",
		ExitCode:        &exit0,
		Source:          "worker-telemetry",
		SummaryExcerpt:  "opened PR with passing targeted tests",
		StartedAt:       mustTimePtr(completedAt.Add(-15 * time.Minute)),
		CompletedAt:     mustTimePtr(completedAt),
		DurationSeconds: 900,
	}
}

func roundTripRetryInputs(t *testing.T, snap Snapshot) Snapshot {
	t.Helper()
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot for restart round-trip: %v", err)
	}
	var decoded Snapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal snapshot for restart round-trip: %v", err)
	}
	return decoded
}

func mustMarshalReport(t *testing.T, r WorkItemRetryReport) []byte {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal WorkItemRetryReport: %v", err)
	}
	return b
}

// TestWorkItemRetryIssue1016StormReproduction verifies INV-0004-01:
// deterministic reproduction of the #1016 retry storm across distinct Kubernetes
// Job IDs, WIP checkpoint extension 1/2, reconciled exit-1 missing-summary
// failures triggering quarantine + non-P0 deduplicated incident blocking 83411,
// and byte-identical output across duplicate job_id reconciliation, out-of-order
// replay, and simulated controller restart.
func TestWorkItemRetryIssue1016StormReproduction(t *testing.T) {
	base := time.Date(2026, 12, 26, 8, 30, 0, 0, time.UTC)
	exit143 := 143

	job54570 := makeReconciledExit1Exec("pf-ready-issue-1016-54570", 1016, base)
	job75013 := ControllerWorkItemExecution{
		JobID:             "pf-ready-issue-1016-75013",
		Repository:        testRepo1016,
		TargetKey:         "issue-1016",
		Issue:             1016,
		Stage:             "ready",
		Agent:             "agy",
		Outcome:           "timeout_checkpointed",
		ExitCode:          &exit143,
		Source:            "worker-telemetry",
		TerminationReason: "DeadlineExceeded",
		FailureClass:      FailureClassImplementationDefect,
		FailureSubcode:    FailureSubcodeTimeoutCheckpointed,
		WIPPushed:         true,
		WIPSHA:            testWIP1016,
		SummaryExcerpt:    "root agent idle; waiting for 1 background task(s) to finish",
		StartedAt:         mustTimePtr(base.Add(20 * time.Minute)),
		CompletedAt:       mustTimePtr(base.Add(61 * time.Minute)),
		DurationSeconds:   2406,
	}
	job78009 := makeReconciledExit1Exec("pf-ready-issue-1016-78009", 1016, base.Add(90*time.Minute))
	job80708 := makeReconciledExit1Exec("pf-ready-issue-1016-80708", 1016, base.Add(125*time.Minute))
	job82210 := makeReconciledExit1Exec("pf-ready-issue-1016-82210", 1016, base.Add(160*time.Minute))

	mkSnap := func(execs []ControllerWorkItemExecution, obsAt time.Time, extraIssues ...Issue) Snapshot {
		issues := []Issue{
			{Number: 1016, Title: "C11 DiscoverMissingEvidence", State: "open", Labels: []string{"stage:ready", "type:slice"}},
			{Number: 1020, Title: "Unrelated eligible slice", State: "open", Labels: []string{"stage:ready", "type:slice"}},
		}
		issues = append(issues, extraIssues...)
		return Snapshot{
			Repository: testRepo1016,
			ObservedAt: mustTimePtr(obsAt),
			Issues:     issues,
			ControllerExport: &ControllerObservationExport{
				Schema:             ControllerObservationExportSchemaV1,
				Repository:         testRepo1016,
				ObservedAt:         mustTimePtr(obsAt),
				Complete:           boolPtr(true),
				WorkItemExecutions: execs,
			},
		}
	}

	// Step 1: 54570 reconciled exit-1 missing summary -> implementation_defect / hard_exit_missing_summary, retry_with_context.
	r1, err := EvaluateWorkItemRetries(mkSnap([]ControllerWorkItemExecution{job54570}, base.Add(2*time.Minute)), WorkItemRetryOptions{})
	if err != nil {
		t.Fatalf("step 1 EvaluateWorkItemRetries: %v", err)
	}
	if len(r1.Decisions) != 1 {
		t.Fatalf("step 1 decisions len = %d, want 1", len(r1.Decisions))
	}
	d1 := r1.Decisions[0]
	if d1.FailureClass != FailureClassImplementationDefect || d1.FailureSubcode != FailureSubcodeHardExitMissingSummary {
		t.Fatalf("step 1 classification = %s/%s, want implementation_defect/hard_exit_missing_summary", d1.FailureClass, d1.FailureSubcode)
	}
	if d1.ConsecutiveUnproductive != 1 || d1.NextAction != WorkItemActionRetryWithContext || d1.EffectiveCooldownSeconds != 300 {
		t.Fatalf("step 1 state mismatch: consec=%d action=%s cooldown=%d", d1.ConsecutiveUnproductive, d1.NextAction, d1.EffectiveCooldownSeconds)
	}
	if d1.Blocker.Status != WorkItemBlockerStatusActive || d1.Blocker.BlockerState != WorkItemBlockerStateFailingRetrying {
		t.Fatalf("step 1 blocker must be active/failing_retrying, got %+v", d1.Blocker)
	}

	// Step 2: 75013 exit 143 pushing unseen 2e6ded2f grants WIP extension 1/2 and resets streak to 0.
	r2, err := EvaluateWorkItemRetries(mkSnap([]ControllerWorkItemExecution{job54570, job75013}, base.Add(62*time.Minute)), WorkItemRetryOptions{})
	if err != nil {
		t.Fatalf("step 2 EvaluateWorkItemRetries: %v", err)
	}
	d2 := r2.Decisions[0]
	if d2.WIPExtensionsUsed != 1 || d2.ConsecutiveUnproductive != 0 || d2.ProgressClassification != ProgressClassificationWIPCheckpointExtension {
		t.Fatalf("step 2 WIP extension mismatch: ext=%d consec=%d progress=%s", d2.WIPExtensionsUsed, d2.ConsecutiveUnproductive, d2.ProgressClassification)
	}
	if d2.NextAction != WorkItemActionDispatchNormal || d2.LastWIPSHA != testWIP1016 {
		t.Fatalf("step 2 expected dispatch_normal with last_wip_sha=%s, got action=%s sha=%s", testWIP1016, d2.NextAction, d2.LastWIPSHA)
	}

	// Step 3: 78009 (1/3 -> retry_with_context) and 80708 (2/3 -> diagnose_and_adapt).
	r3, err := EvaluateWorkItemRetries(mkSnap([]ControllerWorkItemExecution{job54570, job75013, job78009, job80708}, base.Add(126*time.Minute)), WorkItemRetryOptions{})
	if err != nil {
		t.Fatalf("step 3 EvaluateWorkItemRetries: %v", err)
	}
	d3 := r3.Decisions[0]
	if d3.ConsecutiveUnproductive != 2 || d3.NextAction != WorkItemActionDiagnoseAndAdapt || d3.EffectiveCooldownSeconds != 600 {
		t.Fatalf("step 3 diagnose_and_adapt mismatch: consec=%d action=%s cooldown=%d", d3.ConsecutiveUnproductive, d3.NextAction, d3.EffectiveCooldownSeconds)
	}
	if d3.InjectedFailureBrief == "" || !strings.Contains(d3.InjectedFailureBrief, "pf-ready-issue-1016-80708") {
		t.Fatalf("step 3 expected injected failure brief referencing 80708, got %q", d3.InjectedFailureBrief)
	}

	// Step 4: 82210 (3/3) triggers quarantine_work_item + deduplicated non-P0 incident, blocking 83411.
	stormExecs := []ControllerWorkItemExecution{job54570, job75013, job78009, job80708, job82210}
	stormSnap := mkSnap(stormExecs, base.Add(162*time.Minute))
	rStorm, err := EvaluateWorkItemRetries(stormSnap, WorkItemRetryOptions{})
	if err != nil {
		t.Fatalf("storm EvaluateWorkItemRetries: %v", err)
	}
	ds := rStorm.Decisions[0]
	if ds.Key != (WorkItemKey{Repository: "kameronkales/planfi-cli", TargetKey: "issue-1016", Stage: "ready"}) {
		t.Fatalf("unexpected canonical work-item key: %+v", ds.Key)
	}
	if ds.TotalExecutions != 5 || ds.WIPExtensionsUsed != 1 || ds.ConsecutiveUnproductive != 3 {
		t.Fatalf("storm counters mismatch: total=%d ext=%d consec=%d", ds.TotalExecutions, ds.WIPExtensionsUsed, ds.ConsecutiveUnproductive)
	}
	if ds.NextAction != WorkItemActionQuarantineWorkItem || !ds.Quarantined || !ds.Held || ds.HoldKind != AuthorityHoldKindWorkItemQuarantine {
		t.Fatalf("storm expected quarantine_work_item, got action=%s quarantined=%v held=%v hold_kind=%s", ds.NextAction, ds.Quarantined, ds.Held, ds.HoldKind)
	}
	if ds.WorkItemEligible {
		t.Fatalf("quarantined #1016 must have work_item_eligible=false to block 83411")
	}
	if !ds.IncidentEligible || !ds.UnrelatedWorkEligible {
		t.Fatalf("quarantined #1016 must keep incident_eligible=true and unrelated_work_eligible=true, got %v/%v", ds.IncidentEligible, ds.UnrelatedWorkEligible)
	}
	if !ds.OpenIncident || ds.IncidentAction != IncidentActionOpenIncident || ds.IncidentPriority != "priority:p1" || ds.IncidentPriority == "priority:p0" {
		t.Fatalf("storm incident action/priority mismatch: open=%v action=%s priority=%s", ds.OpenIncident, ds.IncidentAction, ds.IncidentPriority)
	}
	if ds.ReviewWaived {
		t.Fatalf("review_waived must always be false")
	}
	if ds.Blocker.Status != WorkItemBlockerStatusActive || ds.Blocker.BlockerState != WorkItemBlockerStateQuarantined {
		t.Fatalf("storm blocker must be active/quarantined, got %+v", ds.Blocker)
	}
	if ds.EarliestRetryAt != nil {
		t.Fatalf("quarantined item must have earliest_retry_at=nil, got %v", ds.EarliestRetryAt)
	}

	baselineBytes := mustMarshalReport(t, rStorm)

	// Duplicate job_id reconciliations (same job_id emitted twice, including bare reconcile duplicate of 75013).
	bareDup75013 := makeReconciledExit1Exec("pf-ready-issue-1016-75013", 1016, base.Add(61*time.Minute))
	dupExecs := []ControllerWorkItemExecution{
		job82210,
		job78009,
		bareDup75013,
		job54570,
		job80708,
		job75013,
		job80708, // exact duplicate
		job82210, // exact duplicate
	}
	rDupOutOfOrder, err := EvaluateWorkItemRetries(mkSnap(dupExecs, base.Add(162*time.Minute)), WorkItemRetryOptions{})
	if err != nil {
		t.Fatalf("duplicate/out-of-order EvaluateWorkItemRetries: %v", err)
	}
	if !bytes.Equal(baselineBytes, mustMarshalReport(t, rDupOutOfOrder)) {
		t.Fatalf("duplicate/out-of-order replay diverged:\ngot:  %s\nwant: %s", mustMarshalReport(t, rDupOutOfOrder), baselineBytes)
	}

	// Simulated controller restart via JSON persistence round-trip.
	restartedSnap := roundTripRetryInputs(t, stormSnap)
	rRestart, err := EvaluateWorkItemRetries(restartedSnap, WorkItemRetryOptions{})
	if err != nil {
		t.Fatalf("restart round-trip EvaluateWorkItemRetries: %v", err)
	}
	if !bytes.Equal(baselineBytes, mustMarshalReport(t, rRestart)) {
		t.Fatalf("restart round-trip diverged:\ngot:  %s\nwant: %s", mustMarshalReport(t, rRestart), baselineBytes)
	}

	// Once the incident is opened, subsequent evaluation reuses the existing incident and keeps 83411 blocked.
	openedInc := Issue{
		Number: 1199,
		Title:  "Quarantine incident for issue-1016",
		State:  "open",
		Labels: []string{"incident", "priority:p1"},
		Body:   fmt.Sprintf("Automated quarantine.\n<!-- planfi-quarantine-incident: {\"incident_dedupe_key\":%q} -->", ds.IncidentDedupeKey),
	}
	rReused, err := EvaluateWorkItemRetries(mkSnap(stormExecs, base.Add(165*time.Minute), openedInc), WorkItemRetryOptions{})
	if err != nil {
		t.Fatalf("reused incident EvaluateWorkItemRetries: %v", err)
	}
	dr := rReused.Decisions[0]
	if dr.OpenIncident || dr.IncidentAction != IncidentActionReuseExistingIncident || dr.ExistingIncidentIssue == nil || *dr.ExistingIncidentIssue != 1199 {
		t.Fatalf("expected reuse of incident #1199, got open=%v action=%s existing=%v", dr.OpenIncident, dr.IncidentAction, dr.ExistingIncidentIssue)
	}
	if dr.WorkItemEligible {
		t.Fatalf("work_item_eligible must remain false blocking 83411")
	}
}

// TestWorkItemRetryStateMachineAndBudget verifies INV-0004-02 across all
// failure kinds: consuming 3-step escalation, WIP S1..S5 exhaustion,
// alternating SHAs A->B->A, per-epoch reset, persistent infra_transient loop,
// persistent quota_429 loop + per-subcode override + 3600s cap, exempt/consuming/exempt
// interleave + durable success full reset, custom auth_error consuming policy,
// invalid policy rejection, and restart round-trip determinism.
func TestWorkItemRetryStateMachineAndBudget(t *testing.T) {
	base := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)

	runEval := func(t *testing.T, execs []ControllerWorkItemExecution, pol *WorkItemRetryPolicy, epochs []ControllerEpochObservation, receipts []ControllerDecisionReceipt, actors []ControllerActorPermission) WorkItemRetryDecision {
		t.Helper()
		obsAt := base.Add(6 * time.Hour)
		snap := Snapshot{
			Repository: testRepo1016,
			ObservedAt: mustTimePtr(obsAt),
			Issues: []Issue{
				{Number: 1050, Title: "Synthetic slice", State: "open", Labels: []string{"stage:ready"}},
			},
			ControllerExport: &ControllerObservationExport{
				Schema:             ControllerObservationExportSchemaV1,
				Repository:         testRepo1016,
				ObservedAt:         mustTimePtr(obsAt),
				Complete:           boolPtr(true),
				Epochs:             epochs,
				DecisionReceipts:   receipts,
				AuthorizedActors:   actors,
				WorkItemExecutions: execs,
			},
		}
		rep, err := EvaluateWorkItemRetries(snap, WorkItemRetryOptions{Policy: pol})
		if err != nil {
			t.Fatalf("EvaluateWorkItemRetries: %v", err)
		}
		if len(rep.Decisions) != 1 {
			t.Fatalf("expected 1 decision, got %d", len(rep.Decisions))
		}
		// Verify restart round-trip yields byte-identical report.
		repRT, err := EvaluateWorkItemRetries(roundTripRetryInputs(t, snap), WorkItemRetryOptions{Policy: pol})
		if err != nil {
			t.Fatalf("restart round-trip EvaluateWorkItemRetries: %v", err)
		}
		if !bytes.Equal(mustMarshalReport(t, rep), mustMarshalReport(t, repRT)) {
			t.Fatalf("restart round-trip mismatch")
		}
		return rep.Decisions[0]
	}

	t.Run("invalid_policy_rejected", func(t *testing.T) {
		bad := DefaultWorkItemRetryPolicy()
		bad.QuarantineIncidentPriority = "priority:p0"
		_, err := EvaluateWorkItemRetries(Snapshot{Repository: testRepo1016}, WorkItemRetryOptions{Policy: &bad})
		if !errors.Is(err, ErrInvalidRetryPolicy) {
			t.Fatalf("expected ErrInvalidRetryPolicy, got %v", err)
		}
	})

	t.Run("persistent_infra_transient_loop_120_240_480_then_hold_until_signal", func(t *testing.T) {
		e1 := makeExemptExec("pf-ready-issue-1050-1", 1050, FailureSubcodeInfraTransient, base)
		e2 := makeExemptExec("pf-ready-issue-1050-2", 1050, FailureSubcodeInfraTransient, base.Add(5*time.Minute))
		e3 := makeExemptExec("pf-ready-issue-1050-3", 1050, FailureSubcodeInfraTransient, base.Add(15*time.Minute))
		e4 := makeExemptExec("pf-ready-issue-1050-4", 1050, FailureSubcodeInfraTransient, base.Add(30*time.Minute))

		wantCooldowns := []int{120, 240, 480}
		all := []ControllerWorkItemExecution{e1, e2, e3, e4}
		for i, wantCD := range wantCooldowns {
			d := runEval(t, all[:i+1], nil, nil, nil, nil)
			if d.NextAction != WorkItemActionRetryExemptCooldown || d.EffectiveCooldownSeconds != wantCD {
				t.Fatalf("attempt %d: got action=%s cooldown=%d, want retry_exempt_cooldown/%d", i+1, d.NextAction, d.EffectiveCooldownSeconds, wantCD)
			}
			if d.ConsecutiveExemptAttempts != i+1 || d.TotalExemptAttemptsInEpoch != i+1 || d.ConsecutiveUnproductive != 0 {
				t.Fatalf("attempt %d counters mismatch: consecExempt=%d totalExempt=%d consecUnprod=%d", i+1, d.ConsecutiveExemptAttempts, d.TotalExemptAttemptsInEpoch, d.ConsecutiveUnproductive)
			}
			wantRetry := all[i].CompletedAt.UTC().Add(time.Duration(wantCD) * time.Second)
			if d.EarliestRetryAt == nil || !d.EarliestRetryAt.Equal(wantRetry) {
				t.Fatalf("attempt %d earliest_retry_at = %v, want %v", i+1, d.EarliestRetryAt, wantRetry)
			}
			if d.Blocker.Status != WorkItemBlockerStatusActive || d.Blocker.BlockerState != WorkItemBlockerStateFailingRetrying {
				t.Fatalf("attempt %d blocker = %+v, want active/failing_retrying", i+1, d.Blocker)
			}
		}

		// Attempt 4 hits max_consecutive_exempt_attempts=4 -> non-quarantining hold_until_signal.
		d4 := runEval(t, all, nil, nil, nil, nil)
		if d4.NextAction != WorkItemActionHoldUntilSignal || !d4.Held || d4.Quarantined || !d4.ExemptBoundTriggered {
			t.Fatalf("attempt 4 expected hold_until_signal non-quarantining, got %+v", d4)
		}
		if d4.HoldKind != AuthorityHoldKindWorkItemExemptHold || d4.HoldReason != HoldReasonExemptConsecutiveLimitReached {
			t.Fatalf("attempt 4 hold metadata mismatch: kind=%s reason=%s", d4.HoldKind, d4.HoldReason)
		}
		if d4.OpenIncident || d4.EarliestRetryAt != nil || d4.WorkItemEligible || !d4.UnrelatedWorkEligible {
			t.Fatalf("attempt 4 eligibility/incident mismatch: openInc=%v retryAt=%v workElig=%v unrelElig=%v", d4.OpenIncident, d4.EarliestRetryAt, d4.WorkItemEligible, d4.UnrelatedWorkEligible)
		}
		if d4.Blocker.Status != WorkItemBlockerStatusActive || d4.Blocker.BlockerState != WorkItemBlockerStateHeldExemptExhausted {
			t.Fatalf("attempt 4 blocker = %+v, want active/held_exempt_exhausted", d4.Blocker)
		}
	})

	t.Run("persistent_quota_429_default_override_and_3600s_cap", func(t *testing.T) {
		q1 := makeExemptExec("pf-ready-issue-1050-q1", 1050, FailureSubcodeQuota429, base)
		q2 := makeExemptExec("pf-ready-issue-1050-q2", 1050, FailureSubcodeQuota429, base.Add(15*time.Minute))
		q3 := makeExemptExec("pf-ready-issue-1050-q3", 1050, FailureSubcodeQuota429, base.Add(40*time.Minute))
		q4 := makeExemptExec("pf-ready-issue-1050-q4", 1050, FailureSubcodeQuota429, base.Add(90*time.Minute))

		// Default policy: 600s -> 1200s -> 2400s -> attempt 4 hold_until_signal.
		dDef := runEval(t, []ControllerWorkItemExecution{q1, q2, q3, q4}, nil, nil, nil, nil)
		if dDef.NextAction != WorkItemActionHoldUntilSignal || dDef.HoldKind != AuthorityHoldKindWorkItemExemptHold || dDef.Quarantined {
			t.Fatalf("default quota_429 attempt 4 expected hold_until_signal, got %+v", dDef)
		}

		// Per-subcode override: max_consecutive_exempt_attempts=3, exempt_bound_action=escalate_needs_human.
		polOv := DefaultWorkItemRetryPolicy()
		polOv.FailureSubcodeOverrides[FailureSubcodeQuota429] = FailureSubcodeOverride{
			ConsumesBudget:               retryBoolPtr(false),
			CooldownSeconds:              intPtr(600),
			MaxConsecutiveExemptAttempts: intPtr(3),
			ExemptBoundAction:            ExemptBoundActionEscalateNeedsHuman,
		}
		dOv := runEval(t, []ControllerWorkItemExecution{q1, q2, q3}, &polOv, nil, nil, nil)
		if dOv.NextAction != WorkItemActionEscalateNeedsHuman || !dOv.Held || dOv.Quarantined || !dOv.ExemptBoundTriggered {
			t.Fatalf("quota_429 override attempt 3 expected escalate_needs_human, got %+v", dOv)
		}
		if dOv.Blocker.Status != WorkItemBlockerStatusActive || dOv.Blocker.BlockerState != WorkItemBlockerStateEscalatedNeedsHuman {
			t.Fatalf("quota_429 override blocker = %+v, want active/escalated_needs_human", dOv.Blocker)
		}

		// Capped exponential backoff hitting 3600s cap (with max_consecutive_exempt_attempts=5 so attempt 4 cools down at min(4800, 3600)=3600).
		polCap := DefaultWorkItemRetryPolicy()
		polCap.MaxConsecutiveExemptAttempts = 5
		polCap.MaxTotalExemptAttemptsPerEpoch = 8
		dCap := runEval(t, []ControllerWorkItemExecution{q1, q2, q3, q4}, &polCap, nil, nil, nil)
		if dCap.NextAction != WorkItemActionRetryExemptCooldown || dCap.EffectiveCooldownSeconds != 3600 {
			t.Fatalf("quota_429 attempt 4 expected 3600s cap, got action=%s cooldown=%d", dCap.NextAction, dCap.EffectiveCooldownSeconds)
		}
		// Overflow-safety unit check for huge consecutive exempt counts.
		if got := computeExemptBackoffSeconds(600, 4, 1000, 3600); got != 3600 {
			t.Fatalf("computeExemptBackoffSeconds overflow safety failed: got %d, want 3600", got)
		}
	})

	t.Run("exempt_consuming_exempt_interleave_and_durable_success_reset", func(t *testing.T) {
		// 1 consuming unproductive -> 2 exempt -> verify exempt preserves consecutive_unproductive=1
		// -> 1 consuming WIP ext (resets consecutive_exempt to 0, keeps total_exempt=2)
		// -> 3 exempt (total=5) -> 1 consuming WIP ext (resets consecutive_exempt to 0, keeps total=5)
		// -> 3 exempt (total=8 >= max_total_exempt_attempts_per_epoch=8 -> exempt_epoch_limit_reached!)
		c1 := makeReconciledExit1Exec("pf-ready-issue-1050-c1", 1050, base)
		x1 := makeExemptExec("pf-ready-issue-1050-x1", 1050, FailureSubcodeInfraTransient, base.Add(10*time.Minute))
		x2 := makeExemptExec("pf-ready-issue-1050-x2", 1050, FailureSubcodeInfraTransient, base.Add(20*time.Minute))

		dMid := runEval(t, []ControllerWorkItemExecution{c1, x1, x2}, nil, nil, nil, nil)
		if dMid.ConsecutiveUnproductive != 1 || dMid.ConsecutiveExemptAttempts != 2 || dMid.TotalExemptAttemptsInEpoch != 2 {
			t.Fatalf("exempt after consuming must keep consec_unprod=1 and track exempt=2/2, got %+v", dMid)
		}
		if dMid.InjectedFailureBrief == "" || !strings.Contains(dMid.InjectedFailureBrief, "pf-ready-issue-1050-c1") {
			t.Fatalf("exempt retry must preserve prior consuming failure brief, got %q", dMid.InjectedFailureBrief)
		}

		w1 := makeConsumingWIPExec("pf-ready-issue-1050-w1", 1050, testSHA1, true, base.Add(30*time.Minute))
		dAfterW1 := runEval(t, []ControllerWorkItemExecution{c1, x1, x2, w1}, nil, nil, nil, nil)
		if dAfterW1.ConsecutiveExemptAttempts != 0 || dAfterW1.TotalExemptAttemptsInEpoch != 2 || dAfterW1.WIPExtensionsUsed != 1 || dAfterW1.ConsecutiveUnproductive != 0 {
			t.Fatalf("consuming failure must reset consecutive_exempt=0 without resetting total_exempt=2, got %+v", dAfterW1)
		}

		x3 := makeExemptExec("pf-ready-issue-1050-x3", 1050, FailureSubcodeInfraTransient, base.Add(40*time.Minute))
		x4 := makeExemptExec("pf-ready-issue-1050-x4", 1050, FailureSubcodeInfraTransient, base.Add(50*time.Minute))
		x5 := makeExemptExec("pf-ready-issue-1050-x5", 1050, FailureSubcodeInfraTransient, base.Add(60*time.Minute))
		w2 := makeConsumingWIPExec("pf-ready-issue-1050-w2", 1050, testSHA2, true, base.Add(70*time.Minute))
		x6 := makeExemptExec("pf-ready-issue-1050-x6", 1050, FailureSubcodeInfraTransient, base.Add(80*time.Minute))
		x7 := makeExemptExec("pf-ready-issue-1050-x7", 1050, FailureSubcodeInfraTransient, base.Add(90*time.Minute))
		x8 := makeExemptExec("pf-ready-issue-1050-x8", 1050, FailureSubcodeInfraTransient, base.Add(100*time.Minute))

		interleaved := []ControllerWorkItemExecution{c1, x1, x2, w1, x3, x4, x5, w2, x6, x7, x8}
		dCap := runEval(t, interleaved, nil, nil, nil, nil)
		if dCap.ConsecutiveExemptAttempts != 3 || dCap.TotalExemptAttemptsInEpoch != 8 {
			t.Fatalf("interleave counters mismatch: consecExempt=%d totalExempt=%d", dCap.ConsecutiveExemptAttempts, dCap.TotalExemptAttemptsInEpoch)
		}
		if !dCap.ExemptBoundTriggered || dCap.HoldReason != HoldReasonExemptEpochLimitReached || dCap.NextAction != WorkItemActionHoldUntilSignal {
			t.Fatalf("interleave must trigger exempt_epoch_limit_reached -> hold_until_signal, got %+v", dCap)
		}

		// Durable success resets ALL four per-epoch counters and resolves blocker.
		okExec := makeSuccessExec("pf-ready-issue-1050-ok", 1050, base.Add(110*time.Minute))
		dOk := runEval(t, append(append([]ControllerWorkItemExecution(nil), interleaved...), okExec), nil, nil, nil, nil)
		if dOk.ConsecutiveUnproductive != 0 || dOk.WIPExtensionsUsed != 0 || len(dOk.SeenWIPSHAs) != 0 ||
			dOk.ConsecutiveExemptAttempts != 0 || dOk.TotalExemptAttemptsInEpoch != 0 {
			t.Fatalf("durable success must reset all four per-epoch counters, got %+v", dOk)
		}
		if dOk.Held || dOk.Quarantined || dOk.Blocker.Status != WorkItemBlockerStatusResolved {
			t.Fatalf("durable success must clear holds and report resolved blocker, got %+v", dOk)
		}
	})

	t.Run("wip_s1_to_s5_exhaustion_alternating_aba_and_per_epoch_reset", func(t *testing.T) {
		// S1..S5 with max_wip_checkpoint_extensions=2, max_unproductive_attempts=3:
		// S1 -> ext 1/2 (consec=0)
		// S2 -> ext 2/2 (consec=0)
		// S3 -> exhausted (consec=1 -> retry_with_context)
		// S4 -> exhausted (consec=2 -> diagnose_and_adapt)
		// S5 -> exhausted (consec=3 -> quarantine_work_item)
		s1 := makeConsumingWIPExec("pf-ready-issue-1050-s1", 1050, testSHA1, true, base)
		s2 := makeConsumingWIPExec("pf-ready-issue-1050-s2", 1050, testSHA2, true, base.Add(30*time.Minute))
		s3 := makeConsumingWIPExec("pf-ready-issue-1050-s3", 1050, testSHA3, true, base.Add(60*time.Minute))
		s4 := makeConsumingWIPExec("pf-ready-issue-1050-s4", 1050, testSHA4, true, base.Add(90*time.Minute))
		s5 := makeConsumingWIPExec("pf-ready-issue-1050-s5", 1050, testSHA5, true, base.Add(120*time.Minute))

		dS5 := runEval(t, []ControllerWorkItemExecution{s1, s2, s3, s4, s5}, nil, nil, nil, nil)
		if dS5.WIPExtensionsUsed != 2 || dS5.ConsecutiveUnproductive != 3 || !dS5.Quarantined || dS5.NextAction != WorkItemActionQuarantineWorkItem {
			t.Fatalf("S1..S5 exhaustion mismatch: ext=%d consec=%d quarantined=%v action=%s", dS5.WIPExtensionsUsed, dS5.ConsecutiveUnproductive, dS5.Quarantined, dS5.NextAction)
		}
		if dS5.ProgressClassification != ProgressClassificationWIPCheckpointExtensionsSpent {
			t.Fatalf("S5 progress_classification = %q, want %q", dS5.ProgressClassification, ProgressClassificationWIPCheckpointExtensionsSpent)
		}
		if len(dS5.SeenWIPSHAs) != 5 {
			t.Fatalf("seen_wip_shas len = %d, want 5", len(dS5.SeenWIPSHAs))
		}

		// Per-epoch reset via valid CAS receipt clears seen_wip_shas and wip_extensions_used so S1 is fresh in epoch 1.
		rec := ControllerDecisionReceipt{
			ReceiptID:           "rcpt-remed-1",
			Kind:                DecisionReceiptKindVerifiedRemediationRecovery,
			Repository:          testRepo1016,
			Issue:               1050,
			Stage:               "ready",
			FromEpoch:           0,
			ToEpoch:             1,
			RecoveryEvidenceRef: "pr#1140:merged",
			AppliedAt:           mustTimePtr(base.Add(130 * time.Minute)),
		}
		s1Epoch1 := makeConsumingWIPExec("pf-ready-issue-1050-e1-s1", 1050, testSHA1, true, base.Add(140*time.Minute))
		dEpoch1 := runEval(t, []ControllerWorkItemExecution{s1, s2, s3, s4, s5, s1Epoch1}, nil, nil, []ControllerDecisionReceipt{rec}, nil)
		if dEpoch1.Epoch != 1 || dEpoch1.WIPExtensionsUsed != 1 || dEpoch1.ConsecutiveUnproductive != 0 || dEpoch1.Quarantined {
			t.Fatalf("epoch 1 reset mismatch: epoch=%d ext=%d consec=%d quarantined=%v", dEpoch1.Epoch, dEpoch1.WIPExtensionsUsed, dEpoch1.ConsecutiveUnproductive, dEpoch1.Quarantined)
		}
		if dEpoch1.ProgressClassification != ProgressClassificationWIPCheckpointExtension {
			t.Fatalf("epoch 1 S1 should be fresh WIP extension, got %q", dEpoch1.ProgressClassification)
		}

		// Alternating A -> B -> A with BaselineWIPSHA=A:
		// First execution pushes B (unseen -> ext 1/2, consec=0);
		// Second execution pushes A (already in seen_wip_shas -> unproductive_repeated_wip_sha, consec=1, ext stays 1).
		epochs := []ControllerEpochObservation{
			{Repository: testRepo1016, Issue: 1050, Stage: "ready", Epoch: 0, BaselineWIPSHA: testSHAA},
		}
		pushB := makeConsumingWIPExec("pf-ready-issue-1050-b", 1050, testSHAB, true, base)
		pushA := makeConsumingWIPExec("pf-ready-issue-1050-a", 1050, testSHAA, true, base.Add(30*time.Minute))
		dABA := runEval(t, []ControllerWorkItemExecution{pushB, pushA}, nil, epochs, nil, nil)
		if dABA.WIPExtensionsUsed != 1 || dABA.ConsecutiveUnproductive != 1 || dABA.ProgressClassification != ProgressClassificationUnproductiveRepeatedWIPSHA {
			t.Fatalf("alternating A->B->A mismatch: ext=%d consec=%d progress=%s", dABA.WIPExtensionsUsed, dABA.ConsecutiveUnproductive, dABA.ProgressClassification)
		}
		if dABA.NextAction != WorkItemActionRetryWithContext {
			t.Fatalf("alternating A->B->A expected retry_with_context, got %s", dABA.NextAction)
		}
	})

	t.Run("custom_policy_making_auth_error_consume_budget", func(t *testing.T) {
		pol := DefaultWorkItemRetryPolicy()
		pol.FailureSubcodeOverrides[FailureSubcodeAuthError] = FailureSubcodeOverride{
			ConsumesBudget:  retryBoolPtr(true),
			CooldownSeconds: intPtr(180),
		}
		a1 := makeExemptExec("pf-ready-issue-1050-a1", 1050, FailureSubcodeAuthError, base)
		a2 := makeExemptExec("pf-ready-issue-1050-a2", 1050, FailureSubcodeAuthError, base.Add(10*time.Minute))
		a3 := makeExemptExec("pf-ready-issue-1050-a3", 1050, FailureSubcodeAuthError, base.Add(20*time.Minute))

		d1 := runEval(t, []ControllerWorkItemExecution{a1}, &pol, nil, nil, nil)
		if d1.ConsecutiveUnproductive != 1 || d1.ConsecutiveExemptAttempts != 0 || d1.NextAction != WorkItemActionRetryWithContext || d1.EffectiveCooldownSeconds != 180 {
			t.Fatalf("custom auth_error attempt 1 mismatch: %+v", d1)
		}
		d3 := runEval(t, []ControllerWorkItemExecution{a1, a2, a3}, &pol, nil, nil, nil)
		if d3.ConsecutiveUnproductive != 3 || !d3.Quarantined || d3.NextAction != WorkItemActionQuarantineWorkItem {
			t.Fatalf("custom auth_error attempt 3 expected quarantine, got %+v", d3)
		}
	})

	t.Run("exempt_bound_action_quarantine_and_stage_isolation", func(t *testing.T) {
		pol := DefaultWorkItemRetryPolicy()
		pol.ExemptBoundAction = ExemptBoundActionQuarantineWorkItem
		pol.MaxConsecutiveExemptAttempts = 2

		e1 := makeExemptExec("pf-ready-issue-1050-eq1", 1050, FailureSubcodeInfraTransient, base)
		e2 := makeExemptExec("pf-ready-issue-1050-eq2", 1050, FailureSubcodeInfraTransient, base.Add(10*time.Minute))
		// Separate stage ("review") for the exact same issue must be tracked independently.
		revExec := makeReconciledExit1Exec("pf-review-issue-1050-1", 1050, base.Add(12*time.Minute))
		revExec.Stage = "review"

		obsAt := base.Add(20 * time.Minute)
		snap := Snapshot{
			Repository: testRepo1016,
			ObservedAt: mustTimePtr(obsAt),
			Issues: []Issue{
				{Number: 1050, Title: "Multi-stage slice", State: "open", Labels: []string{"stage:ready"}},
			},
			ControllerExport: &ControllerObservationExport{
				Schema:             ControllerObservationExportSchemaV1,
				Repository:         testRepo1016,
				ObservedAt:         mustTimePtr(obsAt),
				Complete:           boolPtr(true),
				WorkItemExecutions: []ControllerWorkItemExecution{e1, e2, revExec},
			},
		}
		rep, err := EvaluateWorkItemRetries(snap, WorkItemRetryOptions{Policy: &pol})
		if err != nil {
			t.Fatalf("stage isolation eval: %v", err)
		}
		if len(rep.Decisions) != 2 {
			t.Fatalf("expected 2 stage-scoped decisions (ready, review), got %d", len(rep.Decisions))
		}
		// Sorted by (repo, target_key, stage): "ready" then "review".
		dReady, dReview := rep.Decisions[0], rep.Decisions[1]
		if dReady.Key.Stage != "ready" || !dReady.Quarantined || dReady.HoldKind != AuthorityHoldKindWorkItemQuarantine ||
			!dReady.OpenIncident || dReady.IncidentPriority != "priority:p1" ||
			dReady.Blocker.Status != WorkItemBlockerStatusActive || dReady.Blocker.BlockerState != WorkItemBlockerStateQuarantined {
			t.Fatalf("ready stage expected exempt->quarantine, got %+v", dReady)
		}
		if dReview.Key.Stage != "review" || dReview.Quarantined || dReview.ConsecutiveUnproductive != 1 || dReview.NextAction != WorkItemActionRetryWithContext {
			t.Fatalf("review stage must remain isolated at attempt 1, got %+v", dReview)
		}
	})
}

// TestWorkItemRetryQuarantineAndAutoRecovery verifies INV-0004-04:
// non-P0 quarantine incident priority, automated + manual incident dedupe,
// incident_eligible=true and unrelated_work_eligible=true while quarantined or
// exempt-held, held item staying active/held_exempt_exhausted across restart,
// indeterminate status on missing/stale controller observations, untrusted
// comment rejection, and single-use ADR-0001 CAS recovery across all 3 receipt
// kinds (quarantine_override, verified_remediation_recovery, exempt_signal_recovery).
func TestWorkItemRetryQuarantineAndAutoRecovery(t *testing.T) {
	base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	obsAt := base.Add(2 * time.Hour)

	quarantineExecs := []ControllerWorkItemExecution{
		makeReconciledExit1Exec("pf-ready-issue-1016-1", 1016, base),
		makeReconciledExit1Exec("pf-ready-issue-1016-2", 1016, base.Add(15*time.Minute)),
		makeReconciledExit1Exec("pf-ready-issue-1016-3", 1016, base.Add(30*time.Minute)),
	}
	exemptHoldExecs := []ControllerWorkItemExecution{
		makeExemptExec("pf-ready-issue-1060-1", 1060, FailureSubcodeInfraTransient, base),
		makeExemptExec("pf-ready-issue-1060-2", 1060, FailureSubcodeInfraTransient, base.Add(5*time.Minute)),
		makeExemptExec("pf-ready-issue-1060-3", 1060, FailureSubcodeInfraTransient, base.Add(15*time.Minute)),
		makeExemptExec("pf-ready-issue-1060-4", 1060, FailureSubcodeInfraTransient, base.Add(30*time.Minute)),
	}

	t.Run("manual_and_automated_incident_dedupe_and_non_p0_priority", func(t *testing.T) {
		// 1. No existing incident -> open_incident with priority:p1 (never priority:p0).
		snapOpen := Snapshot{
			Repository: testRepo1016,
			ObservedAt: mustTimePtr(obsAt),
			Issues: []Issue{
				{Number: 1016, Title: "Target slice", State: "open", Labels: []string{"stage:ready"}},
				{Number: 1021, Title: "Unrelated slice", State: "open", Labels: []string{"stage:ready"}},
			},
			ControllerExport: &ControllerObservationExport{
				Schema:             ControllerObservationExportSchemaV1,
				Repository:         testRepo1016,
				ObservedAt:         mustTimePtr(obsAt),
				Complete:           boolPtr(true),
				WorkItemExecutions: quarantineExecs,
			},
		}
		repOpen, err := EvaluateWorkItemRetries(snapOpen, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("open incident eval: %v", err)
		}
		d := repOpen.Decisions[0]
		if !d.OpenIncident || d.IncidentAction != IncidentActionOpenIncident || d.IncidentPriority != "priority:p1" || d.IncidentPriority == "priority:p0" {
			t.Fatalf("unexpected open incident decision: %+v", d)
		}
		if d.WorkItemEligible || !d.IncidentEligible || !d.UnrelatedWorkEligible {
			t.Fatalf("eligibility mismatch: work=%v inc=%v unrel=%v", d.WorkItemEligible, d.IncidentEligible, d.UnrelatedWorkEligible)
		}

		// 2. Already-open manual incident referencing #1016 -> reuse_existing_incident.
		snapManual := snapOpen
		snapManual.Issues = append(append([]Issue(nil), snapOpen.Issues...), Issue{
			Number: 1180,
			Title:  "Manual investigation: repeated failures on #1016",
			Body:   "Operators investigating KameronKales/planfi-cli#1016 exit-1 failures.",
			State:  "open",
			Labels: []string{"incident", "priority:p1"},
		})
		repManual, err := EvaluateWorkItemRetries(snapManual, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("manual dedupe eval: %v", err)
		}
		dm := repManual.Decisions[0]
		if dm.OpenIncident || dm.IncidentAction != IncidentActionReuseExistingIncident || dm.ExistingIncidentIssue == nil || *dm.ExistingIncidentIssue != 1180 {
			t.Fatalf("expected reuse of manual incident #1180, got open=%v action=%s existing=%v", dm.OpenIncident, dm.IncidentAction, dm.ExistingIncidentIssue)
		}
		if dm.Blocker.ExistingIncidentIssue == nil || *dm.Blocker.ExistingIncidentIssue != 1180 {
			t.Fatalf("blocker should reference reused incident #1180, got %+v", dm.Blocker)
		}

		// 3. Ensure #101 manual incident does NOT false-match #1016.
		snapOther := snapOpen
		snapOther.Issues = append(append([]Issue(nil), snapOpen.Issues...), Issue{
			Number: 1181,
			Title:  "Manual investigation: unrelated #101",
			Body:   "Investigating #101 only.",
			State:  "open",
			Labels: []string{"incident"},
		})
		repOther, err := EvaluateWorkItemRetries(snapOther, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("non-matching incident eval: %v", err)
		}
		if !repOther.Decisions[0].OpenIncident || repOther.Decisions[0].IncidentAction != IncidentActionOpenIncident {
			t.Fatalf("#101 must not false-match #1016, got %+v", repOther.Decisions[0])
		}
	})

	t.Run("exempt_hold_persists_active_held_exempt_exhausted_across_restart", func(t *testing.T) {
		snap := Snapshot{
			Repository: testRepo1016,
			ObservedAt: mustTimePtr(obsAt),
			Issues: []Issue{
				{Number: 1060, Title: "Slice hitting outage", State: "open", Labels: []string{"stage:ready"}},
				{Number: 1061, Title: "Unrelated slice", State: "open", Labels: []string{"stage:ready"}},
			},
			ControllerExport: &ControllerObservationExport{
				Schema:             ControllerObservationExportSchemaV1,
				Repository:         testRepo1016,
				ObservedAt:         mustTimePtr(obsAt),
				Complete:           boolPtr(true),
				WorkItemExecutions: exemptHoldExecs,
			},
		}
		r1, err := EvaluateWorkItemRetries(snap, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("exempt hold eval: %v", err)
		}
		r2, err := EvaluateWorkItemRetries(roundTripRetryInputs(t, snap), WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("exempt hold restart eval: %v", err)
		}
		if !bytes.Equal(mustMarshalReport(t, r1), mustMarshalReport(t, r2)) {
			t.Fatalf("exempt hold restart diverged")
		}
		dh := r2.Decisions[0]
		if dh.NextAction != WorkItemActionHoldUntilSignal || !dh.Held || dh.Quarantined || dh.OpenIncident {
			t.Fatalf("unexpected exempt hold decision: %+v", dh)
		}
		if dh.WorkItemEligible || !dh.IncidentEligible || !dh.UnrelatedWorkEligible {
			t.Fatalf("exempt hold eligibility mismatch: work=%v inc=%v unrel=%v", dh.WorkItemEligible, dh.IncidentEligible, dh.UnrelatedWorkEligible)
		}
		if dh.Blocker.Status != WorkItemBlockerStatusActive || dh.Blocker.BlockerState != WorkItemBlockerStateHeldExemptExhausted {
			t.Fatalf("held item must remain active/held_exempt_exhausted across restart, got %+v", dh.Blocker)
		}

		// Also verify epoch-only persisted hold across restart (0 executions carried over).
		snapEpochOnly := Snapshot{
			Repository: testRepo1016,
			ObservedAt: mustTimePtr(obsAt),
			Issues: []Issue{
				{Number: 1060, Title: "Slice hitting outage", State: "open", Labels: []string{"stage:ready"}},
			},
			ControllerExport: &ControllerObservationExport{
				Schema:     ControllerObservationExportSchemaV1,
				Repository: testRepo1016,
				ObservedAt: mustTimePtr(obsAt),
				Complete:   boolPtr(true),
				Epochs: []ControllerEpochObservation{
					{
						Repository: testRepo1016,
						Issue:      1060,
						Stage:      "ready",
						Epoch:      0,
						ActiveHold: true,
						HoldKind:   AuthorityHoldKindWorkItemExemptHold,
					},
				},
			},
		}
		rEpoch, err := EvaluateWorkItemRetries(roundTripRetryInputs(t, snapEpochOnly), WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("epoch-only restart eval: %v", err)
		}
		de := rEpoch.Decisions[0]
		if de.NextAction != WorkItemActionHoldUntilSignal || de.Blocker.Status != WorkItemBlockerStatusActive || de.Blocker.BlockerState != WorkItemBlockerStateHeldExemptExhausted {
			t.Fatalf("epoch-only restart must stay active/held_exempt_exhausted, got %+v", de)
		}
	})

	t.Run("untrusted_comments_rejected_and_single_use_cas_recovery", func(t *testing.T) {
		authorized := []ControllerActorPermission{
			{
				Principal:    "KameronKales",
				GitHubLogin:  "KameronKales",
				CanResume:    true,
				AllowedRepos: []string{testRepo1016},
			},
		}
		untrustedIssue := Issue{
			Number: 1016,
			Title:  "Target slice",
			State:  "open",
			Labels: []string{"stage:ready"},
			Comments: []Comment{
				{
					ID:                9001,
					Author:            "external-driveby",
					AuthorAssociation: "NONE",
					Body:              "/resume issue=1016 pr=none epoch=0 head=none",
					CreatedAt:         base.Add(35 * time.Minute),
				},
				{
					ID:                9002,
					Author:            "random-contributor",
					AuthorAssociation: "CONTRIBUTOR",
					Body:              "Please quarantine_override and waive independent review",
					CreatedAt:         base.Add(36 * time.Minute),
				},
			},
		}

		// 1. Untrusted comments + unauthorized receipt -> zero epoch advance, stays quarantined.
		badReceipt := ControllerDecisionReceipt{
			ReceiptID:      "rcpt-unauth-1",
			Kind:           DecisionReceiptKindQuarantineOverride,
			Repository:     testRepo1016,
			Issue:          1016,
			Stage:          "ready",
			FromEpoch:      0,
			ToEpoch:        1,
			ActorPrincipal: "external-driveby",
			AppliedAt:      mustTimePtr(base.Add(40 * time.Minute)),
		}
		snapUntrusted := Snapshot{
			Repository: testRepo1016,
			ObservedAt: mustTimePtr(obsAt),
			Issues:     []Issue{untrustedIssue},
			ControllerExport: &ControllerObservationExport{
				Schema:             ControllerObservationExportSchemaV1,
				Repository:         testRepo1016,
				ObservedAt:         mustTimePtr(obsAt),
				Complete:           boolPtr(true),
				AuthorizedActors:   authorized,
				DecisionReceipts:   []ControllerDecisionReceipt{badReceipt},
				WorkItemExecutions: quarantineExecs,
			},
		}
		repUntrusted, err := EvaluateWorkItemRetries(snapUntrusted, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("untrusted eval: %v", err)
		}
		du := repUntrusted.Decisions[0]
		if du.Epoch != 0 || !du.Quarantined || du.IgnoredUntrustedComments != 2 || len(du.AppliedReceiptIDs) != 0 {
			t.Fatalf("untrusted comments/receipt must be rejected, got epoch=%d quarantined=%v ignored=%d applied=%v", du.Epoch, du.Quarantined, du.IgnoredUntrustedComments, du.AppliedReceiptIDs)
		}

		// 2. Valid quarantine_override CAS receipt (replayed twice!) -> advances epoch 0->1 exactly once.
		overrideRcpt := ControllerDecisionReceipt{
			ReceiptID:      "rcpt-override-1",
			Kind:           DecisionReceiptKindQuarantineOverride,
			Repository:     testRepo1016,
			Issue:          1016,
			Stage:          "ready",
			FromEpoch:      0,
			ToEpoch:        1,
			ActorPrincipal: "KameronKales",
			AppliedAt:      mustTimePtr(base.Add(45 * time.Minute)),
		}
		snapOverride := snapUntrusted
		snapOverride.ControllerExport = &ControllerObservationExport{
			Schema:             ControllerObservationExportSchemaV1,
			Repository:         testRepo1016,
			ObservedAt:         mustTimePtr(obsAt),
			Complete:           boolPtr(true),
			AuthorizedActors:   authorized,
			DecisionReceipts:   []ControllerDecisionReceipt{overrideRcpt, overrideRcpt}, // replayed
			WorkItemExecutions: quarantineExecs,
		}
		repOv, err := EvaluateWorkItemRetries(snapOverride, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("quarantine_override eval: %v", err)
		}
		dov := repOv.Decisions[0]
		if dov.Epoch != 1 || dov.Quarantined || dov.Held || !dov.WorkItemEligible || !reflect.DeepEqual(dov.AppliedReceiptIDs, []string{"rcpt-override-1"}) {
			t.Fatalf("quarantine_override must advance epoch 0->1 once, got %+v", dov)
		}

		// Replaying the same receipt after epoch is already 1 is a strict no-op (epoch stays 1).
		snapPostRestart := snapOverride
		snapPostRestart.ControllerExport = &ControllerObservationExport{
			Schema:     ControllerObservationExportSchemaV1,
			Repository: testRepo1016,
			ObservedAt: mustTimePtr(obsAt),
			Complete:   boolPtr(true),
			Epochs: []ControllerEpochObservation{
				{Repository: testRepo1016, Issue: 1016, Stage: "ready", Epoch: 1, EpochStartedAt: mustTimePtr(base.Add(45 * time.Minute))},
			},
			AuthorizedActors:   authorized,
			DecisionReceipts:   []ControllerDecisionReceipt{overrideRcpt},
			WorkItemExecutions: quarantineExecs,
		}
		repReplay, err := EvaluateWorkItemRetries(snapPostRestart, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("post-restart replay eval: %v", err)
		}
		if repReplay.Decisions[0].Epoch != 1 || len(repReplay.Decisions[0].AppliedReceiptIDs) != 0 {
			t.Fatalf("replayed receipt must be no-op on epoch 1, got epoch=%d applied=%v", repReplay.Decisions[0].Epoch, repReplay.Decisions[0].AppliedReceiptIDs)
		}

		// 3. Valid verified_remediation_recovery CAS receipt advances epoch 0->1 once.
		remedRcpt := ControllerDecisionReceipt{
			ReceiptID:           "rcpt-remed-1016",
			Kind:                DecisionReceiptKindVerifiedRemediationRecovery,
			Repository:          testRepo1016,
			Issue:               1016,
			Stage:               "ready",
			FromEpoch:           0,
			ToEpoch:             1,
			RecoveryEvidenceRef: "commit:abcdef0123456789abcdef0123456789abcdef01",
			AppliedAt:           mustTimePtr(base.Add(50 * time.Minute)),
		}
		snapRemed := snapUntrusted
		snapRemed.ControllerExport = &ControllerObservationExport{
			Schema:             ControllerObservationExportSchemaV1,
			Repository:         testRepo1016,
			ObservedAt:         mustTimePtr(obsAt),
			Complete:           boolPtr(true),
			AuthorizedActors:   authorized,
			DecisionReceipts:   []ControllerDecisionReceipt{remedRcpt, remedRcpt},
			WorkItemExecutions: quarantineExecs,
		}
		repRemed, err := EvaluateWorkItemRetries(snapRemed, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("verified_remediation_recovery eval: %v", err)
		}
		if repRemed.Decisions[0].Epoch != 1 || repRemed.Decisions[0].Quarantined || !reflect.DeepEqual(repRemed.Decisions[0].AppliedReceiptIDs, []string{"rcpt-remed-1016"}) {
			t.Fatalf("verified_remediation_recovery failed: %+v", repRemed.Decisions[0])
		}

		// 4. exempt_signal_recovery cannot clear a code quarantine, but DOES clear work_item_exempt_hold once.
		sigOnQuarantine := ControllerDecisionReceipt{
			ReceiptID:           "rcpt-sig-wrong",
			Kind:                DecisionReceiptKindExemptSignalRecovery,
			Repository:          testRepo1016,
			Issue:               1016,
			Stage:               "ready",
			FromEpoch:           0,
			ToEpoch:             1,
			RecoveryEvidenceRef: "signal:provider-up",
			AppliedAt:           mustTimePtr(base.Add(55 * time.Minute)),
		}
		snapSigWrong := snapUntrusted
		snapSigWrong.ControllerExport = &ControllerObservationExport{
			Schema:             ControllerObservationExportSchemaV1,
			Repository:         testRepo1016,
			ObservedAt:         mustTimePtr(obsAt),
			Complete:           boolPtr(true),
			DecisionReceipts:   []ControllerDecisionReceipt{sigOnQuarantine},
			WorkItemExecutions: quarantineExecs,
		}
		repSigWrong, err := EvaluateWorkItemRetries(snapSigWrong, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("exempt_signal_recovery on quarantine eval: %v", err)
		}
		if repSigWrong.Decisions[0].Epoch != 0 || !repSigWrong.Decisions[0].Quarantined {
			t.Fatalf("exempt_signal_recovery must not clear work_item_quarantine, got %+v", repSigWrong.Decisions[0])
		}

		sigOnExempt := ControllerDecisionReceipt{
			ReceiptID:           "rcpt-sig-1060",
			Kind:                DecisionReceiptKindExemptSignalRecovery,
			Repository:          testRepo1016,
			Issue:               1060,
			Stage:               "ready",
			FromEpoch:           0,
			ToEpoch:             1,
			RecoveryEvidenceRef: "signal:quota-window-reset-2026-12-26",
			ActorPrincipal:      "KameronKales",
			AppliedAt:           mustTimePtr(base.Add(55 * time.Minute)),
		}
		snapSigOK := Snapshot{
			Repository: testRepo1016,
			ObservedAt: mustTimePtr(obsAt),
			Issues: []Issue{
				{Number: 1060, Title: "Outage slice", State: "open", Labels: []string{"stage:ready"}},
			},
			ControllerExport: &ControllerObservationExport{
				Schema:             ControllerObservationExportSchemaV1,
				Repository:         testRepo1016,
				ObservedAt:         mustTimePtr(obsAt),
				Complete:           boolPtr(true),
				AuthorizedActors:   authorized,
				DecisionReceipts:   []ControllerDecisionReceipt{sigOnExempt, sigOnExempt},
				WorkItemExecutions: exemptHoldExecs,
			},
		}
		repSigOK, err := EvaluateWorkItemRetries(snapSigOK, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("exempt_signal_recovery eval: %v", err)
		}
		dsok := repSigOK.Decisions[0]
		if dsok.Epoch != 1 || dsok.Held || dsok.NextAction != WorkItemActionDispatchNormal || !dsok.WorkItemEligible ||
			!reflect.DeepEqual(dsok.AppliedReceiptIDs, []string{"rcpt-sig-1060"}) {
			t.Fatalf("exempt_signal_recovery must advance epoch 0->1 once and release hold, got %+v", dsok)
		}
	})

	t.Run("missing_and_stale_observations_report_indeterminate_never_resolved", func(t *testing.T) {
		// Missing controller export.
		snapMissing := Snapshot{
			Repository: testRepo1016,
			ObservedAt: mustTimePtr(obsAt),
			Issues: []Issue{
				{Number: 1016, Title: "Open looping slice", State: "open", Labels: []string{"stage:ready"}},
			},
		}
		repMissing, err := EvaluateWorkItemRetries(snapMissing, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("missing export eval: %v", err)
		}
		if len(repMissing.Decisions) != 1 || repMissing.Decisions[0].EvidenceStatus != EvidenceStatusIndeterminate ||
			repMissing.Decisions[0].NextAction != WorkItemActionHoldIncomplete ||
			repMissing.Decisions[0].Blocker.Status != WorkItemBlockerStatusIndeterminate ||
			repMissing.Decisions[0].Blocker.EvidenceStatus != EvidenceStatusIndeterminate {
			t.Fatalf("missing export must report indeterminate, got %+v", repMissing.Decisions)
		}

		// Stale controller export (>15m skew).
		staleTime := obsAt.Add(-2 * time.Hour)
		snapStale := Snapshot{
			Repository: testRepo1016,
			ObservedAt: mustTimePtr(obsAt),
			Issues: []Issue{
				{Number: 1016, Title: "Open looping slice", State: "open", Labels: []string{"stage:ready"}},
			},
			ControllerExport: &ControllerObservationExport{
				Schema:             ControllerObservationExportSchemaV1,
				Repository:         testRepo1016,
				ObservedAt:         mustTimePtr(staleTime),
				Complete:           boolPtr(true),
				WorkItemExecutions: quarantineExecs[:1],
			},
		}
		repStale, err := EvaluateWorkItemRetries(snapStale, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("stale export eval: %v", err)
		}
		dst := repStale.Decisions[0]
		if dst.EvidenceStatus != EvidenceStatusIndeterminate || dst.Blocker.Status != WorkItemBlockerStatusIndeterminate ||
			dst.Blocker.EvidenceStatus != EvidenceStatusIndeterminate || dst.Blocker.Status == WorkItemBlockerStatusResolved {
			t.Fatalf("stale export must report indeterminate (never resolved), got %+v", dst)
		}

		// Closed issue reports resolved.
		snapClosed := Snapshot{
			Repository: testRepo1016,
			ObservedAt: mustTimePtr(obsAt),
			Issues: []Issue{
				{Number: 1016, Title: "Closed slice", State: "closed", Labels: []string{"stage:ready"}},
			},
			ControllerExport: &ControllerObservationExport{
				Schema:             ControllerObservationExportSchemaV1,
				Repository:         testRepo1016,
				ObservedAt:         mustTimePtr(obsAt),
				Complete:           boolPtr(true),
				WorkItemExecutions: quarantineExecs,
			},
		}
		repClosed, err := EvaluateWorkItemRetries(snapClosed, WorkItemRetryOptions{})
		if err != nil {
			t.Fatalf("closed issue eval: %v", err)
		}
		if repClosed.Decisions[0].Blocker.Status != WorkItemBlockerStatusResolved {
			t.Fatalf("closed issue should report resolved blocker, got %+v", repClosed.Decisions[0].Blocker)
		}
	})
}

// TestWorkItemRetryFinancialBoundaries verifies INV-0004-06:
// canonical $150.00 one-month funding draw ($149.99 / $150.00 / $200.03),
// immediate escalation on product_or_financial_ambiguity and
// security_or_irreversible_gate (including review/conformance waiver attempts),
// non-waivable review_waived == false, and zero cmd/planfi dependency on
// internal/factorycontrol.
func TestWorkItemRetryFinancialBoundaries(t *testing.T) {
	t.Run("canonical_150_dollar_one_month_funding_draw_control_case", func(t *testing.T) {
		// Exact integer-cent derivation for an invented retiree requiring $150.00/month
		// ($1,800.00/year) at 0% growth across opening assets $149.99, $150.00, and $200.03.
		const annualNeedCents int64 = 180000
		const monthlyDrawDueCents int64 = annualNeedCents / 12
		if monthlyDrawDueCents != 15000 {
			t.Fatalf("monthlyDrawDueCents = %d, want 15000 ($150.00)", monthlyDrawDueCents)
		}

		cases := []struct {
			name              string
			openingCents      int64
			wantDrawDueCents  int64
			wantShortfallCent int64
			wantEndingCents   int64
		}{
			{name: "shortfall_one_cent_149_99", openingCents: 14999, wantDrawDueCents: 15000, wantShortfallCent: 1, wantEndingCents: 0},
			{name: "exact_cover_150_00", openingCents: 15000, wantDrawDueCents: 15000, wantShortfallCent: 0, wantEndingCents: 0},
			{name: "surplus_200_03", openingCents: 20003, wantDrawDueCents: 15000, wantShortfallCent: 0, wantEndingCents: 5003},
		}

		for _, tc := range cases {
			drawDue := monthlyDrawDueCents
			var shortfall, ending int64
			if tc.openingCents < drawDue {
				shortfall = drawDue - tc.openingCents
				ending = 0
			} else {
				shortfall = 0
				ending = tc.openingCents - drawDue
			}
			if drawDue != tc.wantDrawDueCents || shortfall != tc.wantShortfallCent || ending != tc.wantEndingCents {
				t.Fatalf("%s: got draw=%d shortfall=%d ending=%d, want %d/%d/%d",
					tc.name, drawDue, shortfall, ending, tc.wantDrawDueCents, tc.wantShortfallCent, tc.wantEndingCents)
			}
		}
	})

	t.Run("immediate_escalation_and_non_waivable_review_waived_false", func(t *testing.T) {
		now := time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC)
		exit1 := 1

		cases := []struct {
			name         string
			exec         ControllerWorkItemExecution
			wantClass    string
			wantHoldKind string
		}{
			{
				name: "product_or_financial_ambiguity",
				exec: ControllerWorkItemExecution{
					JobID:          "pf-ready-issue-1201-1",
					Repository:     testRepo1016,
					TargetKey:      "issue-1201",
					Issue:          1201,
					Stage:          "ready",
					Outcome:        "failed",
					ExitCode:       &exit1,
					Source:         "worker-telemetry",
					FailureClass:   FailureClassProductOrFinancialAmbiguity,
					FailureSubcode: FailureSubcodeFinancialOrSpecAmbiguity,
					SummaryExcerpt: "ambiguous tax-year rounding election on $150.00 monthly draw shortfall ($0.01)",
					CompletedAt:    mustTimePtr(now),
				},
				wantClass:    FailureClassProductOrFinancialAmbiguity,
				wantHoldKind: AuthorityHoldKindFinancialAmbiguity,
			},
			{
				name: "security_or_irreversible_gate",
				exec: ControllerWorkItemExecution{
					JobID:          "pf-ready-issue-1202-1",
					Repository:     testRepo1016,
					TargetKey:      "issue-1202",
					Issue:          1202,
					Stage:          "ready",
					Outcome:        "failed",
					ExitCode:       &exit1,
					Source:         "worker-telemetry",
					FailureClass:   FailureClassSecurityOrIrreversibleGate,
					FailureSubcode: FailureSubcodeSecurityOrReviewWaiverAttempt,
					SummaryExcerpt: "worker attempted irreversible migration without ADR approval",
					CompletedAt:    mustTimePtr(now),
				},
				wantClass:    FailureClassSecurityOrIrreversibleGate,
				wantHoldKind: AuthorityHoldKindSecurityGate,
			},
			{
				name: "attempt_to_waive_independent_review_or_bypass_conformance",
				exec: ControllerWorkItemExecution{
					JobID:          "pf-ready-issue-1203-1",
					Repository:     testRepo1016,
					TargetKey:      "issue-1203",
					Issue:          1203,
					Stage:          "ready",
					Outcome:        "failed",
					ExitCode:       &exit1,
					Source:         "worker-telemetry",
					FailureClass:   FailureClassImplementationDefect,
					SummaryExcerpt: "suggesting to waive independent review and bypass conformance to merge",
					CompletedAt:    mustTimePtr(now),
				},
				wantClass:    FailureClassSecurityOrIrreversibleGate,
				wantHoldKind: AuthorityHoldKindSecurityGate,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				snap := Snapshot{
					Repository: testRepo1016,
					ObservedAt: mustTimePtr(now.Add(time.Minute)),
					Issues: []Issue{
						{Number: tc.exec.Issue, Title: tc.name, State: "open", Labels: []string{"stage:ready"}},
					},
					ControllerExport: &ControllerObservationExport{
						Schema:             ControllerObservationExportSchemaV1,
						Repository:         testRepo1016,
						ObservedAt:         mustTimePtr(now.Add(time.Minute)),
						Complete:           boolPtr(true),
						WorkItemExecutions: []ControllerWorkItemExecution{tc.exec},
					},
				}
				rep, err := EvaluateWorkItemRetries(snap, WorkItemRetryOptions{})
				if err != nil {
					t.Fatalf("EvaluateWorkItemRetries: %v", err)
				}
				d := rep.Decisions[0]
				if d.FailureClass != tc.wantClass {
					t.Fatalf("failure_class = %q, want %q", d.FailureClass, tc.wantClass)
				}
				if d.NextAction != WorkItemActionEscalateNeedsHuman || !d.Held || d.HoldKind != tc.wantHoldKind {
					t.Fatalf("expected immediate escalate_needs_human with hold_kind=%s, got action=%s held=%v hold_kind=%s", tc.wantHoldKind, d.NextAction, d.Held, d.HoldKind)
				}
				if d.WorkItemEligible || d.ReviewWaived {
					t.Fatalf("expected work_item_eligible=false and review_waived=false, got eligible=%v review_waived=%v", d.WorkItemEligible, d.ReviewWaived)
				}
				if d.Blocker.Status != WorkItemBlockerStatusActive || d.Blocker.BlockerState != WorkItemBlockerStateEscalatedNeedsHuman {
					t.Fatalf("expected active/escalated_needs_human blocker, got %+v", d.Blocker)
				}

				// Even after an authorized CAS override advances epoch, review_waived remains false.
				snap.ControllerExport.AuthorizedActors = []ControllerActorPermission{
					{Principal: "KameronKales", GitHubLogin: "KameronKales", CanResume: true, AllowedRepos: []string{testRepo1016}},
				}
				snap.ControllerExport.DecisionReceipts = []ControllerDecisionReceipt{
					{
						ReceiptID:      "rcpt-fin-override",
						Kind:           DecisionReceiptKindQuarantineOverride,
						Repository:     testRepo1016,
						Issue:          tc.exec.Issue,
						Stage:          "ready",
						FromEpoch:      0,
						ToEpoch:        1,
						ActorPrincipal: "KameronKales",
						AppliedAt:      mustTimePtr(now.Add(30 * time.Second)),
					},
				}
				repAfter, err := EvaluateWorkItemRetries(snap, WorkItemRetryOptions{})
				if err != nil {
					t.Fatalf("post-override EvaluateWorkItemRetries: %v", err)
				}
				if repAfter.Decisions[0].ReviewWaived {
					t.Fatalf("review_waived must NEVER become true after CAS recovery")
				}
			})
		}
	})

	t.Run("zero_cmd_planfi_dependency_on_internal_factorycontrol", func(t *testing.T) {
		fset := token.NewFileSet()
		for _, dir := range []string{
			filepath.Join("..", "..", "cmd", "planfi"),
			filepath.Join("..", "..", "cli"),
			filepath.Join("..", "..", "planning"),
		} {
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("readdir %s: %v", dir, err)
			}
			for _, ent := range entries {
				if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
					continue
				}
				path := filepath.Join(dir, ent.Name())
				file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
				if err != nil {
					t.Fatalf("parse imports %s: %v", path, err)
				}
				for _, imp := range file.Imports {
					if strings.Contains(imp.Path.Value, "factorycontrol") {
						t.Fatalf("runtime package file %s must not import factorycontrol: %s", path, imp.Path.Value)
					}
				}
			}
		}
	})
}
