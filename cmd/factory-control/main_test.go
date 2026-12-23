package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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

func TestCLIValidateCompletenessArchitecturalInvariants(t *testing.T) {
	dir := t.TempDir()
	adrDir := filepath.Join(dir, "custom-adrs")
	if err := os.MkdirAll(adrDir, 0o755); err != nil {
		t.Fatal(err)
	}
	adrContent := "# ADR-0001: Composable Visibility Policies\n\n" +
		"- **ADR-ID:** `ADR-0001`\n" +
		"- **Status:** `Accepted`\n" +
		"- **Invariants:** `INV-0001-01, INV-0001-02`\n\n" +
		"## 7. Explicit Invariants\n\n" +
		"| ID | Statement | Enforcement | Verification |\n" +
		"| --- | --- | --- | --- |\n" +
		"| `INV-0001-01` | Read-only ViewScope enforces authorization notice. | `test` | `go test ./planning` |\n" +
		"| `INV-0001-02` | Reuse canonical projections. | `test` | `go test ./cli` |\n"
	adrFile := filepath.Join(adrDir, "0001-visibility-policies.md")
	if err := os.WriteFile(adrFile, []byte(adrContent), 0o600); err != nil {
		t.Fatal(err)
	}

	digest, _ := factorycontrol.ComputeADRDigest([]string{"ADR-0001"}, map[string]string{"ADR-0001": adrContent})
	headSHA := "abcdef1234567890abcdef1234567890abcdef12"

	parent := factorycontrol.Issue{
		Number: 779,
		Title:  "C8: Composable visibility policies",
		State:  "open",
		Labels: []string{factorycontrol.LabelTypeCapability, factorycontrol.LabelStageVerify, "mix:feature"},
		Capability: &factorycontrol.CapabilityMeta{
			AcceptanceCriteria: []factorycontrol.AcceptanceCriterion{
				{ID: "AC-1", Description: "Visibility policy evaluation", Required: true},
			},
			ApprovedADRIDs: []string{"ADR-0001"},
		},
	}
	legacyParent := factorycontrol.Issue{
		Number: 452,
		Title:  "Legacy pre-ADR capability",
		State:  "open",
		Labels: []string{factorycontrol.LabelTypeCapability, factorycontrol.LabelStageVerify, "mix:feature"},
		Capability: &factorycontrol.CapabilityMeta{
			AcceptanceCriteria: []factorycontrol.AcceptanceCriterion{
				{ID: "AC-1", Description: "Done", Required: true},
			},
		},
	}

	snapPath := filepath.Join(dir, "snapshot.json")
	rawSnap, _ := json.Marshal(factorycontrol.Snapshot{
		Repository: "synthetic/planfi",
		MainRuns:   []factorycontrol.WorkflowRun{{ID: 1, Name: "CI", Status: "completed", Conclusion: "success", HeadSHA: headSHA}},
		Issues:     []factorycontrol.Issue{parent, legacyParent},
	})
	if err := os.WriteFile(snapPath, rawSnap, 0o600); err != nil {
		t.Fatal(err)
	}

	writeReport := func(name string, rep factorycontrol.CompletenessReport) string {
		p := filepath.Join(dir, name)
		raw, _ := json.Marshal(rep)
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	validReport := factorycontrol.CompletenessReport{
		CapabilityIssue:  779,
		VerificationSHA:  headSHA,
		Verdict:          "complete",
		CriteriaTotal:    1,
		CriteriaVerified: 1,
		Criteria: []factorycontrol.CriterionEvidence{
			{Criterion: "AC-1", Status: factorycontrol.CriterionImplementedVerified, Evidence: "TestPolicy passes", VerifiedSHA: headSHA},
		},
		ADRIDs:          []string{"ADR-0001"},
		ADRDigestSHA256: digest,
		ArchitecturalChecks: []factorycontrol.ArchitecturalCheckEvidence{
			{ID: "INV-0001-01", Category: factorycontrol.ArchCheckCategoryADRInvariant, ADRID: "ADR-0001", Status: factorycontrol.ArchCheckVerified, Evidence: "TestViewScope passes", VerifiedSHA: headSHA},
			{ID: "INV-0001-02", Category: factorycontrol.ArchCheckCategoryADRInvariant, ADRID: "ADR-0001", Status: factorycontrol.ArchCheckVerified, Evidence: "TestReuse passes", VerifiedSHA: headSHA},
			{ID: "COMP-1", Category: factorycontrol.ArchCheckCategoryCrossDomainComposition, Status: factorycontrol.ArchCheckVerified, Evidence: "Cross-domain test passes", VerifiedSHA: headSHA},
			{ID: "EXT-1", Category: factorycontrol.ArchCheckCategoryExtensionUseCase, Status: factorycontrol.ArchCheckVerified, Evidence: "CLI/Go/MCP verified", VerifiedSHA: headSHA},
			{ID: "TRUST-1", Category: factorycontrol.ArchCheckCategoryTrustBoundary, Status: factorycontrol.ArchCheckVerified, Evidence: "Trust boundary verified", VerifiedSHA: headSHA},
		},
	}
	validRepPath := writeReport("valid-arch.json", validReport)

	// 1. Valid ADR-verified report with --adr-dir, --adr-ids, --expected-adr-digest exits 0.
	var out, errOut bytes.Buffer
	code := run([]string{
		"validate-completeness",
		"--fixture", snapPath,
		"--issue", "779",
		"--report", validRepPath,
		"--head-sha", headSHA,
		"--adr-dir", adrDir,
		"--adr-ids", "ADR-0001",
		"--expected-adr-digest", digest,
	}, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0 for valid ADR-verified report, got %d: %s%s", code, out.String(), errOut.String())
	}

	// 2. Missing invariant exits 2 with missing_invariants and error_codes in JSON.
	missingInvRep := validReport
	missingInvRep.ArchitecturalChecks = validReport.ArchitecturalChecks[1:]
	missingInvPath := writeReport("missing-inv.json", missingInvRep)
	out.Reset()
	errOut.Reset()
	code = run([]string{
		"validate-completeness",
		"--fixture", snapPath,
		"--issue", "779",
		"--report", missingInvPath,
		"--head-sha", headSHA,
		"--adr-dir", adrDir,
	}, &out, &errOut)
	if code != 2 {
		t.Fatalf("expected exit 2 for missing invariant, got %d", code)
	}
	var res factorycontrol.CompletenessValidationResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("parse result JSON: %v\n%s", err, out.String())
	}
	if res.Valid || len(res.MissingInvariants) != 1 || res.MissingInvariants[0] != "INV-0001-01" {
		t.Fatalf("expected missing_invariants=[INV-0001-01], got %+v", res)
	}

	// 3. Stale ADR digest exits 2 with stale_adr_revision: true.
	out.Reset()
	errOut.Reset()
	code = run([]string{
		"validate-completeness",
		"--fixture", snapPath,
		"--issue", "779",
		"--report", validRepPath,
		"--head-sha", headSHA,
		"--adr-dir", adrDir,
		"--expected-adr-digest", strings.Repeat("a", 64),
	}, &out, &errOut)
	if code != 2 {
		t.Fatalf("expected exit 2 for stale ADR digest, got %d", code)
	}
	res = factorycontrol.CompletenessValidationResult{}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.StaleADRRevision {
		t.Fatalf("expected stale_adr_revision=true, got %+v", res)
	}

	// 4. Misclassified trust_boundary violation in optional_improvements exits 2 with blocking_violation_misclassified.
	misclassRep := validReport
	misclassRep.OptionalImprovements = []factorycontrol.BlockingGap{
		{Criterion: "TRUST-1", Category: factorycontrol.ArchCheckCategoryTrustBoundary, Severity: "non_blocking", Description: "Downgraded", Evidence: "failed"},
	}
	misclassPath := writeReport("misclass.json", misclassRep)
	out.Reset()
	errOut.Reset()
	code = run([]string{
		"validate-completeness",
		"--fixture", snapPath,
		"--issue", "779",
		"--report", misclassPath,
		"--head-sha", headSHA,
		"--adr-dir", adrDir,
	}, &out, &errOut)
	if code != 2 {
		t.Fatalf("expected exit 2 for misclassified trust_boundary violation, got %d", code)
	}
	if !strings.Contains(out.String(), "blocking_violation_misclassified") {
		t.Fatalf("expected blocking_violation_misclassified in output:\n%s", out.String())
	}

	// 5. Legacy pre-ADR capability exits 0 without --require-arch-checks, and exits 2 with --require-arch-checks.
	legacyRepPath := writeReport("legacy.json", factorycontrol.CompletenessReport{
		CapabilityIssue:  452,
		VerificationSHA:  headSHA,
		Verdict:          "complete",
		CriteriaTotal:    1,
		CriteriaVerified: 1,
		Criteria: []factorycontrol.CriterionEvidence{
			{Criterion: "AC-1", Status: factorycontrol.CriterionImplementedVerified, Evidence: "ok"},
		},
	})
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-completeness", "--fixture", snapPath, "--issue", "452", "--report", legacyRepPath, "--head-sha", headSHA}, &out, &errOut); code != 0 {
		t.Fatalf("expected exit 0 for legacy pre-ADR capability, got %d: %s%s", code, out.String(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-completeness", "--fixture", snapPath, "--issue", "452", "--report", legacyRepPath, "--head-sha", headSHA, "--require-arch-checks"}, &out, &errOut); code != 2 {
		t.Fatalf("expected exit 2 for legacy report when --require-arch-checks is set, got %d", code)
	}

	// 5b. Zero-ADR report under --require-arch-checks requires EmptyADRDigestSHA256.
	forcedZeroADRRep := factorycontrol.CompletenessReport{
		CapabilityIssue:  452,
		VerificationSHA:  headSHA,
		Verdict:          "complete",
		CriteriaTotal:    1,
		CriteriaVerified: 1,
		Criteria: []factorycontrol.CriterionEvidence{
			{Criterion: "AC-1", Status: factorycontrol.CriterionImplementedVerified, Evidence: "ok", VerifiedSHA: headSHA},
		},
		ArchitecturalChecks: []factorycontrol.ArchitecturalCheckEvidence{
			{ID: "COMP-1", Category: factorycontrol.ArchCheckCategoryCrossDomainComposition, Status: factorycontrol.ArchCheckVerified, Evidence: "ok", VerifiedSHA: headSHA},
			{ID: "EXT-1", Category: factorycontrol.ArchCheckCategoryExtensionUseCase, Status: factorycontrol.ArchCheckVerified, Evidence: "ok", VerifiedSHA: headSHA},
			{ID: "TRUST-1", Category: factorycontrol.ArchCheckCategoryTrustBoundary, Status: factorycontrol.ArchCheckVerified, Evidence: "ok", VerifiedSHA: headSHA},
		},
	}
	forcedNoDigestPath := writeReport("forced-no-digest.json", forcedZeroADRRep)
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-completeness", "--fixture", snapPath, "--issue", "452", "--report", forcedNoDigestPath, "--head-sha", headSHA, "--require-arch-checks"}, &out, &errOut); code != 2 {
		t.Fatalf("expected exit 2 for --require-arch-checks missing empty ADR digest, got %d: %s", code, out.String())
	}
	forcedZeroADRRep.ADRDigestSHA256 = factorycontrol.EmptyADRDigestSHA256
	forcedEmptyDigestPath := writeReport("forced-empty-digest.json", forcedZeroADRRep)
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-completeness", "--fixture", snapPath, "--issue", "452", "--report", forcedEmptyDigestPath, "--head-sha", headSHA, "--require-arch-checks"}, &out, &errOut); code != 0 {
		t.Fatalf("expected exit 0 for --require-arch-checks with EmptyADRDigestSHA256, got %d: %s%s", code, out.String(), errOut.String())
	}

	// 6. Invalid JSON report exits 1.
	badJSONPath := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badJSONPath, []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate-completeness", "--fixture", snapPath, "--issue", "779", "--report", badJSONPath, "--head-sha", headSHA}, &out, &errOut); code != 1 {
		t.Fatalf("expected exit 1 for malformed report JSON, got %d", code)
	}
}

