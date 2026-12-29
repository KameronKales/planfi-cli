package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func graphNodeIDSet(res planning.HouseholdGraphResult) map[string]planning.GraphNode {
	out := make(map[string]planning.GraphNode, len(res.Nodes))
	for _, n := range res.Nodes {
		out[n.ID] = n
	}
	return out
}

func assertStrictGraphClosure(t *testing.T, res planning.HouseholdGraphResult) {
	t.Helper()
	if err := res.Validate(); err != nil {
		t.Fatalf("HouseholdGraphResult.Validate() failed: %v", err)
	}
	nodeIDs := graphNodeIDSet(res)
	for i, e := range res.Edges {
		if _, ok := nodeIDs[e.FromNodeID]; !ok {
			t.Fatalf("edge[%d] %s fromNodeId %q not in visibleNodeIDs", i, e.Kind, e.FromNodeID)
		}
		if _, ok := nodeIDs[e.ToNodeID]; !ok {
			t.Fatalf("edge[%d] %s toNodeId %q not in visibleNodeIDs", i, e.Kind, e.ToNodeID)
		}
	}
	for i, f := range res.HealthFlags {
		if f.NodeID != "" {
			if _, ok := nodeIDs[f.NodeID]; !ok {
				t.Fatalf("healthFlag[%d] %s nodeId %q not in visibleNodeIDs", i, f.Code, f.NodeID)
			}
		}
	}
}

func TestHouseholdGraphVisibilityPolicyRequestExclusivityAndEffectiveRange(t *testing.T) {
	ctx := context.Background()
	h := graphNewHousehold(t)

	// Simultaneous viewScope + visibilityPolicy must fail closed at /visibilityPolicy
	// both on JSON unmarshal and direct Go invocation.
	t.Run("mutual_exclusivity_json", func(t *testing.T) {
		var req planning.HouseholdGraphRequest
		raw := `{"asOf":"2026-06-15","viewScope":"cpa","visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa"}}`
		err := json.Unmarshal([]byte(raw), &req)
		assertGraphInvalidPointer(t, err, "/visibilityPolicy")
	})

	t.Run("mutual_exclusivity_go_api", func(t *testing.T) {
		_, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
			AsOf:      "2026-06-15",
			ViewScope: planning.ViewScopeCPA,
			VisibilityPolicy: &planning.VisibilityPolicy{
				SchemaVersion: planning.VisibilityPolicySchemaVersion,
				BaseScope:     planning.ViewScopeCPA,
			},
		})
		assertGraphInvalidPointer(t, err, "/visibilityPolicy")
	})

	t.Run("null_and_invalid_visibility_policy_json", func(t *testing.T) {
		cases := []struct {
			name    string
			payload string
			wantPtr string
		}{
			{
				name:    "null visibilityPolicy",
				payload: `{"asOf":"2026-06-15","visibilityPolicy":null}`,
				wantPtr: "/visibilityPolicy",
			},
			{
				name:    "wrong schemaVersion",
				payload: `{"asOf":"2026-06-15","visibilityPolicy":{"schemaVersion":2}}`,
				wantPtr: "/visibilityPolicy/schemaVersion",
			},
			{
				name:    "unknown field",
				payload: `{"asOf":"2026-06-15","visibilityPolicy":{"schemaVersion":1,"bogus":true}}`,
				wantPtr: "/visibilityPolicy/bogus",
			},
			{
				name:    "empty taxYears",
				payload: `{"asOf":"2026-06-15","visibilityPolicy":{"schemaVersion":1,"taxYears":[]}}`,
				wantPtr: "/visibilityPolicy/taxYears",
			},
			{
				name:    "inverted effectiveRange",
				payload: `{"asOf":"2026-06-15","visibilityPolicy":{"schemaVersion":1,"effectiveRange":{"from":"2026-12-31","until":"2026-01-01"}}}`,
				wantPtr: "/visibilityPolicy/effectiveRange",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var req planning.HouseholdGraphRequest
				err := json.Unmarshal([]byte(tc.payload), &req)
				assertGraphInvalidPointer(t, err, tc.wantPtr)
			})
		}
	})

	t.Run("effective_range_bounds_on_asOf", func(t *testing.T) {
		policy := &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeFull,
			EffectiveRange: &planning.VisibilityEffectiveRange{
				From:  "2026-01-01",
				Until: "2026-12-31",
			},
		}
		// Before range fails closed at /asOf.
		_, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
			AsOf:             "2025-12-31",
			VisibilityPolicy: policy,
		})
		assertGraphInvalidPointer(t, err, "/asOf")

		// After range fails closed at /asOf.
		_, err = h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
			AsOf:             "2027-01-01",
			VisibilityPolicy: policy,
		})
		assertGraphInvalidPointer(t, err, "/asOf")

		// Inclusive endpoints succeed.
		for _, boundary := range []string{"2026-01-01", "2026-12-31"} {
			res, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
				AsOf:             boundary,
				VisibilityPolicy: policy,
			})
			if err != nil {
				t.Fatalf("HouseholdGraph(asOf=%s): %v", boundary, err)
			}
			if res.ScopeMeta.ViewScope != planning.ViewScopeCustom {
				t.Fatalf("asOf=%s ScopeMeta.ViewScope = %q, want custom", boundary, res.ScopeMeta.ViewScope)
			}
			if len(res.ScopeMeta.PolicyDigest) != 64 {
				t.Fatalf("asOf=%s PolicyDigest len = %d, want 64", boundary, len(res.ScopeMeta.PolicyDigest))
			}
			if err := res.Validate(); err != nil {
				t.Fatalf("asOf=%s Validate(): %v", boundary, err)
			}
		}
	})

	t.Run("result_validate_custom_and_preset", func(t *testing.T) {
		validCustom := planning.HouseholdGraphResult{
			SchemaVersion: planning.HouseholdGraphSchemaVersion,
			AsOf:          "2026-06-15",
			GraphDigest:   graphTestSHA1,
			ScopeMeta: planning.ScopeProjectionMeta{
				ViewScope:                   planning.ViewScopeCustom,
				PolicyDigest:                graphTestSHA2,
				PolicyOmittedDomains:        []string{"asset-ref-subset"},
				AuthorizationBoundaryNotice: planning.ViewScopeAuthorizationBoundaryNotice,
			},
			Completeness: planning.GraphCompleteness{Complete: true, MissingInputs: []string{}},
			Nodes: []planning.GraphNode{
				{ID: "entity:alice", Kind: planning.GraphNodeEntity, Label: "Alice"},
			},
			Edges:       []planning.GraphEdge{},
			HealthFlags: []planning.GraphHealthFlag{},
			Summary: planning.GraphSummary{
				NodeCount:        1,
				NodeCountsByKind: map[planning.GraphNodeKind]int{planning.GraphNodeEntity: 1},
				EdgeCountsByKind: map[planning.GraphEdgeKind]int{},
			},
		}
		if err := validCustom.Validate(); err != nil {
			t.Fatalf("valid custom result rejected: %v", err)
		}

		// Custom without 64-hex PolicyDigest must fail.
		badCustom := validCustom
		badCustom.ScopeMeta.PolicyDigest = "not-a-sha256"
		assertGraphInvalidPointer(t, badCustom.Validate(), "/scopeMeta/policyDigest")

		// Preset with PolicyDigest must fail.
		badPresetDigest := validCustom
		badPresetDigest.ScopeMeta.ViewScope = planning.ViewScopeFull
		badPresetDigest.ScopeMeta.PolicyOmittedDomains = []string{}
		assertGraphInvalidPointer(t, badPresetDigest.Validate(), "/scopeMeta/policyDigest")

		// Preset still enforces strict node kind permissions (account forbidden under insurance_broker).
		badPresetKind := validCustom
		badPresetKind.ScopeMeta.ViewScope = planning.ViewScopeInsuranceBroker
		badPresetKind.ScopeMeta.PolicyDigest = ""
		badPresetKind.ScopeMeta.PolicyOmittedDomains = planning.ScopePolicyOmittedDomains(planning.ViewScopeInsuranceBroker)
		badPresetKind.Nodes = []planning.GraphNode{
			{ID: "account:acct-1", Kind: planning.GraphNodeAccount, Label: "Hidden"},
		}
		assertGraphInvalidPointer(t, badPresetKind.Validate(), "/nodes/0/kind")
	})
}

