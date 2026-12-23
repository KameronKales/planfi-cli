package factorycontrol

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func loadEscalationGoldenPair(t *testing.T, name string) (EscalationGoldenFixtureInput, EscalationGoldenFixtureExpected) {
	t.Helper()
	baseDir := filepath.Join("testdata", "escalation", "v1")
	inPath := filepath.Join(baseDir, name+".input.json")
	expPath := filepath.Join(baseDir, name+".expected.json")

	rawIn, err := os.ReadFile(inPath)
	if err != nil {
		t.Fatalf("read %s: %v", inPath, err)
	}
	rawExp, err := os.ReadFile(expPath)
	if err != nil {
		t.Fatalf("read %s: %v", expPath, err)
	}

	var in EscalationGoldenFixtureInput
	if err := json.Unmarshal(rawIn, &in); err != nil {
		t.Fatalf("unmarshal %s: %v", inPath, err)
	}
	var exp EscalationGoldenFixtureExpected
	if err := json.Unmarshal(rawExp, &exp); err != nil {
		t.Fatalf("unmarshal %s: %v", expPath, err)
	}
	if in.Schema != EscalationGoldenCorpusSchemaV1 {
		t.Fatalf("%s: unexpected input schema %q", inPath, in.Schema)
	}
	if exp.Schema != EscalationGoldenCorpusSchemaV1 {
		t.Fatalf("%s: unexpected expected schema %q", expPath, exp.Schema)
	}
	return in, exp
}

func assertJSONSemanticEqual(t *testing.T, label string, got, want any) {
	t.Helper()
	gotBytes, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("%s: marshal got: %v", label, err)
	}
	wantBytes, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("%s: marshal want: %v", label, err)
	}
	var gotVal, wantVal any
	if err := json.Unmarshal(gotBytes, &gotVal); err != nil {
		t.Fatalf("%s: unmarshal got: %v", label, err)
	}
	if err := json.Unmarshal(wantBytes, &wantVal); err != nil {
		t.Fatalf("%s: unmarshal want: %v", label, err)
	}
	if !reflect.DeepEqual(gotVal, wantVal) {
		prettyGot, _ := json.MarshalIndent(got, "", "  ")
		prettyWant, _ := json.MarshalIndent(want, "", "  ")
		t.Fatalf("%s mismatch:\n--- GOT ---\n%s\n--- WANT ---\n%s", label, string(prettyGot), string(prettyWant))
	}
}

