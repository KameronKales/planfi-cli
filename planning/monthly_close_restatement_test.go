package planning

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func readRawMonthlyCloseRevBytes(t *testing.T, h *Household, month string, rev int64) []byte {
	t.Helper()
	var out []byte
	if err := h.db.View(t.Context(), func(tx household.Reader) error {
		raw, err := tx.Get(household.Key{
			Collection: monthlyCloseRevisionCollection,
			Parts:      []string{month, storage.FormatRevisionKey(rev)},
		})
		if err != nil {
			return err
		}
		out = bytes.Clone(raw)
		return nil
	}); err != nil {
		t.Fatalf("readRawMonthlyCloseRevBytes(%s, rev %d): %v", month, rev, err)
	}
	return out
}

// seedCaseF4TwoMonthClosedHousehold seeds two consecutive closed months:
//   - 2026-04 closed rev 1 at $60,000.00 (checking register + budget reconciled)
//   - 2026-05 closed rev 1 at $62,200.00 (+$2,200.00 net cash savings in May)
//
// Plus active HouseholdEntity ("entity-alex"), ClosePolicy, and
// StandingAuthorization grant-f4 with immaterial_restatement {single: $50, cumulative: $75}.
func seedCaseF4TwoMonthClosedHousehold(t *testing.T) (*Household, *recordingSpyStore) {
	t.Helper()
	ctx := t.Context()
	spy := newRecordingSpyStore(memory.New())
	h := &Household{db: spy}
	seedStandingAuthEntities(t, h)

	// Opening cash $60,000.00 on 2026-04-01; budget reconciled for April ($60,000.00) and May ($62,200.00).
	if _, err := h.SetOpeningCash(ctx, "2026-04-01", USDFromCents(60000_00), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-04", USDFromCents(60000_00), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-04): %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(62200_00), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-05): %v", err)
	}

	// Checking register: opening $60,000.00 on 2026-04-01, +$2,200.00 payroll on 2026-05-15.
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "PAY-202605-01",
		Date:        "2026-05-15",
		Name:        "May Payroll",
		Cents:       2200_00,
		Allocations: []budget.PostingAllocation{{Category: "income", Cents: 2200_00}},
	})
	aprClose := USDFromCents(60000_00)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking",
		Date:        "2026-04-30",
		Opening:     &DatedCash{Date: "2026-04-01", Amount: USDFromCents(60000_00)},
		BankClose:   &aprClose,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation(2026-04): %v", err)
	}
	mayClose := USDFromCents(62200_00)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking",
		Date:        "2026-05-31",
		BankClose:   &mayClose,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation(2026-05): %v", err)
	}

	// Close both months at rev 1.
	aprEnv, err := h.CloseMonth(ctx, CloseMonthRequest{Month: "2026-04", AsOf: "2026-05-02"})
	if err != nil {
		t.Fatalf("CloseMonth(2026-04): %v", err)
	}
	if aprEnv.Revision != "1" || aprEnv.Payload.Restatement != nil {
		t.Fatalf("unexpected 2026-04 rev 1: rev=%s restatement=%+v", aprEnv.Revision, aprEnv.Payload.Restatement)
	}
	mayEnv, err := h.CloseMonth(ctx, CloseMonthRequest{Month: "2026-05", AsOf: "2026-06-02"})
	if err != nil {
		t.Fatalf("CloseMonth(2026-05): %v", err)
	}
	if mayEnv.Revision != "1" || mayEnv.Payload.Restatement != nil {
		t.Fatalf("unexpected 2026-05 rev 1: rev=%s restatement=%+v", mayEnv.Revision, mayEnv.Payload.Restatement)
	}

	// ClosePolicy (non-blocking completeness so synthetic test focuses on restatement math & gates).
	if _, err := h.SaveClosePolicy(ctx, time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC), SaveClosePolicyRequest{
		EffectiveAt: "2026-04-01",
		Payload: ClosePolicy{
			ReportingTimezone:            "America/New_York",
			EarliestEligibleDay:          2,
			TargetCloseDay:               5,
			EscalationDay:                10,
			RequireFinancialCompleteness: false,
			AllowAuthorizedExceptions:    true,
			QuoteMaxAgeDays:              7,
		},
	}); err != nil {
		t.Fatalf("SaveClosePolicy: %v", err)
	}

	// Grant grant-f4: immaterial_restatement {single: $50.00, cumulative: $75.00}.
	single50 := USDFromCents(50_00)
	cum75 := USDFromCents(75_00)
	if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: StandingAuthorization{
			ID:               "grant-f4",
			Title:            "Immaterial Restatement Grant",
			AuthorizedActors: []string{"agent:closer"},
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassImmaterialRestatement: {
					Single:     &single50,
					Cumulative: &cum75,
				},
			},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-12-31",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); err != nil {
		t.Fatalf("SaveStandingAuthorization(grant-f4): %v", err)
	}

	return h, spy
}

