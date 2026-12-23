package factorycontrol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func authorityIntPtr(v int) *int              { return &v }
func authorityBoolPtr(v bool) *bool           { return &v }
func authorityTimePtr(v time.Time) *time.Time { return &v }

func mustCanonicalJSON(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	return parsed
}

func TestEscalationAuthority(t *testing.T) {
	t.Run("reset", func(t *testing.T) {
		testAuthorityResetCommandParser(t)
		testAuthorityResetCASAndDeduplication(t)
		testAuthorityResetSimultaneousPRsAndPRLess(t)
		testAuthorityResetHoldInstanceBindingAndSuccessiveHolds(t)
		testAuthorityResetHistoryAndLatePreDecisionEvidence(t)
		testAuthorityResetDelayedReconciliationPreservesPostDecisionEvidence(t)
		testAuthorityResetScopedReceiptsAndVerbatimHistory(t)
		testAuthorityResetIncompleteEvidenceHold(t)
		testAuthorityResetPersistentHoldAuthority(t)
		testAuthorityResetGoldenFixture(t)
	})

	t.Run("adjudication", func(t *testing.T) {
		testAuthorityAdjudicationEvidenceDigest(t)
		testAuthorityAdjudicationVerdictsAndSharedLogin(t)
		testAuthorityAdjudicationRejections(t)
		testAuthorityAdjudicationCompleteCurrentCoordinates(t)
		testAuthorityAdjudicationBuilderPrincipalIndependence(t)
		testAuthorityAdjudicationPersistentHoldsAndIncomplete(t)
		testAuthorityAdjudicationMergedContractCompatibility(t)
		testAuthorityAdjudicationGoldenFixture(t)
	})
}

func testAuthorityResetCommandParser(t *testing.T) {
	t.Helper()
	head := "c96390745e24f6b73017496007855cdfa0f287b2"

	// Valid PR-targeted command (order-independent key=value tokens, uppercase SHA normalized).
	cmd, err := ParseOperatorResumeCommand("  /resume issue=1040 pr=1050 epoch=0 head=C96390745E24F6B73017496007855CDFA0F287B2  ")
	if err != nil {
		t.Fatalf("expected valid PR-targeted /resume, got err: %v", err)
	}
	if cmd.Schema != SchemaOperatorResumeCommandV1 || cmd.Issue != 1040 || cmd.PR == nil || *cmd.PR != 1050 || cmd.PRLess || cmd.Epoch == nil || *cmd.Epoch != 0 || cmd.HeadSHA != head {
		t.Fatalf("unexpected parsed command: %+v", cmd)
	}
	if got := FormatOperatorResumeCommand(cmd); got != "/resume issue=1040 pr=1050 epoch=0 head="+head {
		t.Fatalf("unexpected formatted command: %q", got)
	}

	// Valid PR-less command without optional epoch and with optional epoch.
	prLess, err := ParseOperatorResumeCommand("/resume issue=1043 pr=none head=none")
	if err != nil {
		t.Fatalf("expected valid PR-less /resume, got err: %v", err)
	}
	if !prLess.PRLess || prLess.PR != nil || prLess.Epoch != nil || prLess.HeadSHA != "" {
		t.Fatalf("unexpected PR-less command: %+v", prLess)
	}
	prLessEpoch, err := ParseOperatorResumeCommand("/resume issue=1043 pr=none epoch=2 head=none")
	if err != nil {
		t.Fatalf("expected valid PR-less /resume with epoch, got err: %v", err)
	}
	if !prLessEpoch.PRLess || prLessEpoch.Epoch == nil || *prLessEpoch.Epoch != 2 {
		t.Fatalf("unexpected PR-less command with epoch: %+v", prLessEpoch)
	}

	invalidCases := []struct {
		name string
		body string
		code string
	}{
		{"empty", "   ", "empty_command"},
		{"hold_command", "/hold issue=1040 reason=audit", "hold_text_rejected"},
		{"hold_prose", "Hold this issue until tomorrow", "hold_text_rejected"},
		{"human_decision_heading", "## Human decision\n/resume issue=1040 pr=1050 epoch=0 head=" + head, "free_form_human_decision_rejected"},
		{"multiline_prose", "Approved retry\n/resume issue=1040 pr=1050 epoch=0 head=" + head, "non_standalone_command"},
		{"quoted_command", "> /resume issue=1040 pr=1050 epoch=0 head=" + head, "non_standalone_command"},
		{"fenced_command", "```/resume issue=1040 pr=1050 epoch=0 head=" + head + "```", "non_standalone_command"},
		{"short_sha_prefix", "/resume issue=1040 pr=1050 epoch=0 head=c9639074", "invalid_head_sha"},
		{"missing_epoch_on_pr", "/resume issue=1040 pr=1050 head=" + head, "missing_required_field"},
		{"pr_none_with_sha", "/resume issue=1040 pr=none head=" + head, "mismatched_pr_none_head"},
		{"pr_num_with_head_none", "/resume issue=1040 pr=1050 epoch=0 head=none", "mismatched_pr_none_head"},
		{"duplicate_key", "/resume issue=1040 issue=1040 pr=1050 epoch=0 head=" + head, "duplicate_command_key"},
		{"unknown_key", "/resume issue=1040 pr=1050 epoch=0 head=" + head + " force=true", "unknown_command_key"},
		{"negative_epoch", "/resume issue=1040 pr=1050 epoch=-1 head=" + head, "invalid_epoch"},
		{"zero_issue", "/resume issue=0 pr=1050 epoch=0 head=" + head, "invalid_issue_number"},
		{"zero_pr", "/resume issue=1040 pr=0 epoch=0 head=" + head, "invalid_pr_target"},
	}

	for _, tc := range invalidCases {
		_, err := ParseOperatorResumeCommand(tc.body)
		if err == nil {
			t.Fatalf("case %s: expected error, got nil", tc.name)
		}
		pe, ok := err.(*OperatorResumeParseError)
		if !ok || pe.Code != tc.code {
			t.Fatalf("case %s: expected code %q, got %v", tc.name, tc.code, err)
		}
	}
}

func testAuthorityResetCASAndDeduplication(t *testing.T) {
	t.Helper()
	head := "c96390745e24f6b73017496007855cdfa0f287b2"
	t0 := time.Date(2026, 12, 23, 10, 10, 21, 0, time.UTC)
	updatedAt := t0.Add(30 * time.Second)

	baseInput := func(unlabelAt time.Time) AuthorityResetInput {
		return AuthorityResetInput{
			Repository: "sample/factory",
			Issue:      1040,
			Targets: []AuthorityEpochTargetState{
				{
					Repository:          "sample/factory",
					Issue:               1040,
					PR:                  authorityIntPtr(1050),
					EpochKnown:          true,
					Epoch:               0,
					ActiveHold:          true,
					HoldKind:            AuthorityHoldKindReviewBounce,
					ActiveHoldStartedAt: authorityTimePtr(t0.Add(-10 * time.Minute)),
					CurrentHeadSHA:      head,
					PendingReviews: []AuthorityReviewEvidence{
						{ReviewID: 6474359845, HeadSHA: head, CreatedAt: t0.Add(-11 * time.Minute)},
					},
					PendingCIAttemptEvidence: []AuthorityCIAttemptEvidence{
						{WorkflowRunID: 900101, RunAttempt: 1, HeadSHA: head, SourceTime: t0.Add(-10*time.Minute - 30*time.Second)},
					},
					PendingReviewIDs:  []int64{6474359845},
					PendingCIAttempts: []AuthorityCIAttempt{{WorkflowRunID: 900101, RunAttempt: 1}},
				},
			},
			Comments: []AuthorityCommentObservation{
				{
					CommentID:         800001,
					Repository:        "sample/factory",
					Issue:             1040,
					ActorID:           "actor:owner-alice",
					Author:            "maintainer-alice",
					AuthorAssociation: "OWNER",
					Body:              "/resume issue=1040 pr=1050 epoch=0 head=" + head,
					CreatedAt:         t0,
					Authenticated:     true,
				},
			},
			UnlabelEvents: []AuthorityLabelEvent{
				{
					Event:            "unlabeled",
					Label:            "needs-human",
					Actor:            "maintainer-alice",
					ActorAssociation: "OWNER",
					CreatedAt:        unlabelAt,
				},
			},
			Export: &AuthorityObservationExport{
				Schema:                 SchemaControllerObservationExportV1,
				Repository:             "sample/factory",
				Complete:               true,
				ReceiptHistoryComplete: true,
				TimelineComplete:       true,
				AuthorizedActors: []AuthorityActorPermission{
					{
						ActorID:        "actor:owner-alice",
						Login:          "maintainer-alice",
						Association:    "OWNER",
						CanResumeRetry: true,
					},
				},
			},
		}
	}

	// Arrival order A (comment before unlabel) and B (unlabel before comment) must yield identical single reset.
	resA := ResolveHumanRetryReset(baseInput(t0.Add(19 * time.Second)))
	resB := ResolveHumanRetryReset(baseInput(t0.Add(-15 * time.Second)))
	if resA.ResetCount != 1 || resB.ResetCount != 1 {
		t.Fatalf("expected exactly 1 reset in both arrival orders, got A=%d B=%d", resA.ResetCount, resB.ResetCount)
	}
	if !reflect.DeepEqual(mustCanonicalJSON(t, resA), mustCanonicalJSON(t, resB)) {
		t.Fatalf("comment+unlabel arrival order produced different outputs:\nA=%+v\nB=%+v", resA, resB)
	}
	if resA.ReviewWaived {
		t.Fatalf("review_waived must always be false")
	}

	// Duplicate comment ID in the same batch + second command with stale epoch=0 -> zero extra reset.
	dupIn := baseInput(t0.Add(10 * time.Second))
	dupIn.Comments = append(dupIn.Comments,
		dupIn.Comments[0], // duplicate comment ID
		AuthorityCommentObservation{
			CommentID:         800002,
			Repository:        "sample/factory",
			Issue:             1040,
			ActorID:           "actor:owner-alice",
			Author:            "maintainer-alice",
			AuthorAssociation: "OWNER",
			Body:              "/resume issue=1040 pr=1050 epoch=0 head=" + head,
			CreatedAt:         t0.Add(5 * time.Second),
			Authenticated:     true,
		},
	)
	dupRes := ResolveHumanRetryReset(dupIn)
	if dupRes.ResetCount != 1 {
		t.Fatalf("expected exactly 1 reset on duplicate/stale CAS batch, got %d", dupRes.ResetCount)
	}
	if len(dupRes.RejectedCommands) != 2 || dupRes.RejectedCommands[0].ReasonCode != "duplicate_comment_id_replayed" {
		t.Fatalf("expected duplicate_comment_id_replayed first, got %+v", dupRes.RejectedCommands)
	}

	// UpdatedAt > CreatedAt marks comment edited -> rejected with zero reset.
	editedIn := baseInput(t0.Add(10 * time.Second))
	editedIn.Comments[0].UpdatedAt = &updatedAt
	editedRes := ResolveHumanRetryReset(editedIn)
	if editedRes.ResetCount != 0 || editedRes.ReasonCode != "edited_command_rejected" {
		t.Fatalf("expected edited_command_rejected with 0 resets, got %+v", editedRes)
	}

	// Unauthenticated comment (even from an authorized login string) -> rejected.
	unauthIn := baseInput(t0.Add(10 * time.Second))
	unauthIn.Comments[0].Authenticated = false
	unauthRes := ResolveHumanRetryReset(unauthIn)
	if unauthRes.ResetCount != 0 || unauthRes.ReasonCode != "unauthenticated_comment_rejected" {
		t.Fatalf("expected unauthenticated_comment_rejected, got %+v", unauthRes)
	}

	// Conflicting ActorID vs Login -> rejected.
	conflictActorIn := baseInput(t0.Add(10 * time.Second))
	conflictActorIn.Comments[0].Author = "spoofed-login"
	conflictActorRes := ResolveHumanRetryReset(conflictActorIn)
	if conflictActorRes.ResetCount != 0 || conflictActorRes.ReasonCode != "untrusted_or_unauthorized_actor" {
		t.Fatalf("expected untrusted_or_unauthorized_actor on conflicting login, got %+v", conflictActorRes)
	}
}

