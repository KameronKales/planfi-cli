package factorycontrol

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func loadC8FixtureInput(t *testing.T) CapabilityGraphCorpusFixtureInput {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "capability-graph", "v1", "c8-beyond-windows.input.json"))
	if err != nil {
		t.Fatalf("read C8 fixture: %v", err)
	}
	var fix CapabilityGraphCorpusFixtureInput
	if err := json.Unmarshal(raw, &fix); err != nil {
		t.Fatalf("unmarshal C8 fixture: %v", err)
	}
	return fix
}

func cloneCapabilityGraphInput(t *testing.T, in CapabilityGraphInput) CapabilityGraphInput {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal clone input: %v", err)
	}
	var out CapabilityGraphInput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal clone input: %v", err)
	}
	return out
}

func hasGapCode(gaps []CapabilityGraphGap, code string) bool {
	for _, g := range gaps {
		if g.Code == code {
			return true
		}
	}
	return false
}

func findSliceEvidence(slices []CapabilityGraphSliceEvidence, key string) *CapabilityGraphSliceEvidence {
	for i := range slices {
		if slices[i].SliceKey == key {
			return &slices[i]
		}
	}
	return nil
}

func findIssueObs(in *CapabilityGraphInput, num int) *CapabilityGraphIssueObservation {
	for i := range in.Issues {
		if in.Issues[i].Number == num {
			return &in.Issues[i]
		}
	}
	return nil
}

func findPRObs(in *CapabilityGraphInput, num int) *CapabilityGraphPRObservation {
	for i := range in.PullRequests {
		if in.PullRequests[i].Number == num {
			return &in.PullRequests[i]
		}
	}
	return nil
}

func boolPtrCG(v bool) *bool { return &v }

