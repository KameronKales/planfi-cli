package factorycontrol

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCapabilityGraphV1PolicyAndEnums(t *testing.T) {
	t.Run("default_policy_valid_and_matches_adr_0005", func(t *testing.T) {
		p := DefaultCapabilityGraphPolicy("synthetic/planfi-cli")
		if p.PolicyVersion != DefaultCapabilityGraphPolicyVersion {
			t.Fatalf("policy_version = %q, want %q", p.PolicyVersion, DefaultCapabilityGraphPolicyVersion)
		}
		if p.MaxRequestsPerPass != 50 {
			t.Fatalf("max_requests_per_pass = %d, want 50", p.MaxRequestsPerPass)
		}
		if p.FreshnessTTLSeconds != 300 {
			t.Fatalf("freshness_ttl_seconds = %d, want 300", p.FreshnessTTLSeconds)
		}
		if p.FullReconcileIntervalSeconds != 900 {
			t.Fatalf("full_reconcile_interval_seconds = %d, want 900", p.FullReconcileIntervalSeconds)
		}
		if p.MaxHoldSeconds != 1800 {
			t.Fatalf("max_hold_seconds = %d, want 1800", p.MaxHoldSeconds)
		}
		if p.MaxHoldSeconds < p.FullReconcileIntervalSeconds {
			t.Fatalf("max_hold_seconds (%d) < full_reconcile_interval_seconds (%d)", p.MaxHoldSeconds, p.FullReconcileIntervalSeconds)
		}
		if p.MaxGraphDepth <= 0 || p.MaxGraphNodes <= 0 || p.MaxCommentPages <= 0 || p.MaxAssociationPages <= 0 {
			t.Fatalf("graph bounds must be positive: %+v", p)
		}
		if err := ValidateCapabilityGraphPolicy(p); err != nil {
			t.Fatalf("ValidateCapabilityGraphPolicy(default) failed: %v", err)
		}
		if err := ValidateCapabilityGraphPolicyForProject(p, []string{"synthetic/planfi-cli"}); err != nil {
			t.Fatalf("ValidateCapabilityGraphPolicyForProject(default) failed: %v", err)
		}
		if err := ValidateCapabilityGraphPolicy(DefaultCapabilityGraphPolicy()); err != nil {
			t.Fatalf("ValidateCapabilityGraphPolicy(no-arg default) failed: %v", err)
		}
	})

	t.Run("policy_validation_rejects_invalid_bounds_edge_sources_and_repos", func(t *testing.T) {
		base := func() CapabilityGraphPolicy {
			return DefaultCapabilityGraphPolicy("synthetic/planfi-cli")
		}

		// Boundary check: MaxHoldSeconds == FullReconcileIntervalSeconds is valid.
		eqHold := base()
		eqHold.MaxHoldSeconds = eqHold.FullReconcileIntervalSeconds
		if err := ValidateCapabilityGraphPolicy(eqHold); err != nil {
			t.Fatalf("expected MaxHoldSeconds == FullReconcileIntervalSeconds to pass, got %v", err)
		}

		cases := []struct {
			name   string
			mutate func(*CapabilityGraphPolicy)
		}{
			{"empty_policy_version", func(p *CapabilityGraphPolicy) { p.PolicyVersion = "  " }},
			{"zero_requests_per_pass", func(p *CapabilityGraphPolicy) { p.MaxRequestsPerPass = 0 }},
			{"negative_requests_per_pass", func(p *CapabilityGraphPolicy) { p.MaxRequestsPerPass = -5 }},
			{"unbounded_requests_per_pass", func(p *CapabilityGraphPolicy) { p.MaxRequestsPerPass = MaxAllowedCapabilityGraphRequestsPerPass + 1 }},
			{"zero_freshness_ttl", func(p *CapabilityGraphPolicy) { p.FreshnessTTLSeconds = 0 }},
			{"unbounded_freshness_ttl", func(p *CapabilityGraphPolicy) {
				p.FreshnessTTLSeconds = MaxAllowedCapabilityGraphFreshnessTTLSeconds + 1
			}},
			{"zero_full_reconcile", func(p *CapabilityGraphPolicy) { p.FullReconcileIntervalSeconds = 0 }},
			{"unbounded_full_reconcile", func(p *CapabilityGraphPolicy) {
				p.FullReconcileIntervalSeconds = MaxAllowedCapabilityGraphFullReconcileIntervalSecs + 1
			}},
			{"zero_max_hold", func(p *CapabilityGraphPolicy) { p.MaxHoldSeconds = 0 }},
			{"unbounded_max_hold", func(p *CapabilityGraphPolicy) { p.MaxHoldSeconds = MaxAllowedCapabilityGraphMaxHoldSeconds + 1 }},
			{"max_hold_below_full_reconcile", func(p *CapabilityGraphPolicy) { p.MaxHoldSeconds = p.FullReconcileIntervalSeconds - 1 }},
			{"zero_max_graph_depth", func(p *CapabilityGraphPolicy) { p.MaxGraphDepth = 0 }},
			{"unbounded_max_graph_depth", func(p *CapabilityGraphPolicy) { p.MaxGraphDepth = MaxAllowedCapabilityGraphDepth + 1 }},
			{"zero_max_graph_nodes", func(p *CapabilityGraphPolicy) { p.MaxGraphNodes = 0 }},
			{"unbounded_max_graph_nodes", func(p *CapabilityGraphPolicy) { p.MaxGraphNodes = MaxAllowedCapabilityGraphNodes + 1 }},
			{"zero_max_comment_pages", func(p *CapabilityGraphPolicy) { p.MaxCommentPages = 0 }},
			{"unbounded_max_comment_pages", func(p *CapabilityGraphPolicy) { p.MaxCommentPages = MaxAllowedCapabilityGraphCommentPages + 1 }},
			{"zero_max_association_pages", func(p *CapabilityGraphPolicy) { p.MaxAssociationPages = 0 }},
			{"unbounded_max_association_pages", func(p *CapabilityGraphPolicy) { p.MaxAssociationPages = MaxAllowedCapabilityGraphAssociationPages + 1 }},
			{"empty_target_branches", func(p *CapabilityGraphPolicy) { p.AllowedTargetBranches = nil }},
			{"wildcard_target_branch", func(p *CapabilityGraphPolicy) { p.AllowedTargetBranches = []string{"*"} }},
			{"duplicate_target_branch", func(p *CapabilityGraphPolicy) { p.AllowedTargetBranches = []string{"main", "main"} }},
			{"empty_edge_sources", func(p *CapabilityGraphPolicy) { p.AllowedEdgeSources = nil }},
			{"unknown_edge_source_title_mention", func(p *CapabilityGraphPolicy) { p.AllowedEdgeSources = []string{"pr_title_mention"} }},
			{"unknown_edge_source_branch_name", func(p *CapabilityGraphPolicy) {
				p.AllowedEdgeSources = []string{"closing_issue_relation", "branch_name"}
			}},
			{"duplicate_edge_source", func(p *CapabilityGraphPolicy) {
				p.AllowedEdgeSources = []string{CapabilityGraphEdgeSourceClosingIssueRelation, CapabilityGraphEdgeSourceClosingIssueRelation}
			}},
			{"malformed_allowed_repo", func(p *CapabilityGraphPolicy) { p.AllowedRepositories = []string{"not-a-repo"} }},
			{"wildcard_allowed_repo", func(p *CapabilityGraphPolicy) { p.AllowedRepositories = []string{"synthetic/*"} }},
			{"duplicate_allowed_repo", func(p *CapabilityGraphPolicy) {
				p.AllowedRepositories = []string{"synthetic/planfi-cli", "SYNTHETIC/planfi-cli"}
			}},
			{"out_of_project_allowed_repo", func(p *CapabilityGraphPolicy) {
				p.ProjectRepositories = []string{"synthetic/planfi-cli"}
				p.AllowedRepositories = []string{"synthetic/planfi-cli", "external/lookalike-cli"}
			}},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p := base()
				tc.mutate(&p)
				err := ValidateCapabilityGraphPolicy(p)
				if err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
				if !errors.Is(err, ErrInvalidCapabilityGraphPolicy) {
					t.Fatalf("expected ErrInvalidCapabilityGraphPolicy for %s, got %v", tc.name, err)
				}
			})
		}

		// Explicit project-scope load-time check rejects out-of-project repo even when
		// Policy.ProjectRepositories was omitted.
		unscoped := DefaultCapabilityGraphPolicy()
		unscoped.AllowedRepositories = []string{"external/lookalike-cli"}
		if err := ValidateCapabilityGraphPolicyForProject(unscoped, []string{"synthetic/planfi-cli"}); !errors.Is(err, ErrInvalidCapabilityGraphPolicy) {
			t.Fatalf("expected ErrInvalidCapabilityGraphPolicy for out-of-project repo, got %v", err)
		}
		if err := ValidateCapabilityGraphPolicyForProject(base(), nil); !errors.Is(err, ErrInvalidCapabilityGraphPolicy) {
			t.Fatalf("expected ErrInvalidCapabilityGraphPolicy for empty project scope, got %v", err)
		}
	})

	t.Run("closed_v1_gap_codes_and_indeterminate_future_handling", func(t *testing.T) {
		wantCodes := []string{
			"root_page_failed",
			"child_missing",
			"association_ambiguous",
			"comment_page_unreadable",
			"prerequisite_absent",
			"rate_limited",
			"stale",
			"authority_unproved",
			"revision_unproved",
			"dependency_cycle",
			"source_unavailable",
		}
		gotCodes := CanonicalCapabilityGraphGapCodes()
		if !reflect.DeepEqual(gotCodes, wantCodes) {
			t.Fatalf("CanonicalCapabilityGraphGapCodes() = %v, want %v", gotCodes, wantCodes)
		}
		for _, code := range wantCodes {
			if !IsKnownCapabilityGraphGapCode(code) {
				t.Fatalf("IsKnownCapabilityGraphGapCode(%q) = false, want true", code)
			}
			c := ClassifyCapabilityGraphGapCode(code)
			if !c.Known || c.Health != ConsumerHealthDegraded || c.Indeterminate || !c.BlocksHealthy || c.AllowNominalIdle {
				t.Fatalf("unexpected classification for known gap %q: %+v", code, c)
			}
		}
		for _, unknown := range []string{"", "future_v1_1_quota_bucket", "unknown_gap_code"} {
			if IsKnownCapabilityGraphGapCode(unknown) {
				t.Fatalf("IsKnownCapabilityGraphGapCode(%q) = true, want false", unknown)
			}
			c := ClassifyCapabilityGraphGapCode(unknown)
			if c.Known || c.Health != ConsumerHealthIndeterminate || !c.Indeterminate || !c.BlocksHealthy || c.AllowNominalIdle {
				t.Fatalf("unknown gap %q must classify indeterminate and never healthy, got %+v", unknown, c)
			}
		}
	})

	t.Run("closed_v1_edge_sources", func(t *testing.T) {
		wantSources := []string{
			"closing_issue_relation",
			"factory_materialization_receipt",
		}
		if got := CanonicalCapabilityGraphEdgeSources(); !reflect.DeepEqual(got, wantSources) {
			t.Fatalf("CanonicalCapabilityGraphEdgeSources() = %v, want %v", got, wantSources)
		}
		for _, src := range wantSources {
			if !IsValidCapabilityGraphEdgeSource(src) {
				t.Fatalf("IsValidCapabilityGraphEdgeSource(%q) = false, want true", src)
			}
		}
		for _, bad := range []string{"", "pr_title_mention", "branch_name", "custom_plugin"} {
			if IsValidCapabilityGraphEdgeSource(bad) {
				t.Fatalf("IsValidCapabilityGraphEdgeSource(%q) = true, want false", bad)
			}
		}
	})

	t.Run("scheduler_status_completeness_and_additive_versioning", func(t *testing.T) {
		idle := ClassifyCapabilityGraphSchedulerStatus(SchedulerStatusIdleNoEligibleWork)
		if !idle.Known || idle.Health != ConsumerHealthHealthy || idle.Indeterminate || !idle.AllowNominalIdle {
			t.Fatalf("idle classification = %+v", idle)
		}
		work := ClassifyCapabilityGraphSchedulerStatus(SchedulerStatusWorkAvailable)
		if !work.Known || work.Health != ConsumerHealthHealthy || work.Indeterminate || work.AllowNominalIdle {
			t.Fatalf("work_available classification = %+v", work)
		}
		unkKnown := ClassifyCapabilityGraphSchedulerStatus(SchedulerStatusCapabilityEligibilityUnknown)
		if !unkKnown.Known || unkKnown.Health != ConsumerHealthIndeterminate || !unkKnown.Indeterminate || unkKnown.AllowNominalIdle {
			t.Fatalf("capability_eligibility_unknown must classify indeterminate, got %+v", unkKnown)
		}
		for _, future := range []string{"", "future_v1_1_reconciling_hold", "unexpected_status"} {
			got := ClassifyCapabilityGraphSchedulerStatus(future)
			if got.Known || got.Health != ConsumerHealthIndeterminate || !got.Indeterminate || got.AllowNominalIdle {
				t.Fatalf("unknown scheduler status %q must classify indeterminate (never healthy), got %+v", future, got)
			}
		}

		comp := ClassifyCapabilityGraphCompleteness(CapabilityGraphCompletenessComplete)
		if !comp.Known || !comp.Complete || comp.Indeterminate || comp.CountsObservedOnly || !comp.AllowTotalDisplay {
			t.Fatalf("complete classification = %+v", comp)
		}
		for _, degraded := range []string{CapabilityGraphCompletenessPartial, CapabilityGraphCompletenessUnavailable, "future_v1_1_partial_hold", ""} {
			got := ClassifyCapabilityGraphCompleteness(degraded)
			if got.Complete || !got.Indeterminate || !got.CountsObservedOnly || got.AllowTotalDisplay || got.Health != ConsumerHealthIndeterminate {
				t.Fatalf("completeness %q must classify indeterminate with observed-only counts, got %+v", degraded, got)
			}
		}

		for _, ver := range []string{"1.0", "1.1", "1.42"} {
			if !IsCompatibleCapabilityGraphContractVersion(ver) {
				t.Fatalf("expected additive v1 version %q to be compatible", ver)
			}
		}
		for _, ver := range []string{"", "0.9", "2.0", "1", "v1.0", "1.0.0"} {
			if IsCompatibleCapabilityGraphContractVersion(ver) {
				t.Fatalf("expected version %q to be incompatible with v1", ver)
			}
		}

		refA := CapabilityGraphRepoIssueRef{Repository: "Synthetic/Planfi-CLI", Number: 778}
		refB := CapabilityGraphRepoIssueRef{Repository: "synthetic/planfi-cli", Number: 779}
		if !refA.Valid() || refA.String() != "synthetic/planfi-cli#778" {
			t.Fatalf("unexpected refA normalization: %+v (%q)", refA, refA.String())
		}
		if CompareCapabilityGraphRepoIssueRef(refA, refB) >= 0 {
			t.Fatalf("expected %s < %s", refA, refB)
		}
		dispatchKey := BuildCapabilityDispatchKey(
			WorkItemKey{Repository: "Synthetic/Planfi-CLI", TargetKey: "issue-779", Stage: "verify"},
			"ABCDEF0123456789",
		)
		if dispatchKey != "synthetic/planfi-cli:issue-779:verify:abcdef0123456789" {
			t.Fatalf("BuildCapabilityDispatchKey = %q", dispatchKey)
		}
	})

	t.Run("adr_0005_structure_registry_manifest_and_digest", func(t *testing.T) {
		repoRoot := filepath.Join("..", "..")
		adrPath := filepath.Join(repoRoot, "docs", "adr", "0005-reconcile-authoritative-capability-graph.md")
		rawADR, err := os.ReadFile(adrPath)
		if err != nil {
			t.Fatalf("read ADR-0005: %v", err)
		}
		if bytes.HasPrefix(rawADR, []byte{0xEF, 0xBB, 0xBF}) {
			t.Fatalf("ADR-0005 must not contain a UTF-8 BOM")
		}
		if bytes.Contains(rawADR, []byte("\r\n")) {
			t.Fatalf("ADR-0005 must use LF line endings")
		}
		text := string(rawADR)

		// All 8 canonical metadata keys in exact TEMPLATE.md order.
		metaKeys := []string{
			"- **ADR-ID:** `ADR-0005`",
			"- **Status:** `Proposed`",
			"- **Date:** `",
			"- **Related Issues:** `",
			"- **Affected Domains:** `",
			"- **Supersedes:** `None`",
			"- **Superseded By:** `None`",
			"- **Invariants:** `INV-0005-01, INV-0005-02, INV-0005-03, INV-0005-04, INV-0005-05, INV-0005-06`",
		}
		prevIdx := -1
		for _, k := range metaKeys {
			idx := strings.Index(text, k)
			if idx < 0 {
				t.Fatalf("ADR-0005 missing metadata line %q", k)
			}
			if idx <= prevIdx {
				t.Fatalf("ADR-0005 metadata line %q out of TEMPLATE.md order", k)
			}
			prevIdx = idx
		}

		// All 9 numbered section headings in order.
		sections := []string{
			"## 1. Context & Decision",
			"## 2. Alternatives Considered (Including No Change)",
			"## 3. Reuse & Canonical Ownership Analysis",
			"## 4. Downstream Use Cases",
			"## 5. Compatibility & Migration Impact",
			"## 6. Security & Trust Boundaries",
			"## 7. Explicit Invariants",
			"## 8. Rejected Alternatives",
			"## 9. Reconsideration Triggers",
		}
		prevIdx = -1
		for _, sec := range sections {
			idx := strings.Index(text, sec)
			if idx < 0 {
				t.Fatalf("ADR-0005 missing section %q", sec)
			}
			if idx <= prevIdx {
				t.Fatalf("ADR-0005 section %q out of order", sec)
			}
			prevIdx = idx
		}

		requiredTokens := []string{
			"Option A: No Change",
			"Option B:",
			"Option C:",
			"Option D:",
			"ADR-0001",
			"ADR-0004",
			"INV-0005-01",
			"INV-0005-02",
			"INV-0005-03",
			"INV-0005-04",
			"INV-0005-05",
			"INV-0005-06",
			"ETag",
			"closing_issue_relation",
			"factory_materialization_receipt",
			"capability_eligibility_unknown",
			"closure_digest",
		}
		for _, tok := range requiredTokens {
			if !strings.Contains(text, tok) {
				t.Fatalf("ADR-0005 missing required content token %q", tok)
			}
		}

		// Resolve via ResolveADRDocuments + ComputeADRDigest with zero missing_adr_ids.
		docs, missing, conflicts := ResolveADRDocuments(Issue{Number: 1158}, []string{"ADR-0005"}, ArchApprovalOptions{ADRRootDir: repoRoot})
		if len(missing) != 0 || len(conflicts) != 0 {
			t.Fatalf("ResolveADRDocuments(ADR-0005) missing=%v conflicts=%v", missing, conflicts)
		}
		digest, missDigest := ComputeADRDigest([]string{"ADR-0005"}, docs)
		if len(missDigest) != 0 || len(digest) != 64 {
			t.Fatalf("ComputeADRDigest(ADR-0005) digest=%q missing=%v", digest, missDigest)
		}

		readmeRaw, err := os.ReadFile(filepath.Join(repoRoot, "docs", "adr", "README.md"))
		if err != nil {
			t.Fatalf("read docs/adr/README.md: %v", err)
		}
		if !strings.Contains(string(readmeRaw), "`ADR-0005`") ||
			!strings.Contains(string(readmeRaw), "0005-reconcile-authoritative-capability-graph.md") {
			t.Fatalf("docs/adr/README.md missing ADR-0005 registry entry")
		}

		manifestRaw, err := os.ReadFile(filepath.Join(repoRoot, "release-files.txt"))
		if err != nil {
			t.Fatalf("read release-files.txt: %v", err)
		}
		manifest := string(manifestRaw)
		for _, requiredPath := range []string{
			"docs/adr/0005-reconcile-authoritative-capability-graph.md\n",
			"internal/factorycontrol/testdata/capability-graph/v1/c8-beyond-windows.input.json\n",
		} {
			if !strings.Contains(manifest, requiredPath) {
				t.Fatalf("release-files.txt missing %q", strings.TrimSpace(requiredPath))
			}
		}
	})
}

