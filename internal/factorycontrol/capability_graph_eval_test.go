package factorycontrol

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func evalTestTimePtr(t time.Time) *time.Time {
	u := t.UTC()
	return &u
}

func makeCompleteReportComment(t *testing.T, id int64, author, assoc string, issueNum int, sha, verdict, closureDigest string, verifiedAt time.Time, criteria []CriterionEvidence, gaps []BlockingGap, adrIDs []string, adrDigest string) Comment {
	t.Helper()
	payload := map[string]any{
		"capability_issue":  issueNum,
		"verification_sha":  sha,
		"verdict":           verdict,
		"criteria_total":    len(criteria),
		"criteria_verified": 0,
		"criteria_partial":  0,
		"criteria_missing":  0,
		"criteria":          criteria,
		"blocking_gaps":     gaps,
		"invalidated":       false,
		"verified_at":       verifiedAt.UTC().Format(time.RFC3339),
	}
	vCount, pCount, mCount := 0, 0, 0
	for _, c := range criteria {
		switch c.Status {
		case CriterionImplementedVerified:
			vCount++
		case CriterionPartiallyImplemented:
			pCount++
		case CriterionNotImplemented, CriterionImplementedUnverified:
			mCount++
		}
	}
	payload["criteria_verified"] = vCount
	payload["criteria_partial"] = pCount
	payload["criteria_missing"] = mCount
	if closureDigest != "" {
		payload["closure_digest"] = closureDigest
	}
	if len(adrIDs) > 0 {
		payload["adr_ids"] = adrIDs
	}
	if adrDigest != "" {
		payload["adr_digest_sha256"] = adrDigest
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal completeness report: %v", err)
	}
	return Comment{
		ID:                id,
		Author:            author,
		AuthorAssociation: assoc,
		Body:              fmt.Sprintf("Verification report.\n\n<!-- planfi-completeness-report: %s -->", string(raw)),
		CreatedAt:         verifiedAt.UTC(),
	}
}

func c8CriteriaAllVerified(sha string) []CriterionEvidence {
	return []CriterionEvidence{
		{Criterion: "AC-1", Status: CriterionImplementedVerified, Evidence: "verified ac-1", VerifiedSHA: sha},
		{Criterion: "AC-2", Status: CriterionImplementedVerified, Evidence: "verified ac-2", VerifiedSHA: sha},
		{Criterion: "AC-3", Status: CriterionImplementedVerified, Evidence: "verified ac-3", VerifiedSHA: sha},
		{Criterion: "AC-4", Status: CriterionImplementedVerified, Evidence: "verified ac-4", VerifiedSHA: sha},
		{Criterion: "AC-5", Status: CriterionImplementedVerified, Evidence: "verified ac-5", VerifiedSHA: sha},
	}
}

func c8CriteriaIncomplete(sha string) []CriterionEvidence {
	return []CriterionEvidence{
		{Criterion: "AC-1", Status: CriterionImplementedVerified, Evidence: "verified ac-1", VerifiedSHA: sha},
		{Criterion: "AC-2", Status: CriterionImplementedVerified, Evidence: "verified ac-2", VerifiedSHA: sha},
		{Criterion: "AC-3", Status: CriterionImplementedVerified, Evidence: "verified ac-3", VerifiedSHA: sha},
		{Criterion: "AC-4", Status: CriterionImplementedVerified, Evidence: "verified ac-4", VerifiedSHA: sha},
		{Criterion: "AC-5", Status: CriterionPartiallyImplemented, Evidence: "missing edge case", VerifiedSHA: sha},
	}
}

func addMergedCorrectiveSlice(in *CapabilityGraphInput, parentNum, sliceIssueNum, prNum int, sliceKey, mergeSHA string, mergedAt, obsAt time.Time) {
	repo := "synthetic/planfi-cli"
	if len(in.Repositories) > 0 {
		repo = in.Repositories[0]
	}
	parent := findIssueObs(in, parentNum)
	if parent != nil {
		parent.SubIssues = append(parent.SubIssues, sliceIssueNum)
	}
	in.Issues = append(in.Issues, CapabilityGraphIssueObservation{
		Issue: Issue{
			Number:            sliceIssueNum,
			Repository:        repo,
			Title:             fmt.Sprintf("Corrective slice %s", sliceKey),
			Body:              fmt.Sprintf("Parent capability: #%d\n<!-- planfi-slice-key: %s -->\n", parentNum, sliceKey),
			State:             "closed",
			Author:            "factory-maintainer",
			AuthorAssociation: "OWNER",
			Labels:            []string{LabelTypeSlice, "mix:feature"},
			ParentIssue:       parentNum,
			Slice: &SliceMeta{
				ParentCapability:  parentNum,
				SliceKey:          sliceKey,
				SatisfiesCriteria: []string{"AC-5"},
				IsCorrective:      true,
				Complexity:        "small",
			},
			CreatedAt: mergedAt.Add(-time.Hour),
			UpdatedAt: mergedAt,
			ClosedAt:  evalTestTimePtr(mergedAt),
		},
		Edges: []CapabilityGraphEdge{
			{
				Source:            CapabilityGraphEdgeSourceClosingIssueRelation,
				Issue:             CapabilityGraphRepoIssueRef{Repository: repo, Number: sliceIssueNum},
				PRRepository:      repo,
				PRNumber:          prNum,
				Author:            "factory-builder",
				AuthorAssociation: "COLLABORATOR",
				SliceKey:          sliceKey,
				ObservedAt:        evalTestTimePtr(obsAt),
			},
		},
		AssociationPagesRead: 1,
		ObservedAt:           evalTestTimePtr(obsAt),
	})
	in.PullRequests = append(in.PullRequests, CapabilityGraphPRObservation{
		PullRequest: PullRequest{
			Number:            prNum,
			Repository:        repo,
			Title:             fmt.Sprintf("Fix %s", sliceKey),
			Body:              fmt.Sprintf("Closes #%d", sliceIssueNum),
			State:             "closed",
			Merged:            true,
			Author:            "factory-builder",
			AuthorAssociation: "COLLABORATOR",
			HeadRef:           fmt.Sprintf("fix/%d", sliceIssueNum),
			HeadSHA:           mergeSHA,
			HeadRepoFullName:  repo,
			BaseRef:           "main",
			BaseRepoFullName:  repo,
			ClosingRefs:       []ClosingIssueRef{{Repository: repo, Issue: sliceIssueNum}},
			CreatedAt:         mergedAt.Add(-30 * time.Minute),
			MergedAt:          evalTestTimePtr(mergedAt),
			ClosedAt:          evalTestTimePtr(mergedAt),
		},
		MergeCommitSHA:       mergeSHA,
		MergeCommitReachable: boolPtrCG(true),
		DefaultBranch:        "main",
		ObservedAt:           evalTestTimePtr(obsAt),
	})
}

