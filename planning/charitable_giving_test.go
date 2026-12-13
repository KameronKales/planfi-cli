package planning

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

func findCharitableStrategy(t *testing.T, res CharitableGivingComparisonResult, id string) CharitableStrategyResult {
	t.Helper()
	for _, s := range res.Strategies {
		if s.Strategy == id {
			return s
		}
	}
	t.Fatalf("strategy %q not found in result", id)
	return CharitableStrategyResult{}
}

func assertCharitableAccountingIdentities(t *testing.T, res CharitableGivingComparisonResult) {
	t.Helper()
	if res.Status != "complete" {
		t.Fatalf("status = %q, want complete", res.Status)
	}
	if res.Baseline == nil {
		t.Fatal("baseline is nil")
	}
	if res.Baseline.TotalCombinedCost.Cents() != res.Baseline.TotalFederalTax.Cents()+res.Baseline.TotalIRMAASurcharge.Cents() {
		t.Fatalf("baseline combined cost = %s, want %s + %s",
			res.Baseline.TotalCombinedCost, res.Baseline.TotalFederalTax, res.Baseline.TotalIRMAASurcharge)
	}
	if len(res.Strategies) != 5 {
		t.Fatalf("len(strategies) = %d, want 5", len(res.Strategies))
	}
	expectedRank := 1
	seenIneligible := false
	for i, s := range res.Strategies {
		if !s.Eligible {
			seenIneligible = true
			if s.Rank != nil {
				t.Fatalf("strategy[%d] %s ineligible but has rank %d", i, s.Strategy, *s.Rank)
			}
			if s.IneligibleReason == "" {
				t.Fatalf("strategy[%d] %s ineligible but missing ineligibleReason", i, s.Strategy)
			}
			continue
		}
		if seenIneligible {
			t.Fatalf("eligible strategy %s appeared after ineligible strategy", s.Strategy)
		}
		if s.Rank == nil || *s.Rank != expectedRank {
			t.Fatalf("strategy %s rank = %v, want %d", s.Strategy, s.Rank, expectedRank)
		}
		expectedRank++
		if s.TotalCharitableGiving != res.TotalCharitableTarget {
			t.Fatalf("strategy %s TotalCharitableGiving = %s, want TotalCharitableTarget %s",
				s.Strategy, s.TotalCharitableGiving, res.TotalCharitableTarget)
		}
		wantBenefit := s.CurrentTaxSavings.Cents() + s.IRMAASavings.Cents() + s.AvoidedCapitalGainsTax.Cents() + s.AvoidedEmbeddedIRATax.Cents()
		if s.TotalTaxBenefit.Cents() != wantBenefit {
			t.Fatalf("strategy %s TotalTaxBenefit = %s, want %s (current=%s irmaa=%s ltcg=%s ira=%s)",
				s.Strategy, s.TotalTaxBenefit, USDFromCents(wantBenefit),
				s.CurrentTaxSavings, s.IRMAASavings, s.AvoidedCapitalGainsTax, s.AvoidedEmbeddedIRATax)
		}
		wantNetCost := s.TotalCharitableGiving.Cents() - s.TotalTaxBenefit.Cents()
		if s.NetAfterTaxCost.Cents() != wantNetCost {
			t.Fatalf("strategy %s NetAfterTaxCost = %s, want %s",
				s.Strategy, s.NetAfterTaxCost, USDFromCents(wantNetCost))
		}
		wantGivenSum := s.TotalCashGiven.Cents() + s.TotalAppreciatedFMVGiven.Cents() + s.TotalQCDGiven.Cents()
		if wantGivenSum != s.TotalCharitableGiving.Cents() {
			t.Fatalf("strategy %s funding sum = %s, want %s",
				s.Strategy, USDFromCents(wantGivenSum), s.TotalCharitableGiving)
		}
		if len(s.Years) != res.Years {
			t.Fatalf("strategy %s len(Years) = %d, want %d", s.Strategy, len(s.Years), res.Years)
		}
	}
	if res.RecommendedStrategy != res.Strategies[0].Strategy {
		t.Fatalf("recommendedStrategy = %q, want %q", res.RecommendedStrategy, res.Strategies[0].Strategy)
	}
}

func TestCompareCharitableGivingCaseB_NonItemizerCashVsDAF(t *testing.T) {
	ctx := context.Background()

	// Case B: Single, age 40, 1 year, $100,000 ordinary income, $1,500 annual giving.
	req1 := CharitableGivingComparisonRequest{
		FirstCalendarYear:  2026,
		Years:              1,
		FilingStatus:       "single",
		TaxpayerBirthDates: []string{"1986-06-15"},
		AnnualGiving:       USDFromCents(1500_00),
		OrdinaryIncome:     USDFromCents(100000_00),
	}
	res1, err := CompareCharitableGiving(ctx, req1)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case B 1yr): %v", err)
	}
	assertCharitableAccountingIdentities(t, res1)

	if res1.BunchYears != 2 {
		t.Fatalf("1-yr default bunchYears = %d, want 2", res1.BunchYears)
	}
	if res1.Baseline.TotalFederalTax != USDFromCents(13170_00) {
		t.Fatalf("Case B baseline tax = %s, want 13170.00", res1.Baseline.TotalFederalTax)
	}
	annualCash := findCharitableStrategy(t, res1, CharitableStrategyAnnualCash)
	if !annualCash.Eligible || annualCash.Rank == nil || *annualCash.Rank != 1 {
		t.Fatalf("annual_cash = %+v, want eligible rank 1", annualCash)
	}
	if annualCash.Years[0].DeductionMethod != "standard" {
		t.Fatalf("annual_cash method = %q, want standard", annualCash.Years[0].DeductionMethod)
	}
	if annualCash.Years[0].NonItemizerCashDeduction != USDFromCents(1000_00) {
		t.Fatalf("annual_cash nonItemizerCashDeduction = %s, want 1000.00", annualCash.Years[0].NonItemizerCashDeduction)
	}
	if annualCash.CurrentTaxSavings != USDFromCents(220_00) {
		t.Fatalf("annual_cash currentTaxSavings = %s, want 220.00", annualCash.CurrentTaxSavings)
	}
	if cashDAF := findCharitableStrategy(t, res1, CharitableStrategyCashDAFBunching); cashDAF.Eligible || cashDAF.IneligibleReason != CharitableIneligibleHorizonTooShort {
		t.Fatalf("1-yr cash_daf_bunching = %+v, want ineligible horizon_too_short_for_bunching", cashDAF)
	}
	if lots := findCharitableStrategy(t, res1, CharitableStrategyAppreciatedLots); lots.Eligible || lots.IneligibleReason != CharitableIneligibleNoAppreciatedLots {
		t.Fatalf("appreciated_lots = %+v, want ineligible no_appreciated_ltcg_lots", lots)
	}
	if qcd := findCharitableStrategy(t, res1, CharitableStrategyQCD); qcd.Eligible || qcd.IneligibleReason != CharitableIneligibleNoTraditionalIRA {
		t.Fatalf("qcd = %+v, want ineligible no_traditional_ira", qcd)
	}

	// 2-year DAF & non-cash property control: $1,500/yr bunched to $3,000 DAF (< $16,100 std)
	// gets strictly $0.00 under IRC §170(p), while annual_cash gets $220.00/yr = $440.00.
	// Appreciated property also gets strictly $0.00 under IRC §170(p).
	req2 := CharitableGivingComparisonRequest{
		FirstCalendarYear:  2026,
		Years:              2,
		BunchYears:         2,
		FilingStatus:       "single",
		TaxpayerBirthDates: []string{"1986-06-15"},
		AnnualGiving:       USDFromCents(1500_00),
		OrdinaryIncome:     USDFromCents(100000_00),
		AppreciatedLots: []CharitableAppreciatedLot{
			{
				ID:          "lot-small",
				Symbol:      "VTI",
				Acquired:    "2020-01-15",
				CostBasis:   USDFromCents(2000_00),
				MarketValue: USDFromCents(3000_00),
			},
		},
	}
	res2, err := CompareCharitableGiving(ctx, req2)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case B 2yr DAF): %v", err)
	}
	assertCharitableAccountingIdentities(t, res2)

	daf := findCharitableStrategy(t, res2, CharitableStrategyCashDAFBunching)
	if !daf.Eligible {
		t.Fatalf("2-yr cash_daf_bunching should be eligible")
	}
	if daf.Years[0].NonItemizerCashDeduction != USDFromCents(0) || daf.CurrentTaxSavings != USDFromCents(0) {
		t.Fatalf("DAF cash got non-itemizer deduction=%s savings=%s, want 0.00/0.00",
			daf.Years[0].NonItemizerCashDeduction, daf.CurrentTaxSavings)
	}
	cash2 := findCharitableStrategy(t, res2, CharitableStrategyAnnualCash)
	if cash2.CurrentTaxSavings != USDFromCents(440_00) {
		t.Fatalf("2-yr annual_cash savings = %s, want 440.00", cash2.CurrentTaxSavings)
	}
	prop2 := findCharitableStrategy(t, res2, CharitableStrategyAppreciatedLots)
	if prop2.Years[0].NonItemizerCashDeduction != USDFromCents(0) || prop2.CurrentTaxSavings != USDFromCents(0) {
		t.Fatalf("appreciated_lots non-itemizer deduction=%s currentTaxSavings=%s, want 0.00/0.00",
			prop2.Years[0].NonItemizerCashDeduction, prop2.CurrentTaxSavings)
	}
	if prop2.AvoidedCapitalGainsTax != USDFromCents(150_00) {
		t.Fatalf("appreciated_lots avoidedCapitalGainsTax = %s, want 150.00 (15%% of $1,000 gain)", prop2.AvoidedCapitalGainsTax)
	}
	if res2.RecommendedStrategy != CharitableStrategyAnnualCash {
		t.Fatalf("recommended = %q, want annual_cash ($440 > $150 > $0)", res2.RecommendedStrategy)
	}
}

