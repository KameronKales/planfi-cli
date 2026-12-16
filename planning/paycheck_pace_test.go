package planning

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/specialist"
)

func TestCheckPaycheckPaceCaseAAndA2TrueUpControl(t *testing.T) {
	ctx := context.Background()

	// Case A from #755:
	// Single (age 38), 2026, remainingPayPeriods: 10, grossPerPaycheck: $5,000.00,
	// ytdGross: $75,000.00 ($125,000.00 annual), ytdWH: $6,000.00, currWH: $400.00 ($10,000.00 total WH).
	// priorYear: filed, totalTax: $11,500.00, agi: $110,000.00.
	// k401: ytdPreTax: $18,500.00, currPreTax: $1,500.00, match 100% up to 4%, hasTrueUp: false.
	// hsa: self_only, eligibleMonths: 10, ytdEmp: $2,000.00, ytdEr: $500.00, currEmp: $100.00.
	buildCaseA := func(hasTrueUp bool) PaycheckPaceRequest {
		return PaycheckPaceRequest{
			TaxYear:      2026,
			FilingStatus: "single",
			Earners: []PaycheckEarnerInput{
				{
					ID:                                   "primary",
					Age:                                  38,
					RemainingPayPeriods:                  10,
					GrossPerPaycheck:                     USDFromCents(500000),
					YTDGross:                             USDFromCents(7500000),
					YTDFederalWithholding:                USDFromCents(600000),
					CurrentFederalWithholdingPerPaycheck: USDFromCents(40000),
					K401: &Paycheck401kInput{
						YTDPreTaxDeferral:        USDFromCents(1850000),
						CurrentPreTaxPerPaycheck: USDFromCents(150000),
						EmployerMatch: &Paycheck401kMatchInput{
							Tiers:     []Paycheck401kMatchTier{{MatchRateBps: 10000, UpToGrossPctBps: 400}},
							HasTrueUp: hasTrueUp,
						},
					},
					HSA: &PaycheckHSAInput{
						Coverage:                   PaycheckHSACoverageSelfOnly,
						EligibleMonths:             10,
						YTDEmployee:                USDFromCents(200000),
						YTDEmployer:                USDFromCents(50000),
						CurrentEmployeePerPaycheck: USDFromCents(10000),
					},
				},
			},
			PriorYear: &PaycheckPriorYearInput{
				ReturnFiled: true,
				TotalTax:    USDFromCents(1150000),
				AGI:         USDFromCents(11000000),
			},
		}
	}

	gotA, err := CheckPaycheckPace(ctx, buildCaseA(false))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(Case A): %v", err)
	}
	if gotA.Status != PaycheckPaceStatusComplete || gotA.TaxYear != 2026 || gotA.FilingStatus != "single" {
		t.Fatalf("Case A header = (%q, %d, %q), want (complete, 2026, single)", gotA.Status, gotA.TaxYear, gotA.FilingStatus)
	}
	if gotA.RulesVersion != specialist.TaxRulesInfo().RulesVersion {
		t.Fatalf("Case A rulesVersion = %q, want %q", gotA.RulesVersion, specialist.TaxRulesInfo().RulesVersion)
	}
	if gotA.FederalTax == nil || gotA.SafeHarbor == nil || gotA.HouseholdHSA == nil || len(gotA.Earners) != 1 {
		t.Fatalf("Case A missing expected summary sections: %+v", gotA)
	}

	// Verify exact-cent federal tax figures.
	ft := gotA.FederalTax
	if ft.ProjectedGrossW2Wages.Cents() != 12500000 ||
		ft.ProjectedTaxableW2Wages.Cents() != 9750000 ||
		ft.ProjectedMedicareWages.Cents() != 12200000 ||
		ft.ProjectedAGI.Cents() != 9750000 {
		t.Fatalf("Case A wages/AGI = (gross=%s taxable=%s med=%s agi=%s), want (125000.00, 97500.00, 122000.00, 97500.00)",
			ft.ProjectedGrossW2Wages, ft.ProjectedTaxableW2Wages, ft.ProjectedMedicareWages, ft.ProjectedAGI)
	}
	if ft.DeductionMethod != "standard" || ft.StandardPlusAgedDeduction.Cents() != 1610000 || ft.TotalDeductionApplied.Cents() != 1610000 {
		t.Fatalf("Case A deduction = (%q std=%s total=%s), want (standard, 16100.00, 16100.00)",
			ft.DeductionMethod, ft.StandardPlusAgedDeduction, ft.TotalDeductionApplied)
	}
	if ft.OrdinaryTaxableIncome.Cents() != 8140000 || ft.LTCGTaxableIncome.Cents() != 0 {
		t.Fatalf("Case A taxable = (ord=%s ltcg=%s), want (81400.00, 0.00)", ft.OrdinaryTaxableIncome, ft.LTCGTaxableIncome)
	}
	if ft.OrdinaryIncomeTax.Cents() != 1262000 || ft.LTCGTax.Cents() != 0 || ft.NIITTax.Cents() != 0 ||
		ft.AdditionalMedicareTax.Cents() != 0 || ft.ProjectedTotalFederalTax.Cents() != 1262000 {
		t.Fatalf("Case A tax = (ord=%s ltcg=%s niit=%s addMed=%s total=%s), want (12620.00, 0, 0, 0, 12620.00)",
			ft.OrdinaryIncomeTax, ft.LTCGTax, ft.NIITTax, ft.AdditionalMedicareTax, ft.ProjectedTotalFederalTax)
	}
	if ft.ProjectedIncomeTaxWithholding.Cents() != 1000000 ||
		ft.ProjectedAdditionalMedicareWithholding.Cents() != 0 ||
		ft.ProjectedTotalWithholding.Cents() != 1000000 ||
		ft.ProjectedTotalPayments.Cents() != 1000000 ||
		ft.ProjectedBalanceDue.Cents() != 262000 ||
		ft.ProjectedOverwithholding.Cents() != 0 ||
		ft.NetAdditionalMedicareDrift.Cents() != 0 {
		t.Fatalf("Case A withholding/balance = %+v", ft)
	}

	// Verify exact-cent safe harbor & W-4 Step 4(c).
	sh := gotA.SafeHarbor
	if sh.SafeHarborMet || sh.BindingMethod != specialist.SafeHarborMethodCurrentYear90 ||
		sh.CurrentYear90Target.Cents() != 1135800 ||
		sh.PriorYearTarget == nil || sh.PriorYearTarget.Cents() != 1150000 ||
		sh.PriorYearHighIncomeThreshold == nil || sh.PriorYearHighIncomeThreshold.Cents() != 15000000 ||
		sh.PriorYearPctBps == nil || *sh.PriorYearPctBps != 10000 ||
		sh.RequiredAnnualPayment.Cents() != 1135800 ||
		sh.TaxMinusWithholding.Cents() != 262000 ||
		sh.SafeHarborShortfall.Cents() != 135800 ||
		sh.SafeHarborSurplus.Cents() != 0 ||
		sh.ExtraWithholdingNeededForSafeHarbor.Cents() != 135800 ||
		sh.ExtraWithholdingNeededForZeroBalance.Cents() != 262000 ||
		sh.RecommendedW4AdjustmentEarnerID != "primary" {
		t.Fatalf("Case A safeHarbor = %+v", sh)
	}

	eA := gotA.Earners[0]
	if !eA.RecommendedW4AdjustmentEarner ||
		eA.W4Step4cExtraPerPaycheckForSafeHarbor == nil || eA.W4Step4cExtraPerPaycheckForSafeHarbor.Cents() != 13580 ||
		eA.W4Step4cExtraPerPaycheckForZeroBalance == nil || eA.W4Step4cExtraPerPaycheckForZeroBalance.Cents() != 26200 {
		t.Fatalf("Case A W-4 = (rec=%v sh=%v zb=%v), want (true, 135.80, 262.00)",
			eA.RecommendedW4AdjustmentEarner, eA.W4Step4cExtraPerPaycheckForSafeHarbor, eA.W4Step4cExtraPerPaycheckForZeroBalance)
	}
	if eA.K401 == nil || eA.K401.ProjectedForfeitedEmployerMatch.Cents() != 120000 ||
		eA.K401.ProjectedRemainingEmployerMatch.Cents() != 80000 ||
		eA.K401.IRSCapOutPayPeriod == nil || *eA.K401.IRSCapOutPayPeriod != 4 ||
		eA.K401.RecommendedPerPaycheckToHitCap == nil || eA.K401.RecommendedPerPaycheckToHitCap.Cents() != 60000 {
		t.Fatalf("Case A k401 = %+v", eA.K401)
	}
	if eA.HSA == nil || eA.HSA.TotalLimit.Cents() != 366666 ||
		eA.HSA.ProjectedUnfilledRoom.Cents() != 16666 ||
		eA.HSA.RecommendedEmployeePerPaycheck == nil || eA.HSA.RecommendedEmployeePerPaycheck.Cents() != 11666 ||
		eA.HSA.RecommendedEmployeeRemainderCents != 6 {
		t.Fatalf("Case A hsa = %+v", eA.HSA)
	}
	if !hasPaycheckWarningCode(gotA.Warnings, PaycheckWarningEarly401kCapOutMatchForfeiture) {
		t.Fatalf("Case A missing early_401k_cap_out_match_forfeiture warning: %+v", gotA.Warnings)
	}
	if !slices.Equal(gotA.Exclusions, paycheckPaceCanonicalExclusions()) {
		t.Fatalf("Case A exclusions = %v, want %v", gotA.Exclusions, paycheckPaceCanonicalExclusions())
	}
	if len(gotA.Assumptions) == 0 || gotA.UnsupportedElections == nil || len(gotA.UnsupportedElections) != 0 {
		t.Fatalf("Case A assumptions/unsupported = (%d, %v)", len(gotA.Assumptions), gotA.UnsupportedElections)
	}

	// Adjacent control A2 (hasTrueUp: true): $0.00 forfeiture, bit-for-bit identical tax/safeHarbor/HSA.
	gotA2, err := CheckPaycheckPace(ctx, buildCaseA(true))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(Case A2): %v", err)
	}
	if gotA2.Earners[0].K401.ProjectedForfeitedEmployerMatch.Cents() != 0 {
		t.Fatalf("Case A2 forfeited match = %s, want $0.00", gotA2.Earners[0].K401.ProjectedForfeitedEmployerMatch)
	}
	if hasPaycheckWarningCode(gotA2.Warnings, PaycheckWarningEarly401kCapOutMatchForfeiture) {
		t.Fatalf("Case A2 unexpected forfeiture warning: %+v", gotA2.Warnings)
	}
	if !reflect.DeepEqual(gotA.FederalTax, gotA2.FederalTax) {
		t.Fatalf("Case A vs A2 federalTax diverged:\nA:  %+v\nA2: %+v", gotA.FederalTax, gotA2.FederalTax)
	}
	if !reflect.DeepEqual(gotA.SafeHarbor, gotA2.SafeHarbor) {
		t.Fatalf("Case A vs A2 safeHarbor diverged:\nA:  %+v\nA2: %+v", gotA.SafeHarbor, gotA2.SafeHarbor)
	}
	if !reflect.DeepEqual(gotA.HouseholdHSA, gotA2.HouseholdHSA) || !reflect.DeepEqual(gotA.Earners[0].HSA, gotA2.Earners[0].HSA) {
		t.Fatalf("Case A vs A2 HSA diverged")
	}
}