func postLateAprilAdjustment(t *testing.T, h *Household, fitid string, cents int64, newAprClose, newMayClose int64) {
	t.Helper()
	ctx := t.Context()
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       fitid,
		Date:        "2026-04-28",
		Name:        "Late Bank Fee",
		Cents:       cents,
		Allocations: []budget.PostingAllocation{{Category: "fees", Cents: cents}},
	})
	for _, mc := range []struct {
		month string
		cents int64
	}{
		{"2026-04", newAprClose},
		{"2026-05", newMayClose},
	} {
		bm, err := h.MonthlyBudget(ctx, mc.month)
		if err != nil {
			t.Fatalf("MonthlyBudget(%s): %v", mc.month, err)
		}
		var rev Revision
		if bm.Reconciliation != nil {
			rev = bm.Reconciliation.Revision
		}
		if _, err := h.ReconcileMonth(ctx, mc.month, USDFromCents(mc.cents), rev); err != nil {
			t.Fatalf("ReconcileMonth(%s): %v", mc.month, err)
		}
	}
}

func TestRestateMonthCaseF4CascadeByteIdentityAndNetWorthBridge(t *testing.T) {
	ctx := t.Context()
	h, spy := seedCaseF4TwoMonthClosedHousehold(t)

	// Capture exact raw stored bytes of rev 1 for both 2026-04 and 2026-05.
	aprRev1Bytes := readRawMonthlyCloseRevBytes(t, h, "2026-04", 1)
	mayRev1Bytes := readRawMonthlyCloseRevBytes(t, h, "2026-05", 1)

	// Post late -$40.00 fee on 2026-04-28: April -> $59,960.00, May -> $62,160.00.
	postLateAprilAdjustment(t, h, "LATE-FEE-40", -40_00, 59960_00, 62160_00)

	evalClock := func() time.Time { return time.Date(2026, 6, 3, 15, 0, 0, 0, time.UTC) }
	scopedH, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:closer",
		EvalInstant: evalClock,
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope: %v", err)
	}

	// 1. PreviewRestatement is read-only (zero writes) and single-counts the carried-forward $40.00 shift.
	spy.reset()
	preview, err := scopedH.PreviewRestatement(ctx, PreviewRestatementRequest{
		Month: "2026-04",
		StandingAuth: &StandingAuthContext{
			GrantID: "grant-f4",
			ActorID: "agent:closer",
		},
	})
	if err != nil {
		t.Fatalf("PreviewRestatement: %v", err)
	}
	if len(spy.snapshotWrites()) != 0 {
		t.Fatalf("PreviewRestatement wrote %d keys, want 0", len(spy.snapshotWrites()))
	}
	if !preview.NeedsRestatement || !preview.CanRestate {
		t.Fatalf("preview readiness = (needs=%t can=%t blockers=%v), want true/true", preview.NeedsRestatement, preview.CanRestate, preview.Blockers)
	}
	if len(preview.AffectedSubsequent) != 1 || preview.AffectedSubsequent[0].Month != "2026-05" {
		t.Fatalf("affectedSubsequent = %+v, want [2026-05]", preview.AffectedSubsequent)
	}
	tDelta, tOK := preview.Target.GrossAccountDelta.Value()
	sDelta, sOK := preview.AffectedSubsequent[0].GrossAccountDelta.Value()
	aggDelta, aggOK := preview.AggregateMaterialityImpact.Value()
	if !tOK || tDelta.Cents() != 40_00 || !sOK || sDelta.Cents() != 40_00 || !aggOK || aggDelta.Cents() != 40_00 {
		t.Fatalf("deltas = (target=%v sub=%v agg=%v), want ($40.00, $40.00, $40.00)", preview.Target.GrossAccountDelta, preview.AffectedSubsequent[0].GrossAccountDelta, preview.AggregateMaterialityImpact)
	}
	if preview.Authorization == nil || preview.Authorization.Decision != StandingAuthDecisionAuthorized {
		t.Fatalf("preview.Authorization = %+v, want authorized", preview.Authorization)
	}

	// 2. cascadeSubsequent: false fails closed with ErrInvalidInput and zero writes when downstream drifted.
	spy.reset()
	cascadeFalse := false
	_, err = scopedH.RestateMonth(ctx, RestateMonthRequest{
		Month:             "2026-04",
		ExpectedRevision:  "1",
		Reason:            "Late April fee",
		CascadeSubsequent: &cascadeFalse,
		StandingAuth: &StandingAuthContext{
			GrantID:                "grant-f4",
			ActorID:                "agent:closer",
			ExpectedSnapshotDigest: preview.HouseholdStateDigest,
			IdempotencyKey:         "restate-f4-no-cascade",
		},
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RestateMonth(cascadeSubsequent=false) err = %v, want ErrInvalidInput", err)
	}
	if len(spy.snapshotWrites()) != 0 {
		t.Fatalf("failed cascadeSubsequent=false wrote %d keys, want 0", len(spy.snapshotWrites()))
	}

	// 3. Stale expectedRevision fails closed with ErrRevisionConflict and zero writes.
	spy.reset()
	_, err = scopedH.RestateMonth(ctx, RestateMonthRequest{
		Month:            "2026-04",
		ExpectedRevision: "2",
		Reason:           "Late April fee",
		StandingAuth: &StandingAuthContext{
			GrantID:                "grant-f4",
			ActorID:                "agent:closer",
			ExpectedSnapshotDigest: preview.HouseholdStateDigest,
			IdempotencyKey:         "restate-f4-stale-rev",
		},
	})
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("RestateMonth(stale rev) err = %v, want ErrRevisionConflict", err)
	}
	if len(spy.snapshotWrites()) != 0 {
		t.Fatalf("stale expectedRevision wrote %d keys, want 0", len(spy.snapshotWrites()))
	}

	// 4. Atomic cascading RestateMonth succeeds (2026-04 rev 2 @ $59,960.00 + 2026-05 rev 2 @ $62,160.00).
	res, err := scopedH.RestateMonth(ctx, RestateMonthRequest{
		Month:                  "2026-04",
		ExpectedRevision:       "1",
		Reason:                 "Late April bank fee posted after close",
		SupportingEvidenceRefs: []string{"bank-posting:LATE-FEE-40"},
		StandingAuth: &StandingAuthContext{
			GrantID:                "grant-f4",
			ActorID:                "agent:closer",
			ExpectedSnapshotDigest: preview.HouseholdStateDigest,
			IdempotencyKey:         "restate-f4-apply-1",
		},
	})
	if err != nil {
		t.Fatalf("RestateMonth(Case F4): %v", err)
	}
	if res.Target.Revision != "2" || res.Target.Payload.Restatement == nil || res.Target.Payload.Restatement.PriorRevision != "1" || res.Target.Payload.Restatement.Cascaded {
		t.Fatalf("unexpected target rev 2: %+v", res.Target)
	}
	aprNW, ok := res.Target.Payload.BalanceSheet.NetWorth.Value()
	if !ok || aprNW.Cents() != 59960_00 {
		t.Fatalf("2026-04 rev 2 net worth = %v, want $59,960.00", res.Target.Payload.BalanceSheet.NetWorth)
	}
	if len(res.Cascaded) != 1 || res.Cascaded[0].Revision != "2" || res.Cascaded[0].Payload.Month != "2026-05" {
		t.Fatalf("unexpected cascaded envelopes: %+v", res.Cascaded)
	}
	if res.Cascaded[0].Payload.Restatement == nil || !res.Cascaded[0].Payload.Restatement.Cascaded || res.Cascaded[0].Payload.Restatement.TriggerMonth != "2026-04" {
		t.Fatalf("unexpected cascaded restatement meta: %+v", res.Cascaded[0].Payload.Restatement)
	}
	mayNW, ok := res.Cascaded[0].Payload.BalanceSheet.NetWorth.Value()
	if !ok || mayNW.Cents() != 62160_00 {
		t.Fatalf("2026-05 rev 2 net worth = %v, want $62,160.00", res.Cascaded[0].Payload.BalanceSheet.NetWorth)
	}
	if res.StandingAuthUsage == nil || res.StandingAuthUsage.Payload.AbsImpact.Cents() != 40_00 {
		t.Fatalf("unexpected StandingAuthUsage: %+v", res.StandingAuthUsage)
	}

	// 5. Verify rev 1 bytes in v1/monthlycloserev remain BYTE-FOR-BYTE IDENTICAL for both months!
	aprRev1After := readRawMonthlyCloseRevBytes(t, h, "2026-04", 1)
	mayRev1After := readRawMonthlyCloseRevBytes(t, h, "2026-05", 1)
	if !bytes.Equal(aprRev1Bytes, aprRev1After) {
		t.Fatal("2026-04 rev 1 bytes mutated after RestateMonth")
	}
	if !bytes.Equal(mayRev1Bytes, mayRev1After) {
		t.Fatal("2026-05 rev 1 bytes mutated after RestateMonth")
	}

	// 6. Verify C7 NetWorthBridge identity holds with zero residual (+$2,200.00 bridge)!
	bridge, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromCloseMonth: "2026-04",
		ToCloseMonth:   "2026-05",
	})
	if err != nil {
		t.Fatalf("NetWorthBridge(2026-04..2026-05): %v", err)
	}
	if !bridge.ReconciledToCent || bridge.UnexplainedResidual.Cents() != 0 {
		t.Fatalf("NetWorthBridge residual = %s reconciled=%t, want $0.00 / true", bridge.UnexplainedResidual, bridge.ReconciledToCent)
	}
	if bridge.KnownOpeningNetWorth.Cents() != 59960_00 || bridge.KnownClosingNetWorth.Cents() != 62160_00 || bridge.NetCashSavings.Cents() != 2200_00 {
		t.Fatalf("NetWorthBridge = (open=%s close=%s savings=%s), want ($59,960.00, $62,160.00, $2,200.00)", bridge.KnownOpeningNetWorth, bridge.KnownClosingNetWorth, bridge.NetCashSavings)
	}

	// 7. Verify storage integrity across all collections (including rev 1 without restatement & rev 2 with restatement).
	if err := h.db.View(ctx, func(tx household.Reader) error {
		_, issues, vErr := storage.VerifyReader(tx, storage.Version)
		if vErr != nil {
			return vErr
		}
		if len(issues) != 0 {
			t.Fatalf("storage.VerifyReader returned %d issues: %+v", len(issues), issues)
		}
		return nil
	}); err != nil {
		t.Fatalf("VerifyReader: %v", err)
	}
}

