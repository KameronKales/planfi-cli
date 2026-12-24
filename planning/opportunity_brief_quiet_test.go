package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func saveQuietBriefMandate(t *testing.T, ctx context.Context, h *planning.Household, materiality planning.USD) {
	t.Helper()
	if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(0),
			CashReserveTarget:   planning.USDFromCents(20_000_00),
			MonthlyInvestTarget: planning.USDFromCents(1_000_00),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
			},
			MaxSingleStockBps:           1500,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder:            []string{planning.TaxPriorityEmergencyCash},
			AlertMaterialityUSD:         materiality,
			FamilyPriorities:            []string{},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}
}

func seedWorkedCaseF4Household(t *testing.T, ctx context.Context, h *planning.Household, snoozedUntil string) {
	t.Helper()
	saveQuietBriefMandate(t, ctx, h, usd(t, "500.00"))

	if _, err := h.SetOpeningCash(ctx, "2026-06-01", usd(t, "2199.99"), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	for _, e := range []planning.Entry{
		{ID: "utility", Name: "Utility Bill", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-10", Amount: usd(t, "100.00")},
		{ID: "insurance", Name: "Insurance Bill", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-12", Amount: usd(t, "100.00")},
		{ID: "rent", Name: "Rent Payment", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-20", Amount: usd(t, "920.00")},
	} {
		if _, err := h.SaveEntry(ctx, e, ""); err != nil {
			t.Fatalf("SaveEntry %s: %v", e.ID, err)
		}
	}

	// Postings:
	// - Utility Bill: $599.99 vs $100.00 scheduled -> +$499.99 variance (< $500.00 materiality).
	// - Insurance Bill: $600.00 vs $100.00 scheduled -> +$500.00 variance (== $500.00, NOT below materiality).
	// - Rent Payment: $920.00 exact match -> no bill variance; scheduled cash drops to -$120.00 on 2026-06-20 (overdraft).
	importBriefCSV(t, ctx, h, ""+
		"Date,Payee,Ref,Amount\n"+
		"2026-06-10,Utility Bill,u-1,-599.99\n"+
		"2026-06-12,Insurance Bill,i-1,-600.00\n"+
		"2026-06-20,Rent Payment,r-1,-920.00\n")

	if _, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
		EffectiveAt: "2026-06-15",
		Payload: planning.ExceptionState{
			Fingerprint:  "household_risk:umbrella_liability_gap",
			Status:       planning.ExceptionStatusSnoozed,
			SnoozedUntil: snoozedUntil,
			Note:         "Waiting for broker umbrella quote",
		},
	}); err != nil {
		t.Fatalf("SaveExceptionState: %v", err)
	}
}

func assertSectionCountInvariant(t *testing.T, res planning.OpportunityBriefResult) {
	t.Helper()
	assertBriefCanonicalSectionsAndNoNulls(t, res)
	totalSectionCount := 0
	actualBySection := make(map[string]int, len(res.Sections))
	for _, it := range res.Opportunities {
		actualBySection[it.Section]++
	}
	for _, sec := range res.Sections {
		if sec.OpportunityCount != actualBySection[sec.Section] {
			t.Fatalf("section %q opportunityCount = %d, want %d emitted items", sec.Section, sec.OpportunityCount, actualBySection[sec.Section])
		}
		totalSectionCount += sec.OpportunityCount
	}
	if totalSectionCount != len(res.Opportunities) {
		t.Fatalf("sum(section.opportunityCount) = %d, want len(opportunities) = %d", totalSectionCount, len(res.Opportunities))
	}
}

func TestOpportunityBriefQuietWorkedCaseF4(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()
		seedWorkedCaseF4Household(t, ctx, h, "2026-07-01")

		netWorth := usd(t, "1000000.00")
		baseReq := planning.OpportunityBriefRequest{
			AsOf: "2026-06-30",
			HouseholdRisk: &planning.HouseholdRiskBriefInput{
				NetWorthOverrideUSD: &netWorth,
			},
		}

		// 1. Default (quietMode omitted) and quietMode: false are 100% byte-identical to C5.
		defaultRes, err := h.OpportunityBrief(ctx, baseReq)
		if err != nil {
			t.Fatalf("default OpportunityBrief: %v", err)
		}
		assertSectionCountInvariant(t, defaultRes)
		if defaultRes.QuietSummary != nil {
			t.Fatalf("expected nil quietSummary when quietMode omitted, got %+v", defaultRes.QuietSummary)
		}
		if defaultRes.SuppressedOpportunities != nil {
			t.Fatalf("expected nil suppressedOpportunities when quietMode omitted, got %+v", defaultRes.SuppressedOpportunities)
		}
		if len(defaultRes.Opportunities) != 4 {
			t.Fatalf("default opportunities len = %d, want 4: %+v", len(defaultRes.Opportunities), defaultRes.Opportunities)
		}

		falseReq := baseReq
		falseReq.QuietMode = boolPtr(false)
		falseRes, err := h.OpportunityBrief(ctx, falseReq)
		if err != nil {
			t.Fatalf("quietMode=false OpportunityBrief: %v", err)
		}
		defaultRaw, err := json.Marshal(defaultRes)
		if err != nil {
			t.Fatal(err)
		}
		falseRaw, err := json.Marshal(falseRes)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(defaultRaw, falseRaw) {
			t.Fatalf("quietMode=false output differs from omitted:\nwant: %s\ngot:  %s", defaultRaw, falseRaw)
		}
		if bytes.Contains(defaultRaw, []byte(`"quietSummary"`)) || bytes.Contains(defaultRaw, []byte(`"suppressedOpportunities"`)) {
			t.Fatalf("expected quietSummary/suppressedOpportunities omitted from default JSON: %s", defaultRaw)
		}

		// Verify all 4 items and their exact IDs / materiality tags before filtering.
		wantDefaultIDs := []string{
			"cash_calendar:breach:2026-06-20",
			"bill_variance:changed:insurance:2026-06-12",
			"bill_variance:changed:utility:2026-06-10",
			"household_risk:umbrella_liability_gap",
		}
		gotDefaultIDs := make([]string, len(defaultRes.Opportunities))
		for i, it := range defaultRes.Opportunities {
			gotDefaultIDs[i] = it.ID
		}
		if !slices.Equal(gotDefaultIDs, wantDefaultIDs) {
			t.Fatalf("default opportunity IDs = %v, want %v", gotDefaultIDs, wantDefaultIDs)
		}
		if !defaultRes.Opportunities[0].BelowMateriality {
			t.Fatalf("expected $120 overdraft breach to be tagged belowMateriality=true")
		}
		if gap, ok := defaultRes.Opportunities[0].Metric.Value.Value(); !ok || gap.Cents() != 120_00 {
			t.Fatalf("overdraft peakGap = %+v, want $120.00", defaultRes.Opportunities[0].Metric.Value)
		}
		if defaultRes.Opportunities[1].BelowMateriality {
			t.Fatalf("expected $500.00 insurance variance NOT to be belowMateriality (strict < boundary)")
		}
		if !defaultRes.Opportunities[2].BelowMateriality {
			t.Fatalf("expected $499.99 utility variance to be belowMateriality=true")
		}

		// 2. quietMode: true (without includeSuppressed) on 2026-06-30.
		quietReq := baseReq
		quietReq.QuietMode = boolPtr(true)
		quietRes, err := h.OpportunityBrief(ctx, quietReq)
		if err != nil {
			t.Fatalf("quietMode=true OpportunityBrief: %v", err)
		}
		assertSectionCountInvariant(t, quietRes)
		if quietRes.SuppressedOpportunities != nil {
			t.Fatalf("expected suppressedOpportunities omitted when includeSuppressed is false, got %+v", quietRes.SuppressedOpportunities)
		}
		if quietRes.QuietSummary == nil {
			t.Fatalf("expected non-nil quietSummary when quietMode=true")
		}
		wantSummary := planning.OpportunityQuietModeSummary{
			Enabled:                 true,
			TotalBeforeFiltering:    4,
			RemainingCount:          2,
			SuppressedCount:         2,
			SuppressedBySnooze:      1,
			SuppressedByAcknowledge: 0,
			SuppressedByResolve:     0,
			SuppressedByMateriality: 1,
		}
		if quietRes.QuietSummary.MaterialityThresholdUSD == nil || quietRes.QuietSummary.MaterialityThresholdUSD.Cents() != 500_00 {
			t.Fatalf("materialityThresholdUsd = %+v, want $500.00", quietRes.QuietSummary.MaterialityThresholdUSD)
		}
		gotSummary := *quietRes.QuietSummary
		gotSummary.MaterialityThresholdUSD = nil
		if gotSummary != wantSummary {
			t.Fatalf("quietSummary = %+v, want %+v", gotSummary, wantSummary)
		}
		wantEmittedIDs := []string{
			"cash_calendar:breach:2026-06-20",
			"bill_variance:changed:insurance:2026-06-12",
		}
		gotEmittedIDs := make([]string, len(quietRes.Opportunities))
		for i, it := range quietRes.Opportunities {
			gotEmittedIDs[i] = it.ID
		}
		if !slices.Equal(gotEmittedIDs, wantEmittedIDs) {
			t.Fatalf("quiet emitted IDs = %v, want %v (cash overdraft MUST NOT be suppressed by materiality)", gotEmittedIDs, wantEmittedIDs)
		}

		// 3. quietMode: true + includeSuppressed: true on 2026-06-30.
		quietIncReq := baseReq
		quietIncReq.QuietMode = boolPtr(true)
		quietIncReq.IncludeSuppressed = boolPtr(true)
		quietIncRes, err := h.OpportunityBrief(ctx, quietIncReq)
		if err != nil {
			t.Fatalf("quietMode=true includeSuppressed=true OpportunityBrief: %v", err)
		}
		assertSectionCountInvariant(t, quietIncRes)
		if len(quietIncRes.SuppressedOpportunities) != 2 {
			t.Fatalf("suppressedOpportunities len = %d, want 2: %+v", len(quietIncRes.SuppressedOpportunities), quietIncRes.SuppressedOpportunities)
		}
		s0 := quietIncRes.SuppressedOpportunities[0]
		if s0.Item.ID != "bill_variance:changed:utility:2026-06-10" || s0.Reason != planning.OpportunitySuppressionReasonMateriality || s0.SnoozedUntil != "" || s0.ExceptionNote != "" {
			t.Fatalf("unexpected suppressed[0]: %+v", s0)
		}
		s1 := quietIncRes.SuppressedOpportunities[1]
		if s1.Item.ID != "household_risk:umbrella_liability_gap" || s1.Reason != planning.OpportunitySuppressionReasonSnoozed || s1.SnoozedUntil != "2026-07-01" || s1.ExceptionNote != "Waiting for broker umbrella quote" {
			t.Fatalf("unexpected suppressed[1]: %+v", s1)
		}

		// 4. Snooze wake-up on exact boundary asOf == snoozedUntil ("2026-07-01").
		wakeReq := quietIncReq
		wakeReq.AsOf = "2026-07-01"
		wakeRes, err := h.OpportunityBrief(ctx, wakeReq)
		if err != nil {
			t.Fatalf("wake-up OpportunityBrief on 2026-07-01: %v", err)
		}
		assertSectionCountInvariant(t, wakeRes)
		if wakeRes.QuietSummary == nil || wakeRes.QuietSummary.SuppressedBySnooze != 0 {
			t.Fatalf("expected suppressedBySnooze=0 on asOf==snoozedUntil (2026-07-01), got %+v", wakeRes.QuietSummary)
		}
		if sec := findBriefSection(t, wakeRes, "household_risk"); sec.OpportunityCount != 1 {
			t.Fatalf("household_risk opportunityCount on wake-up = %d, want 1", sec.OpportunityCount)
		}
		foundUmbrella := false
		for _, it := range wakeRes.Opportunities {
			if it.ID == "household_risk:umbrella_liability_gap" {
				foundUmbrella = true
			}
		}
		if !foundUmbrella {
			t.Fatalf("expected household_risk:umbrella_liability_gap to wake up on 2026-07-01; got %+v", wakeRes.Opportunities)
		}

		// 5. Same-month wake-up check (snoozedUntil: 2026-06-30, asOf 2026-06-29 vs 2026-06-30)
		// keeps all 4 June items active and flips remainingCount 2 -> 3.
		if _, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
			EffectiveAt:      "2026-06-16",
			ExpectedRevision: planning.Revision("1"),
			Payload: planning.ExceptionState{
				Fingerprint:  "household_risk:umbrella_liability_gap",
				Status:       planning.ExceptionStatusSnoozed,
				SnoozedUntil: "2026-06-30",
				Note:         "Recheck end of June",
			},
		}); err != nil {
			t.Fatalf("update snooze to 2026-06-30: %v", err)
		}
		beforeWakeReq := quietIncReq
		beforeWakeReq.AsOf = "2026-06-29"
		beforeWakeRes, err := h.OpportunityBrief(ctx, beforeWakeReq)
		if err != nil {
			t.Fatalf("beforeWake OpportunityBrief: %v", err)
		}
		assertSectionCountInvariant(t, beforeWakeRes)
		if beforeWakeRes.QuietSummary.TotalBeforeFiltering != 4 || beforeWakeRes.QuietSummary.RemainingCount != 2 || beforeWakeRes.QuietSummary.SuppressedBySnooze != 1 {
			t.Fatalf("2026-06-29 quietSummary = %+v, want total=4 remaining=2 snooze=1", beforeWakeRes.QuietSummary)
		}

		onWakeRes, err := h.OpportunityBrief(ctx, quietIncReq) // asOf: 2026-06-30 == snoozedUntil
		if err != nil {
			t.Fatalf("onWake OpportunityBrief: %v", err)
		}
		assertSectionCountInvariant(t, onWakeRes)
		if onWakeRes.QuietSummary.TotalBeforeFiltering != 4 || onWakeRes.QuietSummary.RemainingCount != 3 || onWakeRes.QuietSummary.SuppressedCount != 1 || onWakeRes.QuietSummary.SuppressedBySnooze != 0 || onWakeRes.QuietSummary.SuppressedByMateriality != 1 {
			t.Fatalf("2026-06-30 wake quietSummary = %+v, want total=4 remaining=3 suppressed=1 snooze=0 materiality=1", onWakeRes.QuietSummary)
		}
		if len(onWakeRes.SuppressedOpportunities) != 1 || onWakeRes.SuppressedOpportunities[0].Item.ID != "bill_variance:changed:utility:2026-06-10" {
			t.Fatalf("expected only utility bill suppressed on wake-up, got %+v", onWakeRes.SuppressedOpportunities)
		}
	})
}

