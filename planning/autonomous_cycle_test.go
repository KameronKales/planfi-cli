package planning

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func TestMonthlyCloseSummaryGroundedAndActionReasons(t *testing.T) {
	ctx := t.Context()
	h, _ := seedAutonomousCloseCaseF1Household(t, true, true, true)

	// 1. Validate request bounds (deadlineWindowDays 1..365, asOf/asOfInstant mutual exclusion).
	zeroDays := 0
	if _, err := h.MonthlyCloseSummary(ctx, MonthlyCloseSummaryRequest{
		Month:              "2026-05",
		AsOf:               "2026-06-02",
		DeadlineWindowDays: &zeroDays,
	}); err == nil {
		t.Fatal("expected deadlineWindowDays=0 to fail validation")
	}
	tooManyDays := 366
	if _, err := h.MonthlyCloseSummary(ctx, MonthlyCloseSummaryRequest{
		Month:              "2026-05",
		AsOf:               "2026-06-02",
		DeadlineWindowDays: &tooManyDays,
	}); err == nil {
		t.Fatal("expected deadlineWindowDays=366 to fail validation")
	}
	if _, err := h.MonthlyCloseSummary(ctx, MonthlyCloseSummaryRequest{
		Month:       "2026-05",
		AsOf:        "2026-06-02",
		AsOfInstant: "2026-06-02T04:00:00Z",
	}); err == nil {
		t.Fatal("expected mutually exclusive asOf and asOfInstant to fail validation")
	}

	// 2. Clean ready summary at 2026-06-02T04:00:00Z (2026-06-02 America/New_York):
	//    exact closingNetWorth = $98,765.44, closeSlo = on_track, actionRequired = false.
	//    Also verify regular monthly budget bills do NOT cause false overdue_critical_deadlines.
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "rent-monthly",
		Kind:      "expense",
		Name:      "Monthly Rent",
		Amount:    USDFromCents(2000_00),
		Frequency: "monthly",
		StartDate: "2026-05-01",
	}, ""); err != nil {
		t.Fatalf("SaveEntry rent: %v", err)
	}
	summaryClean, err := h.MonthlyCloseSummary(ctx, MonthlyCloseSummaryRequest{
		Month:       "2026-05",
		AsOfInstant: "2026-06-02T04:00:00Z",
	})
	if err != nil {
		t.Fatalf("MonthlyCloseSummary clean: %v", err)
	}
	if summaryClean.ResolvedAsOf != "2026-06-02" || summaryClean.ResolvedReportingTimezone != "America/New_York" {
		t.Fatalf("resolved date/tz = %s/%s, want 2026-06-02/America/New_York", summaryClean.ResolvedAsOf, summaryClean.ResolvedReportingTimezone)
	}
	if summaryClean.CloseStatus != MonthlyCloseStatusReady {
		t.Fatalf("closeStatus = %q, want ready", summaryClean.CloseStatus)
	}
	if summaryClean.CloseSLO == nil || summaryClean.CloseSLO.SLOStatus != MonthlyCloseSLOStatusOnTrack {
		t.Fatalf("closeSlo = %+v, want on_track", summaryClean.CloseSLO)
	}
	closingNW, ok := summaryClean.ClosingNetWorth.Value()
	if !ok || closingNW.Cents() != 98765_44 {
		t.Fatalf("closingNetWorth = (%v, %t), want $98,765.44", closingNW, ok)
	}
	if !summaryClean.NetWorthBridge.ReconciledToCent {
		t.Fatalf("netWorthBridge.ReconciledToCent = false")
	}
	if summaryClean.BudgetStatus.ClosingSource != "reconciled" {
		t.Fatalf("budgetStatus.ClosingSource = %q, want reconciled", summaryClean.BudgetStatus.ClosingSource)
	}
	if summaryClean.CompletenessSummary == nil || !summaryClean.CompletenessSummary.CloseReady {
		t.Fatalf("completenessSummary = %+v, want closeReady=true", summaryClean.CompletenessSummary)
	}
	if summaryClean.ActionRequired || len(summaryClean.ActionReasons) != 0 {
		t.Fatalf("clean summary actionRequired=%t reasons=%v, want false/empty", summaryClean.ActionRequired, summaryClean.ActionReasons)
	}
	if summaryClean.RestatementPreview != nil {
		t.Fatalf("expected nil restatementPreview on unclosed month, got %+v", summaryClean.RestatementPreview)
	}

	// 3. Trigger close_slo_escalated in isolation: asOf 2026-06-11 (> escalationDay 10)
	//    on unclosed month with fresh sync coverage -> exact actionReasons = [close_slo_escalated].
	for _, cov := range []RecordSyncCoverageRequest{
		{
			SourceID:       "src-f1-bank",
			Domain:         DataSourceDomainTransactions,
			TargetRef:      "bank:checking",
			Status:         SyncCoverageStatusComplete,
			CoveredFrom:    "2026-05-01",
			CoveredThrough: "2026-06-11",
			LastSyncedAt:   "2026-06-11T12:00:00Z",
			EffectiveAt:    "2026-06-11",
		},
		{
			SourceID:       "src-f1-bank",
			Domain:         DataSourceDomainTransactions,
			TargetRef:      "card:visa",
			Status:         SyncCoverageStatusComplete,
			CoveredFrom:    "2026-05-01",
			CoveredThrough: "2026-06-11",
			LastSyncedAt:   "2026-06-11T12:00:00Z",
			EffectiveAt:    "2026-06-11",
		},
		{
			SourceID:       "src-f1-brok",
			Domain:         DataSourceDomainHoldings,
			TargetRef:      "account:brok-1",
			Status:         SyncCoverageStatusComplete,
			CoveredFrom:    "2026-05-01",
			CoveredThrough: "2026-06-11",
			LastSyncedAt:   "2026-06-11T12:00:00Z",
			EffectiveAt:    "2026-06-11",
		},
	} {
		if _, err := h.RecordSyncCoverage(ctx, cov); err != nil {
			t.Fatalf("refresh SyncCoverage(%s): %v", cov.TargetRef, err)
		}
	}
	summaryEsc, err := h.MonthlyCloseSummary(ctx, MonthlyCloseSummaryRequest{
		Month: "2026-05",
		AsOf:  "2026-06-11",
	})
	if err != nil {
		t.Fatalf("MonthlyCloseSummary escalated: %v", err)
	}
	if !summaryEsc.ActionRequired || !slices.Equal(summaryEsc.ActionReasons, []string{MonthlyCloseActionCloseSLOEscalated}) {
		t.Fatalf("escalated summary actionRequired=%t reasons=%v, want [close_slo_escalated]", summaryEsc.ActionRequired, summaryEsc.ActionReasons)
	}

	// 4. Close month, then trigger open_blocking_exceptions, overdue_critical_deadlines,
	//    mandate_breach, and restatement_pending simultaneously and verify exact sorted reasons.
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month: "2026-05",
		AsOf:  "2026-06-02",
	}); err != nil {
		t.Fatalf("CloseMonth 2026-05: %v", err)
	}
	// Post late -$30.00 balance change on brokerage -> restatement_pending.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-1",
			Name:        "Primary Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-05-31",
			Balance:     KnownBalance(USDFromCents(87624_33)),
			Holdings: []InvestmentHolding{
				{
					Name:       "Vanguard Total Stock ETF",
					Symbol:     "VTI",
					Value:      USDFromCents(80000_00),
					AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
				},
				{
					Name:       "Settlement Cash",
					Value:      USDFromCents(7624_33),
					AssetClass: RebalancingHoldingsAssetClassKindCash,
				},
			},
		},
		Revision: "1",
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount drift: %v", err)
	}
	// Two open exceptions inserted out of alphabetical order -> deterministic sort check.
	for _, fp := range []string{"exc-z-late", "exc-a-first"} {
		if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
			EffectiveAt: "2026-06-01",
			Payload: ExceptionState{
				Fingerprint: fp,
				Status:      ExceptionStatusOpen,
				Note:        "Open blocking item " + fp,
				UpdatedBy:   "entity-alex",
			},
		}); err != nil {
			t.Fatalf("SaveExceptionState %s: %v", fp, err)
		}
	}
	// Expired document in [2026-05-01, 2026-06-05) -> overdue_critical_deadlines.
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		EffectiveAt: "2026-05-01",
		Payload: DocumentRef{
			ID:            "doc-poa-expired",
			Kind:          DocumentKindPOA,
			POAType:       POATypeFinancial,
			Title:         "Power of Attorney",
			URI:           "file:///vault/poa.pdf",
			SHA256:        strings.Repeat("b", 64),
			EffectiveDate: "2026-05-01",
			ExpiresOn:     "2026-05-20",
			LinkedRefs:    []AssetRef{"entity:entity-alex"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef expired: %v", err)
	}
	// Active HouseholdMandate in breach -> mandate_breach.
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		EffectiveAt: "2026-05-01",
		Payload: HouseholdMandate{
			CashReserveFloor:    USDFromCents(500000_00),
			CashReserveTarget:   USDFromCents(600000_00),
			MonthlyInvestTarget: USDFromCents(1500_00),
			AllocationTargets: []MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 4000, BandBps: 500},
			},
			MaxSingleStockBps:           2000,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder:            []string{"emergency_cash", "taxable_brokerage"},
			AlertMaterialityUSD:         USDFromCents(500_00),
			FamilyPriorities:            []string{"Maintain reserve"},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	summaryAll, err := h.MonthlyCloseSummary(ctx, MonthlyCloseSummaryRequest{
		Month: "2026-05",
		AsOf:  "2026-06-05",
	})
	if err != nil {
		t.Fatalf("MonthlyCloseSummary multi-reason: %v", err)
	}
	if !summaryAll.ActionRequired {
		t.Fatalf("expected actionRequired=true, got false")
	}
	wantReasons := []string{
		MonthlyCloseActionMandateBreach,
		MonthlyCloseActionOpenBlockingExceptions,
		MonthlyCloseActionOverdueCriticalDeadlines,
		MonthlyCloseActionRestatementPending,
	}
	if !slices.Equal(summaryAll.ActionReasons, wantReasons) {
		t.Fatalf("actionReasons = %v, want %v", summaryAll.ActionReasons, wantReasons)
	}
	if len(summaryAll.OpenExceptions) != 2 || summaryAll.OpenExceptions[0].Fingerprint != "exc-a-first" || summaryAll.OpenExceptions[1].Fingerprint != "exc-z-late" {
		t.Fatalf("openExceptions not deterministically sorted: %+v", summaryAll.OpenExceptions)
	}
	if summaryAll.RestatementPreview == nil || !summaryAll.RestatementPreview.NeedsRestatement {
		t.Fatalf("expected populated restatementPreview with needsRestatement=true, got %+v", summaryAll.RestatementPreview)
	}
	if summaryAll.CloseRevision != "1" || !summaryAll.ChangedSinceClose {
		t.Fatalf("closeRevision=%q changedSinceClose=%t, want 1/true", summaryAll.CloseRevision, summaryAll.ChangedSinceClose)
	}
}

