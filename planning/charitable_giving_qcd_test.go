package planning

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

func TestCompareCharitableGivingQCD_CaseA_EqualHorizonRetiree(t *testing.T) {
	ctx := context.Background()
	boolTrue := true
	zero := 0

	// Case A: MFJ, both born 1953-06-15 (age 73 in 2026), 3 years, bunchYears 3,
	// ordinaryIncome $200,000 (includeRmdInOrdinaryIncome: true), IRA $500,000 (Yr1 RMD $18,867.92),
	// otherItemizedDeductions $18,000, annualGiving $10,000 ($30,000 target), medicareEnrollees: 0.
	req := CharitableGivingComparisonRequest{
		FirstCalendarYear:          2026,
		Years:                      3,
		BunchYears:                 3,
		FilingStatus:               "married_joint",
		TaxpayerBirthDates:         []string{"1953-06-15", "1953-06-15"},
		AnnualGiving:               USDFromCents(10000_00),
		OrdinaryIncome:             USDFromCents(200000_00),
		OtherItemizedDeductions:    USDFromCents(18000_00),
		MedicareEnrollees:          &zero,
		IncludeRMDInOrdinaryIncome: &boolTrue,
		TraditionalIRAs: []CharitableTraditionalIRA{
			{
				ID:                   "ira-a",
				OwnerBirthDate:       "1953-06-15",
				PriorDecemberBalance: USDFromCents(500000_00),
			},
		},
	}

	res, err := CompareCharitableGiving(ctx, req)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case A): %v", err)
	}
	assertCharitableAccountingIdentities(t, res)

	if res.RulesBasis.IRMAABasis != specialist.IRMAABasisNotApplicable {
		t.Fatalf("Case A IRMAABasis = %q, want %q", res.RulesBasis.IRMAABasis, specialist.IRMAABasisNotApplicable)
	}
	if res.Baseline.TotalFederalTax != USDFromCents(72882_00) {
		t.Fatalf("Case A baseline 3-yr tax = %s, want 72882.00 ($24,294.00/yr)", res.Baseline.TotalFederalTax)
	}
	if res.Baseline.Years[0].TotalFederalTax != USDFromCents(24294_00) {
		t.Fatalf("Case A baseline Yr1 tax = %s, want 24294.00", res.Baseline.Years[0].TotalFederalTax)
	}
	if res.Baseline.Years[0].RMDRequired != USDFromCents(18867_92) {
		t.Fatalf("Case A baseline Yr1 RMD = %s, want 18867.92", res.Baseline.Years[0].RMDRequired)
	}

	annualCash := findCharitableStrategy(t, res, CharitableStrategyAnnualCash)
	if annualCash.CurrentTaxSavings != USDFromCents(1320_00) {
		t.Fatalf("Case A annual_cash currentTaxSavings = %s, want 1320.00", annualCash.CurrentTaxSavings)
	}

	cashDAF := findCharitableStrategy(t, res, CharitableStrategyCashDAFBunching)
	if cashDAF.CurrentTaxSavings != USDFromCents(2530_00) {
		t.Fatalf("Case A cash_daf_bunching currentTaxSavings = %s, want 2530.00", cashDAF.CurrentTaxSavings)
	}

	qcd := findCharitableStrategy(t, res, CharitableStrategyQCD)
	if !qcd.Eligible || qcd.Rank == nil || *qcd.Rank != 1 {
		t.Fatalf("Case A qcd = %+v, want eligible rank 1", qcd)
	}
	if res.RecommendedStrategy != CharitableStrategyQCD {
		t.Fatalf("Case A recommendedStrategy = %q, want qcd", res.RecommendedStrategy)
	}
	if qcd.TotalQCDGiven != USDFromCents(30000_00) || qcd.TotalCashGiven != USDFromCents(0) {
		t.Fatalf("Case A qcd giving split = qcd %s cash %s, want 30000.00/0.00", qcd.TotalQCDGiven, qcd.TotalCashGiven)
	}
	if qcd.CurrentTaxSavings != USDFromCents(7392_00) || qcd.TotalTaxBenefit != USDFromCents(7392_00) {
		t.Fatalf("Case A qcd savings/benefit = %s/%s, want 7392.00/7392.00", qcd.CurrentTaxSavings, qcd.TotalTaxBenefit)
	}
	if qcd.NetAfterTaxCost != USDFromCents(22608_00) || qcd.EffectiveTaxSavingsRateBps != 2464 {
		t.Fatalf("Case A qcd netCost/bps = %s/%d, want 22608.00/2464", qcd.NetAfterTaxCost, qcd.EffectiveTaxSavingsRateBps)
	}
	for yrIdx, row := range qcd.Years {
		if row.AGI != USDFromCents(190000_00) {
			t.Fatalf("Case A qcd Yr%d AGI = %s, want 190000.00", yrIdx+1, row.AGI)
		}
		if row.SeniorEnhancedDeduction != USDFromCents(7200_00) {
			t.Fatalf("Case A qcd Yr%d seniorEnhancedDeduction = %s, want 7200.00 (+$1,200 restored)", yrIdx+1, row.SeniorEnhancedDeduction)
		}
		if row.QCDApplied != USDFromCents(10000_00) || row.QCDAppliedToRMD != USDFromCents(10000_00) || row.QCDBeyondRMD != USDFromCents(0) {
			t.Fatalf("Case A qcd Yr%d QCD split = applied %s toRmd %s beyond %s, want 10000/10000/0",
				yrIdx+1, row.QCDApplied, row.QCDAppliedToRMD, row.QCDBeyondRMD)
		}
		if row.CurrentTaxSavings != USDFromCents(2464_00) {
			t.Fatalf("Case A qcd Yr%d currentTaxSavings = %s, want 2464.00", yrIdx+1, row.CurrentTaxSavings)
		}
	}
	// Verify QCD beats cash_daf_bunching by 2.92x (7392 / 2530 = 2.9217...).
	ratioX100 := (qcd.TotalTaxBenefit.Cents() * 100) / cashDAF.TotalTaxBenefit.Cents()
	if ratioX100 != 292 {
		t.Fatalf("Case A qcd/daf ratio*100 = %d, want 292 (2.92x)", ratioX100)
	}

	// Verify includeRmdInOrdinaryIncome=false (default) with pre-RMD ordinary income $181,132.08
	// produces exact Yr1 parity ($200,000.00 AGI, $24,294.00 baseline tax, $2,464.00 QCD savings).
	preRMDReq := req
	preRMDReq.Years = 1
	preRMDReq.BunchYears = 0
	preRMDReq.IncludeRMDInOrdinaryIncome = nil
	preRMDReq.OrdinaryIncome = USDFromCents(200000_00 - 18867_92)
	preRMDRes, err := CompareCharitableGiving(ctx, preRMDReq)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case A pre-RMD): %v", err)
	}
	assertCharitableAccountingIdentities(t, preRMDRes)
	if preRMDRes.Baseline.Years[0].AGI != USDFromCents(200000_00) || preRMDRes.Baseline.Years[0].TotalFederalTax != USDFromCents(24294_00) {
		t.Fatalf("pre-RMD baseline AGI/tax = %s/%s, want 200000.00/24294.00",
			preRMDRes.Baseline.Years[0].AGI, preRMDRes.Baseline.Years[0].TotalFederalTax)
	}
	preRMDQCD := findCharitableStrategy(t, preRMDRes, CharitableStrategyQCD)
	if preRMDQCD.CurrentTaxSavings != USDFromCents(2464_00) {
		t.Fatalf("pre-RMD qcd currentTaxSavings = %s, want 2464.00", preRMDQCD.CurrentTaxSavings)
	}
}