func TestOpportunityBriefQuietPrecedenceOverdraftAndSafety(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()
		saveQuietBriefMandate(t, ctx, h, usd(t, "500.00"))

		if _, err := h.SetOpeningCash(ctx, "2026-06-01", usd(t, "1920.00"), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		for _, e := range []planning.Entry{
			// Utility: +$200.00 variance (below materiality, will be resolved -> exception_resolved wins over below_materiality).
			{ID: "util-res", Name: "Utility Resolved", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-05", Amount: usd(t, "100.00")},
			// Cable: -$250.00 variance (negative below materiality, will be acknowledged -> exception_acknowledged wins).
			{ID: "cable-ack", Name: "Cable Ack", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-06", Amount: usd(t, "300.00")},
			// Phone: +$150.00 variance (below materiality, expired snooze -> falls through to below_materiality, no note/snoozedUntil).
			{ID: "phone-exp", Name: "Phone Expired", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-07", Amount: usd(t, "100.00")},
			// Water: +$120.00 variance (below materiality, status=open with note -> falls through to below_materiality, no note).
			{ID: "water-open", Name: "Water Open", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-08", Amount: usd(t, "100.00")},
			// Tax: -$500.00 variance (exact negative boundary abs(-500.00)==500.00 -> NOT below materiality; status=open -> emitted).
			{ID: "tax-neg", Name: "Tax Exact Neg", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-09", Amount: usd(t, "600.00")},
			// Overdraft on 2026-06-20: opening $1000 - ($100+$300+$100+$100+$600) = -$200.00 on 2026-06-09!
		} {
			if _, err := h.SaveEntry(ctx, e, ""); err != nil {
				t.Fatalf("SaveEntry %s: %v", e.ID, err)
			}
		}

		importBriefCSV(t, ctx, h, ""+
			"Date,Payee,Ref,Amount\n"+
			"2026-06-05,Utility Resolved,p-1,-300.00\n"+
			"2026-06-06,Cable Ack,p-2,-50.00\n"+
			"2026-06-07,Phone Expired,p-3,-250.00\n"+
			"2026-06-08,Water Open,p-4,-220.00\n"+
			"2026-06-09,Tax Exact Neg,p-5,-100.00\n")

		// Save ExceptionStates for precedence testing.
		exceptions := []planning.ExceptionState{
			{
				Fingerprint: "bill_variance:changed:util-res:2026-06-05",
				Status:      planning.ExceptionStatusResolved,
				Note:        "Rebilled and credited",
			},
			{
				Fingerprint: "bill_variance:changed:cable-ack:2026-06-06",
				Status:      planning.ExceptionStatusAcknowledged,
				Note:        "Promo discount applied",
			},
			{
				Fingerprint:  "bill_variance:changed:phone-exp:2026-06-07",
				Status:       planning.ExceptionStatusSnoozed,
				SnoozedUntil: "2026-06-15",
				Note:         "Old snooze note should not leak into below_materiality",
			},
			{
				Fingerprint: "bill_variance:changed:water-open:2026-06-08",
				Status:      planning.ExceptionStatusOpen,
				Note:        "Open note should not leak into below_materiality",
			},
			{
				Fingerprint: "bill_variance:changed:tax-neg:2026-06-09",
				Status:      planning.ExceptionStatusOpen,
				Note:        "Still investigating",
			},
			{
				Fingerprint:  "household_risk:umbrella_liability_gap",
				Status:       planning.ExceptionStatusSnoozed,
				SnoozedUntil: "2026-08-01",
				Note:         "Umbrella renewal pending",
			},
		}
		for _, ex := range exceptions {
			if _, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
				EffectiveAt: "2026-06-10",
				Payload:     ex,
			}); err != nil {
				t.Fatalf("SaveExceptionState %s: %v", ex.Fingerprint, err)
			}
		}

		// Also include an unknown-metric debt_payoff:avalanche item (baseline doesn't pay off)
		// to verify unknown Metric.Value NEVER triggers below_materiality even under a high threshold.
		netWorth := usd(t, "1000000.00")
		req := planning.OpportunityBriefRequest{
			AsOf:              "2026-06-20",
			QuietMode:         boolPtr(true),
			IncludeSuppressed: boolPtr(true),
			HouseholdRisk: &planning.HouseholdRiskBriefInput{
				NetWorthOverrideUSD: &netWorth,
			},
			DebtPayoff: &planning.DebtPayoffBriefInput{
				ExtraMonthlyPayment: usd(t, "500.00"),
				InlineLoans: []planning.InlineDebtPayoffLoan{
					{
						ID:         "card-neg-amort",
						Balance:    usd(t, "10000.00"),
						APR:        0.24,
						MinPayment: usd(t, "100.00"),
					},
				},
			},
		}

		res, err := h.OpportunityBrief(ctx, req)
		if err != nil {
			t.Fatalf("OpportunityBrief: %v", err)
		}
		assertSectionCountInvariant(t, res)

		// Expected emitted (3):
		// 1. cash_calendar:breach:2026-06-09 (overdraft -$200.00 < $500.00 materiality -> NOT suppressed!)
		// 2. bill_variance:changed:tax-neg:2026-06-09 (-$500.00 exact boundary + open exception -> emitted!)
		// 3. debt_payoff:avalanche (Metric.Value unknown -> NEVER below_materiality -> emitted!)
		wantEmitted := []string{
			"cash_calendar:breach:2026-06-09",
			"bill_variance:changed:tax-neg:2026-06-09",
			"debt_payoff:avalanche",
		}
		gotEmitted := make([]string, len(res.Opportunities))
		for i, it := range res.Opportunities {
			gotEmitted[i] = it.ID
		}
		if !slices.Equal(gotEmitted, wantEmitted) {
			t.Fatalf("emitted IDs = %v, want %v", gotEmitted, wantEmitted)
		}
		if _, known := res.Opportunities[2].Metric.Value.Value(); known {
			t.Fatalf("expected debt_payoff:avalanche metric value to be unknown")
		}
		if res.Opportunities[2].BelowMateriality {
			t.Fatalf("unknown metric value must never set belowMateriality=true")
		}

		// Verify summary counts (5 suppressed: 1 resolve, 1 ack, 1 snooze, 2 materiality).
		s := res.QuietSummary
		if s == nil || s.TotalBeforeFiltering != 8 || s.RemainingCount != 3 || s.SuppressedCount != 5 ||
			s.SuppressedByResolve != 1 || s.SuppressedByAcknowledge != 1 || s.SuppressedBySnooze != 1 || s.SuppressedByMateriality != 2 {
			t.Fatalf("unexpected quietSummary: %+v", s)
		}

		// Verify every suppressed item reason, snoozedUntil, and note isolation.
		supByID := make(map[string]planning.SuppressedOpportunityItem, len(res.SuppressedOpportunities))
		for _, sup := range res.SuppressedOpportunities {
			supByID[sup.Item.ID] = sup
		}
		if got := supByID["bill_variance:changed:util-res:2026-06-05"]; got.Reason != planning.OpportunitySuppressionReasonResolved || got.ExceptionNote != "Rebilled and credited" || got.SnoozedUntil != "" {
			t.Fatalf("util-res suppression = %+v", got)
		}
		if got := supByID["bill_variance:changed:cable-ack:2026-06-06"]; got.Reason != planning.OpportunitySuppressionReasonAcknowledged || got.ExceptionNote != "Promo discount applied" || got.SnoozedUntil != "" {
			t.Fatalf("cable-ack suppression = %+v", got)
		}
		if got := supByID["bill_variance:changed:phone-exp:2026-06-07"]; got.Reason != planning.OpportunitySuppressionReasonMateriality || got.ExceptionNote != "" || got.SnoozedUntil != "" {
			t.Fatalf("phone-exp expired snooze fallthrough = %+v", got)
		}
		if got := supByID["bill_variance:changed:water-open:2026-06-08"]; got.Reason != planning.OpportunitySuppressionReasonMateriality || got.ExceptionNote != "" || got.SnoozedUntil != "" {
			t.Fatalf("water-open fallthrough = %+v", got)
		}
		if got := supByID["household_risk:umbrella_liability_gap"]; got.Reason != planning.OpportunitySuppressionReasonSnoozed || got.SnoozedUntil != "2026-08-01" || got.ExceptionNote != "Umbrella renewal pending" {
			t.Fatalf("umbrella snooze = %+v", got)
		}

		// Explicitly acknowledging the cash overdraft DOES suppress it.
		if _, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
			EffectiveAt: "2026-06-20",
			Payload: planning.ExceptionState{
				Fingerprint: "cash_calendar:breach:2026-06-09",
				Status:      planning.ExceptionStatusAcknowledged,
				Note:        "Transfer from savings already scheduled",
			},
		}); err != nil {
			t.Fatalf("acknowledge overdraft: %v", err)
		}
		resAckOverdraft, err := h.OpportunityBrief(ctx, req)
		if err != nil {
			t.Fatalf("OpportunityBrief after ack overdraft: %v", err)
		}
		assertSectionCountInvariant(t, resAckOverdraft)
		if resAckOverdraft.QuietSummary.RemainingCount != 2 || resAckOverdraft.QuietSummary.SuppressedByAcknowledge != 2 {
			t.Fatalf("expected overdraft acknowledged suppression, got %+v", resAckOverdraft.QuietSummary)
		}
		if sec := findBriefSection(t, resAckOverdraft, "cash_calendar"); sec.OpportunityCount != 0 {
			t.Fatalf("cash_calendar opportunityCount after explicit ack = %d, want 0", sec.OpportunityCount)
		}

		// Archiving an ExceptionState stops suppressing immediately.
		if _, err := h.ArchiveExceptionState(ctx, planning.ArchiveExceptionStateRequest{
			Fingerprint:      "cash_calendar:breach:2026-06-09",
			EffectiveAt:      "2026-06-20",
			ExpectedRevision: planning.Revision("1"),
		}); err != nil {
			t.Fatalf("ArchiveExceptionState: %v", err)
		}
		resAfterArchive, err := h.OpportunityBrief(ctx, req)
		if err != nil {
			t.Fatalf("OpportunityBrief after archive: %v", err)
		}
		assertSectionCountInvariant(t, resAfterArchive)
		if resAfterArchive.QuietSummary.RemainingCount != 3 || resAfterArchive.QuietSummary.SuppressedByAcknowledge != 1 {
			t.Fatalf("archived ExceptionState should no longer suppress overdraft: %+v", resAfterArchive.QuietSummary)
		}
	})
}