func TestCheckPaycheckPaceCaseBMFJNonRoundAndAddMedDrift(t *testing.T) {
	ctx := context.Background()

	// Case B from #755: MFJ 2 earners, non-round $7,500.07/paycheck, shared family HSA,
	// Additional Medicare drift ($915.76 owed vs $0.00 employer WH).
	req := PaycheckPaceRequest{
		TaxYear:      2026,
		FilingStatus: "married_joint",
		Earners: []PaycheckEarnerInput{
			{
				ID:                                   "spouse-a",
				Age:                                  56,
				RemainingPayPeriods:                  8,
				GrossPerPaycheck:                     USDFromCents(750007),
				YTDGross:                             USDFromCents(12000000),
				YTDFederalWithholding:                USDFromCents(1800000),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(120000),
				HSA: &PaycheckHSAInput{
					Coverage:                   PaycheckHSACoverageFamily,
					EligibleMonths:             12,
					YTDEmployee:                USDFromCents(300000),
					YTDEmployer:                USDFromCents(100000),
					CurrentEmployeePerPaycheck: USDFromCents(20000),
				},
			},
			{
				ID:                                   "spouse-b",
				Age:                                  52,
				RemainingPayPeriods:                  8,
				GrossPerPaycheck:                     USDFromCents(750000),
				YTDGross:                             USDFromCents(12000000),
				YTDFederalWithholding:                USDFromCents(1800000),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(120000),
				HSA: &PaycheckHSAInput{
					Coverage:                   PaycheckHSACoverageFamily,
					EligibleMonths:             12,
					YTDEmployee:                USDFromCents(250000),
					YTDEmployer:                USDFromCents(50000),
					CurrentEmployeePerPaycheck: USDFromCents(25000),
				},
			},
		},
		PriorYear: &PaycheckPriorYearInput{
			ReturnFiled: true,
			TotalTax:    USDFromCents(5800000),
			AGI:         USDFromCents(32000000),
		},
	}

	got, err := CheckPaycheckPace(ctx, req)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(Case B): %v", err)
	}

	ft := got.FederalTax
	if ft.ProjectedGrossW2Wages.Cents() != 36000056 ||
		ft.ProjectedTaxableW2Wages.Cents() != 35175056 ||
		ft.ProjectedMedicareWages.Cents() != 35175056 ||
		ft.ProjectedAGI.Cents() != 35175056 {
		t.Fatalf("Case B wages = (gross=%s taxable=%s med=%s agi=%s), want (360000.56, 351750.56, 351750.56, 351750.56)",
			ft.ProjectedGrossW2Wages, ft.ProjectedTaxableW2Wages, ft.ProjectedMedicareWages, ft.ProjectedAGI)
	}
	if ft.StandardPlusAgedDeduction.Cents() != 3220000 ||
		ft.OrdinaryTaxableIncome.Cents() != 31955056 ||
		ft.OrdinaryIncomeTax.Cents() != 6188813 ||
		ft.AdditionalMedicareTax.Cents() != 91576 ||
		ft.ProjectedTotalFederalTax.Cents() != 6280389 {
		t.Fatalf("Case B tax = (std=%s ordTaxable=%s ordTax=%s addMed=%s total=%s), want (32200.00, 319550.56, 61888.13, 915.76, 62803.89)",
			ft.StandardPlusAgedDeduction, ft.OrdinaryTaxableIncome, ft.OrdinaryIncomeTax, ft.AdditionalMedicareTax, ft.ProjectedTotalFederalTax)
	}
	if ft.ProjectedIncomeTaxWithholding.Cents() != 5520000 ||
		ft.ProjectedAdditionalMedicareWithholding.Cents() != 0 ||
		ft.ProjectedTotalWithholding.Cents() != 5520000 ||
		ft.ProjectedBalanceDue.Cents() != 760389 ||
		ft.NetAdditionalMedicareDrift.Cents() != 91576 {
		t.Fatalf("Case B withholding/drift = %+v", ft)
	}

	sh := got.SafeHarbor
	if sh.SafeHarborMet || sh.BindingMethod != specialist.SafeHarborMethodCurrentYear90 ||
		sh.CurrentYear90Target.Cents() != 5652350 ||
		sh.PriorYearTarget == nil || sh.PriorYearTarget.Cents() != 6380000 ||
		sh.PriorYearPctBps == nil || *sh.PriorYearPctBps != 11000 ||
		sh.SafeHarborShortfall.Cents() != 132350 ||
		sh.ExtraWithholdingNeededForSafeHarbor.Cents() != 132350 ||
		sh.ExtraWithholdingNeededForZeroBalance.Cents() != 760389 ||
		sh.RecommendedW4AdjustmentEarnerID != "spouse-a" {
		t.Fatalf("Case B safeHarbor = %+v", sh)
	}

	// Verify per-earner Medicare wages, W-4 assignment, and non-recommended earner $0.00.
	ea, eb := got.Earners[0], got.Earners[1]
	if ea.ID != "spouse-a" || ea.ProjectedMedicareWages.Cents() != 17562556 ||
		!ea.RecommendedW4AdjustmentEarner ||
		ea.W4Step4cExtraPerPaycheckForSafeHarbor == nil || ea.W4Step4cExtraPerPaycheckForSafeHarbor.Cents() != 16544 ||
		ea.W4Step4cExtraPerPaycheckForZeroBalance == nil || ea.W4Step4cExtraPerPaycheckForZeroBalance.Cents() != 95049 {
		t.Fatalf("Case B spouse-a = %+v", ea)
	}
	if eb.ID != "spouse-b" || eb.ProjectedMedicareWages.Cents() != 17612500 ||
		eb.RecommendedW4AdjustmentEarner ||
		eb.W4Step4cExtraPerPaycheckForSafeHarbor == nil || eb.W4Step4cExtraPerPaycheckForSafeHarbor.Cents() != 0 ||
		eb.W4Step4cExtraPerPaycheckForZeroBalance == nil || eb.W4Step4cExtraPerPaycheckForZeroBalance.Cents() != 0 {
		t.Fatalf("Case B spouse-b = %+v", eb)
	}
	if got.HouseholdHSA == nil || !got.HouseholdHSA.SharedFamilyCapApplied ||
		got.HouseholdHSA.CombinedExcessContributions.Cents() != 85000 {
		t.Fatalf("Case B householdHsa = %+v", got.HouseholdHSA)
	}

	// Tie-breaking check: equal projected gross picks first earner in input order.
	tieReq := req
	tieReq.Earners = []PaycheckEarnerInput{req.Earners[0], req.Earners[1]}
	tieReq.Earners[0].GrossPerPaycheck = USDFromCents(750000)
	tieRes, err := CheckPaycheckPace(ctx, tieReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(tie): %v", err)
	}
	if tieRes.SafeHarbor.RecommendedW4AdjustmentEarnerID != "spouse-a" || !tieRes.Earners[0].RecommendedW4AdjustmentEarner || tieRes.Earners[1].RecommendedW4AdjustmentEarner {
		t.Fatalf("equal-gross tie should select first input earner, got %q", tieRes.SafeHarbor.RecommendedW4AdjustmentEarnerID)
	}

	// Fallback check: highest-gross earner with remainingPayPeriods == 0 selects second earner.
	fallbackReq := req
	fallbackReq.Earners = []PaycheckEarnerInput{req.Earners[0], req.Earners[1]}
	fallbackReq.Earners[0].RemainingPayPeriods = 0
	fallbackReq.Earners[0].YTDGross = USDFromCents(20000000)
	fbRes, err := CheckPaycheckPace(ctx, fallbackReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(fallback): %v", err)
	}
	if fbRes.SafeHarbor.RecommendedW4AdjustmentEarnerID != "spouse-b" ||
		fbRes.Earners[0].W4Step4cExtraPerPaycheckForSafeHarbor != nil ||
		!fbRes.Earners[1].RecommendedW4AdjustmentEarner ||
		fbRes.Earners[1].W4Step4cExtraPerPaycheckForSafeHarbor == nil {
		t.Fatalf("fallback earner selection failed: rec=%q e0=%+v e1=%+v",
			fbRes.SafeHarbor.RecommendedW4AdjustmentEarnerID, fbRes.Earners[0], fbRes.Earners[1])
	}
}

