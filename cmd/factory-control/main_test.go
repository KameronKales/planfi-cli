package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	cap452 := factorycontrol.Issue{
		Number: 452,
		Title:  "Multi-year tax-aware retirement drawdown engine",
		State:  "open",
		Labels: []string{factorycontrol.LabelTypeCapability, "stage:decompose", "mix:feature"},
		Capability: &factorycontrol.CapabilityMeta{
			AcceptanceCriteria: []factorycontrol.AcceptanceCriterion{
				{ID: "AC-1", Description: "Policy ordering", Required: true},
			},
		},
	}
	specDigest452 := factorycontrol.ComputeSpecDigest(cap452)
	approveRaw, _ := json.Marshal(factorycontrol.ArchReviewVerdict{
		Issue:            452,
		Verdict:          "APPROVE",
		ADRIDs:           []string{},
		SpecDigestSHA256: specDigest452,
		ADRDigestSHA256:  factorycontrol.EmptyADRDigestSHA256,
		ReviewerIdentity: "claude/claude-opus-4-6",
		BlockingFindings: []string{},
	})
	cap452.Comments = []factorycontrol.Comment{
		{
			ID:                1,
			Author:            "architect-bot",
			AuthorAssociation: "OWNER",
			Body:              "<!-- planfi-arch-review: " + string(approveRaw) + " -->",
			CreatedAt:         time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC),
		},
	}

	snap := factorycontrol.Snapshot{
		Repository: "synthetic/planfi",
		MainRuns:   []factorycontrol.WorkflowRun{{ID: 1, Name: "CI", Status: "completed", Conclusion: "success", HeadSHA: "abc12345"}},
		Issues: []factorycontrol.Issue{
			cap452,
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

func TestCLIArchApprovalAndSpecDigestSubcommands(t *testing.T) {
	dir := t.TempDir()
	adrDir := filepath.Join(dir, "docs", "adr")
	if err := os.MkdirAll(adrDir, 0o755); err != nil {
		t.Fatal(err)
	}
	adrPath := filepath.Join(adrDir, "0003-arch-gate.md")
	if err := os.WriteFile(adrPath, []byte("# ADR-0003\nEnforce digest-bound arch approval.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC)
	capUnapproved := factorycontrol.Issue{
		Number: 900,
		Title:  "Enforce storage and ViewScope contract",
		Body:   "Add internal/storage/024.sql and ViewScope checks.",
		State:  "open",
		Labels: []string{factorycontrol.LabelTypeCapability, "stage:decompose", "mix:feature"},
		Capability: &factorycontrol.CapabilityMeta{
			AcceptanceCriteria: []factorycontrol.AcceptanceCriterion{{ID: "AC-1", Description: "Done", Required: true}},
		},
	}
	routineExempt := factorycontrol.Issue{
		Number: 901,
		Title:  "Fix typo in help text",
		Body:   "Small docs fix.",
		State:  "open",
		Labels: []string{"stage:ready", "mix:dx", factorycontrol.LabelScopeSingleSlice},
	}

	writeSnap := func(name string, issues []factorycontrol.Issue) string {
		p := filepath.Join(dir, name)
		raw, _ := json.Marshal(factorycontrol.Snapshot{
			Repository: "synthetic/planfi",
			MainRuns:   []factorycontrol.WorkflowRun{{ID: 1, Name: "CI", Status: "completed", Conclusion: "success", HeadSHA: "abc12345"}},
			Issues:     issues,
		})
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// 1. spec-digest computes canonical digests (exit 0), and exits 2 on missing ADR.
	snapPath := writeSnap("snap1.json", []factorycontrol.Issue{capUnapproved, routineExempt})
	var out, errOut bytes.Buffer
	if code := run([]string{"spec-digest", "--fixture", snapPath, "--issue", "900", "--root", dir, "--adr-ids", "ADR-0003"}, &out, &errOut); code != 0 {
		t.Fatalf("spec-digest exited %d: %s", code, errOut.String())
	}
	var digOut struct {
		Issue            int      `json:"issue"`
		SpecDigestSHA256 string   `json:"spec_digest_sha256"`
		ADRIDs           []string `json:"adr_ids"`
		ADRDigestSHA256  string   `json:"adr_digest_sha256"`
	}
	if err := json.Unmarshal(out.Bytes(), &digOut); err != nil {
		t.Fatal(err)
	}
	if digOut.Issue != 900 || len(digOut.SpecDigestSHA256) != 64 || len(digOut.ADRDigestSHA256) != 64 || len(digOut.ADRIDs) != 1 || digOut.ADRIDs[0] != "ADR-0003" {
		t.Fatalf("unexpected spec-digest output: %+v", digOut)
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"spec-digest", "--fixture", snapPath, "--issue", "900", "--root", dir, "--adr-ids", "ADR-9999"}, &out, &errOut); code != 2 {
		t.Fatalf("expected spec-digest exit 2 for missing ADR, got %d (%s)", code, errOut.String())
	}

	// 2. validate-arch-approval: exempt routine issue exits 0; unapproved capability exits 2.
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-arch-approval", "--fixture", snapPath, "--issue", "901", "--root", dir}, &out, &errOut); code != 0 {
		t.Fatalf("expected validate-arch-approval exit 0 for exempt issue, got %d: %s", code, errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-arch-approval", "--fixture", snapPath, "--issue", "900", "--root", dir}, &out, &errOut); code != 2 {
		t.Fatalf("expected validate-arch-approval exit 2 for missing approval, got %d: %s", code, errOut.String())
	}

	// 3. Hardened validate-decomposition exits 2 without valid architecture approval.
	planPath := filepath.Join(dir, "plan900.json")
	rawPlan, _ := json.Marshal(factorycontrol.DecompositionPlan{
		CapabilityIssue: 900,
		Slices: []factorycontrol.PlannedSlice{
			{
				Key:                "s1",
				Title:              "Slice 1",
				Outcome:            "Works",
				Scope:              "internal/storage",
				AcceptanceCriteria: []string{"AC-1"},
				RequiredTests:      []string{"TestS1"},
				SatisfiesCriteria:  []string{"AC-1"},
			},
		},
	})
	_ = os.WriteFile(planPath, rawPlan, 0o600)
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-decomposition", "--fixture", snapPath, "--issue", "900", "--plan", planPath, "--root", dir}, &out, &errOut); code != 2 {
		t.Fatalf("expected hardened validate-decomposition exit 2 without approval, got %d", code)
	}

	// 4. Add valid independent approval -> validate-arch-approval & validate-decomposition both exit 0;
	// self-approval (--spec-author) and spoofed reviewer (--expected-reviewer-group) exit 2.
	approveJSON, _ := json.Marshal(factorycontrol.ArchReviewVerdict{
		Issue:            900,
		Verdict:          "APPROVE",
		ADRIDs:           []string{"ADR-0003"},
		SpecDigestSHA256: digOut.SpecDigestSHA256,
		ADRDigestSHA256:  digOut.ADRDigestSHA256,
		ReviewerIdentity: "claude/claude-opus-4-6",
		BlockingFindings: []string{},
	})
	capApproved := capUnapproved
	capApproved.Comments = []factorycontrol.Comment{
		{
			ID:                1,
			Author:            "architect",
			AuthorAssociation: "OWNER",
			Body:              "<!-- planfi-arch-review: " + string(approveJSON) + " -->",
			CreatedAt:         now,
		},
	}
	approvedSnapPath := writeSnap("snap-approved.json", []factorycontrol.Issue{capApproved})

	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-arch-approval", "--fixture", approvedSnapPath, "--issue", "900", "--root", dir, "--spec-author", "openai/codex-5", "--expected-reviewer-group", "anthropic-claude"}, &out, &errOut); code != 0 {
		t.Fatalf("expected validate-arch-approval exit 0 for valid independent approval, got %d: %s", code, out.String()+errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-arch-approval", "--fixture", approvedSnapPath, "--issue", "900", "--root", dir, "--spec-author", "anthropic/claude-sonnet"}, &out, &errOut); code != 2 {
		t.Fatalf("expected validate-arch-approval exit 2 for same-family self-approval, got %d", code)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-arch-approval", "--fixture", approvedSnapPath, "--issue", "900", "--root", dir, "--expected-reviewer-group", "google-gemini"}, &out, &errOut); code != 2 {
		t.Fatalf("expected validate-arch-approval exit 2 for mismatched expected-reviewer-group, got %d", code)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-decomposition", "--fixture", approvedSnapPath, "--issue", "900", "--plan", planPath, "--root", dir, "--spec-author", "openai/codex-5", "--expected-reviewer-group", "anthropic-claude"}, &out, &errOut); code != 0 {
		t.Fatalf("expected hardened validate-decomposition exit 0 with valid approval, got %d: %s", code, out.String()+errOut.String())
	}

	// 5. Mutating ADR file makes approval stale -> exit 2.
	if err := os.WriteFile(adrPath, []byte("# ADR-0003\nMutated after approval.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-arch-approval", "--fixture", approvedSnapPath, "--issue", "900", "--root", dir}, &out, &errOut); code != 2 {
		t.Fatalf("expected validate-arch-approval exit 2 after ADR file edit, got %d", code)
	}

	// 6. REVISE and NEEDS_HUMAN exit 2.
	for _, verdict := range []string{"REVISE", "NEEDS_HUMAN"} {
		revJSON, _ := json.Marshal(factorycontrol.ArchReviewVerdict{
			Issue:            900,
			Verdict:          verdict,
			ADRIDs:           []string{},
			SpecDigestSHA256: digOut.SpecDigestSHA256,
			ADRDigestSHA256:  factorycontrol.EmptyADRDigestSHA256,
			ReviewerIdentity: "claude/claude-opus-4-6",
			BlockingFindings: []string{"Must resolve design defect"},
		})
		issV := capUnapproved
		issV.Comments = []factorycontrol.Comment{{ID: 1, AuthorAssociation: "OWNER", Body: "<!-- planfi-arch-review: " + string(revJSON) + " -->", CreatedAt: now}}
		pV := writeSnap("snap-"+verdict+".json", []factorycontrol.Issue{issV})
		out.Reset()
		errOut.Reset()
		if code := run([]string{"validate-arch-approval", "--fixture", pV, "--issue", "900", "--root", dir}, &out, &errOut); code != 2 {
			t.Fatalf("expected validate-arch-approval exit 2 for %s, got %d", verdict, code)
		}
	}
}
