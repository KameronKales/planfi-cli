package factorycontrol

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestScopeAssessmentDeterministicClassification(t *testing.T) {
	small, reasons := AssessScope(ScopeAssessment{
		Complexity:             "low",
		EstimatedLOC:           220,
		AffectedDomains:        []string{"retirement"},
		NewOrModifiedContracts: []string{"ops.retirement_rmd"},
		FinancialRisk:          "low",
	})
	if small != ScopeSingleSlice || len(reasons) != 0 {
		t.Fatalf("expected single-slice with no decomposition reasons, got %q (%v)", small, reasons)
	}

	large, reasons := AssessScope(ScopeAssessment{
		Complexity:             "high",
		EstimatedLOC:           1400,
		AffectedDomains:        []string{"retirement", "tax", "invest", "cli"},
		NewOrModifiedContracts: []string{"ops.drawdown_compare", "ops.roth_schedule", "ops.magi_guard"},
		FinancialRisk:          "high",
		MultipleEngines:        true,
		JurisdictionRules:      true,
		PriorScopeTimeouts:     1,
	})
	if large != ScopeMultiSliceCapability || len(reasons) < 5 {
		t.Fatalf("expected multi-slice-capability with multiple reasons, got %q (%v)", large, reasons)
	}
}

func TestOrdinarySmallFeatureUnaffectedByCapabilityFlag(t *testing.T) {
	snap := Snapshot{
		Repository: "synthetic/planfi",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "CI", Status: "completed", Conclusion: "success", HeadSHA: "aaaa1111"}},
		Issues: []Issue{
			{
				Number: 201,
				Title:  "Add single-slice RMD rounding edge case",
				State:  "open",
				Labels: []string{"stage:ready", "mix:feature", LabelScopeSingleSlice},
			},
		},
	}
	cfg := DefaultConfig()
	cfg.EnableCapabilities = true

	dec, err := Evaluate(snap, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if dec.Action != "dispatch_issue" || dec.SelectedIssue == nil || dec.SelectedIssue.Number != 201 {
		t.Fatalf("expected ordinary small feature to dispatch directly without extra LLM stages, got %+v", dec)
	}
}

func TestParentCapabilityNeverDispatchedDirectly(t *testing.T) {
	parent := makeApprovedIssue(Issue{
		Number: 452,
		Title:  "Unified multi-year tax-aware retirement drawdown engine",
		State:  "open",
		Labels: []string{LabelTypeCapability, "stage:ready", "mix:feature"},
		Capability: &CapabilityMeta{
			AcceptanceCriteria: []AcceptanceCriterion{
				{ID: "AC-1", Description: "Deterministic withdrawal ordering", Required: true},
			},
		},
	}, "claude/claude-opus-4-6", nil, ArchApprovalOptions{})
	snap := Snapshot{
		Repository: "synthetic/planfi",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "CI", Status: "completed", Conclusion: "success"}},
		Issues:     []Issue{parent},
	}

	// Flag disabled: parent still must never be dispatched as engineering task.
	decOff, err := Evaluate(snap, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if decOff.Action == "dispatch_issue" {
		t.Fatalf("parent capability must never dispatch directly when flag is off: %+v", decOff)
	}
	if decOff.Action != "hold" || len(decOff.Blocked) != 1 || decOff.Blocked[0].Number != 452 {
		t.Fatalf("expected parent capability to be held/blocked when flag is off, got %+v", decOff)
	}

	// Flag enabled: routes to decompose_capability, never dispatch_issue.
	cfgOn := DefaultConfig()
	cfgOn.EnableCapabilities = true
	decOn, err := Evaluate(snap, cfgOn)
	if err != nil {
		t.Fatal(err)
	}
	if decOn.Action != "decompose_capability" || decOn.SelectedIssue == nil || decOn.SelectedIssue.Number != 452 {
		t.Fatalf("expected decompose_capability for undecomposed parent, got %+v", decOn)
	}
}

