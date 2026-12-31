package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// strategyReadWriteSpyStore wraps a household.Store and counts both View and
// Update calls so tests can verify single-snapshot execution (1 View call) and
// strict read-only non-mutation (0 Update calls, INV-0009-05 / INV-0009-06).
type strategyReadWriteSpyStore struct {
	inner       household.Store
	viewCalls   atomic.Int64
	updateCalls atomic.Int64
}

func (s *strategyReadWriteSpyStore) View(ctx context.Context, fn func(household.Reader) error) error {
	s.viewCalls.Add(1)
	return s.inner.View(ctx, fn)
}

func (s *strategyReadWriteSpyStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	s.updateCalls.Add(1)
	return s.inner.Update(ctx, fn)
}

func (s *strategyReadWriteSpyStore) Close() error {
	return s.inner.Close()
}

func evalTestUSDPtr(cents int64) *USD {
	v := USDFromCents(cents)
	return &v
}

func findEvalByStrategyID(t *testing.T, evals []StrategyEvaluation, id string) StrategyEvaluation {
	t.Helper()
	for _, ev := range evals {
		if ev.StrategyID == id {
			return ev
		}
	}
	t.Fatalf("strategy %q not found in evaluations", id)
	return StrategyEvaluation{}
}

func findPairwiseTradeoff(t *testing.T, eval StrategyEvaluation, otherID string) StrategyPairwiseTradeoff {
	t.Helper()
	for _, pair := range eval.TradeoffsVsAlternatives {
		if pair.OtherStrategyID == otherID {
			return pair
		}
	}
	t.Fatalf("pairwise tradeoff vs %q not found on strategy %q", otherID, eval.StrategyID)
	return StrategyPairwiseTradeoff{}
}