func testAuthorityResetSimultaneousPRsAndPRLess(t *testing.T) {
	t.Helper()
	headA := "c96390745e24f6b73017496007855cdfa0f287b2"
	headB := "e4966d9d8a4194585379dde1da73e98f26d87bd5"
	t0 := time.Date(2026, 12, 23, 10, 10, 21, 0, time.UTC)

	// Simultaneous open PRs: advance ONLY PR 1050, leave PR 1051 untouched.
	in := AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1040,
		Targets: []AuthorityEpochTargetState{
			{
				Repository:          "sample/factory",
				Issue:               1040,
				PR:                  authorityIntPtr(1050),
				EpochKnown:          true,
				Epoch:               0,
				ActiveHold:          true,
				HoldKind:            AuthorityHoldKindReviewBounce,
				ActiveHoldStartedAt: authorityTimePtr(t0.Add(-10 * time.Minute)),
				CurrentHeadSHA:      headA,
				PendingReviews: []AuthorityReviewEvidence{
					{ReviewID: 101, HeadSHA: headA, CreatedAt: t0.Add(-11 * time.Minute)},
				},
				PendingReviewIDs: []int64{101},
			},
			{
				Repository:          "sample/factory",
				Issue:               1040,
				PR:                  authorityIntPtr(1051),
				EpochKnown:          true,
				Epoch:               0,
				ActiveHold:          true,
				HoldKind:            AuthorityHoldKindReviewBounce,
				ActiveHoldStartedAt: authorityTimePtr(t0.Add(-10 * time.Minute)),
				CurrentHeadSHA:      headB,
				PendingReviews: []AuthorityReviewEvidence{
					{ReviewID: 202, HeadSHA: headB, CreatedAt: t0.Add(-11 * time.Minute)},
				},
				PendingReviewIDs: []int64{202},
			},
		},
		Comments: []AuthorityCommentObservation{
			{
				CommentID:         901,
				Repository:        "sample/factory",
				Issue:             1040,
				ActorID:           "actor:owner-alice",
				Author:            "maintainer-alice",
				AuthorAssociation: "OWNER",
				Body:              "/resume issue=1040 pr=1050 epoch=0 head=" + headA,
				CreatedAt:         t0,
				Authenticated:     true,
			},
		},
		Export: &AuthorityObservationExport{
			Schema:                 SchemaControllerObservationExportV1,
			Repository:             "sample/factory",
			Complete:               true,
			ReceiptHistoryComplete: true,
			TimelineComplete:       true,
			AuthorizedActors: []AuthorityActorPermission{
				{ActorID: "actor:owner-alice", Login: "maintainer-alice", Association: "OWNER", CanResumeRetry: true},
			},
		},
	}

	res := ResolveHumanRetryReset(in)
	if res.ResetCount != 1 {
		t.Fatalf("expected 1 reset, got %d", res.ResetCount)
	}
	if res.Targets[0].Epoch != 1 || res.Targets[0].ActiveHold {
		t.Fatalf("expected PR 1050 epoch=1 active_hold=false, got %+v", res.Targets[0])
	}
	if res.Targets[1].Epoch != 0 || !res.Targets[1].ActiveHold {
		t.Fatalf("expected PR 1051 untouched at epoch=0 active_hold=true, got %+v", res.Targets[1])
	}

	// PR-less command rejected when an open PR exists for the issue.
	prLessRejectIn := in
	prLessRejectIn.Targets = append([]AuthorityEpochTargetState{
		{
			Repository:     "sample/factory",
			Issue:          1040,
			PR:             nil,
			PRLess:         true,
			ProvablyPRLess: authorityBoolPtr(false),
			OpenPRNumbers:  []int{1050, 1051},
			EpochKnown:     true,
			Epoch:          0,
			ActiveHold:     true,
			HoldKind:       AuthorityHoldKindPRLessImplementation,
		},
	}, in.Targets...)
	prLessRejectIn.Comments = []AuthorityCommentObservation{
		{
			CommentID:         902,
			Repository:        "sample/factory",
			Issue:             1040,
			ActorID:           "actor:owner-alice",
			Author:            "maintainer-alice",
			AuthorAssociation: "OWNER",
			Body:              "/resume issue=1040 pr=none head=none",
			CreatedAt:         t0,
			Authenticated:     true,
		},
	}
	prLessRejectRes := ResolveHumanRetryReset(prLessRejectIn)
	if prLessRejectRes.ResetCount != 0 || prLessRejectRes.ReasonCode != "pr_less_target_rejected_open_pr_exists" {
		t.Fatalf("expected pr_less_target_rejected_open_pr_exists, got %+v", prLessRejectRes)
	}

	// PR-less command with missing proof (ProvablyPRLess == nil) -> hold_incomplete.
	prLessMissingProof := AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1043,
		Targets: []AuthorityEpochTargetState{
			{
				Repository:     "sample/factory",
				Issue:          1043,
				PR:             nil,
				PRLess:         true,
				ProvablyPRLess: nil,
				EpochKnown:     true,
				Epoch:          0,
				ActiveHold:     true,
				HoldKind:       AuthorityHoldKindPRLessImplementation,
			},
		},
		Comments: []AuthorityCommentObservation{
			{
				CommentID:         903,
				Repository:        "sample/factory",
				Issue:             1043,
				ActorID:           "actor:owner-alice",
				Author:            "maintainer-alice",
				AuthorAssociation: "OWNER",
				Body:              "/resume issue=1043 pr=none head=none",
				CreatedAt:         t0,
				Authenticated:     true,
			},
		},
		Export: in.Export,
	}
	missingProofRes := ResolveHumanRetryReset(prLessMissingProof)
	if missingProofRes.RoutingAction != AuthorityActionHoldIncomplete || missingProofRes.EvidenceStatus != "indeterminate" {
		t.Fatalf("expected hold_incomplete when ProvablyPRLess is nil, got %+v", missingProofRes)
	}
}

func testAuthorityResetHistoryAndLatePreDecisionEvidence(t *testing.T) {
	t.Helper()
	head := "c96390745e24f6b73017496007855cdfa0f287b2"
	resetAt := time.Date(2026, 12, 23, 10, 10, 21, 0, time.UTC)

	priorHistory := AuthorityEpochHistoryEntry{
		FromEpoch:              0,
		ToEpoch:                1,
		CommentID:              700001,
		ActorID:                "actor:owner-alice",
		Author:                 "maintainer-alice",
		AuthorAssociation:      "OWNER",
		SourceTime:             resetAt.Add(-2 * time.Hour),
		ExpectedHeadSHA:        "1111111111111111111111111111111111111111",
		HoldKindResolved:       AuthorityHoldKindReviewBounce,
		AcknowledgedReviewIDs:  []int64{5001},
		AcknowledgedCIAttempts: []AuthorityCIAttempt{{WorkflowRunID: 8001, RunAttempt: 1}},
	}

	in := AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1040,
		Targets: []AuthorityEpochTargetState{
			{
				Repository:          "sample/factory",
				Issue:               1040,
				PR:                  authorityIntPtr(1050),
				EpochKnown:          true,
				Epoch:               1,
				EpochStartedAt:      &priorHistory.SourceTime,
				ActiveHold:          true,
				HoldKind:            AuthorityHoldKindReviewBounce,
				ActiveHoldStartedAt: authorityTimePtr(resetAt.Add(-15 * time.Minute)),
				CurrentHeadSHA:      head,
				PendingReviews: []AuthorityReviewEvidence{
					{ReviewID: 6001, HeadSHA: head, CreatedAt: resetAt.Add(-10 * time.Minute)},
				},
				PendingCIAttemptEvidence: []AuthorityCIAttemptEvidence{
					{WorkflowRunID: 9001, RunAttempt: 1, HeadSHA: head, SourceTime: resetAt.Add(-5 * time.Minute)},
				},
				PendingReviewIDs:       []int64{6001},
				PendingCIAttempts:      []AuthorityCIAttempt{{WorkflowRunID: 9001, RunAttempt: 1}},
				AcknowledgedReviewIDs:  []int64{5001},
				AcknowledgedCIAttempts: []AuthorityCIAttempt{{WorkflowRunID: 8001, RunAttempt: 1}},
				AppliedCommentIDs:      []int64{700001},
				History:                []AuthorityEpochHistoryEntry{priorHistory},
			},
		},
		Comments: []AuthorityCommentObservation{
			{
				CommentID:         700002,
				Repository:        "sample/factory",
				Issue:             1040,
				ActorID:           "actor:owner-alice",
				Author:            "maintainer-alice",
				AuthorAssociation: "OWNER",
				Body:              "/resume issue=1040 pr=1050 epoch=1 head=" + head,
				CreatedAt:         resetAt,
				Authenticated:     true,
			},
		},
		Export: &AuthorityObservationExport{
			Schema:                 SchemaControllerObservationExportV1,
			Repository:             "sample/factory",
			Complete:               true,
			ReceiptHistoryComplete: true,
			TimelineComplete:       true,
			AuthorizedActors: []AuthorityActorPermission{
				{ActorID: "actor:owner-alice", Login: "maintainer-alice", Association: "OWNER", CanResumeRetry: true},
			},
		},
	}

	res := ResolveHumanRetryReset(in)
	if res.ResetCount != 1 {
		t.Fatalf("expected 1 reset, got %d", res.ResetCount)
	}
	target := res.Targets[0]
	if target.Epoch != 2 || len(target.History) != 2 {
		t.Fatalf("expected epoch=2 and history len=2, got epoch=%d len=%d", target.Epoch, len(target.History))
	}
	if !reflect.DeepEqual(target.History[0], priorHistory) {
		t.Fatalf("prior history entry was mutated:\ngot:  %+v\nwant: %+v", target.History[0], priorHistory)
	}

	// Simulate restart via JSON round-trip and deliver late pre-decision review & CI events
	// (including one unacknowledged pre-decision ID created before resetAt, delivered late after restart).
	rawTarget, err := json.Marshal(target)
	if err != nil {
		t.Fatalf("marshal target: %v", err)
	}
	var reloaded AuthorityEpochTargetState
	if err := json.Unmarshal(rawTarget, &reloaded); err != nil {
		t.Fatalf("unmarshal target: %v", err)
	}

	filtered := FilterPostResetEvidence(
		reloaded,
		[]AuthorityReviewEvidence{
			{ReviewID: 6001, HeadSHA: head, CreatedAt: resetAt.Add(-10 * time.Minute)}, // explicitly acknowledged
			{ReviewID: 6002, HeadSHA: head, CreatedAt: resetAt.Add(-1 * time.Minute)},  // late-delivered pre-decision!
			{ReviewID: 6003, HeadSHA: head, CreatedAt: resetAt.Add(2 * time.Minute)},   // genuine post-decision
		},
		[]AuthorityCIAttemptEvidence{
			{WorkflowRunID: 9001, RunAttempt: 1, HeadSHA: head, SourceTime: resetAt.Add(-5 * time.Minute)}, // acknowledged
			{WorkflowRunID: 9002, RunAttempt: 1, HeadSHA: head, SourceTime: resetAt},                       // exact boundary (pre-decision)
			{WorkflowRunID: 9003, RunAttempt: 1, HeadSHA: head, SourceTime: resetAt.Add(3 * time.Minute)},  // post-decision
		},
	)
	if filtered.EvidenceStatus != "complete" {
		t.Fatalf("expected complete filter status, got %+v", filtered)
	}
	if len(filtered.ActiveReviews) != 1 || filtered.ActiveReviews[0].ReviewID != 6003 {
		t.Fatalf("expected only post-decision review 6003 active, got %+v", filtered.ActiveReviews)
	}
	if !reflect.DeepEqual(filtered.ExcludedReviewIDs, []int64{6001, 6002}) {
		t.Fatalf("expected pre-decision reviews [6001, 6002] excluded, got %+v", filtered.ExcludedReviewIDs)
	}
	if len(filtered.ActiveCIAttempts) != 1 || filtered.ActiveCIAttempts[0].WorkflowRunID != 9003 {
		t.Fatalf("expected only post-decision CI attempt 9003 active, got %+v", filtered.ActiveCIAttempts)
	}
	if len(filtered.ExcludedCIAttempts) != 2 {
		t.Fatalf("expected 2 pre-decision CI attempts excluded, got %+v", filtered.ExcludedCIAttempts)
	}

	// Missing source timestamp on post-reset evidence fails closed as hold_incomplete.
	missingTS := FilterPostResetEvidence(
		reloaded,
		[]AuthorityReviewEvidence{{ReviewID: 6009, HeadSHA: head}},
		nil,
	)
	if missingTS.RoutingAction != AuthorityActionHoldIncomplete || missingTS.EvidenceStatus != "indeterminate" {
		t.Fatalf("expected hold_incomplete for missing review timestamp, got %+v", missingTS)
	}
}

