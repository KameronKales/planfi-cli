package factorycontrol

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func completeArchSnapshot(repo string, end time.Time) Snapshot {
	obsAt := end.UTC()
	return Snapshot{
		Repository: repo,
		ObservedAt: &obsAt,
		ObservationCompleteness: &SnapshotObservationCompleteness{
			Issues:       &CollectionObservationCompleteness{Complete: boolPtr(true), Truncated: boolPtr(false), PageCount: 1},
			PullRequests: &CollectionObservationCompleteness{Complete: boolPtr(true), Truncated: boolPtr(false), PageCount: 1},
		},
	}
}

func assertIntPtr(t *testing.T, name string, got *int, want int) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %d", name, want)
	}
	if *got != want {
		t.Fatalf("%s = %d, want %d", name, *got, want)
	}
}

func assertFloatPtr(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %.4f", name, want)
	}
	if math.Abs(*got-want) > 1e-9 {
		t.Fatalf("%s = %.6f, want %.6f", name, *got, want)
	}
}

func mustArchRemediationComment(t *testing.T, env ArchRemediationEnvelope) string {
	t.Helper()
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal remediation envelope: %v", err)
	}
	return "<!-- planfi-arch-remediation: " + string(raw) + " -->"
}

func mustArchReviewComment(t *testing.T, v ArchReviewVerdict) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal arch review: %v", err)
	}
	return "<!-- planfi-arch-review: " + string(raw) + " -->"
}

func TestArchMetricsPostSpecRedesigns(t *testing.T) {
	repo := "KameronKales/planfi-cli"
	winEnd := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	winStart := winEnd.Add(-30 * 24 * time.Hour)
	base := winStart.Add(24 * time.Hour)

	// Issue #104: compute pre-mutation digest for trusted APPROVE, then append a
	// trusted spec comment to simulate post-lock spec-digest churn.
	iss104 := Issue{
		Number:            104,
		Title:             "Spec-locked issue with post-approval digest churn",
		Body:              "Original approved PRD",
		State:             "open",
		AuthorAssociation: "OWNER",
		Labels:            []string{"stage:ready"},
		CreatedAt:         base,
		UpdatedAt:         base.Add(48 * time.Hour),
		Events: []IssueEvent{
			{ID: 401, Event: "labeled", Label: LabelStageArchReview, ActorAssociation: "OWNER", CreatedAt: base.Add(time.Hour)},
			{ID: 402, Event: "unlabeled", Label: LabelStageArchReview, ActorAssociation: "OWNER", CreatedAt: base.Add(2 * time.Hour)},
			{ID: 403, Event: "labeled", Label: "stage:ready", ActorAssociation: "OWNER", CreatedAt: base.Add(2 * time.Hour)},
		},
	}
	approvedDigest104 := ComputeSpecDigest(iss104)
	iss104.Comments = []Comment{
		{
			ID:                4001,
			Author:            "architect",
			AuthorAssociation: "OWNER",
			Body: mustArchReviewComment(t, ArchReviewVerdict{
				Issue:            104,
				Verdict:          "APPROVE",
				SpecDigestSHA256: approvedDigest104,
				ADRDigestSHA256:  EmptyADRDigestSHA256,
				ReviewerIdentity: "openai/codex",
			}),
			CreatedAt: base.Add(2 * time.Hour),
		},
		{
			ID:                4002,
			Author:            "maintainer",
			AuthorAssociation: "OWNER",
			Body:              "Updated contract fields after approval.",
			CreatedAt:         base.Add(24 * time.Hour),
		},
	}

	// Boundary Case F-2: 4 spec-locked issues + 1 still-drafting pre-lock issue (excluded).
	closed101 := base.Add(72 * time.Hour)
	snap := completeArchSnapshot(repo, winEnd)
	snap.Issues = []Issue{
		{
			// #101: 3 pre-lock stage:spec typo edits -> clean lock & merge.
			Number:            101,
			Title:             "Clean spec with pre-lock drafting edits",
			Body:              "Draft spec",
			State:             "closed",
			AuthorAssociation: "OWNER",
			Labels:            []string{"stage:ready"},
			CreatedAt:         base,
			UpdatedAt:         closed101,
			ClosedAt:          &closed101,
			Events: []IssueEvent{
				{ID: 101, Event: "labeled", Label: "stage:spec", ActorAssociation: "OWNER", CreatedAt: base},
				{ID: 102, Event: "unlabeled", Label: "stage:spec", ActorAssociation: "OWNER", CreatedAt: base.Add(10 * time.Hour)},
				{ID: 103, Event: "labeled", Label: "stage:ready", ActorAssociation: "OWNER", CreatedAt: base.Add(10 * time.Hour)},
			},
			Comments: []Comment{
				{ID: 1001, AuthorAssociation: "OWNER", Body: "Typo fix 1", CreatedAt: base.Add(1 * time.Hour)},
				{ID: 1002, AuthorAssociation: "OWNER", Body: "Typo fix 2", CreatedAt: base.Add(2 * time.Hour)},
				{ID: 1003, AuthorAssociation: "OWNER", Body: "Typo fix 3", CreatedAt: base.Add(3 * time.Hour)},
			},
		},
		{
			// #102: trusted REVISE (posted twice to verify per-issue deduplication)
			// + stage:arch-review -> stage:spec return.
			Number:            102,
			Title:             "Issue rejected in arch review and returned to spec",
			Body:              "Initial PRD",
			State:             "open",
			AuthorAssociation: "OWNER",
			Labels:            []string{"stage:spec"},
			CreatedAt:         base,
			UpdatedAt:         base.Add(12 * time.Hour),
			Events: []IssueEvent{
				{ID: 201, Event: "labeled", Label: LabelStageArchReview, ActorAssociation: "OWNER", CreatedAt: base.Add(time.Hour)},
				{ID: 202, Event: "unlabeled", Label: LabelStageArchReview, ActorAssociation: "OWNER", CreatedAt: base.Add(3 * time.Hour)},
				{ID: 203, Event: "labeled", Label: "stage:spec", ActorAssociation: "OWNER", CreatedAt: base.Add(3 * time.Hour)},
			},
			Comments: []Comment{
				{
					ID:                2001,
					AuthorAssociation: "OWNER",
					Body: mustArchReviewComment(t, ArchReviewVerdict{
						Issue:            102,
						Verdict:          "REVISE",
						SpecDigestSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
						ADRDigestSHA256:  EmptyADRDigestSHA256,
						ReviewerIdentity: "openai/codex",
						BlockingFindings: []string{"Missing ADR"},
					}),
					CreatedAt: base.Add(2 * time.Hour),
				},
				{
					ID:                2002,
					AuthorAssociation: "COLLABORATOR",
					Body: mustArchReviewComment(t, ArchReviewVerdict{
						Issue:            102,
						Verdict:          "REVISE",
						SpecDigestSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
						ADRDigestSHA256:  EmptyADRDigestSHA256,
						ReviewerIdentity: "openai/codex",
						BlockingFindings: []string{"Still missing ADR"},
					}),
					CreatedAt: base.Add(4 * time.Hour),
				},
			},
		},
		{
			// #103: untrusted NONE forged REVISE (must be ignored and audited).
			Number:            103,
			Title:             "Issue with forged untrusted REVISE",
			Body:              "Clean spec",
			State:             "open",
			AuthorAssociation: "OWNER",
			Labels:            []string{LabelStageArchReview},
			CreatedAt:         base,
			UpdatedAt:         base.Add(4 * time.Hour),
			Events: []IssueEvent{
				{ID: 301, Event: "labeled", Label: LabelStageArchReview, ActorAssociation: "OWNER", CreatedAt: base.Add(time.Hour)},
			},
			Comments: []Comment{
				{
					ID:                3001,
					Author:            "external-user",
					AuthorAssociation: "NONE",
					Body: mustArchReviewComment(t, ArchReviewVerdict{
						Issue:            103,
						Verdict:          "REVISE",
						SpecDigestSHA256: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
						ADRDigestSHA256:  EmptyADRDigestSHA256,
						ReviewerIdentity: "forged",
						BlockingFindings: []string{"Fake finding"},
					}),
					CreatedAt: base.Add(2 * time.Hour),
				},
			},
		},
		iss104,
		{
			// #105: still drafting in stage:spec (never spec-locked -> excluded from denominator).
			Number:            105,
			Title:             "Pre-lock draft in stage:spec",
			Body:              "WIP draft",
			State:             "open",
			AuthorAssociation: "OWNER",
			Labels:            []string{"stage:spec"},
			CreatedAt:         base,
			UpdatedAt:         base.Add(2 * time.Hour),
			Events: []IssueEvent{
				{ID: 501, Event: "labeled", Label: "stage:spec", ActorAssociation: "OWNER", CreatedAt: base},
			},
			Comments: []Comment{
				{ID: 5001, AuthorAssociation: "OWNER", Body: "Pre-lock refinement", CreatedAt: base.Add(time.Hour)},
			},
		},
	}

	rep, err := EvaluateArchMetrics(snap, ArchMetricsOptions{Since: winStart, Until: winEnd})
	if err != nil {
		t.Fatalf("EvaluateArchMetrics: %v", err)
	}
	ps := rep.Outcomes.PostSpecRedesigns
	if ps.EvidenceStatus != EvidenceStatusComplete {
		t.Fatalf("post_spec_redesigns.evidence_status = %q, want complete (missing=%v)", ps.EvidenceStatus, ps.MissingEvidence)
	}
	assertIntPtr(t, "spec_locked_issues_denominator", ps.SpecLockedIssuesDenominator, 4)
	assertIntPtr(t, "affected_issues_count", ps.AffectedIssuesCount, 2)
	assertIntPtr(t, "total_count", ps.TotalCount, 3)
	assertIntPtr(t, "by_signal.arch_review_revise", ps.BySignal.ArchReviewRevise, 1)
	assertIntPtr(t, "by_signal.stage_return_to_spec", ps.BySignal.StageReturnToSpec, 1)
	assertIntPtr(t, "by_signal.escalation_replan_spec", ps.BySignal.EscalationReplanSpec, 0)
	assertIntPtr(t, "by_signal.post_lock_digest_churn", ps.BySignal.PostLockDigestChurn, 1)
	assertFloatPtr(t, "redesign_rate", ps.RedesignRate, 0.5)
	if rep.IgnoredUntrustedEvents != 1 {
		t.Fatalf("ignored_untrusted_events = %d, want 1", rep.IgnoredUntrustedEvents)
	}

	// Sub-test: escalation_replan_spec via trusted standalone provenance envelope,
	// and verify untrusted provenance does not count.
	t.Run("escalation_replan_spec_signal", func(t *testing.T) {
		s2 := completeArchSnapshot(repo, winEnd)
		epoch := 0
		provRec := EscalationProvenance{
			Schema:             FactoryEscalationSchemaV1,
			Repository:         repo,
			Issue:              110,
			PR:                 nil,
			HeadSHA:            "",
			Epoch:              &epoch,
			PolicyVersion:      DefaultEscalationPolicyVersion,
			FailureClass:       FailureClassProductOrFinancialAmbiguity,
			RoutingAction:      EscalationActionReplanSpec,
			ReasonCode:         "adjudicator_replan_spec",
			ActionKey:          BuildEscalationActionKey(repo, 110, nil, epoch, 1, "", EscalationActionReplanSpec),
			ReviewIDs:          []int64{},
			CIAttempts:         []CIAttemptEvidence{},
			ActionableFindings: []string{"Clarify contract"},
			ReviewWaived:       false,
		}
		provJSON, _ := json.Marshal(provRec)
		provComment := "<!-- planfi-escalation-provenance: " + string(provJSON) + " -->"

		s2.Issues = []Issue{
			{
				Number:    110,
				Title:     "Spec replanned via escalation provenance",
				State:     "open",
				Labels:    []string{"stage:spec"},
				CreatedAt: base,
				Events: []IssueEvent{
					{ID: 1, Event: "labeled", Label: "stage:ready", CreatedAt: base.Add(time.Hour)},
				},
				Comments: []Comment{
					{ID: 10, AuthorAssociation: "OWNER", Body: provComment, CreatedAt: base.Add(2 * time.Hour)},
					{ID: 11, AuthorAssociation: "CONTRIBUTOR", Body: provComment, CreatedAt: base.Add(3 * time.Hour)},
				},
			},
		}
		r2, err := EvaluateArchMetrics(s2, ArchMetricsOptions{Since: winStart, Until: winEnd})
		if err != nil {
			t.Fatalf("EvaluateArchMetrics: %v", err)
		}
		assertIntPtr(t, "escalation_replan_spec", r2.Outcomes.PostSpecRedesigns.BySignal.EscalationReplanSpec, 1)
		assertIntPtr(t, "affected_issues_count", r2.Outcomes.PostSpecRedesigns.AffectedIssuesCount, 1)
		if r2.IgnoredUntrustedEvents != 1 {
			t.Fatalf("ignored_untrusted_events = %d, want 1", r2.IgnoredUntrustedEvents)
		}
	})

	// Sub-test: standalone trusted planfi-arch-remediation after APPROVE must NOT trigger post_lock_digest_churn.
	t.Run("standalone_remediation_after_approve_no_digest_churn", func(t *testing.T) {
		s3 := completeArchSnapshot(repo, winEnd)
		iss := Issue{
			Number:            111,
			Title:             "Approved spec with standalone remediation envelope",
			Body:              "Locked spec body",
			State:             "open",
			AuthorAssociation: "OWNER",
			Labels:            []string{"stage:ready"},
			CreatedAt:         base,
			Events: []IssueEvent{
				{ID: 1, Event: "labeled", Label: LabelStageArchReview, CreatedAt: base.Add(time.Hour)},
			},
		}
		d := ComputeSpecDigest(iss)
		iss.Comments = []Comment{
			{
				ID:                10,
				AuthorAssociation: "OWNER",
				Body: mustArchReviewComment(t, ArchReviewVerdict{
					Issue:            111,
					Verdict:          "APPROVE",
					SpecDigestSHA256: d,
					ADRDigestSHA256:  EmptyADRDigestSHA256,
					ReviewerIdentity: "openai/codex",
				}),
				CreatedAt: base.Add(2 * time.Hour),
			},
			{
				ID:                11,
				AuthorAssociation: "OWNER",
				Body: mustArchRemediationComment(t, ArchRemediationEnvelope{
					Issue:      111,
					Reason:     "Standalone remediation envelope must not churn spec digest",
					ADRIDs:     []string{"ADR-0003"},
					CohesionID: "COH-1",
				}),
				CreatedAt: base.Add(3 * time.Hour),
			},
		}
		s3.Issues = []Issue{iss}
		r3, err := EvaluateArchMetrics(s3, ArchMetricsOptions{Since: winStart, Until: winEnd})
		if err != nil {
			t.Fatalf("EvaluateArchMetrics: %v", err)
		}
		assertIntPtr(t, "post_lock_digest_churn", r3.Outcomes.PostSpecRedesigns.BySignal.PostLockDigestChurn, 0)
		assertIntPtr(t, "affected_issues_count", r3.Outcomes.PostSpecRedesigns.AffectedIssuesCount, 0)
	})
}