func TestRestateMonthCaseF3CarryoverAndGrantWideningStructuralDiff(t *testing.T) {
	ctx := t.Context()
	h, spy := seedCaseF4TwoMonthClosedHousehold(t)

	// Step 1: Perform initial $40.00 restatement under grant-f4 rev 1 ({single: $50, cumulative: $75}).
	postLateAprilAdjustment(t, h, "LATE-FEE-40", -40_00, 59960_00, 62160_00)
	evalClock := func() time.Time { return time.Date(2026, 6, 3, 15, 0, 0, 0, time.UTC) }
	scopedH, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:closer",
		EvalInstant: evalClock,
	})
	if err != nil {
		t.Fatal(err)
	}
	prev1, err := scopedH.PreviewRestatement(ctx, PreviewRestatementRequest{Month: "2026-04"})
	if err != nil {
		t.Fatal(err)
	}
	res1, err := scopedH.RestateMonth(ctx, RestateMonthRequest{
		Month:            "2026-04",
		ExpectedRevision: "1",
		Reason:           "First late fee $40.00",
		StandingAuth: &StandingAuthContext{
			GrantID:                "grant-f4",
			ActorID:                "agent:closer",
			ExpectedSnapshotDigest: prev1.HouseholdStateDigest,
			IdempotencyKey:         "case-f3-first-40",
		},
	})
	if err != nil {
		t.Fatalf("first RestateMonth($40): %v", err)
	}
	aprRev1Bytes := readRawMonthlyCloseRevBytes(t, h, "2026-04", 1)
	aprRev2Bytes := readRawMonthlyCloseRevBytes(t, h, "2026-04", 2)

	// Step 2: Principal Architect Review 5 — Grant-widening structural-diff regression test:
	// A "title-only" edit that sneaks in a widened Limits cap OR an extra class key MUST fail closed!
	grantRev1, err := h.GetStandingAuthorization(ctx, GetStandingAuthorizationRequest{ID: "grant-f4"})
	if err != nil {
		t.Fatal(err)
	}
	sneakyCap := cloneStandingAuthorization(grantRev1.Payload)
	sneakyCap.Title = "Clarified Restatement Grant Title"
	widerCum := USDFromCents(100_00)
	sneakyCap.Limits[StandingAuthClassImmaterialRestatement] = StandingAuthorizationClassLimit{
		Single:     sneakyCap.Limits[StandingAuthClassImmaterialRestatement].Single,
		Cumulative: &widerCum,
	}
	if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt:      "2026-06-03",
		ExpectedRevision: grantRev1.Revision,
		Payload:          sneakyCap,
	}); !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "grant_widening_requires_new_grant_id") {
		t.Fatalf("title-only edit sneaking wider Cumulative limit = %v, want ErrInvalidInput (grant_widening_requires_new_grant_id)", err)
	}

	sneakyClass := cloneStandingAuthorization(grantRev1.Payload)
	sneakyClass.Title = "Clarified Restatement Grant Title"
	sneakyClass.Limits[StandingAuthClassMonthlyClose] = StandingAuthorizationClassLimit{}
	if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt:      "2026-06-03",
		ExpectedRevision: grantRev1.Revision,
		Payload:          sneakyClass,
	}); !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "grant_widening_requires_new_grant_id") {
		t.Fatalf("title-only edit sneaking extra Limits class key = %v, want ErrInvalidInput (grant_widening_requires_new_grant_id)", err)
	}

	// Step 3: Legitimately narrow grant-f4 to rev 2 with Single = $45.00, Cumulative = $45.00 ($40.00 already used in period!).
	narrowed := cloneStandingAuthorization(grantRev1.Payload)
	narrowSingle := USDFromCents(45_00)
	narrowCum := USDFromCents(45_00)
	narrowed.Limits[StandingAuthClassImmaterialRestatement] = StandingAuthorizationClassLimit{
		Single:     &narrowSingle,
		Cumulative: &narrowCum,
	}
	grantRev2, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt:      "2026-06-03",
		ExpectedRevision: grantRev1.Revision,
		Payload:          narrowed,
	})
	if err != nil {
		t.Fatalf("narrow grant-f4 to $45.00 cumulative: %v", err)
	}
	if grantRev2.Revision != "2" {
		t.Fatalf("narrowed grant rev = %s, want 2", grantRev2.Revision)
	}

	// Step 4: Case F3 — Post a $5.01 adjustment -> $40.00 + $5.01 = $45.01 > $45.00 -> REJECTED with zero writes!
	postLateAprilAdjustment(t, h, "LATE-FEE-501", -5_01, 59954_99, 62154_99)
	prev501, err := scopedH.PreviewRestatement(ctx, PreviewRestatementRequest{Month: "2026-04"})
	if err != nil {
		t.Fatal(err)
	}
	spy.reset()
	_, err = scopedH.RestateMonth(ctx, RestateMonthRequest{
		Month:            "2026-04",
		ExpectedRevision: res1.Target.Revision,
		Reason:           "Second late fee $5.01 exceeds narrowed cap",
		StandingAuth: &StandingAuthContext{
			GrantID:                "grant-f4",
			ActorID:                "agent:closer",
			ExpectedSnapshotDigest: prev501.HouseholdStateDigest,
			IdempotencyKey:         "case-f3-second-501",
		},
	})
	var saErr *StandingAuthorizationError
	if !errors.As(err, &saErr) || saErr.Decision != StandingAuthDecisionRequiresExplicitApproval ||
		!strings.Contains(strings.Join(saErr.ReasonCodes, ","), StandingAuthReasonExceedsCumulativeMateriality) {
		t.Fatalf("RestateMonth($5.01 over $45 cap) = %v, want requires_explicit_approval (%s)", err, StandingAuthReasonExceedsCumulativeMateriality)
	}
	if len(spy.snapshotWrites()) != 0 {
		t.Fatalf("rejected $5.01 restatement wrote %d keys, want 0", len(spy.snapshotWrites()))
	}

	// Step 5: Case F3 — Offset by +$0.01 so net delta since rev 2 is exactly -$5.00 ($40.00 + $5.00 = $45.00 <= $45.00) -> AUTHORIZED!
	postLateAprilAdjustment(t, h, "LATE-REBATE-001", 1, 59955_00, 62155_00)
	prev500, err := scopedH.PreviewRestatement(ctx, PreviewRestatementRequest{Month: "2026-04"})
	if err != nil {
		t.Fatal(err)
	}
	res2, err := scopedH.RestateMonth(ctx, RestateMonthRequest{
		Month:            "2026-04",
		ExpectedRevision: res1.Target.Revision,
		Reason:           "Second late fee net $5.00 within narrowed $45.00 cumulative cap",
		StandingAuth: &StandingAuthContext{
			GrantID:                "grant-f4",
			ActorID:                "agent:closer",
			ExpectedSnapshotDigest: prev500.HouseholdStateDigest,
			IdempotencyKey:         "case-f3-second-500",
		},
	})
	if err != nil {
		t.Fatalf("RestateMonth($5.00 exact cap boundary): %v", err)
	}
	if res2.Target.Revision != "3" || res2.Target.Payload.Restatement.PriorRevision != "2" {
		t.Fatalf("unexpected rev 3 target: %+v", res2.Target)
	}
	if len(res2.Cascaded) != 1 || res2.Cascaded[0].Revision != "3" {
		t.Fatalf("unexpected rev 3 cascaded: %+v", res2.Cascaded)
	}
	if res2.StandingAuthUsage == nil || res2.StandingAuthUsage.Payload.AbsImpact.Cents() != 5_00 {
		t.Fatalf("unexpected rev 3 usage: %+v", res2.StandingAuthUsage)
	}

	// Both rev 1 AND rev 2 bytes remain byte-for-byte identical!
	if !bytes.Equal(aprRev1Bytes, readRawMonthlyCloseRevBytes(t, h, "2026-04", 1)) {
		t.Fatal("2026-04 rev 1 bytes mutated after rev 3 restatement")
	}
	if !bytes.Equal(aprRev2Bytes, readRawMonthlyCloseRevBytes(t, h, "2026-04", 2)) {
		t.Fatal("2026-04 rev 2 bytes mutated after rev 3 restatement")
	}
}