func TestOpportunityBriefQuietNoMaterialityAndExplicitOverride(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", usd(t, "5000.00"), ""); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID: "small-bill", Name: "Small Bill", Kind: planning.Expense, Frequency: planning.Once,
			StartDate: "2026-06-10", Amount: usd(t, "100.00"),
		}, ""); err != nil {
			t.Fatal(err)
		}
		importBriefCSV(t, ctx, h, "Date,Payee,Ref,Amount\n2026-06-10,Small Bill,s-1,-125.00\n")

		// No mandate and no explicit alertMaterialityUsd -> materialityThresholdUsd omitted in quietSummary.
		resNoThresh, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:              "2026-06-15",
			QuietMode:         boolPtr(true),
			IncludeSuppressed: boolPtr(true),
		})
		if err != nil {
			t.Fatalf("OpportunityBrief without threshold: %v", err)
		}
		assertSectionCountInvariant(t, resNoThresh)
		if resNoThresh.QuietSummary == nil || resNoThresh.QuietSummary.MaterialityThresholdUSD != nil {
			t.Fatalf("expected nil materialityThresholdUsd when no mandate/override, got %+v", resNoThresh.QuietSummary)
		}
		if resNoThresh.QuietSummary.RemainingCount != 1 || resNoThresh.QuietSummary.SuppressedCount != 0 {
			t.Fatalf("unexpected counts without threshold: %+v", resNoThresh.QuietSummary)
		}
		rawNoThresh, err := json.Marshal(resNoThresh)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(rawNoThresh, []byte(`"materialityThresholdUsd"`)) {
			t.Fatalf("expected materialityThresholdUsd omitted from JSON: %s", rawNoThresh)
		}
		if bytes.Contains(rawNoThresh, []byte(`"suppressedOpportunities"`)) {
			t.Fatalf("expected empty suppressedOpportunities omitted from JSON: %s", rawNoThresh)
		}

		// Explicit alertMaterialityUsd: $50.00 suppresses the $25.00 variance and reports threshold in quietSummary.
		thresh := usd(t, "50.00")
		resWithThresh, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:                "2026-06-15",
			AlertMaterialityUSD: &thresh,
			QuietMode:           boolPtr(true),
			IncludeSuppressed:   boolPtr(true),
		})
		if err != nil {
			t.Fatalf("OpportunityBrief with explicit threshold: %v", err)
		}
		assertSectionCountInvariant(t, resWithThresh)
		if resWithThresh.QuietSummary.MaterialityThresholdUSD == nil || resWithThresh.QuietSummary.MaterialityThresholdUSD.Cents() != 50_00 {
			t.Fatalf("expected materialityThresholdUsd=$50.00, got %+v", resWithThresh.QuietSummary.MaterialityThresholdUSD)
		}
		if resWithThresh.QuietSummary.RemainingCount != 0 || resWithThresh.QuietSummary.SuppressedByMateriality != 1 {
			t.Fatalf("expected $25 variance suppressed by $50 threshold: %+v", resWithThresh.QuietSummary)
		}
	})
}