func TestCapabilityGraphV1AuthorityAndEdges(t *testing.T) {
	baseFix := loadC8FixtureInput(t)

	t.Run("c8_fixture_comment_page_2_declaration_and_10_of_10_proved", func(t *testing.T) {
		ev := ResolveParentCapabilityEvidence(baseFix.Input, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !ev.ClosureProved {
			t.Fatalf("expected C8 closure proved, got gaps=%+v", ev.Gaps)
		}
		if ev.DeclaredRequiredCount != 10 || ev.ProvedMergedCount != 10 {
			t.Fatalf("expected 10/10 required slices merged, got %d/%d", ev.ProvedMergedCount, ev.DeclaredRequiredCount)
		}
		if len(ev.Gaps) != 0 {
			t.Fatalf("expected zero gaps for C8 fixture, got %+v", ev.Gaps)
		}
		if !ev.AllPrerequisitesVerified || len(ev.Prerequisites) != 1 || ev.Prerequisites[0].Prerequisite.Number != 778 {
			t.Fatalf("expected verified prerequisite #778, got %+v", ev.Prerequisites)
		}
		if !ev.Prerequisites[0].LegacyAccepted {
			t.Fatalf("expected C7 #778 legacy report to be accepted")
		}
		if !ev.ClosureDigest.Actionable || len(ev.ClosureDigest.Digest) != 64 {
			t.Fatalf("expected actionable 64-hex closure_digest, got %+v", ev.ClosureDigest)
		}
	})

	t.Run("comment_page_2_missing_unreadable_or_overrun", func(t *testing.T) {
		// Case 1: Page 1 indicates has_next_page=true but page 2 is missing.
		inMissing := cloneCapabilityGraphInput(t, baseFix.Input)
		parent := findIssueObs(&inMissing, 779)
		parent.CommentPages = parent.CommentPages[:1]
		ev := ResolveParentCapabilityEvidence(inMissing, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if ev.ClosureProved || !hasGapCode(ev.Gaps, CapabilityGraphGapCommentPageUnreadable) {
			t.Fatalf("expected comment_page_unreadable for missing page 2, got proved=%v gaps=%+v", ev.ClosureProved, ev.Gaps)
		}

		// Case 2: Page 2 has explicit read_error.
		inErr := cloneCapabilityGraphInput(t, baseFix.Input)
		parentErr := findIssueObs(&inErr, 779)
		parentErr.CommentPages[1].ReadError = "502 bad gateway"
		evErr := ResolveParentCapabilityEvidence(inErr, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evErr.ClosureProved || !hasGapCode(evErr.Gaps, CapabilityGraphGapCommentPageUnreadable) {
			t.Fatalf("expected comment_page_unreadable for page 2 read_error, got proved=%v gaps=%+v", evErr.ClosureProved, evErr.Gaps)
		}

		// Case 3: Comment page exceeds MaxCommentPages policy bound.
		inOver := cloneCapabilityGraphInput(t, baseFix.Input)
		inOver.Policy.MaxCommentPages = 1
		evOver := ResolveParentCapabilityEvidence(inOver, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evOver.ClosureProved || !hasGapCode(evOver.Gaps, CapabilityGraphGapCommentPageUnreadable) {
			t.Fatalf("expected comment_page_unreadable on MaxCommentPages overrun, got proved=%v gaps=%+v", evOver.ClosureProved, evOver.Gaps)
		}
	})

	t.Run("forged_declaration_from_untrusted_actor", func(t *testing.T) {
		// Forged decomposition by untrusted actor when no trusted decomposition exists.
		in := cloneCapabilityGraphInput(t, baseFix.Input)
		parent := findIssueObs(&in, 779)
		parent.CommentPages[1].Comments[0].Author = "stranger"
		parent.CommentPages[1].Comments[0].AuthorAssociation = "NONE"
		ev := ResolveParentCapabilityEvidence(in, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if ev.ClosureProved || !hasGapCode(ev.Gaps, CapabilityGraphGapAuthorityUnproved) {
			t.Fatalf("expected authority_unproved for forged decomposition, got proved=%v gaps=%+v", ev.ClosureProved, ev.Gaps)
		}
		if ev.IgnoredUntrustedEvidence < 1 {
			t.Fatalf("expected IgnoredUntrustedEvidence >= 1, got %d", ev.IgnoredUntrustedEvidence)
		}

		// Forged decomposition posted alongside a valid trusted decomposition must be ignored (no DoS).
		inCoexist := cloneCapabilityGraphInput(t, baseFix.Input)
		pCo := findIssueObs(&inCoexist, 779)
		pCo.CommentPages[1].Comments = append(pCo.CommentPages[1].Comments, Comment{
			ID:                999001,
			Author:            "troll",
			AuthorAssociation: "CONTRIBUTOR",
			Body:              `<!-- planfi-decomposition: {"capability_issue":779,"slices":[{"key":"evil:fake"}]} -->`,
			CreatedAt:         time.Date(2026, 9, 15, 0, 0, 0, 0, time.UTC),
		})
		evCo := ResolveParentCapabilityEvidence(inCoexist, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !evCo.ClosureProved || evCo.ProvedMergedCount != 10 {
			t.Fatalf("untrusted forged comment must not overwrite or DoS trusted decomposition, got proved=%v merged=%d gaps=%+v",
				evCo.ClosureProved, evCo.ProvedMergedCount, evCo.Gaps)
		}
		if evCo.IgnoredUntrustedEvidence < 1 {
			t.Fatalf("expected forged comment counted in IgnoredUntrustedEvidence, got %d", evCo.IgnoredUntrustedEvidence)
		}

		// Forged completeness report from untrusted actor on prerequisite.
		inPrereq := cloneCapabilityGraphInput(t, baseFix.Input)
		c7 := findIssueObs(&inPrereq, 778)
		c7.CompletenessReports = nil
		c7.CommentPages[0].Comments[0].AuthorAssociation = "FIRST_TIME_CONTRIBUTOR"
		evPrereq := ResolveParentCapabilityEvidence(inPrereq, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evPrereq.ClosureProved || !hasGapCode(evPrereq.Gaps, CapabilityGraphGapAuthorityUnproved) {
			t.Fatalf("expected authority_unproved for untrusted prerequisite report, got proved=%v gaps=%+v", evPrereq.ClosureProved, evPrereq.Gaps)
		}
	})

	t.Run("ignore_untrusted_child_claims", func(t *testing.T) {
		baseline := ResolveParentCapabilityEvidence(baseFix.Input, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		for _, tc := range []struct {
			name   string
			parent int
			key    string
		}{
			{"extra_slice", 779, "extra"},
			{"copied_key", 779, "cap-779:s10"},
			{"prerequisite_slice", 778, "extra"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				in := cloneCapabilityGraphInput(t, baseFix.Input)
				in.Issues = append(in.Issues, CapabilityGraphIssueObservation{Issue: Issue{
					Number: 99999, Repository: baseFix.TargetParent.Repository, AuthorAssociation: "NONE",
					Body: fmt.Sprintf(`<!-- planfi-slice-meta: {"parent_capability":%d,"slice_key":%q} -->`, tc.parent, tc.key),
				}})
				ev := ResolveParentCapabilityEvidence(in, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
				if !ev.ClosureProved || ev.DeclaredRequiredCount != 10 || ev.ProvedMergedCount != 10 || len(ev.Gaps) != 0 {
					t.Fatalf("expected proved 10/10 closure, got %d/%d, gaps %v", ev.ProvedMergedCount, ev.DeclaredRequiredCount, ev.Gaps)
				}
				if ev.IgnoredUntrustedEvidence <= baseline.IgnoredUntrustedEvidence || !ev.ClosureDigest.Actionable || ev.ClosureDigest.Digest != baseline.ClosureDigest.Digest {
					t.Fatalf("expected ignored evidence and original digest, got ignored=%d digest=%q", ev.IgnoredUntrustedEvidence, ev.ClosureDigest.Digest)
				}
			})
		}
	})

	t.Run("parent_declared_untrusted_subissue", func(t *testing.T) {
		in := cloneCapabilityGraphInput(t, baseFix.Input)
		findIssueObs(&in, 1095).AuthorAssociation = "NONE"
		ev := ResolveParentCapabilityEvidence(in, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		for _, gap := range ev.Gaps {
			if gap.Issue == 1095 && gap.Code == CapabilityGraphGapAuthorityUnproved && !ev.ClosureProved && ev.ProvedMergedCount == 9 {
				return
			}
		}
		t.Fatalf("expected unproved authority on declared child #1095, got %d merges, gaps %v", ev.ProvedMergedCount, ev.Gaps)
	})

	t.Run("live_mode_requires_explicit_author_association_and_repository", func(t *testing.T) {
		// Empty AuthorAssociation on PR rejected in live mode even though legacy isTrustedAssociation("") is true.
		inEmptyAssoc := cloneCapabilityGraphInput(t, baseFix.Input)
		inEmptyAssoc.LiveMode = true
		findPRObs(&inEmptyAssoc, 2095).AuthorAssociation = ""
		evAssoc := ResolveParentCapabilityEvidence(inEmptyAssoc, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evAssoc.ProvedMergedCount != 9 || evAssoc.ClosureProved || !hasGapCode(evAssoc.Gaps, CapabilityGraphGapAuthorityUnproved) {
			t.Fatalf("expected 9/10 and authority_unproved for empty live-mode PR author_association, got merged=%d proved=%v gaps=%+v",
				evAssoc.ProvedMergedCount, evAssoc.ClosureProved, evAssoc.Gaps)
		}

		// Empty HeadRepoFullName on PR rejected in live mode.
		inEmptyHead := cloneCapabilityGraphInput(t, baseFix.Input)
		inEmptyHead.LiveMode = true
		findPRObs(&inEmptyHead, 2095).HeadRepoFullName = ""
		evHead := ResolveParentCapabilityEvidence(inEmptyHead, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evHead.ProvedMergedCount != 9 || evHead.ClosureProved || !hasGapCode(evHead.Gaps, CapabilityGraphGapAuthorityUnproved) {
			t.Fatalf("expected 9/10 and authority_unproved for empty live-mode PR head_repo_full_name, got merged=%d proved=%v gaps=%+v",
				evHead.ProvedMergedCount, evHead.ClosureProved, evHead.Gaps)
		}

		// Empty Repository on child issue rejected in live mode.
		inEmptyRepo := cloneCapabilityGraphInput(t, baseFix.Input)
		inEmptyRepo.LiveMode = true
		findIssueObs(&inEmptyRepo, 1095).Repository = ""
		evRepo := ResolveParentCapabilityEvidence(inEmptyRepo, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evRepo.ProvedMergedCount != 9 || evRepo.ClosureProved || !hasGapCode(evRepo.Gaps, CapabilityGraphGapAuthorityUnproved) {
			t.Fatalf("expected 9/10 and authority_unproved for empty live-mode child repository, got merged=%d proved=%v gaps=%+v",
				evRepo.ProvedMergedCount, evRepo.ClosureProved, evRepo.Gaps)
		}
	})

	t.Run("fork_pr_rejected_zero_merge_credit", func(t *testing.T) {
		in := cloneCapabilityGraphInput(t, baseFix.Input)
		pr := findPRObs(&in, 2095)
		pr.HeadRepoFullName = "attacker/planfi-cli"
		ev := ResolveParentCapabilityEvidence(in, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if ev.ProvedMergedCount != 9 || ev.ClosureProved || ev.ClosureDigest.Actionable {
			t.Fatalf("fork PR must give zero merge credit (9/10), got merged=%d proved=%v", ev.ProvedMergedCount, ev.ClosureProved)
		}
		s10 := findSliceEvidence(ev.Slices, "cap-779:s10")
		if s10 == nil || s10.Merged || !hasGapCode(s10.Gaps, CapabilityGraphGapAuthorityUnproved) {
			t.Fatalf("expected authority_unproved gap on cap-779:s10, got %+v", s10)
		}
	})

	t.Run("lookalike_repository_rejected_zero_merge_credit", func(t *testing.T) {
		in := cloneCapabilityGraphInput(t, baseFix.Input)
		c10 := findIssueObs(&in, 1095)
		c10.Edges[0].PRRepository = "synthetic/planfi-cli-lookalike"
		pr := findPRObs(&in, 2095)
		pr.Repository = "synthetic/planfi-cli-lookalike"
		pr.BaseRepoFullName = "synthetic/planfi-cli-lookalike"
		pr.HeadRepoFullName = "synthetic/planfi-cli-lookalike"
		pr.ClosingRefs = nil
		ev := ResolveParentCapabilityEvidence(in, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if ev.ProvedMergedCount != 9 || ev.ClosureProved {
			t.Fatalf("lookalike repo PR must yield 9/10, got merged=%d proved=%v", ev.ProvedMergedCount, ev.ClosureProved)
		}
		s10 := findSliceEvidence(ev.Slices, "cap-779:s10")
		if s10 == nil || s10.Merged || !hasGapCode(s10.Gaps, CapabilityGraphGapAuthorityUnproved) {
			t.Fatalf("expected authority_unproved for lookalike repo, got %+v", s10)
		}
	})

	t.Run("incidental_pr_mention_and_policy_narrowed_edge_sources", func(t *testing.T) {
		// Incidental PR body/title/branch mention with no closing relation and no receipt.
		inInc := cloneCapabilityGraphInput(t, baseFix.Input)
		c10 := findIssueObs(&inInc, 1095)
		c10.Edges = nil
		pr := findPRObs(&inInc, 2095)
		pr.ClosingRefs = nil
		pr.Body = "Follow-up work referencing #1095 (incidental mention only)."
		pr.Title = "chore: incidental mention #1095"
		pr.HeadRef = "chore/notes-1095"
		evInc := ResolveParentCapabilityEvidence(inInc, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evInc.ProvedMergedCount != 9 || evInc.ClosureProved {
			t.Fatalf("incidental PR mention must give zero merge credit, got merged=%d proved=%v", evInc.ProvedMergedCount, evInc.ClosureProved)
		}
		s10 := findSliceEvidence(evInc.Slices, "cap-779:s10")
		if s10 == nil || s10.Merged || !hasGapCode(s10.Gaps, CapabilityGraphGapAssociationAmbiguous) {
			t.Fatalf("expected association_ambiguous for incidental PR mention, got %+v", s10)
		}

		// Edge with non-v1 source ("pr_title_mention") rejected with authority_unproved.
		inNonV1 := cloneCapabilityGraphInput(t, baseFix.Input)
		findIssueObs(&inNonV1, 1095).Edges[0].Source = "pr_title_mention"
		findPRObs(&inNonV1, 2095).ClosingRefs = nil
		evNonV1 := ResolveParentCapabilityEvidence(inNonV1, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evNonV1.ProvedMergedCount != 9 || evNonV1.ClosureProved || !hasGapCode(evNonV1.Gaps, CapabilityGraphGapAuthorityUnproved) {
			t.Fatalf("non-v1 edge source must yield 9/10 + authority_unproved, got merged=%d proved=%v gaps=%+v",
				evNonV1.ProvedMergedCount, evNonV1.ClosureProved, evNonV1.Gaps)
		}

		// Policy narrowed to factory_materialization_receipt rejects closing_issue_relation
		// and accepts trusted factory_materialization_receipt.
		inNarrow := cloneCapabilityGraphInput(t, baseFix.Input)
		inNarrow.Policy.AllowedEdgeSources = []string{CapabilityGraphEdgeSourceFactoryMaterializationReceipt}
		evNarrow := ResolveParentCapabilityEvidence(inNarrow, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evNarrow.ProvedMergedCount != 0 || !hasGapCode(evNarrow.Gaps, CapabilityGraphGapAuthorityUnproved) {
			t.Fatalf("policy-excluded closing_issue_relation must give 0 credit + authority_unproved, got merged=%d gaps=%+v",
				evNarrow.ProvedMergedCount, evNarrow.Gaps)
		}

		// Convert all 10 edges to trusted factory_materialization_receipt -> 10/10 proved.
		for i := range inNarrow.Issues {
			for j := range inNarrow.Issues[i].Edges {
				inNarrow.Issues[i].Edges[j].Source = CapabilityGraphEdgeSourceFactoryMaterializationReceipt
				inNarrow.Issues[i].Edges[j].ReceiptID = "rcpt-synthetic"
			}
		}
		evReceipt := ResolveParentCapabilityEvidence(inNarrow, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evReceipt.ProvedMergedCount != 10 || !evReceipt.ClosureProved {
			t.Fatalf("trusted factory_materialization_receipt must satisfy narrowed policy, got merged=%d proved=%v gaps=%+v",
				evReceipt.ProvedMergedCount, evReceipt.ClosureProved, evReceipt.Gaps)
		}
	})

	t.Run("ambiguous_substitution_and_conflicting_ownership_rejected", func(t *testing.T) {
		// Two child issues claim the same slice_key.
		inDup := cloneCapabilityGraphInput(t, baseFix.Input)
		dupChild := *findIssueObs(&inDup, 1095)
		dupChild.Number = 1999
		dupChild.Edges = nil
		inDup.Issues = append(inDup.Issues, dupChild)
		evDup := ResolveParentCapabilityEvidence(inDup, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evDup.ProvedMergedCount != 9 || evDup.ClosureProved || !hasGapCode(evDup.Gaps, CapabilityGraphGapAssociationAmbiguous) {
			t.Fatalf("duplicate slice_key substitution must emit association_ambiguous and 9/10, got merged=%d proved=%v gaps=%+v",
				evDup.ProvedMergedCount, evDup.ClosureProved, evDup.Gaps)
		}

		// Edge slice_key disagreeing with child slice_key emits association_ambiguous.
		inKeySwap := cloneCapabilityGraphInput(t, baseFix.Input)
		findIssueObs(&inKeySwap, 1095).Edges[0].SliceKey = "cap-779:s09"
		evKeySwap := ResolveParentCapabilityEvidence(inKeySwap, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evKeySwap.ProvedMergedCount != 9 || evKeySwap.ClosureProved || !hasGapCode(evKeySwap.Gaps, CapabilityGraphGapAssociationAmbiguous) {
			t.Fatalf("edge slice_key mismatch must emit association_ambiguous and 9/10, got merged=%d proved=%v gaps=%+v",
				evKeySwap.ProvedMergedCount, evKeySwap.ClosureProved, evKeySwap.Gaps)
		}

		// PR with conflicting multiple ClosingRefs rejected by ResolvePROwnership.
		inConf := cloneCapabilityGraphInput(t, baseFix.Input)
		pr := findPRObs(&inConf, 2095)
		pr.ClosingRefs = append(pr.ClosingRefs, ClosingIssueRef{Repository: "synthetic/planfi-cli", Issue: 1094})
		evConf := ResolveParentCapabilityEvidence(inConf, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evConf.ProvedMergedCount != 9 || evConf.ClosureProved || !hasGapCode(evConf.Gaps, CapabilityGraphGapAssociationAmbiguous) {
			t.Fatalf("conflicting closing_refs must emit association_ambiguous and 9/10, got merged=%d proved=%v gaps=%+v",
				evConf.ProvedMergedCount, evConf.ClosureProved, evConf.Gaps)
		}
	})

	t.Run("wrong_base_branch_and_declared_target_branch", func(t *testing.T) {
		// Wrong base branch outside policy AllowedTargetBranches.
		inWrong := cloneCapabilityGraphInput(t, baseFix.Input)
		findPRObs(&inWrong, 2095).BaseRef = "develop"
		evWrong := ResolveParentCapabilityEvidence(inWrong, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evWrong.ProvedMergedCount != 9 || evWrong.ClosureProved || !hasGapCode(evWrong.Gaps, CapabilityGraphGapRevisionUnproved) {
			t.Fatalf("wrong base branch must give 9/10 + revision_unproved, got merged=%d proved=%v gaps=%+v",
				evWrong.ProvedMergedCount, evWrong.ClosureProved, evWrong.Gaps)
		}

		// Declared slice target branch release/v1 rejects main and accepts release/v1.
		inDecl := cloneCapabilityGraphInput(t, baseFix.Input)
		inDecl.Policy.AllowedTargetBranches = []string{"main", "release/v1"}
		optsDecl := CapabilityGraphEvidenceOptions{
			SliceRequirements: map[string]CapabilityGraphSliceRequirement{
				"cap-779:s10": {TargetBranch: "release/v1"},
			},
		}
		evDeclMismatch := ResolveParentCapabilityEvidence(inDecl, baseFix.TargetParent, optsDecl)
		if evDeclMismatch.ProvedMergedCount != 9 || !hasGapCode(evDeclMismatch.Gaps, CapabilityGraphGapRevisionUnproved) {
			t.Fatalf("expected revision_unproved when PR targets main instead of declared release/v1, got merged=%d gaps=%+v",
				evDeclMismatch.ProvedMergedCount, evDeclMismatch.Gaps)
		}
		findPRObs(&inDecl, 2095).BaseRef = "release/v1"
		evDeclOK := ResolveParentCapabilityEvidence(inDecl, baseFix.TargetParent, optsDecl)
		if evDeclOK.ProvedMergedCount != 10 || !evDeclOK.ClosureProved {
			t.Fatalf("expected 10/10 when PR targets declared release/v1, got merged=%d proved=%v gaps=%+v",
				evDeclOK.ProvedMergedCount, evDeclOK.ClosureProved, evDeclOK.Gaps)
		}
	})

	t.Run("unreachable_and_short_merge_sha_rejected", func(t *testing.T) {
		// Merge commit unreachable from target branch.
		inUnreach := cloneCapabilityGraphInput(t, baseFix.Input)
		findPRObs(&inUnreach, 2095).MergeCommitReachable = boolPtrCG(false)
		evUnreach := ResolveParentCapabilityEvidence(inUnreach, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evUnreach.ProvedMergedCount != 9 || evUnreach.ClosureProved || !hasGapCode(evUnreach.Gaps, CapabilityGraphGapRevisionUnproved) {
			t.Fatalf("unreachable merge SHA must yield 9/10 + revision_unproved, got merged=%d proved=%v gaps=%+v",
				evUnreach.ProvedMergedCount, evUnreach.ClosureProved, evUnreach.Gaps)
		}

		// Reachability nil (unproved) fails closed.
		inNilReach := cloneCapabilityGraphInput(t, baseFix.Input)
		findPRObs(&inNilReach, 2095).MergeCommitReachable = nil
		evNilReach := ResolveParentCapabilityEvidence(inNilReach, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evNilReach.ProvedMergedCount != 9 || !hasGapCode(evNilReach.Gaps, CapabilityGraphGapRevisionUnproved) {
			t.Fatalf("nil merge_commit_reachable must fail closed with revision_unproved, got merged=%d gaps=%+v",
				evNilReach.ProvedMergedCount, evNilReach.Gaps)
		}

		// Short 7-char merge commit SHA rejected.
		inShort := cloneCapabilityGraphInput(t, baseFix.Input)
		findPRObs(&inShort, 2095).MergeCommitSHA = "c800000"
		evShort := ResolveParentCapabilityEvidence(inShort, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evShort.ProvedMergedCount != 9 || !hasGapCode(evShort.Gaps, CapabilityGraphGapRevisionUnproved) {
			t.Fatalf("short merge_commit_sha must fail closed with revision_unproved, got merged=%d gaps=%+v",
				evShort.ProvedMergedCount, evShort.Gaps)
		}
	})

	t.Run("unmerged_closed_child_and_authenticated_open_pr_vs_failed_lookup", func(t *testing.T) {
		// Case 1: Closed child #1095 with closed-unmerged PR -> 9/10, revision_unproved, not known outstanding.
		inClosedUnmerged := cloneCapabilityGraphInput(t, baseFix.Input)
		pr := findPRObs(&inClosedUnmerged, 2095)
		pr.State = "closed"
		pr.Merged = false
		pr.MergeCommitSHA = ""
		evCU := ResolveParentCapabilityEvidence(inClosedUnmerged, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evCU.ProvedMergedCount != 9 || evCU.ClosureProved || evCU.ClosureDigest.Actionable {
			t.Fatalf("closed child with unmerged PR must give 9/10 and zero digest, got merged=%d proved=%v", evCU.ProvedMergedCount, evCU.ClosureProved)
		}
		s10CU := findSliceEvidence(evCU.Slices, "cap-779:s10")
		if s10CU == nil || s10CU.KnownOutstandingMerge || !hasGapCode(s10CU.Gaps, CapabilityGraphGapRevisionUnproved) {
			t.Fatalf("expected revision_unproved without KnownOutstandingMerge, got %+v", s10CU)
		}

		// Case 2: Closed child #1095 with authenticated, fully observed OPEN PR -> 9/10, KnownOutstandingMerge=true, ZERO coverage gap!
		inOpenOnClosed := cloneCapabilityGraphInput(t, baseFix.Input)
		prOpen := findPRObs(&inOpenOnClosed, 2095)
		prOpen.State = "open"
		prOpen.Observation = &TargetObservationCompleteness{Complete: boolPtrCG(true)}
		prOpen.Merged = false
		prOpen.MergeCommitSHA = ""
		prOpen.MergeCommitReachable = nil
		evOC := ResolveParentCapabilityEvidence(inOpenOnClosed, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evOC.ProvedMergedCount != 9 || evOC.ClosureProved || evOC.ClosureDigest.Actionable {
			t.Fatalf("authenticated open PR on closed child must give 9/10 and not proved, got merged=%d proved=%v", evOC.ProvedMergedCount, evOC.ClosureProved)
		}
		s10OC := findSliceEvidence(evOC.Slices, "cap-779:s10")
		if s10OC == nil || !s10OC.KnownOutstandingMerge || len(s10OC.OpenPRs) != 1 || s10OC.OpenPRs[0] != 2095 || len(s10OC.Gaps) != 0 {
			t.Fatalf("authenticated open PR must report KnownOutstandingMerge with zero coverage gaps, got %+v", s10OC)
		}
		if len(evOC.Gaps) != 0 {
			t.Fatalf("expected zero parent-level coverage gaps for known outstanding merge, got %+v", evOC.Gaps)
		}

		// Case 2b: Open child #1095 with authenticated, fully observed OPEN PR -> 9/10, KnownOutstandingMerge=true, ZERO coverage gap!
		inOpenOnOpen := cloneCapabilityGraphInput(t, inOpenOnClosed)
		findIssueObs(&inOpenOnOpen, 1095).State = "open"
		evOO := ResolveParentCapabilityEvidence(inOpenOnOpen, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		s10OO := findSliceEvidence(evOO.Slices, "cap-779:s10")
		if evOO.ProvedMergedCount != 9 || s10OO == nil || !s10OO.KnownOutstandingMerge || len(s10OO.Gaps) != 0 || len(evOO.Gaps) != 0 {
			t.Fatalf("authenticated open PR on open child must report KnownOutstandingMerge with zero gaps, got slice=%+v parentGaps=%+v", s10OO, evOO.Gaps)
		}

		for _, tc := range []struct {
			name        string
			observation *TargetObservationCompleteness
			state       string
		}{
			{"missing_observation", nil, "open"},
			{"missing_complete", &TargetObservationCompleteness{}, "open"},
			{"incomplete", &TargetObservationCompleteness{Complete: boolPtrCG(false)}, "open"},
			{"missing_state", &TargetObservationCompleteness{Complete: boolPtrCG(true)}, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				in := cloneCapabilityGraphInput(t, inOpenOnClosed)
				pr := findPRObs(&in, 2095)
				pr.State, pr.Observation = tc.state, tc.observation
				ev := ResolveParentCapabilityEvidence(in, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
				slice := findSliceEvidence(ev.Slices, "cap-779:s10")
				if slice == nil || slice.KnownOutstandingMerge || !hasGapCode(slice.Gaps, CapabilityGraphGapSourceUnavailable) {
					t.Fatalf("expected PR coverage gap, got %+v", slice)
				}
			})
		}

		// Case 3: Failed PR lookup produces scoped source_unavailable gap (NOT KnownOutstandingMerge).
		inLookupFail := cloneCapabilityGraphInput(t, baseFix.Input)
		prFail := findPRObs(&inLookupFail, 2095)
		prFail.LookupFailed = true
		prFail.LookupError = "503 service unavailable"
		evLF := ResolveParentCapabilityEvidence(inLookupFail, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		s10LF := findSliceEvidence(evLF.Slices, "cap-779:s10")
		if s10LF == nil || s10LF.KnownOutstandingMerge || !hasGapCode(s10LF.Gaps, CapabilityGraphGapSourceUnavailable) {
			t.Fatalf("failed PR lookup must report scoped source_unavailable gap, got %+v", s10LF)
		}

		// Case 4: Missing PR observation produces scoped source_unavailable gap.
		inMissingPR := cloneCapabilityGraphInput(t, baseFix.Input)
		filteredPRs := make([]CapabilityGraphPRObservation, 0, len(inMissingPR.PullRequests))
		for _, pr := range inMissingPR.PullRequests {
			if pr.Number != 2095 {
				filteredPRs = append(filteredPRs, pr)
			}
		}
		inMissingPR.PullRequests = filteredPRs
		evMP := ResolveParentCapabilityEvidence(inMissingPR, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		s10MP := findSliceEvidence(evMP.Slices, "cap-779:s10")
		if s10MP == nil || s10MP.KnownOutstandingMerge || !hasGapCode(s10MP.Gaps, CapabilityGraphGapSourceUnavailable) {
			t.Fatalf("missing PR observation must report scoped source_unavailable gap, got %+v", s10MP)
		}
	})

	t.Run("multi_pr_slice_counts_once_only_after_all_required_prs_proved", func(t *testing.T) {
		in := cloneCapabilityGraphInput(t, baseFix.Input)
		c10 := findIssueObs(&in, 1095)
		secondPR := *findPRObs(&in, 2095)
		secondPR.Number = 2096
		secondPR.Title = "feat(synthetic): implement C8 slice 10 part 2 (#1095)"
		secondPR.MergeCommitSHA = "c800000000000000000000000000000000002096"
		secondPR.HeadSHA = secondPR.MergeCommitSHA
		secondPR.State = "open"
		secondPR.Observation = &TargetObservationCompleteness{Complete: boolPtrCG(true)}
		secondPR.Merged = false
		secondPR.MergeCommitReachable = nil

		c10.Edges = append(c10.Edges, CapabilityGraphEdge{
			Source:            CapabilityGraphEdgeSourceClosingIssueRelation,
			Issue:             CapabilityGraphRepoIssueRef{Repository: "synthetic/planfi-cli", Number: 1095},
			PRRepository:      "synthetic/planfi-cli",
			PRNumber:          2096,
			Author:            "factory-builder",
			AuthorAssociation: "COLLABORATOR",
			SliceKey:          "cap-779:s10",
		})
		in.PullRequests = append(in.PullRequests, secondPR)

		opts := CapabilityGraphEvidenceOptions{
			SliceRequirements: map[string]CapabilityGraphSliceRequirement{
				"cap-779:s10": {RequiredPRCount: 2},
			},
		}

		// With only 1 of 2 PRs merged and 2nd PR authenticated open -> 9/10, KnownOutstandingMerge=true.
		evPartial := ResolveParentCapabilityEvidence(in, baseFix.TargetParent, opts)
		if evPartial.ProvedMergedCount != 9 || evPartial.ClosureProved {
			t.Fatalf("multi-PR slice with 1/2 merged must yield 9/10, got %d/%d proved=%v",
				evPartial.ProvedMergedCount, evPartial.DeclaredRequiredCount, evPartial.ClosureProved)
		}
		s10P := findSliceEvidence(evPartial.Slices, "cap-779:s10")
		if s10P == nil || s10P.Merged || !s10P.KnownOutstandingMerge || len(s10P.ProvedPRs) != 1 || len(s10P.OpenPRs) != 1 {
			t.Fatalf("expected 1 proved PR + 1 open PR on multi-PR slice, got %+v", s10P)
		}

		// Merge the 2nd PR -> slice counts ONCE (10/10, NOT 11/10) with both PRs sorted.
		pr2 := findPRObs(&in, 2096)
		pr2.State = "closed"
		pr2.Merged = true
		pr2.MergeCommitSHA = "c800000000000000000000000000000000002096"
		pr2.MergeCommitReachable = boolPtrCG(true)

		evFull := ResolveParentCapabilityEvidence(in, baseFix.TargetParent, opts)
		if evFull.DeclaredRequiredCount != 10 || evFull.ProvedMergedCount != 10 || !evFull.ClosureProved {
			t.Fatalf("multi-PR slice must count once (10/10) once all required PRs merge, got %d/%d proved=%v gaps=%+v",
				evFull.ProvedMergedCount, evFull.DeclaredRequiredCount, evFull.ClosureProved, evFull.Gaps)
		}
		s10F := findSliceEvidence(evFull.Slices, "cap-779:s10")
		if s10F == nil || !s10F.Merged || len(s10F.ProvedPRs) != 2 || s10F.ProvedPRs[0].Number != 2095 || s10F.ProvedPRs[1].Number != 2096 {
			t.Fatalf("expected 2 sorted proved PRs on cap-779:s10, got %+v", s10F)
		}
	})

	t.Run("transitive_prerequisites_cycles_depth_node_bounds_and_report_checks", func(t *testing.T) {
		// Transitive chain #779 -> #778 -> #777 (both verified).
		inChain := cloneCapabilityGraphInput(t, baseFix.Input)
		c7 := findIssueObs(&inChain, 778)
		c7.Capability.DependsOn = []int{777}
		c6 := *c7
		c6.Number = 777
		c6.Title = "Synthetic prerequisite C6"
		c6.Capability = &CapabilityMeta{
			AcceptanceCriteria: []AcceptanceCriterion{
				{ID: "AC-1", Description: "C6 baseline", Required: true},
			},
		}
		c6Rep := CompletenessReport{
			CapabilityIssue:  777,
			VerificationSHA:  "7770000000000000000000000000000000000001",
			Verdict:          "complete",
			CriteriaTotal:    1,
			CriteriaVerified: 1,
			Criteria: []CriterionEvidence{
				{Criterion: "AC-1", Status: CriterionImplementedVerified, Evidence: "verified C6", VerifiedSHA: "7770000000000000000000000000000000000001"},
			},
			VerifiedAt: time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC),
		}
		c6RepRaw, _ := json.Marshal(c6Rep)
		c6.CompletenessReports = []CompletenessReport{c6Rep}
		c6.CommentPages = []CapabilityGraphCommentPage{
			{
				Page: 1,
				Comments: []Comment{
					{
						ID:                77701,
						Author:            "factory-verifier",
						AuthorAssociation: "COLLABORATOR",
						Body:              "<!-- planfi-completeness-report: " + string(c6RepRaw) + " -->",
						CreatedAt:         c6Rep.VerifiedAt,
					},
				},
			},
		}
		inChain.Issues = append(inChain.Issues, c6)

		evChain := ResolveParentCapabilityEvidence(inChain, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !evChain.ClosureProved || len(evChain.Prerequisites) != 2 || evChain.Prerequisites[0].Prerequisite.Number != 777 || evChain.Prerequisites[1].Prerequisite.Number != 778 {
			t.Fatalf("expected transitive chain [777, 778] verified, got proved=%v prereqs=%+v gaps=%+v",
				evChain.ClosureProved, evChain.Prerequisites, evChain.Gaps)
		}

		// Depth overrun: MaxGraphDepth=1 blocks #777 at depth 2 with source_unavailable.
		inDepth := cloneCapabilityGraphInput(t, inChain)
		inDepth.Policy.MaxGraphDepth = 1
		evDepth := ResolveParentCapabilityEvidence(inDepth, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evDepth.ClosureProved || !hasGapCode(evDepth.Gaps, CapabilityGraphGapSourceUnavailable) {
			t.Fatalf("expected source_unavailable on MaxGraphDepth overrun, got proved=%v gaps=%+v", evDepth.ClosureProved, evDepth.Gaps)
		}

		// Node overrun: MaxGraphNodes=2 allows root #779 + #778, blocks #777 with source_unavailable.
		inNodes := cloneCapabilityGraphInput(t, inChain)
		inNodes.Policy.MaxGraphNodes = 2
		evNodes := ResolveParentCapabilityEvidence(inNodes, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evNodes.ClosureProved || !hasGapCode(evNodes.Gaps, CapabilityGraphGapSourceUnavailable) {
			t.Fatalf("expected source_unavailable on MaxGraphNodes overrun, got proved=%v gaps=%+v", evNodes.ClosureProved, evNodes.Gaps)
		}

		// Dependency cycle: #779 -> #778 -> #777 -> #778 emits dependency_cycle cleanly.
		inCycle := cloneCapabilityGraphInput(t, inChain)
		findIssueObs(&inCycle, 777).Capability.DependsOn = []int{778}
		evCycle := ResolveParentCapabilityEvidence(inCycle, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evCycle.ClosureProved || !hasGapCode(evCycle.Gaps, CapabilityGraphGapDependencyCycle) {
			t.Fatalf("expected dependency_cycle on cycle 778->777->778, got proved=%v gaps=%+v", evCycle.ClosureProved, evCycle.Gaps)
		}

		// Assigned reviewer mismatch on prerequisite emits authority_unproved.
		evReviewer := ResolveParentCapabilityEvidence(baseFix.Input, baseFix.TargetParent, CapabilityGraphEvidenceOptions{
			AssignedReviewerByIssue: map[CapabilityGraphRepoIssueRef]string{
				{Repository: "synthetic/planfi-cli", Number: 778}: "different-verifier",
			},
		})
		if evReviewer.ClosureProved || !hasGapCode(evReviewer.Gaps, CapabilityGraphGapAuthorityUnproved) {
			t.Fatalf("expected authority_unproved on prerequisite assigned reviewer mismatch, got proved=%v gaps=%+v", evReviewer.ClosureProved, evReviewer.Gaps)
		}

		// Prerequisite target mismatch (report targets #999 instead of #778) emits revision_unproved.
		inTargetBad := cloneCapabilityGraphInput(t, baseFix.Input)
		c7T := findIssueObs(&inTargetBad, 778)
		c7T.CompletenessReports[0].CapabilityIssue = 999
		c7T.CommentPages[0].Comments[0].Body = strings.ReplaceAll(c7T.CommentPages[0].Comments[0].Body, `"capability_issue":778`, `"capability_issue":999`)
		evTargetBad := ResolveParentCapabilityEvidence(inTargetBad, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evTargetBad.ClosureProved || !hasGapCode(evTargetBad.Gaps, CapabilityGraphGapRevisionUnproved) {
			t.Fatalf("expected revision_unproved on prerequisite target mismatch, got proved=%v gaps=%+v", evTargetBad.ClosureProved, evTargetBad.Gaps)
		}

		// Prerequisite ADR digest mismatch rejected via ValidateCompletenessReportWithOptions.
		inADRMismatch := cloneCapabilityGraphInput(t, baseFix.Input)
		findIssueObs(&inADRMismatch, 778).ADRDigestSHA256 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		evADR := ResolveParentCapabilityEvidence(inADRMismatch, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evADR.ClosureProved || !hasGapCode(evADR.Gaps, CapabilityGraphGapRevisionUnproved) {
			t.Fatalf("expected revision_unproved on prerequisite ADR digest mismatch, got proved=%v gaps=%+v", evADR.ClosureProved, evADR.Gaps)
		}

		// Legacy prerequisite report rejected when LegacyClosureProof says closure is not covered.
		evLegacyBad := ResolveParentCapabilityEvidence(baseFix.Input, baseFix.TargetParent, CapabilityGraphEvidenceOptions{
			LegacyClosureProofs: map[CapabilityGraphRepoIssueRef]CapabilityGraphLegacyClosureProof{
				{Repository: "synthetic/planfi-cli", Number: 778}: {
					RecordedRevision: "7780000000000000000000000000000000000001",
					CoversClosure:    false,
				},
			},
		})
		if evLegacyBad.ClosureProved || !hasGapCode(evLegacyBad.Gaps, CapabilityGraphGapRevisionUnproved) {
			t.Fatalf("expected revision_unproved when legacy report fails closure check, got proved=%v gaps=%+v", evLegacyBad.ClosureProved, evLegacyBad.Gaps)
		}

		// Legacy prerequisite report rejected when a prerequisite child PR merged AFTER verified_at.
		inPostMerge := cloneCapabilityGraphInput(t, baseFix.Input)
		c7Post := findIssueObs(&inPostMerge, 778)
		c7Post.SubIssues = []int{1778}
		afterVerified := time.Date(2026, 8, 16, 12, 0, 0, 0, time.UTC)
		inPostMerge.Issues = append(inPostMerge.Issues, CapabilityGraphIssueObservation{
			Issue: Issue{
				Number:            1778,
				Repository:        "synthetic/planfi-cli",
				State:             "closed",
				Author:            "factory-maintainer",
				AuthorAssociation: "OWNER",
				Slice:             &SliceMeta{ParentCapability: 778, SliceKey: "cap-778:s01"},
			},
			Edges: []CapabilityGraphEdge{
				{
					Source:            CapabilityGraphEdgeSourceClosingIssueRelation,
					Issue:             CapabilityGraphRepoIssueRef{Repository: "synthetic/planfi-cli", Number: 1778},
					PRRepository:      "synthetic/planfi-cli",
					PRNumber:          2778,
					Author:            "factory-builder",
					AuthorAssociation: "COLLABORATOR",
				},
			},
		})
		inPostMerge.PullRequests = append(inPostMerge.PullRequests, CapabilityGraphPRObservation{
			PullRequest: PullRequest{
				Number:            2778,
				Repository:        "synthetic/planfi-cli",
				State:             "closed",
				Merged:            true,
				Author:            "factory-builder",
				AuthorAssociation: "COLLABORATOR",
				HeadRepoFullName:  "synthetic/planfi-cli",
				BaseRepoFullName:  "synthetic/planfi-cli",
				BaseRef:           "main",
				ClosingRefs:       []ClosingIssueRef{{Repository: "synthetic/planfi-cli", Issue: 1778}},
				MergedAt:          &afterVerified,
			},
			DefaultBranch:        "main",
			MergeCommitSHA:       "7780000000000000000000000000000000002778",
			MergeCommitReachable: boolPtrCG(true),
		})
		evPost := ResolveParentCapabilityEvidence(inPostMerge, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evPost.ClosureProved || !hasGapCode(evPost.Gaps, CapabilityGraphGapRevisionUnproved) {
			t.Fatalf("expected revision_unproved when prerequisite child merged after legacy report verified_at, got proved=%v gaps=%+v",
				evPost.ClosureProved, evPost.Gaps)
		}
	})
}

func TestCapabilityGraphV1ClosureDigest(t *testing.T) {
	baseFix := loadC8FixtureInput(t)

	t.Run("rfc8785_canonical_utf8_no_html_escape_and_utf16_key_sort", func(t *testing.T) {
		// Verify RFC 8785 Section 3.2.3 UTF-16 code unit ordering:
		// U+1D11E (surrogate pair 0xD834 0xDD1E) sorts BEFORE U+E000 (0xE000) in UTF-16,
		// even though U+1D11E > U+E000 in Unicode scalar / UTF-8 order.
		input := map[string]any{
			"\uE000":     "private-use",
			"\U0001D11E": "musical-g-clef",
			"html":       "<script>&\"\\\b\t\n\f\r\x01</script>",
			"zero":       -0.0,
			"int":        779,
		}
		got, err := MarshalCanonicalJSONRFC8785(input)
		if err != nil {
			t.Fatalf("MarshalCanonicalJSONRFC8785: %v", err)
		}
		if bytes.HasPrefix(got, []byte{0xEF, 0xBB, 0xBF}) {
			t.Fatalf("RFC 8785 output must not contain UTF-8 BOM")
		}
		want := `{"html":"<script>&\"\\\b\t\n\f\r\u0001</script>","int":779,"zero":0,"` + "\U0001D11E" + `":"musical-g-clef","` + "\uE000" + `":"private-use"}`
		if string(got) != want {
			t.Fatalf("RFC 8785 canonical JSON mismatch:\ngot:  %s\nwant: %s", string(got), want)
		}
		if strings.Contains(string(got), `\u003c`) || strings.Contains(string(got), `\u003e`) || strings.Contains(string(got), `\u0026`) {
			t.Fatalf("RFC 8785 output must not HTML-escape <, >, &: %s", string(got))
		}
	})

	t.Run("digest_invariance_across_page_order_timestamps_tick_ids_and_unrelated_commits", func(t *testing.T) {
		baseEv := ResolveParentCapabilityEvidence(baseFix.Input, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !baseEv.ClosureDigest.Actionable {
			t.Fatalf("expected actionable base digest, got %+v", baseEv.ClosureDigest)
		}
		sum := sha256.Sum256([]byte(baseEv.ClosureDigest.CanonicalJSON))
		if wantHex := hex.EncodeToString(sum[:]); baseEv.ClosureDigest.Digest != wantHex {
			t.Fatalf("digest %q != sha256(canonical_json) %q", baseEv.ClosureDigest.Digest, wantHex)
		}

		// Permute every input slice, reverse comment pages, shift all timestamps,
		// alter ETags/ControllerExport tick metadata, and advance unrelated commits on main.
		perm := cloneCapabilityGraphInput(t, baseFix.Input)
		perm.EvaluatedAt = perm.EvaluatedAt.Add(6 * time.Hour)
		obsAt := perm.EvaluatedAt
		perm.ControllerExport = &ControllerObservationExport{
			Schema:     ControllerObservationExportSchemaV1,
			Repository: "synthetic/planfi-cli",
			ObservedAt: &obsAt,
			SnapshotID: "tick-999999",
		}
		for i, j := 0, len(perm.Issues)-1; i < j; i, j = i+1, j-1 {
			perm.Issues[i], perm.Issues[j] = perm.Issues[j], perm.Issues[i]
		}
		for i, j := 0, len(perm.PullRequests)-1; i < j; i, j = i+1, j-1 {
			perm.PullRequests[i], perm.PullRequests[j] = perm.PullRequests[j], perm.PullRequests[i]
		}
		for i := range perm.Issues {
			ts := perm.EvaluatedAt.Add(-time.Duration(i+1) * time.Minute)
			perm.Issues[i].ObservedAt = &ts
			perm.Issues[i].UpdatedAt = ts
			perm.Issues[i].ETag = "W/\"mutated-etag\""
			for a, b := 0, len(perm.Issues[i].CommentPages)-1; a < b; a, b = a+1, b-1 {
				perm.Issues[i].CommentPages[a], perm.Issues[i].CommentPages[b] = perm.Issues[i].CommentPages[b], perm.Issues[i].CommentPages[a]
			}
		}
		for i := range perm.PullRequests {
			ts := perm.EvaluatedAt.Add(-time.Duration(i+5) * time.Minute)
			perm.PullRequests[i].ObservedAt = &ts
			perm.PullRequests[i].ETag = "W/\"mutated-pr-etag\""
		}
		// Add an unrelated merged PR advancing main branch tip.
		unrelatedMergedAt := perm.EvaluatedAt.Add(-2 * time.Minute)
		perm.PullRequests = append(perm.PullRequests, CapabilityGraphPRObservation{
			PullRequest: PullRequest{
				Number:            9999,
				Repository:        "synthetic/planfi-cli",
				Title:             "docs: unrelated README typo fix",
				State:             "closed",
				Merged:            true,
				Author:            "factory-maintainer",
				AuthorAssociation: "OWNER",
				HeadRepoFullName:  "synthetic/planfi-cli",
				BaseRepoFullName:  "synthetic/planfi-cli",
				BaseRef:           "main",
				MergedAt:          &unrelatedMergedAt,
			},
			DefaultBranch:        "main",
			MergeCommitSHA:       "ffffffffffffffffffffffffffffffffffffffff",
			MergeCommitReachable: boolPtrCG(true),
		})

		permEv := ResolveParentCapabilityEvidence(perm, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !permEv.ClosureDigest.Actionable {
			t.Fatalf("expected actionable permuted digest, got %+v", permEv.ClosureDigest)
		}
		if permEv.ClosureDigest.CanonicalJSON != baseEv.ClosureDigest.CanonicalJSON {
			t.Fatalf("canonical JSON must be byte-identical across permutations/timestamps/unrelated commits:\ngot:  %s\nwant: %s",
				permEv.ClosureDigest.CanonicalJSON, baseEv.ClosureDigest.CanonicalJSON)
		}
		if permEv.ClosureDigest.Digest != baseEv.ClosureDigest.Digest {
			t.Fatalf("digest mismatch: got %s want %s", permEv.ClosureDigest.Digest, baseEv.ClosureDigest.Digest)
		}
	})

	t.Run("invalidation_on_spec_adr_merge_corrective_and_prerequisite_changes", func(t *testing.T) {
		baseEv := ResolveParentCapabilityEvidence(baseFix.Input, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		baseDigest := baseEv.ClosureDigest.Digest

		// 1. Approved spec digest edit.
		inSpec := cloneCapabilityGraphInput(t, baseFix.Input)
		findIssueObs(&inSpec, 779).SpecDigestSHA256 = "1111111111111111111111111111111111111111111111111111111111111111"
		evSpec := ResolveParentCapabilityEvidence(inSpec, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !evSpec.ClosureDigest.Actionable || evSpec.ClosureDigest.Digest == baseDigest {
			t.Fatalf("spec digest change must invalidate closure_digest (base=%s got=%+v)", baseDigest, evSpec.ClosureDigest)
		}

		// 2. Approved ADR digest edit.
		inADR := cloneCapabilityGraphInput(t, baseFix.Input)
		findIssueObs(&inADR, 779).ADRDigestSHA256 = "2222222222222222222222222222222222222222222222222222222222222222"
		evADR := ResolveParentCapabilityEvidence(inADR, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !evADR.ClosureDigest.Actionable || evADR.ClosureDigest.Digest == baseDigest {
			t.Fatalf("ADR digest change must invalidate closure_digest (base=%s got=%+v)", baseDigest, evADR.ClosureDigest)
		}

		// 3. Required slice merge SHA edit.
		inMerge := cloneCapabilityGraphInput(t, baseFix.Input)
		findPRObs(&inMerge, 2095).MergeCommitSHA = "3333333333333333333333333333333333333333"
		evMerge := ResolveParentCapabilityEvidence(inMerge, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !evMerge.ClosureDigest.Actionable || evMerge.ClosureDigest.Digest == baseDigest {
			t.Fatalf("merge SHA change must invalidate closure_digest (base=%s got=%+v)", baseDigest, evMerge.ClosureDigest)
		}

		// 4. Newly merged corrective slice added.
		inCorr := cloneCapabilityGraphInput(t, baseFix.Input)
		inCorr.Issues = append(inCorr.Issues, CapabilityGraphIssueObservation{
			Issue: Issue{
				Number:            1096,
				Repository:        "synthetic/planfi-cli",
				State:             "closed",
				Author:            "factory-maintainer",
				AuthorAssociation: "OWNER",
				Slice: &SliceMeta{
					ParentCapability: 779,
					SliceKey:         "cap-779:corr-01",
					IsCorrective:     true,
				},
			},
			Edges: []CapabilityGraphEdge{
				{
					Source:            CapabilityGraphEdgeSourceClosingIssueRelation,
					Issue:             CapabilityGraphRepoIssueRef{Repository: "synthetic/planfi-cli", Number: 1096},
					PRRepository:      "synthetic/planfi-cli",
					PRNumber:          2096,
					Author:            "factory-builder",
					AuthorAssociation: "COLLABORATOR",
					SliceKey:          "cap-779:corr-01",
				},
			},
		})
		inCorr.PullRequests = append(inCorr.PullRequests, CapabilityGraphPRObservation{
			PullRequest: PullRequest{
				Number:            2096,
				Repository:        "synthetic/planfi-cli",
				State:             "closed",
				Merged:            true,
				Author:            "factory-builder",
				AuthorAssociation: "COLLABORATOR",
				HeadRepoFullName:  "synthetic/planfi-cli",
				BaseRepoFullName:  "synthetic/planfi-cli",
				BaseRef:           "main",
				ClosingRefs:       []ClosingIssueRef{{Repository: "synthetic/planfi-cli", Issue: 1096}},
			},
			DefaultBranch:        "main",
			MergeCommitSHA:       "4444444444444444444444444444444444444444",
			MergeCommitReachable: boolPtrCG(true),
		})
		evCorr := ResolveParentCapabilityEvidence(inCorr, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !evCorr.ClosureDigest.Actionable || evCorr.ClosureDigest.Digest == baseDigest || !strings.Contains(evCorr.ClosureDigest.CanonicalJSON, `"role":"corrective"`) {
			t.Fatalf("corrective slice addition must invalidate closure_digest and encode role=corrective (base=%s got=%+v)", baseDigest, evCorr.ClosureDigest)
		}

		// 5. Prerequisite completeness SHA change.
		inPrereq := cloneCapabilityGraphInput(t, baseFix.Input)
		c7 := findIssueObs(&inPrereq, 778)
		newSHA := "7780000000000000000000000000000000000002"
		c7.CompletenessReports[0].VerificationSHA = newSHA
		c7.CompletenessReports[0].Criteria[0].VerifiedSHA = newSHA
		c7.CompletenessReports[0].Criteria[1].VerifiedSHA = newSHA
		c7.CommentPages[0].Comments[0].Body = strings.ReplaceAll(c7.CommentPages[0].Comments[0].Body, "7780000000000000000000000000000000000001", newSHA)
		evPrereq := ResolveParentCapabilityEvidence(inPrereq, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !evPrereq.ClosureDigest.Actionable || evPrereq.ClosureDigest.Digest == baseDigest {
			t.Fatalf("prerequisite completeness SHA change must invalidate closure_digest (base=%s got=%+v)", baseDigest, evPrereq.ClosureDigest)
		}
	})

	t.Run("suspension_on_reopen_and_revocation_events_and_untrusted_immunity", func(t *testing.T) {
		reopenTime := time.Date(2026, 12, 27, 11, 30, 0, 0, time.UTC)

		// Trusted reopen event suspends closure_digest immediately.
		inReopen := cloneCapabilityGraphInput(t, baseFix.Input)
		findIssueObs(&inReopen, 779).Events = []IssueEvent{
			{
				ID:               5001,
				Event:            "reopened",
				Actor:            "factory-maintainer",
				ActorAssociation: "OWNER",
				CreatedAt:        reopenTime,
			},
		}
		evReopen := ResolveParentCapabilityEvidence(inReopen, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !evReopen.Suspended || evReopen.ClosureProved || evReopen.ClosureDigest.Actionable || !evReopen.ClosureDigest.Suspended || evReopen.ClosureDigest.Digest != "" {
			t.Fatalf("trusted reopen must suspend closure_digest, got suspended=%v digest=%+v", evReopen.Suspended, evReopen.ClosureDigest)
		}

		// Trusted /resume command after reopen revalidates closure.
		findIssueObs(&inReopen, 779).CommentPages[1].Comments = append(findIssueObs(&inReopen, 779).CommentPages[1].Comments, Comment{
			ID:                77999,
			Author:            "factory-maintainer",
			AuthorAssociation: "OWNER",
			Body:              "/resume issue=779 pr=none head=none",
			CreatedAt:         reopenTime.Add(5 * time.Minute),
		})
		evResumed := ResolveParentCapabilityEvidence(inReopen, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evResumed.Suspended || !evResumed.ClosureProved || !evResumed.ClosureDigest.Actionable {
			t.Fatalf("trusted /resume after reopen should revalidate closure, got suspended=%v proved=%v gaps=%+v",
				evResumed.Suspended, evResumed.ClosureProved, evResumed.Gaps)
		}

		// Explicit trusted proof revocation suspends closure_digest immediately.
		evRev := ResolveParentCapabilityEvidence(baseFix.Input, baseFix.TargetParent, CapabilityGraphEvidenceOptions{
			Revocations: []CapabilityGraphProofRevocation{
				{
					Target:            baseFix.TargetParent,
					Actor:             "factory-maintainer",
					AuthorAssociation: "OWNER",
					Reason:            "post-merge security review invalidated prior proof",
					RevokedAt:         reopenTime,
				},
			},
		})
		if !evRev.Suspended || evRev.ClosureDigest.Actionable || !evRev.ClosureDigest.Suspended {
			t.Fatalf("trusted proof revocation must suspend closure_digest, got %+v", evRev.ClosureDigest)
		}

		// Untrusted actor cannot forge a reopen or proof revocation (no DoS).
		inUntrustedRev := cloneCapabilityGraphInput(t, baseFix.Input)
		findIssueObs(&inUntrustedRev, 779).Events = []IssueEvent{
			{
				ID:               5002,
				Event:            "reopened",
				Actor:            "attacker",
				ActorAssociation: "NONE",
				CreatedAt:        reopenTime,
			},
		}
		evUntrusted := ResolveParentCapabilityEvidence(inUntrustedRev, baseFix.TargetParent, CapabilityGraphEvidenceOptions{
			Revocations: []CapabilityGraphProofRevocation{
				{
					Target:            baseFix.TargetParent,
					Actor:             "attacker",
					AuthorAssociation: "NONE",
					Reason:            "forged revocation",
					RevokedAt:         reopenTime,
				},
			},
		})
		if evUntrusted.Suspended || !evUntrusted.ClosureProved || !evUntrusted.ClosureDigest.Actionable {
			t.Fatalf("untrusted reopen/revocation must be ignored, got suspended=%v proved=%v gaps=%+v",
				evUntrusted.Suspended, evUntrusted.ClosureProved, evUntrusted.Gaps)
		}

		// Invalidated completeness report on parent suspends closure_digest immediately.
		inInvRep := cloneCapabilityGraphInput(t, baseFix.Input)
		findIssueObs(&inInvRep, 779).CompletenessReports = []CompletenessReport{
			{
				CapabilityIssue: 779,
				VerificationSHA: "c800000000000000000000000000000000002095",
				Verdict:         "complete",
				Invalidated:     true,
				VerifiedAt:      reopenTime,
			},
		}
		evInvRep := ResolveParentCapabilityEvidence(inInvRep, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !evInvRep.Suspended || evInvRep.ClosureDigest.Actionable || !evInvRep.ClosureDigest.Suspended {
			t.Fatalf("invalidated completeness report must suspend closure_digest, got %+v", evInvRep.ClosureDigest)
		}

		// Trusted planfi-proof-revocation comment suspends closure_digest immediately.
		inRevComment := cloneCapabilityGraphInput(t, baseFix.Input)
		findIssueObs(&inRevComment, 779).CommentPages[1].Comments = append(findIssueObs(&inRevComment, 779).CommentPages[1].Comments, Comment{
			ID:                77988,
			Author:            "factory-maintainer",
			AuthorAssociation: "OWNER",
			Body:              `<!-- planfi-proof-revocation: {"target":{"repository":"synthetic/planfi-cli","number":779},"reason":"manual audit hold","revoked_at":"2026-12-27T11:45:00Z"} -->`,
			CreatedAt:         reopenTime,
		})
		evRevComment := ResolveParentCapabilityEvidence(inRevComment, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if !evRevComment.Suspended || evRevComment.ClosureDigest.Actionable || !evRevComment.ClosureDigest.Suspended {
			t.Fatalf("trusted proof revocation comment must suspend closure_digest, got %+v", evRevComment.ClosureDigest)
		}
	})

	t.Run("non_actionable_and_invalid_payload_rejection", func(t *testing.T) {
		// Parent with zero declared slices cannot produce an actionable closure_digest.
		inZero := cloneCapabilityGraphInput(t, baseFix.Input)
		pZero := findIssueObs(&inZero, 779)
		pZero.SubIssues = nil
		pZero.CommentPages = nil
		pZero.Decomposition = nil
		inZero.Issues = []CapabilityGraphIssueObservation{*pZero, *findIssueObs(&inZero, 778)}
		evZero := ResolveParentCapabilityEvidence(inZero, baseFix.TargetParent, CapabilityGraphEvidenceOptions{})
		if evZero.ClosureProved || evZero.ClosureDigest.Actionable || evZero.ClosureDigest.Digest != "" {
			t.Fatalf("zero-slice capability must not produce actionable closure_digest, got %+v", evZero.ClosureDigest)
		}

		// ComputeClosureDigestFromPayload rejects short merge SHAs and invalid fields.
		badPayload := CapabilityGraphClosurePayload{
			Domain:           CapabilityGraphClosureDigestDomain,
			Project:          "planfi-synthetic",
			Parent:           CapabilityGraphRepoIssueRef{Repository: "synthetic/planfi-cli", Number: 779},
			SpecDigestSHA256: "c800000000000000000000000000000000000000000000000000000000000779",
			ADRDigestSHA256:  "f62fafa5600de59478f49dbc6850bf58cbcc973c753ca137f06242d3862eeaed",
			Slices: []CapabilityGraphClosureSlice{
				{
					SliceKey:   "cap-779:s01",
					Repository: "synthetic/planfi-cli",
					Issue:      1019,
					Role:       CapabilityGraphSliceRoleRequired,
					PRs: []CapabilityGraphClosureSlicePR{
						{Repository: "synthetic/planfi-cli", Number: 2019, MergeSHA: "shortsha"},
					},
				},
			},
		}
		if _, _, err := ComputeClosureDigestFromPayload(badPayload); err == nil {
			t.Fatalf("expected error for short merge_sha in ComputeClosureDigestFromPayload")
		}
	})
}