func TestArchMetricsSupersededSlices(t *testing.T) {
	repo := "KameronKales/planfi-cli"
	winEnd := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	winStart := winEnd.Add(-30 * 24 * time.Hour)
	base := winStart.Add(48 * time.Hour)
	closedAt := base.Add(24 * time.Hour)

	// Boundary Case F-3:
	// 5 closed type:slice issues:
	// - #301, #302, #303: clean merges
	// - #304: closed without merge after non-transient superseded PR #201
	// - #305: merged via #204 after transient-failed PR #203 closed (infra_or_quota_transient)
	// - plus 1 closed fork PR #299 (must be ignored)
	snap := completeArchSnapshot(repo, winEnd)
	snap.Issues = []Issue{
		{Number: 301, Title: "Slice 1", State: "closed", Labels: []string{LabelTypeSlice}, CreatedAt: base, ClosedAt: &closedAt},
		{Number: 302, Title: "Slice 2", State: "closed", Labels: []string{LabelTypeSlice}, CreatedAt: base, ClosedAt: &closedAt},
		{Number: 303, Title: "Slice 3", State: "closed", Labels: []string{LabelTypeSlice}, CreatedAt: base, ClosedAt: &closedAt},
		{Number: 304, Title: "Slice 4 superseded", State: "closed", Labels: []string{LabelTypeSlice}, CreatedAt: base, ClosedAt: &closedAt},
		{Number: 305, Title: "Slice 5 recovered after transient PR", State: "closed", Labels: []string{LabelTypeSlice}, CreatedAt: base, ClosedAt: &closedAt},
	}
	snap.PullRequests = []PullRequest{
		{Number: 191, Repository: repo, BaseRepoFullName: repo, HeadRepoFullName: repo, State: "closed", Merged: true, Body: "Closes #301", MergedAt: &closedAt, ClosedAt: &closedAt},
		{Number: 192, Repository: repo, BaseRepoFullName: repo, HeadRepoFullName: repo, State: "closed", Merged: true, Body: "Closes #302", MergedAt: &closedAt, ClosedAt: &closedAt},
		{Number: 193, Repository: repo, BaseRepoFullName: repo, HeadRepoFullName: repo, State: "closed", Merged: true, Body: "Closes #303", MergedAt: &closedAt, ClosedAt: &closedAt},
		{
			Number:           201,
			Repository:       repo,
			BaseRepoFullName: repo,
			HeadRepoFullName: repo,
			State:            "closed",
			Merged:           false,
			Body:             "Closes #304",
			FailureCause:     FailureClassImplementationDefect,
			ClosedAt:         &closedAt,
		},
		{
			Number:           203,
			Repository:       repo,
			BaseRepoFullName: repo,
			HeadRepoFullName: repo,
			State:            "closed",
			Merged:           false,
			Body:             "Closes #305",
			FailureCause:     FailureClassInfraOrQuotaTransient,
			ClosedAt:         &closedAt,
		},
		{
			Number:           204,
			Repository:       repo,
			BaseRepoFullName: repo,
			HeadRepoFullName: repo,
			State:            "closed",
			Merged:           true,
			Body:             "Closes #305",
			MergedAt:         &closedAt,
			ClosedAt:         &closedAt,
		},
		{
			// Fork PR: must be excluded by ResolvePROwnership and counted in ignored_untrusted_events.
			Number:           299,
			Repository:       repo,
			BaseRepoFullName: repo,
			HeadRepoFullName: "untrusted-fork/planfi-cli",
			State:            "closed",
			Merged:           false,
			Body:             "Closes #301",
			ClosedAt:         &closedAt,
		},
	}

	rep, err := EvaluateArchMetrics(snap, ArchMetricsOptions{Since: winStart, Until: winEnd})
	if err != nil {
		t.Fatalf("EvaluateArchMetrics: %v", err)
	}
	ss := rep.Outcomes.SupersededSlices
	if ss.EvidenceStatus != EvidenceStatusComplete {
		t.Fatalf("superseded_slices.evidence_status = %q, want complete", ss.EvidenceStatus)
	}
	assertIntPtr(t, "superseded_slices_count", ss.SupersededSlicesCount, 1)
	assertIntPtr(t, "superseded_prs_count", ss.SupersededPRsCount, 1)
	assertIntPtr(t, "completed_slices_denominator", ss.CompletedSlicesDenominator, 5)
	assertFloatPtr(t, "superseded_rate", ss.SupersededRate, 0.2)
	assertIntPtr(t, "excluded_transient_prs_count", ss.ExcludedTransientPRsCount, 1)
	if rep.IgnoredUntrustedEvents != 1 {
		t.Fatalf("ignored_untrusted_events = %d, want 1 (closed fork PR)", rep.IgnoredUntrustedEvents)
	}
}