func TestOpportunityBriefQuietValidationAndFailClosed(t *testing.T) {
	st := memory.New()
	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()

	// 1. includeSuppressed: true without quietMode fails closed with ErrInvalidInput at /includeSuppressed.
	for _, tc := range []struct {
		name string
		req  planning.OpportunityBriefRequest
	}{
		{
			name: "quietMode_omitted",
			req:  planning.OpportunityBriefRequest{AsOf: "2026-06-30", IncludeSuppressed: boolPtr(true)},
		},
		{
			name: "quietMode_false",
			req:  planning.OpportunityBriefRequest{AsOf: "2026-06-30", QuietMode: boolPtr(false), IncludeSuppressed: boolPtr(true)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.OpportunityBrief(ctx, tc.req)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			ptr, ok := contractjson.Pointer(err)
			if !ok || ptr != "/includeSuppressed" {
				t.Fatalf("pointer = (%q, %v), want (/includeSuppressed, true)", ptr, ok)
			}
		})
	}

	// 2. includeSuppressed: false without quietMode or with quietMode: false succeeds identically to default.
	defRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-30"})
	if err != nil {
		t.Fatal(err)
	}
	incFalseRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-30", IncludeSuppressed: boolPtr(false)})
	if err != nil {
		t.Fatalf("includeSuppressed=false without quietMode should succeed: %v", err)
	}
	defRaw, _ := json.Marshal(defRes)
	incFalseRaw, _ := json.Marshal(incFalseRes)
	if !bytes.Equal(defRaw, incFalseRaw) {
		t.Fatalf("includeSuppressed=false output differed from default")
	}

	// 3. Strict JSON decoding rejects explicit null for quietMode or includeSuppressed.
	for _, raw := range []string{
		`{"asOf":"2026-06-30","quietMode":null}`,
		`{"asOf":"2026-06-30","includeSuppressed":null}`,
	} {
		var req planning.OpportunityBriefRequest
		if err := json.Unmarshal([]byte(raw), &req); err == nil {
			t.Fatalf("expected UnmarshalJSON to reject %s", raw)
		}
	}

	// 4. Future ExceptionState schemaVersion fails closed when quietMode=true,
	// while default quietMode=false stays unaffected.
	futureEnvelope := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T00:00:00Z","payload":{"fingerprint":"household_risk:umbrella_liability_gap","status":"resolved"}}`
	futureRecord, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnvelope})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(ctx, func(tx household.Writer) error {
		return tx.Put(storage.K("exceptionstate", "household_risk:umbrella_liability_gap"), futureRecord)
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-30"}); err != nil {
		t.Fatalf("default OpportunityBrief should not fail on untouched exceptionstate row: %v", err)
	}
	if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-30", QuietMode: boolPtr(true)}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("quietMode=true on future exceptionstate schemaVersion err = %v, want ErrUnsupportedSchemaVersion", err)
	}
}

