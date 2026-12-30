package planning_test

import (
	"context"
	"testing"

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
}
