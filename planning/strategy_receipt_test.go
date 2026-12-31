package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
)

func boolPtr(v bool) *bool { return &v }

func flipLastHexChar(s string) string {
	if len(s) == 0 {
		return s
	}
	last := s[len(s)-1]
	replacement := byte('0')
	if last == '0' {
		replacement = '1'
	}
	return s[:len(s)-1] + string(replacement)
}

func seedWorkedCase5Household(t *testing.T, h *Household) (actDebt, act529, actHSA CandidateFinancialAction, s1, s2 CompositeStrategy) {
	t.Helper()
	ctx := t.Context()

	// Worked Case 1 / Worked Case 5 setup:
	// Opening cash $25,000.00 on 2026-06-15 with $2,000.00 bill on 2026-06-25
	// -> troughCash $23,000.00; mandate floor $15,000.00, target $20,000.00
	// -> deployableCash $8,000.00.
	if _, err := h.SetOpeningCash(ctx, "2026-06-15", USDFromCents(2_500_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "june-bill",
		Name:      "Scheduled June Bill",
		Kind:      Expense,
		Frequency: Once,
		StartDate: "2026-06-25",
		Amount:    USDFromCents(200_000),
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		EffectiveAt: "2026-01-01",
		Payload: HouseholdMandate{
			CashReserveFloor:            USDFromCents(1_500_000),
			CashReserveTarget:           USDFromCents(2_000_000),
			MonthlyInvestTarget:         USDFromCents(100_000),
			AllocationTargets:           []MandateAllocationTarget{{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500}, {AssetClass: "bonds", TargetBps: 4000, BandBps: 500}},
			MaxSingleStockBps:           1500,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder:            []string{TaxPriorityEmergencyCash, TaxPriorityHighInterestDebt, TaxPriorityHSA, TaxPriority529},
			AlertMaterialityUSD:         USDFromCents(10_000),
			FamilyPriorities:            []string{"Protect reserve floor"},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}
	if _, err := h.SaveTaxYearPosition(ctx, SaveTaxYearPositionRequest{
		EffectiveAt: "2026-01-01",
		Payload:     TaxYearPosition{TaxYear: 2026, FilingStatus: "married_joint"},
	}); err != nil {
		t.Fatalf("SaveTaxYearPosition: %v", err)
	}
	if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
		EffectiveAt: "2026-01-01",
		Payload: HouseholdGoal{
			ID:                "goal-edu",
			Name:              "College 529 Target",
			Category:          GoalCategoryEducation,
			Priority:          GoalPriorityEssential,
			PriorityRank:      1,
			Status:            GoalStatusActive,
			Cadence:           GoalCadenceOneTime,
			TargetDate:        "2032-09-01",
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetAmount:      KnownBalance(USDFromCents(5_000_000)),
			Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
			FundingSources:    []GoalFundingSource{},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdGoal: %v", err)
	}

	actDebt = testStrategyAction("act-debt", "debt_extra_payment", []ActionResourceEffect{
		{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(500_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
	}, nil, nil, nil, nil)
	actDebt.Horizon = ActionHorizon{StartDate: "2026-06-15", EndDate: "2026-07-15", HorizonMonths: 12}
	actDebt.ExpectedNetWorthDelta = KnownBalance(USDFromCents(85_000))

	act529 = testStrategyAction("act-529", "education_529_contribution", []ActionResourceEffect{
		{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(300_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
	}, nil, []string{"goal-edu"}, nil, nil)
	act529.Horizon = ActionHorizon{StartDate: "2026-06-15", EndDate: "2026-07-15", HorizonMonths: 12}
	act529.ExpectedNetWorthDelta = KnownBalance(USDFromCents(45_000))

	actHSA = testStrategyAction("act-hsa", "hsa_contribution", []ActionResourceEffect{
		{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(450_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
	}, nil, nil, nil, nil)
	actHSA.Horizon = ActionHorizon{StartDate: "2026-06-15", EndDate: "2026-12-31", HorizonMonths: 12}
	actHSA.ExpectedNetWorthDelta = KnownBalance(USDFromCents(95_000))

	s1 = CompositeStrategy{ID: "S1", Name: "Debt + 529 (exact floor)", ActionIDs: []string{"act-debt", "act-529"}}
	s2 = CompositeStrategy{ID: "S2", Name: "Debt + HSA (over-budget)", ActionIDs: []string{"act-debt", "act-hsa"}}
	return actDebt, act529, actHSA, s1, s2
}

func assertReceiptIntegrityMismatch(t *testing.T, err error, label string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected ErrInvalidInput (%s), got nil", label, StrategyReasonReceiptIntegrityMismatch)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("%s: expected errors.Is(err, ErrInvalidInput), got %v", label, err)
	}
	if !strings.Contains(err.Error(), StrategyReasonReceiptIntegrityMismatch) {
		t.Fatalf("%s: expected %q in error message, got %v", label, StrategyReasonReceiptIntegrityMismatch, err)
	}
}

func TestStrategyReceiptAndStaleness(t *testing.T) {
	t.Run("WorkedCase5_FullReceiptBindingFreshTamperStaleInvalidatedAndWriterSpy", func(t *testing.T) {
		ctx := t.Context()
		spy := &strategyReadWriteSpyStore{inner: memory.New()}
		h := openTestHousehold(t, spy)
		actDebt, act529, actHSA, s1, s2 := seedWorkedCase5Household(t, h)
		allActions := []CandidateFinancialAction{actDebt, act529, actHSA}

		evalReq := EvaluateCompositeStrategiesRequest{
			AsOf:                          "2026-06-15",
			CashHorizonThroughMonth:       "2026-07",
			AllocationBandBreachSeverity:  StrategyAllocationBreachBlockingOnWorsen,
			BaselineTaxableOrdinaryIncome: evalTestUSDPtr(18_000_000),
			TaxpayerBirthDates:            map[string]string{"pat": "1982-05-10"},
			HSACoverageTier:               map[string]string{"pat": StrategyHSACoverageFamily},
			PriorYearEmployerFICAWages:    map[string]USD{"pat": USDFromCents(14_000_000)},
			YTDBuckets: []StrategyYTDBucketInput{
				{
					BucketRef:       "hsa:2026:pat",
					TaxYear:         2026,
					StatutoryRuleID: StatutoryRuleHSAContributionLimit,
					SubjectEntityID: "pat",
					EmployeeYTD:     USDFromCents(200_000),
					EmployerYTD:     evalTestUSDPtr(100_000),
				},
			},
			ResourceLimits: []StrategyResourceLimit{
				{ResourceRef: "account:checking", MaxDebit: USDFromCents(1_000_000), Timing: StrategyTimingUpfront, StartDate: "2026-06-01", EndDate: "2026-07-31"},
			},
			BucketLimits: []StrategyBucketLimit{
				{BucketRef: "q2-cap", TaxYear: 2026, MaxTotal: USDFromCents(500_000), StartDate: "2026-04-01", EndDate: "2026-06-30"},
			},
			RequiredTaxTreatments: []string{StrategyTaxTreatmentStateTax},
			Actions:               allActions,
			Strategies:            []CompositeStrategy{s1, s2},
		}

		res, err := h.EvaluateCompositeStrategies(ctx, evalReq)
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies: %v", err)
		}

		// Verify StrategyEvaluationReceipt/v1 binds every required field (INV-0009-04).
		rec := res.Receipt
		if rec.ReceiptVersion != StrategyEvaluationReceiptVersion {
			t.Fatalf("receiptVersion = %d, want %d", rec.ReceiptVersion, StrategyEvaluationReceiptVersion)
		}
		if rec.EngineVersion == "" || rec.TaxRulesVersion != res.TaxRulesVersion {
			t.Fatalf("unexpected receipt versions: engine=%q tax=%q", rec.EngineVersion, rec.TaxRulesVersion)
		}
		if rec.AsOf != "2026-06-15" || rec.HouseholdStateDigest != res.HouseholdStateDigest {
			t.Fatalf("receipt snapshot mismatch: asOf=%q digest=%q", rec.AsOf, rec.HouseholdStateDigest)
		}
		if rec.MandateRevision != res.MandateRevision || rec.MandateRevision == "" {
			t.Fatalf("receipt mandateRevision = %q, want %q", rec.MandateRevision, res.MandateRevision)
		}
		if !strings.HasPrefix(rec.ActionCatalogDigest, "sha256:") || !strings.HasPrefix(rec.IntegrityDigest, "sha256:") {
			t.Fatalf("expected sha256 digests: catalog=%q integrity=%q", rec.ActionCatalogDigest, rec.IntegrityDigest)
		}
		if len(rec.StrategyDigests) != 2 || rec.StrategyDigests["S1"] == "" || rec.StrategyDigests["S2"] == "" {
			t.Fatalf("unexpected strategyDigests: %+v", rec.StrategyDigests)
		}
		if !slices.Equal(rec.EvaluatedStrategyIDs, []string{"S1", "S2"}) {
			t.Fatalf("evaluatedStrategyIds = %v, want [S1 S2]", rec.EvaluatedStrategyIDs)
		}
		if !slices.Equal(rec.FeasibleStrategyIDs, []string{"S1"}) {
			t.Fatalf("feasibleStrategyIds = %v, want [S1]", rec.FeasibleStrategyIDs)
		}
		// Verify full EvaluationContext binding including hydrated filingStatus + source.
		ec := rec.EvaluationContext
		if ec.CashHorizonThroughMonth != "2026-07" ||
			ec.AllocationBandBreachSeverity != StrategyAllocationBreachBlockingOnWorsen ||
			ec.ActionSource != StrategyActionSourceCallerSupplied ||
			ec.FilingStatus != "married_joint" ||
			ec.FilingStatusSource != StrategyContextSourceTaxYearPosition ||
			ec.BaselineTaxableOrdinaryIncome == nil || ec.BaselineTaxableOrdinaryIncome.Cents() != 18_000_000 ||
			ec.BaselineTaxableOrdinaryIncomeSource != StrategyContextSourceRequest ||
			ec.TaxpayerBirthDates["pat"] != "1982-05-10" ||
			ec.HSACoverageTier["pat"] != StrategyHSACoverageFamily ||
			ec.PriorYearEmployerFICAWages["pat"].Cents() != 14_000_000 ||
			len(ec.YTDBuckets) != 1 ||
			len(ec.CallerResourceLimits) != 1 ||
			len(ec.CallerBucketLimits) != 1 ||
			!slices.Equal(ec.RequiredTaxTreatments, []string{StrategyTaxTreatmentStateTax}) {
			t.Fatalf("unexpected evaluationContext: %+v", ec)
		}

		// Verify receipt JSON round-trip preserves exact integrityDigest.
		rawReceipt, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("json.Marshal(receipt): %v", err)
		}
		var roundTripped StrategyEvaluationReceipt
		if err := json.Unmarshal(rawReceipt, &roundTripped); err != nil {
			t.Fatalf("json.Unmarshal(receipt): %v", err)
		}
		if !reflect.DeepEqual(rec, roundTripped) {
			t.Fatalf("receipt JSON round-trip mismatch:\ngot:  %+v\nwant: %+v", roundTripped, rec)
		}

		// 1. Fresh on unchanged DB + original actions + S1 (with writer-spy check).
		viewsBefore := spy.viewCalls.Load()
		updatesBefore := spy.updateCalls.Load()
		freshRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2026-06-15",
			Receipt:  roundTripped,
			Actions:  allActions,
			Strategy: &s1,
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness(fresh): %v", err)
		}
		if spy.viewCalls.Load()-viewsBefore != 1 || spy.updateCalls.Load() != updatesBefore {
			t.Fatalf("CheckStrategyStaleness(fresh) store calls: views=%d updates=%d, want 1/0",
				spy.viewCalls.Load()-viewsBefore, spy.updateCalls.Load()-updatesBefore)
		}
		if freshRes.Status != StrategyStalenessFresh || len(freshRes.Reasons) != 0 || freshRes.HouseholdStateDigestChanged {
			t.Fatalf("expected fresh with empty reasons, got status=%q reasons=%v changed=%v",
				freshRes.Status, freshRes.Reasons, freshRes.HouseholdStateDigestChanged)
		}
		if !freshRes.Reevaluated || freshRes.ReevaluatedEvaluation == nil || !freshRes.ReevaluatedEvaluation.Feasible {
			t.Fatalf("expected reevaluated feasible S1, got %+v", freshRes)
		}

		// 2. Tampered integrityDigest -> ErrInvalidInput (receipt_integrity_mismatch).
		tamperedDigest := roundTripped
		tamperedDigest.IntegrityDigest = flipLastHexChar(roundTripped.IntegrityDigest)
		_, err = h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2026-06-15",
			Receipt:  tamperedDigest,
			Actions:  allActions,
			Strategy: &s1,
		})
		assertReceiptIntegrityMismatch(t, err, "tampered integrityDigest")

		// 3. Tampered evaluationContext.cashHorizonThroughMonth -> ErrInvalidInput (receipt_integrity_mismatch).
		tamperedCtx := roundTripped
		tamperedCtx.EvaluationContext.CashHorizonThroughMonth = "2026-08"
		_, err = h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2026-06-15",
			Receipt:  tamperedCtx,
			Actions:  allActions,
			Strategy: &s1,
		})
		assertReceiptIntegrityMismatch(t, err, "tampered evaluationContext.cashHorizonThroughMonth")

		// 4. Altered supplied action ($2,999.99 instead of $3,000.00) -> ErrInvalidInput (receipt_integrity_mismatch).
		altered529 := act529
		altered529.ResourceEffects = []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(299_999), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}
		_, err = h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2026-06-15",
			Receipt:  roundTripped,
			Actions:  []CandidateFinancialAction{actDebt, altered529, actHSA},
			Strategy: &s1,
		})
		assertReceiptIntegrityMismatch(t, err, "altered supplied action")

		// 4b. Altered extra action in supplied catalog (even if outside S1) -> receipt_integrity_mismatch.
		alteredHSA := actHSA
		alteredHSA.ResourceEffects = []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(449_999), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}
		_, err = h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2026-06-15",
			Receipt:  roundTripped,
			Actions:  []CandidateFinancialAction{actDebt, act529, alteredHSA},
			Strategy: &s1,
		})
		assertReceiptIntegrityMismatch(t, err, "altered extra catalog action")

		// 5. Expired action window (advance asOf past act-debt/act-529 endDate 2026-07-15) -> invalidated (action_window_expired).
		expiredRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2026-07-16",
			Receipt:  roundTripped,
			Actions:  allActions,
			Strategy: &s1,
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness(expired window): %v", err)
		}
		if expiredRes.Status != StrategyStalenessInvalidated ||
			!slices.Contains(expiredRes.Reasons, StrategyReasonActionWindowExpired) ||
			!slices.Equal(expiredRes.ExpiredActionIDs, []string{"act-529", "act-debt"}) {
			t.Fatalf("expected invalidated action_window_expired for [act-529 act-debt], got status=%q reasons=%v expired=%v",
				expiredRes.Status, expiredRes.Reasons, expiredRes.ExpiredActionIDs)
		}

		// 6. Stale on +$100 inflow (cash becomes $25,100; S1 remains feasible).
		if _, err := h.SaveEntry(ctx, Entry{
			ID:        "bonus-inflow",
			Name:      "Small Rebate Inflow",
			Kind:      Income,
			Frequency: Once,
			StartDate: "2026-06-16",
			Amount:    USDFromCents(10_000),
		}, ""); err != nil {
			t.Fatalf("SaveEntry(+$100 inflow): %v", err)
		}
		viewsBefore = spy.viewCalls.Load()
		updatesBefore = spy.updateCalls.Load()
		staleRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2026-06-15",
			Receipt:  roundTripped,
			Actions:  allActions,
			Strategy: &s1,
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness(+$100 stale): %v", err)
		}
		if spy.viewCalls.Load()-viewsBefore != 1 || spy.updateCalls.Load() != updatesBefore {
			t.Fatalf("CheckStrategyStaleness(stale) store calls: views=%d updates=%d, want 1/0",
				spy.viewCalls.Load()-viewsBefore, spy.updateCalls.Load()-updatesBefore)
		}
		if staleRes.Status != StrategyStalenessStale ||
			!staleRes.HouseholdStateDigestChanged ||
			!slices.Contains(staleRes.Reasons, StrategyReasonHouseholdStateChanged) ||
			!slices.Contains(staleRes.Reasons, StrategyReasonCashBalanceChanged) {
			t.Fatalf("expected stale on +$100 inflow, got status=%q reasons=%v", staleRes.Status, staleRes.Reasons)
		}
		if !staleRes.Reevaluated || staleRes.ReevaluatedEvaluation == nil || !staleRes.ReevaluatedEvaluation.Feasible {
			t.Fatalf("expected S1 to remain feasible on +$100 inflow, got %+v", staleRes.ReevaluatedEvaluation)
		}
		foundCashChanged := false
		for _, diff := range staleRes.ChangedBoundRevisions {
			if diff.Domain == strategyBoundDomainBudgetCash && diff.Status == strategyBoundStatusChanged {
				if diff.ExpectedRevision.IsEmpty() || diff.Revision.IsEmpty() || diff.Revision == diff.ExpectedRevision {
					t.Fatalf("expected distinct expectedRevision and revision on changed budget_cash diff, got %+v", diff)
				}
				foundCashChanged = true
			}
		}
		if !foundCashChanged {
			t.Fatalf("expected budget_cash changed diff in ChangedBoundRevisions, got %+v", staleRes.ChangedBoundRevisions)
		}

		// 7. Invalidated on -$1,100 outflow (net -$1,000 from original $25,000 -> $24,000;
		// trough $22,000; deployable $7,000 < $8,000 -> S1 now infeasible).
		if _, err := h.SaveEntry(ctx, Entry{
			ID:        "surprise-outflow",
			Name:      "Unplanned Expense",
			Kind:      Expense,
			Frequency: Once,
			StartDate: "2026-06-18",
			Amount:    USDFromCents(110_000),
		}, ""); err != nil {
			t.Fatalf("SaveEntry(-$1,100 outflow): %v", err)
		}
		invRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2026-06-15",
			Receipt:  roundTripped,
			Actions:  allActions,
			Strategy: &s1,
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness(-$1,000 invalidated): %v", err)
		}
		if invRes.Status != StrategyStalenessInvalidated ||
			!slices.Contains(invRes.Reasons, StrategyReasonHouseholdStateChanged) ||
			!slices.Contains(invRes.Reasons, StrategyReasonCashBalanceChanged) ||
			!slices.Contains(invRes.Reasons, StrategyReasonStrategyNowInfeasible) {
			t.Fatalf("expected invalidated with household_state_changed + cash_balance_changed + strategy_now_infeasible, got status=%q reasons=%v",
				invRes.Status, invRes.Reasons)
		}
		if invRes.ReevaluatedEvaluation == nil || invRes.ReevaluatedEvaluation.Feasible {
			t.Fatalf("expected S1 to be infeasible after -$1,000 outflow, got %+v", invRes.ReevaluatedEvaluation)
		}

		// 8. Archived bound record (archive bound goal-edu) -> invalidated (bound_record_archived).
		if _, err := h.ArchiveHouseholdGoal(ctx, ArchiveHouseholdGoalRequest{
			ID:               "goal-edu",
			ExpectedRevision: "1",
			EffectiveAt:      "2026-06-15",
		}); err != nil {
			t.Fatalf("ArchiveHouseholdGoal: %v", err)
		}
		archRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:                  "2026-06-15",
			Receipt:               roundTripped,
			ReevaluateFeasibility: boolPtr(false),
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness(archived bound record): %v", err)
		}
		if archRes.Status != StrategyStalenessInvalidated || !slices.Contains(archRes.Reasons, StrategyReasonBoundRecordArchived) {
			t.Fatalf("expected invalidated bound_record_archived, got status=%q reasons=%v", archRes.Status, archRes.Reasons)
		}
		foundGoalArchived := false
		for _, diff := range archRes.ChangedBoundRevisions {
			if diff.Domain == strategyBoundDomainHouseholdGoal && diff.ID == "goal-edu" && diff.Status == strategyBoundStatusArchived {
				if !diff.Revision.IsEmpty() {
					t.Fatalf("expected empty Revision on archived diff, got %+v", diff)
				}
				foundGoalArchived = true
			}
		}
		if !foundGoalArchived {
			t.Fatalf("expected goal-edu archived diff in ChangedBoundRevisions, got %+v", archRes.ChangedBoundRevisions)
		}
	})

	t.Run("DriftedReExtractedActionsFailClosedAndUnchangedReExtractedFresh", func(t *testing.T) {
		ctx := t.Context()
		spy := &strategyReadWriteSpyStore{inner: memory.New()}
		h := openTestHousehold(t, spy)
		seedExtractCandidateActionsHousehold(t, h)

		extRes, err := h.ExtractCandidateActions(ctx, ExtractCandidateActionsRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-07",
		})
		if err != nil {
			t.Fatalf("ExtractCandidateActions: %v", err)
		}
		if len(extRes.Actions) == 0 {
			t.Fatalf("expected non-empty extracted actions from seeded household")
		}
		strat := CompositeStrategy{
			ID:        "S-ext",
			Name:      "Extracted First Action",
			ActionIDs: []string{extRes.Actions[0].ID},
		}

		// Evaluate using purely DB-extracted actions (actionSource == "extracted").
		evalRes, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
			AsOf:                              "2026-06-15",
			CashHorizonThroughMonth:           "2026-07",
			IncludeBaselineOpportunityActions: true,
			Strategies:                        []CompositeStrategy{strat},
		})
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies(extracted): %v", err)
		}
		if evalRes.Receipt.EvaluationContext.ActionSource != StrategyActionSourceExtracted {
			t.Fatalf("actionSource = %q, want %q", evalRes.Receipt.EvaluationContext.ActionSource, StrategyActionSourceExtracted)
		}

		// Unchanged DB with actions omitted and reevaluateFeasibility=true -> re-extracts identically -> fresh.
		viewsBefore := spy.viewCalls.Load()
		updatesBefore := spy.updateCalls.Load()
		freshRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:                  "2026-06-15",
			Receipt:               evalRes.Receipt,
			ReevaluateFeasibility: boolPtr(true),
			Strategy:              &strat,
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness(re-extracted unchanged): %v", err)
		}
		if spy.viewCalls.Load()-viewsBefore != 1 || spy.updateCalls.Load() != updatesBefore {
			t.Fatalf("CheckStrategyStaleness(re-extracted) store calls: views=%d updates=%d, want 1/0",
				spy.viewCalls.Load()-viewsBefore, spy.updateCalls.Load()-updatesBefore)
		}
		if freshRes.Status != StrategyStalenessFresh || !freshRes.Reevaluated {
			t.Fatalf("expected fresh reevaluated result, got status=%q reevaluated=%v reasons=%v",
				freshRes.Status, freshRes.Reevaluated, freshRes.Reasons)
		}

		// Mutate the store so re-extracted actions drift -> omitting actions with
		// reevaluateFeasibility=true MUST fail closed with ErrInvalidInput (receipt_integrity_mismatch).
		if _, err := h.SaveEntry(ctx, Entry{
			ID:        "drift-entry",
			Name:      "Store Drift Entry",
			Kind:      Income,
			Frequency: Once,
			StartDate: "2026-06-16",
			Amount:    USDFromCents(25_000),
		}, ""); err != nil {
			t.Fatalf("SaveEntry(drift): %v", err)
		}
		viewsBefore = spy.viewCalls.Load()
		updatesBefore = spy.updateCalls.Load()
		_, err = h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:                  "2026-06-15",
			Receipt:               evalRes.Receipt,
			ReevaluateFeasibility: boolPtr(true),
			Strategy:              &strat,
		})
		assertReceiptIntegrityMismatch(t, err, "drifted re-extracted actions")
		if spy.viewCalls.Load()-viewsBefore != 1 || spy.updateCalls.Load() != updatesBefore {
			t.Fatalf("CheckStrategyStaleness(drifted re-extracted error) store calls: views=%d updates=%d, want 1/0",
				spy.viewCalls.Load()-viewsBefore, spy.updateCalls.Load()-updatesBefore)
		}

		// Supplying the ORIGINAL extracted actions after store drift succeeds and classifies as stale (not tamper).
		staleRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:                  "2026-06-15",
			Receipt:               evalRes.Receipt,
			ReevaluateFeasibility: boolPtr(true),
			Actions:               extRes.Actions,
			Strategy:              &strat,
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness(original actions after drift): %v", err)
		}
		if staleRes.Status != StrategyStalenessStale || !slices.Contains(staleRes.Reasons, StrategyReasonHouseholdStateChanged) {
			t.Fatalf("expected stale with household_state_changed, got status=%q reasons=%v", staleRes.Status, staleRes.Reasons)
		}
	})

	t.Run("UnrelatedNonCashUpdateStaleWithoutCashBalanceChangedAndTaxYearExpiration", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())
		actDebt, act529, _, s1, _ := seedWorkedCase5Household(t, h)
		act529.Horizon.EndDate = ""
		act529.BucketEffects = []ActionBucketEffect{
			{BucketRef: "529:2026:edu", TaxYear: 2026, Amount: USDFromCents(300_000)},
		}
		actDebt.Horizon.EndDate = ""

		evalRes, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-07",
			Actions:                 []CandidateFinancialAction{actDebt, act529},
			Strategies:              []CompositeStrategy{s1},
		})
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies: %v", err)
		}

		// Unrelated non-cash mutation (save an advisor contact) changes HouseholdState.Digest
		// without modifying cash -> stale with household_state_changed ONLY (no cash_balance_changed).
		if _, err := h.SaveAdvisorContact(ctx, SaveAdvisorContactRequest{
			EffectiveAt: "2026-06-15",
			Payload: AdvisorContact{
				ID:   "cpa-1",
				Name: "Jordan Lee",
				Role: AdvisorRoleCPA,
				Firm: "Lee Tax Advisors",
			},
		}); err != nil {
			t.Fatalf("SaveAdvisorContact: %v", err)
		}
		nonCashRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2026-06-15",
			Receipt:  evalRes.Receipt,
			Actions:  []CandidateFinancialAction{actDebt, act529},
			Strategy: &s1,
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness(non-cash update): %v", err)
		}
		if nonCashRes.Status != StrategyStalenessStale ||
			!slices.Equal(nonCashRes.Reasons, []string{StrategyReasonHouseholdStateChanged}) {
			t.Fatalf("expected stale with [household_state_changed] only, got status=%q reasons=%v",
				nonCashRes.Status, nonCashRes.Reasons)
		}

		// Advancing asOf into 2027 expires the 2026 bucketEffect tax year -> invalidated (action_window_expired + tax_year_changed).
		nextYearRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2027-01-05",
			Receipt:  evalRes.Receipt,
			Actions:  []CandidateFinancialAction{actDebt, act529},
			Strategy: &s1,
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness(next tax year): %v", err)
		}
		if nextYearRes.Status != StrategyStalenessInvalidated ||
			!slices.Contains(nextYearRes.Reasons, StrategyReasonTaxYearChanged) ||
			!slices.Contains(nextYearRes.Reasons, StrategyReasonActionWindowExpired) ||
			!slices.Equal(nextYearRes.ExpiredActionIDs, []string{"act-529"}) {
			t.Fatalf("expected invalidated tax_year_changed + action_window_expired for [act-529], got status=%q reasons=%v expired=%v",
				nextYearRes.Status, nextYearRes.Reasons, nextYearRes.ExpiredActionIDs)
		}
	})

	t.Run("AsOfWithinUnchangedObligationsFreshAndCrossedObligationStaleAndMandateUpdateInvalidates", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())
		actDebt, act529, _, s1, _ := seedWorkedCase5Household(t, h)
		actions := []CandidateFinancialAction{actDebt, act529}

		evalRes, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-07",
			Actions:                 actions,
			Strategies:              []CompositeStrategy{s1},
		})
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies: %v", err)
		}

		// Advance asOf to 2026-06-20 (before the 2026-06-25 June bill; zero obligations crossed) -> fresh.
		withinRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2026-06-20",
			Receipt:  evalRes.Receipt,
			Actions:  actions,
			Strategy: &s1,
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness(2026-06-20): %v", err)
		}
		if withinRes.Status != StrategyStalenessFresh || len(withinRes.Reasons) != 0 {
			t.Fatalf("expected fresh before 2026-06-25 bill, got status=%q reasons=%v", withinRes.Status, withinRes.Reasons)
		}

		// Advance asOf to 2026-06-26 (crossed the 2026-06-25 scheduled bill) -> stale with obligations_changed.
		crossedRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2026-06-26",
			Receipt:  evalRes.Receipt,
			Actions:  actions,
			Strategy: &s1,
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness(2026-06-26): %v", err)
		}
		if crossedRes.Status != StrategyStalenessStale ||
			!slices.Contains(crossedRes.Reasons, StrategyReasonObligationsChanged) ||
			!slices.Contains(crossedRes.Reasons, StrategyReasonAsOfChanged) {
			t.Fatalf("expected stale with obligations_changed + as_of_changed after 2026-06-25 bill, got status=%q reasons=%v",
				crossedRes.Status, crossedRes.Reasons)
		}

		// Raise HouseholdMandate CashReserveFloor from $15,000 to $18,000 (deployable $5,000 < $8,000) -> invalidated.
		if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			EffectiveAt:      "2026-06-15",
			ExpectedRevision: evalRes.MandateRevision,
			Payload: HouseholdMandate{
				CashReserveFloor:            USDFromCents(1_800_000),
				CashReserveTarget:           USDFromCents(2_200_000),
				MonthlyInvestTarget:         USDFromCents(100_000),
				AllocationTargets:           []MandateAllocationTarget{{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500}, {AssetClass: "bonds", TargetBps: 4000, BandBps: 500}},
				MaxSingleStockBps:           1500,
				MinUmbrellaCoverageRatioBps: 10000,
				TaxPriorityOrder:            []string{TaxPriorityEmergencyCash, TaxPriorityHighInterestDebt, TaxPriorityHSA, TaxPriority529},
				AlertMaterialityUSD:         USDFromCents(10_000),
				FamilyPriorities:            []string{"Higher reserve floor"},
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdMandate(update): %v", err)
		}
		mandateRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:     "2026-06-15",
			Receipt:  evalRes.Receipt,
			Actions:  actions,
			Strategy: &s1,
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness(mandate raised): %v", err)
		}
		if mandateRes.Status != StrategyStalenessInvalidated ||
			!slices.Contains(mandateRes.Reasons, StrategyReasonMandateRevisionChanged) ||
			!slices.Contains(mandateRes.Reasons, StrategyReasonBoundRevisionChanged) ||
			!slices.Contains(mandateRes.Reasons, StrategyReasonStrategyNowInfeasible) {
			t.Fatalf("expected invalidated on raised reserve floor, got status=%q reasons=%v", mandateRes.Status, mandateRes.Reasons)
		}
	})

	t.Run("StrictJSONDecodingRejectsUnknownFieldsAndNulls", func(t *testing.T) {
		var badReq CheckStrategyStalenessRequest
		if err := json.Unmarshal([]byte(`{"asOf":"2026-06-15","unknownField":true}`), &badReq); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for unknown field, got %v", err)
		}
		var badReceipt StrategyEvaluationReceipt
		if err := json.Unmarshal([]byte(`{"receiptVersion":1,"extra":123}`), &badReceipt); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for unknown receipt field, got %v", err)
		}
	})
}