func TestCompareCharitableGivingCaseC_TopBracketSection68AndAppreciatedLots(t *testing.T) {
	ctx := context.Background()

	// Case C: MFJ, age 50, 1 year, $900,000 ordinary income, $40,000 other itemized,
	// $50,000 annual giving, appreciated LTCG lot $50,000 FMV / $10,000 basis ($40,000 gain).
	req := CharitableGivingComparisonRequest{
		FirstCalendarYear:       2026,
		Years:                   1,
		FilingStatus:            "married_joint",
		TaxpayerBirthDates:      []string{"1976-05-01", "1976-08-01"},
		AnnualGiving:            USDFromCents(50000_00),
		OrdinaryIncome:          USDFromCents(900000_00),
		OtherItemizedDeductions: USDFromCents(40000_00),
		AppreciatedLots: []CharitableAppreciatedLot{
			{
				ID:          "lot-c",
				Symbol:      "VOO",
				Acquired:    "2021-03-01",
				CostBasis:   USDFromCents(10000_00),
				MarketValue: USDFromCents(50000_00),
			},
		},
	}
	res, err := CompareCharitableGiving(ctx, req)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case C): %v", err)
	}
	assertCharitableAccountingIdentities(t, res)

	// Baseline checks
	baseYr := res.Baseline.Years[0]
	if baseYr.DeductionMethod != "itemized" {
		t.Fatalf("baseline method = %q, want itemized", baseYr.DeductionMethod)
	}
	if baseYr.Section68Reduction != USDFromCents(2162_16) {
		t.Fatalf("baseline section68Reduction = %s, want 2162.16", baseYr.Section68Reduction)
	}
	if baseYr.TotalDeductionApplied != USDFromCents(37837_84) {
		t.Fatalf("baseline totalDeductionApplied = %s, want 37837.84", baseYr.TotalDeductionApplied)
	}
	if baseYr.TotalFederalTax != USDFromCents(241164_50) {
		t.Fatalf("baseline totalFederalTax = %s, want 241164.50", baseYr.TotalFederalTax)
	}

	// annual_cash checks
	cash := findCharitableStrategy(t, res, CharitableStrategyAnnualCash)
	cashYr := cash.Years[0]
	if cashYr.AGIFloorAmount != USDFromCents(4500_00) {
		t.Fatalf("annual_cash agiFloorAmount = %s, want 4500.00", cashYr.AGIFloorAmount)
	}
	if cashYr.ItemizedCharitableAllowed != USDFromCents(45500_00) {
		t.Fatalf("annual_cash itemizedCharitableAllowed = %s, want 45500.00", cashYr.ItemizedCharitableAllowed)
	}
	if cashYr.Section68Reduction != USDFromCents(4621_62) {
		t.Fatalf("annual_cash section68Reduction = %s, want 4621.62", cashYr.Section68Reduction)
	}
	if cashYr.TotalFederalTax != USDFromCents(225239_50) {
		t.Fatalf("annual_cash totalFederalTax = %s, want 225239.50", cashYr.TotalFederalTax)
	}
	if cash.CurrentTaxSavings != USDFromCents(15925_00) {
		t.Fatalf("annual_cash currentTaxSavings = %s, want 15925.00", cash.CurrentTaxSavings)
	}
	if cash.TotalFloorDisallowed != USDFromCents(4500_00) || cash.TotalFloorPermanentlyLost != USDFromCents(4500_00) {
		t.Fatalf("annual_cash floor disallowed/lost = %s/%s, want 4500.00/4500.00",
			cash.TotalFloorDisallowed, cash.TotalFloorPermanentlyLost)
	}

	// appreciated_lots checks
	lots := findCharitableStrategy(t, res, CharitableStrategyAppreciatedLots)
	if lots.CurrentTaxSavings != USDFromCents(15925_00) {
		t.Fatalf("appreciated_lots currentTaxSavings = %s, want 15925.00", lots.CurrentTaxSavings)
	}
	if lots.AvoidedCapitalGainsTax != USDFromCents(9520_00) {
		t.Fatalf("appreciated_lots avoidedCapitalGainsTax = %s, want 9520.00 ($8,000 LTCG + $1,520 NIIT)", lots.AvoidedCapitalGainsTax)
	}
	if lots.TotalTaxBenefit != USDFromCents(25445_00) {
		t.Fatalf("appreciated_lots totalTaxBenefit = %s, want 25445.00", lots.TotalTaxBenefit)
	}
	if lots.EffectiveTaxSavingsRateBps != 5089 {
		t.Fatalf("appreciated_lots effectiveTaxSavingsRateBps = %d, want 5089", lots.EffectiveTaxSavingsRateBps)
	}
	if lots.NetAfterTaxCost != USDFromCents(24555_00) {
		t.Fatalf("appreciated_lots netAfterTaxCost = %s, want 24555.00", lots.NetAfterTaxCost)
	}
	if res.RecommendedStrategy != CharitableStrategyAppreciatedLots {
		t.Fatalf("recommended = %q, want appreciated_lots", res.RecommendedStrategy)
	}
}