func testAuthorityResetIncompleteEvidenceHold(t *testing.T) {
	t.Helper()
	head := "c96390745e24f6b73017496007855cdfa0f287b2"
	t0 := time.Date(2026, 12, 23, 10, 10, 21, 0, time.UTC)

	// Nil export -> hold_incomplete.
	nilExportRes := ResolveHumanRetryReset(AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1040,
		Targets: []AuthorityEpochTargetState{
			{Repository: "sample/factory", Issue: 1040, PR: authorityIntPtr(1050), EpochKnown: true, Epoch: 0, ActiveHold: true, CurrentHeadSHA: head},
		},
	})
	if nilExportRes.RoutingAction != AuthorityActionHoldIncomplete || nilExportRes.EvidenceStatus != "indeterminate" {
		t.Fatalf("expected hold_incomplete for nil export, got %+v", nilExportRes)
	}

	// Timeline incomplete -> hold_incomplete.
	incompleteTimeline := ResolveHumanRetryReset(AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1040,
		Targets: []AuthorityEpochTargetState{
			{Repository: "sample/factory", Issue: 1040, PR: authorityIntPtr(1050), EpochKnown: true, Epoch: 0, ActiveHold: true, CurrentHeadSHA: head},
		},
		Export: &AuthorityObservationExport{
			Schema:                 SchemaControllerObservationExportV1,
			Repository:             "sample/factory",
			Complete:               true,
			ReceiptHistoryComplete: true,
			TimelineComplete:       false,
		},
	})
	if incompleteTimeline.RoutingAction != AuthorityActionHoldIncomplete {
		t.Fatalf("expected hold_incomplete when timeline incomplete, got %+v", incompleteTimeline)
	}

	// Receipt claims ToEpoch=2 while target only shows Epoch=0 -> inconsistent durable state -> hold_incomplete.
	inconsistentReceipt := ResolveHumanRetryReset(AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1040,
		Targets: []AuthorityEpochTargetState{
			{Repository: "sample/factory", Issue: 1040, PR: authorityIntPtr(1050), EpochKnown: true, Epoch: 0, ActiveHold: true, CurrentHeadSHA: head},
		},
		AppliedReceipts: []AuthorityResetReceipt{
			{
				Repository: "sample/factory",
				Issue:      1040,
				PR:         authorityIntPtr(1050),
				FromEpoch:  1,
				ToEpoch:    2,
				CommentID:  999001,
				SourceTime: t0,
			},
		},
		Export: &AuthorityObservationExport{
			Schema:                 SchemaControllerObservationExportV1,
			Repository:             "sample/factory",
			Complete:               true,
			ReceiptHistoryComplete: true,
			TimelineComplete:       true,
		},
	})
	if inconsistentReceipt.RoutingAction != AuthorityActionHoldIncomplete {
		t.Fatalf("expected hold_incomplete on inconsistent durable receipt, got %+v", inconsistentReceipt)
	}
}

func testAuthorityResetPersistentHoldAuthority(t *testing.T) {
	t.Helper()
	head := "c96390745e24f6b73017496007855cdfa0f287b2"
	t0 := time.Date(2026, 12, 23, 10, 10, 21, 0, time.UTC)

	makeIn := func(holdKind string, canFin, canSec bool) AuthorityResetInput {
		return AuthorityResetInput{
			Repository: "sample/factory",
			Issue:      1040,
			Targets: []AuthorityEpochTargetState{
				{
					Repository:          "sample/factory",
					Issue:               1040,
					PR:                  authorityIntPtr(1050),
					EpochKnown:          true,
					Epoch:               0,
					ActiveHold:          true,
					HoldKind:            holdKind,
					ActiveHoldStartedAt: authorityTimePtr(t0.Add(-5 * time.Minute)),
					CurrentHeadSHA:      head,
				},
			},
			Comments: []AuthorityCommentObservation{
				{
					CommentID:         810001,
					Repository:        "sample/factory",
					Issue:             1040,
					ActorID:           "actor:collab-carol",
					Author:            "collab-carol",
					AuthorAssociation: "COLLABORATOR",
					Body:              "/resume issue=1040 pr=1050 epoch=0 head=" + head,
					CreatedAt:         t0,
					Authenticated:     true,
				},
			},
			Export: &AuthorityObservationExport{
				Schema:                 SchemaControllerObservationExportV1,
				Repository:             "sample/factory",
				Complete:               true,
				ReceiptHistoryComplete: true,
				TimelineComplete:       true,
				AuthorizedActors: []AuthorityActorPermission{
					{
						ActorID:                 "actor:collab-carol",
						Login:                   "collab-carol",
						Association:             "COLLABORATOR",
						CanResumeRetry:          true,
						CanResolveFinancialHold: canFin,
						CanResolveSecurityHold:  canSec,
					},
				},
			},
		}
	}

	finDenied := ResolveHumanRetryReset(makeIn(AuthorityHoldKindFinancialAmbiguity, false, false))
	if finDenied.ResetCount != 0 || finDenied.ReasonCode != "insufficient_financial_hold_authority" || !finDenied.Targets[0].ActiveHold {
		t.Fatalf("expected financial hold preserved when actor lacks authority, got %+v", finDenied)
	}
	secDenied := ResolveHumanRetryReset(makeIn(AuthorityHoldKindSecurityGate, true, false))
	if secDenied.ResetCount != 0 || secDenied.ReasonCode != "insufficient_security_hold_authority" || !secDenied.Targets[0].ActiveHold {
		t.Fatalf("expected security hold preserved when actor lacks authority, got %+v", secDenied)
	}
	finAllowed := ResolveHumanRetryReset(makeIn(AuthorityHoldKindFinancialAmbiguity, true, false))
	if finAllowed.ResetCount != 1 || finAllowed.Targets[0].ActiveHold || finAllowed.Targets[0].Epoch != 1 {
		t.Fatalf("expected authorized governing human to resolve financial hold, got %+v", finAllowed)
	}
}

func testAuthorityResetGoldenFixture(t *testing.T) {
	t.Helper()
	type resetCaseInput struct {
		Name  string              `json:"name"`
		Input AuthorityResetInput `json:"input"`
	}
	type resetInputFile struct {
		Schema string           `json:"schema"`
		Cases  []resetCaseInput `json:"cases"`
	}
	type resetCaseExpected struct {
		Name     string `json:"name"`
		Expected any    `json:"expected"`
	}
	type resetExpectedFile struct {
		Schema string              `json:"schema"`
		Cases  []resetCaseExpected `json:"cases"`
	}

	inPath := filepath.Join("testdata", "escalation", "v1", "human-retry-reset.input.json")
	expPath := filepath.Join("testdata", "escalation", "v1", "human-retry-reset.expected.json")

	inBytes, err := os.ReadFile(inPath)
	if err != nil {
		t.Fatalf("read %s: %v", inPath, err)
	}
	expBytes, err := os.ReadFile(expPath)
	if err != nil {
		t.Fatalf("read %s: %v", expPath, err)
	}

	var inFile resetInputFile
	if err := json.Unmarshal(inBytes, &inFile); err != nil {
		t.Fatalf("unmarshal %s: %v", inPath, err)
	}
	var expFile resetExpectedFile
	if err := json.Unmarshal(expBytes, &expFile); err != nil {
		t.Fatalf("unmarshal %s: %v", expPath, err)
	}
	if len(inFile.Cases) == 0 || len(inFile.Cases) != len(expFile.Cases) {
		t.Fatalf("fixture case count mismatch: input=%d expected=%d", len(inFile.Cases), len(expFile.Cases))
	}

	for i, tc := range inFile.Cases {
		if tc.Name != expFile.Cases[i].Name {
			t.Fatalf("case[%d] name mismatch: %q vs %q", i, tc.Name, expFile.Cases[i].Name)
		}
		got := mustCanonicalJSON(t, ResolveHumanRetryReset(tc.Input))
		if !reflect.DeepEqual(got, expFile.Cases[i].Expected) {
			gotJSON, _ := json.MarshalIndent(got, "", "  ")
			expJSON, _ := json.MarshalIndent(expFile.Cases[i].Expected, "", "  ")
			t.Fatalf("golden mismatch for reset case %q:\ngot:\n%s\nwant:\n%s", tc.Name, gotJSON, expJSON)
		}
	}
}