func TestHouseholdGraphVisibilityPolicyPresetParityAllSixScopes(t *testing.T) {
	ctx := context.Background()
	h := seedFullWorkedCase3Household(t, false)
	mv := map[string]planning.USD{"home": planning.USDFromCents(55_000_000)}

	for _, scope := range planning.AllViewScopes() {
		t.Run(string(scope), func(t *testing.T) {
			byScope, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
				AsOf:                   "2026-06-15",
				ViewScope:              scope,
				RealEstateMarketValues: mv,
			})
			if err != nil {
				t.Fatalf("HouseholdGraph(viewScope=%s): %v", scope, err)
			}
			byPolicy, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
				AsOf: "2026-06-15",
				VisibilityPolicy: &planning.VisibilityPolicy{
					SchemaVersion: planning.VisibilityPolicySchemaVersion,
					BaseScope:     scope,
				},
				RealEstateMarketValues: mv,
			})
			if err != nil {
				t.Fatalf("HouseholdGraph(baseScope=%s): %v", scope, err)
			}

			if byScope.ScopeMeta.ViewScope != scope || byScope.ScopeMeta.PolicyDigest != "" {
				t.Fatalf("preset %s ScopeMeta = %+v, want viewScope=%s empty policyDigest", scope, byScope.ScopeMeta, scope)
			}
			rawScope, err := json.Marshal(byScope)
			if err != nil {
				t.Fatalf("Marshal(byScope): %v", err)
			}
			rawPolicy, err := json.Marshal(byPolicy)
			if err != nil {
				t.Fatalf("Marshal(byPolicy): %v", err)
			}
			if string(rawScope) != string(rawPolicy) {
				t.Fatalf("preset %s JSON mismatch between ViewScope and VisibilityPolicy{BaseScope}", scope)
			}

			svgScope, err := planning.RenderHouseholdGraphSVG(byScope)
			if err != nil {
				t.Fatalf("RenderHouseholdGraphSVG(byScope): %v", err)
			}
			svgPolicy, err := planning.RenderHouseholdGraphSVG(byPolicy)
			if err != nil {
				t.Fatalf("RenderHouseholdGraphSVG(byPolicy): %v", err)
			}
			if svgScope != svgPolicy {
				t.Fatalf("preset %s SVG mismatch between ViewScope and VisibilityPolicy{BaseScope}", scope)
			}
			if strings.Contains(svgScope, "svg-scope-badge") {
				t.Fatalf("preset %s SVG must not render custom scope badge", scope)
			}
		})
	}
}