func TestCompareCharitableGivingCarryforwardCaseDAndControl(t *testing.T) {
	ctx := context.Background()

	// Case D: Single, age 45, 2 years, bunchYears 2, $200,000 ordinary income,
	// $15,000 other itemized, $35,000/yr giving (Yr1 bunched $70,000 LTCG lot, Yr2 $0).
	baseReq := CharitableGivingComparisonRequest{
		FirstCalendarYear:       2026,
		Years:                   2,
		BunchYears:              2,
		FilingStatus:            "single",
		TaxpayerBirthDates:      []string{"1981-04-10"},
		AnnualGiving:            USDFromCents(35000_00),
		OrdinaryIncome:          USDFromCents(200000_00),
		OtherItemizedDeductions: USDFromCents(15000_00),
		AppreciatedLots: []CharitableAppreciatedLot{
			{
				ID:          "lot-d",
				Symbol:      "VTI",
				Acquired:    "2020-01-02",
				CostBasis:   USDFromCents(20000_00),
				MarketValue: USDFromCents(70000_00),
			},
		},
	}

	res, err := CompareCharitableGiving(ctx, baseReq)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case D): %v", err)
	}
	assertCharitableAccountingIdentities(t, res)

	if res.Baseline.Years[0].TotalFederalTax != USDFromCents(36734_00) || res.Baseline.Years[1].TotalFederalTax != USDFromCents(36734_00) {
		t.Fatalf("Case D baseline taxes = %s / %s, want 36734.00 / 36734.00",
			res.Baseline.Years[0].TotalFederalTax, res.Baseline.Years[1].TotalFederalTax)
	}

	dafLots := findCharitableStrategy(t, res, CharitableStrategyAppreciatedLotsDAFBunching)
	yr1 := dafLots.Years[0]
	yr2 := dafLots.Years[1]

	// Yr1: floor $1,000, 30% cap $60,000, excess $9,000 rescues $1,000 floor -> $10,000 carryforward.
	if yr1.AGIFloorAmount != USDFromCents(1000_00) {
		t.Fatalf("Case D Yr1 agiFloorAmount = %s, want 1000.00", yr1.AGIFloorAmount)
	}
	if yr1.ItemizedCharitableAllowed != USDFromCents(60000_00) {
		t.Fatalf("Case D Yr1 itemizedCharitableAllowed = %s, want 60000.00", yr1.ItemizedCharitableAllowed)
	}
	if yr1.CarryforwardGenerated != USDFromCents(10000_00) {
		t.Fatalf("Case D Yr1 carryforwardGenerated = %s, want 10000.00", yr1.CarryforwardGenerated)
	}
	if yr1.CurrentTaxSavings != USDFromCents(14136_00) {
		t.Fatalf("Case D Yr1 currentTaxSavings = %s, want 14136.00", yr1.CurrentTaxSavings)
	}
	if dafLots.TotalFloorDisallowed != USDFromCents(1000_00) || dafLots.TotalFloorPermanentlyLost != USDFromCents(0) {
		t.Fatalf("Case D floor disallowed/lost = %s/%s, want 1000.00/0.00 (rescued under §170(d)(1)(C))",
			dafLots.TotalFloorDisallowed, dafLots.TotalFloorPermanentlyLost)
	}

	// Yr2: $10,000 carryforward + $15,000 other itemized = $25,000 > $16,100 std -> itemizes!
	if yr2.DeductionMethod != "itemized" {
		t.Fatalf("Case D Yr2 method = %q, want itemized", yr2.DeductionMethod)
	}
	if yr2.CarryforwardUsed != USDFromCents(10000_00) {
		t.Fatalf("Case D Yr2 carryforwardUsed = %s, want 10000.00", yr2.CarryforwardUsed)
	}
	if yr2.CarryforwardConsumedWithoutBenefit != USDFromCents(0) {
		t.Fatalf("Case D Yr2 carryforwardConsumedWithoutBenefit = %s, want 0.00", yr2.CarryforwardConsumedWithoutBenefit)
	}
	if yr2.CurrentTaxSavings != USDFromCents(2136_00) {
		t.Fatalf("Case D Yr2 currentTaxSavings = %s, want 2136.00", yr2.CurrentTaxSavings)
	}
	if dafLots.EndingLTCGLotCarryforward != USDFromCents(0) || dafLots.CarryforwardConsumedWithoutBenefit != USDFromCents(0) {
		t.Fatalf("Case D ending/consumedWithoutBenefit = %s/%s, want 0.00/0.00",
			dafLots.EndingLTCGLotCarryforward, dafLots.CarryforwardConsumedWithoutBenefit)
	}

	// Adjacent standard-deduction off-year control (Treas. Reg. §1.170A-10(a)(2)):
	// With otherItemizedDeductions = $0, Yr2 takes standard deduction ($16,100) and consumes
	// the entire $10,000 carryforward without tax benefit.
	ctrlReq := baseReq
	ctrlReq.OtherItemizedDeductions = USDFromCents(0)
	ctrlRes, err := CompareCharitableGiving(ctx, ctrlReq)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case D control): %v", err)
	}
	assertCharitableAccountingIdentities(t, ctrlRes)

	ctrlDAFLots := findCharitableStrategy(t, ctrlRes, CharitableStrategyAppreciatedLotsDAFBunching)
	ctrlYr2 := ctrlDAFLots.Years[1]
	if ctrlYr2.DeductionMethod != "standard" {
		t.Fatalf("Case D control Yr2 method = %q, want standard", ctrlYr2.DeductionMethod)
	}
	if ctrlYr2.CurrentTaxSavings != USDFromCents(0) {
		t.Fatalf("Case D control Yr2 currentTaxSavings = %s, want 0.00", ctrlYr2.CurrentTaxSavings)
	}
	if ctrlYr2.CarryforwardUsed != USDFromCents(0) {
		t.Fatalf("Case D control Yr2 carryforwardUsed = %s, want 0.00", ctrlYr2.CarryforwardUsed)
	}
	if ctrlYr2.CarryforwardConsumedWithoutBenefit != USDFromCents(10000_00) {
		t.Fatalf("Case D control Yr2 carryforwardConsumedWithoutBenefit = %s, want 10000.00", ctrlYr2.CarryforwardConsumedWithoutBenefit)
	}
	if ctrlDAFLots.CarryforwardConsumedWithoutBenefit != USDFromCents(10000_00) {
		t.Fatalf("Case D control total carryforwardConsumedWithoutBenefit = %s, want 10000.00", ctrlDAFLots.CarryforwardConsumedWithoutBenefit)
	}
	if ctrlDAFLots.EndingLTCGLotCarryforward != USDFromCents(0) {
		t.Fatalf("Case D control endingLtcgLotCarryforward = %s, want 0.00", ctrlDAFLots.EndingLTCGLotCarryforward)
	}

	// Adjacent floor-rescue negative control: bunched $60,000 lot on $200,000 AGI.
	// Post-floor = $59,000 <= $60,000 (30% cap), so percentage ceiling is NOT exceeded
	// and the $1,000 floor is permanently lost (NOT rescued into carryforward).
	noRescueReq := baseReq
	noRescueReq.AnnualGiving = USDFromCents(30000_00)
	noRescueRes, err := CompareCharitableGiving(ctx, noRescueReq)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case D no-rescue control): %v", err)
	}
	assertCharitableAccountingIdentities(t, noRescueRes)
	noRescue := findCharitableStrategy(t, noRescueRes, CharitableStrategyAppreciatedLotsDAFBunching)
	if noRescue.Years[0].ItemizedCharitableAllowed != USDFromCents(59000_00) {
		t.Fatalf("no-rescue Yr1 allowed = %s, want 59000.00", noRescue.Years[0].ItemizedCharitableAllowed)
	}
	if noRescue.Years[0].CarryforwardGenerated != USDFromCents(0) {
		t.Fatalf("no-rescue Yr1 carryforwardGenerated = %s, want 0.00", noRescue.Years[0].CarryforwardGenerated)
	}
	if noRescue.TotalFloorDisallowed != USDFromCents(1000_00) || noRescue.TotalFloorPermanentlyLost != USDFromCents(1000_00) {
		t.Fatalf("no-rescue floor disallowed/lost = %s/%s, want 1000.00/1000.00",
			noRescue.TotalFloorDisallowed, noRescue.TotalFloorPermanentlyLost)
	}
}