func testAuthorityAdjudicationEvidenceDigest(t *testing.T) {
	t.Helper()
	d1 := ComputeAdjudicationEvidenceDigest(AuthorityEvidenceDigestInput{
		Repository:    "Sample/Factory",
		Issue:         1040,
		PR:            1050,
		HeadSHA:       "C96390745E24F6B73017496007855CDFA0F287B2",
		Epoch:         1,
		PolicyVersion: "adaptive-v3",
		ReviewIDs:     []int64{6474359900, 6474359845, 6474359845},
		CIAttempts:    []AuthorityCIAttempt{{WorkflowRunID: 900101, RunAttempt: 1}},
	})
	d2 := ComputeAdjudicationEvidenceDigest(AuthorityEvidenceDigestInput{
		Repository:    "sample/factory",
		Issue:         1040,
		PR:            1050,
		HeadSHA:       "c96390745e24f6b73017496007855cdfa0f287b2",
		Epoch:         1,
		PolicyVersion: "adaptive-v3",
		ReviewIDs:     []int64{6474359845, 6474359900},
		CIAttempts:    []AuthorityCIAttempt{{WorkflowRunID: 900101, RunAttempt: 1}, {WorkflowRunID: 900101, RunAttempt: 1}},
	})
	if d1 != d2 {
		t.Fatalf("canonical evidence digest not deterministic: %s vs %s", d1, d2)
	}
	if d1 != "dc7692d420108a699190084abde3e2a03f4086c9e3eb1034aca720b48d81e040" {
		t.Fatalf("unexpected canonical evidence digest: %s", d1)
	}
}

func testAuthorityAdjudicationVerdictsAndSharedLogin(t *testing.T) {
	t.Helper()
	head := "c96390745e24f6b73017496007855cdfa0f287b2"
	digest := ComputeAdjudicationEvidenceDigest(AuthorityEvidenceDigestInput{
		Repository:    "sample/factory",
		Issue:         1040,
		PR:            1050,
		HeadSHA:       head,
		Epoch:         1,
		PolicyVersion: "adaptive-v3",
		ReviewIDs:     []int64{6474359845, 6474359900},
		CIAttempts:    []AuthorityCIAttempt{{WorkflowRunID: 900101, RunAttempt: 1}},
	})

	// Shared GitHub login workflow: builder and adjudicator share GitHub login "factory-shared-bot",
	// while controller registry attests distinct principals and independent model families.
	in := AuthorityAdjudicationInput{
		Target: AuthorityAdjudicationTargetState{
			Repository:            "sample/factory",
			Issue:                 1040,
			PR:                    1050,
			CurrentHeadSHA:        head,
			CurrentEpoch:          authorityIntPtr(1),
			CurrentPolicyVersion:  "adaptive-v3",
			CurrentEvidenceDigest: digest,
		},
		Submission: AuthorityAdjudicationSubmission{
			SubmissionID:                   "sub-1",
			AuthenticatedByController:      true,
			AuthenticatedSenderPrincipal:   "worker:claude-adjudicator-7",
			AuthenticatedSenderModelFamily: "anthropic/claude-opus-4",
			AuthenticatedSenderGitHubLogin: "factory-shared-bot",
			BuilderGitHubLogin:             "factory-shared-bot",
			Envelope: &AuthorityAdjudicationEnvelope{
				Schema:         SchemaFactoryAdjudicationV1,
				Repository:     "sample/factory",
				Issue:          1040,
				PR:             1050,
				HeadSHA:        head,
				Epoch:          authorityIntPtr(1),
				PolicyVersion:  "adaptive-v3",
				AssignmentID:   "adj-1",
				EvidenceDigest: digest,
				Verdict:        AdjudicationVerdictRemediate,
				Rationale:      "Narrow remediation for checksum ordering",
			},
		},
		Export: &AuthorityObservationExport{
			Schema:                 SchemaControllerObservationExportV1,
			Repository:             "sample/factory",
			Complete:               true,
			ReceiptHistoryComplete: true,
			TimelineComplete:       true,
			AssignmentsComplete:    true,
			AdjudicationAssignments: []AuthorityAdjudicationAssignment{
				{
					AssignmentID:        "adj-1",
					Repository:          "sample/factory",
					Issue:               1040,
					PR:                  1050,
					HeadSHA:             head,
					Epoch:               1,
					PolicyVersion:       "adaptive-v3",
					EvidenceDigest:      digest,
					AssignedPrincipal:   "worker:claude-adjudicator-7",
					AssignedModelFamily: "anthropic-claude",
					BuilderPrincipal:    "worker:codex-builder-3",
					BuilderModelFamily:  "openai-codex",
					Status:              AdjudicationAssignmentOpen,
				},
			},
		},
	}

	first := VerifyAdjudication(in)
	if !first.Accepted || !first.CorrectiveRetryGranted || first.RoutingAction != AuthorityActionCorrectiveRetry || first.ReviewWaived {
		t.Fatalf("expected REMEDIATE accepted once, got %+v", first)
	}

	// Re-delivering the exact same assignment after consuming it produces zero grant.
	secondIn := in
	secondExport := *in.Export
	secondExport.AdjudicationAssignments = first.UpdatedAssignments
	secondIn.Export = &secondExport
	secondIn.Submission.SubmissionID = "sub-2"
	second := VerifyAdjudication(secondIn)
	if second.Accepted || second.CorrectiveRetryGranted || second.Grant != "none" || second.ReasonCode != "duplicate_adjudication_delivery" {
		t.Fatalf("expected duplicate_adjudication_delivery with zero grant, got %+v", second)
	}
}

func testAuthorityAdjudicationRejections(t *testing.T) {
	t.Helper()
	head := "c96390745e24f6b73017496007855cdfa0f287b2"
	digest := "dc7692d420108a699190084abde3e2a03f4086c9e3eb1034aca720b48d81e040"

	base := func() AuthorityAdjudicationInput {
		return AuthorityAdjudicationInput{
			Target: AuthorityAdjudicationTargetState{
				Repository:            "sample/factory",
				Issue:                 1040,
				PR:                    1050,
				CurrentHeadSHA:        head,
				CurrentEpoch:          authorityIntPtr(1),
				CurrentPolicyVersion:  "adaptive-v3",
				CurrentEvidenceDigest: digest,
			},
			Submission: AuthorityAdjudicationSubmission{
				SubmissionID:                   "sub-x",
				AuthenticatedByController:      true,
				AuthenticatedSenderPrincipal:   "worker:claude-adjudicator-7",
				AuthenticatedSenderModelFamily: "anthropic-claude",
				Envelope: &AuthorityAdjudicationEnvelope{
					Schema:         SchemaFactoryAdjudicationV1,
					Repository:     "sample/factory",
					Issue:          1040,
					PR:             1050,
					HeadSHA:        head,
					Epoch:          authorityIntPtr(1),
					PolicyVersion:  "adaptive-v3",
					AssignmentID:   "adj-1",
					EvidenceDigest: digest,
					Verdict:        AdjudicationVerdictRemediate,
					Rationale:      "Fix test",
				},
			},
			Export: &AuthorityObservationExport{
				Schema:                 SchemaControllerObservationExportV1,
				Repository:             "sample/factory",
				Complete:               true,
				ReceiptHistoryComplete: true,
				TimelineComplete:       true,
				AssignmentsComplete:    true,
				AdjudicationAssignments: []AuthorityAdjudicationAssignment{
					{
						AssignmentID:        "adj-1",
						Repository:          "sample/factory",
						Issue:               1040,
						PR:                  1050,
						HeadSHA:             head,
						Epoch:               1,
						PolicyVersion:       "adaptive-v3",
						EvidenceDigest:      digest,
						AssignedPrincipal:   "worker:claude-adjudicator-7",
						AssignedModelFamily: "anthropic-claude",
						BuilderPrincipal:    "worker:codex-builder-3",
						BuilderModelFamily:  "openai-codex",
						Status:              AdjudicationAssignmentOpen,
					},
				},
			},
		}
	}

	// Assigned principal mismatch.
	in1 := base()
	in1.Submission.AuthenticatedSenderPrincipal = "worker:other-claude-9"
	r1 := VerifyAdjudication(in1)
	if r1.Accepted || r1.ReasonCode != "assigned_principal_mismatch" || r1.Grant != "none" {
		t.Fatalf("expected assigned_principal_mismatch, got %+v", r1)
	}

	// Self-reported independent identity cannot mask same-family authenticated sender.
	in2 := base()
	in2.Submission.SelfReportedIdentity = "google/gemini-pro"
	in2.Submission.AuthenticatedSenderModelFamily = "openai-codex"
	in2.Export.AdjudicationAssignments[0].AssignedModelFamily = "openai-codex"
	r2 := VerifyAdjudication(in2)
	if r2.Accepted || r2.ReasonCode != "same_model_family_rejected" || r2.Grant != "none" {
		t.Fatalf("expected same_model_family_rejected, got %+v", r2)
	}

	// Wrong policy version.
	in3 := base()
	in3.Submission.Envelope.PolicyVersion = "adaptive-v2"
	r3 := VerifyAdjudication(in3)
	if r3.Accepted || r3.ReasonCode != "policy_version_mismatch" || r3.Grant != "none" {
		t.Fatalf("expected policy_version_mismatch, got %+v", r3)
	}

	// Stale epoch on target.
	in4 := base()
	in4.Target.CurrentEpoch = authorityIntPtr(2)
	r4 := VerifyAdjudication(in4)
	if r4.Accepted || r4.ReasonCode != "stale_adjudication_epoch" || r4.Grant != "none" {
		t.Fatalf("expected stale_adjudication_epoch, got %+v", r4)
	}

	// Non-standalone prose around adjudication comment rejected.
	in5 := base()
	in5.Submission.Envelope = nil
	in5.Submission.RawComment = "Extra prose\n<!-- planfi-adjudication: {\"schema\":\"factory-adjudication/v1\"} -->"
	r5 := VerifyAdjudication(in5)
	if r5.Accepted || r5.ReasonCode != "invalid_adjudication_envelope" || r5.Grant != "none" {
		t.Fatalf("expected invalid_adjudication_envelope, got %+v", r5)
	}
}

func testAuthorityAdjudicationPersistentHoldsAndIncomplete(t *testing.T) {
	t.Helper()
	head := "c96390745e24f6b73017496007855cdfa0f287b2"
	digest := "dc7692d420108a699190084abde3e2a03f4086c9e3eb1034aca720b48d81e040"

	// Persistent security hold remains held even on valid REMEDIATE adjudication.
	secIn := AuthorityAdjudicationInput{
		Target: AuthorityAdjudicationTargetState{
			Repository:            "sample/factory",
			Issue:                 1040,
			PR:                    1050,
			CurrentHeadSHA:        head,
			CurrentEpoch:          authorityIntPtr(1),
			CurrentPolicyVersion:  "adaptive-v3",
			CurrentEvidenceDigest: digest,
			PersistentHoldKind:    AuthorityHoldKindSecurityGate,
			PersistentHoldReason:  "Review waiver attempt requires human security authority",
		},
		Submission: AuthorityAdjudicationSubmission{
			SubmissionID:                   "sub-sec",
			AuthenticatedByController:      true,
			AuthenticatedSenderPrincipal:   "worker:claude-adjudicator-7",
			AuthenticatedSenderModelFamily: "anthropic-claude",
			Envelope: &AuthorityAdjudicationEnvelope{
				Schema:         SchemaFactoryAdjudicationV1,
				Repository:     "sample/factory",
				Issue:          1040,
				PR:             1050,
				HeadSHA:        head,
				Epoch:          authorityIntPtr(1),
				PolicyVersion:  "adaptive-v3",
				AssignmentID:   "adj-sec",
				EvidenceDigest: digest,
				Verdict:        AdjudicationVerdictRemediate,
				Rationale:      "Cannot clear security hold",
			},
		},
		Export: &AuthorityObservationExport{
			Schema:                 SchemaControllerObservationExportV1,
			Repository:             "sample/factory",
			Complete:               true,
			ReceiptHistoryComplete: true,
			TimelineComplete:       true,
			AssignmentsComplete:    true,
			AdjudicationAssignments: []AuthorityAdjudicationAssignment{
				{
					AssignmentID:        "adj-sec",
					Repository:          "sample/factory",
					Issue:               1040,
					PR:                  1050,
					HeadSHA:             head,
					Epoch:               1,
					PolicyVersion:       "adaptive-v3",
					EvidenceDigest:      digest,
					AssignedPrincipal:   "worker:claude-adjudicator-7",
					AssignedModelFamily: "anthropic-claude",
					BuilderPrincipal:    "worker:codex-builder-3",
					BuilderModelFamily:  "openai-codex",
					Status:              AdjudicationAssignmentOpen,
				},
			},
		},
	}

	secRes := VerifyAdjudication(secIn)
	if secRes.Accepted || secRes.CorrectiveRetryGranted || secRes.Grant != "none" || !secRes.PersistentHoldPreserved || secRes.RoutingAction != AuthorityActionEscalateNeedsHuman || secRes.ReviewWaived {
		t.Fatalf("expected persistent security hold preserved with zero grant, got %+v", secRes)
	}

	// Incomplete assignments export -> hold_incomplete.
	incIn := secIn
	incExport := *secIn.Export
	incExport.AssignmentsComplete = false
	incIn.Export = &incExport
	incRes := VerifyAdjudication(incIn)
	if incRes.RoutingAction != AuthorityActionHoldIncomplete || incRes.EvidenceStatus != "indeterminate" || incRes.Accepted {
		t.Fatalf("expected hold_incomplete on incomplete assignments export, got %+v", incRes)
	}
}

