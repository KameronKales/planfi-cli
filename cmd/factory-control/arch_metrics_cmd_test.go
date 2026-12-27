package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/internal/factorycontrol"
)

func TestArchMetricsCLIFlagValidationAndExitCodes(t *testing.T) {
	tmp := t.TempDir()

	// Valid minimal snapshot fixture for testing flag combinations.
	obs := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	validSnapPath := filepath.Join(tmp, "snap.json")
	writeTestJSON(t, validSnapPath, factorycontrol.Snapshot{
		Repository: "synthetic/planfi-cli",
		ObservedAt: &obs,
	})

	malformedPath := filepath.Join(tmp, "malformed.json")
	if err := os.WriteFile(malformedPath, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write malformed json: %v", err)
	}

	badSchemaExportPath := filepath.Join(tmp, "bad-export.json")
	writeTestJSON(t, badSchemaExportPath, map[string]any{"schema": "wrong-export/v9"})

	badSchemaGitPath := filepath.Join(tmp, "bad-git.json")
	writeTestJSON(t, badSchemaGitPath, map[string]any{"schema": "wrong-git/v9"})

	badSchemaScanPath := filepath.Join(tmp, "bad-scan.json")
	writeTestJSON(t, badSchemaScanPath, map[string]any{"schema": "wrong-scan/v9"})

	badSchemaFixturePath := filepath.Join(tmp, "bad-fixture.json")
	writeTestJSON(t, badSchemaFixturePath, map[string]any{"schema": "wrong-corpus/v9", "snapshot": map[string]any{}})

	validGitHistoryPath := filepath.Join(tmp, "git-history.json")
	writeTestJSON(t, validGitHistoryPath, factorycontrol.GitContractWindow{
		Schema:              factorycontrol.FactoryGitContractWindowSchemaV1,
		ShippedAnchorSource: factorycontrol.ShippedAnchorSourceEmptyRepo,
	})

	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		// Missing / mutually exclusive source flags.
		{
			name:     "neither fixture nor repo",
			args:     []string{"arch-metrics"},
			wantCode: 2,
			wantErr:  "requires exactly one of --fixture",
		},
		{
			name:     "both fixture and repo",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--repo", "synthetic/planfi-cli"},
			wantCode: 2,
			wantErr:  "requires exactly one of --fixture",
		},
		// Non-AC-backed flags must be rejected (ONLY 14 AC-backed flags exposed).
		{
			name:     "reject non-AC flag --epochs",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--epochs", validSnapPath},
			wantCode: 2,
			wantErr:  "flag provided but not defined: -epochs",
		},
		{
			name:     "reject non-AC flag --policy",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--policy", validSnapPath},
			wantCode: 2,
			wantErr:  "flag provided but not defined: -policy",
		},
		{
			name:     "reject non-AC flag --prometheus",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--prometheus"},
			wantCode: 2,
			wantErr:  "flag provided but not defined: -prometheus",
		},
		{
			name:     "reject non-AC flag --issue",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--issue", "1091"},
			wantCode: 2,
			wantErr:  "flag provided but not defined: -issue",
		},
		{
			name:     "reject positional argument",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "extra-arg"},
			wantCode: 2,
			wantErr:  "positional arguments",
		},
		// Mutual exclusivity of --git-root / --git-history and --shipped-anchor requirement.
		{
			name:     "both git-root and git-history",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--git-root", tmp, "--git-history", validGitHistoryPath},
			wantCode: 2,
			wantErr:  "mutually exclusive",
		},
		{
			name:     "shipped-anchor without git-root",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--shipped-anchor", "v0.1.0"},
			wantCode: 2,
			wantErr:  "--shipped-anchor requires --git-root",
		},
		{
			name:     "shipped-anchor paired with git-history",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--git-history", validGitHistoryPath, "--shipped-anchor", "v0.1.0"},
			wantCode: 2,
			wantErr:  "--shipped-anchor requires --git-root",
		},
		// Range & time & format validations.
		{
			name:     "window-days too low",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--window-days", "0"},
			wantCode: 2,
			wantErr:  "--window-days must be in 1..365",
		},
		{
			name:     "window-days too high",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--window-days", "366"},
			wantCode: 2,
			wantErr:  "--window-days must be in 1..365",
		},
		{
			name:     "max-commits too low",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--max-commits", "0"},
			wantCode: 2,
			wantErr:  "--max-commits must be in 1..5000",
		},
		{
			name:     "max-commits too high",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--max-commits", "5001"},
			wantCode: 2,
			wantErr:  "--max-commits must be in 1..5000",
		},
		{
			name:     "invalid since RFC3339",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--since", "2026-12-01"},
			wantCode: 2,
			wantErr:  "invalid --since",
		},
		{
			name:     "invalid until RFC3339",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--until", "not-a-time"},
			wantCode: 2,
			wantErr:  "invalid --until",
		},
		{
			name:     "since equals until",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--since", "2026-12-24T00:00:00Z", "--until", "2026-12-24T00:00:00Z"},
			wantCode: 2,
			wantErr:  "must be before --until",
		},
		{
			name:     "since after until",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--since", "2026-12-25T00:00:00Z", "--until", "2026-12-24T00:00:00Z"},
			wantCode: 2,
			wantErr:  "must be before --until",
		},
		{
			name:     "unsupported format",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--format", "yaml"},
			wantCode: 2,
			wantErr:  "unsupported --format",
		},
		// Schema mismatch and malformed JSON => exit 2.
		{
			name:     "malformed fixture JSON",
			args:     []string{"arch-metrics", "--fixture", malformedPath},
			wantCode: 2,
			wantErr:  "invalid --fixture JSON",
		},
		{
			name:     "bad fixture schema",
			args:     []string{"arch-metrics", "--fixture", badSchemaFixturePath},
			wantCode: 2,
			wantErr:  "unsupported fixture schema",
		},
		{
			name:     "bad controller-export schema",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--controller-export", badSchemaExportPath},
			wantCode: 2,
			wantErr:  "unsupported --controller-export schema",
		},
		{
			name:     "malformed controller-export JSON",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--controller-export", malformedPath},
			wantCode: 2,
			wantErr:  "invalid --controller-export JSON",
		},
		{
			name:     "bad git-history schema",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--git-history", badSchemaGitPath},
			wantCode: 2,
			wantErr:  "unsupported --git-history schema",
		},
		{
			name:     "bad structural-scan schema",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--structural-scan", badSchemaScanPath},
			wantCode: 2,
			wantErr:  "unsupported --structural-scan schema",
		},
		// I/O and git failures => exit 1.
		{
			name:     "missing fixture file",
			args:     []string{"arch-metrics", "--fixture", filepath.Join(tmp, "missing.json")},
			wantCode: 1,
			wantErr:  "read --fixture",
		},
		{
			name:     "missing controller-export file",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--controller-export", filepath.Join(tmp, "missing.json")},
			wantCode: 1,
			wantErr:  "read --controller-export",
		},
		{
			name:     "missing git-history file",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--git-history", filepath.Join(tmp, "missing.json")},
			wantCode: 1,
			wantErr:  "read --git-history",
		},
		{
			name:     "missing structural-scan file",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--structural-scan", filepath.Join(tmp, "missing.json")},
			wantCode: 1,
			wantErr:  "read --structural-scan",
		},
		{
			name:     "git-root not a git repository",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--git-root", tmp},
			wantCode: 1,
			wantErr:  "collect git contract window",
		},
		{
			name:     "unwritable output path",
			args:     []string{"arch-metrics", "--fixture", validSnapPath, "--output", filepath.Join(tmp, "nonexistent-dir", "out.json")},
			wantCode: 1,
			wantErr:  "write output",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, &stdout, &stderr)
			if code != tc.wantCode {
				t.Fatalf("run(%v) = %d, want %d (stderr=%s)", tc.args, code, tc.wantCode, stderr.String())
			}
			if tc.wantErr != "" && !strings.Contains(stderr.String(), tc.wantErr) {
				t.Fatalf("stderr %q does not contain %q", stderr.String(), tc.wantErr)
			}
		})
	}
}

