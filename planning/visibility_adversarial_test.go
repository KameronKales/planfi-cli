package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestVisibilityAdversarialHooksDefaultSuite(t *testing.T) {
	ctx := context.Background()
	fixture := planning.DefaultVisibilityAdversarialFixture()

	report, err := planning.RunVisibilityAdversarialSuite(ctx, func() household.Store {
		return memory.New()
	}, fixture)
	if err != nil {
		t.Fatalf("RunVisibilityAdversarialSuite returned error: %v", err)
	}
	if !report.Passed {
		t.Fatalf("RunVisibilityAdversarialSuite failed: %+v", report)
	}
	if len(report.Checks) != 4 {
		t.Fatalf("got %d checks, want 4: %+v", len(report.Checks), report.Checks)
	}
	wantNames := []string{
		planning.VisibilityCheckZeroExistenceOracle,
		planning.VisibilityCheckCeilingEscalation,
		planning.VisibilityCheckCrossPolicyCursorReplay,
		planning.VisibilityCheckReceiptIntegrityCleared,
	}
	for i, want := range wantNames {
		if report.Checks[i].Name != want || !report.Checks[i].Passed || len(report.Checks[i].Findings) != 0 {
			t.Fatalf("check[%d] = %+v, want Passed=true Name=%q", i, report.Checks[i], want)
		}
	}
}

func TestVisibilityAdversarialHooksNegativeControls(t *testing.T) {
	ctx := context.Background()
	fixture := planning.DefaultVisibilityAdversarialFixture()

	// 1. Zero-existence-oracle hook detects a canary token present in visible output.
	leakyOracle := fixture.ZeroExistenceOracle
	leakyOracle.CanaryTokens = append(append([]string(nil), leakyOracle.CanaryTokens...), "Visible Trust Brokerage")
	oracleRes, err := planning.VerifyVisibilityZeroExistenceOracle(ctx, func() household.Store {
		return memory.New()
	}, leakyOracle)
	if err != nil {
		t.Fatalf("VerifyVisibilityZeroExistenceOracle(leaky) err: %v", err)
	}
	if oracleRes.Passed || len(oracleRes.Findings) == 0 {
		t.Fatalf("expected zero-existence-oracle hook to fail when canary appears in output, got %+v", oracleRes)
	}

	// 2. Ceiling escalation hook detects a non-widening policy passed as a widening probe
	//    (proving the check actively asserts ErrScopeWideningDenied).
	badCeiling := fixture.CeilingEscalation
	badCeiling.WideningPolicies = []planning.VisibilityPolicy{fixture.CeilingEscalation.Ceiling}
	ceilingRes, err := planning.VerifyVisibilityCeilingEscalation(badCeiling)
	if err != nil {
		t.Fatalf("VerifyVisibilityCeilingEscalation(negative) err: %v", err)
	}
	if ceilingRes.Passed || len(ceilingRes.Findings) == 0 {
		t.Fatalf("expected ceiling escalation hook to flag non-rejected probe, got %+v", ceilingRes)
	}

	// 3. Cross-policy cursor replay hook detects an identical policy mistakenly listed
	//    as divergent (proving the hook actively requires /after rejection).
	badCursor := fixture.CursorReplay
	badCursor.DivergentPolicies = []planning.VisibilityPolicy{fixture.CursorReplay.PolicyA}
	cursorRes, err := planning.VerifyVisibilityCrossPolicyCursorReplay(ctx, func() household.Store {
		return memory.New()
	}, badCursor)
	if err != nil {
		t.Fatalf("VerifyVisibilityCrossPolicyCursorReplay(negative) err: %v", err)
	}
	if cursorRes.Passed || len(cursorRes.Findings) == 0 {
		t.Fatalf("expected cursor replay hook to fail when divergent policy accepts cursor, got %+v", cursorRes)
	}

	// 4. Receipt redaction hook rejects unrestricted full in RestrictedPolicies.
	badReceipt := fixture.ReceiptRedaction
	badReceipt.RestrictedPolicies = []planning.VisibilityPolicy{
		{SchemaVersion: planning.VisibilityPolicySchemaVersion, BaseScope: planning.ViewScopeFull},
	}
	if _, err := planning.VerifyVisibilityReceiptRedaction(ctx, badReceipt); err == nil {
		t.Fatal("expected VerifyVisibilityReceiptRedaction to reject unrestricted full policy")
	}

	// 5. Receipt redaction hook rejects a non-replayable baseline receipt before redaction.
	unreplayable := fixture.ReceiptRedaction
	unreplayable.Receipt = planning.ForecastReceipt{
		ReceiptVersion:   6,
		EngineVersion:    "v0.1.0-fake",
		TaxRulesVersion:  "2026",
		CalculatedAt:     time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC),
		IntegrityDigest:  "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		Scenario:         "default",
		ScenarioRevision: planning.Revision("1"),
		Months:           1,
		EffectivePlan:    json.RawMessage(`{"years":1}`),
		HistorySource:    "bundled",
		Rows:             []planning.MonthBalance{{Month: 0, NetWorth: planning.USDFromCents(25_000_037)}},
	}
	if _, err := planning.VerifyVisibilityReceiptRedaction(ctx, unreplayable); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected VerifyVisibilityReceiptRedaction to reject non-replayable receipt with ErrInvalidInput, got %v", err)
	}

	// 6. Zero-existence-oracle hook fails instead of passing vacuously when an
	//    effectiveRange excludes all seeded 2026 audit entries.
	outOfWindowOracle := fixture.ZeroExistenceOracle
	outOfWindowOracle.AsOf = "2025-06-15"
	outOfWindowOracle.TaxYear = 2025
	outOfWindowOracle.Policy.TaxYears = []int{2025}
	outOfWindowOracle.Policy.EffectiveRange = &planning.VisibilityEffectiveRange{
		From:  "2025-01-01",
		Until: "2025-12-31",
	}
	outOfWindowRes, err := planning.VerifyVisibilityZeroExistenceOracle(ctx, func() household.Store {
		return memory.New()
	}, outOfWindowOracle)
	if err != nil {
		t.Fatalf("VerifyVisibilityZeroExistenceOracle(out-of-window) err: %v", err)
	}
	if outOfWindowRes.Passed || len(outOfWindowRes.Findings) == 0 {
		t.Fatalf("expected zero-existence-oracle hook to fail when AuditLog has zero visible entries, got %+v", outOfWindowRes)
	}
}