func testAuthorityAdjudicationGoldenFixture(t *testing.T) {
	t.Helper()
	type adjCaseInput struct {
		Name  string                     `json:"name"`
		Input AuthorityAdjudicationInput `json:"input"`
	}
	type adjInputFile struct {
		Schema string         `json:"schema"`
		Cases  []adjCaseInput `json:"cases"`
	}
	type adjCaseExpected struct {
		Name     string `json:"name"`
		Expected any    `json:"expected"`
	}
	type adjExpectedFile struct {
		Schema string            `json:"schema"`
		Cases  []adjCaseExpected `json:"cases"`
	}

	inPath := filepath.Join("testdata", "escalation", "v1", "adjudication.input.json")
	expPath := filepath.Join("testdata", "escalation", "v1", "adjudication.expected.json")

	inBytes, err := os.ReadFile(inPath)
	if err != nil {
		t.Fatalf("read %s: %v", inPath, err)
	}
	expBytes, err := os.ReadFile(expPath)
	if err != nil {
		t.Fatalf("read %s: %v", expPath, err)
	}

	var inFile adjInputFile
	if err := json.Unmarshal(inBytes, &inFile); err != nil {
		t.Fatalf("unmarshal %s: %v", inPath, err)
	}
	var expFile adjExpectedFile
	if err := json.Unmarshal(expBytes, &expFile); err != nil {
		t.Fatalf("unmarshal %s: %v", expPath, err)
	}
	if len(inFile.Cases) == 0 || len(inFile.Cases) != len(expFile.Cases) {
		t.Fatalf("fixture case count mismatch: input=%d expected=%d", len(inFile.Cases), len(expFile.Cases))
	}

	for i, tc := range inFile.Cases {
		if tc.Name != expFile.Cases[i].Name {
			t.Fatalf("case[%d] name mismatch: %q vs %q", i, tc.Name, expFile.Cases[i].Name)
		}
		got := mustCanonicalJSON(t, VerifyAdjudication(tc.Input))
		if !reflect.DeepEqual(got, expFile.Cases[i].Expected) {
			gotJSON, _ := json.MarshalIndent(got, "", "  ")
			expJSON, _ := json.MarshalIndent(expFile.Cases[i].Expected, "", "  ")
			t.Fatalf("golden mismatch for adjudication case %q:\ngot:\n%s\nwant:\n%s", tc.Name, gotJSON, expJSON)
		}
	}
}

// Finding 1 regression: bind decision to the hold active at the comment's
// source time, enforce implementation hold kind on PR-less resumes, reject
// commands predating the active hold across two successive holds, and return
// hold_incomplete when the hold interval or kind cannot be established.
func testAuthorityResetHoldInstanceBindingAndSuccessiveHolds(t *testing.T) {
	t.Helper()
	tHold1Start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	tDelayedCmd := time.Date(2026, 12, 23, 10, 5, 0, 0, time.UTC)
	tHold1Resolved := time.Date(2026, 12, 23, 10, 10, 0, 0, time.UTC)
	tHold2Start := time.Date(2026, 12, 23, 10, 20, 0, 0, time.UTC)
	tHold2Resolved := time.Date(2026, 12, 23, 10, 25, 0, 0, time.UTC)

	export := &AuthorityObservationExport{
		Schema:                 SchemaControllerObservationExportV1,
		Repository:             "sample/factory",
		ObservedAt:             authorityTimePtr(tHold2Resolved.Add(5 * time.Minute)),
		Complete:               true,
		ReceiptHistoryComplete: true,
		TimelineComplete:       true,
		AuthorizedActors: []AuthorityActorPermission{
			{
				ActorID:                 "actor:owner-alice",
				Login:                   "maintainer-alice",
				Association:             "OWNER",
				CanResumeRetry:          true,
				CanResolveFinancialHold: true,
				CanResolveSecurityHold:  true,
			},
		},
	}

	// Step 1: Hold #1 on PR-less issue 1043 is resolved by comment 810002 at 10:10:00Z.
	hold1Res := ResolveHumanRetryReset(AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1043,
		Targets: []AuthorityEpochTargetState{
			{
				Repository:          "sample/factory",
				Issue:               1043,
				PR:                  nil,
				PRLess:              true,
				ProvablyPRLess:      authorityBoolPtr(true),
				EpochKnown:          true,
				Epoch:               0,
				ActiveHold:          true,
				HoldKind:            AuthorityHoldKindPRLessImplementation,
				ActiveHoldID:        "hold-1043-1",
				ActiveHoldStartedAt: authorityTimePtr(tHold1Start),
			},
		},
		Comments: []AuthorityCommentObservation{
			{
				CommentID:         810002,
				Repository:        "sample/factory",
				Issue:             1043,
				ActorID:           "actor:owner-alice",
				Author:            "maintainer-alice",
				AuthorAssociation: "OWNER",
				Body:              "/resume issue=1043 pr=none head=none",
				CreatedAt:         tHold1Resolved,
				Authenticated:     true,
			},
		},
		Export: export,
	})
	if hold1Res.ResetCount != 1 || hold1Res.Targets[0].Epoch != 1 || hold1Res.Targets[0].ActiveHold {
		t.Fatalf("expected Hold #1 resolved to epoch 1, got %+v", hold1Res)
	}

	// Step 2: Hold #2 opens at 10:20:00Z on epoch 1. A delayed, previously unseen
	// PR-less command with no epoch created at 10:05:00Z (during Hold #1) arrives
	// during Hold #2. It MUST be rejected and must NOT clear Hold #2 or move
	// EpochStartedAt backwards from 10:10:00Z to 10:05:00Z.
	hold2Target := hold1Res.Targets[0]
	hold2Target.ActiveHold = true
	hold2Target.HoldKind = AuthorityHoldKindPRLessImplementation
	hold2Target.ActiveHoldID = "hold-1043-2"
	hold2Target.ActiveHoldStartedAt = authorityTimePtr(tHold2Start)

	delayedRes := ResolveHumanRetryReset(AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1043,
		Targets:    []AuthorityEpochTargetState{hold2Target},
		Comments: []AuthorityCommentObservation{
			{
				CommentID:         810001, // unseen earlier comment from Hold #1!
				Repository:        "sample/factory",
				Issue:             1043,
				ActorID:           "actor:owner-alice",
				Author:            "maintainer-alice",
				AuthorAssociation: "OWNER",
				Body:              "/resume issue=1043 pr=none head=none",
				CreatedAt:         tDelayedCmd,
				Authenticated:     true,
			},
		},
		Export: export,
	})
	if delayedRes.ResetCount != 0 || delayedRes.ReasonCode != "command_predates_active_hold" {
		t.Fatalf("expected delayed command predating Hold #2 rejected, got %+v", delayedRes)
	}
	if !delayedRes.Targets[0].ActiveHold || delayedRes.Targets[0].Epoch != 1 || !delayedRes.Targets[0].EpochStartedAt.Equal(tHold1Resolved) {
		t.Fatalf("Hold #2 or epoch watermark mutated by delayed command: %+v", delayedRes.Targets[0])
	}

	// Step 3: A fresh command created at 10:25:00Z (during Hold #2) clears Hold #2 cleanly.
	hold2Cleared := ResolveHumanRetryReset(AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1043,
		Targets:    []AuthorityEpochTargetState{hold2Target},
		Comments: []AuthorityCommentObservation{
			{
				CommentID:         810003,
				Repository:        "sample/factory",
				Issue:             1043,
				ActorID:           "actor:owner-alice",
				Author:            "maintainer-alice",
				AuthorAssociation: "OWNER",
				Body:              "/resume issue=1043 pr=none head=none",
				CreatedAt:         tHold2Resolved,
				Authenticated:     true,
			},
		},
		Export: export,
	})
	if hold2Cleared.ResetCount != 1 || hold2Cleared.Targets[0].Epoch != 2 || hold2Cleared.Targets[0].ActiveHold || !hold2Cleared.Targets[0].EpochStartedAt.Equal(tHold2Resolved) {
		t.Fatalf("expected fresh command during Hold #2 to advance epoch to 2, got %+v", hold2Cleared)
	}
	if len(hold2Cleared.Targets[0].History) != 2 || hold2Cleared.Targets[0].History[1].HoldIDResolved != "hold-1043-2" {
		t.Fatalf("expected 2 history entries with hold-1043-2 recorded, got %+v", hold2Cleared.Targets[0].History)
	}

	// PR-less path must reject non-implementation hold kinds (e.g. review_bounce, financial, security).
	for _, nonImplKind := range []string{
		AuthorityHoldKindReviewBounce,
		AuthorityHoldKindFinancialAmbiguity,
		AuthorityHoldKindSecurityGate,
	} {
		nonImplRes := ResolveHumanRetryReset(AuthorityResetInput{
			Repository: "sample/factory",
			Issue:      1043,
			Targets: []AuthorityEpochTargetState{
				{
					Repository:          "sample/factory",
					Issue:               1043,
					PR:                  nil,
					PRLess:              true,
					ProvablyPRLess:      authorityBoolPtr(true),
					EpochKnown:          true,
					Epoch:               0,
					ActiveHold:          true,
					HoldKind:            nonImplKind,
					ActiveHoldStartedAt: authorityTimePtr(tHold1Start),
				},
			},
			Comments: []AuthorityCommentObservation{
				{
					CommentID:         810010,
					Repository:        "sample/factory",
					Issue:             1043,
					ActorID:           "actor:owner-alice",
					Author:            "maintainer-alice",
					AuthorAssociation: "OWNER",
					Body:              "/resume issue=1043 pr=none head=none",
					CreatedAt:         tHold1Resolved,
					Authenticated:     true,
				},
			},
			Export: export,
		})
		if nonImplRes.ResetCount != 0 || nonImplRes.ReasonCode != "pr_less_non_implementation_hold" || !nonImplRes.Targets[0].ActiveHold {
			t.Fatalf("kind %q: expected pr_less_non_implementation_hold with zero reset, got %+v", nonImplKind, nonImplRes)
		}
	}

	// Missing ActiveHoldStartedAt returns hold_incomplete (interval cannot be established).
	missingIntervalRes := ResolveHumanRetryReset(AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1043,
		Targets: []AuthorityEpochTargetState{
			{
				Repository:          "sample/factory",
				Issue:               1043,
				PR:                  nil,
				PRLess:              true,
				ProvablyPRLess:      authorityBoolPtr(true),
				EpochKnown:          true,
				Epoch:               0,
				ActiveHold:          true,
				HoldKind:            AuthorityHoldKindPRLessImplementation,
				ActiveHoldStartedAt: nil,
			},
		},
		Comments: []AuthorityCommentObservation{
			{
				CommentID:         810011,
				Repository:        "sample/factory",
				Issue:             1043,
				ActorID:           "actor:owner-alice",
				Author:            "maintainer-alice",
				AuthorAssociation: "OWNER",
				Body:              "/resume issue=1043 pr=none head=none",
				CreatedAt:         tHold1Resolved,
				Authenticated:     true,
			},
		},
		Export: export,
	})
	if missingIntervalRes.RoutingAction != AuthorityActionHoldIncomplete || missingIntervalRes.EvidenceStatus != EvidenceStatusIndeterminate || missingIntervalRes.ResetCount != 0 {
		t.Fatalf("expected hold_incomplete when active_hold_started_at is missing, got %+v", missingIntervalRes)
	}

	// Missing HoldKind on an active hold returns hold_incomplete.
	missingKindRes := ResolveHumanRetryReset(AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1043,
		Targets: []AuthorityEpochTargetState{
			{
				Repository:          "sample/factory",
				Issue:               1043,
				PR:                  nil,
				PRLess:              true,
				ProvablyPRLess:      authorityBoolPtr(true),
				EpochKnown:          true,
				Epoch:               0,
				ActiveHold:          true,
				HoldKind:            "",
				ActiveHoldStartedAt: authorityTimePtr(tHold1Start),
			},
		},
		Comments: []AuthorityCommentObservation{
			{
				CommentID:         810012,
				Repository:        "sample/factory",
				Issue:             1043,
				ActorID:           "actor:owner-alice",
				Author:            "maintainer-alice",
				AuthorAssociation: "OWNER",
				Body:              "/resume issue=1043 pr=none head=none",
				CreatedAt:         tHold1Resolved,
				Authenticated:     true,
			},
		},
		Export: export,
	})
	if missingKindRes.RoutingAction != AuthorityActionHoldIncomplete || missingKindRes.EvidenceStatus != EvidenceStatusIndeterminate || missingKindRes.ResetCount != 0 {
		t.Fatalf("expected hold_incomplete when hold_kind is missing, got %+v", missingKindRes)
	}
}