func TestCheckPaycheckPaceCaseCSecure20Section603Boundaries(t *testing.T) {
	ctx := context.Background()

	// Case C from #755: Single age 61 (super catch-up $11,250.00), 6 rem x $8,000.00,
	// ytdGross $144,000.00 ($192,000.00 annual), k401 ytdPreTax $22,000.00, currPreTax $2,291.67.
	buildCaseC := func(priorFICA int64, planOffersRoth *bool) PaycheckPaceRequest {
		fica := USDFromCents(priorFICA)
		return PaycheckPaceRequest{
			TaxYear:      2026,
			FilingStatus: "single",
			Earners: []PaycheckEarnerInput{
				{
					ID:                                   "primary",
					Age:                                  61,
					RemainingPayPeriods:                  6,
					GrossPerPaycheck:                     USDFromCents(800000),
					YTDGross:                             USDFromCents(14400000),
					YTDFederalWithholding:                USDFromCents(2000000),
					CurrentFederalWithholdingPerPaycheck: USDFromCents(100000),
					K401: &Paycheck401kInput{
						YTDPreTaxDeferral:          USDFromCents(2200000),
						CurrentPreTaxPerPaycheck:   USDFromCents(229167),
						PriorYearEmployerFICAWages: &fica,
						PlanOffersRoth:             planOffersRoth,
					},
				},
			},
		}
	}

	// C1: > $150,000.00 triggers mandatory Roth catch-up reclassification -> $28,934.00 federal tax.
	c1, err := CheckPaycheckPace(ctx, buildCaseC(15000001, nil))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(C1): %v", err)
	}
	if !c1.Earners[0].K401.MandatoryRothCatchup ||
		c1.Earners[0].K401.ReclassifiedToRothCatchup.Cents() != 1125000 ||
		c1.FederalTax.ProjectedTaxableW2Wages.Cents() != 16750000 ||
		c1.FederalTax.OrdinaryTaxableIncome.Cents() != 15140000 ||
		c1.FederalTax.ProjectedTotalFederalTax.Cents() != 2893400 {
		t.Fatalf("Case C1 mismatch: tax=%+v k401=%+v", c1.FederalTax, c1.Earners[0].K401)
	}
	if !hasPaycheckWarningCode(c1.Warnings, PaycheckWarningMandatoryRothCatchupReclassified) {
		t.Fatalf("Case C1 missing reclassification warning: %+v", c1.Warnings)
	}

	// C2: == $150,000.00 stays pre-tax -> $26,234.00 federal tax (exact $2,700.00 delta).
	c2, err := CheckPaycheckPace(ctx, buildCaseC(15000000, nil))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(C2): %v", err)
	}
	if c2.Earners[0].K401.MandatoryRothCatchup ||
		c2.FederalTax.ProjectedTaxableW2Wages.Cents() != 15625000 ||
		c2.FederalTax.OrdinaryTaxableIncome.Cents() != 14015000 ||
		c2.FederalTax.ProjectedTotalFederalTax.Cents() != 2623400 {
		t.Fatalf("Case C2 mismatch: tax=%+v k401=%+v", c2.FederalTax, c2.Earners[0].K401)
	}
	if delta := c1.FederalTax.ProjectedTotalFederalTax.Cents() - c2.FederalTax.ProjectedTotalFederalTax.Cents(); delta != 270000 {
		t.Fatalf("Case C1 - C2 tax delta = %d cents, want 270000 ($2,700.00)", delta)
	}

	// C3: > $150,000.00 and planOffersRoth == false -> $24,500.00 cap + warning.
	noRoth := false
	c3, err := CheckPaycheckPace(ctx, buildCaseC(15000001, &noRoth))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(C3): %v", err)
	}
	if c3.Earners[0].K401.EffectiveCatchupLimit.Cents() != 0 ||
		c3.Earners[0].K401.TotalElectiveLimit.Cents() != 2450000 ||
		c3.FederalTax.ProjectedTaxableW2Wages.Cents() != 16750000 ||
		c3.FederalTax.ProjectedTotalFederalTax.Cents() != 2893400 {
		t.Fatalf("Case C3 mismatch: tax=%+v k401=%+v", c3.FederalTax, c3.Earners[0].K401)
	}
	if !hasPaycheckWarningCode(c3.Warnings, PaycheckWarningMandatoryRothCatchupPlanLacks) {
		t.Fatalf("Case C3 missing mandatory_roth_catchup_plan_lacks_roth warning: %+v", c3.Warnings)
	}
}

func TestCheckPaycheckPaceCaseDMidYearJobChangeAndSupplemental(t *testing.T) {
	ctx := context.Background()

	// Case D from #755: Mid-year job change, Single age 40, 10 rem x $6,000.00,
	// ytdGross $60,000.00, expectedSupplementalPay $30,000.00 (auto 22% WH $6,600.00),
	// ytdWH $9,000.00, currWH $900.00. k401: ytdPreTax $8,000.00, currPreTax $1,000.00.
	// priorEmployer: ytdGross $110,000.00, ytdPreTax401k $12,000.00, ytdFederalWithholding $18,000.00.
	req := PaycheckPaceRequest{
		TaxYear:      2026,
		FilingStatus: "single",
		Earners: []PaycheckEarnerInput{
			{
				ID:                                   "primary",
				Age:                                  40,
				RemainingPayPeriods:                  10,
				GrossPerPaycheck:                     USDFromCents(600000),
				YTDGross:                             USDFromCents(6000000),
				YTDFederalWithholding:                USDFromCents(900000),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(90000),
				ExpectedSupplementalPay:              USDFromCents(3000000),
				K401: &Paycheck401kInput{
					YTDPreTaxDeferral:        USDFromCents(800000),
					CurrentPreTaxPerPaycheck: USDFromCents(100000),
				},
				PriorEmployer: &PaycheckPriorEmployerInput{
					YTDGross:              USDFromCents(11000000),
					YTDPreTax401k:         USDFromCents(1200000),
					YTDFederalWithholding: USDFromCents(1800000),
				},
			},
		},
	}

	got, err := CheckPaycheckPace(ctx, req)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(Case D): %v", err)
	}

	ft := got.FederalTax
	if ft.ProjectedGrossW2Wages.Cents() != 26000000 ||
		ft.ProjectedTaxableW2Wages.Cents() != 23550000 ||
		ft.ProjectedMedicareWages.Cents() != 26000000 ||
		ft.OrdinaryTaxableIncome.Cents() != 21940000 ||
		ft.OrdinaryIncomeTax.Cents() != 4666400 ||
		ft.AdditionalMedicareTax.Cents() != 54000 ||
		ft.ProjectedTotalFederalTax.Cents() != 4720400 ||
		ft.ProjectedIncomeTaxWithholding.Cents() != 4260000 ||
		ft.ProjectedAdditionalMedicareWithholding.Cents() != 0 ||
		ft.ProjectedTotalWithholding.Cents() != 4260000 ||
		ft.ProjectedBalanceDue.Cents() != 460400 ||
		ft.NetAdditionalMedicareDrift.Cents() != 54000 {
		t.Fatalf("Case D federalTax = %+v", ft)
	}

	sh := got.SafeHarbor
	if !sh.SafeHarborMet || sh.BindingMethod != specialist.SafeHarborMethodCurrentYear90 ||
		sh.CurrentYear90Target.Cents() != 4248360 ||
		sh.SafeHarborShortfall.Cents() != 0 ||
		sh.SafeHarborSurplus.Cents() != 11640 ||
		sh.ExtraWithholdingNeededForSafeHarbor.Cents() != 0 ||
		sh.ExtraWithholdingNeededForZeroBalance.Cents() != 460400 {
		t.Fatalf("Case D safeHarbor = %+v", sh)
	}

	e := got.Earners[0]
	if e.ProjectedSupplementalWithholding.Cents() != 660000 ||
		e.ProjectedIncomeTaxWithholding.Cents() != 4260000 ||
		e.ProjectedAdditionalMedicareWithholding.Cents() != 0 ||
		e.W4Step4cExtraPerPaycheckForSafeHarbor == nil || e.W4Step4cExtraPerPaycheckForSafeHarbor.Cents() != 0 ||
		e.W4Step4cExtraPerPaycheckForZeroBalance == nil || e.W4Step4cExtraPerPaycheckForZeroBalance.Cents() != 46040 {
		t.Fatalf("Case D earner = %+v", e)
	}
	if e.K401 == nil || e.K401.ProjectedExcessDeferral.Cents() != 550000 ||
		e.K401.RemainingIRSRoom.Cents() != 450000 ||
		e.K401.RecommendedPerPaycheckToHitCap == nil || e.K401.RecommendedPerPaycheckToHitCap.Cents() != 45000 {
		t.Fatalf("Case D k401 = %+v", e.K401)
	}
	if !hasPaycheckWarningCode(got.Warnings, PaycheckWarningProjected402gExcessDeferral) {
		t.Fatalf("Case D missing projected_402g_excess_deferral warning: %+v", got.Warnings)
	}
}