func TestCompareCharitableGivingCarryforwardCombined50PercentCeiling(t *testing.T) {
	ctx := context.Background()

	// AGI = $200,000 -> 60% cash cap = $120,000, 50% combined cap = $100,000, 30% property cap = $60,000.
	// Gift = $120,000 in Yr1 funded by $50,000 LTCG lot + $70,000 cash overflow.
	// 0.5% AGI floor ($1,000) is absorbed by 30% property first -> post-floor property = $49,000, cash = $70,000.
	// Cash allowed = $70,000. Remaining 50% combined ceiling = $100,000 - $70,000 = $30,000.
	// Effective property ceiling = min($60,000, $30,000) = $30,000.
	// Property allowed = $30,000; excess $19,000 > 0 rescues $1,000 property floor -> $20,000 property CF!
	req := CharitableGivingComparisonRequest{
		FirstCalendarYear:       2026,
		Years:                   2,
		BunchYears:              2,
		FilingStatus:            "single",
		AnnualGiving:            USDFromCents(60000_00),
		OrdinaryIncome:          USDFromCents(200000_00),
		OtherItemizedDeductions: USDFromCents(20000_00),
		AppreciatedLots: []CharitableAppreciatedLot{
			{
				ID:          "lot-50k",
				Symbol:      "VTI",
				Acquired:    "2020-01-01",
				CostBasis:   USDFromCents(10000_00),
				MarketValue: USDFromCents(50000_00),
			},
		},
	}
	res, err := CompareCharitableGiving(ctx, req)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(combined 50%%): %v", err)
	}
	assertCharitableAccountingIdentities(t, res)

	dafLots := findCharitableStrategy(t, res, CharitableStrategyAppreciatedLotsDAFBunching)
	yr1 := dafLots.Years[0]
	yr2 := dafLots.Years[1]

	if yr1.AppreciatedFMVGift != USDFromCents(50000_00) || yr1.CashGift != USDFromCents(70000_00) {
		t.Fatalf("Yr1 split = prop %s + cash %s, want 50000.00 + 70000.00", yr1.AppreciatedFMVGift, yr1.CashGift)
	}
	if yr1.ItemizedCharitableAllowed != USDFromCents(100000_00) {
		t.Fatalf("Yr1 itemizedCharitableAllowed = %s, want 100000.00 (50%% combined ceiling)", yr1.ItemizedCharitableAllowed)
	}
	if yr1.CarryforwardGenerated != USDFromCents(20000_00) {
		t.Fatalf("Yr1 carryforwardGenerated = %s, want 20000.00 ($19k excess + $1k rescued floor)", yr1.CarryforwardGenerated)
	}
	if dafLots.TotalFloorDisallowed != USDFromCents(1000_00) || dafLots.TotalFloorPermanentlyLost != USDFromCents(0) {
		t.Fatalf("floor disallowed/lost = %s/%s, want 1000.00/0.00",
			dafLots.TotalFloorDisallowed, dafLots.TotalFloorPermanentlyLost)
	}
	if yr2.CarryforwardUsed != USDFromCents(20000_00) || dafLots.EndingLTCGLotCarryforward != USDFromCents(0) {
		t.Fatalf("Yr2 carryforwardUsed=%s ending=%s, want 20000.00/0.00",
			yr2.CarryforwardUsed, dafLots.EndingLTCGLotCarryforward)
	}
}