func TestArchMetricsCLIOfflineFormatsAndCorpusParity(t *testing.T) {
	corpusDir := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "arch_metrics", "v1")
	tmp := t.TempDir()

	// Exercise complete-replay across json, markdown/md, and prometheus/prom + --output.
	inPath := filepath.Join(corpusDir, "complete-replay.input.json")
	expProm, err := os.ReadFile(filepath.Join(corpusDir, "complete-replay.expected.prom"))
	if err != nil {
		t.Fatalf("read expected prom: %v", err)
	}
	expMD, err := os.ReadFile(filepath.Join(corpusDir, "complete-replay.expected.md"))
	if err != nil {
		t.Fatalf("read expected md: %v", err)
	}

	for _, tc := range []struct {
		format string
		want   string
	}{
		{"prometheus", string(expProm)},
		{"prom", string(expProm)},
		{"markdown", string(expMD)},
		{"md", string(expMD)},
	} {
		outFile := filepath.Join(tmp, "out-"+tc.format+".txt")
		var stdout, stderr bytes.Buffer
		code := run([]string{"arch-metrics", "--fixture", inPath, "--format", tc.format, "--output", outFile}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("arch-metrics --format %s failed (%d): %s", tc.format, code, stderr.String())
		}
		if stdout.String() != tc.want {
			t.Fatalf("arch-metrics --format %s stdout mismatch", tc.format)
		}
		written, err := os.ReadFile(outFile)
		if err != nil {
			t.Fatalf("read --output %s: %v", outFile, err)
		}
		if string(written) != tc.want {
			t.Fatalf("arch-metrics --format %s output file mismatch", tc.format)
		}
	}

	// Indeterminate fixture must still exit 0 with evidence_status="indeterminate".
	indetPath := filepath.Join(corpusDir, "indeterminate-truncated.input.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{"arch-metrics", "--fixture", indetPath, "--format", "json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("indeterminate fixture exited %d, want 0 (stderr=%s)", code, stderr.String())
	}
	var rep factorycontrol.ArchMetricsReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal indeterminate report: %v", err)
	}
	if rep.EvidenceStatus != factorycontrol.EvidenceStatusIndeterminate || !rep.DryRun {
		t.Fatalf("unexpected indeterminate report header: status=%q dry_run=%t", rep.EvidenceStatus, rep.DryRun)
	}
}