func TestHouseholdGraphVisibilityPolicyAssetRefsAndStrictClosure(t *testing.T) {
	ctx := context.Background()
	h := seedFullWorkedCase3Household(t, false)

	// Add extra records to exercise dependent node filtering and unlinked/explicit docs:
	// 1) Estate instrument whose only subject is entity:bob (hidden in allowlist test).
	if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		Payload: planning.EstateInstrument{
			ID:          "bob-will",
			Kind:        planning.EstateInstrumentWill,
			SubjectRefs: []planning.AssetRef{"entity:bob"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleExecutor, EntityRef: "entity:alice", Priority: 1},
			},
		},
		EffectiveAt: "2025-01-15",
	}); err != nil {
		t.Fatalf("SaveEstateInstrument(bob-will): %v", err)
	}
	// 2) Unlinked document (must fail closed in allowAssetRefs unless explicitly allowed).
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "doc-unlinked",
			Kind:          planning.DocumentKindStatement,
			Title:         "Unlinked General Statement",
			URI:           "file:///Users/alice/vault/unlinked.pdf",
			SHA256:        graphTestSHA1,
			EffectiveDate: "2026-01-15",
		},
		EffectiveAt: "2026-01-15",
	}); err != nil {
		t.Fatalf("SaveDocumentRef(doc-unlinked): %v", err)
	}
	// 3) Explicitly allowed unlinked document + a second doc linked only to it.
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "doc-explicit",
			Kind:          planning.DocumentKindTrust,
			Title:         "Standalone Trust Memo",
			URI:           "file:///Users/alice/vault/trust-memo.pdf",
			SHA256:        graphTestSHA2,
			EffectiveDate: "2026-01-15",
		},
		EffectiveAt: "2026-01-15",
	}); err != nil {
		t.Fatalf("SaveDocumentRef(doc-explicit): %v", err)
	}
	// 4) Unlinked obligation (not attached to property:home).
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "util-cabin-net",
		Name:      "Cabin Internet",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2024-01-01",
		Category:  "utilities",
		Amount:    planning.USDFromCents(6_000),
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID: "cabin",
			Provider:         "Lake ISP",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry(util-cabin-net): %v", err)
	}

	t.Run("allowAssetRefs_primary_dependent_docs_and_closure", func(t *testing.T) {
		res, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
			AsOf: "2026-06-15",
			VisibilityPolicy: &planning.VisibilityPolicy{
				SchemaVersion: planning.VisibilityPolicySchemaVersion,
				BaseScope:     planning.ViewScopeFull,
				AllowAssetRefs: []planning.AssetRef{
					"entity:alice",
					"entity:family-trust",
					"property:home",
					"account:acct-taxable",
					"doc:doc-explicit",
				},
			},
			RealEstateMarketValues: map[string]planning.USD{
				"home": planning.USDFromCents(55_000_000),
			},
		})
		if err != nil {
			t.Fatalf("HouseholdGraph(allowAssetRefs): %v", err)
		}
		assertStrictGraphClosure(t, res)

		if res.ScopeMeta.ViewScope != planning.ViewScopeCustom {
			t.Fatalf("ViewScope = %q, want custom", res.ScopeMeta.ViewScope)
		}
		if len(res.ScopeMeta.PolicyDigest) != 64 {
			t.Fatalf("PolicyDigest = %q, want 64-hex", res.ScopeMeta.PolicyDigest)
		}
		if !slices.Contains(res.ScopeMeta.PolicyOmittedDomains, "asset-ref-subset") {
			t.Fatalf("PolicyOmittedDomains = %v, want asset-ref-subset", res.ScopeMeta.PolicyOmittedDomains)
		}

		nodes := graphNodeIDSet(res)

		// Expected visible primary + dependent + linked/explicit docs.
		wantPresent := []string{
			"entity:alice",
			"entity:family-trust",
			"property:home",
			"account:acct-taxable",
			"instrument:rev-trust",   // subject entity:family-trust is visible
			"instrument:family-will", // subject entity:alice is visible
			"loan:mort-home",         // secured by visible property:home
			"obligation:util-elec",   // attached to visible property:home
			"doc:doc-deed",           // linked to visible property:home
			"doc:doc-will",           // linked to visible entity:alice
			"doc:doc-explicit",       // explicitly listed in allowAssetRefs
			"contact:adv-cpa",        // linked to visible entity:alice
			"contact:adv-attorney",   // linked to visible entity:family-trust
		}
		for _, id := range wantPresent {
			if _, ok := nodes[id]; !ok {
				t.Errorf("expected node %q to be visible", id)
			}
		}

		// Expected excluded primary + unattached dependent + unlinked docs.
		wantAbsent := []string{
			"entity:bob",
			"entity:child",
			"property:cabin",
			"account:acct-401k",
			"account:acct-checking", // autopay account NOT in allowAssetRefs must not be synthesized
			"policy:pol-home",
			"policy:pol-life-emp",
			"grant:grant-rsu",
			"other:car",
			"other:biz",
			"other:art",
			"instrument:bob-will",       // subject entity:bob hidden
			"loan:mort-cabin",           // secured by hidden property:cabin
			"obligation:util-cabin-net", // linked to hidden property:cabin
			"doc:doc-unlinked",          // unlinked doc fails closed
			"doc:doc-pol-dec",           // linked only to hidden policy:pol-home
			"contact:adv-ins",           // linked only to hidden policy:pol-home
		}
		for _, id := range wantAbsent {
			if _, ok := nodes[id]; ok {
				t.Errorf("expected node %q to be excluded", id)
			}
		}

		// Omitted unvalued assets (property:cabin, other:art) must NOT leak into MissingInputs.
		for _, mi := range res.Completeness.MissingInputs {
			if mi == "property:cabin" || mi == "other:art" {
				t.Fatalf("omitted asset %q leaked into MissingInputs: %v", mi, res.Completeness.MissingInputs)
			}
		}
		if !res.Completeness.Complete {
			t.Fatalf("Completeness.Complete = false (MissingInputs=%v), want true since all visible valued assets are valued", res.Completeness.MissingInputs)
		}

		// Hidden autopay account ID must not leak via loan or obligation metadata.
		if loanNode, ok := nodes["loan:mort-home"]; ok {
			if got, exists := loanNode.Metadata["autopayAccountId"]; exists {
				t.Fatalf("hidden autopayAccountId %q leaked in loan metadata", got)
			}
		}
		if obNode, ok := nodes["obligation:util-elec"]; ok {
			if got, exists := obNode.Metadata["paymentMethodRef"]; exists {
				t.Fatalf("hidden account paymentMethodRef %q leaked in obligation metadata", got)
			}
		}

		// Verify RedactDocumentRefWithPolicy & RedactAdvisorContactWithPolicy closure matches visibleNodeIDs.
		for _, e := range res.Edges {
			if e.Kind == planning.GraphEdgeDocumentProvenance || e.Kind == planning.GraphEdgeAdvisorLink {
				if _, ok := nodes[e.ToNodeID]; !ok {
					t.Fatalf("provenance/advisor edge targets invisible node %q", e.ToNodeID)
				}
			}
		}
	})

	t.Run("denyAssetRefs_and_deny_overrides_allow", func(t *testing.T) {
		res, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
			AsOf: "2026-06-15",
			VisibilityPolicy: &planning.VisibilityPolicy{
				SchemaVersion: planning.VisibilityPolicySchemaVersion,
				BaseScope:     planning.ViewScopeFull,
				AllowAssetRefs: []planning.AssetRef{
					"entity:alice",
					"account:acct-taxable",
					"doc:doc-will",
				},
				DenyAssetRefs: []planning.AssetRef{
					"doc:doc-will",
					"account:acct-401k",
				},
			},
		})
		if err != nil {
			t.Fatalf("HouseholdGraph(deny overrides allow): %v", err)
		}
		assertStrictGraphClosure(t, res)

		nodes := graphNodeIDSet(res)
		if _, ok := nodes["doc:doc-will"]; ok {
			t.Fatalf("denyAssetRefs must override allowAssetRefs for doc:doc-will")
		}
		if _, ok := nodes["account:acct-taxable"]; !ok {
			t.Fatalf("expected account:acct-taxable to remain visible")
		}
		// PolicyOmittedDomains must NEVER echo raw denyAssetRefs IDs.
		for _, tok := range res.ScopeMeta.PolicyOmittedDomains {
			if strings.Contains(tok, "doc-will") || strings.Contains(tok, "acct-401k") {
				t.Fatalf("PolicyOmittedDomains echoed raw denyAssetRefs ID in %q", tok)
			}
		}
	})

	t.Run("denylist_mode_prunes_denied_refs_and_display_name", func(t *testing.T) {
		res, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
			AsOf: "2026-06-15",
			VisibilityPolicy: &planning.VisibilityPolicy{
				SchemaVersion: planning.VisibilityPolicySchemaVersion,
				BaseScope:     planning.ViewScopeFull,
				DenyAssetRefs: []planning.AssetRef{
					"entity:bob",
					"property:cabin",
					"other:art",
				},
			},
			RealEstateMarketValues: map[string]planning.USD{
				"home": planning.USDFromCents(55_000_000),
			},
		})
		if err != nil {
			t.Fatalf("HouseholdGraph(denylist): %v", err)
		}
		assertStrictGraphClosure(t, res)
		nodes := graphNodeIDSet(res)
		for _, denied := range []string{"entity:bob", "property:cabin", "other:art"} {
			if _, ok := nodes[denied]; ok {
				t.Fatalf("denied node %q must not appear", denied)
			}
		}
		// Bob's display name must not leak into bob-will label when entity:bob is denied.
		if instNode, ok := nodes["instrument:bob-will"]; ok {
			if strings.Contains(instNode.Label, "Bob Example") {
				t.Fatalf("denied entity display name leaked into instrument label %q", instNode.Label)
			}
		}
		// Denied unvalued assets must not appear in MissingInputs.
		if !res.Completeness.Complete {
			t.Fatalf("Completeness = %+v, want Complete=true after denying unvalued cabin and art", res.Completeness)
		}
	})
}