func TestCompareCharitableGivingCarryforwardFiveYearFIFOExpiration(t *testing.T) {
	ctx := context.Background()

	// AGI = $100,000 -> 60% cash ceiling = $60,000/yr.
	// PriorCashCarryforward = $350,000 (vintage 2025 -> usable in 2026..2030, expires after 2030).
	// Annual giving = $10,000/yr ($500 floor -> $9,500 current cash allowed/yr), leaving $50,500/yr
	// capacity for prior carryforward in 2026..2030:
	//   5 years * $50,500 = $252,500 used in 2026..2030; remaining $97,500 of 2025 vintage EXPIRES at end of 2030!
	//   In Year 6 (2031), CarryforwardUsed MUST be $0.00 and EndingCashCarryforward MUST be $0.00!
	req := CharitableGivingComparisonRequest{
		FirstCalendarYear:       2026,
		Years:                   6,
		FilingStatus:            "single",
		AnnualGiving:            USDFromCents(10000_00),
		OrdinaryIncome:          USDFromCents(100000_00),
		OtherItemizedDeductions: USDFromCents(10000_00),
		PriorCashCarryforward:   USDFromCents(350000_00),
	}
	res, err := CompareCharitableGiving(ctx, req)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(5-yr FIFO): %v", err)
	}
	assertCharitableAccountingIdentities(t, res)

	annual := findCharitableStrategy(t, res, CharitableStrategyAnnualCash)
	for yrIdx := 0; yrIdx < 5; yrIdx++ {
		if annual.Years[yrIdx].CarryforwardUsed != USDFromCents(50500_00) {
			t.Fatalf("year %d carryforwardUsed = %s, want 50500.00", annual.Years[yrIdx].CalendarYear, annual.Years[yrIdx].CarryforwardUsed)
		}
	}
	// End of 2029 (4th carryforward year): 350,000 - 4*50,500 = 148,000 remains for 2030.
	if annual.Years[3].EndingCarryforward != USDFromCents(148000_00) {
		t.Fatalf("2029 endingCarryforward = %s, want 148000.00", annual.Years[3].EndingCarryforward)
	}
	// End of 2030 (5th and final carryforward year for 2025 vintage): $97,500 expires -> $0 carries into 2031.
	if annual.Years[4].EndingCarryforward != USDFromCents(0) {
		t.Fatalf("2030 endingCarryforward = %s, want 0.00 (2025 vintage expired after 5 succeeding years)", annual.Years[4].EndingCarryforward)
	}
	// Year 6 (2031): zero carryforward left to use.
	if annual.Years[5].CarryforwardUsed != USDFromCents(0) || annual.EndingCashCarryforward != USDFromCents(0) {
		t.Fatalf("2031 carryforwardUsed=%s ending=%s, want 0.00/0.00",
			annual.Years[5].CarryforwardUsed, annual.EndingCashCarryforward)
	}

	// Multi-vintage FIFO test: 2025 prior carryforward ($50,000) + 2026 bunched new carryforward.
	// Horizon 6 years (2026..2031), bunchYears 6, AGI $100,000 (60% cap $60,000/yr), annualGiving $60,000
	// -> Yr1 bunched gift = $360,000.
	// Yr1 (2026): current allowed $60,000, new 2026 vintage CF = $300,000 (excess $299,500 + $500 rescued floor).
	//             2025 vintage ($50,000) untouched in 2026 because current-year cash filled the $60,000 ceiling.
	// Yr2 (2027): $60,000 capacity consumes $50,000 of 2025 vintage FIRST (FIFO!) + $10,000 of 2026 vintage -> 2026 remaining $290,000.
	// Yr3-Yr6 (2028..2031): 4 * $60,000 = $240,000 consumed from 2026 vintage -> remaining $50,000 of 2026 vintage expires at end of 2031!
	fifoReq := CharitableGivingComparisonRequest{
		FirstCalendarYear:       2026,
		Years:                   6,
		BunchYears:              6,
		FilingStatus:            "single",
		AnnualGiving:            USDFromCents(60000_00),
		OrdinaryIncome:          USDFromCents(100000_00),
		OtherItemizedDeductions: USDFromCents(20000_00),
		PriorCashCarryforward:   USDFromCents(50000_00),
	}
	fifoRes, err := CompareCharitableGiving(ctx, fifoReq)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(multi-vintage FIFO): %v", err)
	}
	assertCharitableAccountingIdentities(t, fifoRes)
	daf := findCharitableStrategy(t, fifoRes, CharitableStrategyCashDAFBunching)
	if daf.Years[0].CarryforwardUsed != USDFromCents(0) {
		t.Fatalf("FIFO Yr1 carryforwardUsed = %s, want 0.00 (current-year before carryforward)", daf.Years[0].CarryforwardUsed)
	}
	if daf.Years[0].CarryforwardGenerated != USDFromCents(300000_00) {
		t.Fatalf("FIFO Yr1 carryforwardGenerated = %s, want 300000.00", daf.Years[0].CarryforwardGenerated)
	}
	if daf.Years[0].EndingCarryforward != USDFromCents(350000_00) {
		t.Fatalf("FIFO Yr1 endingCarryforward = %s, want 350000.00", daf.Years[0].EndingCarryforward)
	}
	for yrIdx := 1; yrIdx < 6; yrIdx++ {
		if daf.Years[yrIdx].CarryforwardUsed != USDFromCents(60000_00) {
			t.Fatalf("FIFO year %d carryforwardUsed = %s, want 60000.00", daf.Years[yrIdx].CalendarYear, daf.Years[yrIdx].CarryforwardUsed)
		}
	}
	if daf.Years[4].EndingCarryforward != USDFromCents(110000_00) {
		t.Fatalf("FIFO 2030 endingCarryforward = %s, want 110000.00 (2025 vintage already exhausted FIFO in 2027)", daf.Years[4].EndingCarryforward)
	}
	if daf.Years[5].EndingCarryforward != USDFromCents(0) || daf.EndingCashCarryforward != USDFromCents(0) {
		t.Fatalf("FIFO 2031 endingCarryforward = %s, want 0.00 (remaining $50k of 2026 vintage expired after 5th year)", daf.Years[5].EndingCarryforward)
	}
}

func TestCompareCharitableGivingCasesF1F2_RoundingAndNonRoundDollars(t *testing.T) {
	ctx := context.Background()

	// Case F1a: AGI $200,001.00 -> 0.5% floor = $1,000.005 -> rounds half-up to $1,000.01 (100001 cents).
	reqF1a := CharitableGivingComparisonRequest{
		FirstCalendarYear:       2026,
		Years:                   1,
		FilingStatus:            "single",
		AnnualGiving:            USDFromCents(20000_00),
		OrdinaryIncome:          USDFromCents(200001_00),
		OtherItemizedDeductions: USDFromCents(15000_00),
	}
	resF1a, err := CompareCharitableGiving(ctx, reqF1a)
	if err != nil {
		t.Fatalf("Case F1a: %v", err)
	}
	assertCharitableAccountingIdentities(t, resF1a)
	cashF1a := findCharitableStrategy(t, resF1a, CharitableStrategyAnnualCash)
	if cashF1a.Years[0].AGIFloorAmount != USDFromCents(1000_01) {
		t.Fatalf("Case F1a floor = %s, want 1000.01", cashF1a.Years[0].AGIFloorAmount)
	}

	// Case F1b: AGI $200,000.03 -> 0.5% floor = $1,000.00015 -> rounds to $1,000.00 (100000 cents).
	reqF1b := reqF1a
	reqF1b.OrdinaryIncome = USDFromCents(200000_03)
	resF1b, err := CompareCharitableGiving(ctx, reqF1b)
	if err != nil {
		t.Fatalf("Case F1b: %v", err)
	}
	assertCharitableAccountingIdentities(t, resF1b)
	cashF1b := findCharitableStrategy(t, resF1b, CharitableStrategyAnnualCash)
	if cashF1b.Years[0].AGIFloorAmount != USDFromCents(1000_00) {
		t.Fatalf("Case F1b floor = %s, want 1000.00", cashF1b.Years[0].AGIFloorAmount)
	}

	// Case F2: Non-round $10,000.07 gift preserved identically through JSON decoding & Go API.
	rawJSON := []byte(`{
		"firstCalendarYear": 2026,
		"years": 3,
		"bunchYears": 3,
		"filingStatus": "married_joint",
		"annualGiving": {"currency": "USD", "amount": "10000.07"},
		"ordinaryIncome": {"currency": "USD", "amount": "250000.00"},
		"otherItemizedDeductions": {"currency": "USD", "amount": "25000.00"}
	}`)
	var reqF2 CharitableGivingComparisonRequest
	if err := json.Unmarshal(rawJSON, &reqF2); err != nil {
		t.Fatalf("json.Unmarshal(Case F2): %v", err)
	}
	resF2, err := CompareCharitableGiving(ctx, reqF2)
	if err != nil {
		t.Fatalf("Case F2: %v", err)
	}
	assertCharitableAccountingIdentities(t, resF2)
	if resF2.TotalCharitableTarget != USDFromCents(30000_21) {
		t.Fatalf("Case F2 totalCharitableTarget = %s, want 30000.21", resF2.TotalCharitableTarget)
	}
	cashF2 := findCharitableStrategy(t, resF2, CharitableStrategyAnnualCash)
	if cashF2.Years[0].TotalGift != USDFromCents(10000_07) || cashF2.TotalCashGiven != USDFromCents(30000_21) {
		t.Fatalf("Case F2 annual_cash gift/total = %s/%s, want 10000.07/30000.21",
			cashF2.Years[0].TotalGift, cashF2.TotalCashGiven)
	}
	dafF2 := findCharitableStrategy(t, resF2, CharitableStrategyCashDAFBunching)
	if dafF2.Years[0].TotalGift != USDFromCents(30000_21) || dafF2.Years[1].TotalGift != USDFromCents(0) {
		t.Fatalf("Case F2 cash_daf_bunching Yr1/Yr2 = %s/%s, want 30000.21/0.00",
			dafF2.Years[0].TotalGift, dafF2.Years[1].TotalGift)
	}
}