func TestArchMetricsCLILiveReadOnlyGitHubAndControllerExport(t *testing.T) {
	tmp := t.TempDir()
	repo := "synthetic/planfi-cli"
	qAt := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	dAt := time.Date(2026, 12, 20, 10, 1, 30, 0, time.UTC)
	boolTrue := true

	exportPath := filepath.Join(tmp, "controller-export.json")
	writeTestJSON(t, exportPath, factorycontrol.ControllerObservationExport{
		Schema:           factorycontrol.ControllerObservationExportSchemaV1,
		Repository:       repo,
		Complete:         &boolTrue,
		TimelineComplete: &boolTrue,
		StageTimings: []factorycontrol.ControllerStageTimingObservation{
			{
				Repository:   repo,
				Issue:        501,
				Stage:        "arch-review",
				QueuedAt:     &qAt,
				DispatchedAt: &dAt,
			},
		},
	})

	gitHistoryPath := filepath.Join(tmp, "git-history.json")
	writeTestJSON(t, gitHistoryPath, factorycontrol.GitContractWindow{
		Schema:              factorycontrol.FactoryGitContractWindowSchemaV1,
		ShippedAnchorSource: factorycontrol.ShippedAnchorSourceEmptyRepo,
		CommitsAnalyzed:     1,
		AdditiveOpsCount:    2,
	})

	scanPath := filepath.Join(tmp, "structural-scan.json")
	writeTestJSON(t, scanPath, factorycontrol.StructuralDuplicateScan{
		Schema:                           factorycontrol.FactoryStructuralDuplicateScanSchemaV1,
		DeprecatedOpAliasesCount:         3,
		TrackedCohesionRemediationsCount: 2,
	})

	var methods []string
	sawClosedIssues := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		prefix := "/repos/" + repo
		switch r.URL.Path {
		case prefix + "/issues":
			if r.URL.Query().Get("state") == "closed" {
				sawClosedIssues = true
			}
			_, _ = w.Write([]byte("[]"))
		case prefix + "/pulls":
			_, _ = w.Write([]byte("[]"))
		case prefix + "/actions/runs":
			_, _ = w.Write([]byte(`{"total_count":0,"workflow_runs":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"arch-metrics",
		"--repo", repo,
		"--api-url", srv.URL,
		"--controller-export", exportPath,
		"--git-history", gitHistoryPath,
		"--structural-scan", scanPath,
		"--since", "2026-11-24T00:00:00Z",
		"--until", "2026-12-24T00:00:00Z",
		"--format", "json",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("live arch-metrics exited %d, want 0 (stderr=%s)", code, stderr.String())
	}
	if len(methods) == 0 {
		t.Fatalf("expected HTTP requests to mock GitHub API")
	}
	for _, m := range methods {
		if m != http.MethodGet {
			t.Fatalf("live arch-metrics issued non-GET HTTP method %q", m)
		}
	}
	if !sawClosedIssues {
		t.Fatalf("expected live arch-metrics to call FetchEscalationSnapshot with IncludeClosedIssues=true")
	}

	var rep factorycontrol.ArchMetricsReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal live report: %v", err)
	}
	if !rep.DryRun || rep.EvidenceStatus != factorycontrol.EvidenceStatusComplete {
		t.Fatalf("unexpected live report status: dry_run=%t status=%q missing=%v", rep.DryRun, rep.EvidenceStatus, rep.MissingEvidence)
	}
	cq := rep.Outcomes.GateLatencyAndOverhead.ControllerQueueWaitSeconds
	if cq.EvidenceStatus != factorycontrol.EvidenceStatusComplete || cq.MedianSeconds == nil || *cq.MedianSeconds != 90 {
		t.Fatalf("expected controller_queue_wait_seconds median=90 from --controller-export, got %+v", cq)
	}
	if rep.Outcomes.PublicContractChurn.AdditiveOpsCount == nil || *rep.Outcomes.PublicContractChurn.AdditiveOpsCount != 2 {
		t.Fatalf("expected additive_ops_count=2 from --git-history, got %+v", rep.Outcomes.PublicContractChurn)
	}
	if rep.Outcomes.DuplicatePrimitives.DeprecatedOpAliasesCount == nil || *rep.Outcomes.DuplicatePrimitives.DeprecatedOpAliasesCount != 3 {
		t.Fatalf("expected deprecated_op_aliases_count=3 from --structural-scan, got %+v", rep.Outcomes.DuplicatePrimitives)
	}

	// Verify GitHub 500 error returns exit code 1.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"upstream failure"}`))
	}))
	defer errSrv.Close()

	stdout.Reset()
	stderr.Reset()
	errCode := run([]string{"arch-metrics", "--repo", repo, "--api-url", errSrv.URL}, &stdout, &stderr)
	if errCode != 1 {
		t.Fatalf("GitHub error exited %d, want 1 (stderr=%s)", errCode, stderr.String())
	}
}