func TestHouseholdGraphVisibilityPolicyTaxYearsAndEffectiveRangeDocs(t *testing.T) {
	ctx := context.Background()
	h := graphNewHousehold(t)

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Example"},
		EffectiveAt: "2024-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}

	docs := []planning.DocumentRef{
		{
			ID:            "doc-1040-2026",
			Kind:          planning.DocumentKind1040,
			TaxYear:       2026,
			Title:         "2026 Federal 1040",
			URI:           "file:///vault/1040-2026.pdf",
			SHA256:        graphTestSHA1,
			EffectiveDate: "2026-04-15",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-1040-2025",
			Kind:          planning.DocumentKind1040,
			TaxYear:       2025,
			Title:         "2025 Federal 1040",
			URI:           "file:///vault/1040-2025.pdf",
			SHA256:        graphTestSHA2,
			EffectiveDate: "2025-04-15",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-w2-notaxyear",
			Kind:          planning.DocumentKindW2,
			TaxYear:       0,
			Title:         "W2 Missing TaxYear",
			URI:           "file:///vault/w2-missing.pdf",
			SHA256:        graphTestSHA3,
			EffectiveDate: "2026-02-01",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-trust-evergreen-2026",
			Kind:          planning.DocumentKindTrust,
			TaxYear:       0,
			Title:         "2026 Trust Amendment",
			URI:           "file:///vault/trust-2026.pdf",
			SHA256:        graphTestSHA4,
			EffectiveDate: "2026-01-10",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-deed-evergreen-2024",
			Kind:          planning.DocumentKindDeed,
			TaxYear:       0,
			Title:         "2024 House Deed",
			URI:           "file:///vault/deed-2024.pdf",
			SHA256:        graphTestSHA5,
			EffectiveDate: "2024-06-01",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	}
	for _, doc := range docs {
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			Payload:     doc,
			EffectiveAt: doc.EffectiveDate,
		}); err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", doc.ID, err)
		}
	}

	// 1. taxYears: [2026] without effectiveRange retains 2026 1040 + both evergreen legal docs;
	// excludes 2025 1040 and W2 missing taxYear (fail closed).
	resTaxOnly, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf: "2026-06-15",
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeCPA,
			TaxYears:      []int{2026},
		},
	})
	if err != nil {
		t.Fatalf("HouseholdGraph(taxYears=[2026]): %v", err)
	}
	assertStrictGraphClosure(t, resTaxOnly)
	nodesTax := graphNodeIDSet(resTaxOnly)
	for _, want := range []string{"doc:doc-1040-2026", "doc:doc-trust-evergreen-2026", "doc:doc-deed-evergreen-2024"} {
		if _, ok := nodesTax[want]; !ok {
			t.Errorf("taxYears=[2026]: expected %q to be visible", want)
		}
	}
	for _, hidden := range []string{"doc:doc-1040-2025", "doc:doc-w2-notaxyear"} {
		if _, ok := nodesTax[hidden]; ok {
			t.Errorf("taxYears=[2026]: expected %q to be hidden", hidden)
		}
	}
	if !slices.Contains(resTaxOnly.ScopeMeta.PolicyOmittedDomains, "tax-year-window") {
		t.Fatalf("PolicyOmittedDomains = %v, want tax-year-window", resTaxOnly.ScopeMeta.PolicyOmittedDomains)
	}

	// 2. taxYears: [2026] + effectiveRange [2026-01-01, 2026-12-31] retains 2026 1040 and 2026 evergreen trust,
	// while filtering out the 2024 deed whose effectiveDate is outside effectiveRange.
	resTaxAndRange, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf: "2026-06-15",
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeCPA,
			TaxYears:      []int{2026},
			EffectiveRange: &planning.VisibilityEffectiveRange{
				From:  "2026-01-01",
				Until: "2026-12-31",
			},
		},
	})
	if err != nil {
		t.Fatalf("HouseholdGraph(taxYears+effectiveRange): %v", err)
	}
	assertStrictGraphClosure(t, resTaxAndRange)
	nodesRange := graphNodeIDSet(resTaxAndRange)
	for _, want := range []string{"doc:doc-1040-2026", "doc:doc-trust-evergreen-2026"} {
		if _, ok := nodesRange[want]; !ok {
			t.Errorf("taxYears+effectiveRange: expected %q to be visible", want)
		}
	}
	for _, hidden := range []string{"doc:doc-1040-2025", "doc:doc-w2-notaxyear", "doc:doc-deed-evergreen-2024"} {
		if _, ok := nodesRange[hidden]; ok {
			t.Errorf("taxYears+effectiveRange: expected %q to be hidden", hidden)
		}
	}
	if !slices.Contains(resTaxAndRange.ScopeMeta.PolicyOmittedDomains, "effective-date-window") {
		t.Fatalf("PolicyOmittedDomains = %v, want effective-date-window", resTaxAndRange.ScopeMeta.PolicyOmittedDomains)
	}
}

