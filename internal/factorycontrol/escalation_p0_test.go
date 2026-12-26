package factorycontrol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestEscalationP0(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	t.Run("inactive_when_zero_open_p0", func(t *testing.T) {
		snap := Snapshot{
			Repository: "synthetic/planfi-cli",
			ObservedAt: &now,
			Issues: []Issue{
				{Number: 100, Title: "Normal feature", State: "open", Labels: []string{"stage:ready"}},
				{Number: 101, Title: "Closed P0", State: "closed", Labels: []string{"priority:p0", "stage:ready"}},
			},
		}
		got := EvaluatePriorityP0Gate(snap, nil, nil)
		if got.GateState != P0GateStateInactive {
			t.Fatalf("gate_state = %q, want %q", got.GateState, P0GateStateInactive)
		}
		if got.EvidenceStatus != EvidenceStatusComplete {
			t.Fatalf("evidence_status = %q, want %q", got.EvidenceStatus, EvidenceStatusComplete)
		}
		if got.OpenP0Count == nil || *got.OpenP0Count != 0 || got.RunnableCount == nil || *got.RunnableCount != 0 {
			t.Fatalf("expected 0 counts, got %+v", got)
		}
	})

	t.Run("active_runnable_with_inflight_child_and_held_sibling", func(t *testing.T) {
		in := loadP0FixtureInput(t, "p0-diagnostics.input.json")
		want := loadP0FixtureExpected(t, "p0-diagnostics.expected.json")

		got := EvaluatePriorityP0Gate(in.Snapshot, in.Snapshot.ControllerExport, nil)
		if got.GateState != want.Report.PriorityP0.GateState {
			t.Fatalf("gate_state = %q, want %q", got.GateState, want.Report.PriorityP0.GateState)
		}
		if got.EvidenceStatus != want.Report.PriorityP0.EvidenceStatus {
			t.Fatalf("evidence_status = %q, want %q", got.EvidenceStatus, want.Report.PriorityP0.EvidenceStatus)
		}
		if !reflect.DeepEqual(got.OpenP0Count, want.Report.PriorityP0.OpenP0Count) ||
			!reflect.DeepEqual(got.RunnableCount, want.Report.PriorityP0.RunnableCount) ||
			!reflect.DeepEqual(got.InFlightCount, want.Report.PriorityP0.InFlightCount) ||
			!reflect.DeepEqual(got.BlockedCount, want.Report.PriorityP0.BlockedCount) {
			t.Fatalf("counts mismatch:\ngot:  %+v\nwant: %+v", got, want.Report.PriorityP0)
		}
		if len(got.ActionableBlockers) != len(want.Report.PriorityP0.ActionableBlockers) {
			t.Fatalf("blockers len = %d, want %d: %+v", len(got.ActionableBlockers), len(want.Report.PriorityP0.ActionableBlockers), got.ActionableBlockers)
		}
		for i := range got.ActionableBlockers {
			g, w := got.ActionableBlockers[i], want.Report.PriorityP0.ActionableBlockers[i]
			if g.Issue != w.Issue || g.BlockerCode != w.BlockerCode || !reflect.DeepEqual(g.Dependencies, w.Dependencies) {
				t.Fatalf("blocker[%d] mismatch:\ngot:  %+v\nwant: %+v", i, g, w)
			}
		}
	})

	t.Run("github_only_snapshot_is_indeterminate_with_null_counts", func(t *testing.T) {
		in := loadP0FixtureInput(t, "p0-github-only-indeterminate.input.json")
		want := loadP0FixtureExpected(t, "p0-github-only-indeterminate.expected.json")

		got := EvaluatePriorityP0Gate(in.Snapshot, nil, nil)
		if got.GateState != P0GateStateIndeterminate {
			t.Fatalf("gate_state = %q, want %q", got.GateState, P0GateStateIndeterminate)
		}
		if got.EvidenceStatus != EvidenceStatusIndeterminate {
			t.Fatalf("evidence_status = %q, want %q", got.EvidenceStatus, EvidenceStatusIndeterminate)
		}
		if got.RunnableCount != nil || got.InFlightCount != nil || got.BlockedCount != nil {
			t.Fatalf("unknown counts must be nil (JSON null), got runnable=%v inflight=%v blocked=%v",
				got.RunnableCount, got.InFlightCount, got.BlockedCount)
		}
		if !reflect.DeepEqual(got.MissingEvidence, want.Report.PriorityP0.MissingEvidence) {
			t.Fatalf("missing_evidence = %v, want %v", got.MissingEvidence, want.Report.PriorityP0.MissingEvidence)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		for _, k := range []string{"runnable_count", "in_flight_count", "blocked_count"} {
			if obj[k] != nil {
				t.Fatalf("expected JSON null for %s, got %v", k, obj[k])
			}
		}
	})

	t.Run("deadlocked_when_complete_same_snapshot_confirms_zero_runnable_and_zero_inflight", func(t *testing.T) {
		snap := Snapshot{
			Repository: "synthetic/planfi-cli",
			ObservedAt: &now,
			ControllerExport: &ControllerObservationExport{
				Schema:                ControllerObservationExportSchemaV1,
				Repository:            "synthetic/planfi-cli",
				ObservedAt:            &now,
				Complete:              boolPtr(true),
				QueueCoverageComplete: boolPtr(true),
			},
			Issues: []Issue{
				{
					Number: 200,
					Title:  "Parent P0 capability",
					State:  "open",
					Labels: []string{"priority:p0", "type:capability"},
				},
				{
					Number: 201,
					Title:  "Held slice 1",
					State:  "open",
					Labels: []string{"priority:p0", "type:slice", "stage:ready", "needs-human"},
					Slice:  &SliceMeta{ParentCapability: 200, SliceKey: "cap-200:s1"},
				},
				{
					Number: 202,
					Title:  "Dependent slice 2",
					State:  "open",
					Labels: []string{"priority:p0", "type:slice", "stage:ready"},
					Slice:  &SliceMeta{ParentCapability: 200, SliceKey: "cap-200:s2", DependsOn: []int{201}},
				},
			},
		}
		got := EvaluatePriorityP0Gate(snap, snap.ControllerExport, nil)
		if got.GateState != P0GateStateDeadlocked {
			t.Fatalf("gate_state = %q, want %q", got.GateState, P0GateStateDeadlocked)
		}
		if got.RunnableCount == nil || *got.RunnableCount != 0 || got.InFlightCount == nil || *got.InFlightCount != 0 {
			t.Fatalf("expected 0 runnable and 0 inflight, got %+v", got)
		}
		if len(got.ActionableBlockers) != 2 || got.ActionableBlockers[0].Issue != 201 || got.ActionableBlockers[1].Issue != 202 {
			t.Fatalf("expected ascending blockers [201, 202], got %+v", got.ActionableBlockers)
		}
	})

	t.Run("stale_controller_export_is_indeterminate", func(t *testing.T) {
		stale := now.Add(-2 * time.Hour)
		snap := Snapshot{
			Repository: "synthetic/planfi-cli",
			ObservedAt: &now,
			ControllerExport: &ControllerObservationExport{
				Schema:                ControllerObservationExportSchemaV1,
				Repository:            "synthetic/planfi-cli",
				ObservedAt:            &stale,
				Complete:              boolPtr(true),
				QueueCoverageComplete: boolPtr(true),
			},
			Issues: []Issue{
				{Number: 300, Title: "Held P0", State: "open", Labels: []string{"priority:p0", "stage:ready", "needs-human"}},
			},
		}
		got := EvaluatePriorityP0Gate(snap, snap.ControllerExport, nil)
		if got.GateState != P0GateStateIndeterminate {
			t.Fatalf("expected indeterminate on stale export, got %q", got.GateState)
		}
		if got.RunnableCount != nil || got.InFlightCount != nil || got.BlockedCount != nil {
			t.Fatalf("expected nil unknown counts on stale export, got %+v", got)
		}
	})
}

func loadP0FixtureInput(t *testing.T, name string) EscalationGoldenFixtureInput {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "escalation", "v1", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	var out EscalationGoldenFixtureInput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal %s: %v", name, err)
	}
	return out
}

