package factorycontrol

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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

func TestFailureBriefGitHubStatesUTF8RedactionAndLongLineDedup(t *testing.T) {
	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	longErr := "ERROR: " + strings.Repeat("x", 220) + " — multi-byte tail"
	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		PullRequests: []PullRequest{
			{
				Number:    701,
				State:     "open",
				HeadRef:   "feat/408-edge",
				HeadSHA:   "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				Body:      "Closes #408",
				CreatedAt: base,
				CheckRuns: []CheckRun{
					{
						Name:       "Contributor checks/check",
						Conclusion: "failure",
						RawLog: strings.Join([]string{
							longErr,
							longErr,
							"GITHUB_TOKEN=opaque_secret_value_12345",
							"AWS_SECRET_ACCESS_KEY=another_secret_value_999",
							"DB_PASSWORD=supersecretpassword123",
							"ghu_userTokenValue12345678",
						}, "\n"),
					},
				},
				Reviews: []ReviewComment{
					{
						ID:        20,
						Verdict:   "CHANGES_REQUESTED",
						Body:      "- `cli/ops_schema.go:99` missing schema registration",
						CreatedAt: base.Add(time.Minute),
					},
				},
			},
			{
				Number:    702,
				State:     "open",
				HeadRef:   "feat/408-approved",
				HeadSHA:   "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				Body:      "Closes #408",
				CreatedAt: base.Add(2 * time.Minute),
				Reviews: []ReviewComment{
					{
						ID:        21,
						Verdict:   "APPROVED",
						Body:      "Resolved the prior REQUEST_CHANGES finding cleanly.",
						CreatedAt: base.Add(3 * time.Minute),
					},
				},
			},
		},
	}

	brief := BuildFailureBrief(snap, 408, BriefOptions{})
	if len(brief.PriorAttempts) != 2 {
		t.Fatalf("expected 2 attempts, got %d", len(brief.PriorAttempts))
	}
	if brief.PriorAttempts[0].ReviewerVerdict != "REQUEST_CHANGES" {
		t.Fatalf("expected CHANGES_REQUESTED normalized to REQUEST_CHANGES, got %q", brief.PriorAttempts[0].ReviewerVerdict)
	}
	if len(brief.PriorAttempts[0].BlockingFindings) != 1 || brief.PriorAttempts[0].BlockingFindings[0].File != "cli/ops_schema.go" {
		t.Fatalf("expected backtick file parsed from CHANGES_REQUESTED body, got %+v", brief.PriorAttempts[0].BlockingFindings)
	}
	if brief.PriorAttempts[1].ReviewerVerdict != "APPROVE" {
		t.Fatalf("expected APPROVED normalized to APPROVE (not overridden by body), got %q", brief.PriorAttempts[1].ReviewerVerdict)
	}
	// Long duplicate line must appear only once in ErrorLines.
	longCount := 0
	for _, line := range brief.PriorAttempts[0].ErrorLines {
		if strings.HasPrefix(line, "ERROR: xxxx") {
			longCount++
		}
		if !utf8.ValidString(line) {
			t.Fatalf("invalid UTF-8 in truncated error line: %q", line)
		}
	}
	if longCount != 1 {
		t.Fatalf("expected long duplicate line deduplicated to 1 entry, got %d", longCount)
	}
	for _, leaked := range []string{"opaque_secret_value_12345", "another_secret_value_999", "supersecretpassword123", "ghu_userTokenValue12345678"} {
		if strings.Contains(brief.Markdown, leaked) {
			t.Fatalf("secret leaked in markdown: %q\n%s", leaked, brief.Markdown)
		}
	}
	// UTF-8 boundary check across tight maxBytes values (hits multi-byte em dashes).
	for _, limit := range []int{60, 80, 95, 110, 140} {
		bounded := BuildFailureBrief(snap, 408, BriefOptions{MaxBytes: limit})
		if !utf8.ValidString(bounded.Markdown) {
			t.Fatalf("invalid UTF-8 at maxBytes=%d: %q", limit, bounded.Markdown)
		}
		if bounded.BriefBytes > limit {
			t.Fatalf("exceeded maxBytes=%d: got %d", limit, bounded.BriefBytes)
		}
	}
}