func TestArchMetricsCorrectiveWork(t *testing.T) {
	repo := "KameronKales/planfi-cli"
	winEnd := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	winStart := winEnd.Add(-30 * 24 * time.Hour)
	base := winStart.Add(48 * time.Hour)
	closedAt := base.Add(24 * time.Hour)

	// Boundary Case F-5:
	// - 3 routine bug/CI fixes
	// - 1 non-arch IsCorrective slice (Category = "ac") WITH a planfi-arch-remediation comment (must NOT self-promote)
	// - 1 arch IsCorrective slice (SatisfiesInvariants = ["INV-0001-01"]) WITH a planfi-arch-remediation comment (must NOT double-count)
	// - 1 closed non-slice issue #1040 with 2 trusted standalone planfi-arch-remediation comments (1 edited) + 1 untrusted NONE marker
	snap := completeArchSnapshot(repo, winEnd)
	snap.Issues = []Issue{
		{
			Number:    900,
			Title:     "Parent capability #900",
			State:     "open",
			Labels:    []string{LabelTypeCapability},
			CreatedAt: base,
			CompletenessReports: []CompletenessReport{
				{
					CapabilityIssue: 900,
					VerificationSHA: "1111111111111111111111111111111111111111",
					Verdict:         "incomplete",
					VerifiedAt:      base.Add(time.Hour),
					BlockingGaps: []BlockingGap{
						{Criterion: "AC-2", Description: "Missing CLI flag help", Severity: "blocking", Category: "ac"},
						{Criterion: "INV-0001-01", Description: "Untrusted review counted", Severity: "blocking", Category: ArchCheckCategoryADRInvariant, ADRID: "ADR-0001"},
					},
				},
			},
		},
		// 3 routine bug/CI fixes
		{Number: 901, Title: "fix: rounding display typo", State: "closed", Labels: []string{"bug"}, CreatedAt: base, ClosedAt: &closedAt},
		{Number: 902, Title: "Stabilize flaky CI timer test", State: "closed", Labels: []string{"ci-flake"}, CreatedAt: base, ClosedAt: &closedAt},
		{Number: 903, Title: "Hotfix lint error", State: "closed", Labels: []string{"incident"}, CreatedAt: base, ClosedAt: &closedAt},
		// 1 non-arch IsCorrective slice (Category = "ac") WITH trusted planfi-arch-remediation comment
		{
			Number:    904,
			Title:     "Fix AC-2 for capability #900",
			State:     "closed",
			Labels:    []string{LabelTypeSlice},
			CreatedAt: base,
			ClosedAt:  &closedAt,
			Slice: &SliceMeta{
				ParentCapability:     900,
				SliceKey:             "cap-900:fix-ac-2-v1",
				IsCorrective:         true,
				RemediationCriterion: "AC-2",
				SatisfiesCriteria:    []string{"AC-2"},
			},
			Comments: []Comment{
				{
					ID:                9041,
					AuthorAssociation: "OWNER",
					Body: mustArchRemediationComment(t, ArchRemediationEnvelope{
						Issue:  904,
						Reason: "Attempted self-promotion on non-arch corrective slice",
						ADRIDs: []string{"ADR-0001"},
					}),
					CreatedAt: base.Add(2 * time.Hour),
				},
			},
		},
		// 1 arch IsCorrective slice (SatisfiesInvariants = ["INV-0001-01"]) WITH trusted planfi-arch-remediation comment
		{
			Number:    905,
			Title:     "Fix INV-0001-01 for capability #900",
			State:     "closed",
			Labels:    []string{LabelTypeSlice},
			CreatedAt: base,
			ClosedAt:  &closedAt,
			Slice: &SliceMeta{
				ParentCapability:     900,
				SliceKey:             "cap-900:fix-inv-0001-01-v1",
				IsCorrective:         true,
				RemediationCriterion: "INV-0001-01",
				SatisfiesInvariants:  []string{"INV-0001-01"},
			},
			Comments: []Comment{
				{
					ID:                9051,
					AuthorAssociation: "OWNER",
					Body: mustArchRemediationComment(t, ArchRemediationEnvelope{
						Issue:  905,
						Reason: "Must not double-count verified arch corrective slice",
						ADRIDs: []string{"ADR-0001"},
					}),
					CreatedAt: base.Add(2 * time.Hour),
				},
			},
		},
		// 1 closed non-slice issue #1040 with 2 trusted standalone comments + 1 untrusted NONE marker
		{
			Number:    1040,
			Title:     "Unify HouseholdState overall digest descriptors",
			State:     "closed",
			Labels:    []string{"mix:hygiene"},
			CreatedAt: base,
			ClosedAt:  &closedAt,
			Comments: []Comment{
				{
					ID:                10401,
					AuthorAssociation: "OWNER",
					Body: mustArchRemediationComment(t, ArchRemediationEnvelope{
						Issue:      1040,
						Reason:     "Initial cohesion remediation note",
						ADRIDs:     []string{"ADR-0000"},
						CohesionID: "COH-1",
					}),
					CreatedAt: base.Add(time.Hour),
				},
				{
					ID:                10402,
					AuthorAssociation: "MEMBER",
					Body: mustArchRemediationComment(t, ArchRemediationEnvelope{
						Issue:      1040,
						Reason:     "Edited cohesion remediation note (must stay max 1 per issue)",
						ADRIDs:     []string{"ADR-0000"},
						CohesionID: "COH-1",
					}),
					CreatedAt: base.Add(3 * time.Hour),
				},
				{
					ID:                10403,
					AuthorAssociation: "NONE",
					Body: mustArchRemediationComment(t, ArchRemediationEnvelope{
						Issue:      1040,
						Reason:     "Untrusted external remediation claim",
						ADRIDs:     []string{"ADR-0000"},
						CohesionID: "COH-1",
					}),
					CreatedAt: base.Add(4 * time.Hour),
				},
			},
		},
	}

	rep, err := EvaluateArchMetrics(snap, ArchMetricsOptions{Since: winStart, Until: winEnd})
	if err != nil {
		t.Fatalf("EvaluateArchMetrics: %v", err)
	}
	acw := rep.Outcomes.ArchCorrectiveWork
	if acw.EvidenceStatus != EvidenceStatusComplete {
		t.Fatalf("arch_corrective_work.evidence_status = %q, want complete", acw.EvidenceStatus)
	}
	assertIntPtr(t, "arch_corrective_slices_count", acw.ArchCorrectiveSlicesCount, 1)
	assertIntPtr(t, "arch_remediation_issues_count", acw.ArchRemediationIssuesCount, 1)
	assertIntPtr(t, "total_arch_corrective_items_count", acw.TotalArchCorrectiveItemsCount, 2)
	assertIntPtr(t, "total_corrective_slices_count", acw.TotalCorrectiveSlicesCount, 2)
	assertFloatPtr(t, "arch_corrective_share", acw.ArchCorrectiveShare, 0.5)
	assertFloatPtr(t, "marker_only_arch_corrective_share", acw.MarkerOnlyArchCorrectiveShare, 0.5)
	assertIntPtr(t, "adr_invariant_gap_count", acw.ADRInvariantGapCount, 1)
	assertIntPtr(t, "excluded_routine_bug_fixes_count", acw.ExcludedRoutineBugFixesCount, 4)
	if rep.IgnoredUntrustedEvents != 1 {
		t.Fatalf("ignored_untrusted_events = %d, want 1", rep.IgnoredUntrustedEvents)
	}

	// Verify edit-immunity: editing comment #10401 in place leaves count at 1;
	// invalidating both comments drops arch_remediation_issues_count to 0.
	snapEdited := snap
	snapEdited.Issues = append([]Issue(nil), snap.Issues...)
	iss1040 := snapEdited.Issues[len(snapEdited.Issues)-1]
	iss1040.Comments = append([]Comment(nil), iss1040.Comments...)
	iss1040.Comments[0].Body = mustArchRemediationComment(t, ArchRemediationEnvelope{
		Issue:      1040,
		Reason:     "Edited in place again",
		ADRIDs:     []string{"ADR-0000", "ADR-0003"},
		CohesionID: "COH-1",
	})
	snapEdited.Issues[len(snapEdited.Issues)-1] = iss1040
	repEdited, err := EvaluateArchMetrics(snapEdited, ArchMetricsOptions{Since: winStart, Until: winEnd})
	if err != nil {
		t.Fatalf("EvaluateArchMetrics(edited): %v", err)
	}
	assertIntPtr(t, "edited arch_remediation_issues_count", repEdited.Outcomes.ArchCorrectiveWork.ArchRemediationIssuesCount, 1)

	iss1040.Comments[0].Body = "Removed remediation envelope"
	iss1040.Comments[1].Body = "Also removed remediation envelope"
	snapEdited.Issues[len(snapEdited.Issues)-1] = iss1040
	repRemoved, err := EvaluateArchMetrics(snapEdited, ArchMetricsOptions{Since: winStart, Until: winEnd})
	if err != nil {
		t.Fatalf("EvaluateArchMetrics(removed): %v", err)
	}
	assertIntPtr(t, "removed arch_remediation_issues_count", repRemoved.Outcomes.ArchCorrectiveWork.ArchRemediationIssuesCount, 0)
	assertFloatPtr(t, "removed marker_only_arch_corrective_share", repRemoved.Outcomes.ArchCorrectiveWork.MarkerOnlyArchCorrectiveShare, 0)

	// Verify all completeness_arch.go architectural categories + RemediationADRAmendment are attributed.
	t.Run("all_completeness_arch_categories_attributed", func(t *testing.T) {
		sCat := completeArchSnapshot(repo, winEnd)
		sCat.Issues = []Issue{
			{
				Number:    950,
				Title:     "Parent capability #950",
				State:     "open",
				Labels:    []string{LabelTypeCapability},
				CreatedAt: base,
				CompletenessReports: []CompletenessReport{
					{
						CapabilityIssue: 950,
						VerificationSHA: "2222222222222222222222222222222222222222",
						Verdict:         "incomplete",
						VerifiedAt:      base.Add(time.Hour),
						ArchitecturalChecks: []ArchitecturalCheckEvidence{
							{ID: "TRUST-1", Category: ArchCheckCategoryTrustBoundary, Status: ArchCheckViolated, Evidence: "leak"},
						},
						BlockingGaps: []BlockingGap{
							{Criterion: "COMP-1", Category: ArchCheckCategoryCrossDomainComposition, Severity: "blocking"},
							{Criterion: "EXT-1", Category: ArchCheckCategoryExtensionUseCase, Severity: "blocking"},
							// TRUST-1 omits gap.Category; effectiveGapCategory resolves it via ArchitecturalChecks.
							{Criterion: "TRUST-1", Severity: "blocking"},
							{Criterion: "AMEND-1", Category: "ac", RemediationAction: RemediationADRAmendment, Severity: "blocking"},
						},
					},
				},
			},
			{Number: 951, State: "closed", Labels: []string{LabelTypeSlice}, CreatedAt: base, ClosedAt: &closedAt, Slice: &SliceMeta{ParentCapability: 950, IsCorrective: true, RemediationCriterion: "COMP-1"}},
			{Number: 952, State: "closed", Labels: []string{LabelTypeSlice}, CreatedAt: base, ClosedAt: &closedAt, Slice: &SliceMeta{ParentCapability: 950, IsCorrective: true, RemediationCriterion: "EXT-1"}},
			{Number: 953, State: "closed", Labels: []string{LabelTypeSlice}, CreatedAt: base, ClosedAt: &closedAt, Slice: &SliceMeta{ParentCapability: 950, IsCorrective: true, RemediationCriterion: "TRUST-1"}},
			{Number: 954, State: "closed", Labels: []string{LabelTypeSlice}, CreatedAt: base, ClosedAt: &closedAt, Slice: &SliceMeta{ParentCapability: 950, IsCorrective: true, RemediationCriterion: "AMEND-1"}},
		}
		rCat, err := EvaluateArchMetrics(sCat, ArchMetricsOptions{Since: winStart, Until: winEnd})
		if err != nil {
			t.Fatalf("EvaluateArchMetrics: %v", err)
		}
		assertIntPtr(t, "arch_corrective_slices_count", rCat.Outcomes.ArchCorrectiveWork.ArchCorrectiveSlicesCount, 4)
		assertIntPtr(t, "total_corrective_slices_count", rCat.Outcomes.ArchCorrectiveWork.TotalCorrectiveSlicesCount, 4)
		assertFloatPtr(t, "arch_corrective_share", rCat.Outcomes.ArchCorrectiveWork.ArchCorrectiveShare, 1.0)
	})
}