func TestValidateDecompositionRejectsAllInvalidConditions(t *testing.T) {
	parent := makeApprovedIssue(Issue{
		Number: 452,
		Title:  "Unified drawdown engine",
		State:  "open",
		Labels: []string{LabelTypeCapability, "mix:feature"},
		Capability: &CapabilityMeta{
			AcceptanceCriteria: []AcceptanceCriterion{
				{ID: "AC-1", Description: "Ordering contract", Required: true},
				{ID: "AC-2", Description: "Taxable gains integration", Required: true},
				{ID: "AC-3", Description: "Deferred v2 item", Required: true, Deferred: true},
			},
		},
		ScopeAssessment: &ScopeAssessment{
			FinancialRisk:   "high",
			AffectedDomains: []string{"retirement", "tax", "invest", "cli"},
		},
	}, "claude/claude-opus-4-6", nil, ArchApprovalOptions{})

	// Valid plan passes and flags conditional independent review for high financial risk.
	validPlan := DecompositionPlan{
		CapabilityIssue:      452,
		RequiredIntegrations: []string{"ops.drawdown_compare"},
		IntegrationOwners:    map[string]string{"ops.drawdown_compare": "slice-2"},
		Slices: []PlannedSlice{
			{
				Key:                "slice-1",
				Title:              "Establish withdrawal policy contract",
				Outcome:            "Deterministic ordering policy exposed in Go package",
				Scope:              "internal/retirement policy ordering",
				ParentCapability:   452,
				AcceptanceCriteria: []string{"Deterministic ordering for taxable/traditional/Roth"},
				ContractVersions:   map[string]string{"drawdown_policy": "v1"},
				RequiredTests:      []string{"TestWithdrawalOrderDeterministic"},
				SatisfiesCriteria:  []string{"AC-1"},
			},
			{
				Key:                "slice-2",
				Title:              "Integrate taxable-account withdrawals",
				Outcome:            "Taxable withdrawals and realized gains exposed via ops",
				Scope:              "internal/retirement + cli/ops_retirement.go",
				ParentCapability:   452,
				DependsOn:          []string{"slice-1"},
				AcceptanceCriteria: []string{"Realized gains match independent tax fixture"},
				ContractVersions:   map[string]string{"drawdown_policy": "v1"},
				RequiredTests:      []string{"TestTaxableDrawdownIntegration"},
				SatisfiesCriteria:  []string{"AC-2"},
			},
		},
	}

	val := ValidateDecomposition(parent, validPlan)
	if !val.Valid {
		t.Fatalf("expected valid plan to pass, got errors: %+v", val.Errors)
	}
	if !val.RequiresIndependentReview {
		t.Fatalf("expected high-risk capability to require conditional independent decomposition review")
	}
	if strings.Join(val.TopologicalOrder, ",") != "slice-1,slice-2" {
		t.Fatalf("unexpected topological order: %v", val.TopologicalOrder)
	}

	// Invalid plan violating all 8 rules.
	badPlan := DecompositionPlan{
		CapabilityIssue:      452,
		RequiredIntegrations: []string{"ops.unowned"},
		IntegrationOwners:    map[string]string{},
		Slices: []PlannedSlice{
			{
				Key:               "s1",
				Title:             "Duplicate title",
				Outcome:           "", // missing outcome
				Scope:             "same scope",
				DependsOn:         []string{"s2", "missing-slice"}, // cycle + undefined
				ContractVersions:  map[string]string{"policy": "v1"},
				SatisfiesCriteria: []string{"AC-1"}, // AC-2 missing
			},
			{
				Key:              "s2",
				Title:            "Duplicate title", // duplicate responsibility
				Outcome:          "Valid outcome",
				Scope:            "same scope",                      // duplicate scope
				DependsOn:        []string{"s1"},                    // cycle
				ContractVersions: map[string]string{"policy": "v2"}, // contract conflict
				RequiredTests:    nil,                               // missing tests
			},
		},
	}
	badRes := ValidateDecomposition(parent, badPlan)
	if badRes.Valid {
		t.Fatal("expected invalid decomposition plan to be rejected")
	}
	gotCodes := map[string]bool{}
	for _, e := range badRes.Errors {
		gotCodes[e.Code] = true
	}
	for _, want := range []string{
		"missing_ac_coverage",
		"circular_dependency",
		"duplicate_responsibility",
		"undefined_dependency",
		"missing_test_requirements",
		"missing_outcome",
		"unowned_integration",
		"contract_conflict",
	} {
		if !gotCodes[want] {
			t.Errorf("expected validation error code %q, got errors: %+v", want, badRes.Errors)
		}
	}
}

