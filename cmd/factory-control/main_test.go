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
	ciOnlyFixture := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "escalation", "v1", "custom-ci-only-budget.input.json")

	// 1. Repeated offline JSON invocations are byte-identical + --issue single-issue filter.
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

	var singleOut, singleErr bytes.Buffer
	if code := run([]string{"evaluate-escalation", "--fixture", incidentFixture, "--issue", "1040", "--format", "json"}, &singleOut, &singleErr); code != 0 {
		t.Fatalf("--issue 1040 exited %d: %s", code, singleErr.String())
	}
	var singleRep factorycontrol.EscalationReport
	if err := json.Unmarshal(singleOut.Bytes(), &singleRep); err != nil {
		t.Fatalf("invalid single-issue JSON: %v", err)
	}
	if len(singleRep.Issues) != 1 || singleRep.Issues[0].Issue != 1040 {
		t.Fatalf("expected only issue #1040, got %+v", singleRep.Issues)
	}

	// 2. Escaped & secret-redacted Markdown rendering + --output file write + repeatability.
	dir := t.TempDir()
	injectFixture := filepath.Join(dir, "inject-markdown.json")
	headSHA := "1111111111111111111111111111111111111111"
	if err := os.WriteFile(injectFixture, []byte(`{
		"repository": "synthetic/planfi-cli",
		"observed_at": "2026-12-23T12:00:00Z",
		"observation_completeness": {
			"issues": {"complete": true, "truncated": false, "page_count": 1},
			"pull_requests": {"complete": true, "truncated": false, "page_count": 1},
			"open_pull_requests": {"complete": true, "truncated": false, "page_count": 1},
			"closed_pull_requests": {"complete": true, "truncated": false, "page_count": 1}
		},
		"controller_export": {
			"schema": "controller-observation-export/v1",
			"repository": "synthetic/planfi-cli",
			"observed_at": "2026-12-23T12:00:00Z",
			"complete": true,
			"receipt_history_complete": true,
			"timeline_complete": true,
			"queue_coverage_complete": true
		},
		"issues": [
			{"number": 701, "title": "Escaping check", "state": "open", "labels": ["stage:review", "priority:p0", "needs-human"]}
		],
		"pull_requests": [
			{
				"number": 801,
				"repository": "synthetic/planfi-cli",
				"title": "PR with injection findings",
				"body": "Closes #701",
				"state": "open",
				"draft": false,
				"author": "builder-bot",
				"author_association": "COLLABORATOR",
				"head_ref": "feat/issue-701",
				"head_sha": "`+headSHA+`",
				"head_repo_full_name": "synthetic/planfi-cli",
				"base_repo_full_name": "synthetic/planfi-cli",
				"closing_refs": [{"repository": "synthetic/planfi-cli", "issue": 701}],
				"observation": {
					"complete": true,
					"reviews": {"complete": true, "truncated": false, "page_count": 1},
					"closing_refs": {"complete": true, "truncated": false, "page_count": 1},
					"check_runs": {"complete": true, "truncated": false, "page_count": 1}
				},
				"reviews": [
					{
						"id": 9901,
						"author": "reviewer",
						"author_association": "OWNER",
						"state": "CHANGES_REQUESTED",
						"commit_id": "`+headSHA+`",
						"body": "Independent-Reviewer: codex/gpt-5\nVerdict: REQUEST_CHANGES\n- Pipe | and <script>alert(1)</script> with ghp_secretToken1234567890abcdef\n- Authorization: Bearer superSecretBearerToken999999\n- finding-3\n- finding-4\n- finding-5\n- finding-6-overflow"
					}
				]
			}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mdOutFile := filepath.Join(dir, "escalation.md")
	var mdOut1, mdErr1, mdOut2, mdErr2 bytes.Buffer
	if code := run([]string{"evaluate-escalation", "--fixture", injectFixture, "--include-p0", "--format", "markdown", "--output", mdOutFile}, &mdOut1, &mdErr1); code != 0 {
		t.Fatalf("markdown mode exited %d: %s", code, mdErr1.String())
	}
	if code := run([]string{"evaluate-escalation", "--fixture", injectFixture, "--include-p0", "--format", "markdown"}, &mdOut2, &mdErr2); code != 0 {
		t.Fatalf("markdown repeat exited %d: %s", code, mdErr2.String())
	}
	md := mdOut1.String()
	if md != mdOut2.String() {
		t.Fatalf("repeated Markdown CLI invocations are not byte-identical")
	}
	if !strings.Contains(md, "# Factory Escalation Evaluation") {
		t.Fatalf("missing Markdown heading: %s", md)
	}
	if strings.Contains(md, "ghp_secretToken1234567890abcdef") || strings.Contains(md, "superSecretBearerToken999999") {
		t.Fatalf("Markdown output leaked secret token:\n%s", md)
	}
	if !strings.Contains(md, `\[REDACTED\]`) {
		t.Fatalf("expected escaped \\[REDACTED\\] in Markdown output:\n%s", md)
	}
	if strings.Contains(md, "<script>") || !strings.Contains(md, "&lt;script&gt;") || !strings.Contains(md, `\|`) {
		t.Fatalf("Markdown output failed to escape <script> or pipe:\n%s", md)
	}
	if strings.Contains(md, "finding-6-overflow") {
		t.Fatalf("Markdown output failed to bound findings to %d:\n%s", factorycontrol.DefaultMaxProvenanceFindings, md)
	}
	written, err := os.ReadFile(mdOutFile)
	if err != nil || string(written) != md {
		t.Fatalf("--output file mismatch: err=%v", err)
	}

	// 3. Valid custom --policy and valid --epochs overrides.
	customPolicyFile := filepath.Join(dir, "custom-policy.json")
	if err := os.WriteFile(customPolicyFile, []byte(`{
		"policy_version": "operator-custom-v9",
		"max_corrective_retries": 4,
		"max_adjudication_cycles": 2,
		"max_pr_lifecycles_per_epoch": 5
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var polOut, polErr bytes.Buffer
	if code := run([]string{"evaluate-escalation", "--fixture", ciOnlyFixture, "--policy", customPolicyFile, "--format", "json"}, &polOut, &polErr); code != 0 {
		t.Fatalf("custom --policy exited %d: %s", code, polErr.String())
	}
	var polRep factorycontrol.EscalationReport
	if err := json.Unmarshal(polOut.Bytes(), &polRep); err != nil {
		t.Fatalf("parse custom --policy output: %v", err)
	}
	if polRep.PolicyVersion != "operator-custom-v9" || polRep.Policy.MaxCorrectiveRetries != 4 || polRep.Policy.MaxAdjudicationCycles != 2 || polRep.Policy.MaxPRLifecyclesPerEpoch != 5 {
		t.Fatalf("custom --policy not applied: %+v", polRep.Policy)
	}

	// Valid --epochs turns GitHub-only indeterminate P0 snapshot into complete active_runnable
	// and also overrides epoch/consumed_attempts on a snapshot via EvaluateReviewEscalation.
	epochsP0File := filepath.Join(dir, "epochs-p0.json")
	if err := os.WriteFile(epochsP0File, []byte(`{
		"schema": "controller-observation-export/v1",
		"repository": "synthetic/planfi-cli",
		"observed_at": "2026-12-23T12:00:00Z",
		"policy_version": "adaptive-v3",
		"complete": true,
		"queue_coverage_complete": true,
		"pending_jobs": [
			{"job_id": "pf-1058", "repository": "synthetic/planfi-cli", "issue": 1058, "stage": "ready", "status": "running"}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var epOut, epErr bytes.Buffer
	if code := run([]string{"evaluate-escalation", "--fixture", indeterminateP0Fixture, "--epochs", epochsP0File, "--include-p0", "--format", "json"}, &epOut, &epErr); code != 0 {
		t.Fatalf("valid --epochs on P0 fixture exited %d: %s", code, epErr.String())
	}
	var epRep factorycontrol.EscalationReport
	if err := json.Unmarshal(epOut.Bytes(), &epRep); err != nil {
		t.Fatalf("parse --epochs P0 output: %v", err)
	}
	if epRep.PriorityP0 == nil || epRep.PriorityP0.GateState != factorycontrol.P0GateStateActiveRunnable ||
		epRep.PriorityP0.EvidenceStatus != factorycontrol.EvidenceStatusComplete ||
		epRep.PriorityP0.InFlightCount == nil || *epRep.PriorityP0.InFlightCount != 1 {
		t.Fatalf("expected --epochs override to yield active_runnable with 1 in-flight, got %+v", epRep.PriorityP0)
	}

	epochsReservedFile := filepath.Join(dir, "epochs-reserved.json")
	if err := os.WriteFile(epochsReservedFile, []byte(`{
		"schema": "controller-observation-export/v1",
		"repository": "synthetic/planfi-cli",
		"observed_at": "2026-12-23T07:21:00Z",
		"policy_version": "adaptive-v3",
		"complete": true,
		"receipt_history_complete": true,
		"timeline_complete": true,
		"epochs": [
			{"repository": "synthetic/planfi-cli", "issue": 1040, "pr": 1050, "epoch": 2, "corrective_retries_used": 1}
		],
		"consumed_attempts": [
			{
				"attempt_id": "att-ep2",
				"action_key": "synthetic/planfi-cli:issue=1040:pr=1050:epoch=2:attempt=1:head=c96390745e24f6b73017496007855cdfa0f287b2:action=corrective_retry",
				"repository": "synthetic/planfi-cli",
				"issue": 1040,
				"pr": 1050,
				"epoch": 2,
				"head_sha": "c96390745e24f6b73017496007855cdfa0f287b2",
				"action": "corrective_retry",
				"review_ids": [6474359845],
				"consumes_retry": true
			}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	epOut.Reset()
	epErr.Reset()
	if code := run([]string{"evaluate-escalation", "--fixture", incidentFixture, "--issue", "1040", "--epochs", epochsReservedFile, "--format", "json"}, &epOut, &epErr); code != 0 {
		t.Fatalf("valid --epochs reserved exited %d: %s", code, epErr.String())
	}
	var resRep factorycontrol.EscalationReport
	if err := json.Unmarshal(epOut.Bytes(), &resRep); err != nil {
		t.Fatalf("parse --epochs reserved output: %v", err)
	}
	if len(resRep.Issues) != 1 || resRep.Issues[0].Epoch == nil || *resRep.Issues[0].Epoch != 2 ||
		resRep.Issues[0].RoutingAction != factorycontrol.EscalationActionNone || resRep.Issues[0].ReasonCode != "already_reserved" {
		t.Fatalf("expected --epochs override to yield epoch=2 already_reserved, got %+v", resRep.Issues)
	}

	// 4. Invalid schema/policy/flags (exit 2) and unreadable/missing inputs (exit 1).
	var tmpOut, tmpErr bytes.Buffer
	badPolicyFile := filepath.Join(dir, "bad-policy.json")
	_ = os.WriteFile(badPolicyFile, []byte(`{"policy_version":"","max_corrective_retries":0}`), 0o600)
	badPolicyJSON := filepath.Join(dir, "bad-policy-syntax.json")
	_ = os.WriteFile(badPolicyJSON, []byte(`{not-json`), 0o600)
	badEpochsSchema := filepath.Join(dir, "bad-epochs-schema.json")
	_ = os.WriteFile(badEpochsSchema, []byte(`{"schema":"controller-observation-export/v99","repository":"synthetic/planfi-cli"}`), 0o600)
	badEpochsJSON := filepath.Join(dir, "bad-epochs-syntax.json")
	_ = os.WriteFile(badEpochsJSON, []byte(`{not-json`), 0o600)
	badFixtureSchema := filepath.Join(dir, "bad-fixture-schema.json")
	_ = os.WriteFile(badFixtureSchema, []byte(`{"schema":"escalation-golden-corpus/v99","snapshot":{"repository":"synthetic/planfi-cli"}}`), 0o600)
	badEmbeddedExportSchema := filepath.Join(dir, "bad-embedded-export.json")
	_ = os.WriteFile(badEmbeddedExportSchema, []byte(`{"repository":"synthetic/planfi-cli","controller_export":{"schema":"controller-observation-export/v99"}}`), 0o600)
	badFixtureJSON := filepath.Join(dir, "bad-fixture-syntax.json")
	_ = os.WriteFile(badFixtureJSON, []byte(`{not-json`), 0o600)

	exitCases := []struct {
		name string
		args []string
		want int
	}{
		{"unknown_issue", []string{"evaluate-escalation", "--fixture", incidentFixture, "--issue", "999999"}, 2},
		{"negative_issue", []string{"evaluate-escalation", "--fixture", incidentFixture, "--issue", "-1"}, 2},
		{"unsupported_format", []string{"evaluate-escalation", "--fixture", incidentFixture, "--format", "xml"}, 2},
		{"missing_source", []string{"evaluate-escalation"}, 2},
		{"both_fixture_and_repo", []string{"evaluate-escalation", "--fixture", incidentFixture, "--repo", "synthetic/planfi-cli"}, 2},
		{"invalid_policy_values", []string{"evaluate-escalation", "--fixture", incidentFixture, "--policy", badPolicyFile}, 2},
		{"invalid_policy_json", []string{"evaluate-escalation", "--fixture", incidentFixture, "--policy", badPolicyJSON}, 2},
		{"invalid_epochs_schema", []string{"evaluate-escalation", "--fixture", incidentFixture, "--epochs", badEpochsSchema}, 2},
		{"invalid_epochs_json", []string{"evaluate-escalation", "--fixture", incidentFixture, "--epochs", badEpochsJSON}, 2},
		{"invalid_fixture_wrapper_schema", []string{"evaluate-escalation", "--fixture", badFixtureSchema}, 2},
		{"invalid_embedded_controller_export_schema", []string{"evaluate-escalation", "--fixture", badEmbeddedExportSchema}, 2},
		{"invalid_fixture_json", []string{"evaluate-escalation", "--fixture", badFixtureJSON}, 2},
		{"missing_fixture_file", []string{"evaluate-escalation", "--fixture", filepath.Join(dir, "missing.json")}, 1},
		{"missing_policy_file", []string{"evaluate-escalation", "--fixture", incidentFixture, "--policy", filepath.Join(dir, "missing-policy.json")}, 1},
		{"missing_epochs_file", []string{"evaluate-escalation", "--fixture", incidentFixture, "--epochs", filepath.Join(dir, "missing-epochs.json")}, 1},
	}
	for _, tc := range exitCases {
		tmpOut.Reset()
		tmpErr.Reset()
		if got := run(tc.args, &tmpOut, &tmpErr); got != tc.want {
			t.Errorf("%s: exited %d, want %d (stderr=%s)", tc.name, got, tc.want, tmpErr.String())
		}
	}

	// 5. --fail-on-deadlock: indeterminate P0 exits 0; confirmed deadlocked P0 exits 2 (0 without flag).
	tmpOut.Reset()
	tmpErr.Reset()
	if code := run([]string{"evaluate-escalation", "--fixture", indeterminateP0Fixture, "--include-p0", "--fail-on-deadlock"}, &tmpOut, &tmpErr); code != 0 {
		t.Fatalf("indeterminate P0 with --fail-on-deadlock exited %d, want 0 (err=%s)", code, tmpErr.String())
	}
	deadlockFile := filepath.Join(dir, "deadlock.json")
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
	tmpOut.Reset()
	tmpErr.Reset()
	if code := run([]string{"evaluate-escalation", "--fixture", deadlockFile, "--include-p0"}, &tmpOut, &tmpErr); code != 0 {
		t.Fatalf("confirmed deadlock without --fail-on-deadlock exited %d, want 0 (err=%s)", code, tmpErr.String())
	}

	// 6. Read-only fake-GitHub --repo mode with live/offline semantic parity and total fetch failure (exit 1).
	nowStr := time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
	parityRepo := "synthetic/planfi-cli"
	parityHead := "c96390745e24f6b73017496007855cdfa0f287b2"

	parityEpochsFile := filepath.Join(dir, "parity-epochs.json")
	if err := os.WriteFile(parityEpochsFile, []byte(fmt.Sprintf(`{
		"schema": "controller-observation-export/v1",
		"repository": %q,
		"observed_at": %q,
		"policy_version": "adaptive-v3",
		"complete": true,
		"receipt_history_complete": true,
		"timeline_complete": true,
		"queue_coverage_complete": true
	}`, parityRepo, nowStr)), 0o600); err != nil {
		t.Fatal(err)
	}

	parityFixtureFile := filepath.Join(dir, "parity-offline.json")
	if err := os.WriteFile(parityFixtureFile, []byte(fmt.Sprintf(`{
		"repository": %q,
		"observed_at": %q,
		"observation_completeness": {
			"issues": {"complete": true, "truncated": false, "page_count": 1},
			"pull_requests": {"complete": true, "truncated": false, "page_count": 1},
			"open_pull_requests": {"complete": true, "truncated": false, "page_count": 1},
			"closed_pull_requests": {"complete": true, "truncated": false, "page_count": 1}
		},
		"issues": [
			{
				"number": 1040,
				"repository": %q,
				"title": "Child slice 1: digest descriptors",
				"state": "open",
				"author": "maintainer",
				"author_association": "OWNER",
				"labels": ["type:slice", "priority:p0", "risk:high", "stage:ready"]
			}
		],
		"pull_requests": [
			{
				"number": 1050,
				"repository": %q,
				"title": "refactor: digest descriptors for #1040",
				"body": "Closes #1040\n",
				"state": "open",
				"draft": false,
				"author": "factory-bot",
				"author_association": "COLLABORATOR",
				"head_ref": "refactor/issue-1040-digest-descriptors",
				"head_sha": %q,
				"head_repo_full_name": %q,
				"base_ref": "main",
				"base_repo_full_name": %q,
				"closing_refs": [{"repository": %q, "issue": 1040}],
				"observation": {
					"complete": true,
					"reviews": {"complete": true, "truncated": false, "page_count": 1},
					"closing_refs": {"complete": true, "truncated": false, "page_count": 1},
					"check_runs": {"complete": true, "truncated": false, "page_count": 1}
				},
				"reviews": [
					{
						"id": 6474359845,
						"author": "factory-reviewer-codex",
						"author_association": "COLLABORATOR",
						"state": "COMMENTED",
						"commit_id": %q,
						"body": "Independent-Reviewer: codex/gpt-5.4\nReviewed commit: %s\nVerdict: REQUEST_CHANGES\n\n- `+"`internal/factorycontrol/digest.go:42`"+` token delta checksum mismatch",
						"submitted_at": "2026-12-23T06:25:45Z",
						"created_at": "2026-12-23T06:25:45Z"
					}
				]
			}
		]
	}`, parityRepo, nowStr, parityRepo, parityRepo, parityHead, parityRepo, parityRepo, parityRepo, parityHead, parityHead)), 0o600); err != nil {
		t.Fatal(err)
	}

	readOnlyCalls := 0
	fakeGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("evaluate-escalation --repo issued non-GET request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		readOnlyCalls++
		w.Header().Set("Content-Type", "application/json")
		prefix := "/repos/" + parityRepo
		switch r.URL.Path {
		case prefix + "/issues":
			if r.URL.Query().Get("state") == "closed" {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_, _ = w.Write([]byte(`[{
				"number": 1040,
				"title": "Child slice 1: digest descriptors",
				"state": "open",
				"comments": 0,
				"author_association": "OWNER",
				"user": {"login": "maintainer"},
				"labels": [{"name": "type:slice"}, {"name": "priority:p0"}, {"name": "risk:high"}, {"name": "stage:ready"}]
			}]`))
		case prefix + "/pulls":
			if r.URL.Query().Get("state") == "closed" {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_, _ = w.Write([]byte(fmt.Sprintf(`[{
				"number": 1050,
				"title": "refactor: digest descriptors for #1040",
				"body": "Closes #1040\n",
				"state": "open",
				"draft": false,
				"author_association": "COLLABORATOR",
				"user": {"login": "factory-bot"},
				"head": {"ref": "refactor/issue-1040-digest-descriptors", "sha": %q, "repo": {"full_name": %q}},
				"base": {"ref": "main", "repo": {"full_name": %q}}
			}]`, parityHead, parityRepo, parityRepo)))
		case prefix + "/pulls/1050/reviews":
			_, _ = w.Write([]byte(fmt.Sprintf(`[{
				"id": 6474359845,
				"state": "COMMENTED",
				"commit_id": %q,
				"author_association": "COLLABORATOR",
				"user": {"login": "factory-reviewer-codex"},
				"submitted_at": "2026-12-23T06:25:45Z",
				"body": "Independent-Reviewer: codex/gpt-5.4\nReviewed commit: %s\nVerdict: REQUEST_CHANGES\n\n- `+"`internal/factorycontrol/digest.go:42`"+` token delta checksum mismatch"
			}]`, parityHead, parityHead)))
		case prefix + "/issues/1040/timeline", prefix + "/issues/1050/timeline", prefix + "/issues/1040/comments":
			_, _ = w.Write([]byte(`[]`))
		case prefix + "/commits/" + parityHead + "/check-runs":
			_, _ = w.Write([]byte(`{"total_count": 0, "check_runs": []}`))
		case prefix + "/actions/runs":
			_, _ = w.Write([]byte(`{"total_count": 0, "workflow_runs": []}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakeGH.Close()

	var liveOut, liveErr, offOut, offErr bytes.Buffer
	liveCode := run([]string{
		"evaluate-escalation",
		"--repo", parityRepo,
		"--api-url", fakeGH.URL,
		"--epochs", parityEpochsFile,
		"--include-p0",
		"--format", "json",
	}, &liveOut, &liveErr)
	if liveCode != 0 {
		t.Fatalf("--repo live mode exited %d, want 0 (err=%s)", liveCode, liveErr.String())
	}
	if readOnlyCalls == 0 {
		t.Fatalf("expected --repo mode to call fake GitHub API")
	}
	offCode := run([]string{
		"evaluate-escalation",
		"--fixture", parityFixtureFile,
		"--epochs", parityEpochsFile,
		"--include-p0",
		"--format", "json",
	}, &offOut, &offErr)
	if offCode != 0 {
		t.Fatalf("--fixture offline parity mode exited %d, want 0 (err=%s)", offCode, offErr.String())
	}
	if liveOut.String() != offOut.String() {
		t.Fatalf("live --repo output diverged from offline --fixture output:\nlive:\n%s\noffline:\n%s", liveOut.String(), offOut.String())
	}

	// Total GitHub fetch failure exits 1.
	failingGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"upstream outage"}`))
	}))
	defer failingGH.Close()
	tmpOut.Reset()
	tmpErr.Reset()
	if code := run([]string{"evaluate-escalation", "--repo", parityRepo, "--api-url", failingGH.URL}, &tmpOut, &tmpErr); code != 1 {
		t.Fatalf("total fetch failure in --repo mode exited %d, want 1 (err=%s)", code, tmpErr.String())
	}
}

func TestCLIEvaluateRetries(t *testing.T) {
	stormFixture := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "retry", "v1", "issue-1016-storm.input.json")
	exemptHoldFixture := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "retry", "v1", "exempt-hold-restart-blocker.input.json")
	p0Fixture := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "retry", "v1", "p0-preemption-drain-auto-resume.input.json")
	customPolFixture := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "retry", "v1", "custom-policy-auth-consuming.input.json")

	// 1. Repeated offline JSON invocations are byte-identical + --target filtering + --fail-on-quarantine.
	var out1, err1, out2, err2 bytes.Buffer
	code1 := run([]string{"evaluate-retries", "--fixture", stormFixture, "--include-p0", "--format", "json"}, &out1, &err1)
	code2 := run([]string{"evaluate-retries", "--fixture", stormFixture, "--include-p0", "--format", "json"}, &out2, &err2)
	if code1 != 0 || code2 != 0 {
		t.Fatalf("storm fixture exited %d/%d, want 0 (err=%s)", code1, code2, err1.String())
	}
	if out1.String() != out2.String() {
		t.Fatalf("repeated CLI evaluate-retries invocations are not byte-identical")
	}
	var rep factorycontrol.WorkItemRetryReport
	if err := json.Unmarshal(out1.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	if !rep.DryRun || rep.Schema != factorycontrol.WorkItemRetrySchemaV1 || len(rep.Decisions) != 2 {
		t.Fatalf("unexpected report header/decisions: dry_run=%t schema=%q decisions=%d", rep.DryRun, rep.Schema, len(rep.Decisions))
	}
	if rep.PriorityP0 == nil || rep.PriorityP0.GateState != factorycontrol.P0GateStateInactive || !rep.PriorityP0.AutoResumeReady {
		t.Fatalf("expected inactive + auto_resume_ready=true P0 diagnostics, got %+v", rep.PriorityP0)
	}

	// --fail-on-quarantine exits 2 when >= 1 work item is quarantined (still emitting valid JSON).
	var qOut, qErr bytes.Buffer
	if code := run([]string{"evaluate-retries", "--fixture", stormFixture, "--fail-on-quarantine", "--format", "json"}, &qOut, &qErr); code != 2 {
		t.Fatalf("--fail-on-quarantine on storm fixture exited %d, want 2 (err=%s)", code, qErr.String())
	}
	var qRep factorycontrol.WorkItemRetryReport
	if err := json.Unmarshal(qOut.Bytes(), &qRep); err != nil {
		t.Fatalf("invalid JSON output with --fail-on-quarantine: %v", err)
	}

	// --target issue-1099 filters to the unrelated non-quarantined item -> exits 0 even with --fail-on-quarantine.
	var singleOut, singleErr bytes.Buffer
	if code := run([]string{"evaluate-retries", "--fixture", stormFixture, "--target", "issue-1099", "--fail-on-quarantine", "--format", "json"}, &singleOut, &singleErr); code != 0 {
		t.Fatalf("--target issue-1099 with --fail-on-quarantine exited %d, want 0 (err=%s)", code, singleErr.String())
	}
	var singleRep factorycontrol.WorkItemRetryReport
	if err := json.Unmarshal(singleOut.Bytes(), &singleRep); err != nil {
		t.Fatalf("invalid single-target JSON: %v", err)
	}
	if len(singleRep.Decisions) != 1 || singleRep.Decisions[0].Key.TargetKey != "issue-1099" || singleRep.Decisions[0].Quarantined {
		t.Fatalf("expected only non-quarantined issue-1099, got %+v", singleRep.Decisions)
	}

	// Exempt hold (hold_until_signal, NOT quarantined) exits 0 even with --fail-on-quarantine.
	var holdOut, holdErr bytes.Buffer
	if code := run([]string{"evaluate-retries", "--fixture", exemptHoldFixture, "--fail-on-quarantine", "--format", "json"}, &holdOut, &holdErr); code != 0 {
		t.Fatalf("exempt-hold fixture with --fail-on-quarantine exited %d, want 0 (err=%s)", code, holdErr.String())
	}

	// 2. Escaped & secret-redacted Markdown rendering + --output file write + P0 preemption section + repeatability.
	dir := t.TempDir()
	injectFixture := filepath.Join(dir, "inject-retry-markdown.json")
	if err := os.WriteFile(injectFixture, []byte(`{
		"repository": "synthetic/planfi-cli",
		"observed_at": "2026-12-26T12:00:00Z",
		"observation_completeness": {
			"issues": {"complete": true, "truncated": false, "page_count": 1}
		},
		"controller_export": {
			"schema": "controller-observation-export/v1",
			"repository": "synthetic/planfi-cli",
			"observed_at": "2026-12-26T12:00:00Z",
			"complete": true,
			"receipt_history_complete": true,
			"timeline_complete": true,
			"queue_coverage_complete": true,
			"active_non_p0_jobs": [
				{"job_id": "pf-ready-issue-902-drain", "repository": "synthetic/planfi-cli", "issue": 902, "stage": "ready", "status": "draining"}
			],
			"work_item_executions": [
				{
					"job_id": "pf-ready-issue-902-1",
					"repository": "synthetic/planfi-cli",
					"target_key": "issue-902",
					"issue": 902,
					"stage": "ready",
					"outcome": "failed",
					"exit_code": 1,
					"failure_class": "implementation_defect",
					"failure_subcode": "no_progress",
					"summary_excerpt": "Pipe | and <script>alert(1)</script> with ghp_secretToken1234567890abcdef and Bearer superSecretBearerToken999999",
					"completed_at": "2026-12-26T11:50:00Z"
				}
			]
		},
		"issues": [
			{"number": 901, "title": "Active P0", "state": "open", "labels": ["priority:p0", "stage:review"]},
			{"number": 902, "title": "Escaping target", "state": "open", "labels": ["stage:ready"]}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mdOutFile := filepath.Join(dir, "retries.md")
	var mdOut1, mdErr1, mdOut2, mdErr2 bytes.Buffer
	if code := run([]string{"evaluate-retries", "--fixture", injectFixture, "--include-p0", "--format", "markdown", "--output", mdOutFile}, &mdOut1, &mdErr1); code != 0 {
		t.Fatalf("markdown mode exited %d: %s", code, mdErr1.String())
	}
	if code := run([]string{"evaluate-retries", "--fixture", injectFixture, "--include-p0", "--format", "markdown"}, &mdOut2, &mdErr2); code != 0 {
		t.Fatalf("markdown repeat exited %d: %s", code, mdErr2.String())
	}
	md := mdOut1.String()
	if md != mdOut2.String() {
		t.Fatalf("repeated Markdown CLI invocations are not byte-identical")
	}
	for _, want := range []string{
		"# Work-Item Retry Evaluation",
		"## Work-Item Decisions",
		"## Blocker Summary",
		"## Priority P0 Gate Diagnostics",
		"in_flight_non_p0=`1`",
		"**Preempted Stages:**",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("Markdown output missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "ghp_secretToken1234567890abcdef") || strings.Contains(md, "superSecretBearerToken999999") {
		t.Fatalf("Markdown output leaked secret token:\n%s", md)
	}
	if !strings.Contains(md, `\[REDACTED\]`) {
		t.Fatalf("expected escaped \\[REDACTED\\] in Markdown output:\n%s", md)
	}
	if strings.Contains(md, "<script>") || !strings.Contains(md, "&lt;script&gt;") || !strings.Contains(md, `\|`) {
		t.Fatalf("Markdown output failed to escape <script> or pipe:\n%s", md)
	}
	written, err := os.ReadFile(mdOutFile)
	if err != nil || string(written) != md {
		t.Fatalf("--output file mismatch: err=%v", err)
	}

	// 3. Valid custom --policy override and --epochs override (plus indeterminate -> exit 0).
	customPolicy := factorycontrol.DefaultWorkItemRetryPolicy()
	customPolicy.PolicyVersion = "cli-override-v9"
	customPolicy.QuarantineIncidentPriority = "priority:p3"
	customPolicy.MaxUnproductiveAttempts = 5
	customPolicyRaw, _ := json.MarshalIndent(customPolicy, "", "  ")
	customPolicyFile := filepath.Join(dir, "custom-retry-policy.json")
	if err := os.WriteFile(customPolicyFile, customPolicyRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	var polOut, polErr bytes.Buffer
	if code := run([]string{"evaluate-retries", "--fixture", customPolFixture, "--policy", customPolicyFile, "--format", "json"}, &polOut, &polErr); code != 0 {
		t.Fatalf("custom --policy exited %d: %s", code, polErr.String())
	}
	var polRep factorycontrol.WorkItemRetryReport
	if err := json.Unmarshal(polOut.Bytes(), &polRep); err != nil {
		t.Fatalf("parse custom --policy output: %v", err)
	}
	if polRep.PolicyVersion != "cli-override-v9" || polRep.Policy.MaxUnproductiveAttempts != 5 || polRep.Policy.QuarantineIncidentPriority != "priority:p3" {
		t.Fatalf("custom --policy not applied: %+v", polRep.Policy)
	}

	// Indeterminate snapshot (missing controller_export) exits 0 even with --fail-on-quarantine,
	// and adding valid --epochs turns it complete.
	indetSnapFile := filepath.Join(dir, "indeterminate-snap.json")
	if err := os.WriteFile(indetSnapFile, []byte(`{
		"repository": "synthetic/planfi-cli",
		"observed_at": "2026-12-26T12:00:00Z",
		"issues": [
			{"number": 950, "title": "Indeterminate item", "state": "open", "labels": ["stage:ready"]}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var indOut, indErr bytes.Buffer
	if code := run([]string{"evaluate-retries", "--fixture", indetSnapFile, "--include-p0", "--fail-on-quarantine"}, &indOut, &indErr); code != 0 {
		t.Fatalf("indeterminate snapshot exited %d, want 0 (err=%s)", code, indErr.String())
	}
	var indRep factorycontrol.WorkItemRetryReport
	if err := json.Unmarshal(indOut.Bytes(), &indRep); err != nil {
		t.Fatalf("parse indeterminate output: %v", err)
	}
	if len(indRep.Decisions) != 1 || indRep.Decisions[0].EvidenceStatus != factorycontrol.EvidenceStatusIndeterminate ||
		indRep.Decisions[0].NextAction != factorycontrol.WorkItemActionHoldIncomplete {
		t.Fatalf("expected indeterminate hold_incomplete, got %+v", indRep.Decisions)
	}

	epochsOverrideFile := filepath.Join(dir, "epochs-override.json")
	if err := os.WriteFile(epochsOverrideFile, []byte(`{
		"schema": "controller-observation-export/v1",
		"repository": "synthetic/planfi-cli",
		"observed_at": "2026-12-26T12:00:00Z",
		"policy_version": "work-item-retry-v1",
		"complete": true,
		"receipt_history_complete": true,
		"timeline_complete": true,
		"queue_coverage_complete": true,
		"work_item_executions": [
			{"job_id": "pf-ready-issue-950-1", "repository": "synthetic/planfi-cli", "target_key": "issue-950", "issue": 950, "stage": "ready", "outcome": "failed", "exit_code": 1, "source": "k8s-reconcile", "completed_at": "2026-12-26T11:55:00Z"}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var epOut, epErr bytes.Buffer
	if code := run([]string{"evaluate-retries", "--fixture", indetSnapFile, "--epochs", epochsOverrideFile, "--include-p0", "--format", "json"}, &epOut, &epErr); code != 0 {
		t.Fatalf("--epochs override exited %d: %s", code, epErr.String())
	}
	var epRep factorycontrol.WorkItemRetryReport
	if err := json.Unmarshal(epOut.Bytes(), &epRep); err != nil {
		t.Fatalf("parse --epochs output: %v", err)
	}
	if len(epRep.Decisions) != 1 || epRep.Decisions[0].EvidenceStatus != factorycontrol.EvidenceStatusComplete ||
		epRep.Decisions[0].NextAction != factorycontrol.WorkItemActionRetryWithContext {
		t.Fatalf("expected complete retry_with_context after --epochs override, got %+v", epRep.Decisions)
	}

	// Verify p0 golden fixture runs directly through CLI and reports preemption + drain.
	var p0Out, p0Err bytes.Buffer
	if code := run([]string{"evaluate-retries", "--fixture", p0Fixture, "--format", "json"}, &p0Out, &p0Err); code != 0 {
		t.Fatalf("p0 golden fixture exited %d: %s", code, p0Err.String())
	}
	var p0Rep factorycontrol.WorkItemRetryReport
	if err := json.Unmarshal(p0Out.Bytes(), &p0Rep); err != nil {
		t.Fatalf("parse p0 fixture output: %v", err)
	}
	if p0Rep.PriorityP0 == nil || p0Rep.PriorityP0.GateState != factorycontrol.P0GateStateActiveRunnable ||
		p0Rep.PriorityP0.InFlightNonP0Count == nil || *p0Rep.PriorityP0.InFlightNonP0Count != 2 {
		t.Fatalf("expected active_runnable with 2 draining non-P0 jobs, got %+v", p0Rep.PriorityP0)
	}

	// 4. Invalid flags/policy/schema/unknown --target (exit 2) and unreadable/write errors (exit 1).
	badPolicyP0 := factorycontrol.DefaultWorkItemRetryPolicy()
	badPolicyP0.QuarantineIncidentPriority = "priority:p0"
	badPolicyP0Raw, _ := json.Marshal(badPolicyP0)
	badPolicyFile := filepath.Join(dir, "bad-policy-p0.json")
	_ = os.WriteFile(badPolicyFile, badPolicyP0Raw, 0o600)
	badPolicyJSON := filepath.Join(dir, "bad-policy-syntax.json")
	_ = os.WriteFile(badPolicyJSON, []byte(`{not-json`), 0o600)
	badEpochsSchema := filepath.Join(dir, "bad-epochs-schema.json")
	_ = os.WriteFile(badEpochsSchema, []byte(`{"schema":"controller-observation-export/v99","repository":"synthetic/planfi-cli"}`), 0o600)
	badEpochsJSON := filepath.Join(dir, "bad-epochs-syntax.json")
	_ = os.WriteFile(badEpochsJSON, []byte(`{not-json`), 0o600)
	badFixtureSchema := filepath.Join(dir, "bad-fixture-schema.json")
	_ = os.WriteFile(badFixtureSchema, []byte(`{"schema":"retry-golden-corpus/v99","snapshot":{"repository":"synthetic/planfi-cli"}}`), 0o600)
	badEmbeddedExportSchema := filepath.Join(dir, "bad-embedded-export.json")
	_ = os.WriteFile(badEmbeddedExportSchema, []byte(`{"repository":"synthetic/planfi-cli","controller_export":{"schema":"controller-observation-export/v99"}}`), 0o600)
	badFixtureJSON := filepath.Join(dir, "bad-fixture-syntax.json")
	_ = os.WriteFile(badFixtureJSON, []byte(`{not-json`), 0o600)

	exitCases := []struct {
		name string
		args []string
		want int
	}{
		{"unknown_target", []string{"evaluate-retries", "--fixture", stormFixture, "--target", "issue-999999"}, 2},
		{"empty_target", []string{"evaluate-retries", "--fixture", stormFixture, "--target", "   "}, 2},
		{"unsupported_format", []string{"evaluate-retries", "--fixture", stormFixture, "--format", "xml"}, 2},
		{"missing_source", []string{"evaluate-retries"}, 2},
		{"both_fixture_and_repo", []string{"evaluate-retries", "--fixture", stormFixture, "--repo", "synthetic/planfi-cli"}, 2},
		{"invalid_policy_p0_priority", []string{"evaluate-retries", "--fixture", stormFixture, "--policy", badPolicyFile}, 2},
		{"invalid_policy_json", []string{"evaluate-retries", "--fixture", stormFixture, "--policy", badPolicyJSON}, 2},
		{"invalid_epochs_schema", []string{"evaluate-retries", "--fixture", stormFixture, "--epochs", badEpochsSchema}, 2},
		{"invalid_epochs_json", []string{"evaluate-retries", "--fixture", stormFixture, "--epochs", badEpochsJSON}, 2},
		{"invalid_fixture_wrapper_schema", []string{"evaluate-retries", "--fixture", badFixtureSchema}, 2},
		{"invalid_embedded_controller_export_schema", []string{"evaluate-retries", "--fixture", badEmbeddedExportSchema}, 2},
		{"invalid_fixture_json", []string{"evaluate-retries", "--fixture", badFixtureJSON}, 2},
		{"missing_fixture_file", []string{"evaluate-retries", "--fixture", filepath.Join(dir, "missing.json")}, 1},
		{"missing_policy_file", []string{"evaluate-retries", "--fixture", stormFixture, "--policy", filepath.Join(dir, "missing-policy.json")}, 1},
		{"missing_epochs_file", []string{"evaluate-retries", "--fixture", stormFixture, "--epochs", filepath.Join(dir, "missing-epochs.json")}, 1},
		{"unwritable_output_dir", []string{"evaluate-retries", "--fixture", stormFixture, "--output", dir}, 1},
		{"unwritable_output_dir_markdown", []string{"evaluate-retries", "--fixture", stormFixture, "--format", "markdown", "--output", dir}, 1},
	}
	var tmpOut, tmpErr bytes.Buffer
	for _, tc := range exitCases {
		tmpOut.Reset()
		tmpErr.Reset()
		if got := run(tc.args, &tmpOut, &tmpErr); got != tc.want {
			t.Errorf("%s: exited %d, want %d (stderr=%s)", tc.name, got, tc.want, tmpErr.String())
		}
	}

	// 5. Strictly read-only fake-GitHub --repo mode with offline/live parity and fetch failure (exit 1).
	nowStr := time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
	parityRepo := "synthetic/planfi-cli"
	parityEpochsFile := filepath.Join(dir, "retry-parity-epochs.json")
	if err := os.WriteFile(parityEpochsFile, []byte(fmt.Sprintf(`{
		"schema": "controller-observation-export/v1",
		"repository": %q,
		"observed_at": %q,
		"policy_version": "work-item-retry-v1",
		"complete": true,
		"receipt_history_complete": true,
		"timeline_complete": true,
		"queue_coverage_complete": true,
		"work_item_executions": [
			{"job_id": "pf-ready-issue-1016-1", "repository": %q, "target_key": "issue-1016", "issue": 1016, "stage": "ready", "outcome": "failed", "exit_code": 1, "source": "k8s-reconcile", "completed_at": "2026-12-26T10:00:00Z"},
			{"job_id": "pf-ready-issue-1016-2", "repository": %q, "target_key": "issue-1016", "issue": 1016, "stage": "ready", "outcome": "failed", "exit_code": 1, "source": "k8s-reconcile", "completed_at": "2026-12-26T10:15:00Z"},
			{"job_id": "pf-ready-issue-1016-3", "repository": %q, "target_key": "issue-1016", "issue": 1016, "stage": "ready", "outcome": "failed", "exit_code": 1, "source": "k8s-reconcile", "completed_at": "2026-12-26T10:30:00Z"}
		]
	}`, parityRepo, nowStr, parityRepo, parityRepo, parityRepo)), 0o600); err != nil {
		t.Fatal(err)
	}

	parityOfflineFile := filepath.Join(dir, "retry-parity-offline.json")
	if err := os.WriteFile(parityOfflineFile, []byte(fmt.Sprintf(`{
		"repository": %q,
		"observed_at": %q,
		"observation_completeness": {
			"issues": {"complete": true, "truncated": false, "page_count": 1}
		},
		"issues": [
			{"number": 1016, "repository": %q, "title": "Looping slice", "state": "open", "labels": ["type:slice", "stage:ready"]}
		]
	}`, parityRepo, nowStr, parityRepo)), 0o600); err != nil {
		t.Fatal(err)
	}

	readOnlyCalls := 0
	fakeGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("evaluate-retries --repo issued non-GET request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		readOnlyCalls++
		w.Header().Set("Content-Type", "application/json")
		prefix := "/repos/" + parityRepo
		switch r.URL.Path {
		case prefix + "/issues":
			if r.URL.Query().Get("state") == "closed" {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_, _ = w.Write([]byte(`[{
				"number": 1016,
				"title": "Looping slice",
				"state": "open",
				"comments": 0,
				"labels": [{"name": "type:slice"}, {"name": "stage:ready"}]
			}]`))
		case prefix + "/pulls", prefix + "/issues/1016/comments", prefix + "/issues/1016/timeline":
			_, _ = w.Write([]byte(`[]`))
		case prefix + "/actions/runs":
			_, _ = w.Write([]byte(`{"total_count": 0, "workflow_runs": []}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakeGH.Close()

	var liveOut, liveErr, offOut, offErr bytes.Buffer
	liveCode := run([]string{
		"evaluate-retries",
		"--repo", parityRepo,
		"--api-url", fakeGH.URL,
		"--epochs", parityEpochsFile,
		"--target", "issue-1016",
		"--include-p0",
		"--fail-on-quarantine",
		"--format", "json",
	}, &liveOut, &liveErr)
	if liveCode != 2 {
		t.Fatalf("--repo live mode with quarantined target and --fail-on-quarantine exited %d, want 2 (err=%s)", liveCode, liveErr.String())
	}
	if readOnlyCalls == 0 {
		t.Fatalf("expected --repo mode to call fake GitHub API")
	}

	offCode := run([]string{
		"evaluate-retries",
		"--fixture", parityOfflineFile,
		"--epochs", parityEpochsFile,
		"--target", "issue-1016",
		"--include-p0",
		"--fail-on-quarantine",
		"--format", "json",
	}, &offOut, &offErr)
	if offCode != 2 {
		t.Fatalf("--fixture offline parity mode exited %d, want 2 (err=%s)", offCode, offErr.String())
	}
	if liveOut.String() != offOut.String() {
		t.Fatalf("live --repo output diverged from offline --fixture output:\nlive:\n%s\noffline:\n%s", liveOut.String(), offOut.String())
	}

	failingGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"upstream outage"}`))
	}))
	defer failingGH.Close()
	tmpOut.Reset()
	tmpErr.Reset()
	if code := run([]string{"evaluate-retries", "--repo", parityRepo, "--api-url", failingGH.URL}, &tmpOut, &tmpErr); code != 1 {
		t.Fatalf("total fetch failure in --repo mode exited %d, want 1 (err=%s)", code, tmpErr.String())
	}
}