func TestEscalationEvidence(t *testing.T) {
	t.Run("incident", func(t *testing.T) {
		in, exp := loadEscalationGoldenPair(t, "incident")
		policy := DefaultEscalationPolicy()
		if in.Policy != nil {
			policy = *in.Policy
		}

		comp, report, err := CompareLegacyVsCanonicalAttribution(in.Snapshot, policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("CompareLegacyVsCanonicalAttribution: %v", err)
		}

		// Verify legacy [2,2,2,2] vs canonical [1,1,0,0].
		wantLegacy := []int{2, 2, 2, 2}
		if !reflect.DeepEqual(comp.LegacyCounts, wantLegacy) {
			t.Fatalf("legacy_counts = %v, want %v", comp.LegacyCounts, wantLegacy)
		}
		if len(comp.CanonicalCounts) != 4 {
			t.Fatalf("canonical_counts len = %d, want 4", len(comp.CanonicalCounts))
		}
		wantCanonical := []int{1, 1, 0, 0}
		for i, want := range wantCanonical {
			if comp.CanonicalCounts[i] == nil || *comp.CanonicalCounts[i] != want {
				t.Fatalf("canonical_counts[%d] = %v, want %d", i, comp.CanonicalCounts[i], want)
			}
		}
		if comp.FirstDivergence == nil {
			t.Fatal("expected first_divergence to be populated")
		}
		if comp.FirstDivergence.Issue != 1040 || comp.FirstDivergence.PR != 1051 {
			t.Fatalf("first_divergence = %+v, want issue=1040 pr=1051", comp.FirstDivergence)
		}

		assertJSONSemanticEqual(t, "incident.report", report, exp.Report)
		if exp.AttributionComparison != nil {
			assertJSONSemanticEqual(t, "incident.attribution_comparison", comp, *exp.AttributionComparison)
		}

		// Also verify numeric prefix #104 and merged sibling #1042/#1052.
		prefixComp, prefixReport, err := CompareLegacyVsCanonicalAttribution(in.Snapshot, policy, []int{104, 1042})
		if err != nil {
			t.Fatalf("prefix/merged check: %v", err)
		}
		if prefixComp.LegacyCounts[0] != 2 {
			t.Fatalf("expected legacy substring bug to contaminate #104 with 2 bounces, got %d", prefixComp.LegacyCounts[0])
		}
		row104 := prefixReport.Issues[0]
		if row104.Issue != 104 || len(row104.LinkedPRs) != 0 || row104.BounceCount == nil || *row104.BounceCount != 0 || row104.RoutingAction != EscalationActionNone {
			t.Fatalf("numeric prefix #104 contaminated: %+v", row104)
		}
		row1042 := prefixReport.Issues[1]
		if row1042.Issue != 1042 || !reflect.DeepEqual(row1042.LinkedPRs, []int{1052}) || len(row1042.LinkedOpenPRs) != 0 || row1042.ActivePR != nil {
			t.Fatalf("merged sibling #1042 should retain PR #1052 strictly as history: %+v", row1042)
		}
		if len(row1042.PRs) != 1 || row1042.PRs[0].LifecycleStatus != PRLifecycleMerged {
			t.Fatalf("expected PR #1052 lifecycle merged, got %+v", row1042.PRs)
		}
	})

	t.Run("review_trust_golden", func(t *testing.T) {
		in, exp := loadEscalationGoldenPair(t, "review-trust")
		policy := DefaultEscalationPolicy()
		if in.Policy != nil {
			policy = *in.Policy
		}

		report, err := EvaluateEscalationEvidence(in.Snapshot, policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		assertJSONSemanticEqual(t, "review-trust.report", report, exp.Report)

		for _, row := range report.Issues {
			if row.ReviewWaived {
				t.Fatalf("issue #%d unexpectedly set review_waived=true", row.Issue)
			}
			if row.Provenance != nil {
				if err := ValidateEscalationProvenance(*row.Provenance); err != nil {
					t.Fatalf("issue #%d invalid provenance: %v", row.Issue, err)
				}
			}
		}

		// Verify SanitizeActionableFindings redacts credentials and bounds output.
		sanitized := SanitizeActionableFindings([]string{
			"token leaked: ghp_secretToken1234567890 in log",
			"Authorization: Bearer superSecretBearerToken99999",
		}, 5, 120)
		if len(sanitized) != 2 || strings.Contains(strings.Join(sanitized, " "), "ghp_secretToken1234567890") || !strings.Contains(sanitized[0], "[REDACTED]") {
			t.Fatalf("expected secret redaction in SanitizeActionableFindings, got %+v", sanitized)
		}
	})

	t.Run("legacy_incomplete_golden", func(t *testing.T) {
		in, exp := loadEscalationGoldenPair(t, "legacy-incomplete")
		policy := DefaultEscalationPolicy()
		if in.Policy != nil {
			policy = *in.Policy
		}

		report, err := EvaluateEscalationEvidence(in.Snapshot, policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		assertJSONSemanticEqual(t, "legacy-incomplete.report", report, exp.Report)

		// Verify indeterminate rows emit literal JSON null for bounce_count.
		for _, row := range report.Issues {
			if row.EvidenceStatus != EvidenceStatusIndeterminate {
				t.Fatalf("issue #%d evidence_status = %q, want indeterminate", row.Issue, row.EvidenceStatus)
			}
			if row.BounceCount != nil {
				t.Fatalf("issue #%d bounce_count = %d, want nil (JSON null)", row.Issue, *row.BounceCount)
			}
			if row.RoutingAction != EscalationActionHoldIncomplete {
				t.Fatalf("issue #%d routing_action = %q, want hold_incomplete", row.Issue, row.RoutingAction)
			}
		}
	})

	t.Run("ownership_rules_and_conflicts", func(t *testing.T) {
		repo := "synthetic/planfi-cli"
		headSHA := "1111111111111111111111111111111111111111"

		// 1. Same-repo explicit owner/repo#N closing ref succeeds; cross-repo closing ref ignored.
		sameRepoPR := PullRequest{
			Number: 401, State: "open", Draft: boolPtr(false),
			Author: "bot", AuthorAssociation: "COLLABORATOR",
			HeadRepoFullName: repo, BaseRepoFullName: repo,
			HeadRef: "feat/no-num", HeadSHA: headSHA,
			Body: "Resolves synthetic/planfi-cli#410\nCloses other/repo#411\n> Closes #412\n```\nCloses #413\n```",
		}
		res := ResolvePROwnership(sameRepoPR, repo)
		if res.Conflicting || !reflect.DeepEqual(res.Issues, []int{410}) || res.Source != PROwnershipSourceClosingRef {
			t.Fatalf("same-repo closing ref resolution = %+v, want [410] via closing_ref", res)
		}

		// 2. Delimiter-bounded branch fallback when closing refs absent; non-delimiter numeric prefix ignored.
		branchPR := PullRequest{
			Number: 402, State: "open", Draft: boolPtr(false),
			Author: "bot", AuthorAssociation: "COLLABORATOR",
			HeadRepoFullName: repo, BaseRepoFullName: repo,
			HeadRef: "feat/c10-fix-410", HeadSHA: headSHA,
			Body: "Mentions sibling #41 and #411 in prose.",
		}
		resBranch := ResolvePROwnership(branchPR, repo)
		if resBranch.Conflicting || !reflect.DeepEqual(resBranch.Issues, []int{410}) || resBranch.Source != PROwnershipSourceBranch {
			t.Fatalf("branch ownership resolution = %+v, want [410] via branch", resBranch)
		}

		// 3. Branch with attempt qualifier (`feat/410-try-1`) resolves cleanly to 410 (not conflict with 1).
		tryBranchPR := PullRequest{
			Number: 403, State: "open", Draft: boolPtr(false),
			Author: "bot", AuthorAssociation: "COLLABORATOR",
			HeadRepoFullName: repo, BaseRepoFullName: repo,
			HeadRef: "feat/410-try-1", HeadSHA: headSHA,
			Body: "Closes #410",
		}
		resTry := ResolvePROwnership(tryBranchPR, repo)
		if resTry.Conflicting || !reflect.DeepEqual(resTry.Issues, []int{410}) {
			t.Fatalf("feat/410-try-1 resolution = %+v, want clean [410]", resTry)
		}

		// 4. Conflicting closing ref vs branch holds BOTH implicated issues for clarification.
		conflictSnap := Snapshot{
			Repository: repo,
			Issues: []Issue{
				{Number: 420, Title: "Issue A", State: "open", Labels: []string{"stage:review"}},
				{Number: 421, Title: "Issue B", State: "open", Labels: []string{"stage:review"}},
			},
			PullRequests: []PullRequest{
				{
					Number: 450, State: "open", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-421-wrong-branch", HeadSHA: headSHA,
					Body: "Closes #420",
				},
			},
		}
		rep, err := EvaluateEscalationEvidence(conflictSnap, DefaultEscalationPolicy(), nil)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence conflict: %v", err)
		}
		for _, row := range rep.Issues {
			if row.EvidenceStatus != EvidenceStatusIndeterminate || row.RoutingAction != EscalationActionHoldIncomplete || row.ReasonCode != "conflicting_pr_ownership" {
				t.Fatalf("issue #%d expected conflicting_pr_ownership hold, got %+v", row.Issue, row)
			}
			if row.BounceCount != nil || row.ActivePR != nil {
				t.Fatalf("issue #%d expected nil bounce_count/active_pr on conflict, got %+v", row.Issue, row)
			}
		}

		// 5. Multiple closing refs on one PR also conflicts.
		multiClose := PullRequest{
			Number: 451, State: "open", Draft: boolPtr(false),
			Author: "bot", AuthorAssociation: "COLLABORATOR",
			HeadRepoFullName: repo, BaseRepoFullName: repo,
			HeadRef: "feat/multi", HeadSHA: headSHA,
			Body: "Closes #420\nFixes #421",
		}
		resMulti := ResolvePROwnership(multiClose, repo)
		if !resMulti.Conflicting || !reflect.DeepEqual(resMulti.ConflictIssues, []int{420, 421}) {
			t.Fatalf("multiple closing refs resolution = %+v, want conflict [420, 421]", resMulti)
		}
	})

	t.Run("pr_lifecycles_replacement_reopened_and_two_active", func(t *testing.T) {
		repo := "synthetic/planfi-cli"
		sha1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		sha2 := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		sha3 := "cccccccccccccccccccccccccccccccccccccccc"
		t0 := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)

		// Replacement PR starts fresh while closed PR stays superseded history.
		pr301 := 301
		snap := Snapshot{
			Repository: repo,
			ControllerExport: &ControllerObservationExport{
				Schema:                 ControllerObservationExportSchemaV1,
				Repository:             repo,
				Complete:               boolPtr(true),
				ReceiptHistoryComplete: boolPtr(true),
				Epochs: []ControllerEpochObservation{
					{Repository: repo, Issue: 502, PR: &pr301, Epoch: 2, Reopened: true, CorrectiveRetriesUsed: 1},
				},
			},
			Issues: []Issue{
				{Number: 501, Title: "Replacement PR", State: "open", Labels: []string{"stage:review"}},
				{Number: 502, Title: "Reopened PR", State: "open", Labels: []string{"stage:review"}},
				{Number: 503, Title: "Two active PRs", State: "open", Labels: []string{"stage:review"}},
			},
			PullRequests: []PullRequest{
				// Issue 501: closed superseded PR #299 (with rejections) + fresh replacement PR #300.
				{
					Number: 299, State: "closed", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-501-old", HeadSHA: sha1, Body: "Closes #501",
					Reviews: []ReviewComment{
						{ID: 8001, Author: "rev", AuthorAssociation: "OWNER", State: "CHANGES_REQUESTED", CommitID: sha1, CreatedAt: t0},
					},
				},
				{
					Number: 300, State: "open", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-501-new", HeadSHA: sha2, Body: "Closes #501",
				},
				// Issue 502: reopened PR #301 retains epoch 2 and its blocking review.
				{
					Number: 301, State: "open", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-502", HeadSHA: sha1, Body: "Closes #502",
					Reviews: []ReviewComment{
						{ID: 8002, Author: "rev", AuthorAssociation: "OWNER", State: "CHANGES_REQUESTED", CommitID: sha1, Body: "- `a.go:1` fix", CreatedAt: t0},
					},
				},
				// Issue 503: two simultaneously open PRs #303 and #304.
				{
					Number: 303, State: "open", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-503-a", HeadSHA: sha2, Body: "Closes #503",
					Reviews: []ReviewComment{
						{ID: 8003, Author: "rev", AuthorAssociation: "OWNER", State: "CHANGES_REQUESTED", CommitID: sha2, CreatedAt: t0},
					},
				},
				{
					Number: 304, State: "open", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-503-b", HeadSHA: sha3, Body: "Closes #503",
				},
			},
		}

		rep, err := EvaluateEscalationEvidence(snap, DefaultEscalationPolicy(), nil)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		if len(rep.Issues) != 3 {
			t.Fatalf("expected 3 issue rows, got %d", len(rep.Issues))
		}

		// Issue 501: replacement PR starts fresh at 0 bounces, PR #299 superseded.
		r501 := rep.Issues[0]
		if r501.ActivePR == nil || *r501.ActivePR != 300 || r501.BounceCount == nil || *r501.BounceCount != 0 {
			t.Fatalf("replacement PR #300 should start fresh at 0 bounces: %+v", r501)
		}
		if !reflect.DeepEqual(r501.SupersededPRs, []int{299}) {
			t.Fatalf("expected superseded PR #299, got %v", r501.SupersededPRs)
		}
		if r501.RoutingAction != EscalationActionAwaitReview {
			t.Fatalf("expected await_review on fresh PR #300, got %q", r501.RoutingAction)
		}

		// Issue 502: reopened PR #301 retains epoch 2 and bounce count 1.
		r502 := rep.Issues[1]
		if r502.ActivePR == nil || *r502.ActivePR != 301 || r502.Epoch == nil || *r502.Epoch != 2 {
			t.Fatalf("reopened PR #301 should retain epoch 2: %+v", r502)
		}
		if r502.BounceCount == nil || *r502.BounceCount != 1 || r502.PRs[0].LifecycleStatus != PRLifecycleReopened {
			t.Fatalf("reopened PR #301 lifecycle/bounce mismatch: %+v", r502)
		}

		// Issue 503: two active PRs tracked as separate rows requiring explicit target.
		r503 := rep.Issues[2]
		if r503.ActivePR != nil || !r503.RequiresExplicitTarget || r503.RoutingAction != EscalationActionHoldIncomplete || r503.ReasonCode != "ambiguous_active_pr_target" {
			t.Fatalf("two active PRs must require explicit target before dispatch: %+v", r503)
		}
		if !reflect.DeepEqual(r503.LinkedOpenPRs, []int{303, 304}) || len(r503.PRs) != 2 {
			t.Fatalf("expected separate rows for PRs 303 and 304: %+v", r503)
		}
		if r503.PRs[0].BounceCount == nil || *r503.PRs[0].BounceCount != 1 || r503.PRs[1].BounceCount == nil || *r503.PRs[1].BounceCount != 0 {
			t.Fatalf("expected isolated per-PR bounce counts [1, 0], got [%v, %v]", r503.PRs[0].BounceCount, r503.PRs[1].BounceCount)
		}
	})

	t.Run("stale_head_never_triggers_retry_on_pending_or_approved_new_head", func(t *testing.T) {
		repo := "synthetic/planfi-cli"
		oldSHA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		newSHA := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		t0 := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)

		snap := Snapshot{
			Repository: repo,
			Issues: []Issue{
				{Number: 601, Title: "Pending new head after prior rejection", State: "open"},
				{Number: 602, Title: "Approved new head after prior rejection", State: "open"},
				{Number: 603, Title: "Second distinct rejected head", State: "open"},
			},
			PullRequests: []PullRequest{
				{
					Number: 611, State: "open", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-601", HeadSHA: newSHA, Body: "Closes #601",
					Reviews: []ReviewComment{
						{ID: 8101, Author: "rev", AuthorAssociation: "OWNER", State: "CHANGES_REQUESTED", CommitID: oldSHA, CreatedAt: t0},
					},
				},
				{
					Number: 612, State: "open", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-602", HeadSHA: newSHA, Body: "Closes #602",
					Reviews: []ReviewComment{
						{ID: 8102, Author: "rev", AuthorAssociation: "OWNER", State: "CHANGES_REQUESTED", CommitID: oldSHA, CreatedAt: t0},
						{ID: 8103, Author: "rev", AuthorAssociation: "OWNER", State: "APPROVED", CommitID: newSHA, CreatedAt: t0.Add(10 * time.Minute)},
					},
				},
				{
					Number: 613, State: "open", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-603", HeadSHA: newSHA, Body: "Closes #603",
					Reviews: []ReviewComment{
						{ID: 8104, Author: "rev", AuthorAssociation: "OWNER", State: "CHANGES_REQUESTED", CommitID: oldSHA, CreatedAt: t0},
						{ID: 8105, Author: "rev", AuthorAssociation: "OWNER", State: "CHANGES_REQUESTED", CommitID: newSHA, Body: "- `x.go:2` still broken", CreatedAt: t0.Add(10 * time.Minute)},
					},
				},
			},
		}

		rep, err := EvaluateEscalationEvidence(snap, DefaultEscalationPolicy(), nil)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}

		if rep.Issues[0].CurrentHeadStatus != HeadStatusPendingReview || rep.Issues[0].RoutingAction != EscalationActionAwaitReview || rep.Issues[0].Provenance != nil {
			t.Fatalf("pending new head must await_review without triggering retry: %+v", rep.Issues[0])
		}
		if rep.Issues[1].CurrentHeadStatus != HeadStatusApproved || rep.Issues[1].RoutingAction != EscalationActionNone || rep.Issues[1].Provenance != nil {
			t.Fatalf("approved new head must return none without triggering retry: %+v", rep.Issues[1])
		}
		if rep.Issues[2].BounceCount == nil || *rep.Issues[2].BounceCount != 2 || rep.Issues[2].RoutingAction != EscalationActionCorrectiveRetry {
			t.Fatalf("two distinct rejected heads must count 2 bounces: %+v", rep.Issues[2])
		}
		if rep.Issues[2].Provenance == nil || !reflect.DeepEqual(rep.Issues[2].Provenance.ReviewIDs, []int64{8104, 8105}) {
			t.Fatalf("expected both review IDs [8104, 8105] in provenance, got %+v", rep.Issues[2].Provenance)
		}
	})

	t.Run("opening_metadata_block_parser", func(t *testing.T) {
		sha := "c96390745e24f6b73017496007855cdfa0f287b2"
		cases := []struct {
			name        string
			body        string
			wantVerdict string
			wantCount   int
			wantHead    string
		}{
			{
				name:        "plain_opening_block",
				body:        "Independent-Reviewer: codex/gpt-5.4\nReviewed commit: " + sha + "\nVerdict: REQUEST_CHANGES\n\nBody prose.",
				wantVerdict: "REQUEST_CHANGES",
				wantCount:   1,
				wantHead:    sha,
			},
			{
				name:        "bulleted_bold_opening_block",
				body:        "- **Independent-Reviewer:** `claude/opus-4`\n- **Head:** `" + sha + "`\n- **Verdict:** `APPROVE`\n\nAll checks passed.",
				wantVerdict: "APPROVE",
				wantCount:   1,
				wantHead:    sha,
			},
			{
				name:        "stops_at_blank_line",
				body:        "Independent-Reviewer: codex\n\nVerdict: REQUEST_CHANGES",
				wantVerdict: "",
				wantCount:   0,
			},
			{
				name:        "stops_at_prose",
				body:        "Looks good, addressed prior REQUEST_CHANGES.\nVerdict: REQUEST_CHANGES",
				wantVerdict: "",
				wantCount:   0,
			},
			{
				name:        "stops_at_blockquote",
				body:        "> Verdict: REQUEST_CHANGES\nVerdict: REQUEST_CHANGES",
				wantVerdict: "",
				wantCount:   0,
			},
			{
				name:        "stops_at_code_fence",
				body:        "```\nVerdict: REQUEST_CHANGES\n```",
				wantVerdict: "",
				wantCount:   0,
			},
			{
				name:        "trailing_prose_on_verdict_line_rejected",
				body:        "Verdict: REQUEST_CHANGES is not standalone here",
				wantVerdict: "",
				wantCount:   0,
			},
			{
				name:        "multiple_verdicts_counted",
				body:        "Verdict: APPROVE\nVerdict: REQUEST_CHANGES",
				wantVerdict: "REQUEST_CHANGES",
				wantCount:   2,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := ParseOpeningReviewMetadata(tc.body)
				if got.Verdict != tc.wantVerdict || got.VerdictCount != tc.wantCount || got.HeadSHA != tc.wantHead {
					t.Fatalf("ParseOpeningReviewMetadata = %+v, want verdict=%q count=%d head=%q", got, tc.wantVerdict, tc.wantCount, tc.wantHead)
				}
			})
		}
	})

	t.Run("policy_and_record_validation", func(t *testing.T) {
		def := DefaultEscalationPolicy()
		if def.PolicyVersion != "adaptive-v3" || def.MaxCorrectiveRetries != 2 || def.MaxAdjudicationCycles != 1 || def.MaxPRLifecyclesPerEpoch != 3 {
			t.Fatalf("unexpected DefaultEscalationPolicy: %+v", def)
		}
		if err := ValidateEscalationPolicy(def); err != nil {
			t.Fatalf("ValidateEscalationPolicy(default): %v", err)
		}
		for _, bad := range []EscalationPolicy{
			{PolicyVersion: "", MaxCorrectiveRetries: 2, MaxAdjudicationCycles: 1, MaxPRLifecyclesPerEpoch: 3},
			{PolicyVersion: "adaptive-v3", MaxCorrectiveRetries: 0, MaxAdjudicationCycles: 1, MaxPRLifecyclesPerEpoch: 3},
			{PolicyVersion: "adaptive-v3", MaxCorrectiveRetries: 2, MaxAdjudicationCycles: 0, MaxPRLifecyclesPerEpoch: 3},
			{PolicyVersion: "adaptive-v3", MaxCorrectiveRetries: 2, MaxAdjudicationCycles: 1, MaxPRLifecyclesPerEpoch: -1},
		} {
			if err := ValidateEscalationPolicy(bad); !errors.Is(err, ErrInvalidEscalationPolicy) {
				t.Fatalf("expected ErrInvalidEscalationPolicy for %+v, got %v", bad, err)
			}
		}

		// Provenance rejects review_waived=true.
		waived := EscalationProvenance{
			Schema:             FactoryEscalationSchemaV1,
			Repository:         "synthetic/planfi-cli",
			Issue:              1040,
			PR:                 intPtr(1050),
			HeadSHA:            "c96390745e24f6b73017496007855cdfa0f287b2",
			Epoch:              intPtr(0),
			PolicyVersion:      "adaptive-v3",
			FailureClass:       FailureClassImplementationDefect,
			RoutingAction:      EscalationActionCorrectiveRetry,
			ReasonCode:         "bounded_corrective_retry",
			ReviewIDs:          []int64{1},
			CIAttempts:         []CIAttemptEvidence{},
			ActionableFindings: []string{"fix"},
			ReviewWaived:       true,
		}
		if err := ValidateEscalationProvenance(waived); !errors.Is(err, ErrInvalidEscalationRecord) {
			t.Fatalf("expected ErrInvalidEscalationRecord for review_waived=true, got %v", err)
		}

		// Valid factory-adjudication/v1 record passes; invalid verdict fails.
		adj := EscalationAdjudicationRecord{
			Schema:         FactoryAdjudicationSchemaV1,
			Repository:     "synthetic/planfi-cli",
			Issue:          1040,
			PR:             1050,
			HeadSHA:        "c96390745e24f6b73017496007855cdfa0f287b2",
			Epoch:          0,
			PolicyVersion:  "adaptive-v3",
			AssignmentID:   "adj-1",
			EvidenceDigest: "dc7692d420108a699190084abde3e2a03f4086c9e3eb1034aca720b48d81e040",
			Verdict:        "REMEDIATE",
			Rationale:      "Targeted implementation fix",
		}
		if err := ValidateEscalationAdjudicationRecord(adj); err != nil {
			t.Fatalf("ValidateEscalationAdjudicationRecord(valid): %v", err)
		}
		adj.Verdict = "WAIVE_REVIEW"
		if err := ValidateEscalationAdjudicationRecord(adj); !errors.Is(err, ErrInvalidEscalationRecord) {
			t.Fatalf("expected ErrInvalidEscalationRecord for invalid adjudication verdict, got %v", err)
		}
	})

	t.Run("adr_0001_digest_and_registry", func(t *testing.T) {
		const approvedADR0001Digest = "f39cbbf86a73d39d4e2dc5e823a3b3c1a85fc813203976f36691efc734a3ddff"
		adrPath := filepath.Join("..", "..", "docs", "adr", "0001-bind-factory-retries-to-evidence.md")
		raw, err := os.ReadFile(adrPath)
		if err != nil {
			t.Fatalf("read ADR-0001: %v", err)
		}
		gotDigest, missing := ComputeADRDigest([]string{"ADR-0001"}, map[string]string{"ADR-0001": string(raw)})
		if len(missing) != 0 {
			t.Fatalf("missing ADR-0001: %v", missing)
		}
		if gotDigest != approvedADR0001Digest {
			t.Fatalf("ADR-0001 digest = %s, want approved %s (ADR-0001 must remain byte-identical)", gotDigest, approvedADR0001Digest)
		}

		readmePath := filepath.Join("..", "..", "docs", "adr", "README.md")
		readmeRaw, err := os.ReadFile(readmePath)
		if err != nil {
			t.Fatalf("read docs/adr/README.md: %v", err)
		}
		if !strings.Contains(string(readmeRaw), "0001-bind-factory-retries-to-evidence.md") || !strings.Contains(string(readmeRaw), "`ADR-0001`") {
			t.Fatalf("docs/adr/README.md missing ADR-0001 registry index entry")
		}
	})
}