func TestEvaluateCompositeStrategies(t *testing.T) {
	t.Run("WorkedCase1_SingleSnapshotBaselineTradeoffsAndRanking", func(t *testing.T) {
		ctx := t.Context()
		spy := &strategyReadWriteSpyStore{inner: memory.New()}
		h := openTestHousehold(t, spy)

		// Opening cash $25,000.00 on 2026-06-15 with $2,000.00 bill on 2026-06-25
		// -> troughCash $23,000.00; mandate floor $15,000.00, target $20,000.00
		// -> deployableCash $8,000.00.
		if _, err := h.SetOpeningCash(ctx, "2026-06-15", USDFromCents(2_500_000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.SaveEntry(ctx, Entry{
			ID:        "june-tax-bill",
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

		actDebt := testStrategyAction("act-debt", "debt_extra_payment", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(500_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		actDebt.ExpectedNetWorthDelta = KnownBalance(USDFromCents(85_000))
		actDebt.Provenance.Caveats = []string{"debt_interest_rate_fixed"}

		act529 := testStrategyAction("act-529", "education_529_contribution", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(300_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		act529.ExpectedNetWorthDelta = KnownBalance(USDFromCents(45_000))

		act529Plus1c := testStrategyAction("act-529-1c", "education_529_contribution", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(300_001), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		act529Plus1c.ExpectedNetWorthDelta = KnownBalance(USDFromCents(45_001))

		actHSA := testStrategyAction("act-hsa", "hsa_contribution", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(450_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		actHSA.ExpectedNetWorthDelta = KnownBalance(USDFromCents(95_000))

		viewsBefore := spy.viewCalls.Load()
		updatesBefore := spy.updateCalls.Load()

		// Deliberately pass infeasible strategies BEFORE feasible S1 to verify
		// caller evaluation order is preserved while 1-based Rank orders S1 #1.
		res, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-07",
			Actions:                 []CandidateFinancialAction{actDebt, act529, act529Plus1c, actHSA},
			Strategies: []CompositeStrategy{
				{ID: "S2", Name: "Debt + HSA (over-budget)", ActionIDs: []string{"act-debt", "act-hsa"}},
				{ID: "S1-plus-1c", Name: "Debt + 529 + 1c", ActionIDs: []string{"act-debt", "act-529-1c"}},
				{ID: "S1", Name: "Debt + 529 (exact floor)", ActionIDs: []string{"act-debt", "act-529"}},
			},
		})
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies: %v", err)
		}

		if spy.viewCalls.Load()-viewsBefore != 1 {
			t.Fatalf("expected exactly 1 h.db.View snapshot call, got %d", spy.viewCalls.Load()-viewsBefore)
		}
		if spy.updateCalls.Load() != updatesBefore {
			t.Fatalf("expected 0 storage writes, got %d", spy.updateCalls.Load()-updatesBefore)
		}

		// Verify top-level metadata and explicit rankingBasis without "recommended".
		if res.AsOf != "2026-06-15" || res.TaxRulesVersion != "2026.7" {
			t.Fatalf("unexpected metadata: asOf=%q taxRulesVersion=%q", res.AsOf, res.TaxRulesVersion)
		}
		if ValidateDocumentSHA256(res.HouseholdStateDigest) != nil {
			t.Fatalf("invalid HouseholdStateDigest: %q", res.HouseholdStateDigest)
		}
		if res.MandateRevision == "" {
			t.Fatalf("expected non-empty MandateRevision")
		}
		if !slices.Equal(res.RankingBasis, DefaultStrategyRankingBasis()) {
			t.Fatalf("rankingBasis = %v, want %v", res.RankingBasis, DefaultStrategyRankingBasis())
		}

		rawJSON, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("json.Marshal(res): %v", err)
		}
		if strings.Contains(strings.ToLower(string(rawJSON)), `"recommended"`) {
			t.Fatalf("result JSON must never emit a recommended field: %s", string(rawJSON))
		}

		// Verify canonical baseline summary.
		if v, ok := res.Baseline.ObservedLiquidCash.Value(); !ok || v.Cents() != 2_500_000 {
			t.Fatalf("baseline.observedLiquidCash = (%v, %v), want $25,000.00", v, ok)
		}
		if v, ok := res.Baseline.TroughCash.Value(); !ok || v.Cents() != 2_300_000 {
			t.Fatalf("baseline.troughCash = (%v, %v), want $23,000.00", v, ok)
		}
		if v, ok := res.Baseline.DeployableCash.Value(); !ok || v.Cents() != 800_000 {
			t.Fatalf("baseline.deployableCash = (%v, %v), want $8,000.00", v, ok)
		}
		if v, ok := res.Baseline.ReserveFloor.Value(); !ok || v.Cents() != 1_500_000 {
			t.Fatalf("baseline.reserveFloor = (%v, %v), want $15,000.00", v, ok)
		}
		if v, ok := res.Baseline.ReserveTarget.Value(); !ok || v.Cents() != 2_000_000 {
			t.Fatalf("baseline.reserveTarget = (%v, %v), want $20,000.00", v, ok)
		}
		if !res.Baseline.MandatePresent || res.Baseline.MandateStatus != MandateStatusPass {
			t.Fatalf("baseline mandate = (%v, %q), want (true, pass)", res.Baseline.MandatePresent, res.Baseline.MandateStatus)
		}

		// Caller order preserved: [S2, S1-plus-1c, S1].
		if len(res.Evaluations) != 3 ||
			res.Evaluations[0].StrategyID != "S2" ||
			res.Evaluations[1].StrategyID != "S1-plus-1c" ||
			res.Evaluations[2].StrategyID != "S1" {
			t.Fatalf("caller evaluation order not preserved: %+v", res.Evaluations)
		}

		s2 := res.Evaluations[0]
		s1Plus := res.Evaluations[1]
		s1 := res.Evaluations[2]

		// S1 is feasible (rank 1), S2 has higher net worth than S1-plus-1c among
		// equally infeasible 2-violation strategies (rank 2 vs rank 3).
		if !s1.Feasible || s1.Rank != 1 || s1.Completeness != StrategyCompletenessComplete {
			t.Fatalf("S1 = feasible:%v rank:%d completeness:%q, want true/1/complete", s1.Feasible, s1.Rank, s1.Completeness)
		}
		if s2.Feasible || s2.Rank != 2 {
			t.Fatalf("S2 = feasible:%v rank:%d, want false/2", s2.Feasible, s2.Rank)
		}
		if s1Plus.Feasible || s1Plus.Rank != 3 {
			t.Fatalf("S1-plus-1c = feasible:%v rank:%d, want false/3", s1Plus.Feasible, s1Plus.Rank)
		}
		if s1.DecisionRecordDraft != nil || s2.DecisionRecordDraft != nil {
			t.Fatalf("decisionRecordDraft must be omitted in this slice")
		}

		// Verify exact-cent 1-cent boundary and $1,500.00 negative control violations.
		if v, ok := findViolationByCode(s1Plus.Violations, StrategyViolationResourceOverallocated); !ok || v.ExcessAmount == nil || v.ExcessAmount.Cents() != 1 {
			t.Fatalf("S1+1c resource_overallocated = (%+v, %v), want $0.01", v, ok)
		}
		if v, ok := findViolationByCode(s2.Violations, StrategyViolationResourceOverallocated); !ok || v.ExcessAmount == nil || v.ExcessAmount.Cents() != 150_000 {
			t.Fatalf("S2 resource_overallocated = (%+v, %v), want $1,500.00", v, ok)
		}
		if w, ok := findViolationByCode(s1.Warnings, StrategyViolationMandateCashReserveBelowTgt); !ok || w.ExcessAmount == nil || w.ExcessAmount.Cents() != 500_000 {
			t.Fatalf("S1 below-target warning = (%+v, %v), want $5,000.00", w, ok)
		}

		// Verify exact-cent tradeoffs vs baseline.
		if s1.TradeoffsVsBaseline.UpfrontCashDelta.Cents() != -800_000 {
			t.Fatalf("S1 baseline upfrontCashDelta = %s, want -$8,000.00", s1.TradeoffsVsBaseline.UpfrontCashDelta)
		}
		if md, ok := s1.TradeoffsVsBaseline.MonthlyCashFlowDelta.Value(); ok {
			t.Fatalf("S1 baseline monthlyCashFlowDelta = (%v, %v), want unknown when no monthly delta or monthly-savings debit is supplied", md, ok)
		}
		if nw, ok := s1.TradeoffsVsBaseline.NetWorthDelta.Value(); !ok || nw.Cents() != 130_000 {
			t.Fatalf("S1 baseline netWorthDelta = (%v, %v), want $1,300.00", nw, ok)
		}
		if s1.TradeoffsVsBaseline.BlockingViolationDelta != 0 || s1.TradeoffsVsBaseline.WarningDelta != 1 {
			t.Fatalf("S1 baseline violation/warning deltas = (%d, %d), want (0, 1)", s1.TradeoffsVsBaseline.BlockingViolationDelta, s1.TradeoffsVsBaseline.WarningDelta)
		}
		if s1.TradeoffsVsBaseline.Summary == "" {
			t.Fatalf("expected non-empty tradeoffsVsBaseline.summary")
		}

		// Verify exact-cent pairwise tradeoffs and strict antisymmetry (S1 vs S2 == -(S2 vs S1)).
		s1VsS2 := findPairwiseTradeoff(t, s1, "S2")
		s2VsS1 := findPairwiseTradeoff(t, s2, "S1")
		if s1VsS2.FeasibilityDiff != strategyFeasibilityFeasibleVsInfeasible ||
			s2VsS1.FeasibilityDiff != strategyFeasibilityInfeasibleVsFeasible {
			t.Fatalf("feasibilityDiff = (%q, %q)", s1VsS2.FeasibilityDiff, s2VsS1.FeasibilityDiff)
		}
		if md12, ok := s1VsS2.Delta.MonthlyCashFlowDelta.Value(); ok {
			t.Fatalf("S1 vs S2 monthlyCashFlowDelta = (%v, %v), want unknown", md12, ok)
		}
		if md21, ok := s2VsS1.Delta.MonthlyCashFlowDelta.Value(); ok {
			t.Fatalf("S2 vs S1 monthlyCashFlowDelta = (%v, %v), want unknown", md21, ok)
		}
		// S1 spends $8,000 vs S2 spends $9,500 -> S1 leaves +$1,500.00 more upfront cash.
		if s1VsS2.Delta.UpfrontCashDelta.Cents() != 150_000 || s2VsS1.Delta.UpfrontCashDelta.Cents() != -150_000 {
			t.Fatalf("pairwise upfrontCashDelta = (%s, %s), want (+$1,500.00, -$1,500.00)", s1VsS2.Delta.UpfrontCashDelta, s2VsS1.Delta.UpfrontCashDelta)
		}
		// S1 netWorth $1,300 vs S2 netWorth $1,800 -> S1 - S2 = -$500.00.
		if nw12, ok := s1VsS2.Delta.NetWorthDelta.Value(); !ok || nw12.Cents() != -50_000 {
			t.Fatalf("S1 vs S2 netWorthDelta = (%v, %v), want -$500.00", nw12, ok)
		}
		if nw21, ok := s2VsS1.Delta.NetWorthDelta.Value(); !ok || nw21.Cents() != 50_000 {
			t.Fatalf("S2 vs S1 netWorthDelta = (%v, %v), want +$500.00", nw21, ok)
		}
		if s1VsS2.Delta.BlockingViolationDelta != -2 || s2VsS1.Delta.BlockingViolationDelta != 2 {
			t.Fatalf("blockingViolationDelta = (%d, %d), want (-2, +2)", s1VsS2.Delta.BlockingViolationDelta, s2VsS1.Delta.BlockingViolationDelta)
		}
		if !slices.Contains(s1.AssumptionsAndUncertainty, "debt_interest_rate_fixed") ||
			!slices.Contains(s1.AssumptionsAndUncertainty, "tax_rules_version:2026.7") {
			t.Fatalf("missing expected assumptions/caveats: %v", s1.AssumptionsAndUncertainty)
		}
	})

	t.Run("WorkedCase3_LiveCashTaxFeedbackRejects5700Passes5800", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())

		// Deployable cash = $20,700.00 - $15,000.00 floor = $5,700.00
		// (enough for naive standalone tax $5,600.00, short $100.00 for joint stacked tax $5,800.00).
		cashRev, err := h.SetOpeningCash(ctx, "2026-09-15", USDFromCents(2_070_000), "")
		if err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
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
				TaxPriorityOrder:            []string{TaxPriorityEmergencyCash, TaxPriorityHSA},
				AlertMaterialityUSD:         USDFromCents(10_000),
				FamilyPriorities:            []string{"Avoid underfunded tax bills"},
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdMandate: %v", err)
		}
		if _, err := h.SaveTaxYearPosition(ctx, SaveTaxYearPositionRequest{
			EffectiveAt: "2026-09-15",
			Payload: TaxYearPosition{
				TaxYear:      2026,
				FilingStatus: "married_joint",
			},
		}); err != nil {
			t.Fatalf("SaveTaxYearPosition: %v", err)
		}

		actRoth := testStrategyAction("act-roth", "roth_conversion", nil, nil, nil, nil, nil)
		actRoth.Horizon.StartDate = "2026-09-15"
		actRoth.ExpectedNetWorthDelta = KnownBalance(USDFromCents(200_000))
		actRoth.TaxEffects = &ActionTaxEffects{
			TaxYear:                2026,
			OrdinaryIncomeDelta:    KnownBalance(USDFromCents(1_000_000)), // +$10,000.00
			TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
		}

		actNSO := testStrategyAction("act-nso", "equity_exercise", nil, nil, nil, nil, nil)
		actNSO.Horizon.StartDate = "2026-09-15"
		actNSO.ExpectedNetWorthDelta = KnownBalance(USDFromCents(500_000))
		actNSO.TaxEffects = &ActionTaxEffects{
			TaxYear:                2026,
			OrdinaryIncomeDelta:    KnownBalance(USDFromCents(1_500_000)), // +$15,000.00
			TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
		}

		req := EvaluateCompositeStrategiesRequest{
			AsOf:                          "2026-09-15",
			CashHorizonThroughMonth:       "2026-10",
			BaselineTaxableOrdinaryIncome: evalTestUSDPtr(20_140_000), // $201,400.00
			Actions:                       []CandidateFinancialAction{actRoth, actNSO},
			Strategies: []CompositeStrategy{
				{ID: "S-joint", Name: "Roth + NSO Joint", ActionIDs: []string{"act-roth", "act-nso"}},
				{ID: "S-roth", Name: "Roth Only", ActionIDs: []string{"act-roth"}},
				{ID: "S-nso", Name: "NSO Only", ActionIDs: []string{"act-nso"}},
			},
		}

		res, err := h.EvaluateCompositeStrategies(ctx, req)
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies(Case 3 $5,700): %v", err)
		}

		if bt, ok := res.Baseline.BaselineFederalOrdinaryTax.Value(); !ok || bt.Cents() != 3_373_200 {
			t.Fatalf("baseline federal ordinary tax = (%v, %v), want $33,732.00", bt, ok)
		}
		if dep, ok := res.Baseline.DeployableCash.Value(); !ok || dep.Cents() != 570_000 {
			t.Fatalf("baseline deployable cash = (%v, %v), want $5,700.00", dep, ok)
		}

		sJoint := findEvalByStrategyID(t, res.Evaluations, "S-joint")
		sRoth := findEvalByStrategyID(t, res.Evaluations, "S-roth")
		sNSO := findEvalByStrategyID(t, res.Evaluations, "S-nso")

		// S-joint fails closed: $5,800.00 joint tax > $5,700.00 deployable cash -> deficit $100.00!
		if sJoint.Feasible {
			t.Fatalf("expected S-joint to fail closed with $5,700 deployable vs $5,800 joint tax")
		}
		if sJoint.TaxSummary.StandaloneTaxSum.value.Cents() != 560_000 ||
			sJoint.TaxSummary.JointIncrementalTax.value.Cents() != 580_000 ||
			sJoint.TaxSummary.TaxInteractionDelta.value.Cents() != 20_000 {
			t.Fatalf("unexpected S-joint taxSummary: %+v", sJoint.TaxSummary)
		}
		if ct, ok := sJoint.CashFlowSummary.CashTaxOutflow.Value(); !ok || ct.Cents() != 580_000 {
			t.Fatalf("S-joint cashTaxOutflow = (%v, %v), want $5,800.00", ct, ok)
		}
		// Net worth adjusted for +$200.00 stacking penalty: $2,000 + $5,000 - $200 = $6,800.00.
		if nw, ok := sJoint.NetWorthImpact.Value(); !ok || nw.Cents() != 680_000 {
			t.Fatalf("S-joint netWorthImpact = (%v, %v), want $6,800.00", nw, ok)
		}
		vOver, ok := findViolationByCode(sJoint.Violations, StrategyViolationResourceOverallocated)
		if !ok || vOver.ExcessAmount == nil || vOver.ExcessAmount.Cents() != 10_000 {
			t.Fatalf("S-joint resource_overallocated = (%+v, %v), want deficit $100.00", vOver, ok)
		}
		vFloor, ok := findViolationByCode(sJoint.Violations, StrategyViolationMandateCashReserveBreach)
		if !ok || vFloor.ExcessAmount == nil || vFloor.ExcessAmount.Cents() != 10_000 {
			t.Fatalf("S-joint mandate_cash_reserve_breach = (%+v, %v), want breach $100.00", vFloor, ok)
		}
		if !slices.Equal(sJoint.TaxSummary.ExcludedTaxRegimes, DefaultExcludedTaxRegimes()) {
			t.Fatalf("excludedTaxRegimes = %v, want %v", sJoint.TaxSummary.ExcludedTaxRegimes, DefaultExcludedTaxRegimes())
		}

		// Both individual strategies are feasible: S-nso ($5,000 NW) ranks #1, S-roth ($2,000 NW) #2, S-joint #3.
		if !sNSO.Feasible || sNSO.Rank != 1 {
			t.Fatalf("S-nso = feasible:%v rank:%d, want true/1", sNSO.Feasible, sNSO.Rank)
		}
		if !sRoth.Feasible || sRoth.Rank != 2 {
			t.Fatalf("S-roth = feasible:%v rank:%d, want true/2", sRoth.Feasible, sRoth.Rank)
		}
		if sJoint.Rank != 3 {
			t.Fatalf("S-joint rank = %d, want 3", sJoint.Rank)
		}
		pairJointVsNSO := findPairwiseTradeoff(t, sJoint, "S-nso")
		if pairJointVsNSO.FeasibilityDiff != strategyFeasibilityInfeasibleVsFeasible {
			t.Fatalf("S-joint vs S-nso feasibilityDiff = %q, want infeasible_vs_feasible", pairJointVsNSO.FeasibilityDiff)
		}
		if taxDiff, ok := pairJointVsNSO.Delta.JointIncrementalTaxDelta.Value(); !ok || taxDiff.Cents() != 240_000 {
			t.Fatalf("S-joint vs S-nso jointTaxDelta = (%v, %v), want +$2,400.00", taxDiff, ok)
		}

		// Neighboring boundary: raise cash to $20,800.00 ($5,800.00 deployable) -> S-joint flips feasible!
		if _, err := h.SetOpeningCash(ctx, "2026-09-15", USDFromCents(2_080_000), cashRev); err != nil {
			t.Fatalf("SetOpeningCash($20,800): %v", err)
		}
		resExact, err := h.EvaluateCompositeStrategies(ctx, req)
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies(Case 3 $5,800): %v", err)
		}
		sJointExact := findEvalByStrategyID(t, resExact.Evaluations, "S-joint")
		if !sJointExact.Feasible || sJointExact.Rank != 1 || len(sJointExact.Violations) != 0 {
			t.Fatalf("expected S-joint to flip feasible and rank #1 at $5,800.00 deployable cash, got feasible=%v rank=%d violations=%+v", sJointExact.Feasible, sJointExact.Rank, sJointExact.Violations)
		}
	})

	t.Run("IncludeBaselineOpportunityActionsMergeAndUnknownActionRejection", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())
		seedExtractCandidateActionsHousehold(t, h)

		extracted, err := h.ExtractCandidateActions(ctx, ExtractCandidateActionsRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-07",
		})
		if err != nil {
			t.Fatalf("ExtractCandidateActions: %v", err)
		}
		if len(extracted.Actions) == 0 {
			t.Fatalf("expected extracted candidate actions from seeded household")
		}
		extID := extracted.Actions[0].ID

		customAct := testStrategyAction("act-custom-advisor", "custom_advisor_move", []ActionResourceEffect{
			{ResourceRef: "account:ira-42", Amount: USDFromCents(100_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		customAct.ExpectedNetWorthDelta = KnownBalance(USDFromCents(25_000))

		res, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
			AsOf:                              "2026-06-15",
			CashHorizonThroughMonth:           "2026-07",
			IncludeBaselineOpportunityActions: true,
			ResourceLimits: []StrategyResourceLimit{
				{ResourceRef: "account:ira-42", MaxDebit: USDFromCents(500_000), Timing: StrategyTimingUpfront},
			},
			Actions: []CandidateFinancialAction{customAct},
			Strategies: []CompositeStrategy{
				{ID: "S-merged", Name: "Extracted + Custom", ActionIDs: []string{extID, customAct.ID}},
				{ID: "S-custom-only", Name: "Custom Only", ActionIDs: []string{customAct.ID}},
			},
		})
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies(IncludeBaselineOpportunityActions): %v", err)
		}
		if len(res.Evaluations) != 2 {
			t.Fatalf("expected 2 evaluations, got %d", len(res.Evaluations))
		}
		sCustom := findEvalByStrategyID(t, res.Evaluations, "S-custom-only")
		if !sCustom.Feasible {
			t.Fatalf("expected S-custom-only feasible, got violations: %+v", sCustom.Violations)
		}

		// Unknown actionId when IncludeBaselineOpportunityActions is true must fail closed with RFC 6901 pointer.
		_, err = h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
			AsOf:                              "2026-06-15",
			CashHorizonThroughMonth:           "2026-07",
			IncludeBaselineOpportunityActions: true,
			Strategies: []CompositeStrategy{
				{ID: "S-bad", Name: "Bad Action Ref", ActionIDs: []string{"does-not-exist"}},
			},
		})
		if err == nil {
			t.Fatalf("expected error for unknown actionId")
		}
		if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/strategies/0/actionIds/0" {
			t.Fatalf("expected RFC 6901 pointer /strategies/0/actionIds/0, got (%q, %v) err=%v", ptr, ok, err)
		}
	})

	t.Run("RankingBasisAllFiveCriteriaAndDeterminism", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())

		if _, err := h.SetOpeningCash(ctx, "2026-06-15", USDFromCents(2_500_000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
			EffectiveAt: "2026-01-01",
			Payload: HouseholdGoal{
				ID:                "goal-essential",
				Name:              "Essential Emergency Goal",
				Category:          GoalCategoryEmergencyReserve,
				Priority:          GoalPriorityEssential,
				PriorityRank:      1,
				Status:            GoalStatusActive,
				Cadence:           GoalCadenceOneTime,
				TargetDate:        "2026-06-15",
				TargetAmountBasis: GoalTargetBasisNominal,
				TargetAmount:      KnownBalance(USDFromCents(500_000)),
				Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
				FundingSources:    []GoalFundingSource{},
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdGoal: %v", err)
		}

		// Actions with distinct goal shortfall reductions, net worth impacts, and blocking violations.
		actGoal3kNW2kA := testStrategyAction("act-g3-nw2-a", "goal_funding", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(300_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit},
		}, nil, []string{"goal-essential"}, nil, nil)
		actGoal3kNW2kA.ExpectedNetWorthDelta = KnownBalance(USDFromCents(200_000))

		actGoal3kNW2kB := testStrategyAction("act-g3-nw2-b", "goal_funding", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(300_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit},
		}, nil, []string{"goal-essential"}, nil, nil)
		actGoal3kNW2kB.ExpectedNetWorthDelta = KnownBalance(USDFromCents(200_000))

		actGoal3kNW1k := testStrategyAction("act-g3-nw1", "goal_funding", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(300_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit},
		}, nil, []string{"goal-essential"}, nil, nil)
		actGoal3kNW1k.ExpectedNetWorthDelta = KnownBalance(USDFromCents(100_000))

		actGoal1kNW5k := testStrategyAction("act-g1-nw5", "goal_funding", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(100_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit},
		}, nil, []string{"goal-essential"}, nil, nil)
		actGoal1kNW5k.ExpectedNetWorthDelta = KnownBalance(USDFromCents(500_000))

		actOverCash := testStrategyAction("act-over-cash", "goal_funding", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(3_000_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit},
		}, nil, []string{"goal-essential"}, nil, nil)
		actOverCash.ExpectedNetWorthDelta = KnownBalance(USDFromCents(900_000))

		actMissingDep := testStrategyAction("act-missing-dep", "goal_funding", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(3_000_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit},
		}, nil, []string{"goal-essential"}, []string{"act-g1-nw5"}, nil)
		actMissingDep.ExpectedNetWorthDelta = KnownBalance(USDFromCents(950_000))

		req := EvaluateCompositeStrategiesRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-07",
			Actions:                 []CandidateFinancialAction{actGoal3kNW2kA, actGoal3kNW2kB, actGoal3kNW1k, actGoal1kNW5k, actOverCash, actMissingDep},
			// Pass in reverse rank order to prove caller order is preserved.
			Strategies: []CompositeStrategy{
				{ID: "s-infeas-2viol", Name: "Infeasible 2 violations", ActionIDs: []string{"act-missing-dep"}},
				{ID: "s-infeas-1viol", Name: "Infeasible 1 violation", ActionIDs: []string{"act-over-cash"}},
				{ID: "s-low-goal", Name: "Low Goal High NW", ActionIDs: []string{"act-g1-nw5"}},
				{ID: "s-high-goal-low-nw", Name: "High Goal Low NW", ActionIDs: []string{"act-g3-nw1"}},
				{ID: "s-tie-b", Name: "Tie B", ActionIDs: []string{"act-g3-nw2-b"}},
				{ID: "s-tie-a", Name: "Tie A", ActionIDs: []string{"act-g3-nw2-a"}},
			},
		}

		res1, err := h.EvaluateCompositeStrategies(ctx, req)
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies(run 1): %v", err)
		}
		res2, err := h.EvaluateCompositeStrategies(ctx, req)
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies(run 2): %v", err)
		}
		j1, _ := json.Marshal(res1)
		j2, _ := json.Marshal(res2)
		if !bytes.Equal(j1, j2) {
			t.Fatalf("non-deterministic evaluation output across repeated runs")
		}

		wantRanks := map[string]int{
			"s-tie-a":            1, // feasible, 0 viol, $3k goal, $2k NW, "s-tie-a" < "s-tie-b"
			"s-tie-b":            2, // feasible, 0 viol, $3k goal, $2k NW, "s-tie-b"
			"s-high-goal-low-nw": 3, // feasible, 0 viol, $3k goal, $1k NW
			"s-low-goal":         4, // feasible, 0 viol, $1k goal, $5k NW
			"s-infeas-1viol":     5, // infeasible, 1 viol
			"s-infeas-2viol":     6, // infeasible, 2 viol
		}
		for id, wantRank := range wantRanks {
			ev := findEvalByStrategyID(t, res1.Evaluations, id)
			if ev.Rank != wantRank {
				t.Fatalf("strategy %q rank = %d, want %d (feasible=%v viols=%d)", id, ev.Rank, wantRank, ev.Feasible, len(ev.Violations))
			}
		}
	})

	t.Run("FailClosedLTCGLeavesCashTaxOutflowUnknownAndCompletenessPartial", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())
		if _, err := h.SetOpeningCash(ctx, "2026-09-15", USDFromCents(2_000_000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}

		actLTCG := testStrategyAction("act-ltcg", "taxable_sale", nil, nil, nil, nil, nil)
		actLTCG.Horizon.StartDate = "2026-09-15"
		actLTCG.TaxEffects = &ActionTaxEffects{
			TaxYear:                2026,
			LTCGDelta:              KnownBalance(USDFromCents(1_000_000)),
			TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
		}

		res, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
			AsOf:                          "2026-09-15",
			FilingStatus:                  "married_joint",
			BaselineTaxableOrdinaryIncome: evalTestUSDPtr(15_000_000),
			Actions:                       []CandidateFinancialAction{actLTCG},
			Strategies:                    []CompositeStrategy{{ID: "S-ltcg", Name: "LTCG Sale", ActionIDs: []string{"act-ltcg"}}},
		})
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies(LTCG): %v", err)
		}
		ev := res.Evaluations[0]
		if ev.Completeness != StrategyCompletenessPartial {
			t.Fatalf("completeness = %q, want partial", ev.Completeness)
		}
		if !slices.Contains(ev.UnsupportedElections, strategyUnsupportedFederalLTCGStacking) {
			t.Fatalf("unsupportedElections = %v, want %q", ev.UnsupportedElections, strategyUnsupportedFederalLTCGStacking)
		}
		if _, ok := ev.CashFlowSummary.CashTaxOutflow.Value(); ok {
			t.Fatalf("expected CashTaxOutflow to be unknown when cash-tax sufficiency is incomplete")
		}
	})

	t.Run("MonthlyCashFlowDeltaUnknownVsKnownAndPairwiseAntisymmetry", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())

		if _, err := h.SetOpeningCash(ctx, "2026-06-15", USDFromCents(2_000_000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		monthlyCapUSD := USDFromCents(100_000) // $1,000.00/mo
		if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
			EffectiveAt: "2026-01-01",
			Payload: BaselineFinancialPlan{
				ID:     BaselinePlanDefaultID,
				Name:   "Default Baseline",
				Status: BaselinePlanStatusActive,
				Bindings: BaselineObservationBindings{
					BudgetCashMode: BaselineBudgetCashModeNone,
					IncomeSource:   BaselineCashFlowSourceAssumptionOnly,
					ExpenseSource:  BaselineCashFlowSourceAssumptionOnly,
				},
				Assumptions: BaselinePlanAssumptions{
					HorizonMonths:                 120,
					AssumedMonthlySavingsCapacity: &monthlyCapUSD,
					AssumptionsReviewedAt:         "2026-06-01",
				},
			},
		}); err != nil {
			t.Fatalf("SaveBaselinePlan: %v", err)
		}

		// Unknown monthly delta and no monthly-savings resource effect: must stay unknown (never $0.00).
		actUnknown := testStrategyAction("act-monthly-unknown", "taxable_investment", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(100_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)

		// Explicit known $0.00 monthly delta: must stay distinct from unknown.
		actKnownZero := testStrategyAction("act-monthly-known-zero", "taxable_investment", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(100_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		actKnownZero.CashFlowImpact.MonthlyDelta = KnownBalance(USDFromCents(0))

		// Explicit known +$250.00/mo monthly delta.
		actKnownPos := testStrategyAction("act-monthly-known-pos", "mortgage_refinance", nil, nil, nil, nil, nil)
		actKnownPos.CashFlowImpact.MonthlyDelta = KnownBalance(USDFromCents(25_000))

		// Unknown CashFlowImpact.MonthlyDelta, but real monthly-savings debit of $400.00/mo -> derived -$400.00/mo.
		actDerivedOutflow := testStrategyAction("act-monthly-derived-debit", "goal_funding", []ActionResourceEffect{
			{ResourceRef: StrategyResourceMonthlySavingsCapacity, Amount: USDFromCents(40_000), Timing: StrategyTimingMonthly, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)

		// Unknown CashFlowImpact.MonthlyDelta, with offsetting monthly-savings debit & credit -> derived known $0.00/mo.
		actNetZeroDebit := testStrategyAction("act-monthly-net-debit", "goal_funding", []ActionResourceEffect{
			{ResourceRef: StrategyResourceMonthlySavingsCapacity, Amount: USDFromCents(30_000), Timing: StrategyTimingMonthly, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		actNetZeroCredit := testStrategyAction("act-monthly-net-credit", "expense_reduction", []ActionResourceEffect{
			{ResourceRef: StrategyResourceMonthlySavingsCapacity, Amount: USDFromCents(30_000), Timing: StrategyTimingMonthly, Direction: StrategyDirectionCredit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)

		res, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-07",
			// Include an un-triggered caller ResourceLimit on monthly-savings-capacity to
			// prove an empty limit entry does not fabricate a known $0.00 monthly delta.
			ResourceLimits: []StrategyResourceLimit{
				{ResourceRef: StrategyResourceMonthlySavingsCapacity, MaxDebit: USDFromCents(80_000), Timing: StrategyTimingMonthly},
			},
			Actions: []CandidateFinancialAction{
				actUnknown, actKnownZero, actKnownPos, actDerivedOutflow, actNetZeroDebit, actNetZeroCredit,
			},
			Strategies: []CompositeStrategy{
				{ID: "S-unknown", Name: "Unknown Monthly", ActionIDs: []string{"act-monthly-unknown"}},
				{ID: "S-known-zero", Name: "Known Zero Monthly", ActionIDs: []string{"act-monthly-known-zero"}},
				{ID: "S-known-pos", Name: "Known Positive Monthly", ActionIDs: []string{"act-monthly-known-pos"}},
				{ID: "S-derived-outflow", Name: "Derived Monthly Outflow", ActionIDs: []string{"act-monthly-derived-debit"}},
				{ID: "S-net-zero", Name: "Derived Net-Zero Monthly", ActionIDs: []string{"act-monthly-net-debit", "act-monthly-net-credit"}},
			},
		})
		if err != nil {
			t.Fatalf("EvaluateCompositeStrategies(monthly cash flow): %v", err)
		}

		sUnknown := findEvalByStrategyID(t, res.Evaluations, "S-unknown")
		sKnownZero := findEvalByStrategyID(t, res.Evaluations, "S-known-zero")
		sKnownPos := findEvalByStrategyID(t, res.Evaluations, "S-known-pos")
		sDerived := findEvalByStrategyID(t, res.Evaluations, "S-derived-outflow")
		sNetZero := findEvalByStrategyID(t, res.Evaluations, "S-net-zero")

		// 1. S-unknown: baseline and every pairwise monthlyCashFlowDelta (both directions) must stay unknown.
		if md, ok := sUnknown.CashFlowSummary.MonthlyDelta.Value(); ok {
			t.Fatalf("S-unknown cashFlowSummary.monthlyDelta = (%v, %v), want unknown", md, ok)
		}
		if md, ok := sUnknown.TradeoffsVsBaseline.MonthlyCashFlowDelta.Value(); ok {
			t.Fatalf("S-unknown tradeoffsVsBaseline.monthlyCashFlowDelta = (%v, %v), want unknown", md, ok)
		}
		for _, otherID := range []string{"S-known-zero", "S-known-pos", "S-derived-outflow", "S-net-zero"} {
			pForward := findPairwiseTradeoff(t, sUnknown, otherID)
			if md, ok := pForward.Delta.MonthlyCashFlowDelta.Value(); ok {
				t.Fatalf("S-unknown vs %s monthlyCashFlowDelta = (%v, %v), want unknown", otherID, md, ok)
			}
			other := findEvalByStrategyID(t, res.Evaluations, otherID)
			pReverse := findPairwiseTradeoff(t, other, "S-unknown")
			if md, ok := pReverse.Delta.MonthlyCashFlowDelta.Value(); ok {
				t.Fatalf("%s vs S-unknown monthlyCashFlowDelta = (%v, %v), want unknown", otherID, md, ok)
			}
		}

		// 2. Known zero, explicit known positive, derived debit outflow, and derived net-zero.
		if md, ok := sKnownZero.TradeoffsVsBaseline.MonthlyCashFlowDelta.Value(); !ok || md.Cents() != 0 {
			t.Fatalf("S-known-zero baseline monthlyCashFlowDelta = (%v, %v), want known $0.00", md, ok)
		}
		if md, ok := sKnownPos.TradeoffsVsBaseline.MonthlyCashFlowDelta.Value(); !ok || md.Cents() != 25_000 {
			t.Fatalf("S-known-pos baseline monthlyCashFlowDelta = (%v, %v), want known +$250.00", md, ok)
		}
		if md, ok := sDerived.CashFlowSummary.MonthlyDelta.Value(); ok {
			t.Fatalf("S-derived-outflow cashFlowSummary.monthlyDelta = (%v, %v), want unknown", md, ok)
		}
		if sDerived.CashFlowSummary.MonthlyOutflow.Cents() != 40_000 {
			t.Fatalf("S-derived-outflow monthlyOutflow = %s, want $400.00", sDerived.CashFlowSummary.MonthlyOutflow)
		}
		if md, ok := sDerived.TradeoffsVsBaseline.MonthlyCashFlowDelta.Value(); !ok || md.Cents() != -40_000 {
			t.Fatalf("S-derived-outflow baseline monthlyCashFlowDelta = (%v, %v), want known -$400.00", md, ok)
		}
		if !strings.Contains(sDerived.TradeoffsVsBaseline.Summary, "monthlyCashFlow -$400.00") {
			t.Fatalf("S-derived-outflow summary = %q, want monthlyCashFlow -$400.00", sDerived.TradeoffsVsBaseline.Summary)
		}
		if md, ok := sNetZero.TradeoffsVsBaseline.MonthlyCashFlowDelta.Value(); !ok || md.Cents() != 0 {
			t.Fatalf("S-net-zero baseline monthlyCashFlowDelta = (%v, %v), want known $0.00", md, ok)
		}

		// 3. Pairwise antisymmetry when both sides are known.
		assertPairwiseMonthly := func(a, b StrategyEvaluation, wantAB int64) {
			t.Helper()
			ab := findPairwiseTradeoff(t, a, b.StrategyID)
			ba := findPairwiseTradeoff(t, b, a.StrategyID)
			vAB, okAB := ab.Delta.MonthlyCashFlowDelta.Value()
			vBA, okBA := ba.Delta.MonthlyCashFlowDelta.Value()
			if !okAB || vAB.Cents() != wantAB {
				t.Fatalf("%s vs %s monthlyCashFlowDelta = (%v, %v), want %s", a.StrategyID, b.StrategyID, vAB, okAB, USDFromCents(wantAB))
			}
			if !okBA || vBA.Cents() != -wantAB {
				t.Fatalf("%s vs %s monthlyCashFlowDelta = (%v, %v), want %s (antisymmetric)", b.StrategyID, a.StrategyID, vBA, okBA, USDFromCents(-wantAB))
			}
		}
		assertPairwiseMonthly(sKnownPos, sDerived, 65_000)   // +$250 - (-$400) = +$650
		assertPairwiseMonthly(sKnownZero, sDerived, 40_000)  // $0 - (-$400) = +$400
		assertPairwiseMonthly(sKnownPos, sKnownZero, 25_000) // +$250 - $0 = +$250
		assertPairwiseMonthly(sNetZero, sDerived, 40_000)    // $0 - (-$400) = +$400
	})
}

func TestCompositeStrategyNegativeControls(t *testing.T) {
	ctx := t.Context()
	h := openTestHousehold(t, memory.New())

	// Seed shared household state:
	// - Opening cash $30,000.00, mandate floor $15,000.00 -> deployable $15,000.00
	// - Portfolio $200,000.00 (ACME $15,000 us_equity + VTI $105,000 us_equity + BND $80,000 bonds)
	//   -> 60% us_equity / 40% bonds, MaxSingleStockBps 1500 (exact max ACME buy = $17,647.05)
	// - Active loan "auto-1" with remaining principal $4,000.00
	// - Active baseline plan with monthly savings capacity $1,000.00
	if _, err := h.SetOpeningCash(ctx, "2026-06-15", USDFromCents(3_000_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		EffectiveAt: "2026-01-01",
		Payload: HouseholdMandate{
			CashReserveFloor:    USDFromCents(1_500_000),
			CashReserveTarget:   USDFromCents(2_000_000),
			MonthlyInvestTarget: USDFromCents(100_000),
			AllocationTargets: []MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 4000, BandBps: 500},
			},
			MaxSingleStockBps:           1500,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder:            []string{TaxPriorityEmergencyCash, TaxPriorityHighInterestDebt},
			AlertMaterialityUSD:         USDFromCents(10_000),
			FamilyPriorities:            []string{"Strict negative controls"},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "taxable-1",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Pat"},
			Institution: "Fidelity",
			Kind:        "brokerage",
			Balance:     KnownBalance(USDFromCents(20_000_000)),
			AsOf:        "2026-06-15",
			Holdings: []InvestmentHolding{
				{Name: "ACME Corp", Symbol: "ACME", AssetClass: "us_equity", Value: USDFromCents(1_500_000)},
				{Name: "US Total Market ETF", Symbol: "VTI", AssetClass: "us_equity", Value: USDFromCents(10_500_000)},
				{Name: "US Bond Index ETF", Symbol: "BND", AssetClass: "bonds", Value: USDFromCents(8_000_000)},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID:        "auto-1",
		Date:      "2026-01-01",
		Principal: USDFromCents(400_000),
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	monthlyCapUSD := USDFromCents(100_000) // $1,000.00/mo
	if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
		EffectiveAt: "2026-01-01",
		Payload: BaselineFinancialPlan{
			ID:     BaselinePlanDefaultID,
			Name:   "Default Baseline",
			Status: BaselinePlanStatusActive,
			Bindings: BaselineObservationBindings{
				BudgetCashMode: BaselineBudgetCashModeNone,
				IncomeSource:   BaselineCashFlowSourceAssumptionOnly,
				ExpenseSource:  BaselineCashFlowSourceAssumptionOnly,
			},
			Assumptions: BaselinePlanAssumptions{
				HorizonMonths:                 120,
				AssumedMonthlySavingsCapacity: &monthlyCapUSD,
				AssumptionsReviewedAt:         "2026-06-01",
			},
		},
	}); err != nil {
		t.Fatalf("SaveBaselinePlan: %v", err)
	}

	// Build actions covering all negative-control failure modes.
	actCash9k := testStrategyAction("act-cash-9k", "debt_extra_payment", []ActionResourceEffect{
		{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(900_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
	}, nil, nil, nil, nil)
	actCash7k := testStrategyAction("act-cash-7k", "education_529_contribution", []ActionResourceEffect{
		{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(700_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
	}, nil, nil, nil, nil)

	actMonthlyOver := testStrategyAction("act-monthly-over", "goal_funding", []ActionResourceEffect{
		{ResourceRef: StrategyResourceMonthlySavingsCapacity, Amount: USDFromCents(100_001), Timing: StrategyTimingMonthly, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
	}, nil, nil, nil, nil)

	actLoanOver := testStrategyAction("act-loan-over", "debt_extra_payment", []ActionResourceEffect{
		{ResourceRef: StrategyResourceLoanPrincipalPrefix + "auto-1", Amount: USDFromCents(400_001), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
	}, nil, nil, nil, nil)

	actIRAOver := testStrategyAction("act-ira-over", "ira_contribution", nil, nil, nil, nil, nil)
	actIRAOver.BucketEffects = []ActionBucketEffect{
		{BucketRef: "ira:2026:pat", TaxYear: 2026, Amount: USDFromCents(500_001), EffectiveDate: "2026-07-01", StatutoryRuleID: StatutoryRuleIRAContributionLimit, SubjectEntityID: "pat"},
	}
	actIRAOver.TaxEffects = &ActionTaxEffects{
		TaxYear:          2026,
		EligibilityFlags: []string{TaxEligibilityFlagTraditionalIRANondeductible},
	}

	act401kSuperOver := testStrategyAction("act-401k-super-over", "retirement_401k_contribution", nil, nil, nil, nil, nil)
	act401kSuperOver.BucketEffects = []ActionBucketEffect{
		{BucketRef: "401k:2026:sam", TaxYear: 2026, Amount: USDFromCents(3_575_001), EffectiveDate: "2026-07-01", StatutoryRuleID: StatutoryRuleElectiveDeferral401k, SubjectEntityID: "sam"},
	}

	actCustomBucketInWindow := testStrategyAction("act-q3-cap-breach", "advisor_custom", nil, nil, nil, nil, nil)
	actCustomBucketInWindow.BucketEffects = []ActionBucketEffect{
		{BucketRef: "q3-cap", TaxYear: 2026, Amount: USDFromCents(300_000), EffectiveDate: "2026-08-15"},
	}
	actCustomBucketOutWindow := testStrategyAction("act-q3-cap-outside", "advisor_custom", nil, nil, nil, nil, nil)
	actCustomBucketOutWindow.BucketEffects = []ActionBucketEffect{
		{BucketRef: "q3-cap", TaxYear: 2026, Amount: USDFromCents(300_000), EffectiveDate: "2026-10-01"},
	}

	actCustomResBreach := testStrategyAction("act-custom-res-breach", "advisor_custom", []ActionResourceEffect{
		{ResourceRef: "account:ira-42", Amount: USDFromCents(500_001), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-08-15"},
	}, nil, nil, nil, nil)

	// Worked Case 4 single-stock concentration boundary: $17,647.05 passes, $17,647.06 fails.
	actACMEPass := testStrategyAction("act-acme-pass", "taxable_investment", nil, []ActionPortfolioDelta{
		{AccountID: "taxable-1", AssetClass: "us_equity", Symbol: "ACME", AmountDelta: USDFromCents(1_764_705)},
	}, nil, nil, nil)
	actACMEFail := testStrategyAction("act-acme-fail", "taxable_investment", nil, []ActionPortfolioDelta{
		{AccountID: "taxable-1", AssetClass: "us_equity", Symbol: "ACME", AmountDelta: USDFromCents(1_764_706)},
	}, nil, nil, nil)

	// Allocation band breach under blocking_on_worsen (add $40,000 us_equity -> 66.67% > 65.00% band).
	actAllocBreach := testStrategyAction("act-alloc-breach", "taxable_investment", nil, []ActionPortfolioDelta{
		{AccountID: "taxable-1", AssetClass: "us_equity", AmountDelta: USDFromCents(4_000_000)},
	}, nil, nil, nil)

	// Mutually exclusive pair (declared only on act-refi-15 to test symmetrization).
	actRefi15 := testStrategyAction("act-refi-15", "mortgage_refinance", nil, nil, nil, nil, []string{"act-refi-30"})
	actRefi30 := testStrategyAction("act-refi-30", "mortgage_refinance", nil, nil, nil, nil, nil)

	// Missing prerequisite dependency.
	actBackdoorConvert := testStrategyAction("act-backdoor-convert", "roth_conversion", nil, nil, nil, []string{"act-nondeductible-ira"}, nil)
	actNonDedIRA := testStrategyAction("act-nondeductible-ira", "ira_contribution", nil, nil, nil, nil, nil)

	res, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
		AsOf:                    "2026-06-15",
		CashHorizonThroughMonth: "2026-07",
		TaxpayerBirthDates: map[string]string{
			"pat": "1974-03-10", // age 52 in 2026 -> IRA cap $8,600.00
			"sam": "1965-05-01", // age 61 in 2026 -> 401(k) super catch-up $35,750.00
		},
		YTDBuckets: []StrategyYTDBucketInput{
			{BucketRef: "ira:2026:pat", TaxYear: 2026, StatutoryRuleID: StatutoryRuleIRAContributionLimit, SubjectEntityID: "pat", EmployeeYTD: USDFromCents(360_000)},
		},
		ResourceLimits: []StrategyResourceLimit{
			{ResourceRef: "account:ira-42", MaxDebit: USDFromCents(500_000), Timing: StrategyTimingUpfront, StartDate: "2026-07-01", EndDate: "2026-09-30"},
		},
		BucketLimits: []StrategyBucketLimit{
			{BucketRef: "q3-cap", TaxYear: 2026, MaxTotal: USDFromCents(299_999), StartDate: "2026-07-01", EndDate: "2026-09-30"},
		},
		Actions: []CandidateFinancialAction{
			actCash9k, actCash7k, actMonthlyOver, actLoanOver, actIRAOver, act401kSuperOver,
			actCustomBucketInWindow, actCustomBucketOutWindow, actCustomResBreach,
			actACMEPass, actACMEFail, actAllocBreach, actRefi15, actRefi30, actBackdoorConvert, actNonDedIRA,
		},
		Strategies: []CompositeStrategy{
			{ID: "neg-double-cash", Name: "Double-Funded Cash", ActionIDs: []string{"act-cash-9k", "act-cash-7k"}},
			{ID: "neg-monthly-cap", Name: "Monthly Capacity Breach", ActionIDs: []string{"act-monthly-over"}},
			{ID: "neg-loan-overpay", Name: "Loan Overpayment", ActionIDs: []string{"act-loan-over"}},
			{ID: "neg-ira-cap", Name: "Statutory IRA Breach", ActionIDs: []string{"act-ira-over"}},
			{ID: "neg-401k-super", Name: "401k Super Catch-Up Breach", ActionIDs: []string{"act-401k-super-over"}},
			{ID: "neg-q3-bucket", Name: "Custom Time-Bounded Bucket Breach", ActionIDs: []string{"act-q3-cap-breach"}},
			{ID: "pos-q3-outside", Name: "Custom Bucket Outside Window", ActionIDs: []string{"act-q3-cap-outside"}},
			{ID: "neg-custom-res", Name: "Custom Resource Cap Breach", ActionIDs: []string{"act-custom-res-breach"}},
			{ID: "pos-acme-exact", Name: "Single-Stock Exact Max Pass", ActionIDs: []string{"act-acme-pass"}},
			{ID: "neg-acme-1c", Name: "Single-Stock Breach +1c", ActionIDs: []string{"act-acme-fail"}},
			{ID: "neg-alloc-band", Name: "Allocation Band Breach", ActionIDs: []string{"act-alloc-breach"}},
			{ID: "neg-mutex", Name: "Mutually Exclusive Pair", ActionIDs: []string{"act-refi-15", "act-refi-30"}},
			{ID: "neg-missing-dep", Name: "Missing Dependency", ActionIDs: []string{"act-backdoor-convert"}},
		},
	})
	if err != nil {
		t.Fatalf("EvaluateCompositeStrategies(negative controls): %v", err)
	}

	assertRejectedWithCode := func(strategyID, wantCode string) {
		t.Helper()
		ev := findEvalByStrategyID(t, res.Evaluations, strategyID)
		if ev.Feasible {
			t.Fatalf("negative control %q unexpectedly feasible", strategyID)
		}
		if _, ok := findViolationByCode(ev.Violations, wantCode); !ok {
			t.Fatalf("negative control %q violations = %+v, want code %q", strategyID, ev.Violations, wantCode)
		}
	}

	// 1. Double-funded cash + below-floor breach ($16,000 > $15,000 deployable).
	assertRejectedWithCode("neg-double-cash", StrategyViolationResourceOverallocated)
	assertRejectedWithCode("neg-double-cash", StrategyViolationMandateCashReserveBreach)
	// 2. Monthly savings capacity breach.
	assertRejectedWithCode("neg-monthly-cap", StrategyViolationMonthlySavingsCapacity)
	// 3. Debt overpayment breach.
	assertRejectedWithCode("neg-loan-overpay", StrategyViolationDebtOverpayment)
	// 4. Statutory cap breaches (2026 IRA + 401k age 60-63 super catch-up).
	assertRejectedWithCode("neg-ira-cap", StrategyViolationContributionLimitExceeded)
	assertRejectedWithCode("neg-401k-super", StrategyViolationContributionLimitExceeded)
	// 5. Custom time-bounded bucket & resource cap breaches (and outside-window positive control).
	assertRejectedWithCode("neg-q3-bucket", StrategyViolationBucketLimitExceeded)
	if posQ3 := findEvalByStrategyID(t, res.Evaluations, "pos-q3-outside"); !posQ3.Feasible {
		t.Fatalf("pos-q3-outside should be feasible outside Q3 window, got violations: %+v", posQ3.Violations)
	}
	assertRejectedWithCode("neg-custom-res", StrategyViolationResourceOverallocated)
	// 6. Portfolio mandate single-stock concentration (+1c boundary) and allocation band breach.
	if posACME := findEvalByStrategyID(t, res.Evaluations, "pos-acme-exact"); !posACME.Feasible {
		t.Fatalf("pos-acme-exact ($17,647.05) should pass maxSingleStockBps=1500, got violations: %+v", posACME.Violations)
	}
	assertRejectedWithCode("neg-acme-1c", StrategyViolationMandateSingleStockBreach)
	assertRejectedWithCode("neg-alloc-band", StrategyViolationMandateAllocationBandBreach)
	// 7. Mutually exclusive pair (symmetric).
	assertRejectedWithCode("neg-mutex", StrategyViolationMutuallyExclusiveActions)
	// 8. Missing dependency.
	assertRejectedWithCode("neg-missing-dep", StrategyViolationMissingActionDependency)
}

func TestStrategyKindInvariance(t *testing.T) {
	// End-to-end INV-0009-01 verification: mutating descriptive action.Kind
	// across ALL constraint domains (generic resource ledger, statutory caps,
	// custom time-bounded limits, non-additive tax stacking + cash-tax feedback,
	// portfolio mandate concentration/bands, C10 goal contention, action DAG)
	// produces byte-identical feasibility, violations, ledgers, taxSummary,
	// tradeoffs, and rank.
	ctx := t.Context()
	h := openTestHousehold(t, memory.New())

	if _, err := h.SetOpeningCash(ctx, "2026-08-15", USDFromCents(2_500_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		EffectiveAt: "2026-01-01",
		Payload: HouseholdMandate{
			CashReserveFloor:    USDFromCents(1_500_000),
			CashReserveTarget:   USDFromCents(2_000_000),
			MonthlyInvestTarget: USDFromCents(100_000),
			AllocationTargets: []MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 4000, BandBps: 500},
			},
			MaxSingleStockBps:           1500,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder:            []string{TaxPriorityEmergencyCash, TaxPriorityHSA},
			AlertMaterialityUSD:         USDFromCents(10_000),
			FamilyPriorities:            []string{"Kind invariance"},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}
	if _, err := h.SaveTaxYearPosition(ctx, SaveTaxYearPositionRequest{
		EffectiveAt: "2026-08-15",
		Payload:     TaxYearPosition{TaxYear: 2026, FilingStatus: "married_joint"},
	}); err != nil {
		t.Fatalf("SaveTaxYearPosition: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-1",
			Name:        "Brokerage",
			Owners:      []string{"Pat"},
			Institution: "Fidelity",
			Kind:        "brokerage",
			Balance:     KnownBalance(USDFromCents(20_000_000)),
			AsOf:        "2026-08-15",
			Holdings: []InvestmentHolding{
				{Name: "ACME Corp", Symbol: "ACME", AssetClass: "us_equity", Value: USDFromCents(1_500_000)},
				{Name: "US Total Market ETF", Symbol: "VTI", AssetClass: "us_equity", Value: USDFromCents(10_500_000)},
				{Name: "US Bond Index ETF", Symbol: "BND", AssetClass: "bonds", Value: USDFromCents(8_000_000)},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
		EffectiveAt: "2026-01-01",
		Payload: HouseholdGoal{
			ID:                "goal-ess",
			Name:              "Essential Tuition",
			Category:          GoalCategoryEducation,
			Priority:          GoalPriorityEssential,
			PriorityRank:      1,
			Status:            GoalStatusActive,
			Cadence:           GoalCadenceOneTime,
			TargetDate:        "2026-08-15",
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetAmount:      KnownBalance(USDFromCents(500_000)),
			Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
			FundingSources:    []GoalFundingSource{},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdGoal(essential): %v", err)
	}
	if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
		EffectiveAt: "2026-01-01",
		Payload: HouseholdGoal{
			ID:                "goal-disc",
			Name:              "Discretionary Travel",
			Category:          GoalCategoryDiscretionary,
			Priority:          GoalPriorityAspirational,
			PriorityRank:      2,
			Status:            GoalStatusActive,
			Cadence:           GoalCadenceOneTime,
			TargetDate:        "2026-08-15",
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetAmount:      KnownBalance(USDFromCents(200_000)),
			Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFlexible, TimingFlexibility: GoalTimingFlexibilityFixed},
			FundingSources:    []GoalFundingSource{},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdGoal(discretionary): %v", err)
	}

	buildReq := func(kinds [5]string) EvaluateCompositeStrategiesRequest {
		a1 := testStrategyAction("act-1", kinds[0], []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(300_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-08-15"},
			{ResourceRef: "account:ira-42", Amount: USDFromCents(200_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-08-15"},
		}, nil, []string{"goal-ess"}, nil, nil)
		a1.Horizon.StartDate = "2026-08-15"
		a1.ExpectedNetWorthDelta = KnownBalance(USDFromCents(120_000))
		a1.BucketEffects = []ActionBucketEffect{
			{BucketRef: "hsa:2026:pat", TaxYear: 2026, Amount: USDFromCents(300_000), EffectiveDate: "2026-08-15", StatutoryRuleID: StatutoryRuleHSAContributionLimit, SubjectEntityID: "pat"},
			{BucketRef: "q3-cap", TaxYear: 2026, Amount: USDFromCents(300_000), EffectiveDate: "2026-08-15"},
		}
		a1.TaxEffects = &ActionTaxEffects{
			TaxYear:                2026,
			OrdinaryIncomeDelta:    KnownBalance(USDFromCents(1_000_000)),
			TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
		}

		a2 := testStrategyAction("act-2", kinds[1], []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(200_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-08-15"},
		}, []ActionPortfolioDelta{
			{AccountID: "brok-1", AssetClass: "us_equity", Symbol: "ACME", AmountDelta: USDFromCents(200_000)},
		}, []string{"goal-disc"}, nil, nil)
		a2.Horizon.StartDate = "2026-08-15"
		a2.ExpectedNetWorthDelta = KnownBalance(USDFromCents(180_000))
		a2.TaxEffects = &ActionTaxEffects{
			TaxYear:                2026,
			OrdinaryIncomeDelta:    KnownBalance(USDFromCents(1_500_000)),
			TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
		}

		a3 := testStrategyAction("act-3", kinds[2], []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(350_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-08-15"},
		}, []ActionPortfolioDelta{
			{AccountID: "brok-1", AssetClass: "us_equity", Symbol: "ACME", AmountDelta: USDFromCents(1_800_000)},
		}, nil, nil, []string{"act-4"})
		a3.Horizon.StartDate = "2026-08-15"
		a3.ExpectedNetWorthDelta = KnownBalance(USDFromCents(50_000))

		a4 := testStrategyAction("act-4", kinds[3], nil, nil, nil, []string{"act-5"}, nil)
		a4.Horizon.StartDate = "2026-08-15"
		a5 := testStrategyAction("act-5", kinds[4], []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(100_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-08-15"},
		}, nil, []string{"goal-ess"}, nil, nil)
		a5.Horizon.StartDate = "2026-08-15"
		a5.ExpectedNetWorthDelta = KnownBalance(USDFromCents(40_000))

		return EvaluateCompositeStrategiesRequest{
			AsOf:                          "2026-08-15",
			CashHorizonThroughMonth:       "2026-09",
			BaselineTaxableOrdinaryIncome: evalTestUSDPtr(20_140_000),
			TaxpayerBirthDates:            map[string]string{"pat": "1984-04-01"},
			HSACoverageTier:               map[string]string{"pat": StrategyHSACoverageFamily},
			YTDBuckets: []StrategyYTDBucketInput{
				{BucketRef: "hsa:2026:pat", TaxYear: 2026, StatutoryRuleID: StatutoryRuleHSAContributionLimit, SubjectEntityID: "pat", EmployeeYTD: USDFromCents(300_000), EmployerYTD: evalTestUSDPtr(250_000)},
			},
			ResourceLimits: []StrategyResourceLimit{
				{ResourceRef: "account:ira-42", MaxDebit: USDFromCents(500_000), Timing: StrategyTimingUpfront, StartDate: "2026-07-01", EndDate: "2026-09-30"},
			},
			BucketLimits: []StrategyBucketLimit{
				{BucketRef: "q3-cap", TaxYear: 2026, MaxTotal: USDFromCents(299_999), StartDate: "2026-07-01", EndDate: "2026-09-30"},
			},
			Actions: []CandidateFinancialAction{a1, a2, a3, a4, a5},
			Strategies: []CompositeStrategy{
				{ID: "S-stack", Name: "Tax + Bucket + Goal", ActionIDs: []string{"act-1", "act-2"}},
				{ID: "S-feasible", Name: "Feasible Goal + Tax", ActionIDs: []string{"act-2", "act-5"}},
				{ID: "S-breach-dag", Name: "Concentration + DAG", ActionIDs: []string{"act-3", "act-4"}},
			},
		}
	}

	resDomainKinds, err := h.EvaluateCompositeStrategies(ctx, buildReq([5]string{
		"hsa_contribution",
		"roth_conversion",
		"taxable_investment",
		"mortgage_refinance",
		"debt_extra_payment",
	}))
	if err != nil {
		t.Fatalf("EvaluateCompositeStrategies(domain kinds): %v", err)
	}

	resMutatedKinds, err := h.EvaluateCompositeStrategies(ctx, buildReq([5]string{
		"advisor_custom_alpha",
		"",
		"charitable_gift",
		"completely_unrelated_slug",
		"z9_custom_beta",
	}))
	if err != nil {
		t.Fatalf("EvaluateCompositeStrategies(mutated kinds): %v", err)
	}

	// INV-0009-01: Constraint evaluation, baseline, tradeoffs, and ranking must
	// be byte-identical regardless of descriptive action.Kind. Receipt action and
	// strategy digests intentionally bind the canonical action payload (including
	// Kind) per INV-0009-04, while receipt feasibility/context/revisions match.
	if !reflect.DeepEqual(resDomainKinds.Baseline, resMutatedKinds.Baseline) ||
		!reflect.DeepEqual(resDomainKinds.Evaluations, resMutatedKinds.Evaluations) ||
		!reflect.DeepEqual(resDomainKinds.RankingBasis, resMutatedKinds.RankingBasis) ||
		!reflect.DeepEqual(resDomainKinds.Receipt.EvaluatedStrategyIDs, resMutatedKinds.Receipt.EvaluatedStrategyIDs) ||
		!reflect.DeepEqual(resDomainKinds.Receipt.FeasibleStrategyIDs, resMutatedKinds.Receipt.FeasibleStrategyIDs) ||
		!reflect.DeepEqual(resDomainKinds.Receipt.EvaluationContext, resMutatedKinds.Receipt.EvaluationContext) ||
		!reflect.DeepEqual(resDomainKinds.Receipt.BoundRevisions, resMutatedKinds.Receipt.BoundRevisions) {
		t.Fatalf("INV-0009-01 violated: mutating action.Kind changed EvaluateCompositeStrategies evaluation outcome")
	}
	if resDomainKinds.Receipt.ActionCatalogDigest == resMutatedKinds.Receipt.ActionCatalogDigest ||
		resDomainKinds.Receipt.IntegrityDigest == resMutatedKinds.Receipt.IntegrityDigest {
		t.Fatalf("INV-0009-04 violated: receipt digest did not change when action.Kind payload changed")
	}
	noReceiptDomain := resDomainKinds
	noReceiptDomain.Receipt = StrategyEvaluationReceipt{}
	noReceiptMutated := resMutatedKinds
	noReceiptMutated.Receipt = StrategyEvaluationReceipt{}
	b1, err := json.Marshal(noReceiptDomain)
	if err != nil {
		t.Fatalf("marshal domain kinds: %v", err)
	}
	b2, err := json.Marshal(noReceiptMutated)
	if err != nil {
		t.Fatalf("marshal mutated kinds: %v", err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatalf("INV-0009-01 violated: JSON bytes differ after mutating action.Kind")
	}
	// Sanity-check that our scenario actually exercised multiple constraints (not vacuously empty).
	sStack := findEvalByStrategyID(t, resDomainKinds.Evaluations, "S-stack")
	if sStack.Feasible || len(sStack.Violations) < 2 || len(sStack.Warnings) == 0 {
		t.Fatalf("expected S-stack to exercise violations & warnings, got feasible=%v viols=%+v warns=%+v", sStack.Feasible, sStack.Violations, sStack.Warnings)
	}
	if sStack.TaxSummary.TaxInteractionDelta.value.Cents() != 20_000 {
		t.Fatalf("expected non-zero tax interaction in kind-invariance test, got %+v", sStack.TaxSummary)
	}
}

func TestStrategyWriterSpyZeroWrites(t *testing.T) {
	// INV-0009-05 / INV-0009-06: prove zero storage mutations and unchanged
	// HouseholdState.Digest across ExtractCandidateActions and
	// EvaluateCompositeStrategies (both with and without baseline extraction,
	// plus error paths), with each operation executing inside ONE h.db.View.
	ctx := t.Context()
	spy := &strategyReadWriteSpyStore{inner: memory.New()}
	h := openTestHousehold(t, spy)
	seedExtractCandidateActionsHousehold(t, h)

	stateBefore, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("HouseholdState(before): %v", err)
	}

	updatesBefore := spy.updateCalls.Load()
	viewsBefore := spy.viewCalls.Load()

	// 1. ExtractCandidateActions -> 0 Update calls, 1 View call.
	extRes, err := h.ExtractCandidateActions(ctx, ExtractCandidateActionsRequest{
		AsOf:                    "2026-06-15",
		CashHorizonThroughMonth: "2026-07",
	})
	if err != nil {
		t.Fatalf("ExtractCandidateActions: %v", err)
	}
	if spy.updateCalls.Load() != updatesBefore {
		t.Fatalf("ExtractCandidateActions performed %d storage writes, want 0", spy.updateCalls.Load()-updatesBefore)
	}
	if spy.viewCalls.Load()-viewsBefore != 1 {
		t.Fatalf("ExtractCandidateActions performed %d View calls, want 1", spy.viewCalls.Load()-viewsBefore)
	}

	// 2. EvaluateCompositeStrategies (caller-supplied actions) -> 0 Update calls, 1 View call.
	actA := testStrategyAction("spy-a", "debt_extra_payment", []ActionResourceEffect{
		{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(100_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
	}, nil, nil, nil, nil)
	actB := testStrategyAction("spy-b", "roth_conversion", []ActionResourceEffect{
		{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(5_000_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
	}, nil, nil, nil, nil)
	actB.TaxEffects = &ActionTaxEffects{
		TaxYear:                2026,
		OrdinaryIncomeDelta:    KnownBalance(USDFromCents(500_000)),
		TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
	}

	viewsBefore = spy.viewCalls.Load()
	evalWithDraftsRes, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
		AsOf:                          "2026-06-15",
		CashHorizonThroughMonth:       "2026-07",
		FilingStatus:                  "married_joint",
		BaselineTaxableOrdinaryIncome: evalTestUSDPtr(15_000_000),
		IncludeDecisionDrafts:         true,
		Actions:                       []CandidateFinancialAction{actA, actB},
		Strategies: []CompositeStrategy{
			{ID: "S-ok", Name: "Feasible", ActionIDs: []string{"spy-a"}},
			{ID: "S-over", Name: "Infeasible", ActionIDs: []string{"spy-a", "spy-b"}},
		},
	})
	if err != nil {
		t.Fatalf("EvaluateCompositeStrategies(caller actions): %v", err)
	}
	if spy.updateCalls.Load() != updatesBefore {
		t.Fatalf("EvaluateCompositeStrategies(caller actions) performed %d writes, want 0", spy.updateCalls.Load()-updatesBefore)
	}
	if spy.viewCalls.Load()-viewsBefore != 1 {
		t.Fatalf("EvaluateCompositeStrategies(caller actions) performed %d View calls, want 1", spy.viewCalls.Load()-viewsBefore)
	}

	// 2b. CheckStrategyStaleness -> 0 Update calls, 1 View call.
	viewsBefore = spy.viewCalls.Load()
	if _, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
		AsOf:     "2026-06-15",
		Receipt:  evalWithDraftsRes.Receipt,
		Actions:  []CandidateFinancialAction{actA, actB},
		Strategy: &CompositeStrategy{ID: "S-ok", Name: "Feasible", ActionIDs: []string{"spy-a"}},
	}); err != nil {
		t.Fatalf("CheckStrategyStaleness: %v", err)
	}
	if spy.updateCalls.Load() != updatesBefore {
		t.Fatalf("CheckStrategyStaleness performed %d writes, want 0", spy.updateCalls.Load()-updatesBefore)
	}
	if spy.viewCalls.Load()-viewsBefore != 1 {
		t.Fatalf("CheckStrategyStaleness performed %d View calls, want 1", spy.viewCalls.Load()-viewsBefore)
	}

	// 3. EvaluateCompositeStrategies (IncludeBaselineOpportunityActions: true) -> 0 Update calls, 1 View call.
	actionIDs := []string{"spy-a"}
	if len(extRes.Actions) > 0 {
		actionIDs = append(actionIDs, extRes.Actions[0].ID)
	}
	viewsBefore = spy.viewCalls.Load()
	if _, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
		AsOf:                              "2026-06-15",
		CashHorizonThroughMonth:           "2026-07",
		IncludeBaselineOpportunityActions: true,
		Actions:                           []CandidateFinancialAction{actA},
		Strategies: []CompositeStrategy{
			{ID: "S-merged", Name: "Merged", ActionIDs: actionIDs},
		},
	}); err != nil {
		t.Fatalf("EvaluateCompositeStrategies(merged): %v", err)
	}
	if spy.updateCalls.Load() != updatesBefore {
		t.Fatalf("EvaluateCompositeStrategies(merged) performed %d writes, want 0", spy.updateCalls.Load()-updatesBefore)
	}
	if spy.viewCalls.Load()-viewsBefore != 1 {
		t.Fatalf("EvaluateCompositeStrategies(merged) performed %d View calls, want 1", spy.viewCalls.Load()-viewsBefore)
	}

	// 4. Error path -> 0 Update calls.
	if _, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
		AsOf:                              "2026-06-15",
		IncludeBaselineOpportunityActions: true,
		Strategies:                        []CompositeStrategy{{ID: "S-err", Name: "Missing", ActionIDs: []string{"no-such-action"}}},
	}); err == nil {
		t.Fatalf("expected error on missing actionId")
	}
	if spy.updateCalls.Load() != updatesBefore {
		t.Fatalf("EvaluateCompositeStrategies(error path) performed %d writes, want 0", spy.updateCalls.Load()-updatesBefore)
	}

	stateAfter, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("HouseholdState(after): %v", err)
	}
	if stateAfter.Digest != stateBefore.Digest {
		t.Fatalf("HouseholdState.Digest mutated: before=%s after=%s", stateBefore.Digest, stateAfter.Digest)
	}
}