func TestCheckPaycheckPaceCaseEMFSAndBelow1000Boundaries(t *testing.T) {
	ctx := context.Background()

	// Case E1/E2: MFS $75,000.01 vs $75,000.00 110% threshold.
	buildMFS := func(priorAGI int64) PaycheckPaceRequest {
		return PaycheckPaceRequest{
			TaxYear:      2026,
			FilingStatus: "married_separate",
			Earners: []PaycheckEarnerInput{
				{
					ID:                                   "primary",
					Age:                                  42,
					RemainingPayPeriods:                  10,
					GrossPerPaycheck:                     USDFromCents(400000),
					YTDGross:                             USDFromCents(6000000),
					YTDFederalWithholding:                USDFromCents(720000),
					CurrentFederalWithholdingPerPaycheck: USDFromCents(40000),
				},
			},
			PriorYear: &PaycheckPriorYearInput{
				ReturnFiled: true,
				TotalTax:    USDFromCents(1100000),
				AGI:         USDFromCents(priorAGI),
			},
		}
	}

	e1, err := CheckPaycheckPace(ctx, buildMFS(7500001))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(E1): %v", err)
	}
	if e1.FederalTax.OrdinaryTaxableIncome.Cents() != 8390000 ||
		e1.FederalTax.ProjectedTotalFederalTax.Cents() != 1317000 ||
		e1.SafeHarbor.SafeHarborMet ||
		e1.SafeHarbor.BindingMethod != specialist.SafeHarborMethodCurrentYear90 ||
		e1.SafeHarbor.PriorYearHighIncomeThreshold == nil || e1.SafeHarbor.PriorYearHighIncomeThreshold.Cents() != 7500000 ||
		e1.SafeHarbor.PriorYearPctBps == nil || *e1.SafeHarbor.PriorYearPctBps != 11000 ||
		e1.SafeHarbor.PriorYearTarget == nil || e1.SafeHarbor.PriorYearTarget.Cents() != 1210000 ||
		e1.SafeHarbor.SafeHarborShortfall.Cents() != 65300 {
		t.Fatalf("Case E1 mismatch: tax=%+v sh=%+v", e1.FederalTax, e1.SafeHarbor)
	}

	e2, err := CheckPaycheckPace(ctx, buildMFS(7500000))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(E2): %v", err)
	}
	if !e2.SafeHarbor.SafeHarborMet ||
		e2.SafeHarbor.BindingMethod != specialist.SafeHarborMethodPriorYear100 ||
		e2.SafeHarbor.PriorYearPctBps == nil || *e2.SafeHarbor.PriorYearPctBps != 10000 ||
		e2.SafeHarbor.PriorYearTarget == nil || e2.SafeHarbor.PriorYearTarget.Cents() != 1100000 ||
		e2.SafeHarbor.SafeHarborSurplus.Cents() != 20000 ||
		e2.SafeHarbor.SafeHarborShortfall.Cents() != 0 {
		t.Fatalf("Case E2 mismatch: sh=%+v", e2.SafeHarbor)
	}

	// Case E3: Single gross $56,100.00 (taxable $40,000.00, tax $4,552.00),
	// Section 31 withholding $3,552.01 (gap $999.99 < $1,000 -> met) vs
	// $3,552.00 (gap $1,000.00 -> unmet, shortfall $0.01).
	buildE3 := func(whCents, estCents int64) PaycheckPaceRequest {
		return PaycheckPaceRequest{
			TaxYear:      2026,
			FilingStatus: "single",
			Earners: []PaycheckEarnerInput{
				{
					ID:                                   "primary",
					Age:                                  35,
					RemainingPayPeriods:                  1,
					GrossPerPaycheck:                     USDFromCents(0),
					YTDGross:                             USDFromCents(5610000),
					YTDFederalWithholding:                USDFromCents(whCents),
					CurrentFederalWithholdingPerPaycheck: USDFromCents(0),
				},
			},
			EstimatedTaxPaymentsMade: USDFromCents(estCents),
		}
	}

	e3Met, err := CheckPaycheckPace(ctx, buildE3(355201, 0))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(E3 met): %v", err)
	}
	if e3Met.FederalTax.ProjectedTotalFederalTax.Cents() != 455200 ||
		!e3Met.SafeHarbor.SafeHarborMet ||
		e3Met.SafeHarbor.BindingMethod != specialist.SafeHarborMethodBelow1000 ||
		e3Met.SafeHarbor.TaxMinusWithholding.Cents() != 99999 ||
		e3Met.SafeHarbor.SafeHarborShortfall.Cents() != 0 {
		t.Fatalf("Case E3 met mismatch: tax=%+v sh=%+v", e3Met.FederalTax, e3Met.SafeHarbor)
	}

	e3Unmet, err := CheckPaycheckPace(ctx, buildE3(355200, 0))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(E3 unmet): %v", err)
	}
	if e3Unmet.SafeHarbor.SafeHarborMet ||
		e3Unmet.SafeHarbor.BindingMethod != specialist.SafeHarborMethodBelow1000 ||
		e3Unmet.SafeHarbor.TaxMinusWithholding.Cents() != 100000 ||
		e3Unmet.SafeHarbor.SafeHarborShortfall.Cents() != 1 ||
		e3Unmet.SafeHarbor.ExtraWithholdingNeededForSafeHarbor.Cents() != 1 ||
		e3Unmet.Earners[0].W4Step4cExtraPerPaycheckForSafeHarbor.Cents() != 1 {
		t.Fatalf("Case E3 unmet mismatch: sh=%+v earner=%+v", e3Unmet.SafeHarbor, e3Unmet.Earners[0])
	}

	// Estimated payments do NOT satisfy the IRC §6654(e)(1) < $1,000 Section 31 withholding test.
	e3WithEst, err := CheckPaycheckPace(ctx, buildE3(355200, 50000))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(E3 with estimated): %v", err)
	}
	if e3WithEst.SafeHarbor.SafeHarborMet ||
		e3WithEst.SafeHarbor.TaxMinusWithholding.Cents() != 100000 ||
		e3WithEst.SafeHarbor.SafeHarborShortfall.Cents() != 1 {
		t.Fatalf("Case E3 estimated payments must not satisfy <$1,000 withholding-only rule: sh=%+v", e3WithEst.SafeHarbor)
	}
}

func TestCheckPaycheckPaceCaseFSingleEarnerMFJSeniorsNIITAndYearEnd(t *testing.T) {
	ctx := context.Background()

	// Case F from #755: Single-earner MFJ (age 65, spouseAge 65), remainingPayPeriods 0,
	// ytdGross $240,000.00, ytdFederalWithholding $38,000.00, otherOrdinaryIncome $10,000.00,
	// longTermCapitalGains $40,000.00, otherNetInvestmentIncome $10,000.00.
	spouse65 := 65
	req := PaycheckPaceRequest{
		TaxYear:                  2026,
		FilingStatus:             "married_joint",
		SpouseAge:                &spouse65,
		OtherOrdinaryIncome:      USDFromCents(1000000),
		LongTermCapitalGains:     USDFromCents(4000000),
		OtherNetInvestmentIncome: USDFromCents(1000000),
		Earners: []PaycheckEarnerInput{
			{
				ID:                                   "primary",
				Age:                                  65,
				RemainingPayPeriods:                  0,
				GrossPerPaycheck:                     USDFromCents(1000000),
				YTDGross:                             USDFromCents(24000000),
				YTDFederalWithholding:                USDFromCents(3800000),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(0),
			},
		},
	}

	got, err := CheckPaycheckPace(ctx, req)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(Case F): %v", err)
	}

	ft := got.FederalTax
	if ft.ProjectedAGI.Cents() != 29000000 ||
		ft.DeductionMethod != "standard" ||
		ft.StandardPlusAgedDeduction.Cents() != 3550000 ||
		ft.SeniorEnhancedDeduction.Cents() != 0 ||
		ft.TotalDeductionApplied.Cents() != 3550000 ||
		ft.OrdinaryTaxableIncome.Cents() != 21450000 ||
		ft.LTCGTaxableIncome.Cents() != 4000000 ||
		ft.OrdinaryIncomeTax.Cents() != 3667600 ||
		ft.LTCGTax.Cents() != 600000 ||
		ft.NIITTax.Cents() != 152000 ||
		ft.AdditionalMedicareTax.Cents() != 0 ||
		ft.ProjectedTotalFederalTax.Cents() != 4419600 ||
		ft.ProjectedIncomeTaxWithholding.Cents() != 3800000 ||
		ft.ProjectedAdditionalMedicareWithholding.Cents() != 36000 ||
		ft.ProjectedTotalWithholding.Cents() != 3836000 ||
		ft.ProjectedBalanceDue.Cents() != 583600 ||
		ft.ProjectedOverwithholding.Cents() != 0 ||
		ft.NetAdditionalMedicareDrift.Cents() != -36000 {
		t.Fatalf("Case F federalTax = %+v", ft)
	}

	sh := got.SafeHarbor
	if sh.SafeHarborMet || sh.BindingMethod != specialist.SafeHarborMethodCurrentYear90 ||
		sh.CurrentYear90Target.Cents() != 3977640 ||
		sh.SafeHarborShortfall.Cents() != 141640 ||
		sh.ExtraWithholdingNeededForSafeHarbor.Cents() != 141640 ||
		sh.ExtraWithholdingNeededForZeroBalance.Cents() != 583600 ||
		sh.RecommendedW4AdjustmentEarnerID != "" {
		t.Fatalf("Case F safeHarbor = %+v", sh)
	}

	e := got.Earners[0]
	if e.RecommendedW4AdjustmentEarner ||
		e.W4Step4cExtraPerPaycheckForSafeHarbor != nil ||
		e.W4Step4cExtraPerPaycheckForZeroBalance != nil {
		t.Fatalf("Case F earner W-4 must be nil with remainingPayPeriods=0: %+v", e)
	}
	if !hasPaycheckWarningCode(got.Warnings, PaycheckWarningNoRemainingPayPeriodsWithholding) {
		t.Fatalf("Case F missing no_remaining_pay_periods_for_withholding warning: %+v", got.Warnings)
	}
	if got.HouseholdHSA != nil {
		t.Fatalf("Case F householdHsa = %+v, want nil", got.HouseholdHSA)
	}
}