func TestCLIRolloutAudit(t *testing.T) {
	dir := t.TempDir()
	storageDir := filepath.Join(dir, "internal", "storage")
	if err := os.MkdirAll(storageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storageDir, "023.sql"), []byte("-- v23\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	checklistPath := filepath.Join(dir, "checklist.md")
	if err := os.WriteFile(checklistPath, []byte("# Checklist\n- #930\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	writeJSON := func(name string, v any) string {
		p := filepath.Join(dir, name)
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Snapshot 1: has ONLY a heuristic prose hint + unenrolled maintainer draft (zero blocking conflicts).
	snapHeuristicOnly := writeJSON("snap-heuristic.json", factorycontrol.Snapshot{
		Repository: "synthetic/planfi-cli",
		Issues: []factorycontrol.Issue{
			{Number: 1032, Title: "Prereq 1032", State: "closed"},
			{Number: 1033, Title: "Prereq 1033", State: "closed"},
			{Number: 1038, Title: "Rollout audit", State: "open", Labels: []string{"stage:ready", "priority:p0"}},
			{Number: 1011, Title: "Prose-only slice", Body: "Mentions 022.sql in prose.", State: "open", Labels: []string{factorycontrol.LabelTypeSlice, "stage:ready"}},
			{Number: 930, Title: "Queued spec", State: "open", Labels: []string{factorycontrol.LabelTypeCapability, "stage:spec", "risk:high"}},
			{Number: 1100, Title: "Maintainer draft", State: "open", Author: "owner", AuthorAssociation: "OWNER"},
		},
	})

	// Snapshot 2: has a declared blocking migration conflict on #984.
	snapBlocking := writeJSON("snap-blocking.json", factorycontrol.Snapshot{
		Repository: "synthetic/planfi-cli",
		Issues: []factorycontrol.Issue{
			{Number: 1032, Title: "Prereq 1032", State: "closed"},
			{Number: 1033, Title: "Prereq 1033", State: "closed"},
			{
				Number: 984,
				Title:  "Declared occupied migration",
				Body:   `<!-- planfi-migration-target: {"file":"022.sql"} -->`,
				State:  "open",
				Labels: []string{factorycontrol.LabelTypeSlice, "stage:ready"},
			},
		},
	})

	policyFile := writeJSON("policy.json", factorycontrol.RolloutPolicy{
		SelfIssue:          1038,
		Phase0PrereqIssues: []int{1032, 1033, 1038},
		Phase2PrereqIssues: []int{1032, 1033, 1038},
	})

	// 1. Heuristic-only + unenrolled draft with --fail-on-conflicts exits 0, JSON has schema & dry_run=true.
	outJSONFile := filepath.Join(dir, "audit.json")
	var out, errOut bytes.Buffer
	code := run([]string{
		"rollout-audit",
		"--fixture", snapHeuristicOnly,
		"--root", dir,
		"--policy", policyFile,
		"--checklist-doc", checklistPath,
		"--controller-flags-deployed",
		"--shadow-soak-verified",
		"--format", "json",
		"--fail-on-conflicts",
		"--output", outJSONFile,
	}, &out, &errOut)
	if code != 0 {
		t.Fatalf("heuristic-only --fail-on-conflicts exited %d, want 0 (%s)", code, errOut.String())
	}
	var report factorycontrol.RolloutAuditReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out.String())
	}
	if report.Schema != factorycontrol.RolloutAuditSchemaVersion || !report.DryRun {
		t.Fatalf("unexpected report header: schema=%q dry_run=%v", report.Schema, report.DryRun)
	}
	if report.Summary.BlockingConflictsCount != 0 || report.Summary.HeuristicConflictsCount != 1 || report.Summary.UnenrolledIssuesCount != 1 {
		t.Fatalf("unexpected heuristic-only summary: %+v", report.Summary)
	}
	for _, p := range report.PhaseReadiness {
		if !p.Ready {
			t.Fatalf("expected phase %s ready with CLI attestation overrides, got %+v", p.Phase, p)
		}
	}
	savedJSON, err := os.ReadFile(outJSONFile)
	if err != nil || string(savedJSON) != out.String() {
		t.Fatalf("--output JSON file mismatch (err=%v)", err)
	}

	// 2. Declared blocking conflict with --fail-on-conflicts exits 2 (and without --fail-on-conflicts exits 0).
	out.Reset()
	errOut.Reset()
	code = run([]string{
		"rollout-audit",
		"--fixture", snapBlocking,
		"--root", dir,
		"--self-issue", "1038",
		"--phase0-prereqs", "1032,1033",
		"--phase2-prereqs", "1032,1033",
		"--format", "markdown",
		"--fail-on-conflicts",
	}, &out, &errOut)
	if code != 2 {
		t.Fatalf("declared blocking conflict --fail-on-conflicts exited %d, want 2 (%s)", code, errOut.String())
	}
	if !strings.Contains(out.String(), "# Architecture-Gate Rollout Audit") || !strings.Contains(out.String(), "occupied_storage_migration") {
		t.Fatalf("unexpected markdown output:\n%s", out.String())
	}

	out.Reset()
	errOut.Reset()
	code = run([]string{"rollout-audit", "--fixture", snapBlocking, "--root", dir}, &out, &errOut)
	if code != 0 {
		t.Fatalf("without --fail-on-conflicts exited %d, want 0 (%s)", code, errOut.String())
	}

	// 3. Invalid --format exits 2.
	out.Reset()
	errOut.Reset()
	if code := run([]string{"rollout-audit", "--fixture", snapHeuristicOnly, "--format", "xml"}, &out, &errOut); code != 2 {
		t.Fatalf("invalid --format exited %d, want 2", code)
	}

	// 4. Invalid policy rule exits 2.
	badPolicyFile := writeJSON("bad-policy.json", factorycontrol.RolloutPolicy{
		ConflictRules: []factorycontrol.ConflictRule{{Code: "", Pattern: "x", RecommendedAction: "act"}},
	})
	out.Reset()
	errOut.Reset()
	if code := run([]string{"rollout-audit", "--fixture", snapHeuristicOnly, "--root", dir, "--policy", badPolicyFile}, &out, &errOut); code != 2 {
		t.Fatalf("invalid policy rule exited %d, want 2 (%s)", code, errOut.String())
	}

	// 5. Invalid --phase0-prereqs CSV exits 2.
	out.Reset()
	errOut.Reset()
	if code := run([]string{"rollout-audit", "--fixture", snapHeuristicOnly, "--phase0-prereqs", "abc"}, &out, &errOut); code != 2 {
		t.Fatalf("invalid --phase0-prereqs exited %d, want 2", code)
	}

	// 6. Missing fixture exits 1.
	out.Reset()
	errOut.Reset()
	if code := run([]string{"rollout-audit", "--fixture", filepath.Join(dir, "missing.json")}, &out, &errOut); code != 1 {
		t.Fatalf("missing fixture exited %d, want 1", code)
	}
}

func TestCLIRolloutAuditLiveModeCommentsAndOlderPrereqs(t *testing.T) {
	dir := t.TempDir()
	storageDir := filepath.Join(dir, "internal", "storage")
	if err := os.MkdirAll(storageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storageDir, "023.sql"), []byte("-- v23\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	retargeted := false
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/owner/repo/actions/workflows":
			_, _ = w.Write([]byte(`{"workflows":[]}`))
		case "/repos/owner/repo/issues":
			state := r.URL.Query().Get("state")
			if state == "open" {
				_, _ = w.Write([]byte(`[
					{"number":410,"title":"Open review slice","state":"open","comments":101,"labels":[{"name":"stage:review"}]}
				]`))
				return
			}
			// Older closed prerequisite #813 is intentionally omitted from the recent closed page.
			_, _ = w.Write([]byte(`[]`))
		case "/repos/owner/repo/issues/410/comments":
			page := r.URL.Query().Get("page")
			if page == "" || page == "1" {
				if retargeted {
					w.Header().Set("Link", fmt.Sprintf(`<%s/repos/owner/repo/issues/410/comments?per_page=100&page=2>; rel="next"`, server.URL))
				}
				_, _ = w.Write([]byte(`[
					{"id":1,"body":"<!-- planfi-migration-target: {\"file\":\"022.sql\"} -->","author_association":"OWNER","created_at":"2026-12-23T01:00:00Z","user":{"login":"maintainer"}}
				]`))
				return
			}
			if page == "2" && retargeted {
				_, _ = w.Write([]byte(`[
					{"id":2,"body":"<!-- planfi-migration-target: {\"file\":\"024.sql\"} -->","author_association":"OWNER","created_at":"2026-12-23T02:00:00Z","user":{"login":"maintainer"}}
				]`))
				return
			}
			_, _ = w.Write([]byte(`[]`))
		case "/repos/owner/repo/issues/813":
			_, _ = w.Write([]byte(`{"number":813,"title":"Older closed prereq","state":"closed"}`))
		case "/repos/owner/repo/pulls":
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	// 1. Open stage:review issue with OWNER comment declaring 022.sql -> exits 2 under --fail-on-conflicts.
	var out, errOut bytes.Buffer
	code := run([]string{
		"rollout-audit",
		"--repo", "owner/repo",
		"--api-url", server.URL,
		"--root", dir,
		"--phase0-prereqs", "813",
		"--phase2-prereqs", "813",
		"--controller-flags-deployed",
		"--shadow-soak-verified",
		"--fail-on-conflicts",
	}, &out, &errOut)
	if code != 2 {
		t.Fatalf("live stage:review blocking conflict exited %d, want 2 (out=%s err=%s)", code, out.String(), errOut.String())
	}
	var rep1 factorycontrol.RolloutAuditReport
	if err := json.Unmarshal(out.Bytes(), &rep1); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if rep1.Summary.BlockingConflictsCount != 1 || !rep1.PhaseReadiness[0].Ready {
		t.Fatalf("expected 1 blocking conflict and phase0 ready via hydrated #813, got summary=%+v phase0=%+v", rep1.Summary, rep1.PhaseReadiness[0])
	}

	// 2. Page-2 OWNER comment retargets to 024.sql -> exits 0 and all 3 phases ready.
	retargeted = true
	out.Reset()
	errOut.Reset()
	code = run([]string{
		"rollout-audit",
		"--repo", "owner/repo",
		"--api-url", server.URL,
		"--root", dir,
		"--phase0-prereqs", "813",
		"--phase2-prereqs", "813",
		"--controller-flags-deployed",
		"--shadow-soak-verified",
		"--fail-on-conflicts",
	}, &out, &errOut)
	if code != 0 {
		t.Fatalf("live page-2 retarget exited %d, want 0 (out=%s err=%s)", code, out.String(), errOut.String())
	}
	var rep2 factorycontrol.RolloutAuditReport
	if err := json.Unmarshal(out.Bytes(), &rep2); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if rep2.Summary.BlockingConflictsCount != 0 {
		t.Fatalf("expected 0 blocking conflicts after page-2 retarget, got %+v", rep2.ConcreteConflicts)
	}
	for _, p := range rep2.PhaseReadiness {
		if !p.Ready {
			t.Fatalf("expected phase %s ready after page-2 retarget and hydrated #813, got %+v", p.Phase, p)
		}
	}
}

func TestCLIEvaluateEscalation(t *testing.T) {
	incidentFixture := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "escalation", "v1", "incident.input.json")
	indeterminateP0Fixture := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "escalation", "v1", "p0-github-only-indeterminate.input.json")

	// 1. Repeated offline JSON invocations are byte-identical.
	var out1, err1, out2, err2 bytes.Buffer
	code1 := run([]string{"evaluate-escalation", "--fixture", incidentFixture, "--include-p0", "--format", "json"}, &out1, &err1)
	code2 := run([]string{"evaluate-escalation", "--fixture", incidentFixture, "--include-p0", "--format", "json"}, &out2, &err2)
	if code1 != 0 || code2 != 0 {
		t.Fatalf("incident fixture exited %d/%d, want 0 (err=%s)", code1, code2, err1.String())
	}
	if out1.String() != out2.String() {
		t.Fatalf("repeated CLI invocations are not byte-identical")
	}
	var rep factorycontrol.EscalationReport
	if err := json.Unmarshal(out1.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	if !rep.DryRun || rep.Schema != factorycontrol.FactoryEscalationSchemaV1 || len(rep.Issues) != 4 {
		t.Fatalf("unexpected report header/issues: dry_run=%t schema=%q issues=%d", rep.DryRun, rep.Schema, len(rep.Issues))
	}

	// 2. Markdown rendering + --output file write.
	mdOutFile := filepath.Join(t.TempDir(), "escalation.md")
	var mdOut, mdErr bytes.Buffer
	if code := run([]string{"evaluate-escalation", "--fixture", incidentFixture, "--include-p0", "--format", "markdown", "--output", mdOutFile}, &mdOut, &mdErr); code != 0 {
		t.Fatalf("markdown mode exited %d: %s", code, mdErr.String())
	}
	if !strings.Contains(mdOut.String(), "# Factory Escalation Evaluation") {
		t.Fatalf("missing Markdown heading: %s", mdOut.String())
	}
	written, err := os.ReadFile(mdOutFile)
	if err != nil || string(written) != mdOut.String() {
		t.Fatalf("--output file mismatch: err=%v", err)
	}

	// 3. Unknown --issue exits 2; missing --fixture exits 1; invalid --policy exits 2.
	var tmpOut, tmpErr bytes.Buffer
	if code := run([]string{"evaluate-escalation", "--fixture", incidentFixture, "--issue", "999999"}, &tmpOut, &tmpErr); code != 2 {
		t.Fatalf("unknown --issue exited %d, want 2", code)
	}
	tmpOut.Reset()
	tmpErr.Reset()
	if code := run([]string{"evaluate-escalation", "--fixture", filepath.Join(t.TempDir(), "missing.json")}, &tmpOut, &tmpErr); code != 1 {
		t.Fatalf("missing --fixture exited %d, want 1", code)
	}
	badPolicyFile := filepath.Join(t.TempDir(), "bad-policy.json")
	_ = os.WriteFile(badPolicyFile, []byte(`{"policy_version":"","max_corrective_retries":0}`), 0o600)
	tmpOut.Reset()
	tmpErr.Reset()
	if code := run([]string{"evaluate-escalation", "--fixture", incidentFixture, "--policy", badPolicyFile}, &tmpOut, &tmpErr); code != 2 {
		t.Fatalf("invalid --policy exited %d, want 2", code)
	}

	// 4. --fail-on-deadlock: indeterminate P0 exits 0; confirmed deadlocked P0 exits 2.
	tmpOut.Reset()
	tmpErr.Reset()
	if code := run([]string{"evaluate-escalation", "--fixture", indeterminateP0Fixture, "--include-p0", "--fail-on-deadlock"}, &tmpOut, &tmpErr); code != 0 {
		t.Fatalf("indeterminate P0 with --fail-on-deadlock exited %d, want 0 (err=%s)", code, tmpErr.String())
	}
	deadlockFile := filepath.Join(t.TempDir(), "deadlock.json")
	_ = os.WriteFile(deadlockFile, []byte(`{
		"repository": "synthetic/planfi-cli",
		"observed_at": "2026-12-23T12:00:00Z",
		"controller_export": {
			"schema": "controller-observation-export/v1",
			"repository": "synthetic/planfi-cli",
			"observed_at": "2026-12-23T12:00:00Z",
			"complete": true,
			"queue_coverage_complete": true
		},
		"issues": [
			{"number": 900, "title": "Held P0", "state": "open", "labels": ["priority:p0", "stage:ready", "needs-human"]}
		]
	}`), 0o600)
	tmpOut.Reset()
	tmpErr.Reset()
	if code := run([]string{"evaluate-escalation", "--fixture", deadlockFile, "--include-p0", "--fail-on-deadlock"}, &tmpOut, &tmpErr); code != 2 {
		t.Fatalf("confirmed deadlock with --fail-on-deadlock exited %d, want 2 (out=%s err=%s)", code, tmpOut.String(), tmpErr.String())
	}

	// 5. Valid custom --policy and --epochs overrides, plus bad-schema exit-2 cases.
	customPolicyFile := filepath.Join(t.TempDir(), "custom-policy.json")
	_ = os.WriteFile(customPolicyFile, []byte(`{"policy_version":"custom-cli-v1","max_corrective_retries":1,"max_adjudication_cycles":2,"max_pr_lifecycles_per_epoch":4}`), 0o600)
	customEpochsFile := filepath.Join(t.TempDir(), "epochs.json")
	_ = os.WriteFile(customEpochsFile, []byte(`{"schema":"controller-observation-export/v1","repository":"synthetic/planfi-cli","observed_at":"2026-12-23T07:21:00Z","complete":true,"queue_coverage_complete":true}`), 0o600)
	tmpOut.Reset()
	tmpErr.Reset()
	if code := run([]string{"evaluate-escalation", "--fixture", incidentFixture, "--policy", customPolicyFile, "--epochs", customEpochsFile, "--include-p0"}, &tmpOut, &tmpErr); code != 0 {
		t.Fatalf("valid --policy/--epochs exited %d, want 0 (err=%s)", code, tmpErr.String())
	}
	var customRep factorycontrol.EscalationReport
	if err := json.Unmarshal(tmpOut.Bytes(), &customRep); err != nil {
		t.Fatalf("unmarshal custom policy report: %v", err)
	}
	if customRep.PolicyVersion != "custom-cli-v1" || customRep.Policy.MaxCorrectiveRetries != 1 {
		t.Fatalf("custom policy not applied: %+v", customRep.Policy)
	}

	badEpochsFile := filepath.Join(t.TempDir(), "bad-epochs.json")
	_ = os.WriteFile(badEpochsFile, []byte(`{"schema":"wrong-schema/v9","repository":"synthetic/planfi-cli"}`), 0o600)
	tmpOut.Reset()
	tmpErr.Reset()
	if code := run([]string{"evaluate-escalation", "--fixture", incidentFixture, "--epochs", badEpochsFile}, &tmpOut, &tmpErr); code != 2 {
		t.Fatalf("bad --epochs schema exited %d, want 2", code)
	}

	badFixtureSchema := filepath.Join(t.TempDir(), "bad-fixture.json")
	_ = os.WriteFile(badFixtureSchema, []byte(`{"schema":"wrong-corpus/v9","snapshot":{"repository":"synthetic/planfi-cli"}}`), 0o600)
	tmpOut.Reset()
	tmpErr.Reset()
	if code := run([]string{"evaluate-escalation", "--fixture", badFixtureSchema}, &tmpOut, &tmpErr); code != 2 {
		t.Fatalf("bad --fixture schema exited %d, want 2", code)
	}

	// 6. Markdown escaping & secret redaction on untrusted injection/token content.
	injFixture := filepath.Join(t.TempDir(), "inj.json")
	_ = os.WriteFile(injFixture, []byte(`{
		"repository": "synthetic/planfi-cli",
		"observed_at": "2026-12-23T12:00:00Z",
		"issues": [{
			"number": 501,
			"title": "Inject <script>alert(1)</script> | pipe ghp_1234567890abcdef1234567890abcdef1234",
			"state": "open",
			"labels": ["priority:p0", "stage:ready", "needs-human"]
		}]
	}`), 0o600)
	tmpOut.Reset()
	tmpErr.Reset()
	if code := run([]string{"evaluate-escalation", "--fixture", injFixture, "--include-p0", "--format", "markdown"}, &tmpOut, &tmpErr); code != 0 {
		t.Fatalf("markdown injection fixture exited %d: %s", code, tmpErr.String())
	}
	if strings.Contains(tmpOut.String(), "<script>") || strings.Contains(tmpOut.String(), "ghp_1234567890abcdef1234567890abcdef1234") {
		t.Fatalf("markdown output failed to escape HTML or redact token:\n%s", tmpOut.String())
	}

	// 7. Read-only fake GitHub --repo mode with live/offline semantic parity.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("evaluate-escalation must be strictly read-only, got %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/owner/repo/issues":
			_, _ = w.Write([]byte(`[{"number":700,"title":"Live P0 held","state":"open","labels":[{"name":"priority:p0"},{"name":"stage:ready"},{"name":"needs-human"}]}]`))
		case "/repos/owner/repo/issues/700":
			_, _ = w.Write([]byte(`{"number":700,"title":"Live P0 held","state":"open","labels":[{"name":"priority:p0"},{"name":"stage:ready"},{"name":"needs-human"}]}`))
		case "/repos/owner/repo/issues/700/comments", "/repos/owner/repo/issues/700/timeline", "/repos/owner/repo/pulls":
			_, _ = w.Write([]byte(`[]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer server.Close()

	var liveOut, liveErr bytes.Buffer
	if code := run([]string{"evaluate-escalation", "--repo", "owner/repo", "--api-url", server.URL, "--issue", "700", "--include-p0"}, &liveOut, &liveErr); code != 0 {
		t.Fatalf("live --repo mode exited %d, want 0 (err=%s)", code, liveErr.String())
	}
	var liveRep factorycontrol.EscalationReport
	if err := json.Unmarshal(liveOut.Bytes(), &liveRep); err != nil {
		t.Fatalf("unmarshal live report: %v", err)
	}

	offlineMirror := filepath.Join(t.TempDir(), "offline-700.json")
	_ = os.WriteFile(offlineMirror, []byte(`{
		"repository": "owner/repo",
		"issues": [{"number":700,"title":"Live P0 held","state":"open","labels":["priority:p0","stage:ready","needs-human"]}]
	}`), 0o600)
	var offOut, offErr bytes.Buffer
	if code := run([]string{"evaluate-escalation", "--fixture", offlineMirror, "--issue", "700", "--include-p0"}, &offOut, &offErr); code != 0 {
		t.Fatalf("offline mirror exited %d: %s", code, offErr.String())
	}
	var offRep factorycontrol.EscalationReport
	if err := json.Unmarshal(offOut.Bytes(), &offRep); err != nil {
		t.Fatalf("unmarshal offline mirror: %v", err)
	}
	if !liveRep.DryRun || liveRep.PriorityP0 == nil || offRep.PriorityP0 == nil ||
		liveRep.PriorityP0.GateState != offRep.PriorityP0.GateState ||
		len(liveRep.Issues) != len(offRep.Issues) ||
		liveRep.Issues[0].RoutingAction != offRep.Issues[0].RoutingAction {
		t.Fatalf("live vs offline parity mismatch:\nlive:    %+v\noffline: %+v", liveRep, offRep)
	}
}
