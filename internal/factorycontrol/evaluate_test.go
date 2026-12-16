package factorycontrol

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func boolPtr(v bool) *bool { return &v }

func TestCircuitBreakerRedMainBlocksFeatures(t *testing.T) {
	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		MainRuns: []WorkflowRun{
			{ID: 1, Name: "Contributor checks", Status: "completed", Conclusion: "success", CreatedAt: base},
			{ID: 2, Name: "Contributor checks", Status: "completed", Conclusion: "failure", CreatedAt: base.Add(time.Hour)},
		},
		Issues: []Issue{
			{Number: 10, Title: "New retirement feature", State: "open", Labels: []string{"stage:ready", "mix:feature"}},
		},
	}

	dec, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.CircuitBreaker != "open" || dec.MainGreen || dec.Action != "incident_triage" {
		t.Fatalf("expected open circuit breaker for red main, got %+v", dec)
	}
	if dec.Metrics.CircuitBreakerOpen != 1 || dec.Metrics.MainGreen != 0 {
		t.Fatalf("unexpected circuit-breaker metrics: %+v", dec.Metrics)
	}
	if len(dec.Blocked) != 1 || dec.Blocked[0].Number != 10 {
		t.Fatalf("expected issue #10 blocked, got %+v", dec.Blocked)
	}
}

func TestCircuitBreakerOpenIncidentAndConsecutivePRFailures(t *testing.T) {
	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	// Open incident issue with green main still trips circuit breaker.
	incidentSnap := Snapshot{
		Repository: "synthetic/planfi-cli",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "Contributor checks", Status: "completed", Conclusion: "success", CreatedAt: base}},
		Issues: []Issue{
			{Number: 20, Title: "Conformance regression", State: "open", Labels: []string{"incident", "mix:hygiene"}},
			{Number: 21, Title: "Feature ready", State: "open", Labels: []string{"stage:ready", "mix:feature"}},
		},
	}
	dec, err := Evaluate(incidentSnap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.CircuitBreaker != "open" || dec.Action != "incident_triage" || dec.SelectedIssue == nil || dec.SelectedIssue.Number != 20 {
		t.Fatalf("expected incident triage selecting #20, got %+v", dec)
	}

	// Two consecutive PRs failing for the same root cause trips circuit breaker.
	repeatSnap := Snapshot{
		Repository: "synthetic/planfi-cli",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "Contributor checks", Status: "completed", Conclusion: "success", CreatedAt: base}},
		PullRequests: []PullRequest{
			{Number: 101, State: "open", FailureCause: "postgres-timeout", CreatedAt: base.Add(time.Minute)},
			{Number: 102, State: "open", FailureCause: "postgres-timeout", CreatedAt: base.Add(2 * time.Minute)},
		},
		Issues: []Issue{
			{Number: 30, Title: "Feature ready", State: "open", Labels: []string{"stage:ready", "mix:feature"}},
		},
	}
	dec2, err := Evaluate(repeatSnap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec2.CircuitBreaker != "open" || dec2.Action != "incident_triage" {
		t.Fatalf("expected open circuit breaker on repeated PR failure, got %+v", dec2)
	}
}