func TestHouseholdGraphVisibilityPolicyCustomDomainAndFieldGroups(t *testing.T) {
	ctx := context.Background()
	h := seedFullWorkedCase3Household(t, false)

	// Omitted baseScope starts deny-all (never full).
	resDenyAll, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf: "2026-06-15",
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
		},
	})
	if err != nil {
		t.Fatalf("HouseholdGraph(deny-all): %v", err)
	}
	assertStrictGraphClosure(t, resDenyAll)
	if len(resDenyAll.Nodes) != 0 || len(resDenyAll.Edges) != 0 || len(resDenyAll.HealthFlags) != 0 {
		t.Fatalf("deny-all policy emitted records: nodes=%d edges=%d flags=%d", len(resDenyAll.Nodes), len(resDenyAll.Edges), len(resDenyAll.HealthFlags))
	}

	// Custom field-group denials replace inline ViewScope checks cleanly.
	resFieldDenied, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf: "2026-06-15",
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeFull,
			DenyFieldGroups: []planning.VisibilityFieldGroup{
				planning.VisibilityFieldLoanFinancials,
				planning.VisibilityFieldGrantShareDetails,
				planning.VisibilityFieldAccountTaxBasis,
				planning.VisibilityFieldObligationNotes,
				planning.VisibilityFieldOwnershipNonTaxTitle,
			},
		},
		RealEstateMarketValues: map[string]planning.USD{"home": planning.USDFromCents(55_000_000)},
	})
	if err != nil {
		t.Fatalf("HouseholdGraph(field denials): %v", err)
	}
	assertStrictGraphClosure(t, resFieldDenied)
	nodes := graphNodeIDSet(resFieldDenied)

	if loan, ok := nodes["loan:mort-home"]; !ok {
		t.Fatalf("expected loan:mort-home")
	} else if loan.Valuation != nil || loan.Metadata["principalUsd"] != "" || loan.Metadata["monthlyPIUsd"] != "" {
		t.Fatalf("loan_financials denial failed: valuation=%v meta=%v", loan.Valuation, loan.Metadata)
	}
	if grant, ok := nodes["grant:grant-rsu"]; !ok {
		t.Fatalf("expected grant:grant-rsu")
	} else if grant.Metadata["totalShares"] != "" {
		t.Fatalf("grant_share_details denial failed: meta=%v", grant.Metadata)
	}
	if acct, ok := nodes["account:acct-taxable"]; !ok {
		t.Fatalf("expected account:acct-taxable")
	} else if acct.Metadata["holdingCount"] != "" {
		t.Fatalf("account_tax_basis denial failed: meta=%v", acct.Metadata)
	}
	if ob, ok := nodes["obligation:util-elec"]; !ok {
		t.Fatalf("expected obligation:util-elec")
	} else if ob.Metadata["notes"] != "" {
		t.Fatalf("obligation_notes denial failed: meta=%v", ob.Metadata)
	}
	// Ownership edges on non-trust/non-property account:acct-401k must be omitted when ownership_non_tax_title is denied.
	for _, e := range resFieldDenied.Edges {
		if e.Kind == planning.GraphEdgeOwnership && e.ToNodeID == "account:acct-401k" {
			t.Fatalf("ownership_non_tax_title denial failed: emitted ownership edge to account:acct-401k")
		}
	}
}