func TestCheckPaycheckPaceItemizedSection68CreditsSection125AndOverrides(t *testing.T) {
	ctx := context.Background()

	// 1. Itemized deductions with OBBBA SALT cap, IRC §68 2/37 reduction,
	//    nonrefundable + refundable credits, Section 125 pre-tax deductions,
	//    and explicit supplemental + prior-employer Additional Medicare WH overrides.
	// Single age 45:
	//   currEmpGross = $700,000 + 2*$25,000 + $100,000 = $850,000
	//   currEmpSec125 = $4,000 + 2*$500 = $5,000
	//   priorEmpGross = $50,000, priorEmpSec125 = $1,000, priorEmpAddMedWH override = $123.45
	//   totalGross = $900,000; totalSec125 = $6,000
	//   k401 pre-tax = $24,500 (excludes from taxable W-2, NOT Medicare)
	//   medicareWages = $894,000; taxableW2 = $869,500; AGI = $869,500
	//   SALT paid $50,000 -> 2026 Single SALT phaseout above $505k hits floor $10,000
	//   otherItemized = $40,000 -> grossItemized = $50,000
	//   Single 35% bracket top = $640,600; preItemizedTaxable = $869,500 -> excess = $228,900 >= $50,000
	//   IRC §68 reduction = roundHalfAway(2 * 5000000 / 37) = $2,702.70 -> allowed itemized = $47,297.30
	suppWHOverride := USDFromCents(2500000)
	priorAddMedOverride := USDFromCents(12345)
	req := PaycheckPaceRequest{
		TaxYear:                 2026,
		FilingStatus:            "single",
		StateAndLocalTaxesPaid:  USDFromCents(5000000),
		OtherItemizedDeductions: USDFromCents(4000000),
		NonrefundableTaxCredits: USDFromCents(200000),
		RefundableTaxCredits:    USDFromCents(150000),
		Earners: []PaycheckEarnerInput{
			{
				ID:                                   "exec",
				Age:                                  45,
				RemainingPayPeriods:                  2,
				GrossPerPaycheck:                     USDFromCents(2500000),
				YTDGross:                             USDFromCents(70000000),
				YTDFederalWithholding:                USDFromCents(20000000),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(1000000),
				ExpectedSupplementalPay:              USDFromCents(10000000),
				ExpectedSupplementalWithholding:      &suppWHOverride,
				YTDPreTaxSection125:                  USDFromCents(400000),
				PreTaxSection125PerPaycheck:          USDFromCents(50000),
				K401: &Paycheck401kInput{
					YTDPreTaxDeferral:        USDFromCents(2450000),
					CurrentPreTaxPerPaycheck: USDFromCents(0),
				},
				PriorEmployer: &PaycheckPriorEmployerInput{
					YTDGross:                         USDFromCents(5000000),
					YTDPreTaxSection125:              USDFromCents(100000),
					YTDFederalWithholding:            USDFromCents(1000000),
					YTDAdditionalMedicareWithholding: &priorAddMedOverride,
				},
			},
		},
	}

	got, err := CheckPaycheckPace(ctx, req)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(itemized/credits/overrides): %v", err)
	}
	ft := got.FederalTax
	if ft.ProjectedGrossW2Wages.Cents() != 90000000 ||
		ft.ProjectedMedicareWages.Cents() != 89400000 ||
		ft.ProjectedTaxableW2Wages.Cents() != 86950000 {
		t.Fatalf("wages = (gross=%s med=%s taxable=%s), want (900000.00, 894000.00, 869500.00)",
			ft.ProjectedGrossW2Wages, ft.ProjectedMedicareWages, ft.ProjectedTaxableW2Wages)
	}
	if ft.DeductionMethod != "itemized" ||
		ft.Section68Reduction.Cents() != 270270 ||
		ft.TotalDeductionApplied.Cents() != 4729730 {
		t.Fatalf("deduction = (%q sec68=%s total=%s), want (itemized, 2702.70, 47297.30)",
			ft.DeductionMethod, ft.Section68Reduction, ft.TotalDeductionApplied)
	}
	// Verify nonrefundable + refundable credits applied cleanly to ProjectedTotalFederalTax.
	wantTotalTax := ft.OrdinaryIncomeTax.Cents() - 200000 + ft.AdditionalMedicareTax.Cents() - 150000
	if ft.ProjectedTotalFederalTax.Cents() != wantTotalTax {
		t.Fatalf("projectedTotalFederalTax = %s, want %s", ft.ProjectedTotalFederalTax, USDFromCents(wantTotalTax))
	}
	// Verify explicit supplemental WH ($25,000) and prior AddMed WH ($123.45) overrides.
	// Current employer Medicare wages = $850,000 - $5,000 = $845,000 -> 0.9% * $645,000 = $5,805.00.
	// Total AddMed WH = $5,805.00 + $123.45 = $5,928.45.
	if got.Earners[0].ProjectedSupplementalWithholding.Cents() != 2500000 ||
		ft.ProjectedAdditionalMedicareWithholding.Cents() != 592845 {
		t.Fatalf("overrides mismatch: suppWH=%s addMedWH=%s, want (25000.00, 5928.45)",
			got.Earners[0].ProjectedSupplementalWithholding, ft.ProjectedAdditionalMedicareWithholding)
	}

	// 2. Nonrefundable credits cannot offset NIIT/Additional Medicare Tax, and excess
	//    refundable credits produce a full refund without losing excess dollars.
	creditReq := PaycheckPaceRequest{
		TaxYear:                  2026,
		FilingStatus:             "single",
		LongTermCapitalGains:     USDFromCents(2000000),
		NonrefundableTaxCredits:  USDFromCents(99999900),
		RefundableTaxCredits:     USDFromCents(500000),
		EstimatedTaxPaymentsMade: USDFromCents(0),
		Earners: []PaycheckEarnerInput{
			{
				ID:                                   "primary",
				Age:                                  35,
				RemainingPayPeriods:                  0,
				GrossPerPaycheck:                     USDFromCents(0),
				YTDGross:                             USDFromCents(22000000),
				YTDFederalWithholding:                USDFromCents(100000),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(0),
			},
		},
	}
	creditRes, err := CheckPaycheckPace(ctx, creditReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(excess credits): %v", err)
	}
	// Regular tax reduced to $0 by nonrefundable credit; NIIT ($760.00 = 3.8% * $20k)
	// + Additional Medicare ($180.00 = 0.9% * $20k) = $940.00 remain before refundable credit.
	// Refundable credit ($5,000.00) wipes out $940.00 (totalTax = $0.00) and leaves
	// $4,060.00 excess refundable + $1,000.00 income WH + $180.00 AddMed WH = $5,240.00 refund!
	if creditRes.FederalTax.NIITTax.Cents() != 76000 ||
		creditRes.FederalTax.AdditionalMedicareTax.Cents() != 18000 ||
		creditRes.FederalTax.ProjectedTotalFederalTax.Cents() != 0 ||
		creditRes.FederalTax.ProjectedTotalPayments.Cents() != 524000 ||
		creditRes.FederalTax.ProjectedBalanceDue.Cents() != -524000 ||
		creditRes.FederalTax.ProjectedOverwithholding.Cents() != 524000 ||
		!creditRes.SafeHarbor.SafeHarborMet {
		t.Fatalf("excess credits mismatch: tax=%+v sh=%+v", creditRes.FederalTax, creditRes.SafeHarbor)
	}
	// Zero extra withholding needed at remainingPayPeriods == 0 -> no spurious warning.
	if hasPaycheckWarningCode(creditRes.Warnings, PaycheckWarningNoRemainingPayPeriodsWithholding) {
		t.Fatalf("unexpected no_remaining_pay_periods_for_withholding warning when overwithheld: %+v", creditRes.Warnings)
	}
}