// Finding 2 regression: delayed reconciliation must bind acknowledged review
// and CI attempt sets to the decision's source time and retain evidence that
// arrived after the human decision in both the target state and post-reset filter.
func testAuthorityResetDelayedReconciliationPreservesPostDecisionEvidence(t *testing.T) {
	t.Helper()
	head := "c96390745e24f6b73017496007855cdfa0f287b2"
	holdStart := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	decisionTime := time.Date(2026, 12, 23, 10, 10, 0, 0, time.UTC)
	postDecisionReviewTime := decisionTime.Add(1 * time.Minute)
	postDecisionCITime := decisionTime.Add(90 * time.Second)

	preReview := AuthorityReviewEvidence{ReviewID: 7101, HeadSHA: head, CreatedAt: decisionTime.Add(-5 * time.Minute)}
	postReview := AuthorityReviewEvidence{ReviewID: 7102, HeadSHA: head, CreatedAt: postDecisionReviewTime}
	preCI := AuthorityCIAttemptEvidence{WorkflowRunID: 9101, RunAttempt: 1, HeadSHA: head, SourceTime: decisionTime.Add(-4 * time.Minute)}
	postCI := AuthorityCIAttemptEvidence{WorkflowRunID: 9102, RunAttempt: 1, HeadSHA: head, SourceTime: postDecisionCITime}

	res := ResolveHumanRetryReset(AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1040,
		Targets: []AuthorityEpochTargetState{
			{
				Repository:               "sample/factory",
				Issue:                    1040,
				PR:                       authorityIntPtr(1050),
				EpochKnown:               true,
				Epoch:                    0,
				ActiveHold:               true,
				HoldKind:                 AuthorityHoldKindReviewBounce,
				ActiveHoldStartedAt:      authorityTimePtr(holdStart),
				CurrentHeadSHA:           head,
				PendingReviews:           []AuthorityReviewEvidence{preReview, postReview},
				PendingCIAttemptEvidence: []AuthorityCIAttemptEvidence{preCI, postCI},
				PendingReviewIDs:         []int64{preReview.ReviewID, postReview.ReviewID},
				PendingCIAttempts:        []AuthorityCIAttempt{{WorkflowRunID: 9101, RunAttempt: 1}, {WorkflowRunID: 9102, RunAttempt: 1}},
			},
		},
		Comments: []AuthorityCommentObservation{
			{
				CommentID:         820001,
				Repository:        "sample/factory",
				Issue:             1040,
				ActorID:           "actor:owner-alice",
				Author:            "maintainer-alice",
				AuthorAssociation: "OWNER",
				Body:              "/resume issue=1040 pr=1050 epoch=0 head=" + head,
				CreatedAt:         decisionTime,
				Authenticated:     true,
			},
		},
		Export: &AuthorityObservationExport{
			Schema:                 SchemaControllerObservationExportV1,
			Repository:             "sample/factory",
			ObservedAt:             authorityTimePtr(decisionTime.Add(5 * time.Minute)),
			Complete:               true,
			ReceiptHistoryComplete: true,
			TimelineComplete:       true,
			AuthorizedActors: []AuthorityActorPermission{
				{ActorID: "actor:owner-alice", Login: "maintainer-alice", Association: "OWNER", CanResumeRetry: true},
			},
		},
	})
	if res.ResetCount != 1 {
		t.Fatalf("expected 1 reset, got %+v", res)
	}
	target := res.Targets[0]
	if !reflect.DeepEqual(target.AcknowledgedReviewIDs, []int64{7101}) {
		t.Fatalf("expected only pre-decision review 7101 acknowledged, got %+v", target.AcknowledgedReviewIDs)
	}
	if !reflect.DeepEqual(target.AcknowledgedCIAttempts, []AuthorityCIAttempt{{WorkflowRunID: 9101, RunAttempt: 1}}) {
		t.Fatalf("expected only pre-decision CI 9101:1 acknowledged, got %+v", target.AcknowledgedCIAttempts)
	}
	if len(target.PendingReviews) != 1 || target.PendingReviews[0].ReviewID != 7102 {
		t.Fatalf("expected post-decision review 7102 retained in pending_reviews, got %+v", target.PendingReviews)
	}
	if len(target.PendingCIAttemptEvidence) != 1 || target.PendingCIAttemptEvidence[0].WorkflowRunID != 9102 {
		t.Fatalf("expected post-decision CI 9102:1 retained in pending_ci_attempt_evidence, got %+v", target.PendingCIAttemptEvidence)
	}

	filtered := FilterPostResetEvidence(
		target,
		[]AuthorityReviewEvidence{preReview, postReview},
		[]AuthorityCIAttemptEvidence{preCI, postCI},
	)
	if filtered.EvidenceStatus != EvidenceStatusComplete {
		t.Fatalf("expected complete filter status, got %+v", filtered)
	}
	if len(filtered.ActiveReviews) != 1 || filtered.ActiveReviews[0].ReviewID != 7102 {
		t.Fatalf("expected post-decision review 7102 active in new epoch, got %+v", filtered.ActiveReviews)
	}
	if !reflect.DeepEqual(filtered.ExcludedReviewIDs, []int64{7101}) {
		t.Fatalf("expected only pre-decision review 7101 excluded, got %+v", filtered.ExcludedReviewIDs)
	}
	if len(filtered.ActiveCIAttempts) != 1 || filtered.ActiveCIAttempts[0].WorkflowRunID != 9102 {
		t.Fatalf("expected post-decision CI attempt 9102:1 active in new epoch, got %+v", filtered.ActiveCIAttempts)
	}
	if !reflect.DeepEqual(filtered.ExcludedCIAttempts, []AuthorityCIAttempt{{WorkflowRunID: 9101, RunAttempt: 1}}) {
		t.Fatalf("expected only pre-decision CI attempt 9101:1 excluded, got %+v", filtered.ExcludedCIAttempts)
	}

	// Defense-in-depth: even if a post-decision ID was mistakenly present in
	// AcknowledgedReviewIDs or AcknowledgedCIAttempts, FilterPostResetEvidence
	// consults source time first and retains evidence strictly after EpochStartedAt.
	overAckTarget := target
	overAckTarget.AcknowledgedReviewIDs = []int64{7101, 7102}
	overAckTarget.AcknowledgedCIAttempts = []AuthorityCIAttempt{{WorkflowRunID: 9101, RunAttempt: 1}, {WorkflowRunID: 9102, RunAttempt: 1}}
	filteredOverAck := FilterPostResetEvidence(
		overAckTarget,
		[]AuthorityReviewEvidence{preReview, postReview},
		[]AuthorityCIAttemptEvidence{preCI, postCI},
	)
	if len(filteredOverAck.ActiveReviews) != 1 || filteredOverAck.ActiveReviews[0].ReviewID != 7102 {
		t.Fatalf("expected post-decision review 7102 retained even when over-acknowledged, got %+v", filteredOverAck)
	}
	if len(filteredOverAck.ActiveCIAttempts) != 1 || filteredOverAck.ActiveCIAttempts[0].WorkflowRunID != 9102 {
		t.Fatalf("expected post-decision CI 9102:1 retained even when over-acknowledged, got %+v", filteredOverAck)
	}

	// Untimestamped PendingReviewIDs without PendingReviews fail closed as hold_incomplete.
	untimestampedRes := ResolveHumanRetryReset(AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1040,
		Targets: []AuthorityEpochTargetState{
			{
				Repository:          "sample/factory",
				Issue:               1040,
				PR:                  authorityIntPtr(1050),
				EpochKnown:          true,
				Epoch:               0,
				ActiveHold:          true,
				HoldKind:            AuthorityHoldKindReviewBounce,
				ActiveHoldStartedAt: authorityTimePtr(holdStart),
				CurrentHeadSHA:      head,
				PendingReviewIDs:    []int64{7101},
			},
		},
		Comments: []AuthorityCommentObservation{
			{
				CommentID:         820002,
				Repository:        "sample/factory",
				Issue:             1040,
				ActorID:           "actor:owner-alice",
				Author:            "maintainer-alice",
				AuthorAssociation: "OWNER",
				Body:              "/resume issue=1040 pr=1050 epoch=0 head=" + head,
				CreatedAt:         decisionTime,
				Authenticated:     true,
			},
		},
		Export: &AuthorityObservationExport{
			Schema:                 SchemaControllerObservationExportV1,
			Repository:             "sample/factory",
			Complete:               true,
			ReceiptHistoryComplete: true,
			TimelineComplete:       true,
			AuthorizedActors: []AuthorityActorPermission{
				{ActorID: "actor:owner-alice", Login: "maintainer-alice", Association: "OWNER", CanResumeRetry: true},
			},
		},
	})
	if untimestampedRes.RoutingAction != AuthorityActionHoldIncomplete || untimestampedRes.ResetCount != 0 {
		t.Fatalf("expected hold_incomplete when pending review timestamps are missing, got %+v", untimestampedRes)
	}
}