// TestHouseholdGraphVisibilityPolicyCaseF3UmbrellaGapAntiInference verifies
// PRD Case F-3: umbrella_coverage_gap emits the qualitative message with zero
// dollar figure whenever umbrella_gap_amount, account/loan node kinds, or
// asset-ref subsetting restricts net worth.
func TestHouseholdGraphVisibilityPolicyCaseF3UmbrellaGapAntiInference(t *testing.T) {
	ctx := context.Background()
	h := graphNewHousehold(t)

	// Independent derivation of household net worth = $962,500.75:
	//   brokerage: $600,000.75 + home market value: $500,000.00 - mortgage: $137,500.00 = $962,500.75.
	// With no umbrella policy, AssessHouseholdRisk computes a positive RecommendedGapUSD.
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Example"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "brokerage-1",
			Name:        "Main Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(60_000_075)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Primary Home",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-01-01",
			PrimaryResidenceStartDate: "2020-01-01",
			PrimaryResidenceEndDate:   "2030-01-01",
			PurchasePrice:             planning.USDFromCents(45_000_000),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:         "mort-home",
		Date:       "2020-01-01",
		Principal:  planning.USDFromCents(13_750_000),
		PropertyID: "home",
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		Payload: planning.InsurancePolicy{
			ID:              "pol-home",
			Kind:            planning.InsurancePolicyHome,
			Carrier:         "SafeHome",
			PolicyNumber:    "HOME-1",
			InsuredEntityID: "alice",
			OwnerEntityID:   "alice",
			LinkedAssetRef:  "property:home",
			CoverageAmount:  planning.USDFromCents(50_000_000),
			Deductible:      planning.USDFromCents(250_000),
			AnnualPremium:   planning.USDFromCents(180_000),
			RenewalDate:     "2027-01-01",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}

	mv := map[string]planning.USD{"home": planning.USDFromCents(50_000_000)}
	findUmbrellaFlag := func(res planning.HouseholdGraphResult) (planning.GraphHealthFlag, bool) {
		for _, f := range res.HealthFlags {
			if f.Code == "umbrella_coverage_gap" {
				return f, true
			}
		}
		return planning.GraphHealthFlag{}, false
	}

	// Positive control: full scope includes exact dollar figure.
	fullRes, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:                   "2026-06-15",
		ViewScope:              planning.ViewScopeFull,
		RealEstateMarketValues: mv,
	})
	if err != nil {
		t.Fatalf("HouseholdGraph(full): %v", err)
	}
	fullFlag, ok := findUmbrellaFlag(fullRes)
	if !ok {
		t.Fatalf("full scope missing umbrella_coverage_gap flag; flags=%+v", fullRes.HealthFlags)
	}
	if !strings.Contains(fullFlag.Message, "$") {
		t.Fatalf("full scope umbrella_coverage_gap message = %q, expected exact $ gap figure", fullFlag.Message)
	}

	const wantQualitative = "active umbrella liability coverage is below recommended household target"
	restrictedCases := []struct {
		name string
		req  planning.HouseholdGraphRequest
	}{
		{
			name: "insurance_broker_preset",
			req: planning.HouseholdGraphRequest{
				AsOf:                   "2026-06-15",
				ViewScope:              planning.ViewScopeInsuranceBroker,
				RealEstateMarketValues: mv,
			},
		},
		{
			name: "deny_umbrella_gap_amount_field_group",
			req: planning.HouseholdGraphRequest{
				AsOf:                   "2026-06-15",
				RealEstateMarketValues: mv,
				VisibilityPolicy: &planning.VisibilityPolicy{
					SchemaVersion:   planning.VisibilityPolicySchemaVersion,
					BaseScope:       planning.ViewScopeFull,
					DenyFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldUmbrellaGapAmount},
				},
			},
		},
		{
			name: "deny_account_node_kind",
			req: planning.HouseholdGraphRequest{
				AsOf:                   "2026-06-15",
				RealEstateMarketValues: mv,
				VisibilityPolicy: &planning.VisibilityPolicy{
					SchemaVersion:      planning.VisibilityPolicySchemaVersion,
					BaseScope:          planning.ViewScopeFull,
					DenyGraphNodeKinds: []planning.GraphNodeKind{planning.GraphNodeAccount},
				},
			},
		},
		{
			name: "deny_loan_node_kind",
			req: planning.HouseholdGraphRequest{
				AsOf:                   "2026-06-15",
				RealEstateMarketValues: mv,
				VisibilityPolicy: &planning.VisibilityPolicy{
					SchemaVersion:      planning.VisibilityPolicySchemaVersion,
					BaseScope:          planning.ViewScopeFull,
					DenyGraphNodeKinds: []planning.GraphNodeKind{planning.GraphNodeLoan},
				},
			},
		},
		{
			name: "allowAssetRefs_subset",
			req: planning.HouseholdGraphRequest{
				AsOf:                   "2026-06-15",
				RealEstateMarketValues: mv,
				VisibilityPolicy: &planning.VisibilityPolicy{
					SchemaVersion:  planning.VisibilityPolicySchemaVersion,
					BaseScope:      planning.ViewScopeFull,
					AllowAssetRefs: []planning.AssetRef{"entity:alice", "policy:pol-home"},
				},
			},
		},
		{
			name: "denyAssetRefs_subset",
			req: planning.HouseholdGraphRequest{
				AsOf:                   "2026-06-15",
				RealEstateMarketValues: mv,
				VisibilityPolicy: &planning.VisibilityPolicy{
					SchemaVersion: planning.VisibilityPolicySchemaVersion,
					BaseScope:     planning.ViewScopeFull,
					DenyAssetRefs: []planning.AssetRef{"account:brokerage-1"},
				},
			},
		},
	}

	for _, tc := range restrictedCases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := h.HouseholdGraph(ctx, tc.req)
			if err != nil {
				t.Fatalf("HouseholdGraph(%s): %v", tc.name, err)
			}
			assertStrictGraphClosure(t, res)
			flag, found := findUmbrellaFlag(res)
			if !found {
				t.Fatalf("%s: expected umbrella_coverage_gap flag", tc.name)
			}
			if flag.Message != wantQualitative {
				t.Fatalf("%s: umbrella_coverage_gap message = %q, want %q", tc.name, flag.Message, wantQualitative)
			}
			if strings.Contains(flag.Message, "$") {
				t.Fatalf("%s: umbrella_coverage_gap message leaked dollar figure: %q", tc.name, flag.Message)
			}
		})
	}
}