func loadP0FixtureExpected(t *testing.T, name string) EscalationGoldenFixtureExpected {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "escalation", "v1", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	var out EscalationGoldenFixtureExpected
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal %s: %v", name, err)
	}
	return out
}

func TestWorkItemRetryP0PreemptionDrainAndResume(t *testing.T) {
	now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
	repo := "synthetic/planfi-cli"
	wantStages := []string{
		"review",
		"verify",
		"ready",
		"arch-review",
		"decompose",
		"spec",
		"research",
		"nightly",
	}

	t.Run("active_p0_full_stage_preemption_drain_and_self_gates", func(t *testing.T) {
		nonP0PR := 501
		p0PR := 601
		activeNonP0 := []ControllerPendingJob{
			{
				JobID:      "pf-ready-issue-400-1",
				Repository: repo,
				Issue:      400,
				Stage:      "ready",
				StartedAt:  &now,
				Status:     "running",
			},
			{
				JobID:      "pf-review-pr-501-1",
				Repository: repo,
				Issue:      401,
				PR:         &nonP0PR,
				Stage:      "review",
				StartedAt:  &now,
				Status:     "draining",
			},
			// Duplicate job_id must be deduplicated.
			{
				JobID:      "PF-REVIEW-PR-501-1",
				Repository: repo,
				Issue:      401,
				PR:         &nonP0PR,
				Stage:      "review",
				StartedAt:  &now,
				Status:     "draining",
			},
			// Terminal job must not be counted as in-flight.
			{
				JobID:      "pf-ready-issue-402-old",
				Repository: repo,
				Issue:      402,
				Stage:      "ready",
				StartedAt:  &now,
				Status:     "completed",
			},
			// Other repository job must not pollute count.
			{
				JobID:      "pf-ready-issue-999-other",
				Repository: "synthetic/other-repo",
				Issue:      999,
				Stage:      "ready",
				StartedAt:  &now,
				Status:     "running",
			},
			// P0 issue job accidentally included in ActiveNonP0Jobs must be excluded.
			{
				JobID:      "pf-ready-issue-1134-p0",
				Repository: repo,
				Issue:      1134,
				Stage:      "ready",
				StartedAt:  &now,
				Status:     "running",
			},
		}
		origJobsSnapshot, _ := json.Marshal(activeNonP0)

		snap := Snapshot{
			Repository: repo,
			ObservedAt: &now,
			ObservationCompleteness: &SnapshotObservationCompleteness{
				Issues: &CollectionObservationCompleteness{Complete: boolPtr(true)},
			},
			ControllerExport: &ControllerObservationExport{
				Schema:                ControllerObservationExportSchemaV1,
				Repository:            repo,
				ObservedAt:            &now,
				Complete:              boolPtr(true),
				QueueCoverageComplete: boolPtr(true),
				ActiveNonP0Jobs:       activeNonP0,
			},
			Issues: []Issue{
				// Active P0 issues covering arch-review, review, and ready self-gates.
				{
					Number: 1131,
					Title:  "P0 capability requiring arch-review",
					State:  "open",
					Labels: []string{"priority:p0", "type:capability", "stage:arch-review"},
				},
				{
					Number: 1133,
					Title:  "P0 PR requiring independent review",
					State:  "open",
					Labels: []string{"priority:p0", "type:slice", "stage:review"},
					Slice:  &SliceMeta{ParentCapability: 1131, SliceKey: "cap-1131:retry-evaluator"},
				},
				{
					Number: 1134,
					Title:  "P0 remediation slice ready",
					State:  "open",
					Labels: []string{"priority:p0", "type:slice", "stage:ready"},
					Slice:  &SliceMeta{ParentCapability: 1131, SliceKey: "cap-1131:p0-preemption"},
				},
				// Unrelated non-P0 issues across Stage 1 review, Stage 2 verify, and Stage 3 ready.
				{
					Number: 400,
					Title:  "Non-P0 ready issue with draining job",
					State:  "open",
					Labels: []string{"stage:ready"},
				},
				{
					Number: 401,
					Title:  "Non-P0 PR awaiting Stage 1 review",
					State:  "open",
					Labels: []string{"stage:review"},
				},
				{
					Number: 403,
					Title:  "Non-P0 capability awaiting Stage 2 verify",
					State:  "open",
					Labels: []string{"type:capability", "stage:verify"},
				},
			},
			PullRequests: []PullRequest{
				{
					Number: p0PR,
					Title:  "P0 remediation PR",
					Body:   "Closes #1133",
					State:  "open",
				},
				{
					Number: nonP0PR,
					Title:  "Unrelated non-P0 PR",
					Body:   "Closes #401",
					State:  "open",
				},
			},
		}

		got := EvaluatePriorityP0GateWithPreemption(snap, snap.ControllerExport, nil)
		got2 := EvaluatePriorityP0GateWithPreemption(snap, snap.ControllerExport, nil)
		b1, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("marshal got: %v", err)
		}
		b2, _ := json.Marshal(got2)
		if string(b1) != string(b2) {
			t.Fatalf("EvaluatePriorityP0GateWithPreemption is non-deterministic")
		}

		// Graceful drain invariant: input ActiveNonP0Jobs must never be mutated/killed.
		afterJobsSnapshot, _ := json.Marshal(snap.ControllerExport.ActiveNonP0Jobs)
		if string(afterJobsSnapshot) != string(origJobsSnapshot) {
			t.Fatalf("EvaluatePriorityP0GateWithPreemption mutated ActiveNonP0Jobs")
		}

		if got.GateState != P0GateStateActiveRunnable {
			t.Fatalf("gate_state = %q, want %q", got.GateState, P0GateStateActiveRunnable)
		}
		if got.EvidenceStatus != EvidenceStatusComplete {
			t.Fatalf("evidence_status = %q, want %q", got.EvidenceStatus, EvidenceStatusComplete)
		}
		if !reflect.DeepEqual(got.PreemptedStages, wantStages) {
			t.Fatalf("preempted_stages = %v, want %v", got.PreemptedStages, wantStages)
		}
		if got.InFlightNonP0Count == nil || *got.InFlightNonP0Count != 2 {
			t.Fatalf("in_flight_non_p0_count = %v, want 2", got.InFlightNonP0Count)
		}
		if got.AutoResumeReady {
			t.Fatalf("auto_resume_ready = true while P0 is active, want false")
		}
		if got.OpenP0Count == nil || *got.OpenP0Count != 3 {
			t.Fatalf("open_p0_count = %v, want 3", got.OpenP0Count)
		}
		if got.RunnableCount == nil || *got.RunnableCount != 3 {
			t.Fatalf("runnable_count = %v, want 3 (P0 arch-review + review + ready self-gates)", got.RunnableCount)
		}
		if got.InFlightCount == nil || *got.InFlightCount != 0 {
			t.Fatalf("in_flight_count = %v, want 0", got.InFlightCount)
		}
		if got.BlockedCount == nil || *got.BlockedCount != 0 {
			t.Fatalf("blocked_count = %v, want 0", got.BlockedCount)
		}
	})

	t.Run("p0_all_seven_self_gate_stages_remain_eligible", func(t *testing.T) {
		p0SelfStages := []string{
			"review",
			"arch-review",
			"verify",
			"decompose",
			"spec",
			"research",
			"ready",
		}
		for _, stage := range p0SelfStages {
			t.Run("stage_"+stage, func(t *testing.T) {
				labels := []string{"priority:p0", "stage:" + stage}
				if stage == "verify" || stage == "arch-review" || stage == "decompose" {
					labels = append(labels, "type:capability")
				}
				snap := Snapshot{
					Repository: repo,
					ObservedAt: &now,
					ControllerExport: &ControllerObservationExport{
						Schema:                ControllerObservationExportSchemaV1,
						Repository:            repo,
						ObservedAt:            &now,
						Complete:              boolPtr(true),
						QueueCoverageComplete: boolPtr(true),
					},
					Issues: []Issue{
						{Number: 1200, Title: "P0 in stage " + stage, State: "open", Labels: labels},
						{Number: 1201, Title: "Non-P0 competing issue", State: "open", Labels: []string{"stage:" + stage}},
					},
				}
				got := EvaluatePriorityP0GateWithPreemption(snap, snap.ControllerExport, nil)
				if got.GateState != P0GateStateActiveRunnable {
					t.Fatalf("stage %s: gate_state = %q, want %q", stage, got.GateState, P0GateStateActiveRunnable)
				}
				if got.RunnableCount == nil || *got.RunnableCount != 1 {
					t.Fatalf("stage %s: runnable_count = %v, want 1", stage, got.RunnableCount)
				}
				if !reflect.DeepEqual(got.PreemptedStages, wantStages) {
					t.Fatalf("stage %s: preempted_stages = %v, want %v", stage, got.PreemptedStages, wantStages)
				}
				if got.InFlightNonP0Count == nil || *got.InFlightNonP0Count != 0 {
					t.Fatalf("stage %s: in_flight_non_p0_count = %v, want observed 0", stage, got.InFlightNonP0Count)
				}
				if got.AutoResumeReady {
					t.Fatalf("stage %s: auto_resume_ready = true, want false", stage)
				}
			})
		}
	})

	t.Run("stage_scoped_hold_on_ready_does_not_block_p0_review_self_gate", func(t *testing.T) {
		snap := Snapshot{
			Repository: repo,
			ObservedAt: &now,
			ControllerExport: &ControllerObservationExport{
				Schema:                ControllerObservationExportSchemaV1,
				Repository:            repo,
				ObservedAt:            &now,
				Complete:              boolPtr(true),
				QueueCoverageComplete: boolPtr(true),
				Epochs: []ControllerEpochObservation{
					{
						Repository: repo,
						Issue:      1300,
						Stage:      "ready",
						Epoch:      1,
						ActiveHold: true,
						HoldKind:   AuthorityHoldKindWorkItemQuarantine,
					},
				},
			},
			Issues: []Issue{
				{Number: 1300, Title: "P0 PR in review after ready hold", State: "open", Labels: []string{"priority:p0", "stage:review"}},
			},
		}
		got := EvaluatePriorityP0GateWithPreemption(snap, snap.ControllerExport, nil)
		if got.GateState != P0GateStateActiveRunnable {
			t.Fatalf("gate_state = %q, want %q", got.GateState, P0GateStateActiveRunnable)
		}
		if got.RunnableCount == nil || *got.RunnableCount != 1 {
			t.Fatalf("runnable_count = %v, want 1", got.RunnableCount)
		}
	})

	t.Run("deadlocked_p0_preempts_all_stages_and_tracks_draining_non_p0", func(t *testing.T) {
		snap := Snapshot{
			Repository: repo,
			ObservedAt: &now,
			ControllerExport: &ControllerObservationExport{
				Schema:                ControllerObservationExportSchemaV1,
				Repository:            repo,
				ObservedAt:            &now,
				Complete:              boolPtr(true),
				QueueCoverageComplete: boolPtr(true),
				Epochs: []ControllerEpochObservation{
					{
						Repository: repo,
						Issue:      1401,
						Stage:      "ready",
						Epoch:      2,
						ActiveHold: true,
						HoldKind:   AuthorityHoldKindWorkItemQuarantine,
					},
				},
				ActiveNonP0Jobs: []ControllerPendingJob{
					{JobID: "pf-verify-cap-900-1", Repository: repo, Issue: 900, Stage: "verify", Status: "running"},
				},
			},
			Issues: []Issue{
				{Number: 1400, Title: "Held P0 needs-human", State: "open", Labels: []string{"priority:p0", "stage:ready", "needs-human"}},
				{Number: 1401, Title: "Quarantined P0 slice", State: "open", Labels: []string{"priority:p0", "stage:ready"}},
				{Number: 900, Title: "Non-P0 capability verify", State: "open", Labels: []string{"type:capability", "stage:verify"}},
			},
		}
		got := EvaluatePriorityP0GateWithPreemption(snap, snap.ControllerExport, nil)
		if got.GateState != P0GateStateDeadlocked {
			t.Fatalf("gate_state = %q, want %q", got.GateState, P0GateStateDeadlocked)
		}
		if got.EvidenceStatus != EvidenceStatusComplete {
			t.Fatalf("evidence_status = %q, want %q", got.EvidenceStatus, EvidenceStatusComplete)
		}
		if !reflect.DeepEqual(got.PreemptedStages, wantStages) {
			t.Fatalf("preempted_stages = %v, want %v", got.PreemptedStages, wantStages)
		}
		if got.InFlightNonP0Count == nil || *got.InFlightNonP0Count != 1 {
			t.Fatalf("in_flight_non_p0_count = %v, want 1", got.InFlightNonP0Count)
		}
		if got.AutoResumeReady {
			t.Fatalf("auto_resume_ready = true on deadlocked P0, want false")
		}
		if got.RunnableCount == nil || *got.RunnableCount != 0 || got.InFlightCount == nil || *got.InFlightCount != 0 {
			t.Fatalf("expected 0 runnable and 0 in-flight, got %+v", got)
		}
		if got.BlockedCount == nil || *got.BlockedCount != 2 {
			t.Fatalf("blocked_count = %v, want 2", got.BlockedCount)
		}
	})

	t.Run("incomplete_absent_or_stale_controller_evidence_fails_closed", func(t *testing.T) {
		stalePast := now.Add(-16 * time.Minute)
		staleFuture := now.Add(16 * time.Minute)
		activeP0Issues := []Issue{
			{Number: 1500, Title: "Active P0", State: "open", Labels: []string{"priority:p0", "stage:ready"}},
		}
		zeroP0Issues := []Issue{
			{Number: 1500, Title: "Closed P0", State: "closed", Labels: []string{"priority:p0", "stage:ready"}},
			{Number: 1501, Title: "Normal work", State: "open", Labels: []string{"stage:ready"}},
		}

		cases := []struct {
			name        string
			snap        Snapshot
			wantOpenNil bool
		}{
			{
				name: "absent_export_with_active_p0",
				snap: Snapshot{
					Repository: repo,
					ObservedAt: &now,
					Issues:     activeP0Issues,
				},
			},
			{
				name: "incomplete_export_with_active_p0_and_jobs",
				snap: Snapshot{
					Repository: repo,
					ObservedAt: &now,
					ControllerExport: &ControllerObservationExport{
						Schema:                ControllerObservationExportSchemaV1,
						Repository:            repo,
						ObservedAt:            &now,
						Complete:              boolPtr(false),
						QueueCoverageComplete: boolPtr(true),
						PendingJobs: []ControllerPendingJob{
							{JobID: "pf-p0-1500", Repository: repo, Issue: 1500, Stage: "ready", Status: "running"},
						},
						ActiveNonP0Jobs: []ControllerPendingJob{
							{JobID: "pf-nonp0-1501", Repository: repo, Issue: 1501, Stage: "ready", Status: "running"},
						},
					},
					Issues: activeP0Issues,
				},
			},
			{
				name: "incomplete_queue_coverage_with_active_p0",
				snap: Snapshot{
					Repository: repo,
					ObservedAt: &now,
					ControllerExport: &ControllerObservationExport{
						Schema:                ControllerObservationExportSchemaV1,
						Repository:            repo,
						ObservedAt:            &now,
						Complete:              boolPtr(true),
						QueueCoverageComplete: boolPtr(false),
					},
					Issues: activeP0Issues,
				},
			},
			{
				name: "stale_export_past_over_15m_skew_with_active_p0",
				snap: Snapshot{
					Repository: repo,
					ObservedAt: &now,
					ControllerExport: &ControllerObservationExport{
						Schema:                ControllerObservationExportSchemaV1,
						Repository:            repo,
						ObservedAt:            &stalePast,
						Complete:              boolPtr(true),
						QueueCoverageComplete: boolPtr(true),
						PendingJobs: []ControllerPendingJob{
							{JobID: "pf-p0-stale", Repository: repo, Issue: 1500, Stage: "ready", Status: "running"},
						},
						ActiveNonP0Jobs: []ControllerPendingJob{
							{JobID: "pf-nonp0-stale", Repository: repo, Issue: 1501, Stage: "ready", Status: "running"},
						},
					},
					Issues: activeP0Issues,
				},
			},
			{
				name: "stale_export_future_over_15m_skew",
				snap: Snapshot{
					Repository: repo,
					ObservedAt: &now,
					ControllerExport: &ControllerObservationExport{
						Schema:                ControllerObservationExportSchemaV1,
						Repository:            repo,
						ObservedAt:            &staleFuture,
						Complete:              boolPtr(true),
						QueueCoverageComplete: boolPtr(true),
					},
					Issues: activeP0Issues,
				},
			},
			{
				name: "missing_export_observed_at",
				snap: Snapshot{
					Repository: repo,
					ObservedAt: &now,
					ControllerExport: &ControllerObservationExport{
						Schema:                ControllerObservationExportSchemaV1,
						Repository:            repo,
						Complete:              boolPtr(true),
						QueueCoverageComplete: boolPtr(true),
					},
					Issues: activeP0Issues,
				},
			},
			{
				name: "repository_mismatch",
				snap: Snapshot{
					Repository: repo,
					ObservedAt: &now,
					ControllerExport: &ControllerObservationExport{
						Schema:                ControllerObservationExportSchemaV1,
						Repository:            "synthetic/different-repo",
						ObservedAt:            &now,
						Complete:              boolPtr(true),
						QueueCoverageComplete: boolPtr(true),
					},
					Issues: activeP0Issues,
				},
			},
			{
				name: "zero_open_p0_with_absent_export",
				snap: Snapshot{
					Repository: repo,
					ObservedAt: &now,
					Issues:     zeroP0Issues,
				},
			},
			{
				name: "zero_open_p0_with_stale_export",
				snap: Snapshot{
					Repository: repo,
					ObservedAt: &now,
					ControllerExport: &ControllerObservationExport{
						Schema:                ControllerObservationExportSchemaV1,
						Repository:            repo,
						ObservedAt:            &stalePast,
						Complete:              boolPtr(true),
						QueueCoverageComplete: boolPtr(true),
					},
					Issues: zeroP0Issues,
				},
			},
			{
				name: "zero_open_p0_with_incomplete_issues_snapshot",
				snap: Snapshot{
					Repository: repo,
					ObservedAt: &now,
					ObservationCompleteness: &SnapshotObservationCompleteness{
						Issues: &CollectionObservationCompleteness{Complete: boolPtr(false)},
					},
					ControllerExport: &ControllerObservationExport{
						Schema:                ControllerObservationExportSchemaV1,
						Repository:            repo,
						ObservedAt:            &now,
						Complete:              boolPtr(true),
						QueueCoverageComplete: boolPtr(true),
					},
					Issues: zeroP0Issues,
				},
				wantOpenNil: true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := EvaluatePriorityP0GateWithPreemption(tc.snap, tc.snap.ControllerExport, nil)
				if got.GateState != P0GateStateIndeterminate {
					t.Fatalf("gate_state = %q, want %q", got.GateState, P0GateStateIndeterminate)
				}
				if got.EvidenceStatus != EvidenceStatusIndeterminate {
					t.Fatalf("evidence_status = %q, want %q", got.EvidenceStatus, EvidenceStatusIndeterminate)
				}
				if got.AutoResumeReady {
					t.Fatalf("auto_resume_ready = true on indeterminate evidence, want false")
				}
				if len(got.PreemptedStages) != 0 {
					t.Fatalf("expected empty preempted_stages on indeterminate evidence, got %v", got.PreemptedStages)
				}
				if len(got.MissingEvidence) == 0 {
					t.Fatalf("expected non-empty missing_evidence on indeterminate state")
				}
				if tc.wantOpenNil && got.OpenP0Count != nil {
					t.Fatalf("expected nil open_p0_count on incomplete issues snapshot, got %d", *got.OpenP0Count)
				}
				if got.RunnableCount != nil || got.InFlightCount != nil || got.BlockedCount != nil || got.InFlightNonP0Count != nil {
					t.Fatalf("unknown counts must be nil (never fabricated 0), got runnable=%v inflight=%v blocked=%v non_p0=%v",
						got.RunnableCount, got.InFlightCount, got.BlockedCount, got.InFlightNonP0Count)
				}

				raw, err := json.Marshal(got)
				if err != nil {
					t.Fatalf("marshal: %v", err)
				}
				var obj map[string]any
				if err := json.Unmarshal(raw, &obj); err != nil {
					t.Fatalf("unmarshal map: %v", err)
				}
				for _, k := range []string{"runnable_count", "in_flight_count", "blocked_count"} {
					if v, present := obj[k]; !present || v != nil {
						t.Fatalf("expected literal JSON null for %s, got present=%v val=%v", k, present, v)
					}
				}
				if tc.wantOpenNil {
					if v, present := obj["open_p0_count"]; !present || v != nil {
						t.Fatalf("expected literal JSON null for open_p0_count, got present=%v val=%v", present, v)
					}
				}
				if v, present := obj["in_flight_non_p0_count"]; present && v != nil {
					t.Fatalf("in_flight_non_p0_count must be nil/omitted on indeterminate evidence, never fabricated %v", v)
				}

				var roundTrip PriorityP0Diagnostics
				if err := json.Unmarshal(raw, &roundTrip); err != nil {
					t.Fatalf("round-trip unmarshal: %v", err)
				}
				if roundTrip.InFlightNonP0Count != nil {
					t.Fatalf("round-trip in_flight_non_p0_count = %d, want nil", *roundTrip.InFlightNonP0Count)
				}
			})
		}
	})

	t.Run("verified_auto_resume_when_open_p0_count_zero", func(t *testing.T) {
		// Exact 15m0s boundary skew is still within maxControllerSnapshotSkew.
		atBoundary := now.Add(-15 * time.Minute)
		baseSnap := func(nonP0Jobs []ControllerPendingJob) Snapshot {
			return Snapshot{
				Repository: repo,
				ObservedAt: &now,
				ObservationCompleteness: &SnapshotObservationCompleteness{
					Issues: &CollectionObservationCompleteness{Complete: boolPtr(true)},
				},
				ControllerExport: &ControllerObservationExport{
					Schema:                ControllerObservationExportSchemaV1,
					Repository:            repo,
					ObservedAt:            &atBoundary,
					Complete:              boolPtr(true),
					QueueCoverageComplete: boolPtr(true),
					ActiveNonP0Jobs:       nonP0Jobs,
				},
				Issues: []Issue{
					{Number: 1131, Title: "Resolved P0 incident", State: "closed", Labels: []string{"priority:p0", "type:capability"}},
					{Number: 1600, Title: "Queued non-P0 ready work", State: "open", Labels: []string{"stage:ready"}},
					{Number: 1601, Title: "Queued non-P0 PR review", State: "open", Labels: []string{"stage:review"}},
					{Number: 1602, Title: "Queued non-P0 capability verify", State: "open", Labels: []string{"type:capability", "stage:verify"}},
				},
			}
		}

		snapZero := baseSnap(nil)
		gotZero := EvaluatePriorityP0GateWithPreemption(snapZero, snapZero.ControllerExport, nil)
		if gotZero.GateState != P0GateStateInactive {
			t.Fatalf("gate_state = %q, want %q", gotZero.GateState, P0GateStateInactive)
		}
		if gotZero.EvidenceStatus != EvidenceStatusComplete {
			t.Fatalf("evidence_status = %q, want %q", gotZero.EvidenceStatus, EvidenceStatusComplete)
		}
		if !gotZero.AutoResumeReady {
			t.Fatalf("auto_resume_ready = false, want true when complete same-snapshot evidence confirms open_p0_count == 0")
		}
		if len(gotZero.PreemptedStages) != 0 {
			t.Fatalf("expected no preempted_stages when inactive, got %v", gotZero.PreemptedStages)
		}
		if gotZero.OpenP0Count == nil || *gotZero.OpenP0Count != 0 ||
			gotZero.RunnableCount == nil || *gotZero.RunnableCount != 0 ||
			gotZero.InFlightCount == nil || *gotZero.InFlightCount != 0 ||
			gotZero.BlockedCount == nil || *gotZero.BlockedCount != 0 {
			t.Fatalf("expected all P0 counts == 0, got %+v", gotZero)
		}
		if gotZero.InFlightNonP0Count == nil || *gotZero.InFlightNonP0Count != 0 {
			t.Fatalf("in_flight_non_p0_count = %v, want observed 0", gotZero.InFlightNonP0Count)
		}

		snapOne := baseSnap([]ControllerPendingJob{
			{JobID: "pf-ready-issue-1600-1", Repository: repo, Issue: 1600, Stage: "ready", Status: "running"},
		})
		gotOne := EvaluatePriorityP0GateWithPreemption(snapOne, snapOne.ControllerExport, nil)
		if gotOne.GateState != P0GateStateInactive || !gotOne.AutoResumeReady {
			t.Fatalf("expected inactive + auto_resume_ready=true, got state=%q resume=%v", gotOne.GateState, gotOne.AutoResumeReady)
		}
		if gotOne.InFlightNonP0Count == nil || *gotOne.InFlightNonP0Count != 1 {
			t.Fatalf("in_flight_non_p0_count = %v, want 1", gotOne.InFlightNonP0Count)
		}
	})

	t.Run("adr0001_backward_compatibility_preserved", func(t *testing.T) {
		in := loadP0FixtureInput(t, "p0-diagnostics.input.json")
		want := loadP0FixtureExpected(t, "p0-diagnostics.expected.json")

		// EvaluatePriorityP0Gate must preserve exact ADR-0001 output even if
		// ActiveNonP0Jobs is populated on the export.
		inCopy := in
		exportCopy := *in.Snapshot.ControllerExport
		exportCopy.ActiveNonP0Jobs = []ControllerPendingJob{
			{JobID: "pf-ready-issue-9999-1", Repository: in.Snapshot.Repository, Issue: 9999, Stage: "ready", Status: "running"},
		}
		inCopy.Snapshot.ControllerExport = &exportCopy

		gotLegacy := EvaluatePriorityP0Gate(inCopy.Snapshot, inCopy.Snapshot.ControllerExport, nil)
		if len(gotLegacy.PreemptedStages) != 0 || gotLegacy.InFlightNonP0Count != nil || gotLegacy.AutoResumeReady {
			t.Fatalf("EvaluatePriorityP0Gate unexpectedly set ADR-0004 fields: %+v", gotLegacy)
		}
		assertJSONSemanticEqual(t, "adr0001-p0-diagnostics", gotLegacy, *want.Report.PriorityP0)

		gotPreempt := EvaluatePriorityP0GateWithPreemption(inCopy.Snapshot, inCopy.Snapshot.ControllerExport, nil)
		if !reflect.DeepEqual(gotPreempt.PreemptedStages, wantStages) {
			t.Fatalf("EvaluatePriorityP0GateWithPreemption preempted_stages = %v, want %v", gotPreempt.PreemptedStages, wantStages)
		}
		if gotPreempt.InFlightNonP0Count == nil || *gotPreempt.InFlightNonP0Count != 1 {
			t.Fatalf("EvaluatePriorityP0GateWithPreemption in_flight_non_p0_count = %v, want 1", gotPreempt.InFlightNonP0Count)
		}
		if gotPreempt.AutoResumeReady {
			t.Fatalf("EvaluatePriorityP0GateWithPreemption auto_resume_ready = true, want false")
		}
	})
}