func TestCapabilityGraphV1ReplayAndEligibility(t *testing.T) {
	baseFix := loadC8FixtureInput(t)

	t.Run("c8_beyond_windows_full_recovery_without_label_edit", func(t *testing.T) {
		// Negative control confirms legacy recent-activity window misses C8.
		legacy := SimulateLegacyActivityWindow(baseFix.Input, baseFix.TargetParent)
		if !legacy.LegacyMissedTargetOrEvidence || legacy.LegacyWouldScheduleVerify {
			t.Fatalf("expected legacy window negative control to miss C8, got %+v", legacy)
		}

		// Parent #779 must NOT have a manual stage:verify label in the C8 fixture.
		parentObs := findIssueObs(&baseFix.Input, 779)
		if parentObs == nil || hasLabel(parentObs.Labels, LabelStageVerify) {
			t.Fatalf("expected C8 fixture #779 without stage:verify label")
		}

		res, err := EvaluateCapabilityGraph(baseFix.Input)
		if err != nil {
			t.Fatalf("EvaluateCapabilityGraph(C8): %v", err)
		}
		if res.Schema != CapabilityGraphSchemaV1 || res.ContractVersion != CapabilityGraphContractVersionV1 {
			t.Fatalf("unexpected schema/version: %s / %s", res.Schema, res.ContractVersion)
		}
		if !res.RootEnumerationComplete || res.CountsObservedOnly || res.ObservedParentCount != 1 {
			t.Fatalf("expected complete root enumeration with 1 parent, got complete=%v observedOnly=%v count=%d",
				res.RootEnumerationComplete, res.CountsObservedOnly, res.ObservedParentCount)
		}
		if res.Generation.Completeness.Status != CapabilityGraphCompletenessComplete {
			t.Fatalf("expected generation completeness=complete, got %q gaps=%+v", res.Generation.Completeness.Status, res.Gaps)
		}
		if res.SchedulerStatus != SchedulerStatusWorkAvailable {
			t.Fatalf("expected scheduler_status=work_available, got %q", res.SchedulerStatus)
		}
		if len(res.Parents) != 1 {
			t.Fatalf("expected 1 evaluated parent, got %d", len(res.Parents))
		}

		p := res.Parents[0]
		if p.Parent != baseFix.TargetParent.Normalized() {
			t.Fatalf("expected parent %s, got %s", baseFix.TargetParent, p.Parent)
		}
		if p.DeclaredRequiredCount != 10 || p.ProvedMergedCount != 10 {
			t.Fatalf("expected 10/10 proved merged children, got %d/%d", p.ProvedMergedCount, p.DeclaredRequiredCount)
		}
		if p.CapabilityStatus.ChildrenTotal != 10 || p.CapabilityStatus.ChildrenMerged != 10 {
			t.Fatalf("expected CapabilityStatus 10/10, got %d/%d", p.CapabilityStatus.ChildrenMerged, p.CapabilityStatus.ChildrenTotal)
		}
		if p.CapabilityStatus.State != "open" {
			t.Fatalf("expected parent #779 to remain open for verifier, got state=%q", p.CapabilityStatus.State)
		}
		if p.CapabilityStatus.VerificationStatus != "eligible" || !p.VerifyEligible {
			t.Fatalf("expected C8 eligible for verification without label edit, got status=%q eligible=%v hold=%q gaps=%+v",
				p.CapabilityStatus.VerificationStatus, p.VerifyEligible, p.HoldReason, p.Gaps)
		}
		if len(p.Prerequisites) != 1 || p.Prerequisites[0].Number != 778 {
			t.Fatalf("expected recognized verified prerequisite #778, got %+v", p.Prerequisites)
		}
		if len(p.CapabilityStatus.BlockedBy) != 0 {
			t.Fatalf("expected zero blocked_by prerequisites, got %+v", p.CapabilityStatus.BlockedBy)
		}
		if len(p.ClosureDigest) != 64 {
			t.Fatalf("expected 64-hex closure_digest, got %q", p.ClosureDigest)
		}
		for i := 1; i < len(p.Slices); i++ {
			if p.Slices[i-1].SliceKey >= p.Slices[i].SliceKey {
				t.Fatalf("expected slices sorted by stable slice_key, got %q before %q", p.Slices[i-1].SliceKey, p.Slices[i].SliceKey)
			}
		}

		// Determinism on repeat evaluation.
		res2, err := EvaluateCapabilityGraph(baseFix.Input)
		if err != nil {
			t.Fatalf("repeat EvaluateCapabilityGraph: %v", err)
		}
		b1, _ := MarshalCanonicalJSONRFC8785(res)
		b2, _ := MarshalCanonicalJSONRFC8785(res2)
		if string(b1) != string(b2) {
			t.Fatalf("expected byte-identical deterministic EvaluateCapabilityGraph output")
		}

		// Reconcile dispatch with independent verifier pool selects exactly one StageVerify job
		// and never auto-closes the parent.
		reconciled, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:     res,
			Input:      &baseFix.Input,
			Now:        baseFix.Input.EvaluatedAt,
			EntryPoint: CapabilityScheduleEntryOrdinaryStage2,
			ScheduleOptions: CapabilityGraphScheduleOptions{
				AvailableVerifiers: []CapabilityGraphVerifierCandidate{
					{Principal: "factory-builder", IndependenceGroup: "builder-group"},
					{Principal: "claude-verifier", ModelFamily: "anthropic/claude-opus", IndependenceGroup: "anthropic"},
				},
				BuilderGroupsByParent: map[CapabilityGraphRepoIssueRef][]string{
					baseFix.TargetParent.Normalized(): {"builder-group"},
				},
			},
		})
		if err != nil {
			t.Fatalf("ReconcileCapabilityDispatch(C8): %v", err)
		}
		if reconciled.NewDispatchesCount != 1 || len(reconciled.Decisions) != 1 {
			t.Fatalf("expected exactly 1 new verify dispatch, got new=%d decisions=%+v", reconciled.NewDispatchesCount, reconciled.Decisions)
		}
		d := reconciled.Decisions[0]
		if d.Action != CapabilityDispatchActionDispatchVerify || !d.SubmitNewJob {
			t.Fatalf("expected dispatch_verify with SubmitNewJob=true, got %+v", d)
		}
		if d.AutoCloseParent {
			t.Fatalf("parent must never be auto-closed; closure belongs to verification workflow")
		}
		if d.VerifierPrincipal != "claude-verifier" || d.VerifierGroup != "anthropic-claude" {
			t.Fatalf("expected independent verifier claude-verifier (anthropic-claude), got %q (%q)", d.VerifierPrincipal, d.VerifierGroup)
		}
		if d.Key.Stage != CapabilityStageVerify || d.ClosureDigest != p.ClosureDigest {
			t.Fatalf("expected receipt bound to StageVerify and closure_digest, got key=%+v digest=%q", d.Key, d.ClosureDigest)
		}
	})

	t.Run("nine_of_ten_closed_issue_unmerged_pr_and_open_pr_gating", func(t *testing.T) {
		// Case A: 10th child (#1095) is CLOSED issue with UNMERGED PR -> 9/10, 0 verify jobs, revision_unproved.
		inUnmerged := cloneCapabilityGraphInput(t, baseFix.Input)
		pr10 := findPRObs(&inUnmerged, 2095)
		if pr10 == nil {
			t.Fatalf("missing PR #2095 in C8 fixture")
		}
		pr10.Merged = false
		pr10.MergedAt = nil
		pr10.MergeCommitSHA = ""
		pr10.MergeCommitReachable = boolPtrCG(false)

		for _, entry := range []string{
			CapabilityScheduleEntryOrdinaryStage2,
			CapabilityScheduleEntryPriorityP0,
			CapabilityScheduleEntryManualVerify,
		} {
			inCase := cloneCapabilityGraphInput(t, inUnmerged)
			parent := findIssueObs(&inCase, 779)
			if entry == CapabilityScheduleEntryPriorityP0 {
				parent.Labels = append(parent.Labels, "priority:p0")
			}
			if entry == CapabilityScheduleEntryManualVerify {
				parent.Labels = append(parent.Labels, LabelStageVerify)
			}
			res, err := EvaluateCapabilityGraphWithOptions(inCase, CapabilityGraphEvalOptions{EntryPoint: entry})
			if err != nil {
				t.Fatalf("entry=%s EvaluateCapabilityGraph: %v", entry, err)
			}
			p := res.Parents[0]
			if p.DeclaredRequiredCount != 10 || p.ProvedMergedCount != 9 {
				t.Fatalf("entry=%s expected 9/10 proved merged, got %d/%d", entry, p.ProvedMergedCount, p.DeclaredRequiredCount)
			}
			if p.VerifyEligible {
				t.Fatalf("entry=%s expected VerifyEligible=false for 9/10 unmerged PR", entry)
			}
			if !hasGapCode(p.Gaps, CapabilityGraphGapRevisionUnproved) {
				t.Fatalf("entry=%s expected revision_unproved gap, got %+v", entry, p.Gaps)
			}
			rec, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
				Result:     res,
				Input:      &inCase,
				Now:        inCase.EvaluatedAt,
				EntryPoint: entry,
			})
			if err != nil {
				t.Fatalf("entry=%s ReconcileCapabilityDispatch: %v", entry, err)
			}
			if rec.NewDispatchesCount != 0 || rec.Decisions[0].SubmitNewJob {
				t.Fatalf("entry=%s expected zero verify jobs for 9/10 unmerged PR, got %+v", entry, rec.Decisions[0])
			}
			if entry == CapabilityScheduleEntryManualVerify {
				d := rec.Decisions[0]
				if d.Action != CapabilityDispatchActionHoldVisible || d.GapCode == "" || d.RecoveryAction == "" {
					t.Fatalf("manual stage:verify must emit visible hold with gap code and recovery action, got %+v", d)
				}
			}
		}

		// Case B: 10th child (#1095) is OPEN issue with authenticated OPEN PR ->
		// known outstanding merge (9/10, 0 coverage gaps on Stage 2, 0 verify jobs),
		// AND visible hold if manual stage:verify label is applied.
		inOpen := cloneCapabilityGraphInput(t, baseFix.Input)
		ch10 := findIssueObs(&inOpen, 1095)
		ch10.State = "open"
		ch10.ClosedAt = nil
		pr10Open := findPRObs(&inOpen, 2095)
		pr10Open.State = "open"
		pr10Open.Merged = false
		pr10Open.MergedAt = nil
		pr10Open.ClosedAt = nil
		pr10Open.MergeCommitSHA = ""
		pr10Open.MergeCommitReachable = nil
		pr10Open.Observation = &TargetObservationCompleteness{Complete: boolPtrCG(true)}

		resOpen, err := EvaluateCapabilityGraph(inOpen)
		if err != nil {
			t.Fatalf("EvaluateCapabilityGraph(open PR): %v", err)
		}
		pOpen := resOpen.Parents[0]
		if pOpen.ProvedMergedCount != 9 || pOpen.DeclaredRequiredCount != 10 {
			t.Fatalf("expected 9/10 with open PR, got %d/%d", pOpen.ProvedMergedCount, pOpen.DeclaredRequiredCount)
		}
		if pOpen.VerifyEligible || len(pOpen.Gaps) != 0 {
			t.Fatalf("expected 0 gaps and VerifyEligible=false for authenticated open PR, got eligible=%v gaps=%+v", pOpen.VerifyEligible, pOpen.Gaps)
		}
		if resOpen.Generation.Completeness.Status != CapabilityGraphCompletenessComplete {
			t.Fatalf("authenticated open PR must not masquerade as a coverage gap; got completeness=%q", resOpen.Generation.Completeness.Status)
		}

		// Adding manual stage:verify on the 9/10 open PR produces a visible hold (never silent ignore).
		inOpenManual := cloneCapabilityGraphInput(t, inOpen)
		findIssueObs(&inOpenManual, 779).Labels = append(findIssueObs(&inOpenManual, 779).Labels, LabelStageVerify)
		resOpenManual, err := EvaluateCapabilityGraphWithOptions(inOpenManual, CapabilityGraphEvalOptions{
			EntryPoint: CapabilityScheduleEntryManualVerify,
		})
		if err != nil {
			t.Fatalf("EvaluateCapabilityGraph(open PR manual): %v", err)
		}
		pManual := resOpenManual.Parents[0]
		if pManual.VerifyEligible || pManual.HoldReason == "" || pManual.RecoveryAction == "" {
			t.Fatalf("expected visible hold on manual stage:verify with 9/10 open PR, got eligible=%v hold=%q recovery=%q",
				pManual.VerifyEligible, pManual.HoldReason, pManual.RecoveryAction)
		}
		recManual, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:     resOpenManual,
			Input:      &inOpenManual,
			Now:        inOpenManual.EvaluatedAt,
			EntryPoint: CapabilityScheduleEntryManualVerify,
		})
		if err != nil {
			t.Fatalf("ReconcileCapabilityDispatch(open PR manual): %v", err)
		}
		dManual := recManual.Decisions[0]
		if dManual.Action != CapabilityDispatchActionHoldVisible || dManual.SubmitNewJob || dManual.GapCode == "" || dManual.RecoveryAction == "" || dManual.AutoCloseParent {
			t.Fatalf("expected manual stage:verify visible hold with concrete gap & recovery, got %+v", dManual)
		}
	})

	t.Run("adversarial_gates_uniform_across_ordinary_p0_and_manual", func(t *testing.T) {
		adrV1 := "# ADR-0005: Capability Graph\n- **ADR-ID:** `ADR-0005`\n- **Status:** `Accepted`\n- **Invariants:** `INV-0005-01`\n"
		adrV2 := "# ADR-0005: Capability Graph (Altered)\n- **ADR-ID:** `ADR-0005`\n- **Status:** `Accepted`\n- **Invariants:** `INV-0005-01`\nChanged requirement.\n"
		adrDigestV1, _ := ComputeADRDigest([]string{"ADR-0005"}, map[string]string{"ADR-0005": adrV1})

		cases := []struct {
			name    string
			mutate  func(t *testing.T, in *CapabilityGraphInput) CapabilityGraphEvalOptions
			wantGap string
		}{
			{
				name: "forged_declaration",
				mutate: func(t *testing.T, in *CapabilityGraphInput) CapabilityGraphEvalOptions {
					p := findIssueObs(in, 779)
					p.CommentPages[1].Comments[0].Author = "stranger"
					p.CommentPages[1].Comments[0].AuthorAssociation = "NONE"
					return CapabilityGraphEvalOptions{}
				},
				wantGap: CapabilityGraphGapAuthorityUnproved,
			},
			{
				name: "fork_pr",
				mutate: func(t *testing.T, in *CapabilityGraphInput) CapabilityGraphEvalOptions {
					pr := findPRObs(in, 2095)
					pr.HeadRepoFullName = "attacker/planfi-cli"
					return CapabilityGraphEvalOptions{}
				},
				wantGap: CapabilityGraphGapAuthorityUnproved,
			},
			{
				name: "lookalike_repo",
				mutate: func(t *testing.T, in *CapabilityGraphInput) CapabilityGraphEvalOptions {
					ch := findIssueObs(in, 1095)
					ch.Edges[0].PRRepository = "synthetic-evil/planfi-cli"
					pr := findPRObs(in, 2095)
					pr.Repository = "synthetic-evil/planfi-cli"
					pr.BaseRepoFullName = "synthetic-evil/planfi-cli"
					pr.HeadRepoFullName = "synthetic-evil/planfi-cli"
					return CapabilityGraphEvalOptions{}
				},
				wantGap: CapabilityGraphGapAuthorityUnproved,
			},
			{
				name: "ambiguous_link",
				mutate: func(t *testing.T, in *CapabilityGraphInput) CapabilityGraphEvalOptions {
					ch := findIssueObs(in, 1095)
					ch.Edges = nil
					pr := findPRObs(in, 2095)
					pr.ClosingRefs = nil
					pr.Body = "Mentions #1095 without closing keyword."
					return CapabilityGraphEvalOptions{}
				},
				wantGap: CapabilityGraphGapAssociationAmbiguous,
			},
			{
				name: "unreachable_sha",
				mutate: func(t *testing.T, in *CapabilityGraphInput) CapabilityGraphEvalOptions {
					pr := findPRObs(in, 2095)
					pr.MergeCommitReachable = boolPtrCG(false)
					return CapabilityGraphEvalOptions{}
				},
				wantGap: CapabilityGraphGapRevisionUnproved,
			},
			{
				name: "altered_prerequisite_report",
				mutate: func(t *testing.T, in *CapabilityGraphInput) CapabilityGraphEvalOptions {
					c7 := findIssueObs(in, 778)
					c7.CompletenessReports = nil
					c7.CommentPages[0].Comments[0] = makeCompleteReportComment(
						t, 77899, "factory-verifier", "COLLABORATOR", 778,
						"7780000000000000000000000000000000000001", "incomplete", "",
						time.Date(2026, 8, 15, 14, 55, 0, 0, time.UTC),
						[]CriterionEvidence{
							{Criterion: "AC-1", Status: CriterionImplementedVerified, Evidence: "ok", VerifiedSHA: "7780000000000000000000000000000000000001"},
							{Criterion: "AC-2", Status: CriterionNotImplemented, Evidence: "missing", VerifiedSHA: "7780000000000000000000000000000000000001"},
						},
						[]BlockingGap{{Criterion: "AC-2", Description: "missing", Severity: "blocking", Evidence: "failed"}},
						nil, "",
					)
					return CapabilityGraphEvalOptions{}
				},
				wantGap: CapabilityGraphGapRevisionUnproved,
			},
			{
				name: "altered_prerequisite_adr",
				mutate: func(t *testing.T, in *CapabilityGraphInput) CapabilityGraphEvalOptions {
					c7 := findIssueObs(in, 778)
					c7.ApprovedADRIDs = []string{"ADR-0005"}
					c7.ADRDigestSHA256 = adrDigestV1
					c7.CompletenessReports = nil
					c7.CommentPages[0].Comments[0] = makeCompleteReportComment(
						t, 77898, "factory-verifier", "COLLABORATOR", 778,
						"7780000000000000000000000000000000000001", "complete", "",
						time.Date(2026, 8, 15, 14, 55, 0, 0, time.UTC),
						[]CriterionEvidence{
							{Criterion: "AC-1", Status: CriterionImplementedVerified, Evidence: "ok", VerifiedSHA: "7780000000000000000000000000000000000001"},
							{Criterion: "AC-2", Status: CriterionImplementedVerified, Evidence: "ok", VerifiedSHA: "7780000000000000000000000000000000000001"},
						},
						nil, []string{"ADR-0005"}, adrDigestV1,
					)
					return CapabilityGraphEvalOptions{
						EvidenceOptions: CapabilityGraphEvidenceOptions{
							ADRDocuments: map[string]string{"ADR-0005": adrV2},
						},
					}
				},
				wantGap: CapabilityGraphGapRevisionUnproved,
			},
			{
				name: "altered_parent_adr",
				mutate: func(t *testing.T, in *CapabilityGraphInput) CapabilityGraphEvalOptions {
					p := findIssueObs(in, 779)
					p.ApprovedADRIDs = []string{"ADR-0005"}
					p.ADRDigestSHA256 = adrDigestV1
					return CapabilityGraphEvalOptions{
						EvidenceOptions: CapabilityGraphEvidenceOptions{
							ADRDocuments: map[string]string{"ADR-0005": adrV2},
						},
					}
				},
				wantGap: CapabilityGraphGapRevisionUnproved,
			},
			{
				name: "dependency_cycle",
				mutate: func(t *testing.T, in *CapabilityGraphInput) CapabilityGraphEvalOptions {
					c7 := findIssueObs(in, 778)
					c7.Capability.DependsOn = []int{779}
					return CapabilityGraphEvalOptions{}
				},
				wantGap: CapabilityGraphGapDependencyCycle,
			},
			{
				name: "human_hold",
				mutate: func(t *testing.T, in *CapabilityGraphInput) CapabilityGraphEvalOptions {
					p := findIssueObs(in, 779)
					p.Labels = append(p.Labels, "needs-human")
					return CapabilityGraphEvalOptions{}
				},
				wantGap: CapabilityGraphGapAuthorityUnproved,
			},
		}

		entries := []string{
			CapabilityScheduleEntryOrdinaryStage2,
			CapabilityScheduleEntryPriorityP0,
			CapabilityScheduleEntryManualVerify,
		}

		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				for _, entry := range entries {
					in := cloneCapabilityGraphInput(t, baseFix.Input)
					opts := tc.mutate(t, &in)
					opts.EntryPoint = entry

					p := findIssueObs(&in, 779)
					if entry == CapabilityScheduleEntryPriorityP0 {
						p.Labels = append(p.Labels, "priority:p0")
					}
					if entry == CapabilityScheduleEntryManualVerify {
						p.Labels = append(p.Labels, LabelStageVerify)
					}

					res, err := EvaluateCapabilityGraphWithOptions(in, opts)
					if err != nil {
						t.Fatalf("case=%s entry=%s eval err: %v", tc.name, entry, err)
					}
					if len(res.Parents) != 1 {
						t.Fatalf("case=%s entry=%s expected 1 parent, got %d", tc.name, entry, len(res.Parents))
					}
					pr := res.Parents[0]
					if pr.VerifyEligible {
						t.Fatalf("case=%s entry=%s MUST NOT be VerifyEligible", tc.name, entry)
					}
					if pr.HoldReason == "" || pr.RecoveryAction == "" {
						t.Fatalf("case=%s entry=%s expected visible hold_reason and recovery_action, got hold=%q recovery=%q",
							tc.name, entry, pr.HoldReason, pr.RecoveryAction)
					}

					rec, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
						Result:     res,
						Input:      &in,
						Now:        in.EvaluatedAt,
						EntryPoint: entry,
					})
					if err != nil {
						t.Fatalf("case=%s entry=%s reconcile err: %v", tc.name, entry, err)
					}
					if rec.NewDispatchesCount != 0 {
						t.Fatalf("case=%s entry=%s expected 0 dispatches, got %d", tc.name, entry, rec.NewDispatchesCount)
					}
					d := rec.Decisions[0]
					if d.SubmitNewJob || d.AutoCloseParent {
						t.Fatalf("case=%s entry=%s must never submit or auto-close, got %+v", tc.name, entry, d)
					}
					if entry == CapabilityScheduleEntryManualVerify {
						if d.Action != CapabilityDispatchActionHoldVisible || d.GapCode != tc.wantGap || d.RecoveryAction == "" {
							t.Fatalf("case=%s manual stage:verify expected hold_visible gap=%q with recovery, got action=%q gap=%q recovery=%q",
								tc.name, tc.wantGap, d.Action, d.GapCode, d.RecoveryAction)
						}
					}
				}
			})
		}
	})

	t.Run("deterministic_multi_repo_ordering_and_guards", func(t *testing.T) {
		// Two repositories in one project, supplied in unsorted order:
		// synthetic/alpha-cli has parents #880 and #500; synthetic/planfi-cli has C8 #779.
		in := cloneCapabilityGraphInput(t, baseFix.Input)
		repoA := "synthetic/alpha-cli"
		repoB := "synthetic/planfi-cli"
		in.Repositories = []string{repoB, repoA}
		in.Policy = DefaultCapabilityGraphPolicy(repoB, repoA)

		addSimpleEligibleParent := func(repo string, parentNum, sliceNum, prNum int, sliceKey, mergeSHA string) {
			in.Issues = append(in.Issues,
				CapabilityGraphIssueObservation{
					Issue: Issue{
						Number:            parentNum,
						Repository:        repo,
						Title:             fmt.Sprintf("Capability %s#%d", repo, parentNum),
						Body:              fmt.Sprintf("Synthetic capability #%d.", parentNum),
						State:             "open",
						Author:            "factory-maintainer",
						AuthorAssociation: "OWNER",
						Labels:            []string{LabelTypeCapability, LabelScopeMultiSlice, "mix:feature"},
						SubIssues:         []int{sliceNum},
						Capability: &CapabilityMeta{
							AcceptanceCriteria: []AcceptanceCriterion{{ID: "AC-1", Description: "done", Required: true}},
						},
						Decomposition: &DecompositionPlan{
							CapabilityIssue: parentNum,
							Slices:          []PlannedSlice{{Key: sliceKey, ParentCapability: parentNum}},
						},
						CreatedAt: in.EvaluatedAt.Add(-48 * time.Hour),
						UpdatedAt: in.EvaluatedAt.Add(-24 * time.Hour),
					},
					SpecDigestSHA256: fmt.Sprintf("a%063d", parentNum),
					ADRDigestSHA256:  EmptyADRDigestSHA256,
					ObservedAt:       evalTestTimePtr(in.EvaluatedAt.Add(-20 * time.Second)),
				},
				CapabilityGraphIssueObservation{
					Issue: Issue{
						Number:            sliceNum,
						Repository:        repo,
						Title:             fmt.Sprintf("Slice %s", sliceKey),
						Body:              fmt.Sprintf("Parent capability: #%d\n<!-- planfi-slice-key: %s -->\n", parentNum, sliceKey),
						State:             "closed",
						Author:            "factory-maintainer",
						AuthorAssociation: "OWNER",
						Labels:            []string{LabelTypeSlice, "mix:feature"},
						ParentIssue:       parentNum,
						Slice: &SliceMeta{
							ParentCapability:  parentNum,
							SliceKey:          sliceKey,
							SatisfiesCriteria: []string{"AC-1"},
						},
						CreatedAt: in.EvaluatedAt.Add(-12 * time.Hour),
						UpdatedAt: in.EvaluatedAt.Add(-6 * time.Hour),
						ClosedAt:  evalTestTimePtr(in.EvaluatedAt.Add(-6 * time.Hour)),
					},
					Edges: []CapabilityGraphEdge{
						{
							Source:            CapabilityGraphEdgeSourceClosingIssueRelation,
							Issue:             CapabilityGraphRepoIssueRef{Repository: repo, Number: sliceNum},
							PRRepository:      repo,
							PRNumber:          prNum,
							Author:            "factory-builder",
							AuthorAssociation: "COLLABORATOR",
							SliceKey:          sliceKey,
							ObservedAt:        evalTestTimePtr(in.EvaluatedAt.Add(-15 * time.Second)),
						},
					},
					AssociationPagesRead: 1,
					ObservedAt:           evalTestTimePtr(in.EvaluatedAt.Add(-15 * time.Second)),
				},
			)
			in.PullRequests = append(in.PullRequests, CapabilityGraphPRObservation{
				PullRequest: PullRequest{
					Number:            prNum,
					Repository:        repo,
					Title:             fmt.Sprintf("Implement %s", sliceKey),
					Body:              fmt.Sprintf("Closes #%d", sliceNum),
					State:             "closed",
					Merged:            true,
					Author:            "factory-builder",
					AuthorAssociation: "COLLABORATOR",
					HeadRef:           fmt.Sprintf("feat/%d", sliceNum),
					HeadSHA:           mergeSHA,
					HeadRepoFullName:  repo,
					BaseRef:           "main",
					BaseRepoFullName:  repo,
					ClosingRefs:       []ClosingIssueRef{{Repository: repo, Issue: sliceNum}},
					CreatedAt:         in.EvaluatedAt.Add(-8 * time.Hour),
					MergedAt:          evalTestTimePtr(in.EvaluatedAt.Add(-6 * time.Hour)),
					ClosedAt:          evalTestTimePtr(in.EvaluatedAt.Add(-6 * time.Hour)),
				},
				MergeCommitSHA:       mergeSHA,
				MergeCommitReachable: boolPtrCG(true),
				DefaultBranch:        "main",
				ObservedAt:           evalTestTimePtr(in.EvaluatedAt.Add(-15 * time.Second)),
			})
		}

		// Intentionally list #880 before #500 in root page to prove deterministic numeric ordering.
		in.RootPages = append(in.RootPages, CapabilityGraphRootPage{
			Repository:  repoA,
			Page:        1,
			HasNextPage: false,
			ObservedAt:  evalTestTimePtr(in.EvaluatedAt.Add(-20 * time.Second)),
			Issues: []CapabilityGraphRepoIssueRef{
				{Repository: repoA, Number: 880},
				{Repository: repoA, Number: 500},
			},
		})
		addSimpleEligibleParent(repoA, 880, 1881, 2881, "cap-880:s01", "8800000000000000000000000000000000000001")
		addSimpleEligibleParent(repoA, 500, 1501, 2501, "cap-500:s01", "5000000000000000000000000000000000000001")

		res, err := EvaluateCapabilityGraph(in)
		if err != nil {
			t.Fatalf("EvaluateCapabilityGraph(multi-repo): %v", err)
		}
		if len(res.Parents) != 3 {
			t.Fatalf("expected 3 parents across 2 repos, got %d", len(res.Parents))
		}
		wantOrder := []CapabilityGraphRepoIssueRef{
			{Repository: repoA, Number: 500},
			{Repository: repoA, Number: 880},
			{Repository: repoB, Number: 779},
		}
		for i, want := range wantOrder {
			if res.Parents[i].Parent != want {
				t.Fatalf("parent[%d]: want %s, got %s", i, want, res.Parents[i].Parent)
			}
			if !res.Parents[i].VerifyEligible {
				t.Fatalf("parent[%d] (%s) expected eligible, got hold=%q gaps=%+v",
					i, want, res.Parents[i].HoldReason, res.Parents[i].Gaps)
			}
		}

		// Concurrency limit = 1 dispatches only the first parent and holds the remaining two.
		recConc, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:     res,
			Input:      &in,
			Now:        in.EvaluatedAt,
			EntryPoint: CapabilityScheduleEntryOrdinaryStage2,
			ScheduleOptions: CapabilityGraphScheduleOptions{
				MaxConcurrentVerifyJobs: 1,
			},
		})
		if err != nil {
			t.Fatalf("ReconcileCapabilityDispatch(concurrency): %v", err)
		}
		if recConc.NewDispatchesCount != 1 {
			t.Fatalf("expected concurrency cap to allow 1 dispatch, got %d", recConc.NewDispatchesCount)
		}
		if recConc.Decisions[0].Action != CapabilityDispatchActionDispatchVerify ||
			recConc.Decisions[1].HoldReason != "concurrency_limit_reached" ||
			recConc.Decisions[2].HoldReason != "concurrency_limit_reached" {
			t.Fatalf("expected first dispatched and rest held by concurrency, got %+v", recConc.Decisions)
		}

		// Independent verifier rejection when only same-group builder candidate exists.
		recNoIndep, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:     res,
			Input:      &in,
			Now:        in.EvaluatedAt,
			EntryPoint: CapabilityScheduleEntryOrdinaryStage2,
			ScheduleOptions: CapabilityGraphScheduleOptions{
				AvailableVerifiers: []CapabilityGraphVerifierCandidate{
					{Principal: "factory-builder", IndependenceGroup: "builder-group"},
				},
				BuilderGroupsByParent: map[CapabilityGraphRepoIssueRef][]string{
					{Repository: repoA, Number: 500}: {"builder-group"},
					{Repository: repoA, Number: 880}: {"builder-group"},
					{Repository: repoB, Number: 779}: {"builder-group"},
				},
			},
		})
		if err != nil {
			t.Fatalf("ReconcileCapabilityDispatch(no-indep): %v", err)
		}
		if recNoIndep.NewDispatchesCount != 0 || recNoIndep.Decisions[0].HoldReason != "no_independent_verifier_available" {
			t.Fatalf("expected hold when no independent verifier available, got new=%d decision=%+v", recNoIndep.NewDispatchesCount, recNoIndep.Decisions[0])
		}

		// Cooldown enforcement holds repoA#500 until cooldown expires while allowing unaffected parents.
		cooldownEnd := in.EvaluatedAt.Add(5 * time.Minute)
		recCooldown, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:     res,
			Input:      &in,
			Now:        in.EvaluatedAt,
			EntryPoint: CapabilityScheduleEntryOrdinaryStage2,
			ScheduleOptions: CapabilityGraphScheduleOptions{
				CooldownUntilByParent: map[CapabilityGraphRepoIssueRef]time.Time{
					{Repository: repoA, Number: 500}: cooldownEnd,
				},
			},
		})
		if err != nil {
			t.Fatalf("ReconcileCapabilityDispatch(cooldown): %v", err)
		}
		if recCooldown.Decisions[0].SubmitNewJob || recCooldown.Decisions[0].HoldReason != "cooldown_active" || recCooldown.Decisions[0].RetryAfter == nil {
			t.Fatalf("expected cooldown hold with retry_after on repoA#500, got %+v", recCooldown.Decisions[0])
		}
		if !recCooldown.Decisions[1].SubmitNewJob || !recCooldown.Decisions[2].SubmitNewJob {
			t.Fatalf("expected unaffected parents to dispatch, got %+v / %+v", recCooldown.Decisions[1], recCooldown.Decisions[2])
		}

		// Multi-project overlapping issue number (#779 in two separate projects) yields distinct keys & job IDs.
		kA := BuildCapabilityVerifyWorkItemKey(CapabilityGraphRepoIssueRef{Repository: repoA, Number: 779})
		kB := BuildCapabilityVerifyWorkItemKey(CapabilityGraphRepoIssueRef{Repository: repoB, Number: 779})
		if kA == kB || BuildCapabilityVerifyJobID(kA, res.Parents[2].ClosureDigest) == BuildCapabilityVerifyJobID(kB, res.Parents[2].ClosureDigest) {
			t.Fatalf("identical issue numbers across repos must produce distinct WorkItemKey and JobID")
		}
	})

	t.Run("refresh_state_cold_start_partial_and_empty_inventory", func(t *testing.T) {
		pol := DefaultCapabilityGraphPolicy("synthetic/planfi-cli")
		state, err := NewCapabilityGraphRefreshState("planfi-synthetic", []string{"synthetic/planfi-cli"}, pol)
		if err != nil {
			t.Fatalf("NewCapabilityGraphRefreshState: %v", err)
		}
		now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

		// Cold start: unavailable + capability_eligibility_unknown (never idle_no_eligible_work).
		coldIn := BuildCapabilityGraphInputFromRefreshState(state, now)
		coldRes, err := EvaluateCapabilityGraphWithOptions(coldIn, CapabilityGraphEvalOptions{RefreshState: &state})
		if err != nil {
			t.Fatalf("cold start eval: %v", err)
		}
		if coldRes.Generation.Completeness.Status != CapabilityGraphCompletenessUnavailable ||
			coldRes.SchedulerStatus != SchedulerStatusCapabilityEligibilityUnknown ||
			!coldRes.CountsObservedOnly {
			t.Fatalf("expected cold start unavailable + unknown eligibility, got completeness=%q status=%q observedOnly=%v",
				coldRes.Generation.Completeness.Status, coldRes.SchedulerStatus, coldRes.CountsObservedOnly)
		}

		// Exhaustive empty inventory: complete + idle_no_eligible_work + 0 parents.
		emptyIn := CapabilityGraphInput{
			Schema:          CapabilityGraphSchemaV1,
			ContractVersion: CapabilityGraphContractVersionV1,
			Project:         "planfi-synthetic",
			Repositories:    []string{"synthetic/planfi-cli"},
			EvaluatedAt:     now,
			LiveMode:        true,
			Policy:          pol,
			RootPages: []CapabilityGraphRootPage{
				{
					Repository:  "synthetic/planfi-cli",
					Page:        1,
					HasNextPage: false,
					ObservedAt:  evalTestTimePtr(now.Add(-10 * time.Second)),
					Issues:      nil,
				},
			},
		}
		emptyRes, err := EvaluateCapabilityGraph(emptyIn)
		if err != nil {
			t.Fatalf("empty inventory eval: %v", err)
		}
		if emptyRes.Generation.Completeness.Status != CapabilityGraphCompletenessComplete ||
			emptyRes.SchedulerStatus != SchedulerStatusIdleNoEligibleWork ||
			emptyRes.CountsObservedOnly ||
			emptyRes.ObservedParentCount != 0 {
			t.Fatalf("expected exhaustive empty complete + idle_no_eligible_work, got completeness=%q status=%q observedOnly=%v count=%d",
				emptyRes.Generation.Completeness.Status, emptyRes.SchedulerStatus, emptyRes.CountsObservedOnly, emptyRes.ObservedParentCount)
		}
	})
}

