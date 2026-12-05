package factorycontrol

import (
	"strings"
	"testing"
	"time"
)

func TestFailureBriefFirstAttemptEmpty(t *testing.T) {
	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		Issues:     []Issue{{Number: 408, Title: "Failure brief", State: "open", Labels: []string{"stage:ready", "mix:hygiene"}}},
	}
	brief := BuildFailureBrief(snap, 408, BriefOptions{})
	if brief.AttemptCount != 0 || len(brief.PriorAttempts) != 0 {
		t.Fatalf("expected 0 prior attempts, got %+v", brief)
	}
	if !strings.Contains(brief.Markdown, "## Prior Attempts & Blocking Findings") {
		t.Fatalf("missing expected heading:\n%s", brief.Markdown)
	}
	if brief.BriefBytes != len(brief.Markdown) {
		t.Fatalf("brief_bytes mismatch: %d != %d", brief.BriefBytes, len(brief.Markdown))
	}
}

func TestFailureBriefCIAndReviewerFindingsAndRepeatTelemetry(t *testing.T) {
	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "Contributor checks", Status: "completed", Conclusion: "success", CreatedAt: base}},
		Issues:     []Issue{{Number: 408, Title: "Failure brief", State: "open", Labels: []string{"stage:ready", "mix:hygiene"}}},
		PullRequests: []PullRequest{
			{
				Number:    501,
				State:     "closed",
				HeadRef:   "feat/408-try-1",
				HeadSHA:   "1111111111111111111111111111111111111111",
				Body:      "Closes #408",
				CreatedAt: base,
				CheckRuns: []CheckRun{
					{
						Name:       "Contributor checks/check",
						Conclusion: "failure",
						RawLog:     "\x1b[31mFAIL: TestFoo\x1b[0m\n=== RUN TestBar\nAuthorization: Bearer ghp_secret1234567890abcdef\nFAIL: TestFoo\n",
					},
				},
				Reviews: []ReviewComment{
					{
						ID:        10,
						Verdict:   "REQUEST_CHANGES",
						CreatedAt: base.Add(10 * time.Minute),
						Findings: []BlockingFinding{
							{File: "cli/ops_schema.go", Line: 42, FailureMode: "float64_contract", MinimalFix: "Use planning.USD"},
						},
					},
				},
			},
			{
				Number:    502,
				State:     "open",
				HeadRef:   "feat/408-try-2",
				HeadSHA:   "2222222222222222222222222222222222222222",
				Body:      "Closes #408",
				CreatedAt: base.Add(time.Hour),
				CheckRuns: []CheckRun{
					{
						Name:       "Contributor checks/check",
						Conclusion: "failure",
						ErrorLines: []string{"api_key=sk-supersecretkey1234567890", "expected USD string"},
					},
				},
				Reviews: []ReviewComment{
					{
						ID:        11,
						Verdict:   "REQUEST_CHANGES",
						CreatedAt: base.Add(70 * time.Minute),
						Findings: []BlockingFinding{
							{File: "cli/ops_schema.go", Line: 45, FailureMode: "float64_contract", MinimalFix: "Replace float64 with planning.USD"},
						},
					},
				},
			},
		},
	}

	brief := BuildFailureBrief(snap, 408, BriefOptions{})
	if brief.AttemptCount != 2 || len(brief.PriorAttempts) != 2 {
		t.Fatalf("expected 2 attempts, got %+v", brief)
	}
	if len(brief.RepeatedFailureClasses) != 2 {
		t.Fatalf("expected 2 repeated failure classes (ci + review), got %+v", brief.RepeatedFailureClasses)
	}
	for _, want := range []string{
		"## Prior Attempts & Blocking Findings",
		"111111111111",
		"222222222222",
		"Contributor checks/check",
		"cli/ops_schema.go:42",
		"float64_contract",
		"[REDACTED]",
	} {
		if !strings.Contains(brief.Markdown, want) {
			t.Fatalf("brief markdown missing %q:\n%s", want, brief.Markdown)
		}
	}
	for _, secret := range []string{"ghp_secret1234567890abcdef", "sk-supersecretkey1234567890", "\x1b["} {
		if strings.Contains(brief.Markdown, secret) {
			t.Fatalf("brief leaked secret or ANSI code %q:\n%s", secret, brief.Markdown)
		}
	}

	// Verify Prometheus telemetry counter increments for repeated failure classes.
	dec, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if dec.Metrics.RetryRepeatFailureTotal != 2 {
		t.Fatalf("expected planfi_factory_retry_repeat_failure_total=2, got %d", dec.Metrics.RetryRepeatFailureTotal)
	}
	prom := FormatPrometheus(dec.Metrics)
	if !strings.Contains(prom, "planfi_factory_retry_repeat_failure_total 2") {
		t.Fatalf("prometheus output missing repeat failure total:\n%s", prom)
	}
}

func TestFailureBriefStrictlyBoundedOnHugeLogs(t *testing.T) {
	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	hugeLog := strings.Repeat("ERROR: synthetic failure line with verbose stack trace details\n", 3000) // >150 KB
	var prs []PullRequest
	for i := 1; i <= 5; i++ {
		prs = append(prs, PullRequest{
			Number:    600 + i,
			State:     "closed",
			HeadRef:   "feat/408-huge",
			HeadSHA:   strings.Repeat(string(rune('0'+i)), 40),
			Body:      "Closes #408",
			CreatedAt: base.Add(time.Duration(i) * time.Minute),
			CheckRuns: []CheckRun{{Name: "Contributor checks/check", Conclusion: "failure", RawLog: hugeLog}},
		})
	}
	snap := Snapshot{Repository: "synthetic/planfi-cli", PullRequests: prs}
	brief := BuildFailureBrief(snap, 408, BriefOptions{MaxAttempts: 3, MaxBytes: 1024})
	if brief.AttemptCount != 5 {
		t.Fatalf("expected attempt_count=5, got %d", brief.AttemptCount)
	}
	if len(brief.PriorAttempts) != 3 {
		t.Fatalf("expected at most 3 kept attempts, got %d", len(brief.PriorAttempts))
	}
	if brief.PriorAttempts[len(brief.PriorAttempts)-1].PRNumber != 605 {
		t.Fatalf("expected most recent attempt PR #605 preserved, got %+v", brief.PriorAttempts)
	}
	if brief.BriefBytes > 1024 || len(brief.Markdown) > 1024 {
		t.Fatalf("brief exceeded 1024-byte cap: %d bytes", brief.BriefBytes)
	}
	if !strings.Contains(brief.Markdown, "PR #605") {
		t.Fatalf("expected most recent PR #605 in bounded markdown:\n%s", brief.Markdown)
	}
}