func TestCompareCharitableGivingLotSelectionAndHoldingPeriod(t *testing.T) {
	ctx := context.Background()

	shares100 := WholeShares(100)
	shares50 := WholeShares(50)
	req := CharitableGivingComparisonRequest{
		FirstCalendarYear:       2026,
		Years:                   2,
		BunchYears:              2,
		FilingStatus:            "single",
		AsOf:                    "2026-06-15",
		AnnualGiving:            USDFromCents(15000_00),
		OrdinaryIncome:          USDFromCents(200000_00),
		OtherItemizedDeductions: USDFromCents(15000_00),
		AppreciatedLots: []CharitableAppreciatedLot{
			{
				// Exact 1-year holding period at 2026-06-15 -> short-term in 2026, becomes LTCG in 2027!
				ID:          "lot-exact-1yr",
				Symbol:      "QQQ",
				Acquired:    "2025-06-15",
				Shares:      &shares50,
				CostBasis:   USDFromCents(1000_00),
				MarketValue: USDFromCents(20000_00), // 95% gain ratio, but short-term in 2026!
			},
			{
				// 1 year + 1 day at 2026-06-15 -> eligible LTCG in 2026, 80% gain ratio.
				ID:          "lot-high-gain",
				Symbol:      "VTI",
				Acquired:    "2025-06-14",
				Shares:      &shares100,
				CostBasis:   USDFromCents(4000_00),
				MarketValue: USDFromCents(20000_00),
			},
			{
				// Lower gain ratio (50%) -> selected after lot-high-gain.
				ID:          "lot-low-gain",
				Symbol:      "VOO",
				Acquired:    "2020-01-10",
				CostBasis:   USDFromCents(10000_00),
				MarketValue: USDFromCents(20000_00),
			},
		},
	}

	res, err := CompareCharitableGiving(ctx, req)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(lots): %v", err)
	}
	assertCharitableAccountingIdentities(t, res)

	// In appreciated_lots (annual $15k/yr):
	// Yr1 (2026-06-15): lot-exact-1yr is short-term (excluded). lot-high-gain (80%) is sliced partially:
	//   $15,000 / $20,000 = 75% -> basis $3,000, gain $12,000, shares 75, partial=true.
	// Yr2 (2027-06-15): lot-exact-1yr is NOW >1yr held (95% gain ratio!) -> sliced partially for $15,000:
	//   basis = roundHalfAway(1000_00 * 15000 / 20000) = $750, gain = $14,250, shares = 37.5, partial=true!
	lotsStrat := findCharitableStrategy(t, res, CharitableStrategyAppreciatedLots)
	yr1Lots := lotsStrat.Years[0].SelectedLots
	if len(yr1Lots) != 1 || yr1Lots[0].LotID != "lot-high-gain" || !yr1Lots[0].Partial {
		t.Fatalf("Yr1 selectedLots = %+v, want partial lot-high-gain", yr1Lots)
	}
	if yr1Lots[0].CostBasis != USDFromCents(3000_00) || yr1Lots[0].UnrealizedGain != USDFromCents(12000_00) || yr1Lots[0].GainRatioBps != 8000 {
		t.Fatalf("Yr1 lot-high-gain slice = %+v, want basis 3000.00 gain 12000.00 bps 8000", yr1Lots[0])
	}
	if yr1Lots[0].Shares == nil || yr1Lots[0].Shares.String() != "75" {
		t.Fatalf("Yr1 lot-high-gain shares = %v, want 75", yr1Lots[0].Shares)
	}

	yr2Lots := lotsStrat.Years[1].SelectedLots
	if len(yr2Lots) != 1 || yr2Lots[0].LotID != "lot-exact-1yr" || !yr2Lots[0].Partial {
		t.Fatalf("Yr2 selectedLots = %+v, want partial lot-exact-1yr (now >1yr)", yr2Lots)
	}
	if yr2Lots[0].CostBasis != USDFromCents(750_00) || yr2Lots[0].UnrealizedGain != USDFromCents(14250_00) || yr2Lots[0].GainRatioBps != 9500 {
		t.Fatalf("Yr2 lot-exact-1yr slice = %+v, want basis 750.00 gain 14250.00 bps 9500", yr2Lots[0])
	}
	if yr2Lots[0].Shares == nil || yr2Lots[0].Shares.String() != "37.5" {
		t.Fatalf("Yr2 lot-exact-1yr shares = %v, want 37.5", yr2Lots[0].Shares)
	}

	// In appreciated_lots_daf_bunching ($30k in 2026-06-15):
	// lot-exact-1yr is short-term in 2026 -> takes full lot-high-gain ($20k, partial=false) + partial lot-low-gain ($10k, partial=true).
	dafLots := findCharitableStrategy(t, res, CharitableStrategyAppreciatedLotsDAFBunching)
	dafYr1Lots := dafLots.Years[0].SelectedLots
	if len(dafYr1Lots) != 2 {
		t.Fatalf("DAF Yr1 selectedLots = %+v, want 2 lots", dafYr1Lots)
	}
	if dafYr1Lots[0].LotID != "lot-high-gain" || dafYr1Lots[0].Partial || dafYr1Lots[0].MarketValue != USDFromCents(20000_00) {
		t.Fatalf("DAF Yr1 lot[0] = %+v, want full lot-high-gain 20000.00", dafYr1Lots[0])
	}
	if dafYr1Lots[1].LotID != "lot-low-gain" || !dafYr1Lots[1].Partial || dafYr1Lots[1].MarketValue != USDFromCents(10000_00) || dafYr1Lots[1].CostBasis != USDFromCents(5000_00) {
		t.Fatalf("DAF Yr1 lot[1] = %+v, want partial lot-low-gain 10000.00/5000.00", dafYr1Lots[1])
	}
}

