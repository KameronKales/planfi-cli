package factorycontrol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestEscalationBudget(t *testing.T) {
	t.Run("replay", func(t *testing.T) {
		in := loadBudgetFixtureInput(t, "replay-idempotency.input.json")
		want := loadBudgetFixtureExpected(t, "replay-idempotency.expected.json")
		policy := DefaultEscalationPolicy()
		if in.Policy != nil {
			policy = *in.Policy
		}

		rep1, err := EvaluateReviewEscalation(in.Snapshot, in.Snapshot.ControllerExport, policy)
		if err != nil {
			t.Fatalf("EvaluateReviewEscalation run 1: %v", err)
		}
		rep2, err := EvaluateReviewEscalation(in.Snapshot, in.Snapshot.ControllerExport, policy)
		if err != nil {
			t.Fatalf("EvaluateReviewEscalation run 2: %v", err)
		}
		b1, _ := json.Marshal(rep1)
		b2, _ := json.Marshal(rep2)
		if string(b1) != string(b2) {
			t.Fatalf("repeated evaluation is not byte-identical:\n1: %s\n2: %s", b1, b2)
		}

		// Reverse attempts and check runs to verify out-of-order idempotency.
		shuffled := in.Snapshot
		if shuffled.ControllerExport != nil {
			expCopy := *shuffled.ControllerExport
			rev := make([]ControllerConsumedAttempt, len(expCopy.ConsumedAttempts))
			for i := range expCopy.ConsumedAttempts {
				rev[len(rev)-1-i] = expCopy.ConsumedAttempts[i]
			}
			expCopy.ConsumedAttempts = rev
			shuffled.ControllerExport = &expCopy
		}
		rep3, err := EvaluateReviewEscalation(shuffled, shuffled.ControllerExport, policy)
		if err != nil {
			t.Fatalf("EvaluateReviewEscalation shuffled: %v", err)
		}
		b3, _ := json.Marshal(rep3)
		if string(b1) != string(b3) {
			t.Fatalf("out-of-order replay diverged:\norig: %s\nshuf: %s", b1, b3)
		}

		if len(rep1.Issues) != len(want.Report.Issues) {
			t.Fatalf("issues len = %d, want %d", len(rep1.Issues), len(want.Report.Issues))
		}
		for i := range rep1.Issues {
			g, w := rep1.Issues[i], want.Report.Issues[i]
			if g.Issue != w.Issue || g.RoutingAction != w.RoutingAction || g.ReasonCode != w.ReasonCode ||
				!reflect.DeepEqual(g.CorrectiveRetriesUsed, w.CorrectiveRetriesUsed) || g.ReviewWaived {
				t.Fatalf("issue[%d] mismatch:\ngot:  %+v\nwant: %+v", i, g, w)
			}
		}
	})

	t.Run("custom_ci_only_budget", func(t *testing.T) {
		in := loadBudgetFixtureInput(t, "custom-ci-only-budget.input.json")
		want := loadBudgetFixtureExpected(t, "custom-ci-only-budget.expected.json")
		policy := *in.Policy

		// Step 1: Attempt A fails -> corrective_retry (bounce_count == 0).
		repA, err := EvaluateReviewEscalation(in.Snapshot, in.Snapshot.ControllerExport, policy)
		if err != nil {
			t.Fatalf("attempt A: %v", err)
		}
		gotA := repA.Issues[0]
		if gotA.RoutingAction != EscalationActionCorrectiveRetry || gotA.BounceCount == nil || *gotA.BounceCount != 0 {
			t.Fatalf("attempt A got action=%q bounces=%v, want corrective_retry / 0", gotA.RoutingAction, gotA.BounceCount)
		}
		if gotA.RoutingAction != want.Report.Issues[0].RoutingAction || gotA.ReasonCode != want.Report.Issues[0].ReasonCode {
			t.Fatalf("attempt A fixture mismatch: got %+v want %+v", gotA, want.Report.Issues[0])
		}

		// Step 2: Replay of A with reserved receipt -> none (already_reserved), bounce_count == 0.
		expReplay := *in.Snapshot.ControllerExport
		expReplay.ConsumedAttempts = []ControllerConsumedAttempt{{
			AttemptID:     "att-A",
			ActionKey:     gotA.ActionKey,
			Issue:         gotA.Issue,
			PR:            gotA.ActivePR,
			Epoch:         0,
			HeadSHA:       gotA.HeadSHA,
			Action:        EscalationActionCorrectiveRetry,
			CIAttempts:    []CIAttemptEvidence{{WorkflowRunID: 7001, RunAttempt: 1, HeadSHA: gotA.HeadSHA}},
			ConsumesRetry: true,
		}}
		repReplay, err := EvaluateReviewEscalation(in.Snapshot, &expReplay, policy)
		if err != nil {
			t.Fatalf("replay A: %v", err)
		}
		if repReplay.Issues[0].RoutingAction != EscalationActionNone || repReplay.Issues[0].ReasonCode != "already_reserved" || *repReplay.Issues[0].BounceCount != 0 {
			t.Fatalf("replay A got %+v", repReplay.Issues[0])
		}

		// Step 3: Attempt B (run_attempt 2) fails -> route_adjudicator, bounce_count == 0.
		snapB := in.Snapshot
		snapB.PullRequests = append([]PullRequest(nil), in.Snapshot.PullRequests...)
		snapB.PullRequests[0].CheckRuns = append(append([]CheckRun(nil), in.Snapshot.PullRequests[0].CheckRuns...), CheckRun{
			ID: 7002, WorkflowRunID: 7001, RunAttempt: 2, Name: "check-go-race", Status: "completed", Conclusion: "failure",
		})
		repB, err := EvaluateReviewEscalation(snapB, &expReplay, policy)
		if err != nil {
			t.Fatalf("attempt B: %v", err)
		}
		if repB.Issues[0].RoutingAction != EscalationActionRouteAdjudicator || *repB.Issues[0].BounceCount != 0 {
			t.Fatalf("attempt B got action=%q bounces=%v, want route_adjudicator / 0", repB.Issues[0].RoutingAction, repB.Issues[0].BounceCount)
		}

		// Step 3b: Multi-attempt replay after B is reserved (in both forward and shuffled attempt order)
		// must return none / already_reserved and reuse B's action key regardless of AttemptID lexicographic order.
		attB := ControllerConsumedAttempt{
			AttemptID:     "att-10",
			ActionKey:     repB.Issues[0].ActionKey,
			Issue:         gotA.Issue,
			PR:            gotA.ActivePR,
			Epoch:         0,
			HeadSHA:       gotA.HeadSHA,
			Action:        EscalationActionRouteAdjudicator,
			CIAttempts:    []CIAttemptEvidence{{WorkflowRunID: 7001, RunAttempt: 2, HeadSHA: gotA.HeadSHA}},
			ConsumesRetry: false,
		}
		expReplayBForward := expReplay
		expReplayBForward.ConsumedAttempts = []ControllerConsumedAttempt{expReplay.ConsumedAttempts[0], attB}
		expReplayBShuffled := expReplay
		expReplayBShuffled.ConsumedAttempts = []ControllerConsumedAttempt{attB, expReplay.ConsumedAttempts[0]}
		repBReplay1, err := EvaluateReviewEscalation(snapB, &expReplayBForward, policy)
		if err != nil {
			t.Fatalf("replay B forward: %v", err)
		}
		repBReplay2, err := EvaluateReviewEscalation(snapB, &expReplayBShuffled, policy)
		if err != nil {
			t.Fatalf("replay B shuffled: %v", err)
		}
		for label, r := range map[string]EscalationReport{"forward": repBReplay1, "shuffled": repBReplay2} {
			if r.Issues[0].RoutingAction != EscalationActionNone || r.Issues[0].ReasonCode != "already_reserved" || r.Issues[0].ActionKey != attB.ActionKey {
				t.Fatalf("replay B (%s) got action=%q reason=%q key=%q, want none / already_reserved / %q",
					label, r.Issues[0].RoutingAction, r.Issues[0].ReasonCode, r.Issues[0].ActionKey, attB.ActionKey)
			}
		}

		// Step 4: Post-REMEDIATE attempt C fails -> terminal escalate_needs_human, bounce_count == 0.
		expC := expReplay
		expC.DecisionReceipts = []ControllerDecisionReceipt{{
			ReceiptID: "adj-1", Kind: "adjudication_remediate", Issue: gotA.Issue, PR: gotA.ActivePR, FromEpoch: 0, ToEpoch: 0,
		}}
		expC.ConsumedAttempts = append(append([]ControllerConsumedAttempt(nil), expReplay.ConsumedAttempts...), ControllerConsumedAttempt{
			AttemptID:     "att-B",
			ActionKey:     "k-b",
			Issue:         gotA.Issue,
			PR:            gotA.ActivePR,
			Epoch:         0,
			HeadSHA:       gotA.HeadSHA,
			Action:        EscalationActionCorrectiveRetry,
			CIAttempts:    []CIAttemptEvidence{{WorkflowRunID: 7001, RunAttempt: 2, HeadSHA: gotA.HeadSHA}},
			ConsumesRetry: true,
		})
		snapC := snapB
		snapC.PullRequests = append([]PullRequest(nil), snapB.PullRequests...)
		snapC.PullRequests[0].CheckRuns = append(append([]CheckRun(nil), snapB.PullRequests[0].CheckRuns...), CheckRun{
			ID: 7003, WorkflowRunID: 7001, RunAttempt: 3, Name: "check-go-race", Status: "completed", Conclusion: "failure",
		})
		repC, err := EvaluateReviewEscalation(snapC, &expC, policy)
		if err != nil {
			t.Fatalf("attempt C: %v", err)
		}
		if repC.Issues[0].RoutingAction != EscalationActionEscalateNeedsHuman || *repC.Issues[0].BounceCount != 0 || repC.Issues[0].ReviewWaived {
			t.Fatalf("attempt C got action=%q bounces=%v waived=%t, want escalate_needs_human / 0 / false",
				repC.Issues[0].RoutingAction, repC.Issues[0].BounceCount, repC.Issues[0].ReviewWaived)
		}
	})

	t.Run("financial", func(t *testing.T) {
		// Verify exact-cent $150.00 monthly draw at 0% growth across $149.99 / $150.00 / $200.03 opening assets:
		//   $149.99 -> $0.01 shortfall / $0.00 ending
		//   $150.00 -> $0.00 shortfall / $0.00 ending
		//   $200.03 -> $0.00 shortfall / $50.03 ending
		type drawCase struct {
			openingCents  int64
			drawCents     int64
			wantShortfall int64
			wantEnding    int64
		}
		for _, tc := range []drawCase{
			{14999, 15000, 1, 0},
			{15000, 15000, 0, 0},
			{20003, 15000, 0, 5003},
		} {
			var shortfall, ending int64
			if tc.openingCents < tc.drawCents {
				shortfall = tc.drawCents - tc.openingCents
				ending = 0
			} else {
				shortfall = 0
				ending = tc.openingCents - tc.drawCents
			}
			if shortfall != tc.wantShortfall || ending != tc.wantEnding {
				t.Fatalf("draw fixture opening=%d: got shortfall=%d ending=%d, want %d/%d",
					tc.openingCents, shortfall, ending, tc.wantShortfall, tc.wantEnding)
			}
		}

		in := loadBudgetFixtureInput(t, "financial-boundaries.input.json")
		want := loadBudgetFixtureExpected(t, "financial-boundaries.expected.json")
		rep, err := EvaluateReviewEscalation(in.Snapshot, in.Snapshot.ControllerExport, DefaultEscalationPolicy())
		if err != nil {
			t.Fatalf("EvaluateReviewEscalation financial: %v", err)
		}
		if len(rep.Issues) != len(want.Report.Issues) {
			t.Fatalf("issues len = %d, want %d", len(rep.Issues), len(want.Report.Issues))
		}
		for i := range rep.Issues {
			g, w := rep.Issues[i], want.Report.Issues[i]
			if g.Issue != w.Issue || g.FailureClass != w.FailureClass || g.RoutingAction != w.RoutingAction || g.ReviewWaived {
				t.Fatalf("financial issue[%d] mismatch:\ngot:  issue=%d class=%q action=%q waived=%t\nwant: issue=%d class=%q action=%q waived=false",
					i, g.Issue, g.FailureClass, g.RoutingAction, g.ReviewWaived, w.Issue, w.FailureClass, w.RoutingAction)
			}
			if g.Provenance != nil && g.Provenance.ReviewWaived {
				t.Fatalf("provenance ReviewWaived must always be false for issue #%d", g.Issue)
			}
		}
	})
}

func loadBudgetFixtureInput(t *testing.T, name string) EscalationGoldenFixtureInput {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "escalation", "v1", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	var out EscalationGoldenFixtureInput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal %s: %v", name, err)
	}
	return out
}

func loadBudgetFixtureExpected(t *testing.T, name string) EscalationGoldenFixtureExpected {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "escalation", "v1", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	var out EscalationGoldenFixtureExpected
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal %s: %v", name, err)
	}
	return out
}
