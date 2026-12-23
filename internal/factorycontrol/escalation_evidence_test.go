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
		for _, row := range report.Issues {
			if row.Provenance != nil {
				if err := ValidateEscalationProvenance(*row.Provenance); err != nil {
					t.Fatalf("incident issue #%d invalid provenance: %v", row.Issue, err)
				}
				rawProv, err := json.Marshal(row.Provenance)
				if err != nil {
					t.Fatalf("marshal incident provenance: %v", err)
				}
				var roundTrip EscalationProvenance
				if err := json.Unmarshal(rawProv, &roundTrip); err != nil {
					t.Fatalf("round-trip incident provenance: %v", err)
				}
			}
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
		completeObs := func() *TargetObservationCompleteness {
			return &TargetObservationCompleteness{
				Complete:    boolPtr(true),
				Reviews:     &CollectionObservationCompleteness{Complete: boolPtr(true), Truncated: boolPtr(false), PageCount: 1},
				ClosingRefs: &CollectionObservationCompleteness{Complete: boolPtr(true), Truncated: boolPtr(false), PageCount: 1},
			}
		}
		pr301 := 301
		snap := Snapshot{
			Repository: repo,
			ObservationCompleteness: &SnapshotObservationCompleteness{
				Issues:       &CollectionObservationCompleteness{Complete: boolPtr(true), Truncated: boolPtr(false), PageCount: 1},
				PullRequests: &CollectionObservationCompleteness{Complete: boolPtr(true), Truncated: boolPtr(false), PageCount: 1},
			},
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
					ClosingRefs: []ClosingIssueRef{{Repository: repo, Issue: 501}},
					Observation: completeObs(),
					Reviews: []ReviewComment{
						{ID: 8001, Author: "rev", AuthorAssociation: "OWNER", State: "CHANGES_REQUESTED", CommitID: sha1, CreatedAt: t0},
					},
				},
				{
					Number: 300, State: "open", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-501-new", HeadSHA: sha2, Body: "Closes #501",
					ClosingRefs: []ClosingIssueRef{{Repository: repo, Issue: 501}},
					Observation: completeObs(),
				},
				// Issue 502: reopened PR #301 retains epoch 2 and its blocking review.
				{
					Number: 301, State: "open", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-502", HeadSHA: sha1, Body: "Closes #502",
					ClosingRefs: []ClosingIssueRef{{Repository: repo, Issue: 502}},
					Observation: completeObs(),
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
					ClosingRefs: []ClosingIssueRef{{Repository: repo, Issue: 503}},
					Observation: completeObs(),
					Reviews: []ReviewComment{
						{ID: 8003, Author: "rev", AuthorAssociation: "OWNER", State: "CHANGES_REQUESTED", CommitID: sha2, CreatedAt: t0},
					},
				},
				{
					Number: 304, State: "open", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-503-b", HeadSHA: sha3, Body: "Closes #503",
					ClosingRefs: []ClosingIssueRef{{Repository: repo, Issue: 503}},
					Observation: completeObs(),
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

		completeObs := func() *TargetObservationCompleteness {
			return &TargetObservationCompleteness{
				Complete:    boolPtr(true),
				Reviews:     &CollectionObservationCompleteness{Complete: boolPtr(true), Truncated: boolPtr(false), PageCount: 1},
				ClosingRefs: &CollectionObservationCompleteness{Complete: boolPtr(true), Truncated: boolPtr(false), PageCount: 1},
			}
		}
		snap := Snapshot{
			Repository: repo,
			ObservationCompleteness: &SnapshotObservationCompleteness{
				Issues:       &CollectionObservationCompleteness{Complete: boolPtr(true), Truncated: boolPtr(false), PageCount: 1},
				PullRequests: &CollectionObservationCompleteness{Complete: boolPtr(true), Truncated: boolPtr(false), PageCount: 1},
			},
			ControllerExport: &ControllerObservationExport{
				Schema:                 ControllerObservationExportSchemaV1,
				Repository:             repo,
				Complete:               boolPtr(true),
				ReceiptHistoryComplete: boolPtr(true),
			},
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
					ClosingRefs: []ClosingIssueRef{{Repository: repo, Issue: 601}},
					Observation: completeObs(),
					Reviews: []ReviewComment{
						{ID: 8101, Author: "rev", AuthorAssociation: "OWNER", State: "CHANGES_REQUESTED", CommitID: oldSHA, CreatedAt: t0},
					},
				},
				{
					Number: 612, State: "open", Draft: boolPtr(false),
					Author: "bot", AuthorAssociation: "COLLABORATOR",
					HeadRepoFullName: repo, BaseRepoFullName: repo,
					HeadRef: "feat/issue-602", HeadSHA: newSHA, Body: "Closes #602",
					ClosingRefs: []ClosingIssueRef{{Repository: repo, Issue: 602}},
					Observation: completeObs(),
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
					ClosingRefs: []ClosingIssueRef{{Repository: repo, Issue: 603}},
					Observation: completeObs(),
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

		// Provenance rejects review_waived=true, missing action_key, nil arrays, and missing epoch.
		baseProv := EscalationProvenance{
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
			ActionKey:          "synthetic/planfi-cli:issue=1040:pr=1050:epoch=0:attempt=1:head=c96390745e24f6b73017496007855cdfa0f287b2:action=corrective_retry",
			ReviewIDs:          []int64{1},
			CIAttempts:         []CIAttemptEvidence{},
			ActionableFindings: []string{"fix"},
			ReviewWaived:       false,
		}
		if err := ValidateEscalationProvenance(baseProv); err != nil {
			t.Fatalf("ValidateEscalationProvenance(valid): %v", err)
		}
		waived := baseProv
		waived.ReviewWaived = true
		if err := ValidateEscalationProvenance(waived); !errors.Is(err, ErrInvalidEscalationRecord) {
			t.Fatalf("expected ErrInvalidEscalationRecord for review_waived=true, got %v", err)
		}
		noKey := baseProv
		noKey.ActionKey = ""
		if err := ValidateEscalationProvenance(noKey); !errors.Is(err, ErrInvalidEscalationRecord) {
			t.Fatalf("expected ErrInvalidEscalationRecord for empty action_key, got %v", err)
		}
		noEpoch := baseProv
		noEpoch.Epoch = nil
		if err := ValidateEscalationProvenance(noEpoch); !errors.Is(err, ErrInvalidEscalationRecord) {
			t.Fatalf("expected ErrInvalidEscalationRecord for nil epoch, got %v", err)
		}
		nilReviews := baseProv
		nilReviews.ReviewIDs = nil
		if err := ValidateEscalationProvenance(nilReviews); !errors.Is(err, ErrInvalidEscalationRecord) {
			t.Fatalf("expected ErrInvalidEscalationRecord for nil review_ids, got %v", err)
		}
		nilCI := baseProv
		nilCI.CIAttempts = nil
		if err := ValidateEscalationProvenance(nilCI); !errors.Is(err, ErrInvalidEscalationRecord) {
			t.Fatalf("expected ErrInvalidEscalationRecord for nil ci_attempts, got %v", err)
		}
		nilFindings := baseProv
		nilFindings.ActionableFindings = nil
		if err := ValidateEscalationProvenance(nilFindings); !errors.Is(err, ErrInvalidEscalationRecord) {
			t.Fatalf("expected ErrInvalidEscalationRecord for nil actionable_findings, got %v", err)
		}

		// Wire boundary: explicit zero/empty arrays pass; omitted or null required fields fail.
		validProvJSON := `{
			"schema": "factory-escalation/v1",
			"repository": "synthetic/planfi-cli",
			"issue": 1040,
			"pr": 1050,
			"head_sha": "c96390745e24f6b73017496007855cdfa0f287b2",
			"epoch": 0,
			"policy_version": "adaptive-v3",
			"failure_class": "ci_or_test_defect",
			"routing_action": "corrective_retry",
			"reason_code": "bounded_corrective_retry",
			"action_key": "synthetic/planfi-cli:issue=1040:pr=1050:epoch=0:attempt=1:head=c96390745e24f6b73017496007855cdfa0f287b2:action=corrective_retry",
			"review_ids": [],
			"ci_attempts": [{"workflow_run_id": 500, "run_attempt": 1}],
			"actionable_findings": [],
			"review_waived": false
		}`
		var decodedProv EscalationProvenance
		if err := json.Unmarshal([]byte(validProvJSON), &decodedProv); err != nil {
			t.Fatalf("unmarshal valid provenance JSON: %v", err)
		}
		if decodedProv.Epoch == nil || *decodedProv.Epoch != 0 {
			t.Fatalf("expected explicit epoch 0 preserved, got %v", decodedProv.Epoch)
		}
		if err := ValidateEscalationProvenance(decodedProv); err != nil {
			t.Fatalf("ValidateEscalationProvenance(decoded valid): %v", err)
		}

		badProvPayloads := map[string]string{
			"omitted_action_key":  strings.Replace(validProvJSON, `"action_key": "synthetic/planfi-cli:issue=1040:pr=1050:epoch=0:attempt=1:head=c96390745e24f6b73017496007855cdfa0f287b2:action=corrective_retry",`, "", 1),
			"null_review_ids":     strings.Replace(validProvJSON, `"review_ids": []`, `"review_ids": null`, 1),
			"null_ci_attempts":    strings.Replace(validProvJSON, `"ci_attempts": [{"workflow_run_id": 500, "run_attempt": 1}]`, `"ci_attempts": null`, 1),
			"null_findings":       strings.Replace(validProvJSON, `"actionable_findings": []`, `"actionable_findings": null`, 1),
			"omitted_epoch":       strings.Replace(validProvJSON, `"epoch": 0,`, "", 1),
			"null_epoch":          strings.Replace(validProvJSON, `"epoch": 0,`, `"epoch": null,`, 1),
			"omitted_review_waiv": strings.Replace(validProvJSON, `,`+"\n\t\t\t"+`"review_waived": false`, "", 1),
			"omitted_pr":          strings.Replace(validProvJSON, `"pr": 1050,`, "", 1),
		}
		for name, raw := range badProvPayloads {
			var p EscalationProvenance
			err := json.Unmarshal([]byte(raw), &p)
			if err == nil {
				err = ValidateEscalationProvenance(p)
			}
			if !errors.Is(err, ErrInvalidEscalationRecord) {
				t.Fatalf("provenance payload %s expected ErrInvalidEscalationRecord, got %v", name, err)
			}
		}

		// Valid factory-adjudication/v1 record with explicit epoch 0 passes;
		// omitted or null epoch and invalid verdict fail.
		adj := EscalationAdjudicationRecord{
			Schema:         FactoryAdjudicationSchemaV1,
			Repository:     "synthetic/planfi-cli",
			Issue:          1040,
			PR:             1050,
			HeadSHA:        "c96390745e24f6b73017496007855cdfa0f287b2",
			Epoch:          intPtr(0),
			PolicyVersion:  "adaptive-v3",
			AssignmentID:   "adj-1",
			EvidenceDigest: "dc7692d420108a699190084abde3e2a03f4086c9e3eb1034aca720b48d81e040",
			Verdict:        "REMEDIATE",
			Rationale:      "Targeted implementation fix",
		}
		if err := ValidateEscalationAdjudicationRecord(adj); err != nil {
			t.Fatalf("ValidateEscalationAdjudicationRecord(valid): %v", err)
		}
		adjNilEpoch := adj
		adjNilEpoch.Epoch = nil
		if err := ValidateEscalationAdjudicationRecord(adjNilEpoch); !errors.Is(err, ErrInvalidEscalationRecord) {
			t.Fatalf("expected ErrInvalidEscalationRecord for nil adjudication epoch, got %v", err)
		}
		adj.Verdict = "WAIVE_REVIEW"
		if err := ValidateEscalationAdjudicationRecord(adj); !errors.Is(err, ErrInvalidEscalationRecord) {
			t.Fatalf("expected ErrInvalidEscalationRecord for invalid adjudication verdict, got %v", err)
		}

		validAdjJSON := `{
			"schema": "factory-adjudication/v1",
			"repository": "synthetic/planfi-cli",
			"issue": 1040,
			"pr": 1050,
			"head_sha": "c96390745e24f6b73017496007855cdfa0f287b2",
			"epoch": 0,
			"policy_version": "adaptive-v3",
			"assignment_id": "adj-1",
			"evidence_digest": "dc7692d420108a699190084abde3e2a03f4086c9e3eb1034aca720b48d81e040",
			"verdict": "REMEDIATE",
			"rationale": "Targeted implementation fix"
		}`
		var decodedAdj EscalationAdjudicationRecord
		if err := json.Unmarshal([]byte(validAdjJSON), &decodedAdj); err != nil {
			t.Fatalf("unmarshal valid adjudication JSON: %v", err)
		}
		if decodedAdj.Epoch == nil || *decodedAdj.Epoch != 0 {
			t.Fatalf("expected explicit adjudication epoch 0 preserved, got %v", decodedAdj.Epoch)
		}
		if err := ValidateEscalationAdjudicationRecord(decodedAdj); err != nil {
			t.Fatalf("ValidateEscalationAdjudicationRecord(decoded valid): %v", err)
		}
		for name, raw := range map[string]string{
			"omitted_epoch":     strings.Replace(validAdjJSON, `"epoch": 0,`, "", 1),
			"null_epoch":        strings.Replace(validAdjJSON, `"epoch": 0,`, `"epoch": null,`, 1),
			"omitted_rationale": strings.Replace(validAdjJSON, `,`+"\n\t\t\t"+`"rationale": "Targeted implementation fix"`, "", 1),
		} {
			var rec EscalationAdjudicationRecord
			err := json.Unmarshal([]byte(raw), &rec)
			if err == nil {
				err = ValidateEscalationAdjudicationRecord(rec)
			}
			if !errors.Is(err, ErrInvalidEscalationRecord) {
				t.Fatalf("adjudication payload %s expected ErrInvalidEscalationRecord, got %v", name, err)
			}
		}
	})

	t.Run("missing_history_and_absent_pr_state_fail_closed", func(t *testing.T) {
		cloneIncident := func(t *testing.T) (Snapshot, EscalationPolicy, []int) {
			t.Helper()
			in, _ := loadEscalationGoldenPair(t, "incident")
			pol := DefaultEscalationPolicy()
			if in.Policy != nil {
				pol = *in.Policy
			}
			return in.Snapshot, pol, in.TargetIssues
		}

		// 1. Omitting PR list and completeness metadata must NOT return complete/none/0.
		snap, pol, targets := cloneIncident(t)
		snap.PullRequests = nil
		snap.ObservationCompleteness = nil
		rep, err := EvaluateEscalationEvidence(snap, pol, targets)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		r1040 := rep.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusIndeterminate || r1040.RoutingAction != EscalationActionHoldIncomplete || r1040.BounceCount != nil {
			t.Fatalf("omitted PR history became verified zero: %+v", r1040)
		}

		// 2. Observed empty PR history preserves verified zero.
		snap, pol, targets = cloneIncident(t)
		snap.PullRequests = []PullRequest{}
		rep, err = EvaluateEscalationEvidence(snap, pol, targets)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		r1040 = rep.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusComplete || r1040.RoutingAction != EscalationActionNone || r1040.BounceCount == nil || *r1040.BounceCount != 0 {
			t.Fatalf("observed empty PR history should preserve zero: %+v", r1040)
		}

		// 3. Omitting PR #1050's reviews and observation must NOT return complete/await_review/0.
		snap, pol, targets = cloneIncident(t)
		snap.PullRequests[0].Reviews = nil
		snap.PullRequests[0].Observation = nil
		rep, err = EvaluateEscalationEvidence(snap, pol, targets)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		r1040 = rep.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusIndeterminate || r1040.RoutingAction != EscalationActionHoldIncomplete || r1040.BounceCount != nil {
			t.Fatalf("omitted PR reviews/observation became verified zero: %+v", r1040)
		}

		// 4. Observed empty review history on PR #1050 preserves await_review/0.
		snap, pol, targets = cloneIncident(t)
		snap.PullRequests[0].Reviews = []ReviewComment{}
		rep, err = EvaluateEscalationEvidence(snap, pol, targets)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		r1040 = rep.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusComplete || r1040.RoutingAction != EscalationActionAwaitReview || r1040.BounceCount == nil || *r1040.BounceCount != 0 {
			t.Fatalf("observed empty review history should preserve await_review/0: %+v", r1040)
		}

		// 5. Absent PR state must NOT be treated as a closed PR.
		snap, pol, targets = cloneIncident(t)
		snap.PullRequests[0].State = ""
		rep, err = EvaluateEscalationEvidence(snap, pol, targets)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		r1040 = rep.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusIndeterminate || r1040.RoutingAction != EscalationActionHoldIncomplete || r1040.BounceCount != nil {
			t.Fatalf("absent PR state became closed/zero: %+v", r1040)
		}
		if len(r1040.PRs) != 1 || r1040.PRs[0].LifecycleStatus != PRLifecycleUnknown {
			t.Fatalf("expected unknown PR lifecycle for absent state, got %+v", r1040.PRs)
		}
	})

	t.Run("controller_export_required_for_epoch_and_repo_matched", func(t *testing.T) {
		in, _ := loadEscalationGoldenPair(t, "incident")
		pol := *in.Policy

		// 1. Deleting only controller export must hold_incomplete with null epoch and retain verified lower bound.
		snapNoExport := in.Snapshot
		snapNoExport.ControllerExport = nil
		rep, err := EvaluateEscalationEvidence(snapNoExport, pol, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		r1040 := rep.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusIndeterminate || r1040.RoutingAction != EscalationActionHoldIncomplete || r1040.Epoch != nil || r1040.BounceCount != nil || r1040.Provenance != nil {
			t.Fatalf("missing controller export must hold_incomplete with null epoch/bounce and no provenance: %+v", r1040)
		}
		if r1040.VerifiedBounceLowerBound != 1 || len(r1040.PRs) != 1 || !reflect.DeepEqual(r1040.PRs[0].VerifiedReviewIDs, []int64{6474359845}) {
			t.Fatalf("expected verified rejection retained as lower bound when epoch unknown, got %+v", r1040)
		}

		// 2. Changing only controller export repository to a different repository must NOT establish epoch 0.
		in2, _ := loadEscalationGoldenPair(t, "incident")
		in2.Snapshot.ControllerExport.Repository = "other/repo"
		rep2, err := EvaluateEscalationEvidence(in2.Snapshot, pol, in2.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		for _, row := range rep2.Issues {
			if row.Epoch != nil || row.EvidenceStatus != EvidenceStatusIndeterminate || row.RoutingAction != EscalationActionHoldIncomplete || row.BounceCount != nil || row.Provenance != nil {
				t.Fatalf("issue #%d must not accept epoch from another repository's export: %+v", row.Issue, row)
			}
		}
		if rep2.Issues[0].VerifiedBounceLowerBound != 1 {
			t.Fatalf("expected verified lower bound 1 preserved on #1040 when export repo mismatches, got %+v", rep2.Issues[0])
		}
	})

	t.Run("inline_code_example_and_observed_closing_refs", func(t *testing.T) {
		repo := "synthetic/planfi-cli"
		headSHA := "c96390745e24f6b73017496007855cdfa0f287b2"

		// 1. Body scanner ignores inline code examples (`Closes #1040`, ``Fixes #1041``, HTML <code>, HTML comments).
		docsPR := PullRequest{
			Number: 1050, State: "open", Draft: boolPtr(false),
			Author: "factory-bot", AuthorAssociation: "COLLABORATOR",
			HeadRepoFullName: repo, BaseRepoFullName: repo,
			HeadRef: "docs/link-syntax", HeadSHA: headSHA,
			Body: "Documentation uses the example `Closes #1040`, ``Fixes #1041``, <code>Resolves #1042</code>, and <!-- Closes #1043 -->.",
		}
		res := ResolvePROwnership(docsPR, repo)
		if len(res.Issues) != 0 || res.Conflicting {
			t.Fatalf("inline code documentation example must not link PR: %+v", res)
		}

		// 2. In incident topology, changing PR #1050 to docs/link-syntax with inline code example and no closing refs
		// must NOT attribute PR #1050's rejection to issue #1040.
		in, _ := loadEscalationGoldenPair(t, "incident")
		in.Snapshot.PullRequests[0].HeadRef = "docs/link-syntax"
		in.Snapshot.PullRequests[0].Body = "Documentation uses the example `Closes #1040`."
		in.Snapshot.PullRequests[0].ClosingRefs = []ClosingIssueRef{}
		rep, err := EvaluateEscalationEvidence(in.Snapshot, *in.Policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		r1040 := rep.Issues[0]
		if len(r1040.LinkedPRs) != 0 || r1040.RoutingAction != EscalationActionNone || r1040.BounceCount == nil || *r1040.BounceCount != 0 {
			t.Fatalf("docs PR with inline code example contaminated issue #1040: %+v", r1040)
		}

		// 3. Confirmed-absent closing refs fall back to bounded branch ownership.
		inBranch, _ := loadEscalationGoldenPair(t, "incident")
		inBranch.Snapshot.PullRequests[0].Body = "Updated helper without closing keyword."
		inBranch.Snapshot.PullRequests[0].ClosingRefs = []ClosingIssueRef{}
		repBranch, err := EvaluateEscalationEvidence(inBranch.Snapshot, *inBranch.Policy, []int{1040})
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence branch fallback: %v", err)
		}
		if repBranch.Issues[0].EvidenceStatus != EvidenceStatusComplete || len(repBranch.Issues[0].PRs) != 1 || repBranch.Issues[0].PRs[0].OwnershipSource != PROwnershipSourceBranch {
			t.Fatalf("confirmed-absent closing_refs should use bounded branch fallback cleanly: %+v", repBranch.Issues[0])
		}

		// 4. Incomplete closing_refs observation cannot silently confirm closing refs absent.
		inInc, _ := loadEscalationGoldenPair(t, "incident")
		inInc.Snapshot.PullRequests[0].ClosingRefs = nil
		inInc.Snapshot.PullRequests[0].Observation.ClosingRefs = &CollectionObservationCompleteness{Complete: boolPtr(false), Truncated: boolPtr(true)}
		repInc, err := EvaluateEscalationEvidence(inInc.Snapshot, *inInc.Policy, []int{1040})
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence incomplete closing_refs: %v", err)
		}
		if repInc.Issues[0].EvidenceStatus != EvidenceStatusIndeterminate || repInc.Issues[0].RoutingAction != EscalationActionHoldIncomplete {
			t.Fatalf("incomplete closing_refs must hold_incomplete: %+v", repInc.Issues[0])
		}

		// 5. Unobserved closing_refs on an unattributed open docs PR with inline code example
		// neither links PR #1050 to #1040 nor fabricates a verified zero.
		inUnobs, _ := loadEscalationGoldenPair(t, "incident")
		inUnobs.Snapshot.PullRequests[0].HeadRef = "docs/link-syntax"
		inUnobs.Snapshot.PullRequests[0].Body = "Documentation uses the example `Closes #1040`."
		inUnobs.Snapshot.PullRequests[0].ClosingRefs = nil
		inUnobs.Snapshot.PullRequests[0].Observation.ClosingRefs = nil
		repUnobs, err := EvaluateEscalationEvidence(inUnobs.Snapshot, *inUnobs.Policy, []int{1040})
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence unobserved closing_refs: %v", err)
		}
		if len(repUnobs.Issues[0].LinkedPRs) != 0 || repUnobs.Issues[0].Provenance != nil || repUnobs.Issues[0].RoutingAction != EscalationActionHoldIncomplete || repUnobs.Issues[0].BounceCount != nil {
			t.Fatalf("unobserved closing_refs on docs PR must hold_incomplete without linking PR #1050: %+v", repUnobs.Issues[0])
		}
	})

	t.Run("pr_eligibility_required_before_verified_lower_bound", func(t *testing.T) {
		// 1. Removing only PR #1050's draft flag must NOT promote review 6474359845 to verified IDs or lower bound.
		in, _ := loadEscalationGoldenPair(t, "incident")
		in.Snapshot.PullRequests[0].Draft = nil
		rep, err := EvaluateEscalationEvidence(in.Snapshot, *in.Policy, []int{1040})
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		r1040 := rep.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusIndeterminate || r1040.RoutingAction != EscalationActionHoldIncomplete || r1040.BounceCount != nil {
			t.Fatalf("missing draft flag must hold_incomplete: %+v", r1040)
		}
		if r1040.VerifiedBounceLowerBound != 0 || len(r1040.PRs) != 1 || r1040.PRs[0].VerifiedRejectedHeadsLowerBound != 0 || len(r1040.PRs[0].VerifiedReviewIDs) != 0 {
			t.Fatalf("ineligible PR (draft unknown) must not emit verified IDs or lower bound: %+v", r1040)
		}

		// 2. When PR eligibility IS established, an unrelated incomplete review keeps independently verified IDs.
		in2, _ := loadEscalationGoldenPair(t, "incident")
		in2.Snapshot.PullRequests[0].Reviews = append(in2.Snapshot.PullRequests[0].Reviews, ReviewComment{
			ID:                0,
			Author:            "reviewer-b",
			AuthorAssociation: "COLLABORATOR",
			State:             "CHANGES_REQUESTED",
			CommitID:          in2.Snapshot.PullRequests[0].HeadSHA,
			Body:              "Missing upstream review ID",
		})
		rep2, err := EvaluateEscalationEvidence(in2.Snapshot, *in2.Policy, []int{1040})
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		r2 := rep2.Issues[0]
		if r2.EvidenceStatus != EvidenceStatusIndeterminate || r2.BounceCount != nil || r2.VerifiedBounceLowerBound != 1 || !reflect.DeepEqual(r2.PRs[0].VerifiedReviewIDs, []int64{6474359845}) {
			t.Fatalf("eligible PR should preserve verified review ID 6474359845 when unrelated review is incomplete: %+v", r2)
		}
	})

	t.Run("verdictless_commented_review_ignored_before_actor_trust", func(t *testing.T) {
		// 1. Appending a verdictless COMMENTED review with no actor/trust preserves the verified decision.
		in, _ := loadEscalationGoldenPair(t, "incident")
		in.Snapshot.PullRequests[0].Reviews = append(in.Snapshot.PullRequests[0].Reviews, ReviewComment{
			State: "COMMENTED",
			Body:  "Thanks for the update.",
		})
		rep, err := EvaluateEscalationEvidence(in.Snapshot, *in.Policy, []int{1040})
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		r1040 := rep.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusComplete || r1040.RoutingAction != EscalationActionCorrectiveRetry || r1040.BounceCount == nil || *r1040.BounceCount != 1 {
			t.Fatalf("ordinary COMMENTED review with no actor suppressed verified decision: %+v", r1040)
		}

		// 2. A COMMENTED review WITH a potential Verdict header and no actor STILL requires actor identity.
		in2, _ := loadEscalationGoldenPair(t, "incident")
		in2.Snapshot.PullRequests[0].Reviews = append(in2.Snapshot.PullRequests[0].Reviews, ReviewComment{
			State: "COMMENTED",
			Body:  "Verdict: REQUEST_CHANGES\n\nNeeds another fix.",
		})
		rep2, err := EvaluateEscalationEvidence(in2.Snapshot, *in2.Policy, []int{1040})
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		if rep2.Issues[0].EvidenceStatus != EvidenceStatusIndeterminate || rep2.Issues[0].RoutingAction != EscalationActionHoldIncomplete {
			t.Fatalf("potential COMMENTED verdict with missing actor must hold_incomplete: %+v", rep2.Issues[0])
		}

		// 3. A native CHANGES_REQUESTED review with no actor STILL requires actor identity.
		in3, _ := loadEscalationGoldenPair(t, "incident")
		in3.Snapshot.PullRequests[0].Reviews = append(in3.Snapshot.PullRequests[0].Reviews, ReviewComment{
			State: "CHANGES_REQUESTED",
			Body:  "Missing actor.",
		})
		rep3, err := EvaluateEscalationEvidence(in3.Snapshot, *in3.Policy, []int{1040})
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		if rep3.Issues[0].EvidenceStatus != EvidenceStatusIndeterminate || rep3.Issues[0].RoutingAction != EscalationActionHoldIncomplete {
			t.Fatalf("native CHANGES_REQUESTED with missing actor must hold_incomplete: %+v", rep3.Issues[0])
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

	t.Run("pagination", func(t *testing.T) {
		runEscalationPaginationSuite(t)
	})
}