func TestCompareCharitableGivingSeniorDeductionAndSALT(t *testing.T) {
	ctx := context.Background()

	// Case A non-QCD strategies: MFJ, both born 1953-06-15 (age 73 in 2026), 3 years,
	// $200,000 ordinary income, $18,000 other itemized, $10,000/yr giving.
	// Confirms OBBBA enhanced senior deduction ($6,000 after 6% phaseout on $50k excess for 2 seniors)
	// applies to BOTH standard-deduction filers (baseline, annual_cash) and itemizers (cash_daf_bunching Yr1).
	req := CharitableGivingComparisonRequest{
		FirstCalendarYear:       2026,
		Years:                   3,
		BunchYears:              3,
		FilingStatus:            "married_joint",
		TaxpayerBirthDates:      []string{"1953-06-15", "1953-06-15"},
		AnnualGiving:            USDFromCents(10000_00),
		OrdinaryIncome:          USDFromCents(200000_00),
		OtherItemizedDeductions: USDFromCents(18000_00),
	}
	res, err := CompareCharitableGiving(ctx, req)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case A non-QCD): %v", err)
	}
	assertCharitableAccountingIdentities(t, res)

	if res.Baseline.TotalFederalTax != USDFromCents(72882_00) {
		t.Fatalf("Case A baseline 3-yr tax = %s, want 72882.00 ($24,294.00/yr)", res.Baseline.TotalFederalTax)
	}
	if res.Baseline.Years[0].StandardPlusAgedDeduction != USDFromCents(35500_00) || res.Baseline.Years[0].SeniorEnhancedDeduction != USDFromCents(6000_00) {
		t.Fatalf("Case A baseline deductions = std+aged %s senior %s, want 35500.00/6000.00",
			res.Baseline.Years[0].StandardPlusAgedDeduction, res.Baseline.Years[0].SeniorEnhancedDeduction)
	}
	annualCash := findCharitableStrategy(t, res, CharitableStrategyAnnualCash)
	if annualCash.CurrentTaxSavings != USDFromCents(1320_00) {
		t.Fatalf("Case A annual_cash currentTaxSavings = %s, want 1320.00 ($440.00/yr)", annualCash.CurrentTaxSavings)
	}
	cashDAF := findCharitableStrategy(t, res, CharitableStrategyCashDAFBunching)
	if cashDAF.Years[0].AGIFloorAmount != USDFromCents(1000_00) || cashDAF.Years[0].ItemizedCharitableAllowed != USDFromCents(29000_00) {
		t.Fatalf("Case A cash_daf_bunching Yr1 floor/allowed = %s/%s, want 1000.00/29000.00",
			cashDAF.Years[0].AGIFloorAmount, cashDAF.Years[0].ItemizedCharitableAllowed)
	}
	if cashDAF.Years[0].SeniorEnhancedDeduction != USDFromCents(6000_00) || cashDAF.Years[0].TotalDeductionApplied != USDFromCents(53000_00) {
		t.Fatalf("Case A cash_daf_bunching Yr1 senior/totalDed = %s/%s, want 6000.00/53000.00",
			cashDAF.Years[0].SeniorEnhancedDeduction, cashDAF.Years[0].TotalDeductionApplied)
	}
	if cashDAF.CurrentTaxSavings != USDFromCents(2530_00) {
		t.Fatalf("Case A cash_daf_bunching currentTaxSavings = %s, want 2530.00", cashDAF.CurrentTaxSavings)
	}
	if res.RecommendedStrategy != CharitableStrategyCashDAFBunching {
		t.Fatalf("Case A (pre-QCD slice) recommended = %q, want cash_daf_bunching", res.RecommendedStrategy)
	}

	// Verify SALT cap enforcement (2026 MFJ $40,400 cap for MAGI <= $505k)
	saltReq := CharitableGivingComparisonRequest{
		FirstCalendarYear:      2026,
		Years:                  1,
		FilingStatus:           "married_joint",
		AnnualGiving:           USDFromCents(10000_00),
		OrdinaryIncome:         USDFromCents(400000_00),
		StateAndLocalTaxesPaid: USDFromCents(60000_00), // capped at $40,400
	}
	saltRes, err := CompareCharitableGiving(ctx, saltReq)
	if err != nil {
		t.Fatalf("SALT cap test: %v", err)
	}
	assertCharitableAccountingIdentities(t, saltRes)
	if saltRes.Baseline.Years[0].TotalDeductionApplied != USDFromCents(40400_00) {
		t.Fatalf("SALT capped baseline deduction = %s, want 40400.00", saltRes.Baseline.Years[0].TotalDeductionApplied)
	}
}