func TestWorkMixSelector602020(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var issues []Issue
	// Last 10 labeled issues: 8 feature (0.80), 2 hygiene (0.20), 0 dx (0.00).
	// Target is 0.60 / 0.20 / 0.20 -> dx has largest deficit (+0.20).
	for i := 1; i <= 8; i++ {
		closed := base.Add(time.Duration(i) * time.Hour)
		issues = append(issues, Issue{
			Number: i, Title: "Closed feature", State: "closed",
			Labels: []string{"mix:feature"}, ClosedAt: &closed,
		})
	}
	for i := 9; i <= 10; i++ {
		closed := base.Add(time.Duration(i) * time.Hour)
		issues = append(issues, Issue{
			Number: i, Title: "Closed hygiene", State: "closed",
			Labels: []string{"mix:hygiene"}, ClosedAt: &closed,
		})
	}
	// Add two open stage:ready candidates (one feature, one dx) with older timestamps
	// so the window of 10 closed issues determines the deficit cleanly.
	issues = append(issues,
		Issue{Number: 50, Title: "Ready feature", State: "open", Labels: []string{"stage:ready", "mix:feature"}, CreatedAt: base.Add(-2 * time.Hour)},
		Issue{Number: 51, Title: "Ready DX fix", State: "open", Labels: []string{"stage:ready", "mix:dx"}, CreatedAt: base.Add(-1 * time.Hour)},
	)

	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "Contributor checks", Status: "completed", Conclusion: "success", CreatedAt: base}},
		Issues:     issues,
	}

	dec, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.CircuitBreaker != "closed" || dec.Action != "dispatch_issue" {
		t.Fatalf("expected dispatch_issue, got %+v", dec)
	}
	if dec.SelectedIssue == nil || dec.SelectedIssue.Number != 51 || dec.SelectedIssue.MixBucket != "dx" {
		t.Fatalf("expected dx issue #51 selected, got %+v", dec.SelectedIssue)
	}
	if dec.WorkMix.PreferredBucket != "dx" {
		t.Fatalf("expected preferred bucket dx, got %+v", dec.WorkMix)
	}
}

func TestDomainWIPContentionNeedsHumanAndRetryCap(t *testing.T) {
	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "Contributor checks", Status: "completed", Conclusion: "success", CreatedAt: base}},
		PullRequests: []PullRequest{
			{
				Number:       200,
				Title:        "Active budget PR",
				State:        "open",
				HeadRef:      "feat/budget-work",
				ChangedFiles: []string{"cli/ops_budget.go", "cli/ops_schema.go"},
			},
		},
		Issues: []Issue{
			{Number: 1, Title: "Blocked by budget domain", State: "open", Labels: []string{"stage:ready", "mix:feature"}, Domains: []string{"budget"}},
			{Number: 2, Title: "Blocked by cli/ops_schema.go contention", State: "open", Labels: []string{"stage:ready", "mix:feature"}, Body: "Edits cli/ops_schema.go"},
			{Number: 3, Title: "Awaiting human decision", State: "open", Labels: []string{"needs-human", "mix:feature"}},
			{Number: 4, Title: "Thrashing ticket", State: "open", Labels: []string{"stage:ready", "mix:feature"}, Attempts: 4},
			{Number: 5, Title: "Eligible hygiene ticket", State: "open", Labels: []string{"stage:ready", "mix:hygiene"}, Domains: []string{"releases"}},
		},
	}

	dec, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.Action != "dispatch_issue" || dec.SelectedIssue == nil || dec.SelectedIssue.Number != 5 {
		t.Fatalf("expected eligible issue #5, got %+v", dec)
	}
	if len(dec.ContentionLocks) != 1 || dec.ContentionLocks[0].File != "cli/ops_schema.go" {
		t.Fatalf("expected cli/ops_schema.go contention lock, got %+v", dec.ContentionLocks)
	}
	if len(dec.Blocked) != 4 {
		t.Fatalf("expected 4 blocked issues, got %+v", dec.Blocked)
	}
	if len(dec.Escalations) != 2 {
		t.Fatalf("expected 2 escalations (needs-human + retry cap), got %+v", dec.Escalations)
	}
}

func TestResumeInPlacePrioritizedOverNewTickets(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "resume_pr.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snap Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}

	dec, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.Action != "resume_pr" || dec.SelectedIssue == nil {
		t.Fatalf("expected resume_pr action, got %+v", dec)
	}
	sel := dec.SelectedIssue
	if sel.Number != 401 || sel.ExistingPR != 404 || sel.ResumeBranch != "ci/401-rc-evidence" {
		t.Fatalf("unexpected resume target: %+v", sel)
	}
	if !strings.Contains(sel.HumanDecision, "## Human decision") || !strings.Contains(sel.DispatchBrief, "Authoritative maintainer direction") {
		t.Fatalf("expected human decision at top of dispatch brief, got %+v", sel)
	}
}

