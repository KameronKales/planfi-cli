package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/factorycontrol"
)

func TestCLIDrillAndFixtureOutputs(t *testing.T) {
	// 1. Built-in offline circuit-breaker drill.
	var out, errOut bytes.Buffer
	if code := run([]string{"drill"}, &out, &errOut); code != 0 {
		t.Fatalf("drill exited %d: %s", code, errOut.String())
	}
	var dec factorycontrol.Decision
	if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
		t.Fatalf("invalid drill JSON: %v\n%s", err, out.String())
	}
	if dec.CircuitBreaker != "open" || dec.Action != "incident_triage" {
		t.Fatalf("unexpected drill decision: %+v", dec)
	}

	// 2. Fixture-driven plan + --prometheus + --output + --fail-on-open.
	fixture := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "circuit_breaker_drill.json")
	promFile := filepath.Join(t.TempDir(), "metrics.prom")
	out.Reset()
	errOut.Reset()
	code := run([]string{"status", "--fixture", fixture, "--prometheus", "--output", promFile, "--fail-on-open"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("expected exit 2 on --fail-on-open, got %d (%s)", code, errOut.String())
	}
	if !strings.Contains(out.String(), "planfi_factory_circuit_breaker_open 1") {
		t.Fatalf("missing expected prometheus gauge:\n%s", out.String())
	}
	saved, err := os.ReadFile(promFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(saved) != out.String() {
		t.Fatalf("output file did not match stdout")
	}

	// 3. Resume-in-place fixture via CLI plan.
	resumeFixture := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "resume_pr.json")
	out.Reset()
	errOut.Reset()
	if code := run([]string{"plan", "--fixture", resumeFixture}, &out, &errOut); code != 0 {
		t.Fatalf("plan exited %d: %s", code, errOut.String())
	}
	var resumeDec factorycontrol.Decision
	if err := json.Unmarshal(out.Bytes(), &resumeDec); err != nil {
		t.Fatal(err)
	}
	if resumeDec.Action != "resume_pr" || resumeDec.SelectedIssue == nil || resumeDec.SelectedIssue.ExistingPR != 404 {
		t.Fatalf("unexpected resume plan: %+v", resumeDec)
	}

	// 4. Failure-attempt brief in both JSON and Markdown formats.
	out.Reset()
	errOut.Reset()
	if code := run([]string{"brief", "--fixture", resumeFixture, "--issue", "401", "--format", "markdown"}, &out, &errOut); code != 0 {
		t.Fatalf("brief markdown exited %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "## Prior Attempts & Blocking Findings") || !strings.Contains(out.String(), "PR #404") {
		t.Fatalf("unexpected brief markdown:\n%s", out.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"brief", "--fixture", resumeFixture, "--issue", "401", "--format", "json"}, &out, &errOut); code != 0 {
		t.Fatalf("brief json exited %d: %s", code, errOut.String())
	}
	var briefJSON factorycontrol.FailureBrief
	if err := json.Unmarshal(out.Bytes(), &briefJSON); err != nil {
		t.Fatal(err)
	}
	if briefJSON.IssueNumber != 401 || briefJSON.AttemptCount != 1 {
		t.Fatalf("unexpected brief JSON: %+v", briefJSON)
	}
}

func TestCLICapabilitySubcommands(t *testing.T) {
	dir := t.TempDir()
	snap := factorycontrol.Snapshot{
		Repository: "synthetic/planfi",
		MainRuns:   []factorycontrol.WorkflowRun{{ID: 1, Name: "CI", Status: "completed", Conclusion: "success", HeadSHA: "abc12345"}},
		Issues: []factorycontrol.Issue{
			{
				Number: 452,
				Title:  "Multi-year tax-aware retirement drawdown engine",
				State:  "open",
				Labels: []string{factorycontrol.LabelTypeCapability, "stage:decompose", "mix:feature"},
				Capability: &factorycontrol.CapabilityMeta{
					AcceptanceCriteria: []factorycontrol.AcceptanceCriterion{
						{ID: "AC-1", Description: "Policy ordering", Required: true},
					},
				},
			},
			{
				Number: 451,
				Title:  "State income tax engine",
				State:  "open",
				Labels: []string{"stage:spec", "mix:feature"},
			},
		},
	}
	snapPath := filepath.Join(dir, "snapshot.json")
	rawSnap, _ := json.Marshal(snap)
	if err := os.WriteFile(snapPath, rawSnap, 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. plan --enable-capabilities routes #452 to decompose_capability.
	var out, errOut bytes.Buffer
	if code := run([]string{"plan", "--fixture", snapPath, "--enable-capabilities"}, &out, &errOut); code != 0 {
		t.Fatalf("plan exited %d: %s", code, errOut.String())
	}
	var dec factorycontrol.Decision
	if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
		t.Fatal(err)
	}
	if dec.Action != "decompose_capability" || dec.SelectedIssue == nil || dec.SelectedIssue.Number != 452 {
		t.Fatalf("unexpected capability plan: %+v", dec)
	}

	// 2. validate-decomposition: valid plan exits 0, invalid exits 2.
	validPlanPath := filepath.Join(dir, "plan-valid.json")
	validPlan, _ := json.Marshal(factorycontrol.DecompositionPlan{
		CapabilityIssue: 452,
		Slices: []factorycontrol.PlannedSlice{
			{
				Key:                "s1",
				Title:              "Policy ordering",
				Outcome:            "Deterministic ordering works",
				Scope:              "internal/retirement",
				AcceptanceCriteria: []string{"Ordering passes"},
				RequiredTests:      []string{"TestOrder"},
				SatisfiesCriteria:  []string{"AC-1"},
			},
		},
	})
	_ = os.WriteFile(validPlanPath, validPlan, 0o600)
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-decomposition", "--fixture", snapPath, "--issue", "452", "--plan", validPlanPath}, &out, &errOut); code != 0 {
		t.Fatalf("validate-decomposition valid exited %d: %s", code, errOut.String())
	}

	badPlanPath := filepath.Join(dir, "plan-bad.json")
	badPlan, _ := json.Marshal(factorycontrol.DecompositionPlan{CapabilityIssue: 452, Slices: []factorycontrol.PlannedSlice{{Key: "s1"}}})
	_ = os.WriteFile(badPlanPath, badPlan, 0o600)
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-decomposition", "--fixture", snapPath, "--issue", "452", "--plan", badPlanPath}, &out, &errOut); code != 2 {
		t.Fatalf("expected validate-decomposition invalid exit 2, got %d", code)
	}

	// 3. validate-completeness: valid report exits 0, stale SHA exits 2.
	reportPath := filepath.Join(dir, "report.json")
	rep, _ := json.Marshal(factorycontrol.CompletenessReport{
		CapabilityIssue:  452,
		VerificationSHA:  "abc12345",
		Verdict:          "complete",
		CriteriaTotal:    1,
		CriteriaVerified: 1,
		Criteria: []factorycontrol.CriterionEvidence{
			{Criterion: "AC-1", Status: factorycontrol.CriterionImplementedVerified, Evidence: "TestOrder passes"},
		},
	})
	_ = os.WriteFile(reportPath, rep, 0o600)
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-completeness", "--fixture", snapPath, "--issue", "452", "--report", reportPath, "--head-sha", "abc12345"}, &out, &errOut); code != 0 {
		t.Fatalf("validate-completeness valid exited %d: %s", code, errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-completeness", "--fixture", snapPath, "--issue", "452", "--report", reportPath, "--head-sha", "ffffffff"}, &out, &errOut); code != 2 {
		t.Fatalf("expected validate-completeness stale SHA exit 2, got %d", code)
	}

	// 4. migrate dry-run recommends #451 for migration and skips #452 (already capability).
	out.Reset()
	errOut.Reset()
	if code := run([]string{"migrate", "--fixture", snapPath}, &out, &errOut); code != 0 {
		t.Fatalf("migrate exited %d: %s", code, errOut.String())
	}
	var mig factorycontrol.MigrationReport
	if err := json.Unmarshal(out.Bytes(), &mig); err != nil {
		t.Fatal(err)
	}
	if !mig.DryRun || mig.RecommendedMigrate != 1 {
		t.Fatalf("unexpected migrate report: %+v", mig)
	}
}