func TestArchRemediationSpecDigest(t *testing.T) {
	const issueNum = 1040
	validEnv := mustArchRemediationComment(t, ArchRemediationEnvelope{
		Issue:      issueNum,
		Reason:     "Unify HouseholdState overall digest descriptors",
		ADRIDs:     []string{"ADR-0000"},
		CohesionID: "COH-1",
	})

	// INV-0001-05: nonSpecCommentRe and controlMarkerStripRe must NOT be widened.
	if nonSpecCommentRe.MatchString(validEnv) {
		t.Fatalf("nonSpecCommentRe must NOT match planfi-arch-remediation")
	}
	if controlMarkerStripRe.MatchString(validEnv) {
		t.Fatalf("controlMarkerStripRe must NOT strip planfi-arch-remediation")
	}

	baseIssue := Issue{
		Number:            issueNum,
		Title:             "Architectural cohesion tracking",
		Body:              "Original PRD specification body",
		State:             "open",
		AuthorAssociation: "OWNER",
		Labels:            []string{LabelStageArchReview},
	}
	baseDigest := ComputeSpecDigest(baseIssue)

	// 1. Valid standalone trusted envelope is recognized and excluded from ComputeSpecDigest.
	for _, assoc := range []string{"OWNER", "MEMBER", "COLLABORATOR"} {
		c := Comment{ID: 1, AuthorAssociation: assoc, Body: validEnv}
		if !IsStandaloneControlEnvelopeComment(issueNum, c) {
			t.Fatalf("IsStandaloneControlEnvelopeComment(%s) = false, want true", assoc)
		}
		iss := cloneIssueForDigestTest(baseIssue)
		iss.Comments = append(iss.Comments, c)
		if got := ComputeSpecDigest(iss); got != baseDigest {
			t.Fatalf("standalone trusted (%s) planfi-arch-remediation mutated ComputeSpecDigest: got %s, want %s", assoc, got, baseDigest)
		}
	}

	// 2. Rejected envelopes must NOT be recognized AND (when posted by trusted actor)
	// MUST affect ComputeSpecDigest so PRD examples/prose remain digest-bound.
	rejectedCases := []struct {
		name  string
		assoc string
		body  string
	}{
		{
			name:  "mixed_prose_and_marker",
			assoc: "OWNER",
			body:  "Context note before marker\n" + validEnv,
		},
		{
			name:  "fenced_code_block_example",
			assoc: "OWNER",
			body:  "```html\n" + validEnv + "\n```",
		},
		{
			name:  "multiple_html_comments",
			assoc: "OWNER",
			body:  validEnv + "\n<!-- trailing comment -->",
		},
		{
			name:  "mismatched_issue_number",
			assoc: "OWNER",
			body: mustArchRemediationComment(t, ArchRemediationEnvelope{
				Issue:  9999,
				Reason: "Wrong issue binding",
			}),
		},
		{
			name:  "blank_reason",
			assoc: "OWNER",
			body:  `<!-- planfi-arch-remediation: {"issue":1040,"reason":"   "} -->`,
		},
		{
			name:  "invalid_adr_id",
			assoc: "OWNER",
			body:  `<!-- planfi-arch-remediation: {"issue":1040,"reason":"Fix","adr_ids":["ADR-12"]} -->`,
		},
		{
			name:  "invalid_cohesion_id_zero",
			assoc: "OWNER",
			body:  `<!-- planfi-arch-remediation: {"issue":1040,"reason":"Fix","cohesion_id":"COH-0"} -->`,
		},
		{
			name:  "malformed_json",
			assoc: "OWNER",
			body:  `<!-- planfi-arch-remediation: {"issue":1040, -->`,
		},
		{
			name:  "untrusted_none",
			assoc: "NONE",
			body:  validEnv,
		},
		{
			name:  "untrusted_contributor",
			assoc: "CONTRIBUTOR",
			body:  validEnv,
		},
		{
			name:  "untrusted_empty",
			assoc: "",
			body:  validEnv,
		},
	}

	for _, tc := range rejectedCases {
		t.Run(tc.name, func(t *testing.T) {
			c := Comment{ID: 10, AuthorAssociation: tc.assoc, Body: tc.body}
			if IsStandaloneControlEnvelopeComment(issueNum, c) {
				t.Fatalf("IsStandaloneControlEnvelopeComment = true for %s, want false", tc.name)
			}
			if isExplicitlyTrustedAssociation(tc.assoc) {
				iss := cloneIssueForDigestTest(baseIssue)
				iss.Comments = append(iss.Comments, c)
				if got := ComputeSpecDigest(iss); got == baseDigest {
					t.Fatalf("trusted non-envelope comment %s was improperly excluded from ComputeSpecDigest", tc.name)
				}
			}
		})
	}

	// 3. Issue-body occurrence is never stripped from ComputeSpecDigest.
	bodyWithMarker := cloneIssueForDigestTest(baseIssue)
	bodyWithMarker.Body = baseIssue.Body + "\n" + validEnv
	if got := ComputeSpecDigest(bodyWithMarker); got == baseDigest {
		t.Fatalf("planfi-arch-remediation inside issue body must remain part of ComputeSpecDigest")
	}

	// 4. PRD prose edit changes ComputeSpecDigest.
	editedPRD := cloneIssueForDigestTest(baseIssue)
	editedPRD.Body = "Updated PRD specification body"
	if got := ComputeSpecDigest(editedPRD); got == baseDigest {
		t.Fatalf("PRD prose edit must change ComputeSpecDigest")
	}
}