func TestRunAutonomousCycleCaseF1SingleShotAndIdempotentRerun(t *testing.T) {
	ctx := t.Context()
	h, spy := seedAutonomousCloseCaseF1Household(t, true, true, true)

	// 1. Host 2026-06-02T01:30:00Z -> 2026-06-01 America/New_York -> not_yet_eligible, ZERO writes, calls == 1.
	var earlyCalls atomic.Int32
	scopedEarly, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID: "agent:closer",
		EvalInstant: func() time.Time {
			earlyCalls.Add(1)
			return time.Date(2026, 6, 2, 1, 30, 0, 0, time.UTC)
		},
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope early: %v", err)
	}
	spy.reset()
	earlyRes, err := scopedEarly.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-05",
		DryRun: false,
		StandingAuth: &StandingAuthContext{
			GrantID: "grant-f1",
			ActorID: "agent:closer",
		},
	})
	if err != nil {
		t.Fatalf("RunAutonomousCycle early: %v", err)
	}
	if earlyCalls.Load() != 1 {
		t.Fatalf("early EvalInstant calls = %d, want 1", earlyCalls.Load())
	}
	if earlyRes.ResolvedAsOf != "2026-06-01" || earlyRes.ResolvedReportingTimezone != "America/New_York" {
		t.Fatalf("early resolved = %s/%s, want 2026-06-01/America/New_York", earlyRes.ResolvedAsOf, earlyRes.ResolvedReportingTimezone)
	}
	if earlyRes.WritesPerformed || len(spy.snapshotWrites()) != 0 {
		t.Fatalf("early cycle wrote %d records (writesPerformed=%t), want 0", len(spy.snapshotWrites()), earlyRes.WritesPerformed)
	}
	if earlyRes.Summary.CloseSLO == nil || earlyRes.Summary.CloseSLO.SLOStatus != MonthlyCloseSLOStatusNotYetEligible {
		t.Fatalf("early slo = %+v, want not_yet_eligible", earlyRes.Summary.CloseSLO)
	}
	if earlyRes.ActionRequired {
		t.Fatalf("early actionRequired = true, want false (escalations=%+v reasons=%v)", earlyRes.Escalations, earlyRes.Summary.ActionReasons)
	}
	if earlyRes.TrustBoundaryNotice != StandingAuthorizationTrustBoundaryNotice {
		t.Fatalf("trustBoundaryNotice mismatch")
	}

	// 2. Host 2026-06-02T04:00:00Z -> 2026-06-02 America/New_York -> closes Rev 1 ($98,765.44), met, actionRequired=false, calls == 1.
	var closeCalls atomic.Int32
	scopedClose, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID: "agent:closer",
		EvalInstant: func() time.Time {
			closeCalls.Add(1)
			return time.Date(2026, 6, 2, 4, 0, 0, 0, time.UTC)
		},
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope close: %v", err)
	}
	spy.reset()
	closeRes, err := scopedClose.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-05",
		DryRun: false,
		StandingAuth: &StandingAuthContext{
			GrantID: "grant-f1",
			ActorID: "agent:closer",
		},
	})
	if err != nil {
		t.Fatalf("RunAutonomousCycle close: %v", err)
	}
	if closeCalls.Load() != 1 {
		t.Fatalf("close EvalInstant calls = %d, want 1", closeCalls.Load())
	}
	if !closeRes.WritesPerformed {
		t.Fatalf("expected writesPerformed=true on initial close")
	}
	if closeRes.TotalMaterialityConsumed.Cents() != 0 {
		t.Fatalf("totalMaterialityConsumed = %s, want $0.00", closeRes.TotalMaterialityConsumed)
	}
	if closeRes.Summary.CloseStatus != MonthlyCloseStatusClosed || closeRes.Summary.CloseRevision != "1" {
		t.Fatalf("summary closeStatus=%s rev=%s, want closed/1", closeRes.Summary.CloseStatus, closeRes.Summary.CloseRevision)
	}
	if closeRes.Summary.CloseSLO == nil || closeRes.Summary.CloseSLO.SLOStatus != MonthlyCloseSLOStatusMet {
		t.Fatalf("summary closeSlo = %+v, want met", closeRes.Summary.CloseSLO)
	}
	nw, ok := closeRes.Summary.ClosingNetWorth.Value()
	if !ok || nw.Cents() != 98765_44 {
		t.Fatalf("closingNetWorth = (%v, %t), want $98,765.44", nw, ok)
	}
	if closeRes.ActionRequired || len(closeRes.Escalations) != 0 {
		t.Fatalf("closeRes actionRequired=%t escalations=%+v, want false/empty", closeRes.ActionRequired, closeRes.Escalations)
	}
	if len(closeRes.Steps) != 5 || closeRes.Steps[3].Stage != AutonomousCycleStageCloseMonth || closeRes.Steps[3].Status != AutonomousCycleStepStatusExecuted {
		t.Fatalf("unexpected steps: %+v", closeRes.Steps)
	}
	if v := detectProhibitedStandingAuthWrites(spy.snapshotWrites()); len(v) > 0 {
		t.Fatalf("close cycle triggered prohibited writes: %v", v)
	}

	// 3. Clean idempotent re-run -> skipped_idempotent, ZERO writes, ZERO materiality, identical HouseholdState.Digest, calls == 1.
	beforeRerunState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary before rerun: %v", err)
	}
	closeCalls.Store(0)
	spy.reset()
	rerunRes, err := scopedClose.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-05",
		DryRun: false,
		StandingAuth: &StandingAuthContext{
			GrantID: "grant-f1",
			ActorID: "agent:closer",
		},
	})
	if err != nil {
		t.Fatalf("RunAutonomousCycle idempotent rerun: %v", err)
	}
	if closeCalls.Load() != 1 {
		t.Fatalf("rerun EvalInstant calls = %d, want 1", closeCalls.Load())
	}
	if rerunRes.WritesPerformed || len(spy.snapshotWrites()) != 0 {
		t.Fatalf("idempotent rerun wrote %d records (writesPerformed=%t), want 0", len(spy.snapshotWrites()), rerunRes.WritesPerformed)
	}
	if rerunRes.TotalMaterialityConsumed.Cents() != 0 {
		t.Fatalf("rerun totalMaterialityConsumed = %s, want $0.00", rerunRes.TotalMaterialityConsumed)
	}
	if rerunRes.Steps[1].Status != AutonomousCycleStepStatusSkippedIdempotent || rerunRes.Steps[3].Status != AutonomousCycleStepStatusSkippedIdempotent {
		t.Fatalf("expected skipped_idempotent for stages 2 & 4, got %+v", rerunRes.Steps)
	}
	afterRerunState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary after rerun: %v", err)
	}
	if beforeRerunState.Digest != afterRerunState.Digest {
		t.Fatalf("idempotent rerun mutated HouseholdState digest: %s -> %s", beforeRerunState.Digest, afterRerunState.Digest)
	}
}

