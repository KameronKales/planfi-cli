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