func TestIdempotentChildMaterializationPreventsDuplicates(t *testing.T) {
	parent := makeApprovedIssue(Issue{
		Number: 452,
		Title:  "Unified drawdown engine",
		State:  "open",
		Labels: []string{LabelTypeCapability, "mix:feature"},
		Capability: &CapabilityMeta{
			AcceptanceCriteria: []AcceptanceCriterion{
				{ID: "AC-1", Description: "Policy", Required: true},
				{ID: "AC-2", Description: "Taxable", Required: true},
			},
		},
	}, "claude/claude-opus-4-6", nil, ArchApprovalOptions{})
	plan := DecompositionPlan{
		CapabilityIssue: 452,
		Slices: []PlannedSlice{
			{
				Key:                "slice-1",
				Title:              "Policy contract",
				Outcome:            "Policy contract tested",
				Scope:              "policy",
				AcceptanceCriteria: []string{"AC-1"},
				RequiredTests:      []string{"TestPolicy"},
				SatisfiesCriteria:  []string{"AC-1"},
			},
			{
				Key:                "slice-2",
				Title:              "Taxable integration",
				Outcome:            "Taxable tested",
				Scope:              "taxable",
				DependsOn:          []string{"slice-1"},
				AcceptanceCriteria: []string{"AC-2"},
				RequiredTests:      []string{"TestTaxable"},
				SatisfiesCriteria:  []string{"AC-2"},
			},
		},
	}

	// First run: creates both children.
	first, err := PlanChildMaterialization(parent, plan, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.ToCreate) != 2 {
		t.Fatalf("expected 2 children to create, got %d", len(first.ToCreate))
	}

	// Simulate partial creation (retry/webhook replay after slice-1 already materialized).
	existing := []Issue{
		{
			Number: 501,
			Title:  first.ToCreate[0].Title,
			Body:   first.ToCreate[0].Body,
			State:  "open",
			Labels: first.ToCreate[0].Labels,
		},
	}
	second, err := PlanChildMaterialization(parent, plan, existing)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.ToCreate) != 1 || second.ToCreate[0].SliceKey != "cap-452:slice-2" {
		t.Fatalf("expected only slice-2 to be created on retry, got %+v", second.ToCreate)
	}
	if second.AlreadyExists["cap-452:slice-1"] != 501 {
		t.Fatalf("expected slice-1 mapped to existing issue #501, got %+v", second.AlreadyExists)
	}
}