func TestStrategyDecisionDraftRoundTrip(t *testing.T) {
	t.Run("DefaultOmittedAndOptInPassesSaveDecisionRecordVerbatim", func(t *testing.T) {
		ctx := t.Context()
		spy := &strategyReadWriteSpyStore{inner: memory.New()}
		h := openTestHousehold(t, spy)
		actDebt, act529, actHSA, s1, s2 := seedWorkedCase5Household(t, h)
		s3 := CompositeStrategy{ID: "S3", Name: "Debt Only (conservative)", ActionIDs: []string{"act-debt"}}
		allActions := []CandidateFinancialAction{actDebt, act529, actHSA}

		// 1. Default includeDecisionDrafts=false MUST omit decisionRecordDraft in Go and JSON.
		defaultRes, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-07",
			Actions:                 allActions,
			Strategies:              []CompositeStrategy{s1, s2, s3},
		})
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies(default): %v", err)
		}
		for _, ev := range defaultRes.Evaluations {
			if ev.DecisionRecordDraft != nil {
				t.Fatalf("expected nil DecisionRecordDraft by default on %q, got %+v", ev.StrategyID, ev.DecisionRecordDraft)
			}
		}
		defaultJSON, err := json.Marshal(defaultRes)
		if err != nil {
			t.Fatalf("json.Marshal(defaultRes): %v", err)
		}
		if strings.Contains(string(defaultJSON), "decisionRecordDraft") {
			t.Fatalf("default JSON must omit decisionRecordDraft: %s", string(defaultJSON))
		}

		// 2. Opt-in includeDecisionDrafts=true emits drafts for feasible strategies ONLY,
		// with zero storage writes during evaluation (INV-0009-06).
		updatesBefore := spy.updateCalls.Load()
		viewsBefore := spy.viewCalls.Load()
		optInRes, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-07",
			IncludeDecisionDrafts:   true,
			Actions:                 allActions,
			Strategies:              []CompositeStrategy{s1, s2, s3},
		})
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies(includeDecisionDrafts=true): %v", err)
		}
		if spy.updateCalls.Load() != updatesBefore || spy.viewCalls.Load()-viewsBefore != 1 {
			t.Fatalf("INV-0009-06 violated: EvaluateCompositeStrategies(includeDecisionDrafts=true) views=%d updates=%d, want 1/0",
				spy.viewCalls.Load()-viewsBefore, spy.updateCalls.Load()-updatesBefore)
		}

		evalS1 := findEvalByStrategyID(t, optInRes.Evaluations, "S1")
		evalS2 := findEvalByStrategyID(t, optInRes.Evaluations, "S2")
		evalS3 := findEvalByStrategyID(t, optInRes.Evaluations, "S3")

		if evalS2.Feasible || evalS2.DecisionRecordDraft != nil {
			t.Fatalf("infeasible strategy S2 must not emit DecisionRecordDraft, got feasible=%v draft=%+v", evalS2.Feasible, evalS2.DecisionRecordDraft)
		}
		if evalS1.DecisionRecordDraft == nil || evalS3.DecisionRecordDraft == nil {
			t.Fatalf("expected DecisionRecordDraft on feasible S1 and S3")
		}

		draft := *evalS1.DecisionRecordDraft
		// Verify INV-0009-06 non-authorization invariants and C6 digest bindings.
		if draft.Status != DecisionStatusProposed {
			t.Fatalf("draft.Status = %q, want %q", draft.Status, DecisionStatusProposed)
		}
		if len(draft.ApprovedBy) != 0 || draft.DecidedAt != "" || draft.VerifiedAt != "" {
			t.Fatalf("INV-0009-06 violated: draft must never be pre-approved or decided: approvedBy=%v decidedAt=%q verifiedAt=%q",
				draft.ApprovedBy, draft.DecidedAt, draft.VerifiedAt)
		}
		if draft.SnapshotDigest != optInRes.HouseholdStateDigest || ValidateDocumentSHA256(draft.SnapshotDigest) != nil {
			t.Fatalf("draft.SnapshotDigest = %q, want valid 64-hex %q", draft.SnapshotDigest, optInRes.HouseholdStateDigest)
		}
		if draft.ReceiptID != optInRes.Receipt.IntegrityDigest || !strings.HasPrefix(draft.ReceiptID, "sha256:") {
			t.Fatalf("draft.ReceiptID = %q, want %q", draft.ReceiptID, optInRes.Receipt.IntegrityDigest)
		}
		if len(draft.Alternatives) != 2 {
			t.Fatalf("expected 2 alternatives (S3, S2), got %d: %+v", len(draft.Alternatives), draft.Alternatives)
		}
		var sawInfeasibleReason, sawFeasibleReason bool
		for _, alt := range draft.Alternatives {
			if strings.TrimSpace(alt.RejectedReason) == "" {
				t.Fatalf("alternative %q missing concrete rejectedReason", alt.Title)
			}
			if strings.Contains(alt.RejectedReason, StrategyViolationResourceOverallocated) {
				sawInfeasibleReason = true
			}
			if strings.Contains(alt.RejectedReason, "Not selected relative to S1") {
				sawFeasibleReason = true
			}
		}
		if !sawInfeasibleReason || !sawFeasibleReason {
			t.Fatalf("expected concrete violation and comparative tradeoff rejectedReasons, got %+v", draft.Alternatives)
		}

		// Confirm neither receipt JSON nor draft JSON emits any standing-authorization field (INV-0009-06).
		optInJSON, err := json.Marshal(optInRes)
		if err != nil {
			t.Fatalf("json.Marshal(optInRes): %v", err)
		}
		if strings.Contains(strings.ToLower(string(optInJSON)), "standingauthorization") {
			t.Fatalf("INV-0009-06 violated: output must not contain standingAuthorization fields")
		}

		// 3. Pass the emitted DecisionRecord draft VERBATIM to SaveDecisionRecord and round-trip via GetDecisionRecord.
		savedEnv, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
			EffectiveAt: "2026-06-15",
			Payload:     draft,
		})
		if err != nil {
			t.Fatalf("SaveDecisionRecord(verbatim draft) failed: %v", err)
		}
		if savedEnv.Revision != "1" || savedEnv.Payload.Status != DecisionStatusProposed {
			t.Fatalf("unexpected saved decision envelope: rev=%q status=%q", savedEnv.Revision, savedEnv.Payload.Status)
		}
		fetchedEnv, err := h.GetDecisionRecord(ctx, GetDecisionRecordRequest{ID: draft.ID})
		if err != nil {
			t.Fatalf("GetDecisionRecord(%q): %v", draft.ID, err)
		}
		if !reflect.DeepEqual(fetchedEnv.Payload, draft) {
			t.Fatalf("GetDecisionRecord round-trip mismatch:\ngot:  %+v\nwant: %+v", fetchedEnv.Payload, draft)
		}
	})

	t.Run("CapsAlternativesAtDecisionRecordMaxAndLongStrategyIDsSaveVerbatim", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())
		if _, err := h.SetOpeningCash(ctx, "2026-06-15", USDFromCents(10_000_000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}

		actions := make([]CandidateFinancialAction, 12)
		strategies := make([]CompositeStrategy, 12)
		for i := range 12 {
			aid := fmt.Sprintf("act-cap-%02d", i)
			act := testStrategyAction(aid, "custom_alloc", []ActionResourceEffect{
				{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(int64(10_000 * (i + 1))), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
			}, nil, nil, nil, nil)
			act.ExpectedNetWorthDelta = KnownBalance(USDFromCents(int64(5_000 * (i + 1))))
			actions[i] = act

			sid := fmt.Sprintf("strategy-with-a-very-long-canonical-identifier-number-%02d", i)
			strategies[i] = CompositeStrategy{
				ID:        sid,
				Name:      fmt.Sprintf("Long Strategy %02d", i),
				ActionIDs: []string{aid},
			}
		}

		res, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
			AsOf:                  "2026-06-15",
			IncludeDecisionDrafts: true,
			Actions:               actions,
			Strategies:            strategies,
		})
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies(12 strategies): %v", err)
		}
		draft := res.Evaluations[0].DecisionRecordDraft
		if draft == nil {
			t.Fatalf("expected non-nil DecisionRecordDraft")
		}
		if len(draft.ID) > DecisionRecordMaxIDBytes {
			t.Fatalf("draft.ID exceeds %d bytes: %q (%d)", DecisionRecordMaxIDBytes, draft.ID, len(draft.ID))
		}
		if len(draft.Alternatives) != DecisionRecordMaxAlternatives {
			t.Fatalf("draft.Alternatives = %d, want cap %d", len(draft.Alternatives), DecisionRecordMaxAlternatives)
		}
		if _, err := h.SaveDecisionRecord(ctx, SaveDecisionRecordRequest{
			EffectiveAt: "2026-06-15",
			Payload:     *draft,
		}); err != nil {
			t.Fatalf("SaveDecisionRecord(capped long-ID draft): %v", err)
		}
	})
}