func TestBuildFailureBrief(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	t.Run("ignores_unanchored_prose_quoted_and_fenced_verdicts", func(t *testing.T) {
		snap := Snapshot{
			Repository: "synthetic/planfi-cli",
			PullRequests: []PullRequest{
				{
					Number:    801,
					State:     "open",
					HeadRef:   "feat/800-prose",
					HeadSHA:   "1111111111111111111111111111111111111111",
					Body:      "Closes #800",
					CreatedAt: base,
					Reviews: []ReviewComment{
						{
							ID:        301,
							State:     "COMMENTED",
							Body:      "Resolved the prior REQUEST_CHANGES finding cleanly and ready to APPROVE.",
							CreatedAt: base.Add(time.Minute),
						},
						{
							ID:        302,
							State:     "COMMENTED",
							Body:      "> Verdict: REQUEST_CHANGES\n\nQuoted example only.",
							CreatedAt: base.Add(2 * time.Minute),
						},
						{
							ID:        303,
							State:     "COMMENTED",
							Body:      "```\nVerdict: REQUEST_CHANGES\n```",
							CreatedAt: base.Add(3 * time.Minute),
						},
						{
							ID:        304,
							State:     "COMMENTED",
							Body:      "Summary prose first.\n\nVerdict: REQUEST_CHANGES",
							CreatedAt: base.Add(4 * time.Minute),
						},
					},
				},
			},
		}

		brief := BuildFailureBrief(snap, 800, BriefOptions{})
		if len(brief.PriorAttempts) != 1 {
			t.Fatalf("expected 1 attempt, got %d", len(brief.PriorAttempts))
		}
		if brief.PriorAttempts[0].ReviewerVerdict != "" {
			t.Fatalf("expected unanchored prose/quoted/fenced verdicts ignored, got %q", brief.PriorAttempts[0].ReviewerVerdict)
		}
		if len(brief.PriorAttempts[0].BlockingFindings) != 0 {
			t.Fatalf("expected 0 blocking findings from prose reviews, got %+v", brief.PriorAttempts[0].BlockingFindings)
		}
	})

	t.Run("accepts_opening_metadata_verdict_and_preserves_legacy_linked_issues_and_verdict", func(t *testing.T) {
		snap := Snapshot{
			Repository: "synthetic/planfi-cli",
			PullRequests: []PullRequest{
				{
					Number:       802,
					State:        "closed",
					HeadRef:      "feat/legacy-no-num",
					HeadSHA:      "2222222222222222222222222222222222222222",
					LinkedIssues: []int{805},
					CreatedAt:    base,
					Reviews: []ReviewComment{
						{
							ID:        310,
							Verdict:   "REQUEST_CHANGES",
							Body:      "- `internal/x.go:10` legacy explicit verdict finding",
							CreatedAt: base.Add(time.Minute),
						},
					},
				},
				{
					Number:    803,
					State:     "open",
					HeadRef:   "feat/issue-805-v2",
					HeadSHA:   "3333333333333333333333333333333333333333",
					Body:      "Closes #805",
					CreatedAt: base.Add(time.Hour),
					Reviews: []ReviewComment{
						{
							ID:        311,
							State:     "COMMENTED",
							Body:      "Independent-Reviewer: codex/gpt-5.4\nVerdict: REQUEST_CHANGES\n\n- `internal/x.go:15` anchored opening verdict finding",
							CreatedAt: base.Add(65 * time.Minute),
						},
					},
				},
			},
		}

		brief := BuildFailureBrief(snap, 805, BriefOptions{})
		if brief.AttemptCount != 2 || len(brief.PriorAttempts) != 2 {
			t.Fatalf("expected 2 attempts (legacy LinkedIssues + closing ref), got %+v", brief)
		}
		if brief.PriorAttempts[0].ReviewerVerdict != "REQUEST_CHANGES" || brief.PriorAttempts[1].ReviewerVerdict != "REQUEST_CHANGES" {
			t.Fatalf("expected both attempts to resolve REQUEST_CHANGES, got %+v", brief.PriorAttempts)
		}
		if len(brief.PriorAttempts[1].BlockingFindings) != 1 || brief.PriorAttempts[1].BlockingFindings[0].File != "internal/x.go" {
			t.Fatalf("expected finding parsed from anchored COMMENTED review, got %+v", brief.PriorAttempts[1].BlockingFindings)
		}
	})
}