func TestCompareCharitableGivingQCD_CaseE1_IRMAACliffFrozenAndProjected(t *testing.T) {
	ctx := context.Background()
	boolTrue := true
	one := 1

	// Case E1 (frozen_2027): Single, born 1953-01-15 (age 73), 1 year, $115,000 ordinary income
	// (incl. $10,000 RMD from $265,000 IRA), $5,000 annual giving, medicareEnrollees: 1, frozen_2027.
	reqFrozen := CharitableGivingComparisonRequest{
		FirstCalendarYear:          2026,
		Years:                      1,
		FilingStatus:               "single",
		TaxpayerBirthDates:         []string{"1953-01-15"},
		AnnualGiving:               USDFromCents(5000_00),
		OrdinaryIncome:             USDFromCents(115000_00),
		IRMAAIndexing:              specialist.IRMAAIndexingFrozen,
		MedicareEnrollees:          &one,
		IncludeRMDInOrdinaryIncome: &boolTrue,
		TraditionalIRAs: []CharitableTraditionalIRA{
			{
				ID:                   "ira-e1",
				OwnerBirthDate:       "1953-01-15",
				PriorDecemberBalance: USDFromCents(265000_00), // RMD = $10,000.00
			},
		},
	}

	resFrozen, err := CompareCharitableGiving(ctx, reqFrozen)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case E1 frozen_2027): %v", err)
	}
	assertCharitableAccountingIdentities(t, resFrozen)

	if resFrozen.RulesBasis.IRMAABasis != specialist.IRMAABasisFrozenCMS2027 {
		t.Fatalf("Case E1 IRMAABasis = %q, want %q", resFrozen.RulesBasis.IRMAABasis, specialist.IRMAABasisFrozenCMS2027)
	}
	if resFrozen.Baseline.TotalFederalTax != USDFromCents(15227_00) {
		t.Fatalf("Case E1 baseline tax = %s, want 15227.00", resFrozen.Baseline.TotalFederalTax)
	}
	if resFrozen.Baseline.TotalIRMAASurcharge != USDFromCents(1189_20) {
		t.Fatalf("Case E1 baseline IRMAA = %s, want 1189.20", resFrozen.Baseline.TotalIRMAASurcharge)
	}
	if resFrozen.Baseline.Years[0].IRMAAPremiumYear != 2028 {
		t.Fatalf("Case E1 baseline irmaaPremiumYear = %d, want 2028", resFrozen.Baseline.Years[0].IRMAAPremiumYear)
	}

	qcdFrozen := findCharitableStrategy(t, resFrozen, CharitableStrategyQCD)
	if qcdFrozen.CurrentTaxSavings != USDFromCents(1166_00) {
		t.Fatalf("Case E1 qcd currentTaxSavings = %s, want 1166.00", qcdFrozen.CurrentTaxSavings)
	}
	if qcdFrozen.IRMAASavings != USDFromCents(1189_20) {
		t.Fatalf("Case E1 qcd irmaaSavings = %s, want 1189.20", qcdFrozen.IRMAASavings)
	}
	if qcdFrozen.TotalTaxBenefit != USDFromCents(2355_20) {
		t.Fatalf("Case E1 qcd totalTaxBenefit = %s, want 2355.20", qcdFrozen.TotalTaxBenefit)
	}
	if qcdFrozen.EffectiveTaxSavingsRateBps != 4710 {
		t.Fatalf("Case E1 qcd effectiveTaxSavingsRateBps = %d, want 4710", qcdFrozen.EffectiveTaxSavingsRateBps)
	}
	if qcdFrozen.Years[0].SeniorEnhancedDeduction != USDFromCents(3900_00) {
		t.Fatalf("Case E1 qcd seniorEnhancedDeduction = %s, want 3900.00 (+$300 restored)", qcdFrozen.Years[0].SeniorEnhancedDeduction)
	}
	if qcdFrozen.Years[0].IRMAASurcharge != USDFromCents(0) {
		t.Fatalf("Case E1 qcd irmaaSurcharge = %s, want 0.00", qcdFrozen.Years[0].IRMAASurcharge)
	}
	if resFrozen.RecommendedStrategy != CharitableStrategyQCD {
		t.Fatalf("Case E1 recommended = %q, want qcd", resFrozen.RecommendedStrategy)
	}

	// Verify projected_indexed (default) IRMAA mode AND automatic Medicare enrollee derivation
	// from TaxpayerBirthDates when MedicareEnrollees is omitted:
	// - 2026 income year -> 2028 premium year (1 year indexed from CMS 2027).
	// - With inflationBps=300, healthcareInflationBps=500:
	//   CMS 2027 Tier 1 ceiling $112,000 * 1.03 = $115,360.00.
	//   CMS 2027 Tier 1 monthly surcharge $99.10 * 1.05 = $104.06 -> annual $1,248.72.
	// - Baseline MAGI $116,000 > $115,360 triggers Tier 1 ($1,248.72);
	//   $5,000 QCD drops MAGI to $111,000 <= $115,360 -> $0.00 IRMAA, saving $1,248.72!
	reqProj := CharitableGivingComparisonRequest{
		FirstCalendarYear:          2026,
		Years:                      1,
		FilingStatus:               "single",
		TaxpayerBirthDates:         []string{"1953-01-15"},
		AnnualGiving:               USDFromCents(5000_00),
		OrdinaryIncome:             USDFromCents(116000_00),
		InflationBps:               300,
		HealthcareInflationBps:     500,
		IncludeRMDInOrdinaryIncome: &boolTrue,
		TraditionalIRAs: []CharitableTraditionalIRA{
			{
				ID:                   "ira-e1-proj",
				OwnerBirthDate:       "1953-01-15",
				PriorDecemberBalance: USDFromCents(265000_00),
			},
		},
	}
	resProj, err := CompareCharitableGiving(ctx, reqProj)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case E1 projected_indexed): %v", err)
	}
	assertCharitableAccountingIdentities(t, resProj)

	if resProj.RulesBasis.IRMAABasis != specialist.IRMAABasisProjectedIndexed {
		t.Fatalf("projected_indexed IRMAABasis = %q, want %q", resProj.RulesBasis.IRMAABasis, specialist.IRMAABasisProjectedIndexed)
	}
	if resProj.Baseline.TotalIRMAASurcharge != USDFromCents(1248_72) {
		t.Fatalf("projected_indexed baseline IRMAA = %s, want 1248.72", resProj.Baseline.TotalIRMAASurcharge)
	}
	qcdProj := findCharitableStrategy(t, resProj, CharitableStrategyQCD)
	if qcdProj.IRMAASavings != USDFromCents(1248_72) {
		t.Fatalf("projected_indexed qcd irmaaSavings = %s, want 1248.72", qcdProj.IRMAASavings)
	}

	// Verify age-65 attainment in premiumYear (year+2) derivation when medicareEnrollees is omitted:
	// Born 1964-06-15 -> age 64 in 2028 (0 enrollees in 2026), turns 65 in 2029 (1 enrollee in 2027).
	reqAge65 := CharitableGivingComparisonRequest{
		FirstCalendarYear:  2026,
		Years:              2,
		FilingStatus:       "single",
		TaxpayerBirthDates: []string{"1964-06-15"},
		AnnualGiving:       USDFromCents(5000_00),
		OrdinaryIncome:     USDFromCents(120000_00),
		IRMAAIndexing:      specialist.IRMAAIndexingFrozen,
	}
	resAge65, err := CompareCharitableGiving(ctx, reqAge65)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(age-65 derivation): %v", err)
	}
	assertCharitableAccountingIdentities(t, resAge65)
	if resAge65.Baseline.Years[0].IRMAASurcharge != USDFromCents(0) {
		t.Fatalf("2026 (age 64 in 2028) baseline IRMAA = %s, want 0.00", resAge65.Baseline.Years[0].IRMAASurcharge)
	}
	if resAge65.Baseline.Years[1].IRMAASurcharge != USDFromCents(1189_20) {
		t.Fatalf("2027 (age 65 in 2029) baseline IRMAA = %s, want 1189.20", resAge65.Baseline.Years[1].IRMAASurcharge)
	}
}