func TestHouseholdGraphVisibilityPolicyZeroExistenceOracleAndDigestBinding(t *testing.T) {
	ctx := context.Background()

	// DB A: minimal visible household only.
	dbA := graphNewHousehold(t)
	// DB B: identical visible records + canary records in omitted domains/refs.
	dbB := graphNewHousehold(t)

	for _, h := range []*planning.Household{dbA, dbB} {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Example"},
			EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity: %v", err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "acct-visible",
				Name:        "Visible Trust Brokerage",
				Owners:      []string{"Alice"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     planning.KnownBalance(planning.USDFromCents(25_000_037)),
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}
	}

	// Populate DB B with hidden canary records across omitted domains and asset refs.
	if _, err := dbB.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-secret-ira-canary",
			Name:        "CANARY_SECRET_IRA",
			Owners:      []string{"Alice"},
			Institution: "Fidelity",
			Kind:        "traditional-ira",
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(canary): %v", err)
	}
	if _, err := dbB.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:            "prop-secret-villa",
			Name:          "CANARY_SECRET_VILLA",
			Kind:          "rental",
			Owner:         "Alice",
			PurchaseDate:  "2021-01-01",
			InServiceDate: "2021-01-01",
			PurchasePrice: planning.USDFromCents(80_000_000),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty(canary): %v", err)
	}
	if _, err := dbB.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		Payload: planning.InsurancePolicy{
			ID:                "pol-secret-emp-life",
			Kind:              planning.InsurancePolicyTermLife,
			Carrier:           "CANARY_CARRIER",
			PolicyNumber:      "CANARY_POL_999",
			EmployerSponsored: true,
			InsuredEntityID:   "alice",
			OwnerEntityID:     "alice",
			CoverageAmount:    planning.USDFromCents(100_000_000),
			Deductible:        planning.USDFromCents(0),
			AnnualPremium:     planning.USDFromCents(10_000),
			RenewalDate:       "2027-01-01",
			TermEndDate:       "2027-06-01",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy(canary): %v", err)
	}
	if _, err := dbB.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "doc-secret-med-poa",
			Kind:          planning.DocumentKindPOA,
			POAType:       planning.POATypeMedical,
			Title:         "CANARY_SECRET_MED_POA",
			URI:           "file:///secret/canary.pdf",
			SHA256:        graphTestSHA1,
			EffectiveDate: "2025-01-15",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		EffectiveAt: "2025-01-15",
	}); err != nil {
		t.Fatalf("SaveDocumentRef(canary): %v", err)
	}
	if _, err := dbB.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:          "other-secret-art",
			Kind:        planning.OtherAssetCollectible,
			Name:        "CANARY_UNVALUED_ART",
			CustodyNote: "CANARY_VAULT_CODE",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset(canary): %v", err)
	}

	policy := &planning.VisibilityPolicy{
		SchemaVersion: planning.VisibilityPolicySchemaVersion,
		BaseScope:     planning.ViewScopeFull,
		AllowAssetRefs: []planning.AssetRef{
			"entity:alice",
			"account:acct-visible",
		},
		DenyAssetRefs: []planning.AssetRef{
			"account:acct-secret-ira-canary",
			"doc:doc-secret-med-poa",
		},
		DenyDomains: []string{
			"insurance-policy",
			"estate-instrument",
			"other-asset",
		},
	}

	resA, err := dbA.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:             "2026-06-15",
		VisibilityPolicy: policy,
	})
	if err != nil {
		t.Fatalf("dbA.HouseholdGraph: %v", err)
	}
	resB, err := dbB.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:             "2026-06-15",
		VisibilityPolicy: policy,
	})
	if err != nil {
		t.Fatalf("dbB.HouseholdGraph: %v", err)
	}
	assertStrictGraphClosure(t, resA)
	assertStrictGraphClosure(t, resB)

	// INV-1030-04: A/B empty-vs-canary DB comparison produces byte-identical outputs and PolicyOmittedDomains.
	if !reflect.DeepEqual(resA.ScopeMeta, resB.ScopeMeta) {
		t.Fatalf("ScopeMeta diverged between DB A and canary DB B:\nA=%+v\nB=%+v", resA.ScopeMeta, resB.ScopeMeta)
	}
	rawA, _ := json.Marshal(resA)
	rawB, _ := json.Marshal(resB)
	if string(rawA) != string(rawB) {
		t.Fatalf("A/B canary HouseholdGraph JSON diverged:\nA=%s\nB=%s", rawA, rawB)
	}
	for _, forbidden := range []string{"CANARY", "acct-secret-ira-canary", "doc-secret-med-poa", "prop-secret-villa", "other-secret-art"} {
		if strings.Contains(string(rawB), forbidden) {
			t.Fatalf("canary token %q leaked in output: %s", forbidden, rawB)
		}
	}

	// PolicyDigest-bound GraphDigest: different policy producing identical visible nodes/edges MUST change GraphDigest.
	policy2 := &planning.VisibilityPolicy{
		SchemaVersion: planning.VisibilityPolicySchemaVersion,
		BaseScope:     planning.ViewScopeFull,
		AllowAssetRefs: []planning.AssetRef{
			"entity:alice",
			"account:acct-visible",
		},
		DenyDomains: []string{
			"insurance-policy",
			"estate-instrument",
			"other-asset",
			"quote",
		},
	}
	resA2, err := dbA.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:             "2026-06-15",
		VisibilityPolicy: policy2,
	})
	if err != nil {
		t.Fatalf("dbA.HouseholdGraph(policy2): %v", err)
	}
	if resA2.ScopeMeta.PolicyDigest == resA.ScopeMeta.PolicyDigest {
		t.Fatalf("expected distinct PolicyDigest for distinct policies")
	}
	if resA2.GraphDigest == resA.GraphDigest {
		t.Fatalf("GraphDigest must change deterministically when PolicyDigest changes")
	}

	// Semantically equivalent policy (permuted slices) yields identical PolicyDigest and GraphDigest.
	policyPermuted := &planning.VisibilityPolicy{
		SchemaVersion: planning.VisibilityPolicySchemaVersion,
		BaseScope:     planning.ViewScopeFull,
		AllowAssetRefs: []planning.AssetRef{
			"account:acct-visible",
			"entity:alice",
		},
		DenyAssetRefs: []planning.AssetRef{
			"doc:doc-secret-med-poa",
			"account:acct-secret-ira-canary",
		},
		DenyDomains: []string{
			"other-asset",
			"estate-instrument",
			"insurance-policy",
		},
	}
	resPermuted, err := dbA.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:             "2026-06-15",
		VisibilityPolicy: policyPermuted,
	})
	if err != nil {
		t.Fatalf("dbA.HouseholdGraph(permuted): %v", err)
	}
	if resPermuted.ScopeMeta.PolicyDigest != resA.ScopeMeta.PolicyDigest || resPermuted.GraphDigest != resA.GraphDigest {
		t.Fatalf("permuted equivalent policy diverged: digest=(%s vs %s) graph=(%s vs %s)",
			resPermuted.ScopeMeta.PolicyDigest, resA.ScopeMeta.PolicyDigest, resPermuted.GraphDigest, resA.GraphDigest)
	}

	// Error sanitization under restricted custom policy truncates dynamic map key so property ID cannot leak.
	_, err = dbB.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf: "2026-06-15",
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeSpouse,
			DenyDomains:   []string{"quote"},
		},
		RealEstateMarketValues: map[string]planning.USD{
			"secret-probe-prop": planning.USDFromCents(100_000),
		},
	})
	assertGraphInvalidPointer(t, err, "/realEstateMarketValues")
	if strings.Contains(err.Error(), "secret-probe-prop") {
		t.Fatalf("SanitizeErrorForPolicy leaked probe property ID in error: %v", err)
	}
}