// Findings 3 & 4 regression: scope durable receipts to their own full
// coordinates and validate epoch transitions before applying; copy existing
// history entries verbatim without sorting or deduplicating prior arrays.
func testAuthorityResetScopedReceiptsAndVerbatimHistory(t *testing.T) {
	t.Helper()
	head := "c96390745e24f6b73017496007855cdfa0f287b2"
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 12, 23, 10, 10, 0, 0, time.UTC)

	unsortedReviewIDs := []int64{32, 11}
	unsortedCI := []AuthorityCIAttempt{{WorkflowRunID: 9002, RunAttempt: 1}, {WorkflowRunID: 9001, RunAttempt: 2}}
	priorEntry := AuthorityEpochHistoryEntry{
		FromEpoch:              0,
		ToEpoch:                1,
		CommentID:              700001,
		ActorID:                "actor:owner-alice",
		Author:                 "maintainer-alice",
		AuthorAssociation:      "OWNER",
		SourceTime:             t0,
		ExpectedHeadSHA:        head,
		HoldKindResolved:       AuthorityHoldKindReviewBounce,
		AcknowledgedReviewIDs:  unsortedReviewIDs,
		AcknowledgedCIAttempts: unsortedCI,
	}

	export := &AuthorityObservationExport{
		Schema:                 SchemaControllerObservationExportV1,
		Repository:             "sample/factory",
		Complete:               true,
		ReceiptHistoryComplete: true,
		TimelineComplete:       true,
		AuthorizedActors: []AuthorityActorPermission{
			{ActorID: "actor:owner-alice", Login: "maintainer-alice", Association: "OWNER", CanResumeRetry: true},
		},
	}

	// Finding 4: No-event reconciliation preserves non-sorted history arrays verbatim
	// and deep-copies them without aliasing input memory.
	noEventIn := AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1040,
		Targets: []AuthorityEpochTargetState{
			{
				Repository:             "sample/factory",
				Issue:                  1040,
				PR:                     authorityIntPtr(1050),
				EpochKnown:             true,
				Epoch:                  1,
				EpochStartedAt:         authorityTimePtr(t0),
				ActiveHold:             false,
				HoldKind:               AuthorityHoldKindReviewBounce,
				CurrentHeadSHA:         head,
				AcknowledgedReviewIDs:  []int64{32, 11},
				AcknowledgedCIAttempts: []AuthorityCIAttempt{{WorkflowRunID: 9002, RunAttempt: 1}, {WorkflowRunID: 9001, RunAttempt: 2}},
				AppliedCommentIDs:      []int64{700001},
				History:                []AuthorityEpochHistoryEntry{priorEntry},
			},
		},
		Export: export,
	}
	noEventRes := ResolveHumanRetryReset(noEventIn)
	if noEventRes.EvidenceStatus != EvidenceStatusComplete || noEventRes.ResetCount != 0 {
		t.Fatalf("unexpected no-event result: %+v", noEventRes)
	}
	gotHist := noEventRes.Targets[0].History[0]
	if !reflect.DeepEqual(gotHist.AcknowledgedReviewIDs, []int64{32, 11}) {
		t.Fatalf("prior history acknowledged_review_ids mutated/reordered: got %+v, want [32 11]", gotHist.AcknowledgedReviewIDs)
	}
	if !reflect.DeepEqual(gotHist.AcknowledgedCIAttempts, unsortedCI) {
		t.Fatalf("prior history acknowledged_ci_attempts mutated/reordered: got %+v, want %+v", gotHist.AcknowledgedCIAttempts, unsortedCI)
	}
	// Verify true deep copy (mutating output does not mutate input).
	gotHist.AcknowledgedReviewIDs[0] = 999
	if noEventIn.Targets[0].History[0].AcknowledgedReviewIDs[0] != 32 {
		t.Fatalf("history slice was aliased to input")
	}

	// Finding 3: A foreign receipt for issue 1041 (even sharing PR number 1050,
	// higher ToEpoch=5, extra review ID 99999, and CommentID 830001 matching issue
	// 1040's pending comment) must NEVER contaminate issue 1040.
	foreignReceiptRes := ResolveHumanRetryReset(AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1040,
		Targets: []AuthorityEpochTargetState{
			{
				Repository:          "sample/factory",
				Issue:               1040,
				PR:                  authorityIntPtr(1050),
				EpochKnown:          true,
				Epoch:               0,
				ActiveHold:          true,
				HoldKind:            AuthorityHoldKindReviewBounce,
				ActiveHoldStartedAt: authorityTimePtr(t0),
				CurrentHeadSHA:      head,
			},
		},
		Comments: []AuthorityCommentObservation{
			{
				CommentID:         830001,
				Repository:        "sample/factory",
				Issue:             1040,
				ActorID:           "actor:owner-alice",
				Author:            "maintainer-alice",
				AuthorAssociation: "OWNER",
				Body:              "/resume issue=1040 pr=1050 epoch=0 head=" + head,
				CreatedAt:         t1,
				Authenticated:     true,
			},
		},
		AppliedReceipts: []AuthorityResetReceipt{
			{
				Repository:            "sample/factory",
				Issue:                 1041, // foreign issue!
				PR:                    authorityIntPtr(1050),
				FromEpoch:             4,
				ToEpoch:               5,
				CommentID:             830001, // collides with issue 1040's comment ID!
				SourceTime:            t0,
				AcknowledgedReviewIDs: []int64{99999},
			},
			{
				Repository:            "other/repo", // foreign repo!
				Issue:                 1040,
				PR:                    authorityIntPtr(1050),
				FromEpoch:             2,
				ToEpoch:               3,
				CommentID:             830001,
				SourceTime:            t0,
				AcknowledgedReviewIDs: []int64{88888},
			},
		},
		Export: export,
	})
	if foreignReceiptRes.EvidenceStatus != EvidenceStatusComplete || foreignReceiptRes.ResetCount != 1 {
		t.Fatalf("foreign receipts must be ignored and must not block issue 1040 reset, got %+v", foreignReceiptRes)
	}
	if len(foreignReceiptRes.Targets[0].AcknowledgedReviewIDs) != 0 {
		t.Fatalf("foreign receipt leaked acknowledged review IDs into issue 1040: %+v", foreignReceiptRes.Targets[0].AcknowledgedReviewIDs)
	}

	// Invalid epoch transition on a same-target receipt (0 -> 2 instead of +1) fails closed.
	badTransitionRes := ResolveHumanRetryReset(AuthorityResetInput{
		Repository: "sample/factory",
		Issue:      1040,
		Targets: []AuthorityEpochTargetState{
			{
				Repository:     "sample/factory",
				Issue:          1040,
				PR:             authorityIntPtr(1050),
				EpochKnown:     true,
				Epoch:          2,
				ActiveHold:     false,
				CurrentHeadSHA: head,
			},
		},
		AppliedReceipts: []AuthorityResetReceipt{
			{
				Repository:            "sample/factory",
				Issue:                 1040,
				PR:                    authorityIntPtr(1050),
				FromEpoch:             0,
				ToEpoch:               2, // invalid jump!
				CommentID:             830009,
				SourceTime:            t0,
				AcknowledgedReviewIDs: []int64{77777},
			},
		},
		Export: export,
	})
	if badTransitionRes.RoutingAction != AuthorityActionHoldIncomplete || badTransitionRes.EvidenceStatus != EvidenceStatusIndeterminate {
		t.Fatalf("expected hold_incomplete on invalid receipt epoch transition, got %+v", badTransitionRes)
	}
	if len(badTransitionRes.Targets[0].AcknowledgedReviewIDs) != 0 {
		t.Fatalf("invalid receipt must not incorporate review IDs before failing, got %+v", badTransitionRes.Targets[0].AcknowledgedReviewIDs)
	}
}