func TestRunAutonomousCycleCaseF2Escalation(t *testing.T) {
	ctx := t.Context()
	// Missing May bank reconciliation -> blocks CloseMonth.
	h, _ := seedAutonomousCloseCaseF1Household(t, true, true, false)

	// On 2026-06-04: blocked by bank_reconciliation, sloStatus = on_track.
	scopedOnTrack, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:closer",
		EvalInstant: func() time.Time { return time.Date(2026, 6, 4, 15, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	resOnTrack, err := scopedOnTrack.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-05",
		DryRun: false,
		StandingAuth: &StandingAuthContext{
			GrantID: "grant-f1",
			ActorID: "agent:closer",
		},
	})
	if err != nil {
		t.Fatalf("RunAutonomousCycle on_track blocked: %v", err)
	}
	if resOnTrack.Summary.CloseStatus != MonthlyCloseStatusNeedsReconciliation {
		t.Fatalf("closeStatus = %s, want needs_reconciliation", resOnTrack.Summary.CloseStatus)
	}
	if resOnTrack.Summary.CloseSLO == nil || resOnTrack.Summary.CloseSLO.SLOStatus != MonthlyCloseSLOStatusOnTrack {
		t.Fatalf("closeSlo = %+v, want on_track", resOnTrack.Summary.CloseSLO)
	}
	if resOnTrack.Steps[3].Status != AutonomousCycleStepStatusBlocked {
		t.Fatalf("stage 4 status = %s, want blocked", resOnTrack.Steps[3].Status)
	}

	// On 2026-06-11: sloStatus = escalated, actionRequired = true, close_slo_escalated emitted.
	scopedEscalated, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:closer",
		EvalInstant: func() time.Time { return time.Date(2026, 6, 11, 15, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	resEsc, err := scopedEscalated.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-05",
		DryRun: false,
		StandingAuth: &StandingAuthContext{
			GrantID: "grant-f1",
			ActorID: "agent:closer",
		},
	})
	if err != nil {
		t.Fatalf("RunAutonomousCycle escalated: %v", err)
	}
	if resEsc.Summary.CloseSLO == nil || resEsc.Summary.CloseSLO.SLOStatus != MonthlyCloseSLOStatusEscalated {
		t.Fatalf("closeSlo = %+v, want escalated", resEsc.Summary.CloseSLO)
	}
	if !resEsc.ActionRequired || !slices.Contains(resEsc.Summary.ActionReasons, MonthlyCloseActionCloseSLOEscalated) {
		t.Fatalf("expected close_slo_escalated in actionReasons=%v (actionRequired=%t)", resEsc.Summary.ActionReasons, resEsc.ActionRequired)
	}
	hasSLOEscalation := false
	for _, e := range resEsc.Escalations {
		if e.Code == MonthlyCloseActionCloseSLOEscalated {
			hasSLOEscalation = true
		}
	}
	if !hasSLOEscalation {
		t.Fatalf("expected close_slo_escalated in escalations=%+v", resEsc.Escalations)
	}
}