func TestCompareCharitableGivingQCD_CaseE2_SocialSecurityTorpedo(t *testing.T) {
	ctx := context.Background()
	boolTrue := true

	// Case E2: Single, age 73 (born 1953-01-15), 1 year, $25,000 ordinary income
	// (incl. $10,000 RMD), $30,000 gross Social Security benefits, $10,000 annual giving.
	req := CharitableGivingComparisonRequest{
		FirstCalendarYear:          2026,
		Years:                      1,
		FilingStatus:               "single",
		TaxpayerBirthDates:         []string{"1953-01-15"},
		AnnualGiving:               USDFromCents(10000_00),
		OrdinaryIncome:             USDFromCents(25000_00),
		SocialSecurityBenefits:     USDFromCents(30000_00),
		IncludeRMDInOrdinaryIncome: &boolTrue,
		TraditionalIRAs: []CharitableTraditionalIRA{
			{
				ID:                   "ira-e2",
				OwnerBirthDate:       "1953-01-15",
				PriorDecemberBalance: USDFromCents(265000_00), // RMD = $10,000.00
			},
		},
	}

	res, err := CompareCharitableGiving(ctx, req)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case E2): %v", err)
	}
	assertCharitableAccountingIdentities(t, res)

	baseYr := res.Baseline.Years[0]
	if baseYr.TaxableSocialSecurity != USDFromCents(9600_00) {
		t.Fatalf("Case E2 baseline taxableSocialSecurity = %s, want 9600.00", baseYr.TaxableSocialSecurity)
	}
	if baseYr.AGI != USDFromCents(34600_00) {
		t.Fatalf("Case E2 baseline AGI = %s, want 34600.00", baseYr.AGI)
	}
	// Baseline taxable = $34,600 - ($18,150 std+aged + $6,000 senior) = $10,450 @ 10% = $1,045.00.
	if baseYr.TotalFederalTax != USDFromCents(1045_00) {
		t.Fatalf("Case E2 baseline totalFederalTax = %s, want 1045.00", baseYr.TotalFederalTax)
	}

	qcd := findCharitableStrategy(t, res, CharitableStrategyQCD)
	qcdYr := qcd.Years[0]
	if qcdYr.TaxableSocialSecurity != USDFromCents(2500_00) {
		t.Fatalf("Case E2 qcd taxableSocialSecurity = %s, want 2500.00 (-$7,100.00 reduction)", qcdYr.TaxableSocialSecurity)
	}
	if baseYr.TaxableSocialSecurity.Cents()-qcdYr.TaxableSocialSecurity.Cents() != 7100_00 {
		t.Fatalf("Case E2 taxable SS delta = %s, want 7100.00",
			USDFromCents(baseYr.TaxableSocialSecurity.Cents()-qcdYr.TaxableSocialSecurity.Cents()))
	}
	if qcdYr.AGI != USDFromCents(17500_00) {
		t.Fatalf("Case E2 qcd AGI = %s, want 17500.00 (-$17,100.00 total AGI drop)", qcdYr.AGI)
	}
	if qcdYr.TotalFederalTax != USDFromCents(0) || qcd.CurrentTaxSavings != USDFromCents(1045_00) {
		t.Fatalf("Case E2 qcd tax/savings = %s/%s, want 0.00/1045.00", qcdYr.TotalFederalTax, qcd.CurrentTaxSavings)
	}
	if res.RecommendedStrategy != CharitableStrategyQCD {
		t.Fatalf("Case E2 recommended = %q, want qcd", res.RecommendedStrategy)
	}

	// Non-QCD annual_cash does not lower MAGI/provisional income, so taxableSocialSecurity stays $9,600.00.
	annualCash := findCharitableStrategy(t, res, CharitableStrategyAnnualCash)
	if annualCash.Years[0].TaxableSocialSecurity != USDFromCents(9600_00) {
		t.Fatalf("Case E2 annual_cash taxableSocialSecurity = %s, want 9600.00", annualCash.Years[0].TaxableSocialSecurity)
	}
}