func TestRestateMonthIncompleteBalanceSheetFailsClosedMaterialityUnknown(t *testing.T) {
	ctx := t.Context()
	h, spy := seedCaseF4TwoMonthClosedHousehold(t)

	// Add an investment account with UNKNOWN balance as of 2026-04-30 so recomputed balance sheet is incomplete!
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-unknown",
			Name:        "Unvalued Private Fund",
			Owners:      []string{"Alex"},
			Institution: "Private Co",
			Kind:        "brokerage",
			AsOf:        "2026-04-30",
			Balance:     Balance{}, // unknown!
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(unknown): %v", err)
	}

	evalClock := func() time.Time { return time.Date(2026, 6, 3, 15, 0, 0, 0, time.UTC) }
	scopedH, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:closer",
		EvalInstant: evalClock,
	})
	if err != nil {
		t.Fatal(err)
	}

	prev, err := scopedH.PreviewRestatement(ctx, PreviewRestatementRequest{
		Month: "2026-04",
		StandingAuth: &StandingAuthContext{
			GrantID: "grant-f4",
			ActorID: "agent:closer",
		},
	})
	if err != nil {
		t.Fatalf("PreviewRestatement(incomplete): %v", err)
	}
	if _, known := prev.Target.GrossAccountDelta.Value(); known {
		t.Fatalf("expected unknown Target.GrossAccountDelta on incomplete balance sheet, got %+v", prev.Target.GrossAccountDelta)
	}
	if _, known := prev.AggregateMaterialityImpact.Value(); known {
		t.Fatalf("expected unknown AggregateMaterialityImpact on incomplete balance sheet, got %+v", prev.AggregateMaterialityImpact)
	}
	if prev.Authorization == nil || prev.Authorization.Decision != StandingAuthDecisionRequiresExplicitApproval ||
		!strings.Contains(strings.Join(prev.Authorization.ReasonCodes, ","), StandingAuthReasonMaterialityImpactUnknown) {
		t.Fatalf("preview.Authorization = %+v, want requires_explicit_approval (%s)", prev.Authorization, StandingAuthReasonMaterialityImpactUnknown)
	}

	spy.reset()
	_, err = scopedH.RestateMonth(ctx, RestateMonthRequest{
		Month:            "2026-04",
		ExpectedRevision: "1",
		Reason:           "Incomplete balance sheet restatement attempt",
		StandingAuth: &StandingAuthContext{
			GrantID:                "grant-f4",
			ActorID:                "agent:closer",
			ExpectedSnapshotDigest: prev.HouseholdStateDigest,
			IdempotencyKey:         "restate-unknown-bs",
		},
	})
	var saErr *StandingAuthorizationError
	if !errors.As(err, &saErr) || saErr.Decision != StandingAuthDecisionRequiresExplicitApproval ||
		!strings.Contains(strings.Join(saErr.ReasonCodes, ","), StandingAuthReasonMaterialityImpactUnknown) {
		t.Fatalf("RestateMonth(incomplete BS) = %v, want requires_explicit_approval (%s)", err, StandingAuthReasonMaterialityImpactUnknown)
	}
	if len(spy.snapshotWrites()) != 0 {
		t.Fatalf("incomplete BS rejection wrote %d keys, want 0", len(spy.snapshotWrites()))
	}
}