func TestCheckPaycheckPaceFailClosedUnsupportedWarningsOrderPointersAndContext(t *testing.T) {
	ctx := context.Background()

	// 1. Fail-closed unsupported through CheckPaycheckPace omits numeric summaries,
	//    exclusions, and assumptions, and emits exact RFC 6901 pointers.
	unsupReq := baseSinglePaycheckRequest()
	unsupReq.RequiredTaxTreatments = []string{PaycheckTreatmentStateTax, PaycheckTreatmentAMT}
	unsupRes, err := CheckPaycheckPace(ctx, unsupReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(unsupported): %v", err)
	}
	if unsupRes.Status != PaycheckPaceStatusUnsupported ||
		unsupRes.FederalTax != nil || unsupRes.SafeHarbor != nil ||
		len(unsupRes.Earners) != 0 || unsupRes.HouseholdHSA != nil ||
		len(unsupRes.Exclusions) != 0 || len(unsupRes.Assumptions) != 0 ||
		unsupRes.Warnings == nil || len(unsupRes.Warnings) != 0 {
		t.Fatalf("unsupported result not properly fail-closed: %+v", unsupRes)
	}
	if len(unsupRes.UnsupportedElections) != 2 ||
		unsupRes.UnsupportedElections[0].Code != PaycheckTreatmentStateTax ||
		unsupRes.UnsupportedElections[0].Pointer != "/requiredTaxTreatments/0" ||
		unsupRes.UnsupportedElections[1].Code != PaycheckTreatmentAMT ||
		unsupRes.UnsupportedElections[1].Pointer != "/requiredTaxTreatments/1" {
		t.Fatalf("unsupportedElections = %+v", unsupRes.UnsupportedElections)
	}
	rawUnsup, err := json.Marshal(unsupRes)
	if err != nil {
		t.Fatalf("marshal unsupported result: %v", err)
	}
	var unsupObj map[string]any
	if err := json.Unmarshal(rawUnsup, &unsupObj); err != nil {
		t.Fatalf("unmarshal unsupported JSON: %v", err)
	}
	for _, omitted := range []string{"federalTax", "safeHarbor", "earners", "householdHsa", "exclusions", "assumptions"} {
		if _, exists := unsupObj[omitted]; exists {
			t.Fatalf("unsupported JSON must omit %q, got %s", omitted, string(rawUnsup))
		}
	}

	// 2. Deterministic warning sorting across high / warning / info severities.
	warnReq := PaycheckPaceRequest{
		TaxYear:      2026,
		FilingStatus: "single",
		Earners: []PaycheckEarnerInput{
			{
				ID:                                   "primary",
				Age:                                  55,
				RemainingPayPeriods:                  10,
				GrossPerPaycheck:                     USDFromCents(600000),
				YTDGross:                             USDFromCents(6000000),
				YTDFederalWithholding:                USDFromCents(500000),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(50000),
				K401: &Paycheck401kInput{
					YTDPreTaxDeferral:        USDFromCents(1500000),
					CurrentPreTaxPerPaycheck: USDFromCents(200000),
				},
				HSA: &PaycheckHSAInput{
					Coverage:                   PaycheckHSACoverageSelfOnly,
					EligibleMonths:             6,
					LastMonthRule:              true,
					YTDEmployee:                USDFromCents(500000),
					CurrentEmployeePerPaycheck: USDFromCents(10000),
				},
				PriorEmployer: &PaycheckPriorEmployerInput{
					YTDGross:      USDFromCents(5000000),
					YTDPreTax401k: USDFromCents(1000000),
				},
			},
		},
	}
	warnRes, err := CheckPaycheckPace(ctx, warnReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(warnings order): %v", err)
	}
	// Expect high (projected_402g_excess_deferral, projected_hsa_excess_contribution),
	// then warning (prior_year_fica_wages_not_provided), then info (hsa_last_month_testing_period).
	wantCodes := []string{
		PaycheckWarningProjected402gExcessDeferral,
		PaycheckWarningProjectedHSAExcessContribution,
		PaycheckWarningPriorYearFICAWagesNotProvided,
		PaycheckWarningHSALastMonthTestingPeriod,
	}
	gotCodes := make([]string, len(warnRes.Warnings))
	for i, w := range warnRes.Warnings {
		gotCodes[i] = w.Code
	}
	if !slices.Equal(gotCodes, wantCodes) {
		t.Fatalf("warning order = %v, want %v (full: %+v)", gotCodes, wantCodes, warnRes.Warnings)
	}

	// 3. End-to-end RFC 6901 pointer errors through CheckPaycheckPace.
	badYear := baseSinglePaycheckRequest()
	badYear.TaxYear = 2025
	_, err = CheckPaycheckPace(ctx, badYear)
	assertPaycheckInvalidPointer(t, err, "/taxYear")

	badStatus := baseSinglePaycheckRequest()
	badStatus.FilingStatus = "widowed"
	_, err = CheckPaycheckPace(ctx, badStatus)
	assertPaycheckInvalidPointer(t, err, "/filingStatus")

	badTreatment := baseSinglePaycheckRequest()
	badTreatment.RequiredTaxTreatments = []string{"not_a_treatment"}
	_, err = CheckPaycheckPace(ctx, badTreatment)
	assertPaycheckInvalidPointer(t, err, "/requiredTaxTreatments/0")

	badNegGross := baseSinglePaycheckRequest()
	badNegGross.Earners[0].GrossPerPaycheck = USDFromCents(-1)
	_, err = CheckPaycheckPace(ctx, badNegGross)
	assertPaycheckInvalidPointer(t, err, "/earners/0/grossPerPaycheck")

	// 4. Context cancellation returns context.Canceled immediately.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := CheckPaycheckPace(canceledCtx, baseSinglePaycheckRequest()); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context error = %v, want context.Canceled", err)
	}
}

func TestCheckPaycheckPaceSupplementalTierOBBBAPartialSeniorAndPriorOnly401k(t *testing.T) {
	ctx := context.Background()

	// 1. Supplemental wages crossing $1,000,000.00 (22% up to $1M, 37% above)
	//    + prior-employer 401(k) pre-tax exclusion when current employer has k401 == nil.
	suppReq := PaycheckPaceRequest{
		TaxYear:      2026,
		FilingStatus: "single",
		Earners: []PaycheckEarnerInput{
			{
				ID:                                   "exec",
				Age:                                  45,
				RemainingPayPeriods:                  2,
				GrossPerPaycheck:                     USDFromCents(1000000),
				YTDGross:                             USDFromCents(95000000),
				YTDFederalWithholding:                USDFromCents(25000000),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(300000),
				YTDSupplementalPay:                   USDFromCents(90000000),
				ExpectedSupplementalPay:              USDFromCents(20000000),
				PriorEmployer: &PaycheckPriorEmployerInput{
					YTDGross:              USDFromCents(5000000),
					YTDPreTax401k:         USDFromCents(1200000),
					YTDFederalWithholding: USDFromCents(1000000),
				},
			},
		},
	}
	suppRes, err := CheckPaycheckPace(ctx, suppReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(supplemental 37%% tier): %v", err)
	}
	// $100k * 22% + $100k * 37% = $22,000 + $37,000 = $59,000.00.
	if suppRes.Earners[0].ProjectedSupplementalWithholding.Cents() != 5900000 {
		t.Fatalf("supplemental WH = %s, want $59,000.00", suppRes.Earners[0].ProjectedSupplementalWithholding)
	}
	// Combined gross = $950k + $20k + $200k + $50k = $1,220,000.00.
	// Prior-only pre-tax 401(k) ($12,000.00) excluded from W-2 taxable wages ($1,208,000.00)
	// but NOT from Medicare wages ($1,220,000.00).
	if suppRes.FederalTax.ProjectedGrossW2Wages.Cents() != 122000000 ||
		suppRes.FederalTax.ProjectedTaxableW2Wages.Cents() != 120800000 ||
		suppRes.FederalTax.ProjectedMedicareWages.Cents() != 122000000 {
		t.Fatalf("prior-only 401(k) wages = (gross=%s taxable=%s med=%s), want (1220000.00, 1208000.00, 1220000.00)",
			suppRes.FederalTax.ProjectedGrossW2Wages, suppRes.FederalTax.ProjectedTaxableW2Wages, suppRes.FederalTax.ProjectedMedicareWages)
	}

	// 2. Single age 65 partial OBBBA senior deduction + above-the-line deduction.
	//    W-2 gross $105,000.00 - aboveTheLine $5,000.00 = AGI $100,000.00.
	//    Single std+aged = $16,100 + $2,050 = $18,150.00.
	//    OBBBA senior = $6,000 - 6% * ($100,000 - $75,000) = $4,500.00.
	//    Total deduction = $22,650.00 -> taxable = $77,350.00.
	seniorReq := PaycheckPaceRequest{
		TaxYear:                2026,
		FilingStatus:           "single",
		AboveTheLineDeductions: USDFromCents(500000),
		Earners: []PaycheckEarnerInput{
			{
				ID:                                   "senior",
				Age:                                  65,
				RemainingPayPeriods:                  4,
				GrossPerPaycheck:                     USDFromCents(500000),
				YTDGross:                             USDFromCents(8500000),
				YTDFederalWithholding:                USDFromCents(1000000),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(50000),
			},
		},
	}
	seniorRes, err := CheckPaycheckPace(ctx, seniorReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(OBBBA partial senior): %v", err)
	}
	if seniorRes.FederalTax.ProjectedAGI.Cents() != 10000000 ||
		seniorRes.FederalTax.StandardPlusAgedDeduction.Cents() != 1815000 ||
		seniorRes.FederalTax.SeniorEnhancedDeduction.Cents() != 450000 ||
		seniorRes.FederalTax.TotalDeductionApplied.Cents() != 2265000 ||
		seniorRes.FederalTax.OrdinaryTaxableIncome.Cents() != 7735000 {
		t.Fatalf("OBBBA partial senior mismatch: %+v", seniorRes.FederalTax)
	}
}