func TestOpportunityBriefGoalFeasibilityQuietModeAndExceptions(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	usd := func(s string) planning.USD {
		v, err := planning.ParseUSD(s)
		if err != nil {
			t.Fatalf("ParseUSD(%q): %v", s, err)
		}
		return v
	}
	usdPtr := func(s string) *planning.USD {
		v := usd(s)
		return &v
	}
	boolPtr := func(v bool) *bool { return &v }

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-01-01",
		Payload:     planning.HouseholdEntity{ID: "pat", Kind: planning.HouseholdEntityPerson, DisplayName: "Pat"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", usd("10000.00"), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "brok-joint",
			Name:        "Joint Brokerage",
			Owners:      []string{"Pat"},
			Institution: "Example",
			Kind:        "brokerage",
			AsOf:        "2026-06-30",
			Balance:     planning.KnownBalance(usd("10000.00")),
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Goal 1 (small shortfall: target $10,100 vs $10,000 balance at 0% return -> $100.00 shortfall, below $500 materiality).
	// Goal 2 (large shortfall: target $20,000 vs 50% of $10,000 capped to 0% remaining -> $20,000 shortfall, above $500 materiality).
	// Combined allocationBps = 10000 + 5000 = 15000 -> overallocated_funding_source conflict.
	// Stale baseline assumptions (2025-10-01 -> stale_assumptions:default).
	zeroBps := 0
	for _, g := range []planning.HouseholdGoal{
		{
			ID:                "goal-small",
			Name:              "Small Reserve Top-up",
			Category:          planning.GoalCategoryEmergencyReserve,
			Status:            planning.GoalStatusActive,
			Priority:          planning.GoalPriorityEssential,
			PriorityRank:      1,
			Cadence:           planning.GoalCadenceOneTime,
			TargetAmount:      planning.KnownBalance(usd("10100.00")),
			TargetAmountBasis: planning.GoalTargetBasisNominal,
			TargetDate:        "2026-07-30",
			Flexibility:       planning.GoalFlexibility{AmountFlexibility: planning.GoalAmountFlexibilityFixed, TimingFlexibility: planning.GoalTimingFlexibilityFixed},
			OwnerEntityIDs:    []string{"pat"},
			FundingSources: []planning.GoalFundingSource{{
				SourceKind:              planning.GoalFundingSourceInvestmentAccount,
				SourceRef:               "brok-joint",
				AllocationBps:           10000,
				ExpectedAnnualReturnBps: &zeroBps,
			}},
		},
		{
			ID:                "goal-large",
			Name:              "House Remodel",
			Category:          planning.GoalCategoryHomePurchase,
			Status:            planning.GoalStatusActive,
			Priority:          planning.GoalPriorityImportant,
			PriorityRank:      1,
			Cadence:           planning.GoalCadenceOneTime,
			TargetAmount:      planning.KnownBalance(usd("20000.00")),
			TargetAmountBasis: planning.GoalTargetBasisNominal,
			TargetDate:        "2026-07-30",
			Flexibility:       planning.GoalFlexibility{AmountFlexibility: planning.GoalAmountFlexibilityFixed, TimingFlexibility: planning.GoalTimingFlexibilityFixed},
			OwnerEntityIDs:    []string{"pat"},
			FundingSources: []planning.GoalFundingSource{{
				SourceKind:              planning.GoalFundingSourceInvestmentAccount,
				SourceRef:               "brok-joint",
				AllocationBps:           5000,
				ExpectedAnnualReturnBps: &zeroBps,
			}},
		},
	} {
		if _, err := h.SaveHouseholdGoal(ctx, planning.SaveHouseholdGoalRequest{EffectiveAt: "2026-01-01", Payload: g}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.SaveBaselinePlan(ctx, planning.SaveBaselinePlanRequest{
		EffectiveAt: "2025-10-01",
		Payload: planning.BaselineFinancialPlan{
			ID:     planning.BaselinePlanDefaultID,
			Name:   "Baseline Plan",
			Status: planning.BaselinePlanStatusActive,
			Bindings: planning.BaselineObservationBindings{
				BudgetCashMode:                  planning.BaselineBudgetCashModeLive,
				BindAllActiveInvestmentAccounts: true,
				BindAllActiveGoals:              true,
				IncomeSource:                    planning.BaselineCashFlowSourceAssumptionOnly,
				ExpenseSource:                   planning.BaselineCashFlowSourceAssumptionOnly,
			},
			Assumptions: planning.BaselinePlanAssumptions{
				AssumptionsReviewedAt:         "2025-10-01",
				MaxAssumptionAgeDays:          180,
				HorizonMonths:                 60,
				ExpectedReturnsBps:            planning.BaselineReturnAssumptions{TaxableBrokerageBps: &zeroBps},
				AssumedMonthlySavingsCapacity: usdPtr("50000.00"),
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Register C6 ExceptionStates covering all 3 deterministic goal_feasibility ID patterns.
	fpLarge := "goal_feasibility:shortfall:goal-large"
	fpConflict := "goal_feasibility:conflict:overallocated_funding_source:investment_account:brok-joint"
	fpStale := "goal_feasibility:stale_assumptions:default"
	for _, ex := range []planning.ExceptionState{
		{Fingerprint: fpLarge, Status: planning.ExceptionStatusSnoozed, SnoozedUntil: "2026-07-01", Note: "Defer remodel until bonus"},
		{Fingerprint: fpConflict, Status: planning.ExceptionStatusAcknowledged, Note: "Intentional shared pool"},
		{Fingerprint: fpStale, Status: planning.ExceptionStatusResolved, Note: "Annual review scheduled"},
	} {
		if _, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{EffectiveAt: "2026-06-15", Payload: ex}); err != nil {
			t.Fatalf("SaveExceptionState(%s): %v", ex.Fingerprint, err)
		}
	}

	// 1. Default (quietMode=false) with alertMaterialityUsd=$500.00: all 4 goal_feasibility items remain visible,
	// and goal-small ($100.00 shortfall) is tagged belowMateriality=true.
	unfiltered, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
		AsOf:                "2026-06-30",
		AlertMaterialityUSD: usdPtr("500.00"),
	})
	if err != nil {
		t.Fatalf("OpportunityBrief(unfiltered): %v", err)
	}
	if unfiltered.Sections[12].OpportunityCount != 4 {
		t.Fatalf("unfiltered goal_feasibility count = %d, want 4", unfiltered.Sections[12].OpportunityCount)
	}
	var sawSmallBelow bool
	for _, opp := range unfiltered.Opportunities {
		if opp.ID == "goal_feasibility:shortfall:goal-small" {
			sawSmallBelow = opp.BelowMateriality
		}
	}
	if !sawSmallBelow {
		t.Fatal("expected goal-small ($100.00 < $500.00) tagged belowMateriality=true")
	}

	// 2. Quiet mode on 2026-06-30 (< snoozedUntil 2026-07-01): all 4 goal_feasibility items are suppressed
	// (1 below_materiality, 1 snoozed, 1 acknowledged, 1 resolved).
	quietRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
		AsOf:                "2026-06-30",
		AlertMaterialityUSD: usdPtr("500.00"),
		QuietMode:           boolPtr(true),
		IncludeSuppressed:   boolPtr(true),
	})
	if err != nil {
		t.Fatalf("OpportunityBrief(quiet): %v", err)
	}
	if quietRes.Sections[12].OpportunityCount != 0 {
		t.Fatalf("quiet goal_feasibility count = %d, want 0", quietRes.Sections[12].OpportunityCount)
	}
	supByID := map[string]planning.OpportunitySuppressionReason{}
	for _, s := range quietRes.SuppressedOpportunities {
		supByID[s.Item.ID] = s.Reason
	}
	if supByID["goal_feasibility:shortfall:goal-small"] != planning.OpportunitySuppressionReasonMateriality ||
		supByID[fpLarge] != planning.OpportunitySuppressionReasonSnoozed ||
		supByID[fpConflict] != planning.OpportunitySuppressionReasonAcknowledged ||
		supByID[fpStale] != planning.OpportunitySuppressionReasonResolved {
		t.Fatalf("unexpected suppression reasons for goal_feasibility items: %+v", supByID)
	}

	// 3. On 2026-07-01 (asOf >= snoozedUntil), snoozed goal-large automatically wakes up!
	wakeRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
		AsOf:                "2026-07-01",
		AlertMaterialityUSD: usdPtr("500.00"),
		QuietMode:           boolPtr(true),
		IncludeSuppressed:   boolPtr(true),
	})
	if err != nil {
		t.Fatalf("OpportunityBrief(wake): %v", err)
	}
	if wakeRes.Sections[12].OpportunityCount != 1 {
		t.Fatalf("wake goal_feasibility count = %d, want 1", wakeRes.Sections[12].OpportunityCount)
	}
	var wokeLarge bool
	for _, opp := range wakeRes.Opportunities {
		if opp.ID == fpLarge {
			wokeLarge = true
		}
	}
	if !wokeLarge {
		t.Fatalf("expected %q to wake up on 2026-07-01, got %+v", fpLarge, wakeRes.Opportunities)
	}
}