// Finding 5 regression: require all current adjudication coordinates
// (current_head_sha, current_epoch, current_policy_version, current_evidence_digest)
// and return hold_incomplete with zero grant and no assignment consumption when
// any is omitted, including an epoch-zero assignment decoded from JSON.
func testAuthorityAdjudicationCompleteCurrentCoordinates(t *testing.T) {
	t.Helper()
	head := "c96390745e24f6b73017496007855cdfa0f287b2"
	digest := ComputeAdjudicationEvidenceDigest(AuthorityEvidenceDigestInput{
		Repository:    "sample/factory",
		Issue:         1040,
		PR:            1050,
		HeadSHA:       head,
		Epoch:         0,
		PolicyVersion: "adaptive-v3",
		ReviewIDs:     []int64{6474359845},
	})

	makeEpochZeroInput := func() AuthorityAdjudicationInput {
		return AuthorityAdjudicationInput{
			Target: AuthorityAdjudicationTargetState{
				Repository:            "sample/factory",
				Issue:                 1040,
				PR:                    1050,
				CurrentHeadSHA:        head,
				CurrentEpoch:          authorityIntPtr(0),
				CurrentPolicyVersion:  "adaptive-v3",
				CurrentEvidenceDigest: digest,
			},
			Submission: AuthorityAdjudicationSubmission{
				SubmissionID:                   "sub-e0",
				AuthenticatedByController:      true,
				AuthenticatedSenderPrincipal:   "worker:claude-adjudicator-7",
				AuthenticatedSenderModelFamily: "anthropic-claude",
				Envelope: &AuthorityAdjudicationEnvelope{
					Schema:         SchemaFactoryAdjudicationV1,
					Repository:     "sample/factory",
					Issue:          1040,
					PR:             1050,
					HeadSHA:        head,
					Epoch:          authorityIntPtr(0),
					PolicyVersion:  "adaptive-v3",
					AssignmentID:   "adj-e0",
					EvidenceDigest: digest,
					Verdict:        AdjudicationVerdictRemediate,
					Rationale:      "Valid epoch-zero remediation",
				},
			},
			Export: &AuthorityObservationExport{
				Schema:                 SchemaControllerObservationExportV1,
				Repository:             "sample/factory",
				Complete:               true,
				ReceiptHistoryComplete: true,
				TimelineComplete:       true,
				AssignmentsComplete:    true,
				AdjudicationAssignments: []AuthorityAdjudicationAssignment{
					{
						AssignmentID:        "adj-e0",
						Repository:          "sample/factory",
						Issue:               1040,
						PR:                  1050,
						HeadSHA:             head,
						Epoch:               0,
						PolicyVersion:       "adaptive-v3",
						EvidenceDigest:      digest,
						AssignedPrincipal:   "worker:claude-adjudicator-7",
						AssignedModelFamily: "anthropic-claude",
						BuilderPrincipal:    "worker:codex-builder-3",
						BuilderModelFamily:  "openai-codex",
						Status:              AdjudicationAssignmentOpen,
					},
				},
			},
		}
	}

	// Positive control: explicit current_epoch=0 with all coordinates present succeeds.
	okRes := VerifyAdjudication(makeEpochZeroInput())
	if !okRes.Accepted || !okRes.CorrectiveRetryGranted || okRes.UpdatedAssignments[0].Status != AdjudicationAssignmentConsumed {
		t.Fatalf("expected explicit epoch-0 assignment accepted, got %+v", okRes)
	}

	// Omission 1: missing current_epoch on epoch-0 assignment via JSON unmarshal
	// (ensures omitted JSON key cannot silently decode as legitimate 0).
	missingEpochJSON := `{
		"target": {
			"repository": "sample/factory",
			"issue": 1040,
			"pr": 1050,
			"current_head_sha": "` + head + `",
			"current_policy_version": "adaptive-v3",
			"current_evidence_digest": "` + digest + `"
		},
		"submission": {
			"submission_id": "sub-e0-missing-epoch",
			"authenticated_by_controller": true,
			"authenticated_sender_principal": "worker:claude-adjudicator-7",
			"authenticated_sender_model_family": "anthropic-claude",
			"envelope": {
				"schema": "factory-adjudication/v1",
				"repository": "sample/factory",
				"issue": 1040,
				"pr": 1050,
				"head_sha": "` + head + `",
				"epoch": 0,
				"policy_version": "adaptive-v3",
				"assignment_id": "adj-e0",
				"evidence_digest": "` + digest + `",
				"verdict": "REMEDIATE",
				"rationale": "Missing current_epoch must fail closed"
			}
		},
		"export": {
			"schema": "controller-observation-export/v1",
			"repository": "sample/factory",
			"complete": true,
			"receipt_history_complete": true,
			"timeline_complete": true,
			"assignments_complete": true,
			"adjudication_assignments": [
				{
					"assignment_id": "adj-e0",
					"repository": "sample/factory",
					"issue": 1040,
					"pr": 1050,
					"head_sha": "` + head + `",
					"epoch": 0,
					"policy_version": "adaptive-v3",
					"evidence_digest": "` + digest + `",
					"assigned_principal": "worker:claude-adjudicator-7",
					"assigned_model_family": "anthropic-claude",
					"builder_principal": "worker:codex-builder-3",
					"builder_model_family": "openai-codex",
					"status": "open"
				}
			]
		}
	}`
	var missingEpochIn AuthorityAdjudicationInput
	if err := json.Unmarshal([]byte(missingEpochJSON), &missingEpochIn); err != nil {
		t.Fatalf("unmarshal missingEpochJSON: %v", err)
	}
	resMissingEpoch := VerifyAdjudication(missingEpochIn)
	if resMissingEpoch.RoutingAction != AuthorityActionHoldIncomplete || resMissingEpoch.EvidenceStatus != EvidenceStatusIndeterminate ||
		resMissingEpoch.Accepted || resMissingEpoch.CorrectiveRetryGranted || resMissingEpoch.Grant != "none" ||
		resMissingEpoch.UpdatedAssignments[0].Status != AdjudicationAssignmentOpen {
		t.Fatalf("expected hold_incomplete with no consumption when current_epoch is omitted on epoch-0 assignment, got %+v", resMissingEpoch)
	}

	// Omission 2: blank current_policy_version -> hold_incomplete, no grant, no consumption.
	missingPolicyIn := makeEpochZeroInput()
	missingPolicyIn.Target.CurrentPolicyVersion = ""
	resMissingPolicy := VerifyAdjudication(missingPolicyIn)
	if resMissingPolicy.RoutingAction != AuthorityActionHoldIncomplete || resMissingPolicy.EvidenceStatus != EvidenceStatusIndeterminate ||
		resMissingPolicy.Accepted || resMissingPolicy.CorrectiveRetryGranted || resMissingPolicy.Grant != "none" ||
		resMissingPolicy.UpdatedAssignments[0].Status != AdjudicationAssignmentOpen {
		t.Fatalf("expected hold_incomplete with no consumption when current_policy_version is blank, got %+v", resMissingPolicy)
	}

	// Omission 3: blank current_evidence_digest -> hold_incomplete, no grant, no consumption.
	missingDigestIn := makeEpochZeroInput()
	missingDigestIn.Target.CurrentEvidenceDigest = ""
	resMissingDigest := VerifyAdjudication(missingDigestIn)
	if resMissingDigest.RoutingAction != AuthorityActionHoldIncomplete || resMissingDigest.EvidenceStatus != EvidenceStatusIndeterminate ||
		resMissingDigest.Accepted || resMissingDigest.CorrectiveRetryGranted || resMissingDigest.Grant != "none" ||
		resMissingDigest.UpdatedAssignments[0].Status != AdjudicationAssignmentOpen {
		t.Fatalf("expected hold_incomplete with no consumption when current_evidence_digest is blank, got %+v", resMissingDigest)
	}
}

// Finding 6 regression: require a known, distinct builder principal in addition
// to independent model families, while preserving the positive shared-GitHub-login
// case for two distinct registry principals.
func testAuthorityAdjudicationBuilderPrincipalIndependence(t *testing.T) {
	t.Helper()
	head := "c96390745e24f6b73017496007855cdfa0f287b2"
	digest := "dc7692d420108a699190084abde3e2a03f4086c9e3eb1034aca720b48d81e040"

	makeInput := func(builderPrincipal, assignedPrincipal string) AuthorityAdjudicationInput {
		return AuthorityAdjudicationInput{
			Target: AuthorityAdjudicationTargetState{
				Repository:            "sample/factory",
				Issue:                 1040,
				PR:                    1050,
				CurrentHeadSHA:        head,
				CurrentEpoch:          authorityIntPtr(1),
				CurrentPolicyVersion:  "adaptive-v3",
				CurrentEvidenceDigest: digest,
			},
			Submission: AuthorityAdjudicationSubmission{
				SubmissionID:                   "sub-principal-check",
				AuthenticatedByController:      true,
				AuthenticatedSenderPrincipal:   assignedPrincipal,
				AuthenticatedSenderModelFamily: "anthropic-claude",
				AuthenticatedSenderGitHubLogin: "factory-shared-bot",
				BuilderGitHubLogin:             "factory-shared-bot",
				Envelope: &AuthorityAdjudicationEnvelope{
					Schema:         SchemaFactoryAdjudicationV1,
					Repository:     "sample/factory",
					Issue:          1040,
					PR:             1050,
					HeadSHA:        head,
					Epoch:          authorityIntPtr(1),
					PolicyVersion:  "adaptive-v3",
					AssignmentID:   "adj-principal-check",
					EvidenceDigest: digest,
					Verdict:        AdjudicationVerdictRemediate,
					Rationale:      "Check builder principal independence",
				},
			},
			Export: &AuthorityObservationExport{
				Schema:                 SchemaControllerObservationExportV1,
				Repository:             "sample/factory",
				Complete:               true,
				ReceiptHistoryComplete: true,
				TimelineComplete:       true,
				AssignmentsComplete:    true,
				AdjudicationAssignments: []AuthorityAdjudicationAssignment{
					{
						AssignmentID:        "adj-principal-check",
						Repository:          "sample/factory",
						Issue:               1040,
						PR:                  1050,
						HeadSHA:             head,
						Epoch:               1,
						PolicyVersion:       "adaptive-v3",
						EvidenceDigest:      digest,
						AssignedPrincipal:   assignedPrincipal,
						AssignedModelFamily: "anthropic-claude",
						BuilderPrincipal:    builderPrincipal,
						BuilderModelFamily:  "openai-codex",
						Status:              AdjudicationAssignmentOpen,
					},
				},
			},
		}
	}

	// Same worker principal as builder and adjudicator, even with different model families -> rejected.
	sameRes := VerifyAdjudication(makeInput("worker:shared-worker-1", "worker:shared-worker-1"))
	if sameRes.Accepted || sameRes.CorrectiveRetryGranted || sameRes.Grant != "none" ||
		sameRes.ReasonCode != "same_builder_principal_rejected" ||
		sameRes.UpdatedAssignments[0].Status != AdjudicationAssignmentOpen {
		t.Fatalf("expected same_builder_principal_rejected with zero grant, got %+v", sameRes)
	}

	// Unknown/blank builder principal -> rejected.
	blankRes := VerifyAdjudication(makeInput("", "worker:claude-adjudicator-7"))
	if blankRes.Accepted || blankRes.CorrectiveRetryGranted || blankRes.Grant != "none" ||
		blankRes.ReasonCode != "unverified_builder_principal" ||
		blankRes.UpdatedAssignments[0].Status != AdjudicationAssignmentOpen {
		t.Fatalf("expected unverified_builder_principal with zero grant, got %+v", blankRes)
	}

	// Positive shared-GitHub-login case with two distinct registry principals and independent families -> accepted.
	distinctRes := VerifyAdjudication(makeInput("worker:codex-builder-3", "worker:claude-adjudicator-7"))
	if !distinctRes.Accepted || !distinctRes.CorrectiveRetryGranted || distinctRes.UpdatedAssignments[0].Status != AdjudicationAssignmentConsumed {
		t.Fatalf("expected distinct registry principals sharing GitHub login accepted, got %+v", distinctRes)
	}
}

// Verify compatibility with merged #1054 contracts in escalation_types.go.
func testAuthorityAdjudicationMergedContractCompatibility(t *testing.T) {
	t.Helper()
	if SchemaFactoryAdjudicationV1 != FactoryAdjudicationSchemaV1 {
		t.Fatalf("adjudication schema mismatch: %q vs %q", SchemaFactoryAdjudicationV1, FactoryAdjudicationSchemaV1)
	}
	if SchemaControllerObservationExportV1 != ControllerObservationExportSchemaV1 {
		t.Fatalf("export schema mismatch: %q vs %q", SchemaControllerObservationExportV1, ControllerObservationExportSchemaV1)
	}
	if AuthorityActionHoldIncomplete != EscalationActionHoldIncomplete ||
		AuthorityActionCorrectiveRetry != EscalationActionCorrectiveRetry ||
		AuthorityActionReplanSpec != EscalationActionReplanSpec ||
		AuthorityActionEscalateNeedsHuman != EscalationActionEscalateNeedsHuman {
		t.Fatalf("authority action constants diverged from factory-escalation/v1")
	}

	head := "c96390745e24f6b73017496007855cdfa0f287b2"
	digest := "dc7692d420108a699190084abde3e2a03f4086c9e3eb1034aca720b48d81e040"
	raw := `<!-- planfi-adjudication: {"schema":"factory-adjudication/v1","repository":"sample/factory","issue":1040,"pr":1050,"head_sha":"` + head + `","epoch":0,"policy_version":"adaptive-v3","assignment_id":"adj-compat","evidence_digest":"` + digest + `","verdict":"REMEDIATE","rationale":"Compatible with EscalationAdjudicationRecord"} -->`
	env, err := ParseAdjudicationEnvelope(raw)
	if err != nil {
		t.Fatalf("ParseAdjudicationEnvelope failed: %v", err)
	}
	b, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal env: %v", err)
	}
	var rec EscalationAdjudicationRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatalf("EscalationAdjudicationRecord.UnmarshalJSON rejected env: %v", err)
	}
	if err := ValidateEscalationAdjudicationRecord(rec); err != nil {
		t.Fatalf("ValidateEscalationAdjudicationRecord rejected env: %v", err)
	}
}