func TestMetricsAndPrometheusFormat(t *testing.T) {
	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	mergedAt := base.Add(time.Hour)
	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "Contributor checks", Status: "completed", Conclusion: "success", CreatedAt: base}},
		Issues: []Issue{
			{Number: 1, Title: "Research", State: "open", Labels: []string{"stage:research", "mix:feature"}},
			{Number: 2, Title: "Spec", State: "open", Labels: []string{"stage:spec", "mix:dx"}},
			{Number: 3, Title: "Ready", State: "open", Labels: []string{"stage:ready", "mix:hygiene"}},
			{Number: 4, Title: "Review", State: "open", Labels: []string{"stage:review", "mix:feature"}},
			{Number: 5, Title: "Needs human", State: "open", Labels: []string{"needs-human", "mix:feature"}},
		},
		PullRequests: []PullRequest{
			{Number: 11, State: "closed", Merged: true, FirstPassCI: boolPtr(true), Retries: 0, MergedAt: &mergedAt},
			{Number: 12, State: "closed", Merged: true, FirstPassCI: boolPtr(false), Retries: 2, MergedAt: &mergedAt},
			{Number: 13, State: "closed", Merged: true, FirstPassCI: boolPtr(true), Retries: 1, MergedAt: &mergedAt},
			{Number: 14, State: "closed", Merged: true, FirstPassCI: boolPtr(true), Retries: 1, MergedAt: &mergedAt},
		},
	}

	dec, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.Metrics.FirstPassCIRatio != 0.75 {
		t.Fatalf("expected first_pass_ci_ratio=0.75, got %v", dec.Metrics.FirstPassCIRatio)
	}
	if dec.Metrics.RetriesToMergeAvg != 1.0 {
		t.Fatalf("expected retries_to_merge_avg=1.0, got %v", dec.Metrics.RetriesToMergeAvg)
	}

	prom := FormatPrometheus(dec.Metrics)
	for _, metric := range []string{
		"planfi_factory_circuit_breaker_open 0",
		"planfi_factory_main_green 1",
		"planfi_factory_first_pass_ci_ratio 0.7500",
		"planfi_factory_retries_to_merge_avg 1.0000",
		`planfi_factory_work_mix_ratio{bucket="feature"}`,
		`planfi_factory_work_mix_ratio{bucket="dx"}`,
		`planfi_factory_work_mix_ratio{bucket="hygiene"}`,
		`planfi_factory_open_issues{stage="research"} 1`,
		`planfi_factory_open_issues{stage="spec"} 1`,
		`planfi_factory_open_issues{stage="ready"} 1`,
		`planfi_factory_open_issues{stage="review"} 1`,
		`planfi_factory_open_issues{stage="incident"} 0`,
		`planfi_factory_open_issues{stage="needs_human"} 1`,
	} {
		if !strings.Contains(prom, metric) {
			t.Fatalf("prometheus output missing %q:\n%s", metric, prom)
		}
	}
}

func TestCircuitBreakerDrillFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "circuit_breaker_drill.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snap Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	dec, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.CircuitBreaker != "open" || dec.MainGreen || dec.Action != "incident_triage" {
		t.Fatalf("drill fixture did not trip circuit breaker: %+v", dec)
	}
	if len(dec.Blocked) != 1 || dec.Blocked[0].Number != 501 {
		t.Fatalf("drill fixture did not block ready feature #501: %+v", dec.Blocked)
	}
}