func TestCompareCharitableGivingQCD_CaseF3_Age70HalfBoundary(t *testing.T) {
	ctx := context.Background()

	// Case F3: Born 1956-07-01 -> retirement.Age70AndHalf = 2027-01-01.
	// Ineligible for QCD in 2026 (1-year horizon -> owner_under_70_5).
	req2026 := CharitableGivingComparisonRequest{
		FirstCalendarYear:  2026,
		Years:              1,
		FilingStatus:       "single",
		TaxpayerBirthDates: []string{"1956-07-01"},
		AnnualGiving:       USDFromCents(10000_00),
		OrdinaryIncome:     USDFromCents(100000_00),
		TraditionalIRAs: []CharitableTraditionalIRA{
			{
				ID:                   "ira-f3",
				OwnerBirthDate:       "1956-07-01",
				PriorDecemberBalance: USDFromCents(300000_00),
			},
		},
	}
	res2026, err := CompareCharitableGiving(ctx, req2026)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case F3 2026): %v", err)
	}
	assertCharitableAccountingIdentities(t, res2026)

	qcd2026 := findCharitableStrategy(t, res2026, CharitableStrategyQCD)
	if qcd2026.Eligible || qcd2026.IneligibleReason != CharitableIneligibleOwnerUnder70Half || qcd2026.Rank != nil {
		t.Fatalf("Case F3 2026 qcd = %+v, want ineligible owner_under_70_5", qcd2026)
	}

	// Same owner over a 2-year horizon (2026-2027):
	// Yr1 (2026): ineligible -> $0 QCD, $10,000 cash overflow (gets $1,000 §170(p) non-itemizer ded -> $220 savings).
	// Yr2 (2027): eligible (Age70AndHalf = 2027-01-01 <= 2027-12-31) -> $10,000 QCD (all beyondRmd since age 71 < 73).
	req2Yr := req2026
	req2Yr.Years = 2
	res2Yr, err := CompareCharitableGiving(ctx, req2Yr)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case F3 2026-2027): %v", err)
	}
	assertCharitableAccountingIdentities(t, res2Yr)

	qcd2Yr := findCharitableStrategy(t, res2Yr, CharitableStrategyQCD)
	if !qcd2Yr.Eligible {
		t.Fatalf("Case F3 2-yr qcd should be eligible via 2027")
	}
	if qcd2Yr.Years[0].QCDApplied != USDFromCents(0) || qcd2Yr.Years[0].CashGift != USDFromCents(10000_00) {
		t.Fatalf("Case F3 Yr1 (2026) qcd/cash = %s/%s, want 0.00/10000.00", qcd2Yr.Years[0].QCDApplied, qcd2Yr.Years[0].CashGift)
	}
	if qcd2Yr.Years[0].NonItemizerCashDeduction != USDFromCents(1000_00) || qcd2Yr.Years[0].CurrentTaxSavings != USDFromCents(220_00) {
		t.Fatalf("Case F3 Yr1 cash overflow ded/savings = %s/%s, want 1000.00/220.00",
			qcd2Yr.Years[0].NonItemizerCashDeduction, qcd2Yr.Years[0].CurrentTaxSavings)
	}
	if qcd2Yr.Years[1].QCDApplied != USDFromCents(10000_00) || qcd2Yr.Years[1].QCDBeyondRMD != USDFromCents(10000_00) || qcd2Yr.Years[1].CashGift != USDFromCents(0) {
		t.Fatalf("Case F3 Yr2 (2027) qcd/beyond/cash = %s/%s/%s, want 10000.00/10000.00/0.00",
			qcd2Yr.Years[1].QCDApplied, qcd2Yr.Years[1].QCDBeyondRMD, qcd2Yr.Years[1].CashGift)
	}
	// Yr2 (2027) ordinary taxable = $100k - ($18,150 + $4,500 senior) = $77,350 (22% bracket: $50,400..$105,700)
	// -> avoidedEmbeddedIraTax = $10,000 * 22% = $2,200.00.
	if qcd2Yr.Years[1].AvoidedEmbeddedIRATax != USDFromCents(2200_00) {
		t.Fatalf("Case F3 Yr2 avoidedEmbeddedIraTax = %s, want 2200.00", qcd2Yr.Years[1].AvoidedEmbeddedIRATax)
	}

	// Adjacent control: born 1956-06-30 -> Age70AndHalf = 2026-12-30 <= 2026-12-31 -> ELIGIBLE in 2026!
	reqCtrl := req2026
	reqCtrl.TaxpayerBirthDates = []string{"1956-06-30"}
	reqCtrl.TraditionalIRAs = []CharitableTraditionalIRA{
		{
			ID:                   "ira-f3-ctrl",
			OwnerBirthDate:       "1956-06-30",
			PriorDecemberBalance: USDFromCents(300000_00),
		},
	}
	resCtrl, err := CompareCharitableGiving(ctx, reqCtrl)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case F3 1956-06-30 control): %v", err)
	}
	assertCharitableAccountingIdentities(t, resCtrl)
	qcdCtrl := findCharitableStrategy(t, resCtrl, CharitableStrategyQCD)
	if !qcdCtrl.Eligible || qcdCtrl.TotalQCDGiven != USDFromCents(10000_00) {
		t.Fatalf("Case F3 1956-06-30 control qcd = %+v, want eligible with 10000.00 QCD", qcdCtrl)
	}
}