func TestArchMetricsGateLatency(t *testing.T) {
	repo := "KameronKales/planfi-cli"
	winEnd := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	winStart := winEnd.Add(-30 * 24 * time.Hour)
	base := winStart.Add(24 * time.Hour)

	// Boundary Case F-6:
	// - stage:arch-review completed intervals [60, 120, 300, 900]s + 1 open interval + 1 skewed interval (end < start)
	// - stage:verify complete with 0 samples
	// - controller_export omitted -> indeterminate + null
	snap := completeArchSnapshot(repo, winEnd)
	snap.Issues = []Issue{
		{
			Number: 401, Title: "Dwell 60s", State: "closed", CreatedAt: base,
			Labels: []string{"risk:high", LabelArchReviewRequired},
			Events: []IssueEvent{
				{ID: 1, Event: "labeled", Label: LabelStageArchReview, CreatedAt: base},
				{ID: 2, Event: "unlabeled", Label: LabelStageArchReview, CreatedAt: base.Add(60 * time.Second)},
			},
		},
		{
			Number: 402, Title: "Dwell 120s", State: "closed", CreatedAt: base,
			Labels: []string{"risk:high", LabelArchReviewRequired},
			Events: []IssueEvent{
				{ID: 3, Event: "labeled", Label: LabelStageArchReview, CreatedAt: base},
				{ID: 4, Event: "unlabeled", Label: LabelStageArchReview, CreatedAt: base.Add(120 * time.Second)},
			},
		},
		{
			Number: 403, Title: "Dwell 300s", State: "closed", CreatedAt: base,
			Labels: []string{"risk:high", LabelArchReviewRequired},
			Events: []IssueEvent{
				{ID: 5, Event: "labeled", Label: LabelStageArchReview, CreatedAt: base},
				{ID: 6, Event: "unlabeled", Label: LabelStageArchReview, CreatedAt: base.Add(300 * time.Second)},
			},
		},
		{
			Number: 404, Title: "Dwell 900s", State: "closed", CreatedAt: base,
			Labels: []string{"risk:high", LabelArchReviewRequired},
			Events: []IssueEvent{
				{ID: 7, Event: "labeled", Label: LabelStageArchReview, CreatedAt: base},
				{ID: 8, Event: "unlabeled", Label: LabelStageArchReview, CreatedAt: base.Add(900 * time.Second)},
			},
		},
		{
			// Open interval (in-progress) + low-risk routine trigger for ADR-0000 Trigger #3 check.
			Number: 405, Title: "Open arch-review on low-risk routine tweak", State: "open", CreatedAt: base,
			Labels: []string{LabelStageArchReview, "risk:low", LabelScopeSingleSlice},
			Events: []IssueEvent{
				{ID: 9, Event: "labeled", Label: LabelStageArchReview, CreatedAt: base.Add(time.Hour)},
			},
		},
		{
			// Clock-skewed interval: end < start.
			Number: 406, Title: "Clock skew interval", State: "closed", CreatedAt: base,
			Labels: []string{"risk:medium"},
			Events: []IssueEvent{
				{ID: 10, Event: "labeled", Label: LabelStageArchReview, CreatedAt: base.Add(10 * time.Minute)},
				{ID: 11, Event: "unlabeled", Label: LabelStageArchReview, CreatedAt: base.Add(5 * time.Minute)},
			},
		},
		{
			// Exempt routine issue with trusted OWNER exemption.
			Number: 407, Title: "Exempted in-flight issue", State: "open", CreatedAt: base,
			Labels: []string{"stage:ready", "risk:medium"},
			Comments: []Comment{
				{
					ID:                4071,
					AuthorAssociation: "OWNER",
					Body:              `<!-- planfi-arch-exemption: {"issue":407,"reason":"Grandfathered in-flight","approved_by":"KameronKales"} -->`,
					CreatedAt:         base.Add(time.Hour),
				},
			},
		},
	}

	rep, err := EvaluateArchMetrics(snap, ArchMetricsOptions{Since: winStart, Until: winEnd})
	if err != nil {
		t.Fatalf("EvaluateArchMetrics: %v", err)
	}
	gl := rep.Outcomes.GateLatencyAndOverhead
	if gl.EvidenceStatus != EvidenceStatusComplete {
		t.Fatalf("gate_latency_and_overhead.evidence_status = %q, want complete", gl.EvidenceStatus)
	}

	ar := gl.ArchReviewDwellSeconds
	if ar.EvidenceStatus != EvidenceStatusComplete {
		t.Fatalf("arch_review_dwell_seconds.evidence_status = %q, want complete", ar.EvidenceStatus)
	}
	assertIntPtr(t, "arch_review.sample_count", ar.SampleCount, 4)
	assertIntPtr(t, "arch_review.in_progress_count", ar.InProgressCount, 1)
	if ar.IgnoredInvalidIntervals != 1 {
		t.Fatalf("arch_review.ignored_invalid_intervals = %d, want 1", ar.IgnoredInvalidIntervals)
	}
	assertFloatPtr(t, "arch_review.median_seconds", ar.MedianSeconds, 210)
	assertFloatPtr(t, "arch_review.p95_seconds", ar.P95Seconds, 810)
	assertFloatPtr(t, "arch_review.max_seconds", ar.MaxSeconds, 900)
	if !slices.Contains(ar.MissingEvidence, "arch-review:clock_skew_interval") {
		t.Fatalf("arch_review.missing_evidence = %v, want arch-review:clock_skew_interval", ar.MissingEvidence)
	}

	vf := gl.VerifyDwellSeconds
	if vf.EvidenceStatus != EvidenceStatusComplete {
		t.Fatalf("verify_dwell_seconds.evidence_status = %q, want complete", vf.EvidenceStatus)
	}
	assertIntPtr(t, "verify.sample_count", vf.SampleCount, 0)
	assertIntPtr(t, "verify.in_progress_count", vf.InProgressCount, 0)
	if vf.MedianSeconds != nil || vf.P95Seconds != nil || vf.MaxSeconds != nil {
		t.Fatalf("verify quantiles must be nil when sample_count=0, got median=%v p95=%v max=%v", vf.MedianSeconds, vf.P95Seconds, vf.MaxSeconds)
	}

	cq := gl.ControllerQueueWaitSeconds
	if cq.EvidenceStatus != EvidenceStatusIndeterminate {
		t.Fatalf("controller_queue_wait_seconds.evidence_status = %q, want indeterminate", cq.EvidenceStatus)
	}
	if cq.SampleCount != nil || cq.InProgressCount != nil || cq.MedianSeconds != nil || cq.P95Seconds != nil || cq.MaxSeconds != nil {
		t.Fatalf("controller_queue_wait_seconds fields must be nil when omitted")
	}
	if !slices.Contains(cq.MissingEvidence, "controller_export:not_provided") {
		t.Fatalf("controller_queue_wait_seconds.missing_evidence = %v, want controller_export:not_provided", cq.MissingEvidence)
	}

	// ADR-0000 Trigger #3 counter-metrics.
	assertIntPtr(t, "spec_evaluated_issues_denominator", gl.SpecEvaluatedIssuesDenominator, 7)
	assertIntPtr(t, "arch_gate_triggered_count", gl.ArchGateTriggeredCount, 6)
	assertIntPtr(t, "arch_gate_exemption_count", gl.ArchGateExemptionCount, 1)
	assertIntPtr(t, "low_risk_routine_trigger_count", gl.LowRiskRoutineTriggerCount, 1)
	assertFloatPtr(t, "arch_gate_trigger_rate", gl.ArchGateTriggerRate, round4(6.0/7.0))
	assertFloatPtr(t, "low_risk_routine_trigger_rate", gl.LowRiskRoutineTriggerRate, round4(1.0/6.0))

	// Odd-N F-6 check: [60, 120, 300, 600, 900] -> median=300, p95=840, max=900.
	t.Run("odd_n_quantiles_and_controller_stage_timings", func(t *testing.T) {
		q1 := base
		d1 := base.Add(60 * time.Second)
		q2 := base.Add(time.Hour)
		d2 := q2.Add(120 * time.Second)
		q3 := base.Add(2 * time.Hour)
		d3 := q3.Add(300 * time.Second)
		q4 := base.Add(3 * time.Hour)
		d4 := q4.Add(600 * time.Second)
		q5 := base.Add(4 * time.Hour)
		d5 := q5.Add(900 * time.Second)
		qSkew := base.Add(5 * time.Hour)
		dSkew := qSkew.Add(-30 * time.Second)
		qOpen := base.Add(6 * time.Hour)

		exp := &ControllerObservationExport{
			Schema:           ControllerObservationExportSchemaV1,
			Repository:       repo,
			Complete:         boolPtr(true),
			TimelineComplete: boolPtr(true),
			StageTimings: []ControllerStageTimingObservation{
				{Repository: repo, Issue: 501, Stage: "arch-review", QueuedAt: &q1, DispatchedAt: &d1},
				{Repository: repo, Issue: 502, Stage: "arch-review", QueuedAt: &q2, DispatchedAt: &d2},
				{Repository: repo, Issue: 503, Stage: "verify", QueuedAt: &q3, DispatchedAt: &d3},
				{Repository: repo, Issue: 504, Stage: "decompose", QueuedAt: &q4, DispatchedAt: &d4},
				{Repository: repo, Issue: 505, Stage: "arch-review", QueuedAt: &q5, DispatchedAt: &d5},
				{Repository: repo, Issue: 506, Stage: "arch-review", QueuedAt: &qSkew, DispatchedAt: &dSkew},
				{Repository: repo, Issue: 507, Stage: "arch-review", QueuedAt: &qOpen},
			},
		}

		// Verify JSON round-trip of ControllerObservationExport with and without stage_timings.
		raw, err := json.Marshal(exp)
		if err != nil {
			t.Fatalf("marshal ControllerObservationExport: %v", err)
		}
		var decoded ControllerObservationExport
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("unmarshal ControllerObservationExport: %v", err)
		}
		if len(decoded.StageTimings) != 7 {
			t.Fatalf("decoded StageTimings len = %d, want 7", len(decoded.StageTimings))
		}

		s2 := completeArchSnapshot(repo, winEnd)
		r2, err := EvaluateArchMetrics(s2, ArchMetricsOptions{
			Since:            winStart,
			Until:            winEnd,
			ControllerExport: &decoded,
		})
		if err != nil {
			t.Fatalf("EvaluateArchMetrics: %v", err)
		}
		cqw := r2.Outcomes.GateLatencyAndOverhead.ControllerQueueWaitSeconds
		if cqw.EvidenceStatus != EvidenceStatusComplete {
			t.Fatalf("controller_queue_wait_seconds.evidence_status = %q, want complete", cqw.EvidenceStatus)
		}
		assertIntPtr(t, "cqw.sample_count", cqw.SampleCount, 5)
		assertIntPtr(t, "cqw.in_progress_count", cqw.InProgressCount, 1)
		if cqw.IgnoredInvalidIntervals != 1 {
			t.Fatalf("cqw.ignored_invalid_intervals = %d, want 1", cqw.IgnoredInvalidIntervals)
		}
		assertFloatPtr(t, "cqw.median_seconds", cqw.MedianSeconds, 300)
		assertFloatPtr(t, "cqw.p95_seconds", cqw.P95Seconds, 840)
		assertFloatPtr(t, "cqw.max_seconds", cqw.MaxSeconds, 900)
		if !slices.Contains(cqw.MissingEvidence, "controller_queue_wait:clock_skew_interval") {
			t.Fatalf("cqw.missing_evidence = %v, want controller_queue_wait:clock_skew_interval", cqw.MissingEvidence)
		}
	})

	// Legacy controller-observation-export/v1 JSON without stage_timings stays 100% valid
	// and produces indeterminate + null for controller_queue_wait_seconds.
	t.Run("legacy_controller_export_without_stage_timings", func(t *testing.T) {
		legacyJSON := `{"schema":"controller-observation-export/v1","repository":"KameronKales/planfi-cli","complete":true,"timeline_complete":true}`
		var legacyExp ControllerObservationExport
		if err := json.Unmarshal([]byte(legacyJSON), &legacyExp); err != nil {
			t.Fatalf("unmarshal legacy export: %v", err)
		}
		if legacyExp.StageTimings != nil {
			t.Fatalf("expected nil StageTimings for legacy JSON")
		}
		s3 := completeArchSnapshot(repo, winEnd)
		r3, err := EvaluateArchMetrics(s3, ArchMetricsOptions{
			Since:            winStart,
			Until:            winEnd,
			ControllerExport: &legacyExp,
		})
		if err != nil {
			t.Fatalf("EvaluateArchMetrics: %v", err)
		}
		cqw := r3.Outcomes.GateLatencyAndOverhead.ControllerQueueWaitSeconds
		if cqw.EvidenceStatus != EvidenceStatusIndeterminate {
			t.Fatalf("cqw.evidence_status = %q, want indeterminate", cqw.EvidenceStatus)
		}
		if !slices.Contains(cqw.MissingEvidence, "controller_export:stage_timings_missing") {
			t.Fatalf("cqw.missing_evidence = %v, want controller_export:stage_timings_missing", cqw.MissingEvidence)
		}
	})
}