func TestMalformedPayloadsAndGitHubClientErrors(t *testing.T) {
	// Malformed snapshots fail cleanly.
	for _, bad := range []Snapshot{
		{Issues: []Issue{{Number: 0, State: "open"}}},
		{Issues: []Issue{{Number: 1, State: "unknown"}}},
		{Issues: []Issue{{Number: 1, State: "open", Attempts: -1}}},
		{PullRequests: []PullRequest{{Number: -5, State: "open"}}},
		{PullRequests: []PullRequest{{Number: 1, State: "draft"}}},
		{PullRequests: []PullRequest{{Number: 1, State: "open", Retries: -2}}},
	} {
		if _, err := Evaluate(bad, DefaultConfig()); err == nil {
			t.Fatalf("expected validation error for malformed snapshot %+v", bad)
		}
	}

	// Incomplete snapshot with zero runs/issues/PRs succeeds cleanly as idle.
	emptyDec, err := Evaluate(Snapshot{Repository: "synthetic/empty"}, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if emptyDec.CircuitBreaker != "closed" || emptyDec.Action != "idle" {
		t.Fatalf("expected closed/idle for empty snapshot, got %+v", emptyDec)
	}

	// GitHub client against mock HTTP server (error must never leak token).
	secretToken := "ghp_super_secret_token_value"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.Contains(r.URL.Path, "/actions/workflows") {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("internal error"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	client := &GitHubClient{BaseURL: srv.URL, Token: secretToken, HTTPClient: srv.Client()}
	_, err = client.FetchSnapshot(context.Background(), "owner/repo")
	if err == nil {
		t.Fatal("expected HTTP 500 error from GitHub client")
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("error leaked secret token: %v", err)
	}
}

func TestControlPlaneSelfRunsAndCancelledMainRunsIgnored(t *testing.T) {
	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		MainRuns: []WorkflowRun{
			{ID: 1, Name: "Contributor checks", Path: ".github/workflows/contributor-checks.yml", Status: "completed", Conclusion: "success", CreatedAt: base},
			{ID: 2, Name: "Contributor checks", Path: ".github/workflows/contributor-checks.yml", Status: "completed", Conclusion: "cancelled", CreatedAt: base.Add(time.Minute)},
			{ID: 3, Name: "Factory control plane", Path: ".github/workflows/factory-control.yml", Status: "completed", Conclusion: "failure", CreatedAt: base.Add(2 * time.Minute)},
			{ID: 4, Name: "Factory control plane", Path: ".github/workflows/factory-control.yml", Status: "completed", Conclusion: "cancelled", CreatedAt: base.Add(3 * time.Minute)},
		},
		Issues: []Issue{
			{Number: 60, Title: "Ready ticket", State: "open", Labels: []string{"stage:ready", "mix:feature"}},
		},
	}

	dec, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.CircuitBreaker != "closed" || !dec.MainGreen || dec.Action != "dispatch_issue" {
		t.Fatalf("control-plane self runs or cancelled runs should not trip breaker: %+v", dec)
	}

	// Incident issue also carrying stage:ready should be selected, not duplicated in blocked.
	incSnap := Snapshot{
		Repository: "synthetic/planfi-cli",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "Contributor checks", Status: "completed", Conclusion: "failure", CreatedAt: base}},
		Issues: []Issue{
			{Number: 61, Title: "Red main incident", State: "open", Labels: []string{"incident", "stage:ready", "mix:hygiene"}},
			{Number: 62, Title: "Feature held", State: "open", Labels: []string{"stage:ready", "mix:feature"}},
		},
	}
	incDec, err := Evaluate(incSnap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if incDec.SelectedIssue == nil || incDec.SelectedIssue.Number != 61 {
		t.Fatalf("expected incident #61 selected, got %+v", incDec.SelectedIssue)
	}
	if len(incDec.Blocked) != 1 || incDec.Blocked[0].Number != 62 {
		t.Fatalf("expected only non-incident #62 blocked, got %+v", incDec.Blocked)
	}
}

func TestGitHubClientFetchSnapshotHappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/actions/workflows"):
			_, _ = w.Write([]byte(`{"workflows":[{"id":10,"name":"Contributor checks","path":".github/workflows/contributor-checks.yml","state":"active"},{"id":20,"name":"Factory control plane","path":".github/workflows/factory-control.yml","state":"active"}]}`))
		case strings.HasSuffix(r.URL.Path, "/actions/workflows/10/runs"):
			_, _ = w.Write([]byte(`{"workflow_runs":[{"id":77,"name":"Contributor checks","path":".github/workflows/contributor-checks.yml","status":"completed","conclusion":"success","head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","created_at":"2026-12-05T10:00:00Z"}]}`))
		case strings.HasSuffix(r.URL.Path, "/actions/workflows/20/runs"):
			t.Error("FetchSnapshot must skip Factory control plane workflow")
			w.WriteHeader(http.StatusInternalServerError)
		case strings.HasSuffix(r.URL.Path, "/issues"):
			_, _ = w.Write([]byte(`[{"number":405,"title":"Control plane","state":"open","labels":[{"name":"stage:ready"},{"name":"mix:hygiene"}],"created_at":"2026-12-05T09:00:00Z"},{"number":404,"title":"PR item","state":"open","pull_request":{}}]`))
		case strings.HasSuffix(r.URL.Path, "/issues/405/comments"):
			_, _ = w.Write([]byte(`[{"id":1,"body":"## Human decision\n\nShip it.","created_at":"2026-12-05T09:30:00Z","user":{"login":"maintainer"}}]`))
		case strings.HasSuffix(r.URL.Path, "/issues/405/events"):
			_, _ = w.Write([]byte(`[{"event":"labeled","label":{"name":"needs-human"},"created_at":"2026-12-05T09:20:00Z"},{"event":"unlabeled","label":{"name":"needs-human"},"created_at":"2026-12-05T09:35:00Z"}]`))
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			_, _ = w.Write([]byte(`[{"number":412,"title":"Implement control plane","body":"Closes #405","state":"open","head":{"ref":"feat/405-control","sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},"base":{"ref":"main"},"created_at":"2026-12-05T09:10:00Z"}]`))
		case strings.HasSuffix(r.URL.Path, "/pulls/412/files"):
			_, _ = w.Write([]byte(`[{"filename":"cmd/factory-control/main.go"}]`))
		case strings.HasSuffix(r.URL.Path, "/check-runs"):
			_, _ = w.Write([]byte(`{"check_runs":[{"name":"Contributor checks/check","conclusion":"failure","head_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","output":{"title":"Test failed","summary":"FAIL: TestFoo"}}]}`))
		case strings.HasSuffix(r.URL.Path, "/pulls/412/reviews"):
			_, _ = w.Write([]byte(`[{"id":1,"state":"CHANGES_REQUESTED","commit_id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","body":"- fix it","submitted_at":"2026-12-05T09:15:00Z","user":{"login":"reviewer"}}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := &GitHubClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
	snap, err := client.FetchSnapshot(context.Background(), "owner/planfi-cli")
	if err != nil {
		t.Fatal(err)
	}
	dec, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.CircuitBreaker != "closed" || dec.Action != "resume_pr" || dec.SelectedIssue == nil || dec.SelectedIssue.ExistingPR != 412 {
		t.Fatalf("unexpected decision from fetched snapshot: %+v", dec)
	}
}

func TestPRDrainPrioritizedAheadOfNewReadyWork(t *testing.T) {
	base := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	mainGreen := []WorkflowRun{{ID: 1, Name: "Contributor checks", Status: "completed", Conclusion: "success", CreatedAt: base}}

	// 1. Approved green PR drains first via merge_pr ahead of review_pr, fix_pr, and stage:ready.
	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		MainRuns:   mainGreen,
		Issues: []Issue{
			{Number: 420, Title: "TLH screen", State: "open", Labels: []string{"stage:review", "mix:feature"}},
			{Number: 427, Title: "Roth conversion", State: "open", Labels: []string{"stage:review", "mix:feature"}},
			{Number: 431, Title: "Mortgage refi", State: "open", Labels: []string{"stage:review", "mix:feature"}},
			{Number: 432, Title: "RMD QCD schedule", State: "open", Labels: []string{"stage:ready", "mix:feature"}},
		},
		PullRequests: []PullRequest{
			{
				Number: 424, State: "open", HeadRef: "feat/tlh", HeadSHA: "1111111111111111", LinkedIssues: []int{420},
				CheckRuns: []CheckRun{{Name: "check", Conclusion: "success", HeadSHA: "1111111111111111"}},
				Reviews:   []ReviewComment{{ID: 1, Verdict: "COMMENTED", HeadSHA: "1111111111111111", Body: "Independent-Reviewer: agy/reviewer\nVerdict: APPROVE"}},
			},
			{
				Number: 429, State: "open", HeadRef: "feat/roth", HeadSHA: "2222222222222222", LinkedIssues: []int{427},
				CheckRuns: []CheckRun{{Name: "check", Conclusion: "success", HeadSHA: "2222222222222222"}},
			},
			{
				Number: 433, State: "open", HeadRef: "feat/refi", HeadSHA: "3333333333333333", LinkedIssues: []int{431},
				CheckRuns: []CheckRun{{Name: "check", Conclusion: "failure", HeadSHA: "3333333333333333"}},
			},
		},
	}

	dec, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.Action != "merge_pr" || dec.SelectedIssue == nil || dec.SelectedIssue.ExistingPR != 424 {
		t.Fatalf("expected merge_pr on PR #424, got %+v", dec)
	}

	// 2. Once #424 is closed/merged, unreviewed green PR #429 is selected via review_pr ahead of fix_pr #433 and ready #432.
	snap.Issues[0].State = "closed"
	snap.PullRequests[0].State = "closed"
	snap.PullRequests[0].Merged = true
	dec2, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec2.Action != "review_pr" || dec2.SelectedIssue == nil || dec2.SelectedIssue.ExistingPR != 429 {
		t.Fatalf("expected review_pr on PR #429, got %+v", dec2)
	}

	// 3. Once #429 is closed/merged, failing CI PR #433 is selected via fix_pr ahead of ready #432.
	snap.Issues[1].State = "closed"
	snap.PullRequests[1].State = "closed"
	snap.PullRequests[1].Merged = true
	dec3, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec3.Action != "fix_pr" || dec3.SelectedIssue == nil || dec3.SelectedIssue.ExistingPR != 433 {
		t.Fatalf("expected fix_pr on PR #433, got %+v", dec3)
	}
}

func TestIssueCommentContentionAndDomainLocks(t *testing.T) {
	base := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "Contributor checks", Status: "completed", Conclusion: "success", CreatedAt: base}},
		PullRequests: []PullRequest{
			{
				Number:       430,
				Title:        "Add compare-debt-payoff",
				State:        "open",
				HeadRef:      "feat/compare-debt-payoff",
				ChangedFiles: []string{"cli/ops.go", "cli/ops_loans.go", "cli/ops_schema.go", "release-files.txt"},
			},
		},
		Issues: []Issue{
			{
				Number: 431,
				Title:  "Research read-only mortgage refinance comparison",
				State:  "open",
				Labels: []string{"stage:ready", "mix:feature"},
				Comments: []Comment{
					{ID: 1, Body: "PM spec: dispatch from cli/ops_loans.go and register in cli/ops_schema.go."},
				},
			},
		},
	}

	dec, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.Action != "hold" || dec.SelectedIssue != nil {
		t.Fatalf("expected hold because PM spec comment conflicts with open PR #430, got %+v", dec)
	}
	if len(dec.Blocked) != 1 || dec.Blocked[0].Number != 431 {
		t.Fatalf("expected issue #431 blocked by comment domain/contention lock, got %+v", dec.Blocked)
	}
}

func TestReleaseFilesManifestDoesNotGloballyLockUnrelatedDomains(t *testing.T) {
	base := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "Contributor checks", Status: "completed", Conclusion: "success", CreatedAt: base}},
		PullRequests: []PullRequest{
			{
				Number:       752,
				Title:        "chore(deps): upgrade go modules",
				State:        "open",
				HeadRef:      "hygiene/issue-744-upgrade-go-deps",
				ChangedFiles: []string{"go.mod", "go.sum", "release-files.txt"},
			},
		},
		Issues: []Issue{
			{
				Number: 757,
				Title:  "Add 2026 paycheck statutory figures",
				State:  "open",
				Labels: []string{"stage:ready", "mix:feature", LabelScopeSingleSlice},
				Body:   "Update internal/specialist/tax-rules-2026.json and verify release-files.txt with package-release.py --check-sources.",
			},
		},
	}

	dec, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.Action != "dispatch_issue" || dec.SelectedIssue == nil || dec.SelectedIssue.Number != 757 {
		t.Fatalf("expected #757 to dispatch without global release-files.txt lock, got %+v", dec)
	}
	if len(dec.Blocked) != 0 {
		t.Fatalf("expected no blocked issues, got %+v", dec.Blocked)
	}
}