func TestRenderHouseholdGraphSVGCustomPolicy(t *testing.T) {
	ctx := context.Background()
	h := seedFullWorkedCase3Household(t, false)

	res, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf: "2026-06-15",
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeFull,
			AllowAssetRefs: []planning.AssetRef{
				"entity:alice",
				"entity:family-trust",
				"property:home",
				"account:acct-taxable",
			},
		},
		RealEstateMarketValues: map[string]planning.USD{"home": planning.USDFromCents(55_000_000)},
	})
	if err != nil {
		t.Fatalf("HouseholdGraph(custom): %v", err)
	}

	svg, err := planning.RenderHouseholdGraphSVG(res)
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG(custom): %v", err)
	}
	assertValidSafeSVG(t, svg)

	shortDigest := res.ScopeMeta.PolicyDigest[:12]
	for _, want := range []string{
		`class="svg-scope-badge"`,
		`data-view-scope="custom"`,
		`data-policy-digest="` + shortDigest + `"`,
		"custom (" + shortDigest + ")",
	} {
		if !strings.Contains(svg, want) {
			t.Fatalf("custom SVG missing %q", want)
		}
	}
	// Determinism check.
	svg2, err := planning.RenderHouseholdGraphSVG(res)
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG(custom repeat): %v", err)
	}
	if svg != svg2 {
		t.Fatalf("custom SVG is not byte-identical across repeated calls")
	}

	// Empty custom policy SVG rendering.
	emptyRes, err := graphNewHousehold(t).HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf: "2026-06-15",
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			DenyDomains:   []string{"quote"},
		},
	})
	if err != nil {
		t.Fatalf("HouseholdGraph(empty custom): %v", err)
	}
	emptySVG, err := planning.RenderHouseholdGraphSVG(emptyRes)
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG(empty custom): %v", err)
	}
	assertValidSafeSVG(t, emptySVG)
	emptyShort := emptyRes.ScopeMeta.PolicyDigest[:12]
	if !strings.Contains(emptySVG, `data-view-scope="custom"`) || !strings.Contains(emptySVG, emptyShort) {
		t.Fatalf("empty custom SVG missing custom scope badge or truncated PolicyDigest %q", emptyShort)
	}

	// Reject custom scope without valid 64-hex PolicyDigest.
	badCustom := res
	badCustom.ScopeMeta.PolicyDigest = ""
	_, err = planning.RenderHouseholdGraphSVG(badCustom)
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for custom SVG without PolicyDigest, got %v", err)
	}
	assertGraphInvalidPointer(t, err, "/scopeMeta/policyDigest")

	// Reject preset scope with non-empty PolicyDigest.
	badPreset := res
	badPreset.ScopeMeta.ViewScope = planning.ViewScopeCPA
	_, err = planning.RenderHouseholdGraphSVG(badPreset)
	assertGraphInvalidPointer(t, err, "/scopeMeta/policyDigest")
}