func TestArchMetricsCLIGitRootAndShippedAnchor(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repoDir, "cli"), 0o755); err != nil {
		t.Fatalf("mkdir cli: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, "planning"), 0o755); err != nil {
		t.Fatalf("mkdir planning: %v", err)
	}

	runGit := func(env []string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		cmd.Env = append(os.Environ(), env...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGit(nil, "init", "-b", "main")
	runGit(nil, "config", "user.name", "Synthetic")
	runGit(nil, "config", "user.email", "synthetic@example.invalid")

	baseOps := `package cli
func init() {
	registerOperation(operation[ReqA, ResA]("op-a", "budget", "read", "desc"))
}
`
	if err := os.WriteFile(filepath.Join(repoDir, "cli", "ops_budget.go"), []byte(baseOps), 0o644); err != nil {
		t.Fatalf("write base ops: %v", err)
	}
	runGit(nil, "add", ".")
	runGit([]string{"GIT_AUTHOR_DATE=2026-11-20T00:00:00Z", "GIT_COMMITTER_DATE=2026-11-20T00:00:00Z"}, "commit", "-m", "initial shipped op")
	runGit(nil, "tag", "v0.1.0-rc.1")

	addedOps := `package cli
func init() {
	registerOperation(operation[ReqB, ResB]("op-b", "tax", "read", "desc"))
}
`
	if err := os.WriteFile(filepath.Join(repoDir, "cli", "ops_tax.go"), []byte(addedOps), 0o644); err != nil {
		t.Fatalf("write added ops: %v", err)
	}
	runGit(nil, "add", ".")
	runGit([]string{"GIT_AUTHOR_DATE=2026-12-10T00:00:00Z", "GIT_COMMITTER_DATE=2026-12-10T00:00:00Z"}, "commit", "-m", "add op-b")

	obs := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	boolTrue := true
	boolFalse := false
	snapPath := filepath.Join(tmp, "snap.json")
	writeTestJSON(t, snapPath, factorycontrol.Snapshot{
		Repository: "synthetic/planfi-cli",
		ObservedAt: &obs,
		ObservationCompleteness: &factorycontrol.SnapshotObservationCompleteness{
			Issues:       &factorycontrol.CollectionObservationCompleteness{Complete: &boolTrue, Truncated: &boolFalse, PageCount: 1},
			PullRequests: &factorycontrol.CollectionObservationCompleteness{Complete: &boolTrue, Truncated: &boolFalse, PageCount: 1},
		},
	})

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"arch-metrics",
		"--fixture", snapPath,
		"--git-root", repoDir,
		"--shipped-anchor", "v0.1.0-rc.1",
		"--window-days", "30",
		"--max-commits", "10",
		"--format", "json",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("arch-metrics --git-root exited %d, want 0 (stderr=%s)", code, stderr.String())
	}
	var rep factorycontrol.ArchMetricsReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal git-root report: %v", err)
	}
	pc := rep.Outcomes.PublicContractChurn
	if pc.EvidenceStatus != factorycontrol.EvidenceStatusComplete || pc.ShippedAnchorSource != factorycontrol.ShippedAnchorSourceExplicitRef || pc.AdditiveOpsCount == nil || *pc.AdditiveOpsCount != 1 {
		t.Fatalf("unexpected public_contract_churn from --git-root: %+v", pc)
	}
	if rep.Outcomes.DuplicatePrimitives.EvidenceStatus != factorycontrol.EvidenceStatusComplete {
		t.Fatalf("expected --git-root to auto-run structural scan, got %+v", rep.Outcomes.DuplicatePrimitives)
	}

	// Bad --shipped-anchor ref must return exit 1.
	stdout.Reset()
	stderr.Reset()
	badRefCode := run([]string{
		"arch-metrics",
		"--fixture", snapPath,
		"--git-root", repoDir,
		"--shipped-anchor", "refs/tags/does-not-exist",
	}, &stdout, &stderr)
	if badRefCode != 1 {
		t.Fatalf("invalid --shipped-anchor exited %d, want 1 (stderr=%s)", badRefCode, stderr.String())
	}
}

func TestArchMetricsCLIStatusPrometheusBackwardCompatibility(t *testing.T) {
	fixture := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "circuit_breaker_drill.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{"status", "--fixture", fixture, "--prometheus"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("status --prometheus exited %d, want 0 (stderr=%s)", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"planfi_factory_circuit_breaker_open 1",
		"planfi_factory_main_green 0",
		"planfi_factory_first_pass_ci_ratio ",
		"planfi_factory_capability_corrective_slices_total ",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("status --prometheus missing legacy metric %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "planfi_factory_arch_") {
		t.Fatalf("status --prometheus must remain untouched and not emit planfi_factory_arch_* series:\n%s", out)
	}
}

func writeTestJSON(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", path, err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