func TestArchMetricsCompleteness(t *testing.T) {
	repo := "KameronKales/planfi-cli"
	winEnd := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	winStart := winEnd.Add(-30 * 24 * time.Hour)

	// 1. Complete empty window with complete GitContractWindow + StructuralDuplicateScan:
	//    counts are observed 0; zero-denominator rates and zero-sample quantiles are JSON null.
	t.Run("complete_empty_window_zero_vs_null", func(t *testing.T) {
		snap := completeArchSnapshot(repo, winEnd)
		rep, err := EvaluateArchMetrics(snap, ArchMetricsOptions{
			Since: winStart,
			Until: winEnd,
			GitContractWindow: &GitContractWindow{
				Schema:              FactoryGitContractWindowSchemaV1,
				ShippedAnchorSource: ShippedAnchorSourceEmptyRepo,
				CommitsAnalyzed:     0,
				CommitsTruncated:    false,
			},
			StructuralDuplicateScan: &StructuralDuplicateScan{
				Schema: FactoryStructuralDuplicateScanSchemaV1,
			},
		})
		if err != nil {
			t.Fatalf("EvaluateArchMetrics: %v", err)
		}
		if rep.EvidenceStatus != EvidenceStatusComplete {
			t.Fatalf("report.evidence_status = %q, want complete (missing=%v)", rep.EvidenceStatus, rep.MissingEvidence)
		}
		assertIntPtr(t, "post_spec.total_count", rep.Outcomes.PostSpecRedesigns.TotalCount, 0)
		if rep.Outcomes.PostSpecRedesigns.RedesignRate != nil {
			t.Fatalf("redesign_rate = %v, want nil when denominator=0", rep.Outcomes.PostSpecRedesigns.RedesignRate)
		}
		assertIntPtr(t, "superseded.superseded_slices_count", rep.Outcomes.SupersededSlices.SupersededSlicesCount, 0)
		if rep.Outcomes.SupersededSlices.SupersededRate != nil {
			t.Fatalf("superseded_rate = %v, want nil when denominator=0", rep.Outcomes.SupersededSlices.SupersededRate)
		}
		assertIntPtr(t, "contract_churn.additive_ops_count", rep.Outcomes.PublicContractChurn.AdditiveOpsCount, 0)
		if rep.Outcomes.PublicContractChurn.ContractChurnRatio != nil {
			t.Fatalf("contract_churn_ratio = %v, want nil when denominator=0", rep.Outcomes.PublicContractChurn.ContractChurnRatio)
		}
		assertIntPtr(t, "duplicate_primitives.deprecated_op_aliases_count", rep.Outcomes.DuplicatePrimitives.DeprecatedOpAliasesCount, 0)
		assertIntPtr(t, "corrective.arch_corrective_slices_count", rep.Outcomes.ArchCorrectiveWork.ArchCorrectiveSlicesCount, 0)
		if rep.Outcomes.ArchCorrectiveWork.ArchCorrectiveShare != nil || rep.Outcomes.ArchCorrectiveWork.MarkerOnlyArchCorrectiveShare != nil {
			t.Fatalf("corrective shares must be nil when denominators=0")
		}
	})

	// 2. Truncated snapshot + truncated target + truncated git commits + absent structural scan:
	//    every indeterminate numeric field MUST serialize as JSON null (never 0).
	t.Run("indeterminate_serializes_json_null_never_zero", func(t *testing.T) {
		snap := Snapshot{
			Repository: repo,
			ObservedAt: &winEnd,
			ObservationCompleteness: &SnapshotObservationCompleteness{
				Issues:       &CollectionObservationCompleteness{Complete: boolPtr(false), Truncated: boolPtr(true), PageCount: 20},
				PullRequests: &CollectionObservationCompleteness{Complete: boolPtr(true), Truncated: boolPtr(false), PageCount: 1},
			},
			Issues: []Issue{
				{
					Number: 601,
					Title:  "Issue with truncated comments",
					State:  "open",
					Observation: &TargetObservationCompleteness{
						Comments: &CollectionObservationCompleteness{Complete: boolPtr(false), Truncated: boolPtr(true)},
					},
				},
			},
		}
		rep, err := EvaluateArchMetrics(snap, ArchMetricsOptions{
			Since: winStart,
			Until: winEnd,
			GitContractWindow: &GitContractWindow{
				Schema:           FactoryGitContractWindowSchemaV1,
				CommitsAnalyzed:  2,
				CommitsTruncated: true,
				AdditiveOpsCount: 3, // must be suppressed to null when truncated!
			},
			StructuralDuplicateScan: nil,
		})
		if err != nil {
			t.Fatalf("EvaluateArchMetrics: %v", err)
		}
		if rep.EvidenceStatus != EvidenceStatusIndeterminate {
			t.Fatalf("report.evidence_status = %q, want indeterminate", rep.EvidenceStatus)
		}
		if !slices.Contains(rep.Outcomes.PublicContractChurn.MissingEvidence, "git_history:commits_truncated") {
			t.Fatalf("public_contract_churn.missing_evidence = %v, want git_history:commits_truncated", rep.Outcomes.PublicContractChurn.MissingEvidence)
		}
		assertIntPtr(t, "truncated commits_analyzed", rep.Outcomes.PublicContractChurn.CommitsAnalyzed, 2)
		if rep.Outcomes.PublicContractChurn.AdditiveOpsCount != nil || rep.Outcomes.PublicContractChurn.ContractChurnRatio != nil {
			t.Fatalf("truncated public_contract_churn must emit nil counts and ratio")
		}

		// Inspect raw JSON wire representation to prove explicit JSON null (not 0).
		raw, err := json.Marshal(rep)
		if err != nil {
			t.Fatalf("marshal report: %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal raw JSON: %v", err)
		}
		outcomes := doc["outcomes"].(map[string]any)
		checkNull := func(outcomeName, fieldName string) {
			t.Helper()
			o := outcomes[outcomeName].(map[string]any)
			val, exists := o[fieldName]
			if !exists {
				t.Fatalf("%s.%s missing from JSON", outcomeName, fieldName)
			}
			if val != nil {
				t.Fatalf("%s.%s = %v, want JSON null when indeterminate", outcomeName, fieldName, val)
			}
		}
		checkNull("post_spec_redesigns", "total_count")
		checkNull("post_spec_redesigns", "affected_issues_count")
		checkNull("post_spec_redesigns", "spec_locked_issues_denominator")
		checkNull("post_spec_redesigns", "redesign_rate")
		checkNull("superseded_slices", "superseded_slices_count")
		checkNull("superseded_slices", "superseded_prs_count")
		checkNull("superseded_slices", "superseded_rate")
		checkNull("public_contract_churn", "additive_ops_count")
		checkNull("public_contract_churn", "modified_shipped_ops_count")
		checkNull("public_contract_churn", "contract_churn_ratio")
		checkNull("duplicate_primitives", "deprecated_op_aliases_count")
		checkNull("arch_corrective_work", "arch_corrective_slices_count")
		checkNull("arch_corrective_work", "marker_only_arch_corrective_share")
		checkNull("gate_latency_and_overhead", "arch_gate_triggered_count")
	})

	// 3. Valid GitContractWindow integration (F-4 numbers: 3 additive, 1 modified, 1 deprecated, 1 mig rework -> 0.5).
	t.Run("public_contract_churn_and_duplicate_primitives_integration", func(t *testing.T) {
		snap := completeArchSnapshot(repo, winEnd)
		rep, err := EvaluateArchMetrics(snap, ArchMetricsOptions{
			Since: winStart,
			Until: winEnd,
			GitContractWindow: &GitContractWindow{
				Schema:                      FactoryGitContractWindowSchemaV1,
				ShippedAnchorRef:            "v0.1.0-rc.28",
				ShippedAnchorSHA:            "0000000000000000000000000000000000000000",
				ShippedAnchorSource:         ShippedAnchorSourceLatestReleaseTagBeforeSince,
				CommitsAnalyzed:             7,
				CommitsTruncated:            false,
				AdditiveOpsCount:            3,
				ModifiedShippedOpsCount:     1,
				DeprecatedOpsAddedCount:     1,
				MigrationReworkCommitsCount: 1,
				RenameOnlyOpsMovesCount:     1,
				ADRRevisionsCount:           2, // excluded from ratio numerator
			},
			StructuralDuplicateScan: &StructuralDuplicateScan{
				Schema:                           FactoryStructuralDuplicateScanSchemaV1,
				DeprecatedOpAliasesCount:         8,
				BannedPatternDeclarationsCount:   0,
				DuplicateOpNamesCount:            0,
				TrackedCohesionRemediationsCount: 4,
			},
		})
		if err != nil {
			t.Fatalf("EvaluateArchMetrics: %v", err)
		}
		pcc := rep.Outcomes.PublicContractChurn
		if pcc.EvidenceStatus != EvidenceStatusComplete {
			t.Fatalf("public_contract_churn.evidence_status = %q, want complete", pcc.EvidenceStatus)
		}
		assertIntPtr(t, "commits_analyzed", pcc.CommitsAnalyzed, 7)
		assertIntPtr(t, "additive_ops_count", pcc.AdditiveOpsCount, 3)
		assertIntPtr(t, "modified_shipped_ops_count", pcc.ModifiedShippedOpsCount, 1)
		assertIntPtr(t, "deprecated_ops_added_count", pcc.DeprecatedOpsAddedCount, 1)
		assertIntPtr(t, "migration_rework_commits_count", pcc.MigrationReworkCommitsCount, 1)
		assertIntPtr(t, "rename_only_ops_moves_count", pcc.RenameOnlyOpsMovesCount, 1)
		assertIntPtr(t, "adr_revisions_count", pcc.ADRRevisionsCount, 2)
		assertFloatPtr(t, "contract_churn_ratio", pcc.ContractChurnRatio, 0.5)

		dp := rep.Outcomes.DuplicatePrimitives
		if dp.EvidenceStatus != EvidenceStatusComplete {
			t.Fatalf("duplicate_primitives.evidence_status = %q, want complete", dp.EvidenceStatus)
		}
		assertIntPtr(t, "deprecated_op_aliases_count", dp.DeprecatedOpAliasesCount, 8)
		assertIntPtr(t, "banned_pattern_declarations_count", dp.BannedPatternDeclarationsCount, 0)
		assertIntPtr(t, "duplicate_op_names_count", dp.DuplicateOpNamesCount, 0)
		assertIntPtr(t, "tracked_cohesion_remediations_count", dp.TrackedCohesionRemediationsCount, 4)
	})
}