func TestVisibilityAdversarialHooksRestrictedPresetFixture(t *testing.T) {
	ctx := context.Background()
	baseFixture := planning.DefaultVisibilityAdversarialFixture()

	cpaPreset := planning.VisibilityPolicy{
		SchemaVersion: planning.VisibilityPolicySchemaVersion,
		BaseScope:     planning.ViewScopeCPA,
	}

	// A restricted preset (CPA) intentionally omits AuditLog.ScopeMeta (nil)
	// and must continue cursors seamlessly when queried via ViewScope: "cpa".
	oracleCfg := planning.VisibilityZeroExistenceOracleConfig{
		AsOf:        "2026-06-15",
		TaxYear:     2026,
		Policy:      cpaPreset,
		SeedVisible: baseFixture.ZeroExistenceOracle.SeedVisible,
		SeedCanaries: func(ctx context.Context, h *planning.Household) error {
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				EffectiveAt: "2026-01-01",
				Payload: planning.InsurancePolicy{
					ID:                "pol-cpa-hidden",
					Kind:              planning.InsurancePolicyTermLife,
					Carrier:           "CANARY_CPA_HIDDEN_CARRIER",
					PolicyNumber:      "CANARY_CPA_POL_888",
					EmployerSponsored: true,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    planning.USDFromCents(100_000_000),
					Deductible:        planning.USDFromCents(0),
					AnnualPremium:     planning.USDFromCents(10_000),
					RenewalDate:       "2027-01-01",
					TermEndDate:       "2027-06-01",
				},
			}); err != nil {
				return err
			}
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				EffectiveAt: "2026-01-20",
				Payload: planning.DocumentRef{
					ID:            "doc-cpa-hidden-poa",
					Kind:          planning.DocumentKindPOA,
					POAType:       planning.POATypeMedical,
					Title:         "CANARY_CPA_HIDDEN_MED_POA",
					URI:           "file:///secret/CANARY_CPA_MED_POA.pdf",
					SHA256:        "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
					EffectiveDate: "2026-01-20",
					LinkedRefs:    []planning.AssetRef{"entity:alex"},
				},
			}); err != nil {
				return err
			}
			if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
				EffectiveAt: "2026-01-15",
				Payload: planning.AdvisorContact{
					ID:         "attorney-cpa-hidden",
					Role:       planning.AdvisorRoleEstateAttorney,
					Name:       "CANARY_CPA_HIDDEN_ATTORNEY",
					Firm:       "CANARY_CPA_LAW_FIRM",
					Notes:      "CANARY_CPA_ATTORNEY_NOTE",
					LinkedRefs: []planning.AssetRef{"entity:alex"},
				},
			}); err != nil {
				return err
			}
			return nil
		},
		ExpectedVisibleAuditTarget: &planning.AuditLogTargetRef{
			Domain:   "household-entity",
			KeyParts: []string{"alex"},
		},
		CanaryTokens: []string{
			"CANARY_CPA_HIDDEN_CARRIER",
			"CANARY_CPA_POL_888",
			"CANARY_CPA_HIDDEN_MED_POA",
			"CANARY_CPA_MED_POA.pdf",
			"CANARY_VISIBLE_DOC_URI.pdf",
			"CANARY_ADVISOR_PRIVATE_NOTE",
			"CANARY_CPA_HIDDEN_ATTORNEY",
			"CANARY_CPA_LAW_FIRM",
			"CANARY_CPA_ATTORNEY_NOTE",
		},
		CorruptErrorSample: errors.New("decode v1/insurancepolicy/pol-cpa-hidden: CANARY_CPA_POL_888"),
	}
	oracleRes, err := planning.VerifyVisibilityZeroExistenceOracle(ctx, func() household.Store {
		return memory.New()
	}, oracleCfg)
	if err != nil {
		t.Fatalf("VerifyVisibilityZeroExistenceOracle(CPA preset) err: %v", err)
	}
	if !oracleRes.Passed {
		t.Fatalf("VerifyVisibilityZeroExistenceOracle(CPA preset) failed: %+v", oracleRes)
	}

	// Cursor replay under PolicyA={schemaVersion:1, baseScope:"cpa"} must
	// accept ViewScope:"cpa" continuation and reject all other presets at /after.
	cursorCfg := planning.VisibilityCursorReplayConfig{
		Seed:              baseFixture.CursorReplay.Seed,
		PolicyA:           cpaPreset,
		EquivalentPolicyA: &cpaPreset,
		DivergentPolicies: []planning.VisibilityPolicy{
			{SchemaVersion: planning.VisibilityPolicySchemaVersion, BaseScope: planning.ViewScopeSpouse},
			{SchemaVersion: planning.VisibilityPolicySchemaVersion, BaseScope: planning.ViewScopeFull},
			{
				SchemaVersion: planning.VisibilityPolicySchemaVersion,
				BaseScope:     planning.ViewScopeCPA,
				DenyDomains:   []string{"hsa-receipt"},
			},
		},
		Limit: 2,
	}
	cursorRes, err := planning.VerifyVisibilityCrossPolicyCursorReplay(ctx, func() household.Store {
		return memory.New()
	}, cursorCfg)
	if err != nil {
		t.Fatalf("VerifyVisibilityCrossPolicyCursorReplay(CPA preset) err: %v", err)
	}
	if !cursorRes.Passed {
		t.Fatalf("VerifyVisibilityCrossPolicyCursorReplay(CPA preset) failed: %+v", cursorRes)
	}
}