func TestCapabilityGraphV1RestartAndCorrectiveIdempotency(t *testing.T) {
	baseFix := loadC8FixtureInput(t)
	evalNow := baseFix.Input.EvaluatedAt

	evalC8 := func(t *testing.T, in CapabilityGraphInput, opts CapabilityGraphEvalOptions) CapabilityGraphResult {
		t.Helper()
		res, err := EvaluateCapabilityGraphWithOptions(in, opts)
		if err != nil {
			t.Fatalf("EvaluateCapabilityGraphWithOptions: %v", err)
		}
		return res
	}

	t.Run("duplicate_ticks_and_overlapping_passes_recover_single_job", func(t *testing.T) {
		res := evalC8(t, baseFix.Input, CapabilityGraphEvalOptions{})
		if len(res.Parents) != 1 || !res.Parents[0].VerifyEligible {
			t.Fatalf("expected C8 eligible, got %+v", res.Parents)
		}
		digestA := res.Parents[0].ClosureDigest

		// Tick 1: atomic reservation -> SubmitNewJob=true.
		r1, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result: res,
			Input:  &baseFix.Input,
			Now:    evalNow,
		})
		if err != nil {
			t.Fatalf("tick 1: %v", err)
		}
		if r1.NewDispatchesCount != 1 || !r1.Decisions[0].SubmitNewJob {
			t.Fatalf("tick 1 expected 1 new dispatch, got %+v", r1)
		}
		jobID := r1.Decisions[0].JobID
		if jobID == "" || r1.Receipts[0].Status != CapabilityGraphDispatchStatusReserved {
			t.Fatalf("expected reserved receipt with deterministic JobID, got %+v", r1.Receipts)
		}

		// Overlapping Pass 2 (5s later, within 60s reservation lease, JobStore not yet updated):
		// MUST NOT create a second job.
		r2, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:           res,
			Input:            &baseFix.Input,
			ExistingReceipts: r1.Receipts,
			Now:              evalNow.Add(5 * time.Second),
		})
		if err != nil {
			t.Fatalf("overlapping pass 2: %v", err)
		}
		if r2.NewDispatchesCount != 0 || r2.RecoveredJobsCount != 1 || r2.Decisions[0].SubmitNewJob || !r2.Decisions[0].RecoveredExistingJob || r2.Decisions[0].JobID != jobID {
			t.Fatalf("overlapping pass must recover existing reservation %q with 0 new jobs, got %+v", jobID, r2.Decisions[0])
		}

		// Duplicate Tick 3 after job submission (running in JobStore): recovers single job.
		submittedAt := evalNow.Add(6 * time.Second)
		r3, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:           res,
			Input:            &baseFix.Input,
			ExistingReceipts: r2.Receipts,
			JobStore: []CapabilityDispatchJobRecord{
				{
					JobID:         jobID,
					Key:           BuildCapabilityVerifyWorkItemKey(baseFix.TargetParent),
					ClosureDigest: digestA,
					Status:        CapabilityJobStatusRunning,
					SubmittedAt:   &submittedAt,
				},
			},
			Now: evalNow.Add(30 * time.Second),
		})
		if err != nil {
			t.Fatalf("duplicate tick 3: %v", err)
		}
		if r3.NewDispatchesCount != 0 || r3.RecoveredJobsCount != 1 || r3.Decisions[0].SubmitNewJob || r3.Decisions[0].JobID != jobID {
			t.Fatalf("duplicate tick must recover single running job %q, got %+v", jobID, r3.Decisions[0])
		}
		if r3.Receipts[0].Status != CapabilityGraphDispatchStatusRunning {
			t.Fatalf("expected reconciled receipt status=running, got %q", r3.Receipts[0].Status)
		}
	})

	t.Run("crash_after_submission_and_crash_before_submission", func(t *testing.T) {
		res := evalC8(t, baseFix.Input, CapabilityGraphEvalOptions{})
		digestA := res.Parents[0].ClosureDigest
		workKey := BuildCapabilityVerifyWorkItemKey(baseFix.TargetParent)

		// Reserve job on tick 1.
		r1, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result: res,
			Input:  &baseFix.Input,
			Now:    evalNow,
		})
		if err != nil {
			t.Fatalf("reserve: %v", err)
		}
		jobID := r1.Decisions[0].JobID

		// Scenario A: Crash AFTER submission to JobStore, BEFORE receipt updated to "submitted".
		// Restart happens 5 minutes later (past reservation lease) with ReconcileStaleReservations=true.
		submittedAt := evalNow.Add(2 * time.Second)
		afterCrash, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:           res,
			Input:            &baseFix.Input,
			ExistingReceipts: r1.Receipts, // still "reserved"
			JobStore: []CapabilityDispatchJobRecord{
				{
					JobID:         jobID,
					Key:           workKey,
					ClosureDigest: digestA,
					Status:        CapabilityJobStatusPending,
					SubmittedAt:   &submittedAt,
				},
			},
			Now: evalNow.Add(5 * time.Minute),
			ScheduleOptions: CapabilityGraphScheduleOptions{
				ReconcileStaleReservations: true,
			},
		})
		if err != nil {
			t.Fatalf("crash after submission recovery: %v", err)
		}
		if afterCrash.NewDispatchesCount != 0 || afterCrash.RecoveredJobsCount != 1 || afterCrash.Decisions[0].SubmitNewJob || afterCrash.Decisions[0].JobID != jobID {
			t.Fatalf("crash after submission must recover single existing job %q, got %+v", jobID, afterCrash.Decisions[0])
		}
		if afterCrash.Receipts[0].Status != CapabilityGraphDispatchStatusSubmitted {
			t.Fatalf("expected receipt upgraded to submitted, got %q", afterCrash.Receipts[0].Status)
		}

		// Scenario B: Crash after submission BEFORE even persisting a receipt, with ambiguous "unknown" job status.
		noReceiptCrash, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result: res,
			Input:  &baseFix.Input,
			JobStore: []CapabilityDispatchJobRecord{
				{
					JobID:         jobID,
					Key:           workKey,
					ClosureDigest: digestA,
					Status:        CapabilityJobStatusUnknown,
					SubmittedAt:   &submittedAt,
				},
			},
			Now: evalNow.Add(5 * time.Minute),
		})
		if err != nil {
			t.Fatalf("ambiguous crash recovery: %v", err)
		}
		if noReceiptCrash.NewDispatchesCount != 0 || !noReceiptCrash.Decisions[0].RecoveredExistingJob || noReceiptCrash.Decisions[0].JobID != jobID {
			t.Fatalf("ambiguous submission must recover existing job without duplicating, got %+v", noReceiptCrash.Decisions[0])
		}

		// Scenario C: Crash BEFORE submission (receipt is "reserved", JobStore confirmed empty).
		// Restart after lease expiry reclaims the SAME deterministic JobID and submits once.
		beforeCrash, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:           res,
			Input:            &baseFix.Input,
			ExistingReceipts: r1.Receipts,
			JobStore:         nil, // confirmed absent from JobStore
			Now:              evalNow.Add(5 * time.Minute),
			ScheduleOptions: CapabilityGraphScheduleOptions{
				ReconcileStaleReservations: true,
			},
		})
		if err != nil {
			t.Fatalf("crash before submission recovery: %v", err)
		}
		if beforeCrash.NewDispatchesCount != 1 || !beforeCrash.Decisions[0].SubmitNewJob || beforeCrash.Decisions[0].JobID != jobID {
			t.Fatalf("crash before submission must reclaim same deterministic JobID %q and submit once, got %+v", jobID, beforeCrash.Decisions[0])
		}
	})

	t.Run("previously_verified_closed_capability_unblocks_with_zero_jobs", func(t *testing.T) {
		// Include closed verified C7 #778 in RootPages as well to prove zero jobs are created for it
		// while dependent C8 #779 is unblocked cleanly.
		in := cloneCapabilityGraphInput(t, baseFix.Input)
		in.RootPages[0].Issues = append(in.RootPages[0].Issues, CapabilityGraphRepoIssueRef{
			Repository: "synthetic/planfi-cli",
			Number:     778,
		})
		res := evalC8(t, in, CapabilityGraphEvalOptions{})
		if len(res.Parents) != 2 {
			t.Fatalf("expected 2 evaluated parents (#778 and #779), got %d", len(res.Parents))
		}
		rec, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result: res,
			Input:  &in,
			Now:    evalNow,
		})
		if err != nil {
			t.Fatalf("reconcile closed prereq + open dependent: %v", err)
		}
		if rec.NewDispatchesCount != 1 {
			t.Fatalf("expected exactly 1 new dispatch (for #779 only, 0 for #778), got %d", rec.NewDispatchesCount)
		}
		if rec.Decisions[0].Parent.Number != 778 || rec.Decisions[0].SubmitNewJob {
			t.Fatalf("closed prerequisite #778 must produce 0 jobs, got %+v", rec.Decisions[0])
		}
		if rec.Decisions[1].Parent.Number != 779 || !rec.Decisions[1].SubmitNewJob {
			t.Fatalf("dependent #779 must unblock and dispatch 1 verify job, got %+v", rec.Decisions[1])
		}
	})

	t.Run("reopen_and_proof_revocation_suspend_receipt_and_hold_dependents", func(t *testing.T) {
		// First establish a submitted receipt for C8 #779.
		resBase := evalC8(t, baseFix.Input, CapabilityGraphEvalOptions{})
		digestA := resBase.Parents[0].ClosureDigest
		workKey := BuildCapabilityVerifyWorkItemKey(baseFix.TargetParent)
		priorReceipts := []CapabilityGraphDispatchReceipt{
			{
				Key:           workKey,
				ClosureDigest: digestA,
				JobID:         BuildCapabilityVerifyJobID(workKey, digestA),
				Status:        CapabilityGraphDispatchStatusSubmitted,
				SubmittedAt:   evalTestTimePtr(evalNow.Add(-2 * time.Minute)),
			},
		}

		// Case 1: Trusted reopen event on parent #779 immediately suspends prior receipt.
		inReopen := cloneCapabilityGraphInput(t, baseFix.Input)
		p := findIssueObs(&inReopen, 779)
		p.Events = append(p.Events, IssueEvent{
			ID:               9001,
			Event:            "reopened",
			Actor:            "factory-maintainer",
			ActorAssociation: "OWNER",
			CreatedAt:        evalNow.Add(-1 * time.Minute),
		})
		resReopen := evalC8(t, inReopen, CapabilityGraphEvalOptions{})
		if resReopen.Parents[0].VerifyEligible {
			t.Fatalf("reopened parent must not be verify eligible")
		}
		recReopen, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:           resReopen,
			Input:            &inReopen,
			ExistingReceipts: priorReceipts,
			Now:              evalNow,
		})
		if err != nil {
			t.Fatalf("reconcile reopen: %v", err)
		}
		if recReopen.NewDispatchesCount != 0 || recReopen.SuspendedReceiptsCount != 1 || !recReopen.Decisions[0].SuspendedPriorReceipt {
			t.Fatalf("expected prior receipt suspended and 0 dispatches on reopen, got %+v", recReopen)
		}
		if recReopen.Receipts[0].Status != CapabilityGraphDispatchStatusInvalidated {
			t.Fatalf("expected receipt status=invalidated after reopen, got %q", recReopen.Receipts[0].Status)
		}

		// Case 2: Proof revocation on prerequisite #778 holds dependent #779 and suspends its receipt.
		inRevokePrereq := cloneCapabilityGraphInput(t, baseFix.Input)
		resRevokePrereq := evalC8(t, inRevokePrereq, CapabilityGraphEvalOptions{
			EvidenceOptions: CapabilityGraphEvidenceOptions{
				Revocations: []CapabilityGraphProofRevocation{
					{
						Target:            CapabilityGraphRepoIssueRef{Repository: "synthetic/planfi-cli", Number: 778},
						Actor:             "factory-maintainer",
						AuthorAssociation: "OWNER",
						Reason:            "post-merge regression found in C7",
						RevokedAt:         evalNow.Add(-30 * time.Second),
					},
				},
			},
		})
		if resRevokePrereq.Parents[0].VerifyEligible {
			t.Fatalf("dependent #779 must be held when prerequisite #778 proof is revoked")
		}
		recRevoke, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:           resRevokePrereq,
			Input:            &inRevokePrereq,
			ExistingReceipts: priorReceipts,
			Now:              evalNow,
		})
		if err != nil {
			t.Fatalf("reconcile prereq revocation: %v", err)
		}
		if recRevoke.NewDispatchesCount != 0 || recRevoke.Decisions[0].SubmitNewJob || recRevoke.Decisions[0].Action != CapabilityDispatchActionHoldVisible {
			t.Fatalf("dependent must be visibly held with 0 dispatches on prereq revocation, got %+v", recRevoke.Decisions[0])
		}
	})

	t.Run("unchanged_incomplete_zero_redispatch_and_corrective_slice_retry_budget", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.EnableCapabilities = true
		cfg.MaxVerificationAttempts = 2
		retryPol := DefaultWorkItemRetryPolicy()
		retryPol.MaxUnproductiveAttempts = 2

		// Initial C8 closure digest A.
		resA := evalC8(t, baseFix.Input, CapabilityGraphEvalOptions{Config: &cfg, RetryPolicy: &retryPol})
		digestA := resA.Parents[0].ClosureDigest
		workKey := BuildCapabilityVerifyWorkItemKey(baseFix.TargetParent)
		jobA := BuildCapabilityVerifyJobID(workKey, digestA)

		// Verification attempt 1 completes with verdict="incomplete" on closure_digest A.
		inIncompleteA := cloneCapabilityGraphInput(t, baseFix.Input)
		shaA := "c80000000000000000000000000000000000000a"
		pA := findIssueObs(&inIncompleteA, 779)
		pA.CommentPages[1].Comments = append(pA.CommentPages[1].Comments, makeCompleteReportComment(
			t, 77950, "factory-verifier", "COLLABORATOR", 779,
			shaA, "incomplete", digestA,
			evalNow.Add(1*time.Minute),
			c8CriteriaIncomplete(shaA),
			[]BlockingGap{{Criterion: "AC-5", Description: "edge case gap", Severity: "blocking", Evidence: "test failed"}},
			nil, "",
		))
		receiptsAfterA := []CapabilityGraphDispatchReceipt{
			{
				Key:           workKey,
				ClosureDigest: digestA,
				JobID:         jobA,
				Status:        CapabilityGraphDispatchStatusCompleted,
				CompletedAt:   evalTestTimePtr(evalNow.Add(1 * time.Minute)),
			},
		}
		inIncompleteA.EvaluatedAt = evalNow.Add(2 * time.Minute)
		inIncompleteA.DispatchReceipts = receiptsAfterA

		// Unchanged incomplete evidence MUST yield zero redispatches.
		resIncompleteA := evalC8(t, inIncompleteA, CapabilityGraphEvalOptions{Config: &cfg, RetryPolicy: &retryPol})
		if resIncompleteA.Parents[0].VerifyEligible || resIncompleteA.Parents[0].CapabilityStatus.VerificationStatus != "incomplete" {
			t.Fatalf("expected unchanged incomplete evidence to be ineligible (status=incomplete), got eligible=%v status=%q",
				resIncompleteA.Parents[0].VerifyEligible, resIncompleteA.Parents[0].CapabilityStatus.VerificationStatus)
		}
		recNoRedispatch, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:           resIncompleteA,
			Input:            &inIncompleteA,
			ExistingReceipts: receiptsAfterA,
			Now:              inIncompleteA.EvaluatedAt,
			ScheduleOptions:  CapabilityGraphScheduleOptions{Config: &cfg, RetryPolicy: &retryPol},
		})
		if err != nil {
			t.Fatalf("reconcile unchanged incomplete: %v", err)
		}
		if recNoRedispatch.NewDispatchesCount != 0 || recNoRedispatch.Decisions[0].SubmitNewJob {
			t.Fatalf("unchanged incomplete evidence must cause zero redispatches, got %+v", recNoRedispatch.Decisions[0])
		}

		// Merge corrective slice #1096 -> produces new closure_digest B != A.
		// Eligible for EXACTLY ONE verification within existing retry budget (attemptsUsed=1 < 2, NOT reset to 0).
		inCorrective1 := cloneCapabilityGraphInput(t, inIncompleteA)
		addMergedCorrectiveSlice(
			&inCorrective1, 779, 1096, 2096, "cap-779:corrective-01",
			"c800000000000000000000000000000000001096",
			evalNow.Add(2*time.Minute+30*time.Second),
			evalNow.Add(2*time.Minute+35*time.Second),
		)
		inCorrective1.EvaluatedAt = evalNow.Add(3 * time.Minute)

		resB := evalC8(t, inCorrective1, CapabilityGraphEvalOptions{Config: &cfg, RetryPolicy: &retryPol})
		digestB := resB.Parents[0].ClosureDigest
		if digestB == "" || digestB == digestA {
			t.Fatalf("expected new closure_digest B != A after corrective slice merge, got A=%q B=%q", digestA, digestB)
		}
		if !resB.Parents[0].VerifyEligible || resB.Parents[0].DeclaredRequiredCount != 11 || resB.Parents[0].ProvedMergedCount != 11 {
			t.Fatalf("expected corrective closure 11/11 eligible, got eligible=%v %d/%d hold=%q gaps=%+v",
				resB.Parents[0].VerifyEligible, resB.Parents[0].ProvedMergedCount, resB.Parents[0].DeclaredRequiredCount, resB.Parents[0].HoldReason, resB.Parents[0].Gaps)
		}

		recB1, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:           resB,
			Input:            &inCorrective1,
			ExistingReceipts: receiptsAfterA,
			Now:              inCorrective1.EvaluatedAt,
			ScheduleOptions:  CapabilityGraphScheduleOptions{Config: &cfg, RetryPolicy: &retryPol},
		})
		if err != nil {
			t.Fatalf("reconcile corrective B1: %v", err)
		}
		if recB1.NewDispatchesCount != 1 || !recB1.Decisions[0].SubmitNewJob {
			t.Fatalf("expected exactly 1 verification dispatch for new corrective closure B, got %+v", recB1.Decisions[0])
		}
		if recB1.Decisions[0].RetryAttemptsUsed != 1 || recB1.Decisions[0].RetryBudgetLimit != 2 {
			t.Fatalf("new closure_digest MUST NOT reset retry budget: expected attemptsUsed=1/2, got %d/%d",
				recB1.Decisions[0].RetryAttemptsUsed, recB1.Decisions[0].RetryBudgetLimit)
		}
		if recB1.Decisions[0].JobID == jobA {
			t.Fatalf("expected distinct JobID for new closure_digest B, got same as A (%q)", jobA)
		}

		// Duplicate tick on closure_digest B produces zero second dispatch.
		recB2, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:           resB,
			Input:            &inCorrective1,
			ExistingReceipts: recB1.Receipts,
			Now:              inCorrective1.EvaluatedAt.Add(10 * time.Second),
			ScheduleOptions:  CapabilityGraphScheduleOptions{Config: &cfg, RetryPolicy: &retryPol},
		})
		if err != nil {
			t.Fatalf("duplicate tick on corrective B: %v", err)
		}
		if recB2.NewDispatchesCount != 0 || !recB2.Decisions[0].RecoveredExistingJob {
			t.Fatalf("duplicate tick on corrective B must not redispatch, got %+v", recB2.Decisions[0])
		}

		// Attempt 2 on closure_digest B also returns incomplete (budget now 2/2).
		// Merging a second corrective slice (#1097 -> closure_digest C) MUST still be blocked by retry budget!
		inCorrective2 := cloneCapabilityGraphInput(t, inCorrective1)
		shaB := "c80000000000000000000000000000000000000b"
		pB := findIssueObs(&inCorrective2, 779)
		pB.CommentPages[1].Comments = append(pB.CommentPages[1].Comments, makeCompleteReportComment(
			t, 77951, "factory-verifier", "COLLABORATOR", 779,
			shaB, "incomplete", digestB,
			evalNow.Add(3*time.Minute+30*time.Second),
			c8CriteriaIncomplete(shaB),
			[]BlockingGap{{Criterion: "AC-5", Description: "still failing", Severity: "blocking", Evidence: "test failed again"}},
			nil, "",
		))
		addMergedCorrectiveSlice(
			&inCorrective2, 779, 1097, 2097, "cap-779:corrective-02",
			"c800000000000000000000000000000000001097",
			evalNow.Add(4*time.Minute),
			evalNow.Add(4*time.Minute+5*time.Second),
		)
		inCorrective2.EvaluatedAt = evalNow.Add(4*time.Minute + 15*time.Second)

		receiptsAfterB := append([]CapabilityGraphDispatchReceipt(nil), receiptsAfterA...)
		receiptsAfterB = append(receiptsAfterB, CapabilityGraphDispatchReceipt{
			Key:           workKey,
			ClosureDigest: digestB,
			JobID:         recB1.Decisions[0].JobID,
			Status:        CapabilityGraphDispatchStatusCompleted,
			CompletedAt:   evalTestTimePtr(evalNow.Add(3*time.Minute + 30*time.Second)),
		})
		inCorrective2.DispatchReceipts = receiptsAfterB

		resC := evalC8(t, inCorrective2, CapabilityGraphEvalOptions{Config: &cfg, RetryPolicy: &retryPol})
		digestC := resC.Parents[0].ClosureDigest
		if digestC == "" || digestC == digestB {
			t.Fatalf("expected new closure_digest C != B, got %q", digestC)
		}
		if resC.Parents[0].VerifyEligible {
			t.Fatalf("expected budget-exhausted corrective closure C to be held (not eligible)")
		}
		recC, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:           resC,
			Input:            &inCorrective2,
			ExistingReceipts: receiptsAfterB,
			Now:              inCorrective2.EvaluatedAt,
			ScheduleOptions:  CapabilityGraphScheduleOptions{Config: &cfg, RetryPolicy: &retryPol},
		})
		if err != nil {
			t.Fatalf("reconcile corrective C: %v", err)
		}
		if recC.NewDispatchesCount != 0 || recC.Decisions[0].SubmitNewJob {
			t.Fatalf("new closure_digest C must NOT reset exhausted retry budget; got %+v", recC.Decisions[0])
		}
		if !strings.Contains(recC.Decisions[0].HoldReason, "retry_budget_exhausted") && !strings.Contains(recC.Decisions[0].HoldReason, "remediation_limit") {
			t.Fatalf("expected retry/remediation budget hold reason, got %q", recC.Decisions[0].HoldReason)
		}

		// Also verify ADR-0004 ControllerExport WorkItemExecutions failed verify attempts on
		// closure_digest A are NOT reset when a new corrective slice yields closure_digest B.
		inExecBudget := cloneCapabilityGraphInput(t, baseFix.Input)
		addMergedCorrectiveSlice(
			&inExecBudget, 779, 1098, 2098, "cap-779:corrective-exec",
			"c800000000000000000000000000000000001098",
			evalNow.Add(1*time.Minute),
			evalNow.Add(1*time.Minute+5*time.Second),
		)
		inExecBudget.EvaluatedAt = evalNow.Add(10 * time.Minute)
		// Refresh timestamps so observations are fresh at evalNow+10m.
		inExecBudget.RootPages[0].ObservedAt = evalTestTimePtr(inExecBudget.EvaluatedAt.Add(-10 * time.Second))
		for i := range inExecBudget.Issues {
			inExecBudget.Issues[i].ObservedAt = evalTestTimePtr(inExecBudget.EvaluatedAt.Add(-10 * time.Second))
			for j := range inExecBudget.Issues[i].CommentPages {
				inExecBudget.Issues[i].CommentPages[j].ObservedAt = evalTestTimePtr(inExecBudget.EvaluatedAt.Add(-10 * time.Second))
			}
		}
		for i := range inExecBudget.PullRequests {
			inExecBudget.PullRequests[i].ObservedAt = evalTestTimePtr(inExecBudget.EvaluatedAt.Add(-10 * time.Second))
		}
		inExecBudget.ControllerExport.WorkItemExecutions = []ControllerWorkItemExecution{
			{
				JobID:          "pf-verify-issue-779-old-1",
				Repository:     "synthetic/planfi-cli",
				TargetKey:      "issue-779",
				Issue:          779,
				Stage:          CapabilityStageVerify,
				Outcome:        "failed",
				FailureClass:   FailureClassImplementationDefect,
				FailureSubcode: FailureSubcodeHardExitMissingSummary,
				CompletedAt:    evalTestTimePtr(evalNow.Add(-20 * time.Minute)),
			},
			{
				JobID:          "pf-verify-issue-779-old-2",
				Repository:     "synthetic/planfi-cli",
				TargetKey:      "issue-779",
				Issue:          779,
				Stage:          CapabilityStageVerify,
				Outcome:        "failed",
				FailureClass:   FailureClassImplementationDefect,
				FailureSubcode: FailureSubcodeHardExitMissingSummary,
				CompletedAt:    evalTestTimePtr(evalNow.Add(-10 * time.Minute)),
			},
		}
		resExecBudget := evalC8(t, inExecBudget, CapabilityGraphEvalOptions{Config: &cfg, RetryPolicy: &retryPol})
		if resExecBudget.Parents[0].VerifyEligible || resExecBudget.Parents[0].HoldReason != "retry_budget_exhausted" {
			t.Fatalf("expected ADR-0004 failed verify executions to exhaust budget across new closure_digest, got eligible=%v hold=%q",
				resExecBudget.Parents[0].VerifyEligible, resExecBudget.Parents[0].HoldReason)
		}
	})

	t.Run("valid_older_verification_survives_unrelated_branch_commit", func(t *testing.T) {
		resA := evalC8(t, baseFix.Input, CapabilityGraphEvalOptions{})
		digestA := resA.Parents[0].ClosureDigest
		workKey := BuildCapabilityVerifyWorkItemKey(baseFix.TargetParent)
		jobA := BuildCapabilityVerifyJobID(workKey, digestA)

		// Attach valid complete verification report bound to closure_digest A and SHA_1.
		inVerified := cloneCapabilityGraphInput(t, baseFix.Input)
		sha1 := "c800000000000000000000000000000000000001"
		p := findIssueObs(&inVerified, 779)
		p.CommentPages[1].Comments = append(p.CommentPages[1].Comments, makeCompleteReportComment(
			t, 77960, "factory-verifier", "COLLABORATOR", 779,
			sha1, "complete", digestA,
			evalNow.Add(1*time.Minute),
			c8CriteriaAllVerified(sha1),
			nil, nil, "",
		))

		// Later, an unrelated PR #9999 merges on main with a brand-new commit SHA.
		unrelatedMergedAt := evalNow.Add(2 * time.Minute)
		inVerified.PullRequests = append(inVerified.PullRequests, CapabilityGraphPRObservation{
			PullRequest: PullRequest{
				Number:            9999,
				Repository:        "synthetic/planfi-cli",
				Title:             "Unrelated docs typo fix on main",
				Body:              "Closes #9998",
				State:             "closed",
				Merged:            true,
				Author:            "factory-builder",
				AuthorAssociation: "COLLABORATOR",
				HeadRef:           "docs/9998",
				HeadSHA:           "9999999999999999999999999999999999999999",
				HeadRepoFullName:  "synthetic/planfi-cli",
				BaseRef:           "main",
				BaseRepoFullName:  "synthetic/planfi-cli",
				ClosingRefs:       []ClosingIssueRef{{Repository: "synthetic/planfi-cli", Issue: 9998}},
				CreatedAt:         evalNow.Add(90 * time.Second),
				MergedAt:          evalTestTimePtr(unrelatedMergedAt),
				ClosedAt:          evalTestTimePtr(unrelatedMergedAt),
			},
			MergeCommitSHA:       "9999999999999999999999999999999999999999",
			MergeCommitReachable: boolPtrCG(true),
			DefaultBranch:        "main",
			ObservedAt:           evalTestTimePtr(unrelatedMergedAt),
		})
		inVerified.EvaluatedAt = evalNow.Add(2*time.Minute + 30*time.Second)

		completedReceipt := []CapabilityGraphDispatchReceipt{
			{
				Key:           workKey,
				ClosureDigest: digestA,
				JobID:         jobA,
				Status:        CapabilityGraphDispatchStatusCompleted,
				CompletedAt:   evalTestTimePtr(evalNow.Add(1 * time.Minute)),
			},
		}

		resAfterUnrelated := evalC8(t, inVerified, CapabilityGraphEvalOptions{})
		pRes := resAfterUnrelated.Parents[0]
		if pRes.ClosureDigest != digestA {
			t.Fatalf("unrelated branch commit must not change closure_digest: want %q got %q", digestA, pRes.ClosureDigest)
		}
		if pRes.CapabilityStatus.VerificationStatus != "verified" || pRes.VerifyEligible {
			t.Fatalf("valid older verification must survive unrelated branch commit: got status=%q eligible=%v gaps=%+v",
				pRes.CapabilityStatus.VerificationStatus, pRes.VerifyEligible, pRes.Gaps)
		}

		rec, err := ReconcileCapabilityDispatch(CapabilityDispatchReconcileInput{
			Result:           resAfterUnrelated,
			Input:            &inVerified,
			ExistingReceipts: completedReceipt,
			Now:              inVerified.EvaluatedAt,
		})
		if err != nil {
			t.Fatalf("reconcile after unrelated commit: %v", err)
		}
		if rec.NewDispatchesCount != 0 || rec.SuspendedReceiptsCount != 0 || rec.Decisions[0].Action != CapabilityDispatchActionAlreadyVerified || rec.Decisions[0].SubmitNewJob {
			t.Fatalf("expected already_verified with 0 new jobs and intact receipt, got %+v", rec)
		}
		if rec.Receipts[0].Status != CapabilityGraphDispatchStatusCompleted {
			t.Fatalf("expected completed receipt preserved, got %q", rec.Receipts[0].Status)
		}
	})
}