func TestArchMetricsReadOnly(t *testing.T) {
	repo := "KameronKales/planfi-cli"
	winEnd := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	winStart := winEnd.Add(-30 * 24 * time.Hour)
	base := winStart.Add(24 * time.Hour)
	closedAt := base.Add(24 * time.Hour)

	// 1. Static purity check: arch_metrics.go must never import os, os/exec, net, net/http,
	//    or call time.Now() (INV-0003-01).
	t.Run("static_pure_no_io_or_wall_clock", func(t *testing.T) {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "arch_metrics.go", nil, 0)
		if err != nil {
			t.Fatalf("parse arch_metrics.go: %v", err)
		}
		forbiddenImports := map[string]bool{
			"os":       true,
			"os/exec":  true,
			"net":      true,
			"net/http": true,
			"io/fs":    true,
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if forbiddenImports[p] {
				t.Fatalf("arch_metrics.go must not import %q (INV-0003-01 purity violation)", p)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" && sel.Sel.Name == "Now" {
				t.Fatalf("arch_metrics.go must not call time.Now() (INV-0003-01 purity violation)")
			}
			return true
		})
	})

	// 2. Snapshot immutability + determinism under shuffled input ordering.
	t.Run("immutable_and_deterministic", func(t *testing.T) {
		snap := completeArchSnapshot(repo, winEnd)
		snap.Issues = []Issue{
			{Number: 20, Title: "Slice B", State: "closed", Labels: []string{LabelTypeSlice}, CreatedAt: base, ClosedAt: &closedAt},
			{Number: 10, Title: "Slice A", State: "closed", Labels: []string{LabelTypeSlice}, CreatedAt: base, ClosedAt: &closedAt},
		}
		snap.PullRequests = []PullRequest{
			{Number: 200, Repository: repo, BaseRepoFullName: repo, HeadRepoFullName: repo, State: "closed", Merged: true, Body: "Closes #20", MergedAt: &closedAt, ClosedAt: &closedAt},
			{Number: 100, Repository: repo, BaseRepoFullName: repo, HeadRepoFullName: repo, State: "closed", Merged: false, Body: "Closes #10", ClosedAt: &closedAt},
		}
		beforeJSON, _ := json.Marshal(snap)

		rep1, err := EvaluateArchMetrics(snap, ArchMetricsOptions{Since: winStart, Until: winEnd})
		if err != nil {
			t.Fatalf("EvaluateArchMetrics(1): %v", err)
		}
		if !rep1.DryRun {
			t.Fatalf("report.DryRun = false, want true")
		}
		if rep1.Schema != FactoryArchMetricsSchemaV1 {
			t.Fatalf("report.Schema = %q, want %q", rep1.Schema, FactoryArchMetricsSchemaV1)
		}

		afterJSON, _ := json.Marshal(snap)
		if !bytes.Equal(beforeJSON, afterJSON) {
			t.Fatalf("EvaluateArchMetrics mutated input Snapshot")
		}

		// Reverse input order and assert byte-identical JSON output.
		snapRev := snap
		snapRev.Issues = []Issue{snap.Issues[1], snap.Issues[0]}
		snapRev.PullRequests = []PullRequest{snap.PullRequests[1], snap.PullRequests[0]}
		rep2, err := EvaluateArchMetrics(snapRev, ArchMetricsOptions{Since: winStart, Until: winEnd})
		if err != nil {
			t.Fatalf("EvaluateArchMetrics(2): %v", err)
		}
		b1, _ := json.Marshal(rep1)
		b2, _ := json.Marshal(rep2)
		if !bytes.Equal(b1, b2) {
			t.Fatalf("EvaluateArchMetrics not deterministic across input orderings:\n1: %s\n2: %s", b1, b2)
		}
	})

	// 3. Verify ADR-0003 is committed with LF endings, no BOM, parsed invariants
	//    INV-0003-01..07, indexed in docs/adr/README.md, and listed in release-files.txt.
	t.Run("adr_0003_committed_indexed_and_manifested", func(t *testing.T) {
		repoRoot := filepath.Join("..", "..")
		adrRel := filepath.Join("docs", "adr", "0003-architectural-rework-and-contract-churn-metrics.md")
		adrRaw, err := os.ReadFile(filepath.Join(repoRoot, adrRel))
		if err != nil {
			t.Fatalf("read %s: %v", adrRel, err)
		}
		if bytes.HasPrefix(adrRaw, []byte{0xEF, 0xBB, 0xBF}) {
			t.Fatalf("%s must not contain UTF-8 BOM", adrRel)
		}
		if bytes.Contains(adrRaw, []byte("\r\n")) {
			t.Fatalf("%s must use LF line endings", adrRel)
		}
		meta := ParseADRMetadata("ADR-0003", string(adrRaw))
		if meta.ADRID != "ADR-0003" {
			t.Fatalf("ADR-ID = %q, want ADR-0003", meta.ADRID)
		}
		if len(meta.Invariants) != 7 {
			t.Fatalf("ADR-0003 invariants = %v, want 7 (INV-0003-01..07)", meta.Invariants)
		}

		readmeRaw, err := os.ReadFile(filepath.Join(repoRoot, "docs", "adr", "README.md"))
		if err != nil {
			t.Fatalf("read docs/adr/README.md: %v", err)
		}
		if !strings.Contains(string(readmeRaw), "0003-architectural-rework-and-contract-churn-metrics.md") {
			t.Fatalf("docs/adr/README.md missing ADR-0003 entry")
		}

		manifestRaw, err := os.ReadFile(filepath.Join(repoRoot, "release-files.txt"))
		if err != nil {
			t.Fatalf("read release-files.txt: %v", err)
		}
		if !strings.Contains(string(manifestRaw), "docs/adr/0003-architectural-rework-and-contract-churn-metrics.md") {
			t.Fatalf("release-files.txt missing ADR-0003 entry")
		}
	})

	// 4. Reject invalid window options cleanly without falling back to time.Now().
	t.Run("invalid_window_options_rejected", func(t *testing.T) {
		snap := completeArchSnapshot(repo, winEnd)
		if _, err := EvaluateArchMetrics(snap, ArchMetricsOptions{Since: winEnd, Until: winStart}); err == nil {
			t.Fatalf("expected error when Since > Until")
		}
		if _, err := EvaluateArchMetrics(snap, ArchMetricsOptions{WindowDays: 400}); err == nil {
			t.Fatalf("expected error when WindowDays > 365")
		}
		noTSSnap := Snapshot{Repository: repo}
		if _, err := EvaluateArchMetrics(noTSSnap, ArchMetricsOptions{}); err == nil {
			t.Fatalf("expected error when snapshot and options both omit window timestamps")
		}
	})
}