func TestDependencyAwareSchedulingAndUnblocking(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EnableCapabilities = true

	parent := Issue{
		Number: 452,
		Title:  "Drawdown engine",
		State:  "open",
		Labels: []string{LabelTypeCapability, "mix:feature"},
		Capability: &CapabilityMeta{
			AcceptanceCriteria: []AcceptanceCriterion{
				{ID: "AC-1", Description: "Policy", Required: true},
				{ID: "AC-2", Description: "Taxable", Required: true},
			},
		},
	}
	child1 := Issue{
		Number: 461,
		Title:  "Slice 1: Policy",
		State:  "open",
		Labels: []string{LabelTypeSlice, "stage:ready", "mix:feature"},
		Slice:  &SliceMeta{ParentCapability: 452, SliceKey: "cap-452:slice-1", SatisfiesCriteria: []string{"AC-1"}},
	}
	child2 := Issue{
		Number: 462,
		Title:  "Slice 2: Taxable",
		State:  "open",
		Labels: []string{LabelTypeSlice, "stage:ready", "mix:feature"},
		Slice:  &SliceMeta{ParentCapability: 452, SliceKey: "cap-452:slice-2", DependsOn: []int{461}, SatisfiesCriteria: []string{"AC-2"}},
	}
	unrelated := Issue{
		Number: 470,
		Title:  "Unrelated DX fix",
		State:  "open",
		Labels: []string{"stage:ready", "mix:dx"},
	}

	// Step A: child2 is blocked by unmerged child1; child1 is runnable; unrelated DX fix is also runnable.
	snapA := Snapshot{
		Repository: "synthetic/planfi",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "CI", Status: "completed", Conclusion: "success", HeadSHA: "1111aaaa"}},
		Issues:     []Issue{parent, child1, child2, unrelated},
	}
	decA, err := Evaluate(snapA, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(decA.Blocked) != 1 || decA.Blocked[0].Number != 462 || !strings.Contains(decA.Blocked[0].Reason, "#461") {
		t.Fatalf("expected child #462 blocked by #461, got %+v", decA.Blocked)
	}
	if len(decA.Capabilities) != 1 || decA.Capabilities[0].ChildrenRunnable != 1 || decA.Capabilities[0].ChildrenBlocked != 1 {
		t.Fatalf("unexpected capability progress: %+v", decA.Capabilities)
	}
	if !strings.Contains(decA.Capabilities[0].SummaryText, "Capability #452") ||
		!strings.Contains(decA.Capabilities[0].SummaryText, "Acceptance criteria covered: 0/2") {
		t.Fatalf("unexpected capability summary text:\n%s", decA.Capabilities[0].SummaryText)
	}

	// Step B: child1 closed WITHOUT a merged PR must NOT unblock child2.
	child1ClosedNoMerge := child1
	child1ClosedNoMerge.State = "closed"
	snapB := Snapshot{
		Repository: "synthetic/planfi",
		MainRuns:   snapA.MainRuns,
		Issues:     []Issue{parent, child1ClosedNoMerge, child2},
	}
	decB, err := Evaluate(snapB, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if decB.Action == "dispatch_issue" && decB.SelectedIssue != nil && decB.SelectedIssue.Number == 462 {
		t.Fatalf("closed child without merged PR must not unblock dependent slice #462")
	}

	// Step C: child1 has a merged PR -> child2 automatically unblocks and dispatches!
	snapC := Snapshot{
		Repository: "synthetic/planfi",
		MainRuns:   snapA.MainRuns,
		Issues:     []Issue{parent, child1ClosedNoMerge, child2},
		PullRequests: []PullRequest{
			{Number: 901, State: "closed", Merged: true, LinkedIssues: []int{461}},
		},
	}
	decC, err := Evaluate(snapC, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if decC.Action != "dispatch_issue" || decC.SelectedIssue == nil || decC.SelectedIssue.Number != 462 {
		t.Fatalf("expected child #462 to unblock and dispatch after #461 merged, got %+v", decC)
	}
	if decC.Capabilities[0].ChildrenMerged != 1 || decC.Capabilities[0].CriteriaCovered != 1 {
		t.Fatalf("expected 1 merged child and 1 covered AC, got %+v", decC.Capabilities[0])
	}
}

func TestCompletenessVerificationAndBoundedRemediation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EnableCapabilities = true
	cfg.MaxVerificationAttempts = 2
	cfg.MaxFollowUpSlices = 2

	created := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	verifiedAt := created.Add(6 * time.Hour)

	parent := Issue{
		Number:    452,
		Title:     "Drawdown engine",
		State:     "open",
		Labels:    []string{LabelTypeCapability, "mix:feature"},
		CreatedAt: created,
		Capability: &CapabilityMeta{
			AcceptanceCriteria: []AcceptanceCriterion{
				{ID: "AC-1", Description: "Ordering", Required: true},
				{ID: "AC-2", Description: "IRMAA thresholds", Required: true},
			},
		},
	}
	c1 := Issue{Number: 461, State: "closed", Labels: []string{LabelTypeSlice}, Slice: &SliceMeta{ParentCapability: 452, SatisfiesCriteria: []string{"AC-1"}}}
	c2 := Issue{Number: 462, State: "closed", Labels: []string{LabelTypeSlice}, Slice: &SliceMeta{ParentCapability: 452, SatisfiesCriteria: []string{"AC-2"}}}
	prs := []PullRequest{
		{Number: 901, State: "closed", Merged: true, LinkedIssues: []int{461}},
		{Number: 902, State: "closed", Merged: true, LinkedIssues: []int{462}},
	}

	// All children merged, no completeness report yet -> must NOT be verified; must schedule verify_capability.
	snapEligible := Snapshot{
		Repository:   "synthetic/planfi",
		MainRuns:     []WorkflowRun{{ID: 10, Name: "CI", Status: "completed", Conclusion: "success", HeadSHA: "deadbeef1234"}},
		Issues:       []Issue{parent, c1, c2},
		PullRequests: prs,
	}
	decEligible, err := Evaluate(snapEligible, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if decEligible.Action != "verify_capability" || decEligible.SelectedIssue == nil || decEligible.SelectedIssue.Number != 452 {
		t.Fatalf("expected verify_capability when all children merged without report, got %+v", decEligible)
	}
	if decEligible.Capabilities[0].VerificationStatus != "eligible" {
		t.Fatalf("verification must not pass solely because children are closed; got %q", decEligible.Capabilities[0].VerificationStatus)
	}

	// Incomplete report with blocking gap -> ValidateCompletenessReport accepts incomplete report; PlanRemediationSlices creates corrective slice.
	incompleteReport := CompletenessReport{
		CapabilityIssue:  452,
		VerificationSHA:  "deadbeef1234",
		Verdict:          "incomplete",
		CriteriaTotal:    2,
		CriteriaVerified: 1,
		CriteriaPartial:  0,
		CriteriaMissing:  1,
		Criteria: []CriterionEvidence{
			{Criterion: "AC-1", Status: CriterionImplementedVerified, Evidence: "TestWithdrawalOrder passes"},
			{Criterion: "AC-2", Status: CriterionNotImplemented, Evidence: "IRMAA thresholds missing across projection years"},
		},
		BlockingGaps: []BlockingGap{
			{
				Criterion:        "AC-2",
				Description:      "IRMAA thresholds are not evaluated across projection years",
				Severity:         "blocking",
				Evidence:         "TestDrawdownIRMAA failed",
				RecommendedSlice: "Integrate year-specific IRMAA thresholds",
			},
		},
		NonBlockingGaps: []BlockingGap{
			{
				Criterion:   "DX-1",
				Description: "Add extra CLI example in README",
				Severity:    "non_blocking",
				Evidence:    "Optional doc enhancement",
			},
		},
	}
	valInc := ValidateCompletenessReport(parent, incompleteReport, "deadbeef1234")
	if !valInc.Valid {
		t.Fatalf("expected valid incomplete report, got %+v", valInc.Errors)
	}

	rem := PlanRemediationSlices(parent, decEligible.Capabilities[0], incompleteReport, snapEligible.Issues, cfg)
	if rem.EscalateNeedsHuman || len(rem.CorrectiveSlices) != 1 || len(rem.NonBlockingFollowUps) != 1 {
		t.Fatalf("expected 1 corrective slice and 1 non-blocking follow-up, got %+v", rem)
	}
	// Idempotent remediation: re-running when corrective slice exists does not duplicate.
	existingCorrective := Issue{
		Number: 463,
		Title:  rem.CorrectiveSlices[0].Title,
		Body:   rem.CorrectiveSlices[0].Body,
		State:  "open",
		Labels: rem.CorrectiveSlices[0].Labels,
	}
	remAgain := PlanRemediationSlices(parent, decEligible.Capabilities[0], incompleteReport, append(snapEligible.Issues, existingCorrective), cfg)
	if len(remAgain.CorrectiveSlices) != 0 || remAgain.AlreadyExists[rem.CorrectiveSlices[0].SliceKey] != 463 {
		t.Fatalf("expected idempotent remediation skip, got %+v", remAgain)
	}

	// Exceeding MaxVerificationAttempts escalates parent to needs-human.
	parentLimit := parent
	parentLimit.CompletenessReports = []CompletenessReport{incompleteReport, incompleteReport}
	snapLimit := Snapshot{
		Repository:   "synthetic/planfi",
		MainRuns:     snapEligible.MainRuns,
		Issues:       []Issue{parentLimit, c1, c2},
		PullRequests: prs,
	}
	decLimit, err := Evaluate(snapLimit, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(decLimit.Escalations) != 1 || decLimit.Escalations[0].Number != 452 {
		t.Fatalf("expected escalation to needs-human when max verification attempts exceeded, got %+v", decLimit.Escalations)
	}

	// Stale SHA invalidates a "complete" report.
	completeReport := CompletenessReport{
		CapabilityIssue:  452,
		VerificationSHA:  "deadbeef1234",
		Verdict:          "complete",
		CriteriaTotal:    2,
		CriteriaVerified: 2,
		Criteria: []CriterionEvidence{
			{Criterion: "AC-1", Status: CriterionImplementedVerified, Evidence: "TestWithdrawalOrder passes"},
			{Criterion: "AC-2", Status: CriterionImplementedVerified, Evidence: "TestDrawdownIRMAA passes"},
		},
		VerifiedAt: verifiedAt,
	}
	staleVal := ValidateCompletenessReport(parent, completeReport, "9999ffff0000")
	if staleVal.Valid || !staleVal.StaleRevision {
		t.Fatalf("expected stale SHA to invalidate completeness report, got %+v", staleVal)
	}

	// Valid complete report matching head SHA marks capability verified and computes lead time.
	parentVerified := parent
	parentVerified.CompletenessReports = []CompletenessReport{completeReport}
	snapVerified := Snapshot{
		Repository:   "synthetic/planfi",
		MainRuns:     snapEligible.MainRuns,
		Issues:       []Issue{parentVerified, c1, c2},
		PullRequests: prs,
	}
	decVerified, err := Evaluate(snapVerified, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if decVerified.Capabilities[0].VerificationStatus != "verified" || decVerified.Capabilities[0].LeadTimeSeconds != 21600 {
		t.Fatalf("expected verified capability with 21600s lead time, got %+v", decVerified.Capabilities[0])
	}
	prom := FormatPrometheus(decVerified.Metrics)
	for _, want := range []string{
		"planfi_factory_capabilities_active 1",
		"planfi_factory_capabilities_verified_total 1",
	} {
		if !strings.Contains(prom, want) {
			t.Fatalf("prometheus output missing %q:\n%s", want, prom)
		}
	}
}

func TestDryRunMigrationSafetyAndMarkerParsing(t *testing.T) {
	metaJSON, _ := json.Marshal(CapabilityMeta{
		AcceptanceCriteria: []AcceptanceCriterion{{ID: "AC-1", Description: "Done", Required: true}},
	})
	snap := Snapshot{
		Repository: "synthetic/planfi",
		Issues: []Issue{
			{Number: 451, Title: "State income tax engine", State: "open", Labels: []string{"stage:spec", "mix:feature"}},
			{Number: 452, Title: "Multi-year tax-aware retirement drawdown engine", State: "open", Labels: []string{"stage:spec", "mix:feature"}},
			{Number: 453, Title: "Brokerage and bank importers", State: "open", Labels: []string{"stage:ready", "mix:feature"}},
			{Number: 454, Title: "Equity compensation and real estate household models", State: "open", Labels: []string{"stage:spec", "mix:feature", "needs-human"}},
			{Number: 455, Title: "Small CLI typo fix", State: "open", Labels: []string{"stage:ready", "mix:dx"}},
			{Number: 456, Title: "Already capability via marker", State: "open", Body: "<!-- planfi-capability-meta: " + string(metaJSON) + " -->"},
		},
		PullRequests: []PullRequest{
			{Number: 800, State: "open", LinkedIssues: []int{453}},
		},
	}

	mig := PlanMigration(snap, DefaultConfig())
	if !mig.DryRun {
		t.Fatal("expected dry_run=true")
	}
	byNum := map[int]MigrationCandidate{}
	for _, c := range mig.Candidates {
		byNum[c.Number] = c
	}
	if byNum[451].Recommendation != "migrate_to_capability" {
		t.Fatalf("expected #451 migrate_to_capability, got %+v", byNum[451])
	}
	if byNum[452].Recommendation != "migrate_to_capability" {
		t.Fatalf("expected #452 migrate_to_capability, got %+v", byNum[452])
	}
	if byNum[453].Recommendation != "skip" || !strings.Contains(byNum[453].SkipReason, "active in-flight PR #800") {
		t.Fatalf("expected #453 skipped due to active PR, got %+v", byNum[453])
	}
	if byNum[454].Recommendation != "skip" || !strings.Contains(byNum[454].SkipReason, "needs-human") {
		t.Fatalf("expected #454 skipped due to needs-human, got %+v", byNum[454])
	}
	if byNum[455].Recommendation != "keep_single_slice" {
		t.Fatalf("expected #455 keep_single_slice, got %+v", byNum[455])
	}
	if byNum[456].Recommendation != "skip" || !strings.Contains(byNum[456].SkipReason, "already tracked") {
		t.Fatalf("expected #456 skipped as already capability via HTML comment marker, got %+v", byNum[456])
	}
}

func TestResolveCapabilityMetaParsesDependsOn(t *testing.T) {
	cases := []struct {
		name string
		iss  Issue
		want []int
	}{
		{
			name: "single body depends-on",
			iss: Issue{
				Number: 800,
				Body:   "## Context\nDepends on: #639\n",
			},
			want: []int{639},
		},
		{
			name: "multiple body depends-on with self reference and duplicate ignored",
			iss: Issue{
				Number: 801,
				Body:   "Depends on: #100, #101, #801\nDepends-on: #101, #102\n",
			},
			want: []int{100, 101, 102},
		},
		{
			name: "structured capability meta json marker",
			iss: Issue{
				Number: 802,
				Body:   `<!-- planfi-capability-meta: {"depends_on":[700, 802, 701, 700]} -->`,
			},
			want: []int{700, 701},
		},
		{
			name: "no metadata returns nil",
			iss: Issue{
				Number: 803,
				Body:   "Plain issue without dependencies.",
			},
			want: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveCapabilityMeta(tc.iss)
			if tc.want == nil {
				if got != nil {
					t.Fatalf("expected nil CapabilityMeta, got %+v", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("expected CapabilityMeta with DependsOn=%v, got nil", tc.want)
			}
			if len(got.DependsOn) != len(tc.want) {
				t.Fatalf("DependsOn=%v, want %v", got.DependsOn, tc.want)
			}
			for i := range tc.want {
				if got.DependsOn[i] != tc.want[i] {
					t.Fatalf("DependsOn[%d]=%d, want %d (full=%v)", i, got.DependsOn[i], tc.want[i], got.DependsOn)
				}
			}
		})
	}
}

func TestParentCapabilityDependsOnBlocksAndUnblocks(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EnableCapabilities = true

	// Prerequisite #639 is open -> #800 must be blocked and #639 selected.
	snapBlocked := Snapshot{
		Repository: "synthetic/planfi",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "CI", Status: "completed", Conclusion: "success"}},
		Issues: []Issue{
			makeApprovedIssue(Issue{
				Number: 639,
				Title:  "Pre-v1.0.0 API consistency",
				State:  "open",
				Labels: []string{LabelTypeCapability, "stage:decompose", "mix:dx"},
			}, "claude/claude-opus-4-6", nil, ArchApprovalOptions{}),
			makeApprovedIssue(Issue{
				Number: 800,
				Title:  "C0: Universal versioned envelope",
				State:  "open",
				Labels: []string{LabelTypeCapability, "stage:decompose", "mix:feature"},
				Body:   "Depends on: #639\n",
			}, "claude/claude-opus-4-6", nil, ArchApprovalOptions{}),
			makeApprovedIssue(Issue{
				Number: 801,
				Title:  "C1: Household entities",
				State:  "open",
				Labels: []string{LabelTypeCapability, "stage:decompose", "mix:feature"},
				Body:   "Depends on: #800, #999\n", // #999 missing from snapshot -> fail closed
			}, "claude/claude-opus-4-6", nil, ArchApprovalOptions{}),
		},
	}

	dec, err := Evaluate(snapBlocked, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if dec.Action != "decompose_capability" || dec.SelectedIssue == nil || dec.SelectedIssue.Number != 639 {
		t.Fatalf("expected prerequisite #639 to be selected, got %+v", dec)
	}
	blockedReason := map[int]string{}
	for _, b := range dec.Blocked {
		blockedReason[b.Number] = b.Reason
	}
	if !strings.Contains(blockedReason[800], "#639") {
		t.Fatalf("expected #800 blocked by #639, got %q", blockedReason[800])
	}
	if !strings.Contains(blockedReason[801], "#800") || !strings.Contains(blockedReason[801], "#999") {
		t.Fatalf("expected #801 blocked by #800 and missing #999, got %q", blockedReason[801])
	}
	statusByNum := map[int]CapabilityStatus{}
	for _, st := range dec.Capabilities {
		statusByNum[st.CapabilityIssue] = st
	}
	if len(statusByNum[800].BlockedBy) != 1 || statusByNum[800].BlockedBy[0] != 639 {
		t.Fatalf("expected CapabilityStatus[800].BlockedBy=[639], got %v", statusByNum[800].BlockedBy)
	}

	// Now close #639 -> #800 automatically unblocks and becomes selected.
	snapUnblocked := snapBlocked
	snapUnblocked.Issues = append([]Issue(nil), snapBlocked.Issues...)
	snapUnblocked.Issues[0].State = "closed"

	dec2, err := Evaluate(snapUnblocked, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if dec2.Action != "decompose_capability" || dec2.SelectedIssue == nil || dec2.SelectedIssue.Number != 800 {
		t.Fatalf("expected #800 to unblock and be selected after #639 closes, got %+v", dec2)
	}
	for _, st := range dec2.Capabilities {
		if st.CapabilityIssue == 800 && len(st.BlockedBy) != 0 {
			t.Fatalf("expected #800 BlockedBy empty after #639 closes, got %v", st.BlockedBy)
		}
	}
}

func TestParentCapabilityCycleFailsClosed(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EnableCapabilities = true

	snap := Snapshot{
		Repository: "synthetic/planfi",
		MainRuns:   []WorkflowRun{{ID: 1, Name: "CI", Status: "completed", Conclusion: "success"}},
		Issues: []Issue{
			{
				Number: 900,
				Title:  "Cycle A",
				State:  "open",
				Labels: []string{LabelTypeCapability, "stage:decompose", "mix:feature"},
				Body:   "Depends on: #901\n",
			},
			{
				Number: 901,
				Title:  "Cycle B",
				State:  "open",
				Labels: []string{LabelTypeCapability, "stage:decompose", "mix:feature"},
				Body:   "Depends on: #900\n",
			},
		},
	}

	dec, err := Evaluate(snap, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if dec.Action != "hold" || dec.SelectedIssue != nil {
		t.Fatalf("expected cyclic capabilities to hold with no selection, got %+v", dec)
	}
	if len(dec.Blocked) != 2 {
		t.Fatalf("expected both cyclic capabilities in dec.Blocked, got %+v", dec.Blocked)
	}
	for _, b := range dec.Blocked {
		if !strings.Contains(b.Reason, "circular capability dependency") {
			t.Fatalf("expected circular dependency reason for #%d, got %q", b.Number, b.Reason)
		}
	}
	for _, st := range dec.Capabilities {
		if !st.DependencyCycle {
			t.Fatalf("expected DependencyCycle=true for #%d, got %+v", st.CapabilityIssue, st)
		}
	}
}