func TestCompareCharitableGivingQCD_MFJPerOwnerCapsIndexingAndCashOverflow(t *testing.T) {
	ctx := context.Background()
	zero := 0

	// MFJ with two distinct owners both age 73+, $250,000/yr giving, 2 years (2026-2027), inflationBps=300:
	// - 2026 statutory limit: $111,000 per owner -> $222,000 combined QCD + $28,000 cash overflow.
	// - 2027 projected_indexed limit: roundNearest$1k($111,000 * 1.03 = $114,330) = $114,000 per owner
	//   -> $228,000 combined QCD + $22,000 cash overflow.
	req := CharitableGivingComparisonRequest{
		FirstCalendarYear:  2026,
		Years:              2,
		FilingStatus:       "married_joint",
		TaxpayerBirthDates: []string{"1952-03-10", "1953-08-20"},
		AnnualGiving:       USDFromCents(250000_00),
		OrdinaryIncome:     USDFromCents(300000_00),
		InflationBps:       300,
		MedicareEnrollees:  &zero,
		TraditionalIRAs: []CharitableTraditionalIRA{
			{
				ID:                   "ira-spouse-1",
				OwnerBirthDate:       "1952-03-10",
				PriorDecemberBalance: USDFromCents(500000_00),
			},
			{
				ID:                   "ira-spouse-2",
				OwnerBirthDate:       "1953-08-20",
				PriorDecemberBalance: USDFromCents(500000_00),
			},
		},
	}

	res, err := CompareCharitableGiving(ctx, req)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(MFJ per-owner caps): %v", err)
	}
	assertCharitableAccountingIdentities(t, res)

	if res.RulesBasis.QCDLimitBasis != specialist.TaxRuleBasisProjectedIndexed {
		t.Fatalf("QCDLimitBasis = %q, want %q", res.RulesBasis.QCDLimitBasis, specialist.TaxRuleBasisProjectedIndexed)
	}
	qcd := findCharitableStrategy(t, res, CharitableStrategyQCD)
	if qcd.Years[0].QCDApplied != USDFromCents(222000_00) || qcd.Years[0].CashGift != USDFromCents(28000_00) {
		t.Fatalf("2026 MFJ qcd/cash = %s/%s, want 222000.00/28000.00", qcd.Years[0].QCDApplied, qcd.Years[0].CashGift)
	}
	if qcd.Years[1].QCDApplied != USDFromCents(228000_00) || qcd.Years[1].CashGift != USDFromCents(22000_00) {
		t.Fatalf("2027 MFJ qcd/cash = %s/%s, want 228000.00/22000.00", qcd.Years[1].QCDApplied, qcd.Years[1].CashGift)
	}
	// Cash overflow is a direct public-charity gift, so when taking standard deduction it gets MFJ $2,000 §170(p).
	if qcd.Years[0].DeductionMethod != "standard" || qcd.Years[0].NonItemizerCashDeduction != USDFromCents(2000_00) {
		t.Fatalf("2026 cash overflow method/nonItemizer = %q/%s, want standard/2000.00",
			qcd.Years[0].DeductionMethod, qcd.Years[0].NonItemizerCashDeduction)
	}

	// Single-owner control: two IRAs with the SAME ownerBirthDate share ONE $111,000 cap in 2026!
	sameOwnerReq := req
	sameOwnerReq.Years = 1
	sameOwnerReq.TraditionalIRAs = []CharitableTraditionalIRA{
		{
			ID:                   "ira-a",
			OwnerBirthDate:       "1952-03-10",
			PriorDecemberBalance: USDFromCents(500000_00),
		},
		{
			ID:                   "ira-b",
			OwnerBirthDate:       "1952-03-10",
			PriorDecemberBalance: USDFromCents(500000_00),
		},
	}
	sameOwnerRes, err := CompareCharitableGiving(ctx, sameOwnerReq)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(same-owner 2 IRAs): %v", err)
	}
	assertCharitableAccountingIdentities(t, sameOwnerRes)
	sameOwnerQCD := findCharitableStrategy(t, sameOwnerRes, CharitableStrategyQCD)
	if sameOwnerQCD.Years[0].QCDApplied != USDFromCents(111000_00) || sameOwnerQCD.Years[0].CashGift != USDFromCents(139000_00) {
		t.Fatalf("same-owner 2 IRAs qcd/cash = %s/%s, want 111000.00/139000.00",
			sameOwnerQCD.Years[0].QCDApplied, sameOwnerQCD.Years[0].CashGift)
	}
}