func TestCompareCharitableGivingValidationPointers(t *testing.T) {
	ctx := context.Background()
	boolTrue := true
	negOne := -1
	three := 3
	zeroShares := WholeShares(0)

	validBase := func() CharitableGivingComparisonRequest {
		return CharitableGivingComparisonRequest{
			FirstCalendarYear: 2026,
			Years:             3,
			BunchYears:        3,
			FilingStatus:      "single",
			AnnualGiving:      USDFromCents(10000_00),
			OrdinaryIncome:    USDFromCents(150000_00),
		}
	}

	cases := []struct {
		name    string
		mutate  func(*CharitableGivingComparisonRequest)
		wantPtr string
	}{
		{
			name:    "firstCalendarYear before 2026",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.FirstCalendarYear = 2025 },
			wantPtr: "/firstCalendarYear",
		},
		{
			name:    "years zero",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.Years = 0 },
			wantPtr: "/years",
		},
		{
			name:    "years exceeds 10",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.Years = 11 },
			wantPtr: "/years",
		},
		{
			name:    "bunchYears below 2",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.BunchYears = 1 },
			wantPtr: "/bunchYears",
		},
		{
			name:    "bunchYears exceeds years",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.BunchYears = 4 },
			wantPtr: "/bunchYears",
		},
		{
			name:    "bunchYears provided when years is 1",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.Years = 1; r.BunchYears = 2 },
			wantPtr: "/bunchYears",
		},
		{
			name:    "invalid filingStatus",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.FilingStatus = "widower" },
			wantPtr: "/filingStatus",
		},
		{
			name: "too many taxpayerBirthDates for single",
			mutate: func(r *CharitableGivingComparisonRequest) {
				r.TaxpayerBirthDates = []string{"1980-01-01", "1981-01-01"}
			},
			wantPtr: "/taxpayerBirthDates",
		},
		{
			name:    "invalid taxpayerBirthDates entry",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.TaxpayerBirthDates = []string{"1980-02-30"} },
			wantPtr: "/taxpayerBirthDates/0",
		},
		{
			name:    "non-positive annualGiving",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.AnnualGiving = USDFromCents(0) },
			wantPtr: "/annualGiving",
		},
		{
			name:    "negative ordinaryIncome",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.OrdinaryIncome = USDFromCents(-1) },
			wantPtr: "/ordinaryIncome",
		},
		{
			name:    "negative priorCashCarryforward",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.PriorCashCarryforward = USDFromCents(-100) },
			wantPtr: "/priorCashCarryforward",
		},
		{
			name:    "negative priorLtcgLotCarryforward",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.PriorLTCGLotCarryforward = USDFromCents(-100) },
			wantPtr: "/priorLtcgLotCarryforward",
		},
		{
			name:    "inflationBps out of range",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.InflationBps = 2001 },
			wantPtr: "/inflationBps",
		},
		{
			name:    "invalid irmaaIndexing",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.IRMAAIndexing = "custom" },
			wantPtr: "/irmaaIndexing",
		},
		{
			name:    "negative medicareEnrollees",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.MedicareEnrollees = &negOne },
			wantPtr: "/medicareEnrollees",
		},
		{
			name:    "medicareEnrollees exceeds max filers",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.MedicareEnrollees = &three },
			wantPtr: "/medicareEnrollees",
		},
		{
			name:    "invalid asOf date",
			mutate:  func(r *CharitableGivingComparisonRequest) { r.AsOf = "2026-13-01" },
			wantPtr: "/asOf",
		},
		{
			name: "lot with marketValue <= costBasis",
			mutate: func(r *CharitableGivingComparisonRequest) {
				r.AppreciatedLots = []CharitableAppreciatedLot{{
					ID:          "lot-1",
					CostBasis:   USDFromCents(5000_00),
					MarketValue: USDFromCents(5000_00),
				}}
			},
			wantPtr: "/appreciatedLots/0/marketValue",
		},
		{
			name: "lot with invalid acquired date",
			mutate: func(r *CharitableGivingComparisonRequest) {
				r.AppreciatedLots = []CharitableAppreciatedLot{{
					ID:          "lot-1",
					Acquired:    "not-a-date",
					CostBasis:   USDFromCents(1000_00),
					MarketValue: USDFromCents(5000_00),
				}}
			},
			wantPtr: "/appreciatedLots/0/acquired",
		},
		{
			name: "lot with zero shares",
			mutate: func(r *CharitableGivingComparisonRequest) {
				r.AppreciatedLots = []CharitableAppreciatedLot{{
					ID:          "lot-1",
					Shares:      &zeroShares,
					CostBasis:   USDFromCents(1000_00),
					MarketValue: USDFromCents(5000_00),
				}}
			},
			wantPtr: "/appreciatedLots/0/shares",
		},
		{
			name: "duplicate lot id",
			mutate: func(r *CharitableGivingComparisonRequest) {
				r.AppreciatedLots = []CharitableAppreciatedLot{
					{ID: "dup", CostBasis: USDFromCents(1000_00), MarketValue: USDFromCents(2000_00)},
					{ID: "dup", CostBasis: USDFromCents(1000_00), MarketValue: USDFromCents(3000_00)},
				}
			},
			wantPtr: "/appreciatedLots/1/id",
		},
		{
			name: "combining inline appreciatedLots with household brokerage hydration",
			mutate: func(r *CharitableGivingComparisonRequest) {
				r.IncludeHouseholdBrokerageLots = &boolTrue
				r.AppreciatedLots = []CharitableAppreciatedLot{
					{ID: "lot-1", CostBasis: USDFromCents(1000_00), MarketValue: USDFromCents(5000_00)},
				}
			},
			wantPtr: "/appreciatedLots",
		},
		{
			name: "combining inline appreciatedLots with brokerageAccountIds",
			mutate: func(r *CharitableGivingComparisonRequest) {
				r.BrokerageAccountIDs = []string{"taxable-1"}
				r.AppreciatedLots = []CharitableAppreciatedLot{
					{ID: "lot-1", CostBasis: USDFromCents(1000_00), MarketValue: USDFromCents(5000_00)},
				}
			},
			wantPtr: "/appreciatedLots",
		},
		{
			name: "standalone rejects includeHouseholdBrokerageLots",
			mutate: func(r *CharitableGivingComparisonRequest) {
				r.IncludeHouseholdBrokerageLots = &boolTrue
			},
			wantPtr: "/includeHouseholdBrokerageLots",
		},
		{
			name: "standalone rejects scenarioId",
			mutate: func(r *CharitableGivingComparisonRequest) {
				r.ScenarioID = "base"
			},
			wantPtr: "/scenarioId",
		},
		{
			name: "invalid traditionalIras ownerBirthDate",
			mutate: func(r *CharitableGivingComparisonRequest) {
				r.TraditionalIRAs = []CharitableTraditionalIRA{{
					ID:                   "ira-1",
					OwnerBirthDate:       "bad-date",
					PriorDecemberBalance: USDFromCents(100000_00),
				}}
			},
			wantPtr: "/traditionalIras/0/ownerBirthDate",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := validBase()
			tc.mutate(&req)
			_, err := CompareCharitableGiving(ctx, req)
			if err == nil {
				t.Fatalf("expected validation error at %s, got nil", tc.wantPtr)
			}
			gotPtr, ok := contractjson.Pointer(err)
			if !ok || gotPtr != tc.wantPtr {
				t.Fatalf("error pointer = (%q, %v), want (%q, true); err = %v", gotPtr, ok, tc.wantPtr, err)
			}
		})
	}

	// Strict JSON unmarshaling checks (unknown fields, nulls, missing required fields, explicit bunchYears: 0).
	jsonCases := []struct {
		name    string
		raw     string
		wantPtr string
	}{
		{
			name:    "unknown top-level field",
			raw:     `{"firstCalendarYear":2026,"years":1,"annualGiving":{"currency":"USD","amount":"1000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"},"extra":true}`,
			wantPtr: "/extra",
		},
		{
			name:    "null optional field rejected",
			raw:     `{"firstCalendarYear":2026,"years":1,"annualGiving":{"currency":"USD","amount":"1000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"},"asOf":null}`,
			wantPtr: "/asOf",
		},
		{
			name:    "explicit zero bunchYears rejected",
			raw:     `{"firstCalendarYear":2026,"years":2,"bunchYears":0,"annualGiving":{"currency":"USD","amount":"1000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"}}`,
			wantPtr: "/bunchYears",
		},
		{
			name:    "unknown field inside appreciatedLots",
			raw:     `{"firstCalendarYear":2026,"years":1,"annualGiving":{"currency":"USD","amount":"1000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"},"appreciatedLots":[{"id":"l1","costBasis":{"currency":"USD","amount":"100.00"},"marketValue":{"currency":"USD","amount":"500.00"},"bogus":1}]}`,
			wantPtr: "/appreciatedLots/0/bogus",
		},
		{
			name:    "missing required annualGiving",
			raw:     `{"firstCalendarYear":2026,"years":1,"ordinaryIncome":{"currency":"USD","amount":"100000.00"}}`,
			wantPtr: "/annualGiving",
		},
	}
	for _, tc := range jsonCases {
		t.Run("json/"+tc.name, func(t *testing.T) {
			var req CharitableGivingComparisonRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			if err == nil {
				t.Fatalf("expected unmarshal error at %s, got nil", tc.wantPtr)
			}
			gotPtr, ok := contractjson.Pointer(err)
			if !ok || gotPtr != tc.wantPtr {
				t.Fatalf("unmarshal pointer = (%q, %v), want (%q, true); err = %v", gotPtr, ok, tc.wantPtr, err)
			}
		})
	}
}
