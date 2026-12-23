package factorycontrol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func authorityIntPtr(v int) *int    { return &v }
func authorityBoolPtr(v bool) *bool { return &v }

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
		testAuthorityResetHistoryAndLatePreDecisionEvidence(t)
		testAuthorityResetIncompleteEvidenceHold(t)
		testAuthorityResetPersistentHoldAuthority(t)
		testAuthorityResetGoldenFixture(t)
	})

	t.Run("adjudication", func(t *testing.T) {
		testAuthorityAdjudicationEvidenceDigest(t)
		testAuthorityAdjudicationVerdictsAndSharedLogin(t)
		testAuthorityAdjudicationRejections(t)
		testAuthorityAdjudicationPersistentHoldsAndIncomplete(t)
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
					Repository:        "sample/factory",
					Issue:             1040,
					PR:                authorityIntPtr(1050),
					EpochKnown:        true,
					Epoch:             0,
					ActiveHold:        true,
					HoldKind:          AuthorityHoldKindReviewBounce,
					CurrentHeadSHA:    head,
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
				Repository:       "sample/factory",
				Issue:            1040,
				PR:               authorityIntPtr(1050),
				EpochKnown:       true,
				Epoch:            0,
				ActiveHold:       true,
				HoldKind:         AuthorityHoldKindReviewBounce,
				CurrentHeadSHA:   headA,
				PendingReviewIDs: []int64{101},
			},
			{
				Repository:       "sample/factory",
				Issue:            1040,
				PR:               authorityIntPtr(1051),
				EpochKnown:       true,
				Epoch:            0,
				ActiveHold:       true,
				HoldKind:         AuthorityHoldKindReviewBounce,
				CurrentHeadSHA:   headB,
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
				Repository:             "sample/factory",
				Issue:                  1040,
				PR:                     authorityIntPtr(1050),
				EpochKnown:             true,
				Epoch:                  1,
				EpochStartedAt:         &priorHistory.SourceTime,
				ActiveHold:             true,
				HoldKind:               AuthorityHoldKindReviewBounce,
				CurrentHeadSHA:         head,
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
					Repository:     "sample/factory",
					Issue:          1040,
					PR:             authorityIntPtr(1050),
					EpochKnown:     true,
					Epoch:          0,
					ActiveHold:     true,
					HoldKind:       holdKind,
					CurrentHeadSHA: head,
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
			CurrentEpoch:          1,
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
				CurrentEpoch:          1,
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
	in4.Target.CurrentEpoch = 2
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
			CurrentEpoch:          1,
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