func TestCompareCharitableGivingQCD_TableIIJointLifeBeyondRMDAndSALTRestoration(t *testing.T) {
	ctx := context.Background()
	boolTrue := true
	zero := 0

	// Table II Joint Life test (>10 years younger sole spouse):
	// Owner age 73 (born 1953-06-15), sole spouse age 55 (born 1971-06-15, 18 yrs younger) ->
	// IRS 26 CFR §1.401(a)(9)-9(d) Table II divisor = 32.6 (vs Table III 26.5).
	// Prior balance $500,000.00 -> RMD = roundDivTenths(500000_00, 326) = $15,337.42.
	// Annual giving $20,000.00 -> qcdAppliedToRmd = $15,337.42, qcdBeyondRmd = $4,662.58.
	reqTableII := CharitableGivingComparisonRequest{
		FirstCalendarYear:          2026,
		Years:                      1,
		FilingStatus:               "married_joint",
		TaxpayerBirthDates:         []string{"1953-06-15", "1971-06-15"},
		AnnualGiving:               USDFromCents(20000_00),
		OrdinaryIncome:             USDFromCents(200000_00),
		MedicareEnrollees:          &zero,
		IncludeRMDInOrdinaryIncome: &boolTrue,
		TraditionalIRAs: []CharitableTraditionalIRA{
			{
				ID:                   "ira-table-ii",
				OwnerBirthDate:       "1953-06-15",
				SoleSpouseBirthDate:  "1971-06-15",
				PriorDecemberBalance: USDFromCents(500000_00),
			},
		},
	}
	resTableII, err := CompareCharitableGiving(ctx, reqTableII)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Table II): %v", err)
	}
	assertCharitableAccountingIdentities(t, resTableII)

	if resTableII.Baseline.Years[0].RMDRequired != USDFromCents(15337_42) {
		t.Fatalf("Table II baseline RMD = %s, want 15337.42", resTableII.Baseline.Years[0].RMDRequired)
	}
	qcdII := findCharitableStrategy(t, resTableII, CharitableStrategyQCD)
	if qcdII.Years[0].QCDAppliedToRMD != USDFromCents(15337_42) || qcdII.Years[0].QCDBeyondRMD != USDFromCents(4662_58) {
		t.Fatalf("Table II QCD split = toRmd %s beyond %s, want 15337.42/4662.58",
			qcdII.Years[0].QCDAppliedToRMD, qcdII.Years[0].QCDBeyondRMD)
	}
	// Remaining ordinary taxable in 22% bracket ($100,800..$211,400):
	// avoidedEmbeddedIraTax = roundHalfAway(466258 * 2200 / 10000) = 102577 cents = $1,025.77.
	if qcdII.AvoidedEmbeddedIRATax != USDFromCents(1025_77) {
		t.Fatalf("Table II avoidedEmbeddedIraTax = %s, want 1025.77 (22%% of $4,662.58)", qcdII.AvoidedEmbeddedIRATax)
	}

	// SALT phaseout restoration under QCD:
	// MFJ 2026: SALT cap $40,400, phaseout starts $505,000 at 30%.
	// Baseline MAGI $520,000 -> excess $15,000 -> SALT cap reduced by $4,500 to $35,900.
	// With $40,000 SALT paid + $10,000 other itemized -> baseline itemized = $45,900.
	// With $15,000 QCD offsetting RMD -> MAGI drops to $505,000 -> SALT cap restored to $40,400
	// -> full $40,000 SALT paid deductible -> QCD itemized = $50,000 (+$4,100 restored SALT deduction!).
	// Taxable income drops by $15,000 (QCD) + $4,100 (SALT restoration) = $19,100, all in 32% bracket ($403,550..$512,450):
	// currentTaxSavings = $19,100 * 32% = $6,112.00!
	reqSALT := CharitableGivingComparisonRequest{
		FirstCalendarYear:          2026,
		Years:                      1,
		FilingStatus:               "married_joint",
		TaxpayerBirthDates:         []string{"1953-06-15", "1953-06-15"},
		AnnualGiving:               USDFromCents(15000_00),
		OrdinaryIncome:             USDFromCents(520000_00),
		StateAndLocalTaxesPaid:     USDFromCents(40000_00),
		OtherItemizedDeductions:    USDFromCents(10000_00),
		MedicareEnrollees:          &zero,
		IncludeRMDInOrdinaryIncome: &boolTrue,
		TraditionalIRAs: []CharitableTraditionalIRA{
			{
				ID:                   "ira-salt",
				OwnerBirthDate:       "1953-06-15",
				PriorDecemberBalance: USDFromCents(500000_00), // RMD $18,867.92 >= $15,000
			},
		},
	}
	resSALT, err := CompareCharitableGiving(ctx, reqSALT)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(SALT restoration): %v", err)
	}
	assertCharitableAccountingIdentities(t, resSALT)

	if resSALT.Baseline.Years[0].TotalDeductionApplied != USDFromCents(45900_00) {
		t.Fatalf("SALT baseline deduction = %s, want 45900.00 ($35,900 capped SALT + $10,000 other)", resSALT.Baseline.Years[0].TotalDeductionApplied)
	}
	qcdSALT := findCharitableStrategy(t, resSALT, CharitableStrategyQCD)
	if qcdSALT.Years[0].TotalDeductionApplied != USDFromCents(50000_00) {
		t.Fatalf("SALT qcd deduction = %s, want 50000.00 ($40,000 restored SALT + $10,000 other)", qcdSALT.Years[0].TotalDeductionApplied)
	}
	if qcdSALT.CurrentTaxSavings != USDFromCents(6112_00) {
		t.Fatalf("SALT qcd currentTaxSavings = %s, want 6112.00 (32%% * $19,100)", qcdSALT.CurrentTaxSavings)
	}
}