func TestRunAutonomousCycleCaseF4RestatementAndMaterialityEscalation(t *testing.T) {
	ctx := t.Context()
	spy := newRecordingSpyStore(memory.New())
	h := &Household{db: spy}
	seedStandingAuthEntities(t, h)

	if _, err := h.SetOpeningCash(ctx, "2026-04-01", USDFromCents(60000_00), ""); err != nil {
		t.Fatal(err)
	}
	// Record May net cash savings of +$2,200.00 so NetWorthBridge reconciles with $0.00 unexplainedResidual.
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "may-paycheck",
		Kind:      "income",
		Name:      "May Payroll Savings",
		Amount:    USDFromCents(2200_00),
		Frequency: "once",
		StartDate: "2026-05-15",
	}, ""); err != nil {
		t.Fatal(err)
	}
	bmApr, err := h.ReconcileMonth(ctx, "2026-04", USDFromCents(60000_00), "")
	if err != nil {
		t.Fatal(err)
	}
	bmMay, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(62200_00), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{Month: "2026-04", AsOf: "2026-05-02"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{Month: "2026-05", AsOf: "2026-06-02"}); err != nil {
		t.Fatal(err)
	}

	// Capture Rev 1 raw bytes to prove byte-identical immutability after autonomous restatement.
	var aprRev1Raw, mayRev1Raw []byte
	if err := h.db.View(ctx, func(tx household.Reader) error {
		var rErr error
		aprRev1Raw, rErr = tx.Get(household.Key{Collection: monthlyCloseRevisionCollection, Parts: []string{"2026-04", storage.FormatRevisionKey(1)}})
		if rErr != nil {
			return rErr
		}
		mayRev1Raw, rErr = tx.Get(household.Key{Collection: monthlyCloseRevisionCollection, Parts: []string{"2026-05", storage.FormatRevisionKey(1)}})
		return rErr
	}); err != nil {
		t.Fatalf("read rev 1 raw bytes: %v", err)
	}

	// Grant with immaterial_restatement {single: $50.00, cumulative: $75.00}.
	if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: StandingAuthorization{
			ID:               "auth-restat-f4",
			Title:            "Immaterial Restatement",
			AuthorizedActors: []string{"agent:closer"},
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassImmaterialRestatement: {
					Single:     saUSDPtr(50_00),
					Cumulative: saUSDPtr(75_00),
				},
				StandingAuthClassMonthlyClose:                {},
				StandingAuthClassReconciliationExceptionSync: {},
			},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-12-31",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Late -$40.00 adjustment in April carrying forward into May ($59,960 / $62,160, bridge still +$2,200).
	bmApr2, err := h.ReconcileMonth(ctx, "2026-04", USDFromCents(59960_00), bmApr.Reconciliation.Revision)
	if err != nil {
		t.Fatal(err)
	}
	bmMay2, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(62160_00), bmMay.Reconciliation.Revision)
	if err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	scoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID: "agent:closer",
		EvalInstant: func() time.Time {
			calls.Add(1)
			return time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. dryRun: true previews restatement with ZERO writes.
	spy.reset()
	dryRes, err := scoped.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-04",
		DryRun: true,
		StandingAuth: &StandingAuthContext{
			GrantID: "auth-restat-f4",
			ActorID: "agent:closer",
		},
	})
	if err != nil {
		t.Fatalf("dryRun restatement cycle: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("dryRun EvalInstant calls = %d, want 1", calls.Load())
	}
	if dryRes.WritesPerformed || len(spy.snapshotWrites()) != 0 {
		t.Fatalf("dryRun wrote %d records, want 0", len(spy.snapshotWrites()))
	}
	if dryRes.Steps[3].Stage != AutonomousCycleStageRestateMonth || dryRes.Steps[3].Status != AutonomousCycleStepStatusDryRunPreview {
		t.Fatalf("dryRun stage 4 = %+v, want restate-month dry_run_preview", dryRes.Steps[3])
	}

	// 2. dryRun: false atomically restates 2026-04 -> Rev 2 and cascades 2026-05 -> Rev 2, consuming $40.00 once.
	calls.Store(0)
	spy.reset()
	res, err := scoped.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-04",
		DryRun: false,
		StandingAuth: &StandingAuthContext{
			GrantID: "auth-restat-f4",
			ActorID: "agent:closer",
		},
	})
	if err != nil {
		t.Fatalf("write restatement cycle: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("write EvalInstant calls = %d, want 1", calls.Load())
	}
	if !res.WritesPerformed || res.TotalMaterialityConsumed.Cents() != 40_00 {
		t.Fatalf("writesPerformed=%t materiality=%s, want true/$40.00", res.WritesPerformed, res.TotalMaterialityConsumed)
	}
	if res.Steps[3].Stage != AutonomousCycleStageRestateMonth || res.Steps[3].Status != AutonomousCycleStepStatusExecuted || res.Steps[3].CloseRevision != "2" || !slices.Equal(res.Steps[3].CascadedMonths, []string{"2026-05"}) {
		t.Fatalf("unexpected restate step receipt: %+v", res.Steps[3])
	}
	if res.Summary.CloseRevision != "2" || res.Summary.ChangedSinceClose || res.ActionRequired {
		t.Fatalf("post-restatement summary rev=%s changed=%t actionRequired=%t", res.Summary.CloseRevision, res.Summary.ChangedSinceClose, res.ActionRequired)
	}

	// Verify Rev 1 raw bytes byte-identical and May NetWorthBridge preserves +$2,200.00.
	if err := h.db.View(ctx, func(tx household.Reader) error {
		aprAfter, err := tx.Get(household.Key{Collection: monthlyCloseRevisionCollection, Parts: []string{"2026-04", storage.FormatRevisionKey(1)}})
		if err != nil {
			return err
		}
		mayAfter, err := tx.Get(household.Key{Collection: monthlyCloseRevisionCollection, Parts: []string{"2026-05", storage.FormatRevisionKey(1)}})
		if err != nil {
			return err
		}
		if !bytes.Equal(aprRev1Raw, aprAfter) || !bytes.Equal(mayRev1Raw, mayAfter) {
			t.Fatal("rev 1 bytes were mutated during autonomous restatement!")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	maySummary, err := h.MonthlyCloseSummary(ctx, MonthlyCloseSummaryRequest{Month: "2026-05", AsOf: "2026-06-05"})
	if err != nil {
		t.Fatal(err)
	}
	if maySummary.NetWorthBridge.KnownNetWorthChange.Cents() != 2200_00 || maySummary.NetWorthBridge.UnexplainedResidual.Cents() != 0 {
		t.Fatalf("May bridge after cascade: change=%s residual=%s, want +$2200.00 / $0.00", maySummary.NetWorthBridge.KnownNetWorthChange, maySummary.NetWorthBridge.UnexplainedResidual)
	}

	// 3. Subsequent $40.00 late change exceeds remaining $35.00 cumulative cap -> escalates with ZERO writes.
	if _, err := h.ReconcileMonth(ctx, "2026-04", USDFromCents(59920_00), bmApr2.Reconciliation.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(62120_00), bmMay2.Reconciliation.Revision); err != nil {
		t.Fatal(err)
	}
	spy.reset()
	escRes, err := scoped.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-04",
		DryRun: false,
		StandingAuth: &StandingAuthContext{
			GrantID: "auth-restat-f4",
			ActorID: "agent:closer",
		},
	})
	if err != nil {
		t.Fatalf("cumulative breach cycle: %v", err)
	}
	if escRes.WritesPerformed || len(spy.snapshotWrites()) != 0 {
		t.Fatalf("escalated restatement wrote %d records, want 0", len(spy.snapshotWrites()))
	}
	if escRes.Steps[3].Status != AutonomousCycleStepStatusEscalated || !slices.Contains(escRes.Steps[3].ReasonCodes, StandingAuthReasonExceedsCumulativeMateriality) {
		t.Fatalf("expected escalated with exceeds_cumulative_materiality, got %+v", escRes.Steps[3])
	}
}

func TestRunAutonomousCycleMidnightSingleSampleAndHardGuards(t *testing.T) {
	ctx := t.Context()
	h, spy := seedAutonomousCloseCaseF1Household(t, true, true, true)

	// 1. Unscoped dryRun: false fails closed (standing_auth_scope_required) with zero writes.
	spy.reset()
	if _, err := h.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-05",
		DryRun: false,
		StandingAuth: &StandingAuthContext{
			GrantID: "grant-f1",
			ActorID: "agent:closer",
		},
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("unscoped dryRun:false err = %v, want ErrWriteNotPermitted", err)
	}
	if len(spy.snapshotWrites()) != 0 {
		t.Fatalf("unscoped dryRun:false wrote %d records, want 0", len(spy.snapshotWrites()))
	}

	// 2. Midnight boundary single-sample test: clock returns 2026-06-30T23:59:59Z on call 1,
	//    2026-07-01T00:00:01Z on call 2; cycle MUST call EvalInstant exactly ONCE (calls == 1)
	//    and thread 2026-06-30 / 2026-06 consistently across all 5 stages.
	var midnightCalls atomic.Int32
	scopedMidnight, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID: "agent:closer",
		EvalInstant: func() time.Time {
			if midnightCalls.Add(1) == 1 {
				return time.Date(2026, 6, 30, 23, 59, 59, 0, time.UTC)
			}
			return time.Date(2026, 7, 1, 0, 0, 1, 0, time.UTC)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Update ClosePolicy to UTC so 2026-06-30T23:59:59Z maps to 2026-06-30 and 2026-07-01T00:00:01Z would cross month boundary.
	if _, err := h.SaveClosePolicy(ctx, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), SaveClosePolicyRequest{
		EffectiveAt:      "2026-06-01",
		ExpectedRevision: "1",
		Payload: ClosePolicy{
			ReportingTimezone:            "UTC",
			EarliestEligibleDay:          2,
			TargetCloseDay:               5,
			EscalationDay:                10,
			RequireFinancialCompleteness: true,
			AllowAuthorizedExceptions:    true,
			QuoteMaxAgeDays:              7,
		},
	}); err != nil {
		t.Fatal(err)
	}
	resMid, err := scopedMidnight.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-05",
		DryRun: false,
		StandingAuth: &StandingAuthContext{
			GrantID: "grant-f1",
			ActorID: "agent:closer",
		},
	})
	if err != nil {
		t.Fatalf("midnight cycle: %v", err)
	}
	if midnightCalls.Load() != 1 {
		t.Fatalf("midnight EvalInstant calls = %d, want 1", midnightCalls.Load())
	}
	if resMid.AuthEvalDate != "2026-06-30" || resMid.PeriodKey != "2026-06" || resMid.ResolvedAsOf != "2026-06-30" {
		t.Fatalf("midnight threaded clock = authEvalDate:%s periodKey:%s resolvedAsOf:%s, want 2026-06-30/2026-06/2026-06-30",
			resMid.AuthEvalDate, resMid.PeriodKey, resMid.ResolvedAsOf)
	}

	// 3. Actor mismatch & future asOf fail closed.
	if _, err := scopedMidnight.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-05",
		DryRun: false,
		StandingAuth: &StandingAuthContext{
			GrantID: "grant-f1",
			ActorID: "agent:impostor",
		},
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("actor mismatch err = %v, want ErrWriteNotPermitted", err)
	}
	scopedFutureCheck, _ := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:closer",
		EvalInstant: func() time.Time { return time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC) },
	})
	if _, err := scopedFutureCheck.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-05",
		DryRun: false,
		AsOf:   "2026-07-01",
		StandingAuth: &StandingAuthContext{
			GrantID: "grant-f1",
			ActorID: "agent:closer",
		},
	}); !errors.Is(err, ErrWriteNotPermitted) || !strings.Contains(err.Error(), StandingAuthReasonEvaluationDateExceedsHostClock) {
		t.Fatalf("future asOf err = %v, want evaluation_date_exceeds_host_clock", err)
	}

	// 4. Revoked grant fails closed even on already-closed month.
	if _, err := h.RevokeStandingAuthorization(ctx, RevokeStandingAuthorizationRequest{
		ID:               "grant-f1",
		ExpectedRevision: "1",
		EffectiveAt:      "2026-06-30",
		RevokedAt:        "2026-06-30T10:00:00Z",
		RevokedBy:        "entity-alex",
		RevocationReason: "end of quarter",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := scopedFutureCheck.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
		Month:  "2026-05",
		DryRun: false,
		StandingAuth: &StandingAuthContext{
			GrantID: "grant-f1",
			ActorID: "agent:closer",
		},
	}); !errors.Is(err, ErrWriteNotPermitted) || !strings.Contains(err.Error(), StandingAuthReasonGrantRevoked) {
		t.Fatalf("revoked grant rerun err = %v, want grant_revoked", err)
	}
}