func TestCheckPaycheckPaceZeroPeriodEstimatedPaymentWarning(t *testing.T) {
	ctx := context.Background()

	// Case E3 with zero remaining pay periods: single age 35, $56,100 gross,
	// $3,552 withheld, no prior-year target.
	// Tax = $4,552.00; 90% required annual payment = $4,096.80.
	// Extra Section 31 withholding to satisfy <$1,000 exception = $0.01,
	// but estimated payments cannot satisfy the <$1,000 withholding-only rule:
	// the annual-payment gap for an estimated payment is $4,096.80 - $3,552.00 = $544.80.
	buildZeroPeriodE3 := func(whCents, estCents int64) PaycheckPaceRequest {
		return PaycheckPaceRequest{
			TaxYear:                  2026,
			FilingStatus:             "single",
			EstimatedTaxPaymentsMade: USDFromCents(estCents),
			Earners: []PaycheckEarnerInput{
				{
					ID:                                   "primary",
					Age:                                  35,
					RemainingPayPeriods:                  0,
					GrossPerPaycheck:                     USDFromCents(0),
					YTDGross:                             USDFromCents(5610000),
					YTDFederalWithholding:                USDFromCents(whCents),
					CurrentFederalWithholdingPerPaycheck: USDFromCents(0),
				},
			},
		}
	}

	got, err := CheckPaycheckPace(ctx, buildZeroPeriodE3(355200, 0))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(zero-period E3): %v", err)
	}
	if got.FederalTax.ProjectedTotalFederalTax.Cents() != 455200 ||
		got.SafeHarbor.SafeHarborMet ||
		got.SafeHarbor.RequiredAnnualPayment.Cents() != 409680 ||
		got.SafeHarbor.SafeHarborShortfall.Cents() != 1 ||
		got.SafeHarbor.ExtraWithholdingNeededForSafeHarbor.Cents() != 1 ||
		got.SafeHarbor.ExtraWithholdingNeededForZeroBalance.Cents() != 100000 ||
		got.Earners[0].W4Step4cExtraPerPaycheckForSafeHarbor != nil ||
		got.Earners[0].W4Step4cExtraPerPaycheckForZeroBalance != nil {
		t.Fatalf("zero-period E3 mismatch: tax=%+v sh=%+v earner=%+v", got.FederalTax, got.SafeHarbor, got.Earners[0])
	}

	var warn *PaycheckWarning
	for i := range got.Warnings {
		if got.Warnings[i].Code == PaycheckWarningNoRemainingPayPeriodsWithholding {
			warn = &got.Warnings[i]
			break
		}
	}
	if warn == nil {
		t.Fatalf("zero-period E3 missing %s warning: %+v", PaycheckWarningNoRemainingPayPeriodsWithholding, got.Warnings)
	}
	if !strings.Contains(warn.Message, "$544.80") || !strings.Contains(warn.Message, "$1000.00") {
		t.Fatalf("zero-period E3 warning must quote annual-payment gap $544.80 and zero-balance $1000.00, got: %q", warn.Message)
	}
	if strings.Contains(warn.Message, "$0.01") {
		t.Fatalf("zero-period E3 warning must not recommend $0.01 withholding gap as an estimated payment, got: %q", warn.Message)
	}
	if !strings.Contains(warn.Message, "quarterly installment") {
		t.Fatalf("zero-period E3 warning must explain quarterly installment timing limitation, got: %q", warn.Message)
	}

	// Entering $0.01 as an estimated payment still fails safe harbor.
	withOneCent, err := CheckPaycheckPace(ctx, buildZeroPeriodE3(355200, 1))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(zero-period E3 + $0.01 est): %v", err)
	}
	if withOneCent.SafeHarbor.SafeHarborMet {
		t.Fatalf("entering $0.01 estimated payment must not satisfy safe harbor: %+v", withOneCent.SafeHarbor)
	}

	// Entering the quoted $544.80 annual-payment gap satisfies the 90% annual target.
	withAnnualGap, err := CheckPaycheckPace(ctx, buildZeroPeriodE3(355200, 54480))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(zero-period E3 + $544.80 est): %v", err)
	}
	if !withAnnualGap.SafeHarbor.SafeHarborMet ||
		withAnnualGap.SafeHarbor.BindingMethod != specialist.SafeHarborMethodCurrentYear90 ||
		withAnnualGap.SafeHarbor.SafeHarborShortfall.Cents() != 0 {
		t.Fatalf("entering $544.80 estimated payment must satisfy safe harbor: %+v", withAnnualGap.SafeHarbor)
	}

	// Control: zero remaining periods when safe harbor is already met ($999.99 balance due).
	alreadyMet, err := CheckPaycheckPace(ctx, buildZeroPeriodE3(355201, 0))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(zero-period E3 met): %v", err)
	}
	if !alreadyMet.SafeHarbor.SafeHarborMet {
		t.Fatalf("expected safe harbor met at $999.99 gap: %+v", alreadyMet.SafeHarbor)
	}
	var metWarn *PaycheckWarning
	for i := range alreadyMet.Warnings {
		if alreadyMet.Warnings[i].Code == PaycheckWarningNoRemainingPayPeriodsWithholding {
			metWarn = &alreadyMet.Warnings[i]
			break
		}
	}
	if metWarn == nil || !strings.Contains(metWarn.Message, "already met") || !strings.Contains(metWarn.Message, "$999.99") {
		t.Fatalf("zero-period E3 met warning mismatch: %+v", metWarn)
	}
}

func TestCheckPaycheckPacePriorEmployerHSARequiresEligibilityAndControl(t *testing.T) {
	ctx := context.Background()

	// Single age 35 earning $50,000 at each of two jobs ($100,000 combined),
	// with $1,000 of employee HSA contributions at the prior job.
	buildReq := func(hsa *PaycheckHSAInput, priorEmpHSA, priorErHSA int64) PaycheckPaceRequest {
		return PaycheckPaceRequest{
			TaxYear:      2026,
			FilingStatus: "single",
			Earners: []PaycheckEarnerInput{
				{
					ID:                                   "primary",
					Age:                                  35,
					RemainingPayPeriods:                  5,
					GrossPerPaycheck:                     USDFromCents(500000),
					YTDGross:                             USDFromCents(2500000),
					YTDFederalWithholding:                USDFromCents(300000),
					CurrentFederalWithholdingPerPaycheck: USDFromCents(60000),
					HSA:                                  hsa,
					PriorEmployer: &PaycheckPriorEmployerInput{
						YTDGross:              USDFromCents(5000000),
						YTDHSAEmployee:        USDFromCents(priorEmpHSA),
						YTDHSAEmployer:        USDFromCents(priorErHSA),
						YTDFederalWithholding: USDFromCents(600000),
					},
				},
			},
		}
	}

	// 1. Omitting HSA config while declaring prior-employer employee HSA fails closed with /earners/0/hsa.
	_, err := CheckPaycheckPace(ctx, buildReq(nil, 100000, 0))
	assertPaycheckInvalidPointer(t, err, "/earners/0/hsa")

	// 2. Omitting HSA config while declaring prior-employer employer HSA also fails closed with /earners/0/hsa.
	_, err = CheckPaycheckPace(ctx, buildReq(nil, 0, 50000))
	assertPaycheckInvalidPointer(t, err, "/earners/0/hsa")

	// 3. Direct evaluatePaycheckHSA call also rejects prior-employer HSA without earner.HSA.
	limits, err := specialist.ResolvePaycheckLimits2026()
	if err != nil {
		t.Fatalf("ResolvePaycheckLimits2026: %v", err)
	}
	_, err = evaluatePaycheckHSA(buildReq(nil, 100000, 0), limits)
	assertPaycheckInvalidPointer(t, err, "/earners/0/hsa")

	// 4. Six-month self-only eligibility control with zero current contributions:
	//    $99,000 taxable and Medicare wages, reducing ordinary tax by exactly $220.00 (22% * $1,000).
	baseline, err := CheckPaycheckPace(ctx, buildReq(nil, 0, 0))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(no-HSA baseline): %v", err)
	}
	if baseline.FederalTax.ProjectedTaxableW2Wages.Cents() != 10000000 ||
		baseline.FederalTax.ProjectedMedicareWages.Cents() != 10000000 {
		t.Fatalf("baseline wages = (taxable=%s med=%s), want (100000.00, 100000.00)",
			baseline.FederalTax.ProjectedTaxableW2Wages, baseline.FederalTax.ProjectedMedicareWages)
	}

	sixMonth, err := CheckPaycheckPace(ctx, buildReq(&PaycheckHSAInput{
		Coverage:       PaycheckHSACoverageSelfOnly,
		EligibleMonths: 6,
	}, 100000, 0))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(6-month HSA control): %v", err)
	}
	if sixMonth.FederalTax.ProjectedGrossW2Wages.Cents() != 10000000 ||
		sixMonth.FederalTax.ProjectedTaxableW2Wages.Cents() != 9900000 ||
		sixMonth.FederalTax.ProjectedMedicareWages.Cents() != 9900000 {
		t.Fatalf("6-month HSA control wages = (gross=%s taxable=%s med=%s), want (100000.00, 99000.00, 99000.00)",
			sixMonth.FederalTax.ProjectedGrossW2Wages, sixMonth.FederalTax.ProjectedTaxableW2Wages, sixMonth.FederalTax.ProjectedMedicareWages)
	}
	if sixMonth.Earners[0].HSA == nil ||
		sixMonth.Earners[0].HSA.TotalLimit.Cents() != 220000 ||
		sixMonth.Earners[0].HSA.AllowedEmployeeDeduction.Cents() != 100000 ||
		sixMonth.Earners[0].HSA.ProjectedExcessContribution.Cents() != 0 {
		t.Fatalf("6-month HSA summary mismatch: %+v", sixMonth.Earners[0].HSA)
	}
	taxDelta := baseline.FederalTax.OrdinaryIncomeTax.Cents() - sixMonth.FederalTax.OrdinaryIncomeTax.Cents()
	if taxDelta != 22000 {
		t.Fatalf("ordinary tax reduction from $1,000 prior HSA = %s, want $220.00", USDFromCents(taxDelta))
	}

	// 5. Explicit 0 eligible months prices the prior $1,000 as excess (no wage exclusion + warning).
	zeroMonth, err := CheckPaycheckPace(ctx, buildReq(&PaycheckHSAInput{
		Coverage:       PaycheckHSACoverageSelfOnly,
		EligibleMonths: 0,
	}, 100000, 0))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(0-month HSA excess): %v", err)
	}
	if zeroMonth.FederalTax.ProjectedTaxableW2Wages.Cents() != 10000000 ||
		zeroMonth.FederalTax.ProjectedMedicareWages.Cents() != 10000000 ||
		zeroMonth.Earners[0].HSA.ProjectedExcessContribution.Cents() != 100000 ||
		!hasPaycheckWarningCode(zeroMonth.Warnings, PaycheckWarningProjectedHSAExcessContribution) {
		t.Fatalf("0-month HSA excess mismatch: tax=%+v hsa=%+v warnings=%+v",
			zeroMonth.FederalTax, zeroMonth.Earners[0].HSA, zeroMonth.Warnings)
	}
}