func TestRestateMonthAuthExclusivityAndExplicitApproval(t *testing.T) {
	ctx := t.Context()
	h, _ := seedCaseF4TwoMonthClosedHousehold(t)
	postLateAprilAdjustment(t, h, "LATE-FEE-40", -40_00, 59960_00, 62160_00)

	// 1. Neither approvedBy nor standingAuth -> ErrInvalidInput.
	if _, err := h.RestateMonth(ctx, RestateMonthRequest{
		Month:            "2026-04",
		ExpectedRevision: "1",
		Reason:           "Missing auth",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("missing auth err = %v, want ErrInvalidInput", err)
	}

	// 2. Both approvedBy and standingAuth -> ErrInvalidInput.
	if _, err := h.RestateMonth(ctx, RestateMonthRequest{
		Month:            "2026-04",
		ExpectedRevision: "1",
		Reason:           "Both auth modes",
		ApprovedBy:       []string{"entity-alex"},
		StandingAuth: &StandingAuthContext{
			GrantID:                "grant-f4",
			ActorID:                "agent:closer",
			ExpectedSnapshotDigest: strings.Repeat("a", 64),
		},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("both auth modes err = %v, want ErrInvalidInput", err)
	}

	// 3. StandingAuth on unscoped handle -> ErrWriteNotPermitted (standing_auth_scope_required).
	if _, err := h.RestateMonth(ctx, RestateMonthRequest{
		Month:            "2026-04",
		ExpectedRevision: "1",
		Reason:           "Unscoped standingAuth",
		StandingAuth: &StandingAuthContext{
			GrantID:                "grant-f4",
			ActorID:                "agent:closer",
			ExpectedSnapshotDigest: strings.Repeat("a", 64),
		},
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("unscoped standingAuth err = %v, want ErrWriteNotPermitted", err)
	}

	// 4. ApprovedBy on standing-auth scoped handle -> ErrWriteNotPermitted (cannot bypass scope!).
	scopedH, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:closer",
		EvalInstant: func() time.Time { return time.Date(2026, 6, 3, 15, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scopedH.RestateMonth(ctx, RestateMonthRequest{
		Month:            "2026-04",
		ExpectedRevision: "1",
		Reason:           "Scoped approvedBy bypass attempt",
		ApprovedBy:       []string{"entity-alex"},
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("scoped approvedBy err = %v, want ErrWriteNotPermitted", err)
	}

	// 5. Explicit approvedBy on unscoped handle succeeds!
	res, err := h.RestateMonth(ctx, RestateMonthRequest{
		Month:            "2026-04",
		ExpectedRevision: "1",
		Reason:           "Explicit human-approved restatement",
		ApprovedBy:       []string{"entity-alex"},
		AsOf:             "2026-06-03",
	})
	if err != nil {
		t.Fatalf("explicit approvedBy RestateMonth: %v", err)
	}
	if res.Target.Revision != "2" || res.Target.Payload.Restatement.AuthorizationMode != MonthlyCloseRestatementAuthExplicitApproval ||
		len(res.Target.Payload.Restatement.ApprovedBy) != 1 || res.Target.Payload.Restatement.ApprovedBy[0] != "entity-alex" ||
		res.StandingAuthUsage != nil {
		t.Fatalf("unexpected explicit approval result: %+v", res)
	}
}