func TestCompareCharitableGivingQCD_UnsupportedElections(t *testing.T) {
	ctx := context.Background()
	one := 1
	zero := 0

	// 1. All 5 out-of-scope requiredTaxTreatments in explicit request order.
	treatments := []string{
		"split_interest_qcd",
		"state_tax",
		"private_foundation",
		"short_term_appreciated_property",
		"post_70_5_deduction_offset",
	}
	reqTreat := CharitableGivingComparisonRequest{
		FirstCalendarYear:     2026,
		Years:                 2,
		FilingStatus:          "single",
		AnnualGiving:          USDFromCents(10000_00),
		OrdinaryIncome:        USDFromCents(150000_00),
		RequiredTaxTreatments: treatments,
	}
	resTreat, err := CompareCharitableGiving(ctx, reqTreat)
	if err != nil {
		t.Fatalf("CompareCharitableGiving(requiredTaxTreatments): %v", err)
	}
	if resTreat.Status != "unsupported" {
		t.Fatalf("status = %q, want unsupported", resTreat.Status)
	}
	if resTreat.Baseline != nil || resTreat.RecommendedStrategy != "" || len(resTreat.Strategies) != 0 {
		t.Fatalf("unsupported result should omit baseline/recommended and have empty strategies: %+v", resTreat)
	}
	if len(resTreat.UnsupportedElections) != len(treatments) {
		t.Fatalf("len(unsupportedElections) = %d, want %d", len(resTreat.UnsupportedElections), len(treatments))
	}
	for i, wantCode := range treatments {
		got := resTreat.UnsupportedElections[i]
		wantPtr := "/requiredTaxTreatments/" + string(rune('0'+i))
		if got.Code != wantCode || got.Pointer != wantPtr || got.Message == "" {
			t.Fatalf("unsupportedElections[%d] = %+v, want code=%q ptr=%q", i, got, wantCode, wantPtr)
		}
	}

	// Verify wire JSON omits baseline & recommendedStrategy and encodes strategies as [].
	raw, err := json.Marshal(resTreat)
	if err != nil {
		t.Fatalf("json.Marshal(unsupported): %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("json.Unmarshal(unsupported): %v", err)
	}
	if _, hasBaseline := wire["baseline"]; hasBaseline {
		t.Fatalf("unsupported JSON must omit baseline, got %s", string(raw))
	}
	if _, hasRec := wire["recommendedStrategy"]; hasRec {
		t.Fatalf("unsupported JSON must omit recommendedStrategy, got %s", string(raw))
	}
	strats, ok := wire["strategies"].([]any)
	if !ok || len(strats) != 0 {
		t.Fatalf("unsupported JSON strategies = %#v, want empty []", wire["strategies"])
	}

	// 2. married_separate & head_of_household with positive Social Security and/or Medicare enrollees.
	for _, status := range []string{"married_separate", "head_of_household"} {
		// Positive SS benefits -> unsupported
		reqSS := CharitableGivingComparisonRequest{
			FirstCalendarYear:      2026,
			Years:                  1,
			FilingStatus:           status,
			AnnualGiving:           USDFromCents(5000_00),
			OrdinaryIncome:         USDFromCents(80000_00),
			SocialSecurityBenefits: USDFromCents(20000_00),
			MedicareEnrollees:      &zero,
		}
		resSS, err := CompareCharitableGiving(ctx, reqSS)
		if err != nil {
			t.Fatalf("%s + SS err: %v", status, err)
		}
		if resSS.Status != "unsupported" || resSS.Baseline != nil || len(resSS.Strategies) != 0 ||
			len(resSS.UnsupportedElections) != 1 ||
			resSS.UnsupportedElections[0].Code != charitableUnsupportedCodeSSFilingStatus ||
			resSS.UnsupportedElections[0].Pointer != "/socialSecurityBenefits" {
			t.Fatalf("%s + SS unexpected result: %+v", status, resSS)
		}

		// Explicit medicareEnrollees = 1 -> unsupported
		reqMed := CharitableGivingComparisonRequest{
			FirstCalendarYear: 2026,
			Years:             1,
			FilingStatus:      status,
			AnnualGiving:      USDFromCents(5000_00),
			OrdinaryIncome:    USDFromCents(120000_00),
			MedicareEnrollees: &one,
		}
		resMed, err := CompareCharitableGiving(ctx, reqMed)
		if err != nil {
			t.Fatalf("%s + medicareEnrollees=1 err: %v", status, err)
		}
		if resMed.Status != "unsupported" || len(resMed.UnsupportedElections) != 1 ||
			resMed.UnsupportedElections[0].Code != charitableUnsupportedCodeIRMAAFilingStatus ||
			resMed.UnsupportedElections[0].Pointer != "/medicareEnrollees" {
			t.Fatalf("%s + medicareEnrollees=1 unexpected result: %+v", status, resMed)
		}

		// Derived medicare enrollees from birth date attaining age 65 in premiumYear -> unsupported
		reqDerived := CharitableGivingComparisonRequest{
			FirstCalendarYear:  2026,
			Years:              1,
			FilingStatus:       status,
			TaxpayerBirthDates: []string{"1953-01-15"},
			AnnualGiving:       USDFromCents(5000_00),
			OrdinaryIncome:     USDFromCents(120000_00),
		}
		resDerived, err := CompareCharitableGiving(ctx, reqDerived)
		if err != nil {
			t.Fatalf("%s + derived medicare err: %v", status, err)
		}
		if resDerived.Status != "unsupported" || len(resDerived.UnsupportedElections) != 1 ||
			resDerived.UnsupportedElections[0].Code != charitableUnsupportedCodeIRMAAFilingStatus ||
			resDerived.UnsupportedElections[0].Pointer != "/taxpayerBirthDates" {
			t.Fatalf("%s + derived medicare unexpected result: %+v", status, resDerived)
		}

		// Explicit medicareEnrollees=0 and zero SS on senior MFS/HoH -> COMPLETE (supported!)
		reqSupported := CharitableGivingComparisonRequest{
			FirstCalendarYear:  2026,
			Years:              1,
			FilingStatus:       status,
			TaxpayerBirthDates: []string{"1953-01-15"},
			AnnualGiving:       USDFromCents(5000_00),
			OrdinaryIncome:     USDFromCents(120000_00),
			MedicareEnrollees:  &zero,
		}
		resSupported, err := CompareCharitableGiving(ctx, reqSupported)
		if err != nil {
			t.Fatalf("%s supported control err: %v", status, err)
		}
		assertCharitableAccountingIdentities(t, resSupported)
	}

	// 3. Unknown and duplicate requiredTaxTreatments return validation errors with exact JSON pointers.
	for _, tc := range []struct {
		name       string
		treatments []string
		wantPtr    string
	}{
		{
			name:       "unknown treatment",
			treatments: []string{"unknown_regime"},
			wantPtr:    "/requiredTaxTreatments/0",
		},
		{
			name:       "duplicate treatment",
			treatments: []string{"state_tax", "state_tax"},
			wantPtr:    "/requiredTaxTreatments/1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := CharitableGivingComparisonRequest{
				FirstCalendarYear:     2026,
				Years:                 1,
				FilingStatus:          "single",
				AnnualGiving:          USDFromCents(5000_00),
				OrdinaryIncome:        USDFromCents(100000_00),
				RequiredTaxTreatments: tc.treatments,
			}
			_, err := CompareCharitableGiving(ctx, req)
			if err == nil {
				t.Fatalf("expected error at %s, got nil", tc.wantPtr)
			}
			gotPtr, ok := contractjson.Pointer(err)
			if !ok || gotPtr != tc.wantPtr {
				t.Fatalf("error pointer = (%q, %v), want (%q, true); err = %v", gotPtr, ok, tc.wantPtr, err)
			}
		})
	}
}