func TestCapabilityGraphV1C8LegacyNegativeControl(t *testing.T) {
	fixturePath := filepath.Join("testdata", "capability-graph", "v1", "c8-beyond-windows.input.json")
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read C8 fixture: %v", err)
	}
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("C8 fixture must not contain a UTF-8 BOM")
	}
	if bytes.Contains(raw, []byte("\r\n")) {
		t.Fatalf("C8 fixture must use LF line endings")
	}

	var fix CapabilityGraphCorpusFixtureInput
	if err := json.Unmarshal(raw, &fix); err != nil {
		t.Fatalf("unmarshal C8 fixture: %v", err)
	}
	if fix.Schema != CapabilityGraphCorpusSchemaV1 {
		t.Fatalf("fixture schema = %q, want %q", fix.Schema, CapabilityGraphCorpusSchemaV1)
	}
	if fix.Input.Schema != CapabilityGraphSchemaV1 {
		t.Fatalf("input schema = %q, want %q", fix.Input.Schema, CapabilityGraphSchemaV1)
	}
	if err := ValidateCapabilityGraphPolicyForProject(fix.Input.Policy, fix.Input.Repositories); err != nil {
		t.Fatalf("C8 fixture policy invalid: %v", err)
	}
	if fix.Input.LegacyActivityFeed == nil || len(fix.Input.LegacyActivityFeed.MixedEntries) < 101 {
		t.Fatalf("C8 fixture must include >= 101 newer mixed issue/PR entries")
	}
	if len(fix.Input.LegacyActivityFeed.PREntries) < 51 {
		t.Fatalf("C8 fixture must include >= 51 newer PR entries")
	}

	// Verify C8 parent is open, >120d old, has no manual stage:verify label, and
	// carries its decomposition declaration on comment page 2.
	var parent *CapabilityGraphIssueObservation
	var prereq *CapabilityGraphIssueObservation
	for i := range fix.Input.Issues {
		iss := &fix.Input.Issues[i]
		if iss.Number == 779 {
			parent = iss
		}
		if iss.Number == 778 {
			prereq = iss
		}
	}
	if parent == nil || prereq == nil {
		t.Fatalf("C8 fixture must include parent #779 and prerequisite #778")
	}
	if parent.State != "open" {
		t.Fatalf("parent #779 state = %q, want open", parent.State)
	}
	if hasLabel(parent.Labels, LabelStageVerify) {
		t.Fatalf("parent #779 must not carry manual stage:verify label")
	}
	if age := fix.Input.EvaluatedAt.Sub(parent.UpdatedAt); age <= 120*24*time.Hour {
		t.Fatalf("parent #779 age = %v, want > 120 days", age)
	}
	if prereq.State != "closed" || len(prereq.CompletenessReports) == 0 || prereq.CompletenessReports[0].Verdict != "complete" {
		t.Fatalf("prerequisite #778 must be closed with a complete report")
	}
	hasPage2Decomp := false
	for _, cp := range parent.CommentPages {
		if cp.Page == 2 {
			for _, c := range cp.Comments {
				if strings.Contains(c.Body, "planfi-decomposition:") {
					hasPage2Decomp = true
				}
			}
		}
	}
	if !hasPage2Decomp {
		t.Fatalf("parent #779 must carry a decomposition declaration on comment page 2")
	}

	// Run legacy-reader negative control twice and verify deterministic omission.
	got := SimulateLegacyActivityWindow(fix.Input, fix.TargetParent)
	gotRepeat := SimulateLegacyActivityWindow(fix.Input, fix.TargetParent)
	if !reflect.DeepEqual(got, gotRepeat) {
		t.Fatalf("SimulateLegacyActivityWindow is non-deterministic")
	}

	if !got.ParentObserved {
		t.Fatalf("expected parent to exist in fixture input")
	}
	if got.ParentVisibleInTop100Mixed || got.ParentVisibleInStage290d || got.ParentVisibleInManagement120d {
		t.Fatalf("legacy reader must omit aged C8 parent beyond 100-entry/90d/120d windows, got %+v", got)
	}
	if got.CommentPage2DeclarationsMissed < 1 {
		t.Fatalf("legacy page-1 comment reader must miss comment page 2 declaration, got %+v", got)
	}
	if got.DeclaredChildrenTotal != 10 || got.VisibleChildrenCount != 0 || len(got.MissingChildren) != 10 {
		t.Fatalf("expected 10 declared children omitted by legacy reader, got total=%d visible=%d missing=%d",
			got.DeclaredChildrenTotal, got.VisibleChildrenCount, len(got.MissingChildren))
	}
	if got.DeclaredMergedPRsTotal != 10 || got.VisibleMergedPRsCount != 0 || len(got.MissingMergedPRs) != 10 {
		t.Fatalf("expected 10 merged PRs omitted by legacy 50-PR reader, got total=%d visible=%d missing=%d",
			got.DeclaredMergedPRsTotal, got.VisibleMergedPRsCount, len(got.MissingMergedPRs))
	}
	if got.PrerequisitesTotal != 1 || got.VisiblePrerequisitesCount != 0 || len(got.MissingPrerequisites) != 1 {
		t.Fatalf("expected closed prerequisite C7 omitted by legacy reader, got total=%d visible=%d missing=%d",
			got.PrerequisitesTotal, got.VisiblePrerequisitesCount, len(got.MissingPrerequisites))
	}
	if !got.LegacyMissedTargetOrEvidence || got.LegacyWouldScheduleVerify {
		t.Fatalf("legacy reader negative control must fail to schedule verify: %+v", got)
	}

	// Positive control: when C8, C7, children, PRs, and declarations are inside the
	// legacy 100-entry / 50-PR / 90d / comment-page-1 bounds, the simulator sees them.
	recentInput := fix.Input
	recentInput.LegacyActivityFeed = nil
	recentTime := fix.Input.EvaluatedAt.Add(-24 * time.Hour)
	recentIssues := make([]CapabilityGraphIssueObservation, len(fix.Input.Issues))
	copy(recentIssues, fix.Input.Issues)
	for i := range recentIssues {
		recentIssues[i].UpdatedAt = recentTime
		if recentIssues[i].Number == 779 {
			var page1Comments []Comment
			for _, cp := range recentIssues[i].CommentPages {
				page1Comments = append(page1Comments, cp.Comments...)
			}
			recentIssues[i].CommentPages = []CapabilityGraphCommentPage{
				{Page: 1, HasNextPage: false, Comments: page1Comments},
			}
		}
	}
	recentPRs := make([]CapabilityGraphPRObservation, len(fix.Input.PullRequests))
	copy(recentPRs, fix.Input.PullRequests)
	for i := range recentPRs {
		ts := recentTime
		recentPRs[i].MergedAt = &ts
		recentPRs[i].ClosedAt = &ts
	}
	recentInput.Issues = recentIssues
	recentInput.PullRequests = recentPRs

	withinWindow := SimulateLegacyActivityWindow(recentInput, fix.TargetParent)
	if withinWindow.LegacyMissedTargetOrEvidence || !withinWindow.LegacyWouldScheduleVerify {
		t.Fatalf("positive control within legacy bounds should observe C8 and all evidence, got %+v", withinWindow)
	}
}