func TestCheckPaycheckPacePriorEmployer401kExcessWithoutCurrentPlan(t *testing.T) {
	ctx := context.Background()

	// Single age 35 with $20,000 pre-tax and $5,000 Roth 401(k) at prior job ($25,000 total vs $24,500 cap).
	buildReq := func(k401 *Paycheck401kInput, priorPreTax, priorRoth int64) PaycheckPaceRequest {
		return PaycheckPaceRequest{
			TaxYear:      2026,
			FilingStatus: "single",
			Earners: []PaycheckEarnerInput{
				{
					ID:                                   "primary",
					Age:                                  35,
					RemainingPayPeriods:                  4,
					GrossPerPaycheck:                     USDFromCents(500000),
					YTDGross:                             USDFromCents(3000000),
					YTDFederalWithholding:                USDFromCents(400000),
					CurrentFederalWithholdingPerPaycheck: USDFromCents(60000),
					K401:                                 k401,
					PriorEmployer: &PaycheckPriorEmployerInput{
						YTDGross:              USDFromCents(8000000),
						YTDPreTax401k:         USDFromCents(priorPreTax),
						YTDRoth401k:           USDFromCents(priorRoth),
						YTDFederalWithholding: USDFromCents(1200000),
					},
				},
			},
		}
	}

	// Representation 1: empty current k401 struct.
	withEmptyK401, err := CheckPaycheckPace(ctx, buildReq(&Paycheck401kInput{}, 2000000, 500000))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(empty k401): %v", err)
	}
	// Representation 2: omitted current k401 (nil).
	withNilK401, err := CheckPaycheckPace(ctx, buildReq(nil, 2000000, 500000))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(nil k401): %v", err)
	}

	if !hasPaycheckWarningCode(withEmptyK401.Warnings, PaycheckWarningProjected402gExcessDeferral) {
		t.Fatalf("empty k401 missing %s warning: %+v", PaycheckWarningProjected402gExcessDeferral, withEmptyK401.Warnings)
	}
	if !hasPaycheckWarningCode(withNilK401.Warnings, PaycheckWarningProjected402gExcessDeferral) {
		t.Fatalf("nil k401 missing %s warning: %+v", PaycheckWarningProjected402gExcessDeferral, withNilK401.Warnings)
	}
	if !reflect.DeepEqual(withEmptyK401.Warnings, withNilK401.Warnings) {
		t.Fatalf("empty vs nil k401 warnings diverged:\nempty: %+v\nnil:   %+v", withEmptyK401.Warnings, withNilK401.Warnings)
	}
	if !reflect.DeepEqual(withEmptyK401.FederalTax, withNilK401.FederalTax) {
		t.Fatalf("empty vs nil k401 federalTax diverged:\nempty: %+v\nnil:   %+v", withEmptyK401.FederalTax, withNilK401.FederalTax)
	}
	if !reflect.DeepEqual(withEmptyK401.SafeHarbor, withNilK401.SafeHarbor) {
		t.Fatalf("empty vs nil k401 safeHarbor diverged:\nempty: %+v\nnil:   %+v", withEmptyK401.SafeHarbor, withNilK401.SafeHarbor)
	}
	// Combined gross = $130,000; pre-tax exclusion = $20,000 -> taxable W-2 = $110,000, Medicare = $130,000.
	if withNilK401.FederalTax.ProjectedTaxableW2Wages.Cents() != 11000000 ||
		withNilK401.FederalTax.ProjectedMedicareWages.Cents() != 13000000 {
		t.Fatalf("nil k401 wages = (taxable=%s med=%s), want (110000.00, 130000.00)",
			withNilK401.FederalTax.ProjectedTaxableW2Wages, withNilK401.FederalTax.ProjectedMedicareWages)
	}

	// Roth-only prior-employer excess ($0 pre-tax, $25,000 Roth) with nil k401 still emits warning.
	rothOnly, err := CheckPaycheckPace(ctx, buildReq(nil, 0, 2500000))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(nil k401 roth-only excess): %v", err)
	}
	if !hasPaycheckWarningCode(rothOnly.Warnings, PaycheckWarningProjected402gExcessDeferral) ||
		rothOnly.FederalTax.ProjectedTaxableW2Wages.Cents() != 13000000 {
		t.Fatalf("roth-only prior excess mismatch: taxable=%s warnings=%+v",
			rothOnly.FederalTax.ProjectedTaxableW2Wages, rothOnly.Warnings)
	}

	// Pre-tax-only prior-employer excess ($25,000 pre-tax, $0 Roth) caps wage exclusion at $24,500 and emits warning.
	preTaxOnly, err := CheckPaycheckPace(ctx, buildReq(nil, 2500000, 0))
	if err != nil {
		t.Fatalf("CheckPaycheckPace(nil k401 pre-tax-only excess): %v", err)
	}
	if !hasPaycheckWarningCode(preTaxOnly.Warnings, PaycheckWarningProjected402gExcessDeferral) ||
		preTaxOnly.FederalTax.ProjectedTaxableW2Wages.Cents() != 10550000 {
		t.Fatalf("pre-tax-only prior excess mismatch: taxable=%s warnings=%+v",
			preTaxOnly.FederalTax.ProjectedTaxableW2Wages, preTaxOnly.Warnings)
	}
}

func TestCheckPaycheckPaceNegativeAGI(t *testing.T) {
	ctx := context.Background()

	// $4,000 W-2 wages minus $5,000 above-the-line deductions -> AGI = -$1,000.00, taxable income = $0.00.
	req := PaycheckPaceRequest{
		TaxYear:                2026,
		FilingStatus:           "single",
		AboveTheLineDeductions: USDFromCents(500000),
		Earners: []PaycheckEarnerInput{
			{
				ID:                                   "primary",
				Age:                                  35,
				RemainingPayPeriods:                  0,
				GrossPerPaycheck:                     USDFromCents(0),
				YTDGross:                             USDFromCents(400000),
				YTDFederalWithholding:                USDFromCents(0),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(0),
			},
		},
	}

	got, err := CheckPaycheckPace(ctx, req)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(negative AGI): %v", err)
	}
	ft := got.FederalTax
	if ft.ProjectedAGI.Cents() != -100000 ||
		ft.OrdinaryTaxableIncome.Cents() != 0 ||
		ft.LTCGTaxableIncome.Cents() != 0 ||
		ft.OrdinaryIncomeTax.Cents() != 0 ||
		ft.LTCGTax.Cents() != 0 ||
		ft.NIITTax.Cents() != 0 ||
		ft.ProjectedTotalFederalTax.Cents() != 0 ||
		!got.SafeHarbor.SafeHarborMet {
		t.Fatalf("negative AGI mismatch: tax=%+v sh=%+v", ft, got.SafeHarbor)
	}

	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal negative AGI result: %v", err)
	}
	if !strings.Contains(string(raw), `"projectedAgi":{"currency":"USD","amount":"-1000.00"}`) {
		t.Fatalf("negative AGI JSON missing projectedAgi -1000.00: %s", string(raw))
	}

	// Negative AGI with LTCG, NII, SALT, and senior age 65 keeps tax helpers nonnegative while reporting -$500.00 AGI.
	seniorNeg := PaycheckPaceRequest{
		TaxYear:                  2026,
		FilingStatus:             "single",
		LongTermCapitalGains:     USDFromCents(50000),
		OtherNetInvestmentIncome: USDFromCents(100000),
		AboveTheLineDeductions:   USDFromCents(500000),
		StateAndLocalTaxesPaid:   USDFromCents(1000000),
		Earners: []PaycheckEarnerInput{
			{
				ID:                                   "senior",
				Age:                                  65,
				RemainingPayPeriods:                  0,
				GrossPerPaycheck:                     USDFromCents(0),
				YTDGross:                             USDFromCents(400000),
				YTDFederalWithholding:                USDFromCents(0),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(0),
			},
		},
	}
	seniorGot, err := CheckPaycheckPace(ctx, seniorNeg)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(senior negative AGI): %v", err)
	}
	if seniorGot.FederalTax.ProjectedAGI.Cents() != -50000 ||
		seniorGot.FederalTax.OrdinaryTaxableIncome.Cents() != 0 ||
		seniorGot.FederalTax.LTCGTaxableIncome.Cents() != 0 ||
		seniorGot.FederalTax.NIITTax.Cents() != 0 ||
		seniorGot.FederalTax.SeniorEnhancedDeduction.Cents() != 600000 ||
		seniorGot.FederalTax.ProjectedTotalFederalTax.Cents() != 0 {
		t.Fatalf("senior negative AGI mismatch: %+v", seniorGot.FederalTax)
	}
}
