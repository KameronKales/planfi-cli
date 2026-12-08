package planning

import (
	"context"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/specialist"
)

func TestCompareRetirementStrategyRothLadderWealth(t *testing.T) {
	ctx := context.Background()

	// AC3 / PRD Case 3: 20-year MFJ (2026-2045), both born 1961-01-15 (age 65..84, RMD age 75 in 2036),
	// inflation 250 bps, return 600 bps, taxable $300k ($210k basis), pretax $600k + $600k, roth $100k,
	// spending $80k, SS $60k starting 2031 (age 70), priorMagi $100k in 2024-2025,
	// terminalTaxRates {pretaxRateBps: 2200, taxableGainRateBps: 0}.
	req := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(20),
		InflationBps:      rsIntPtr(250),
		IRMAAIndexing:     specialist.IRMAAIndexingProjected,
		PriorMAGI: []RetirementStrategyPriorMAGI{
			{IncomeYear: 2024, MAGI: USDFromCents(10000000)},
			{IncomeYear: 2025, MAGI: USDFromCents(10000000)},
		},
		TerminalTaxRates: &RetirementStrategyTerminalRates{
			PretaxRateBps:      2200,
			TaxableGainRateBps: 0,
		},
		Household: &RetirementStrategyHousehold{
			FilingStatus:       "married_joint",
			TaxpayerBirthDates: []string{"1961-01-15", "1961-01-15"},
			BaseAnnualSpending: USDFromCents(8000000),
			Taxable:            rsUSDPtr(30000000),
			TaxableBasis:       rsUSDPtr(21000000),
			TaxableReturnBps:   600,
			PretaxAccounts: []RetirementStrategyPretaxAccount{
				{ID: "spouse_a_ira", BirthYear: 1961, PriorDecemberBalance: USDFromCents(60000000), AnnualReturnBps: 600},
				{ID: "spouse_b_ira", BirthYear: 1961, PriorDecemberBalance: USDFromCents(60000000), AnnualReturnBps: 600},
			},
			Roth:          rsUSDPtr(10000000),
			RothReturnBps: 600,
			SocialSecurity: []RetirementStrategySocialSecurity{
				{ID: "household_ss", AnnualBenefit: rsUSDPtr(6000000), StartYear: rsIntPtr(2031), StartMonth: rsIntPtr(1)},
			},
			Medicare: &RetirementStrategyMedicareConfig{
				Enrollees: []RetirementStrategyMedicareEnrollee{
					{PersonID: "spouse_a", StartYear: 2026},
					{PersonID: "spouse_b", StartYear: 2026},
				},
			},
		},
		Strategies: []RetirementStrategyConfig{
			{
				ID:              "baseline",
				Name:            "Taxable-first (no conversions)",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
			},
			{
				ID:              "roth_22_irmaa_safe",
				Name:            "Taxable-first + 22% Roth ladder (IRMAA Tier 1 cap)",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
				RothConversion: &RetirementStrategyRothConfig{
					TargetBracketRateBps: rsIntPtr(2200),
					AvoidIRMAATier:       1,
					ConversionTaxSource:  RetirementConversionTaxOutside,
				},
			},
			{
				ID:              "roth_24_unguarded",
				Name:            "Taxable-first + 24% Roth ladder (unguarded)",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
				RothConversion: &RetirementStrategyRothConfig{
					TargetBracketRateBps: rsIntPtr(2400),
					ConversionTaxSource:  RetirementConversionTaxOutside,
				},
			},
		},
	}

	res, err := CompareRetirementStrategy(ctx, req)
	if err != nil {
		t.Fatalf("Case 3 CompareRetirementStrategy error: %v", err)
	}
	if res.Status != "complete" {
		t.Fatalf("Case 3 status = %q, want complete (issues: %+v)", res.Status, res.Issues)
	}
	if len(res.Strategies) != 3 {
		t.Fatalf("Case 3 strategies count = %d, want 3", len(res.Strategies))
	}

	// Strategy 0: baseline
	base := res.Strategies[0]
	if base.Summary.EndingAfterTaxWealth.Cents() != 263448697 {
		t.Errorf("baseline endingAfterTaxWealth = %s, want 2634486.97", base.Summary.EndingAfterTaxWealth)
	}
	if base.Summary.TotalFederalIncomeTax.Cents() != 14242400 {
		t.Errorf("baseline totalFederalIncomeTax = %s, want 142424.00", base.Summary.TotalFederalIncomeTax)
	}
	if base.Summary.TotalIRMAASurcharge.Cents() != 0 || base.Summary.IRMAACliffYears != 0 {
		t.Errorf("baseline IRMAA = %s (%d cliff years), want 0.00 (0)", base.Summary.TotalIRMAASurcharge, base.Summary.IRMAACliffYears)
	}
	if base.Summary.TotalRMD.Cents() != 96860802 {
		t.Errorf("baseline totalRmd = %s, want 968608.02", base.Summary.TotalRMD)
	}
	if base.Summary.EndingPretax.Cents() != 201917164 {
		t.Errorf("baseline endingPretax = %s, want 2019171.64", base.Summary.EndingPretax)
	}
	if base.Summary.EndingRoth.Cents() != 32071354 {
		t.Errorf("baseline endingRoth = %s, want 320713.54", base.Summary.EndingRoth)
	}
	if base.Summary.EndingGrossWealth.Cents() != 307870473 {
		t.Errorf("baseline endingGrossWealth = %s, want 3078704.73", base.Summary.EndingGrossWealth)
	}
	if base.Years[0].TaxRuleBasis.IRMAA != specialist.IRMAABasisCMS2026 ||
		base.Years[1].TaxRuleBasis.IRMAA != specialist.IRMAABasisCMS2027 ||
		base.Years[2].TaxRuleBasis.IRMAA != specialist.IRMAABasisProjectedIndexed {
		t.Errorf("baseline IRMAA basis tags = [%q, %q, %q], want [CMS_2026, CMS_2027, projected_indexed]",
			base.Years[0].TaxRuleBasis.IRMAA, base.Years[1].TaxRuleBasis.IRMAA, base.Years[2].TaxRuleBasis.IRMAA)
	}

	// Strategy 1: roth_22_irmaa_safe
	safe := res.Strategies[1]
	if safe.Summary.EndingAfterTaxWealth.Cents() != 278395176 {
		t.Errorf("roth_22_irmaa_safe endingAfterTaxWealth = %s, want 2783951.76", safe.Summary.EndingAfterTaxWealth)
	}
	if safe.DeltaVsBaseline.EndingAfterTaxWealth.Cents() != 14946479 {
		t.Errorf("roth_22_irmaa_safe deltaVsBaseline.endingAfterTaxWealth = %s, want 149464.79", safe.DeltaVsBaseline.EndingAfterTaxWealth)
	}
	if safe.Summary.TotalRothConversions.Cents() != 78676409 {
		t.Errorf("roth_22_irmaa_safe totalRothConversions = %s, want 786764.09", safe.Summary.TotalRothConversions)
	}
	if safe.Summary.TotalFederalIncomeTax.Cents() != 16028675 {
		t.Errorf("roth_22_irmaa_safe totalFederalIncomeTax = %s, want 160286.75", safe.Summary.TotalFederalIncomeTax)
	}
	if safe.Summary.TotalIRMAASurcharge.Cents() != 0 || safe.Summary.IRMAACliffYears != 0 {
		t.Errorf("roth_22_irmaa_safe IRMAA = %s (%d cliff years), want 0.00 (0)", safe.Summary.TotalIRMAASurcharge, safe.Summary.IRMAACliffYears)
	}
	if safe.Summary.TotalRMD.Cents() != 36374647 {
		t.Errorf("roth_22_irmaa_safe totalRmd = %s, want 363746.47", safe.Summary.TotalRMD)
	}
	if safe.Summary.EndingPretax.Cents() != 62655896 {
		t.Errorf("roth_22_irmaa_safe endingPretax = %s, want 626558.96", safe.Summary.EndingPretax)
	}
	if safe.Summary.EndingRoth.Cents() != 229523577 {
		t.Errorf("roth_22_irmaa_safe endingRoth = %s, want 2295235.77", safe.Summary.EndingRoth)
	}
	if safe.Summary.EndingGrossWealth.Cents() != 292179473 {
		t.Errorf("roth_22_irmaa_safe endingGrossWealth = %s, want 2921794.73", safe.Summary.EndingGrossWealth)
	}

	// Strategy 2: roth_24_unguarded
	ung := res.Strategies[2]
	if ung.Summary.EndingAfterTaxWealth.Cents() != 269227311 {
		t.Errorf("roth_24_unguarded endingAfterTaxWealth = %s, want 2692273.11", ung.Summary.EndingAfterTaxWealth)
	}
	if ung.Summary.TotalFederalIncomeTax.Cents() != 17420417 {
		t.Errorf("roth_24_unguarded totalFederalIncomeTax = %s, want 174204.17", ung.Summary.TotalFederalIncomeTax)
	}
	if ung.Summary.TotalIRMAASurcharge.Cents() != 1978392 {
		t.Errorf("roth_24_unguarded totalIrmaaSurcharge = %s, want 19783.92", ung.Summary.TotalIRMAASurcharge)
	}
	if ung.Summary.IRMAACliffYears != 2 {
		t.Errorf("roth_24_unguarded irmaaCliffYears = %d, want 2", ung.Summary.IRMAACliffYears)
	}
	if ung.Summary.EndingAfterTaxWealth.Cents()-safe.Summary.EndingAfterTaxWealth.Cents() != -9167865 {
		t.Errorf("roth_24_unguarded vs roth_22_irmaa_safe = %s, want -91678.65",
			USDFromCents(ung.Summary.EndingAfterTaxWealth.Cents()-safe.Summary.EndingAfterTaxWealth.Cents()))
	}

	// Additional Roth ladder cap-reason & withhold coverage (single, age 65 in 2026, 0% return/inflation).
	// Standard + aged + OBBBA senior deduction = $16,100 + $2,050 + $6,000 = $24,150.
	// 10% bracket top = $12,400 -> max conversion filling 10% bracket with $0 other income = $36,550, tax = $1,240.00.
	reqCaps := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(2),
		InflationBps:      rsIntPtr(0),
		Household: &RetirementStrategyHousehold{
			FilingStatus:       "single",
			TaxpayerBirthDates: []string{"1961-01-15"},
			BaseAnnualSpending: USDFromCents(0),
			Cash:               rsUSDPtr(50000), // $500 cash -> limits outside affordability
			PretaxAccounts: []RetirementStrategyPretaxAccount{
				{ID: "ira", BirthYear: 1961, PriorDecemberBalance: USDFromCents(5000000)},
			},
			Roth: rsUSDPtr(0),
		},
		Strategies: []RetirementStrategyConfig{
			{
				ID:              "annual_cap",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
				RothConversion: &RetirementStrategyRothConfig{
					StartYear:            rsIntPtr(2026),
					EndYear:              rsIntPtr(2026),
					TargetBracketRateBps: rsIntPtr(1000),
					MaxAnnualConversion:  rsUSDPtr(2500000), // $25k < $36.55k -> tax = $85.00 <= $500 cash
					ConversionTaxSource:  RetirementConversionTaxOutside,
				},
			},
			{
				ID:              "affordability_cap",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
				RothConversion: &RetirementStrategyRothConfig{
					TargetBracketRateBps: rsIntPtr(1000), // needs $1,240 tax, only $500 cash -> caps at $29,150 ($500 tax)
					ConversionTaxSource:  RetirementConversionTaxOutside,
				},
			},
			{
				ID:              "withhold_bracket",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
				RothConversion: &RetirementStrategyRothConfig{
					TargetBracketRateBps: rsIntPtr(1000), // gross $36,550, tax $1,240 withheld -> netToRoth $35,310; year 2 exhausts $13,450
					ConversionTaxSource:  RetirementConversionTaxWithhold,
				},
			},
		},
	}
	resCaps, err := CompareRetirementStrategy(ctx, reqCaps)
	if err != nil {
		t.Fatalf("cap reasons test error: %v", err)
	}
	if resCaps.Status != "complete" {
		t.Fatalf("cap reasons status = %q (issues: %+v)", resCaps.Status, resCaps.Issues)
	}

	// annual_cap: 2026 converts $25,000 (tax $85), capReason=annual_cap; 2027 outside window -> 0, none.
	acY0 := resCaps.Strategies[0].Years[0]
	acY1 := resCaps.Strategies[0].Years[1]
	if acY0.RothConversion.Cents() != 2500000 || acY0.RothConversionCapReason != RetirementRothCapAnnualCap {
		t.Errorf("annual_cap 2026 conv=%s reason=%q, want 25000.00 / annual_cap", acY0.RothConversion, acY0.RothConversionCapReason)
	}
	if acY1.RothConversion.Cents() != 0 || acY1.RothConversionCapReason != RetirementRothCapNone {
		t.Errorf("annual_cap 2027 conv=%s reason=%q, want 0.00 / none", acY1.RothConversion, acY1.RothConversionCapReason)
	}

	// affordability_cap: $500 cash funds 10% tax on up to $5,000.04 taxable income
	// ($5,000.04 * 10% = $500.004 rounds half-up to $500.00; $5,000.05 rounds to $500.01)
	// -> exact cent-maximum gross conversion = $24,150.00 + $5,000.04 = $29,150.04.
	afY0 := resCaps.Strategies[1].Years[0]
	if afY0.RothConversion.Cents() != 2915004 || afY0.RothConversionCapReason != RetirementRothCapAffordability {
		t.Errorf("affordability_cap 2026 conv=%s reason=%q, want 29150.04 / affordability", afY0.RothConversion, afY0.RothConversionCapReason)
	}
	if afY0.CashWithdrawal.Cents() != 50000 || afY0.EndingCash.Cents() != 0 || afY0.EndingRoth.Cents() != 2915004 {
		t.Errorf("affordability_cap cash/roth = cashDraw:%s endCash:%s endRoth:%s, want 500.00/0.00/29150.04",
			afY0.CashWithdrawal, afY0.EndingCash, afY0.EndingRoth)
	}

	// withhold_bracket: 2026 gross $36,550, tax $1,240 withheld -> endingRoth $35,310, endingCash $500 unchanged, cap=bracket.
	// 2027 remaining pretax = $13,450 (< $24,150 ded -> $0 tax) -> converts all $13,450, cap=pretax_exhausted.
	whY0 := resCaps.Strategies[2].Years[0]
	whY1 := resCaps.Strategies[2].Years[1]
	if whY0.RothConversion.Cents() != 3655000 || whY0.RothConversionCapReason != RetirementRothCapBracket {
		t.Errorf("withhold 2026 conv=%s reason=%q, want 36550.00 / bracket", whY0.RothConversion, whY0.RothConversionCapReason)
	}
	if whY0.FederalTotalTax.Cents() != 124000 || whY0.EndingRoth.Cents() != 3531000 || whY0.EndingCash.Cents() != 50000 {
		t.Errorf("withhold 2026 tax=%s endRoth=%s endCash=%s, want 1240.00/35310.00/500.00",
			whY0.FederalTotalTax, whY0.EndingRoth, whY0.EndingCash)
	}
	if whY1.RothConversion.Cents() != 1345000 || whY1.RothConversionCapReason != RetirementRothCapPretaxExhausted {
		t.Errorf("withhold 2027 conv=%s reason=%q, want 13450.00 / pretax_exhausted", whY1.RothConversion, whY1.RothConversionCapReason)
	}
	if whY1.EndingPretax.Cents() != 0 || whY1.EndingRoth.Cents() != 4876000 {
		t.Errorf("withhold 2027 endPretax=%s endRoth=%s, want 0.00/48760.00", whY1.EndingPretax, whY1.EndingRoth)
	}
}

func TestCompareRetirementStrategyIRMAACliff(t *testing.T) {
	ctx := context.Background()

	// AC4 / PRD Case 4 (frozen_2027): 2026-2028, Single, born 1961-05-01,
	// irmaaIndexing: frozen_2027, priorMagi = $80k in 2024-2025,
	// otherOrdinary = $80,000.00, cash = $50,000.00, pretax = $200,000.00.
	buildCase4 := func(indexing string, inflBps int, strategies []RetirementStrategyConfig) RetirementStrategyRequest {
		return RetirementStrategyRequest{
			FirstCalendarYear: rsIntPtr(2026),
			Years:             rsIntPtr(3),
			InflationBps:      rsIntPtr(inflBps),
			IRMAAIndexing:     indexing,
			PriorMAGI: []RetirementStrategyPriorMAGI{
				{IncomeYear: 2024, MAGI: USDFromCents(8000000)},
				{IncomeYear: 2025, MAGI: USDFromCents(8000000)},
			},
			Household: &RetirementStrategyHousehold{
				FilingStatus:        "single",
				TaxpayerBirthDates:  []string{"1961-05-01"},
				BaseAnnualSpending:  USDFromCents(0),
				OtherOrdinaryIncome: rsUSDPtr(8000000),
				Cash:                rsUSDPtr(5000000),
				PretaxAccounts: []RetirementStrategyPretaxAccount{
					{ID: "ira", BirthYear: 1961, PriorDecemberBalance: USDFromCents(20000000)},
				},
				Medicare: &RetirementStrategyMedicareConfig{
					Enrollees: []RetirementStrategyMedicareEnrollee{
						{PersonID: "self", StartYear: 2026},
					},
				},
			},
			Strategies: strategies,
		}
	}

	reqFrozen := buildCase4(specialist.IRMAAIndexingFrozen, 0, []RetirementStrategyConfig{
		{
			ID:              "irmaa_guarded",
			Name:            "IRMAA Tier 1 guarded",
			WithdrawalOrder: RetirementWithdrawalTaxableFirst,
			RothConversion: &RetirementStrategyRothConfig{
				StartYear:            rsIntPtr(2026),
				EndYear:              rsIntPtr(2026),
				TargetBracketRateBps: rsIntPtr(2400),
				AvoidIRMAATier:       1,
				ConversionTaxSource:  RetirementConversionTaxOutside,
			},
		},
		{
			ID:              "over_by_one_cent",
			Name:            "Uncapped $32,000.01 conversion ($112,000.01 MAGI)",
			WithdrawalOrder: RetirementWithdrawalTaxableFirst,
			RothConversion: &RetirementStrategyRothConfig{
				StartYear:           rsIntPtr(2026),
				EndYear:             rsIntPtr(2026),
				MaxAnnualConversion: rsUSDPtr(3200001),
				ConversionTaxSource: RetirementConversionTaxOutside,
			},
		},
	})

	resFrozen, err := CompareRetirementStrategy(ctx, reqFrozen)
	if err != nil {
		t.Fatalf("Case 4 frozen_2027 error: %v", err)
	}
	if resFrozen.Status != "complete" {
		t.Fatalf("Case 4 frozen_2027 status = %q (issues: %+v)", resFrozen.Status, resFrozen.Issues)
	}

	// Guarded: 2026 conversion = $32,000.00, MAGI = $112,000.00, capReason = irmaa, 2028 IRMAA = $0.00 (tier 0).
	g2026 := resFrozen.Strategies[0].Years[0]
	g2028 := resFrozen.Strategies[0].Years[2]
	if g2026.RothConversion.Cents() != 3200000 {
		t.Errorf("Case 4 guarded 2026 rothConversion = %s, want 32000.00", g2026.RothConversion)
	}
	if g2026.MAGI.Cents() != 11200000 {
		t.Errorf("Case 4 guarded 2026 magi = %s, want 112000.00", g2026.MAGI)
	}
	if g2026.RothConversionCapReason != RetirementRothCapIRMAA {
		t.Errorf("Case 4 guarded 2026 capReason = %q, want irmaa", g2026.RothConversionCapReason)
	}
	if g2028.IRMAALookbackYear != 2026 || g2028.IRMAALookbackMAGI == nil || g2028.IRMAALookbackMAGI.Cents() != 11200000 {
		t.Errorf("Case 4 guarded 2028 lookback = year:%d magi:%v, want 2026/112000.00", g2028.IRMAALookbackYear, g2028.IRMAALookbackMAGI)
	}
	if g2028.IRMAATier != 0 || g2028.IRMAASurcharge.Cents() != 0 || g2028.TaxRuleBasis.IRMAA != specialist.IRMAABasisFrozenCMS2027 {
		t.Errorf("Case 4 guarded 2028 IRMAA = tier:%d surcharge:%s basis:%q, want 0/0.00/frozen_CMS_2027",
			g2028.IRMAATier, g2028.IRMAASurcharge, g2028.TaxRuleBasis.IRMAA)
	}
	if resFrozen.Strategies[0].Summary.IRMAACliffYears != 0 {
		t.Errorf("Case 4 guarded irmaaCliffYears = %d, want 0", resFrozen.Strategies[0].Summary.IRMAACliffYears)
	}

	// Over by $0.01: 2026 MAGI = $112,000.01 -> 2028 Tier 1 surcharge = $1,189.20 ($83.70 + $15.40 = $99.10/mo * 12).
	u2026 := resFrozen.Strategies[1].Years[0]
	u2028 := resFrozen.Strategies[1].Years[2]
	if u2026.MAGI.Cents() != 11200001 {
		t.Errorf("Case 4 unguarded 2026 magi = %s, want 112000.01", u2026.MAGI)
	}
	if u2028.IRMAALookbackYear != 2026 || u2028.IRMAALookbackMAGI == nil || u2028.IRMAALookbackMAGI.Cents() != 11200001 {
		t.Errorf("Case 4 unguarded 2028 lookback = year:%d magi:%v, want 2026/112000.01", u2028.IRMAALookbackYear, u2028.IRMAALookbackMAGI)
	}
	if u2028.IRMAATier != 1 || u2028.IRMAASurcharge.Cents() != 118920 || u2028.TaxRuleBasis.IRMAA != specialist.IRMAABasisFrozenCMS2027 {
		t.Errorf("Case 4 unguarded 2028 IRMAA = tier:%d surcharge:%s basis:%q, want 1/1189.20/frozen_CMS_2027",
			u2028.IRMAATier, u2028.IRMAASurcharge, u2028.TaxRuleBasis.IRMAA)
	}
	if resFrozen.Strategies[1].Summary.TotalIRMAASurcharge.Cents() != 118920 || resFrozen.Strategies[1].Summary.IRMAACliffYears != 1 {
		t.Errorf("Case 4 unguarded summary IRMAA = %s (%d cliff years), want 1189.20 (1)",
			resFrozen.Strategies[1].Summary.TotalIRMAASurcharge, resFrozen.Strategies[1].Summary.IRMAACliffYears)
	}
	if resFrozen.Strategies[1].DeltaVsBaseline.IRMAASurcharge.Cents() != 118920 {
		t.Errorf("Case 4 unguarded delta IRMAA = %s, want 1189.20", resFrozen.Strategies[1].DeltaVsBaseline.IRMAASurcharge)
	}

	// AC4 (projected_indexed at 300 bps): 2028 safe ceiling indexes from $112,000.00 to $115,360.00
	// -> 2026 conversion caps at $35,360.00 (MAGI = $115,360.00, 2028 Tier 0, $0.00 surcharge).
	// $0.01 over ($35,360.01 -> MAGI $115,360.01) triggers 2028 Tier 1 projected_indexed surcharge.
	reqProj := buildCase4(specialist.IRMAAIndexingProjected, 300, []RetirementStrategyConfig{
		{
			ID:              "projected_guarded",
			WithdrawalOrder: RetirementWithdrawalTaxableFirst,
			RothConversion: &RetirementStrategyRothConfig{
				StartYear:            rsIntPtr(2026),
				EndYear:              rsIntPtr(2026),
				TargetBracketRateBps: rsIntPtr(2400),
				AvoidIRMAATier:       1,
				ConversionTaxSource:  RetirementConversionTaxOutside,
			},
		},
		{
			ID:              "projected_over_cent",
			WithdrawalOrder: RetirementWithdrawalTaxableFirst,
			RothConversion: &RetirementStrategyRothConfig{
				StartYear:           rsIntPtr(2026),
				EndYear:             rsIntPtr(2026),
				MaxAnnualConversion: rsUSDPtr(3536001),
				ConversionTaxSource: RetirementConversionTaxOutside,
			},
		},
	})
	resProj, err := CompareRetirementStrategy(ctx, reqProj)
	if err != nil {
		t.Fatalf("Case 4 projected_indexed error: %v", err)
	}
	if resProj.Status != "complete" {
		t.Fatalf("Case 4 projected_indexed status = %q (issues: %+v)", resProj.Status, resProj.Issues)
	}
	pg2026 := resProj.Strategies[0].Years[0]
	pg2028 := resProj.Strategies[0].Years[2]
	if pg2026.RothConversion.Cents() != 3536000 || pg2026.MAGI.Cents() != 11536000 || pg2026.RothConversionCapReason != RetirementRothCapIRMAA {
		t.Errorf("Case 4 projected guarded 2026 conv=%s magi=%s reason=%q, want 35360.00/115360.00/irmaa",
			pg2026.RothConversion, pg2026.MAGI, pg2026.RothConversionCapReason)
	}
	if pg2028.IRMAATier != 0 || pg2028.IRMAASurcharge.Cents() != 0 || pg2028.TaxRuleBasis.IRMAA != specialist.IRMAABasisProjectedIndexed {
		t.Errorf("Case 4 projected guarded 2028 IRMAA = tier:%d surcharge:%s basis:%q, want 0/0.00/projected_indexed",
			pg2028.IRMAATier, pg2028.IRMAASurcharge, pg2028.TaxRuleBasis.IRMAA)
	}
	pu2028 := resProj.Strategies[1].Years[2]
	wantProjSurcharge, err := specialist.MedicareIRMAACents(2028, "single", 11536001, 1, 300, 300, specialist.IRMAAIndexingProjected)
	if err != nil {
		t.Fatalf("expected projected IRMAA lookup error: %v", err)
	}
	if pu2028.IRMAATier != 1 || pu2028.IRMAASurcharge.Cents() != wantProjSurcharge.AnnualSurchargeCents {
		t.Errorf("Case 4 projected over-by-cent 2028 IRMAA = tier:%d surcharge:%s, want 1/%s",
			pu2028.IRMAATier, pu2028.IRMAASurcharge, USDFromCents(wantProjSurcharge.AnnualSurchargeCents))
	}

	// Age-63 lookback check: enrollee starts Medicare in 2028 (not 2026/2027), so priorMagi is not required,
	// yet 2026 conversion with avoidIrmaaTier=1 STILL enforces the 2028 safe ceiling ($112,000.00 frozen_2027).
	reqAge63 := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(3),
		InflationBps:      rsIntPtr(0),
		IRMAAIndexing:     specialist.IRMAAIndexingFrozen,
		Household: &RetirementStrategyHousehold{
			FilingStatus:        "single",
			TaxpayerBirthDates:  []string{"1963-05-01"},
			BaseAnnualSpending:  USDFromCents(0),
			OtherOrdinaryIncome: rsUSDPtr(8000000),
			Cash:                rsUSDPtr(5000000),
			PretaxAccounts: []RetirementStrategyPretaxAccount{
				{ID: "ira", BirthYear: 1963, PriorDecemberBalance: USDFromCents(20000000)},
			},
			Medicare: &RetirementStrategyMedicareConfig{
				Enrollees: []RetirementStrategyMedicareEnrollee{
					{PersonID: "self", StartYear: 2028},
				},
			},
		},
		Strategies: []RetirementStrategyConfig{
			{
				ID:              "age63_guarded",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
				RothConversion: &RetirementStrategyRothConfig{
					StartYear:            rsIntPtr(2026),
					EndYear:              rsIntPtr(2026),
					TargetBracketRateBps: rsIntPtr(2400),
					AvoidIRMAATier:       1,
					ConversionTaxSource:  RetirementConversionTaxOutside,
				},
			},
		},
	}
	resAge63, err := CompareRetirementStrategy(ctx, reqAge63)
	if err != nil {
		t.Fatalf("age-63 IRMAA lookback error: %v", err)
	}
	if resAge63.Status != "complete" {
		t.Fatalf("age-63 status = %q (issues: %+v)", resAge63.Status, resAge63.Issues)
	}
	a63Y0 := resAge63.Strategies[0].Years[0]
	a63Y2 := resAge63.Strategies[0].Years[2]
	if a63Y0.TaxRuleBasis.IRMAA != specialist.IRMAABasisNotApplicable || a63Y0.IRMAALookbackYear != 0 {
		t.Errorf("age-63 2026 IRMAA should be not_applicable, got basis=%q lookback=%d", a63Y0.TaxRuleBasis.IRMAA, a63Y0.IRMAALookbackYear)
	}
	if a63Y0.RothConversion.Cents() != 3200000 || a63Y0.RothConversionCapReason != RetirementRothCapIRMAA {
		t.Errorf("age-63 2026 conv=%s reason=%q, want 32000.00/irmaa", a63Y0.RothConversion, a63Y0.RothConversionCapReason)
	}
	if a63Y2.IRMAATier != 0 || a63Y2.IRMAASurcharge.Cents() != 0 || a63Y2.IRMAALookbackYear != 2026 {
		t.Errorf("age-63 2028 IRMAA = tier:%d surcharge:%s lookback:%d, want 0/0.00/2026",
			a63Y2.IRMAATier, a63Y2.IRMAASurcharge, a63Y2.IRMAALookbackYear)
	}
}

func TestCompareRetirementStrategyACACliff(t *testing.T) {
	ctx := context.Background()

	// AC5 / PRD Case 5 (Roth guardrail): 2026, Single, born 1966-04-01 (age 60),
	// state CA, householdSize 1 -> FPL = $15,650, 400% FPL = $62,600.00,
	// annualBenchmarkPremium = $9,600.00, annualEnrollmentPremium = $9,600.00.
	// otherOrdinary = $40,000.00, cash = $50,000.00, pretax = $100,000.00.
	// Guarded: caps 2026 conversion at $22,600.00 -> MAGI = $62,600.00, capReason = "aca",
	//   acaCredit = $3,365.04, acaNetPremium = $6,234.96, acaCliffCrossed = false.
	// Unguarded ($22,600.01 conversion): MAGI = $62,600.01 -> acaCredit = $0.00,
	//   acaNetPremium = $9,600.00, acaCliffCrossed = true (+$3,365.04 cliff).
	reqCliff := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(1),
		InflationBps:      rsIntPtr(0),
		Household: &RetirementStrategyHousehold{
			FilingStatus:        "single",
			TaxpayerBirthDates:  []string{"1966-04-01"},
			BaseAnnualSpending:  USDFromCents(0),
			OtherOrdinaryIncome: rsUSDPtr(4000000),
			Cash:                rsUSDPtr(5000000),
			PretaxAccounts: []RetirementStrategyPretaxAccount{
				{ID: "ira", BirthYear: 1966, PriorDecemberBalance: USDFromCents(10000000)},
			},
			ACA: &RetirementStrategyACAConfig{
				StartYear:               2026,
				EndYear:                 2026,
				State:                   "CA",
				HouseholdSize:           1,
				AnnualBenchmarkPremium:  USDFromCents(960000),
				AnnualEnrollmentPremium: USDFromCents(960000),
			},
		},
		Strategies: []RetirementStrategyConfig{
			{
				ID:              "aca_guarded",
				Name:            "ACA 400% FPL guarded",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
				RothConversion: &RetirementStrategyRothConfig{
					TargetBracketRateBps: rsIntPtr(2200),
					AvoidACACliff:        true,
					ConversionTaxSource:  RetirementConversionTaxOutside,
				},
			},
			{
				ID:              "aca_over_by_cent",
				Name:            "Cross 400% FPL by $0.01",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
				RothConversion: &RetirementStrategyRothConfig{
					MaxAnnualConversion: rsUSDPtr(2260001),
					ConversionTaxSource: RetirementConversionTaxOutside,
				},
			},
		},
	}

	resCliff, err := CompareRetirementStrategy(ctx, reqCliff)
	if err != nil {
		t.Fatalf("Case 5 ACA guardrail error: %v", err)
	}
	if resCliff.Status != "complete" {
		t.Fatalf("Case 5 ACA guardrail status = %q (issues: %+v)", resCliff.Status, resCliff.Issues)
	}

	g0 := resCliff.Strategies[0].Years[0]
	if g0.RothConversion.Cents() != 2260000 || g0.MAGI.Cents() != 6260000 {
		t.Errorf("Case 5 guarded conv=%s magi=%s, want 22600.00/62600.00", g0.RothConversion, g0.MAGI)
	}
	if g0.RothConversionCapReason != RetirementRothCapACA {
		t.Errorf("Case 5 guarded capReason = %q, want aca", g0.RothConversionCapReason)
	}
	if g0.ACAGrossPremium.Cents() != 960000 || g0.ACACredit.Cents() != 336504 || g0.ACANetPremium.Cents() != 623496 {
		t.Errorf("Case 5 guarded ACA = gross:%s credit:%s net:%s, want 9600.00/3365.04/6234.96",
			g0.ACAGrossPremium, g0.ACACredit, g0.ACANetPremium)
	}
	if g0.ACACliffCrossed || g0.TaxRuleBasis.ACA != specialist.TaxRuleBasisStatutory {
		t.Errorf("Case 5 guarded cliff=%v basis=%q, want false/statutory", g0.ACACliffCrossed, g0.TaxRuleBasis.ACA)
	}
	if resCliff.Strategies[0].Summary.ACACliffYears != 0 || resCliff.Strategies[0].Summary.TotalACANetPremium.Cents() != 623496 {
		t.Errorf("Case 5 guarded summary ACA = net:%s cliffs:%d, want 6234.96/0",
			resCliff.Strategies[0].Summary.TotalACANetPremium, resCliff.Strategies[0].Summary.ACACliffYears)
	}

	u0 := resCliff.Strategies[1].Years[0]
	if u0.MAGI.Cents() != 6260001 {
		t.Errorf("Case 5 unguarded magi = %s, want 62600.01", u0.MAGI)
	}
	if u0.ACAGrossPremium.Cents() != 960000 || u0.ACACredit.Cents() != 0 || u0.ACANetPremium.Cents() != 960000 || !u0.ACACliffCrossed {
		t.Errorf("Case 5 unguarded ACA = gross:%s credit:%s net:%s cliff:%v, want 9600.00/0.00/9600.00/true",
			u0.ACAGrossPremium, u0.ACACredit, u0.ACANetPremium, u0.ACACliffCrossed)
	}
	if resCliff.Strategies[1].Summary.ACACliffYears != 1 || resCliff.Strategies[1].DeltaVsBaseline.ACANetPremium.Cents() != 336504 {
		t.Errorf("Case 5 unguarded summary cliffs=%d deltaACANet=%s, want 1/3365.04",
			resCliff.Strategies[1].Summary.ACACliffYears, resCliff.Strategies[1].DeltaVsBaseline.ACANetPremium)
	}

	// AC5 Two-Interval Spending Solver Boundary Test:
	// Single, age 60 (born 1966-04-01), no other income, pretax = $200,000.00 (100% MAGI per dollar drawn).
	// At W = $62,600.00 (exact 400% FPL):
	//   deduction = $16,100.00 -> ordTaxable = $46,500.00
	//   fedTax = 10%*$12,400 ($1,240.00) + 12%*($46,500-$12,400 = $34,100 -> $4,092.00) = $5,332.00
	//   acaNet = $6,234.96 (credit = $3,365.04)
	//   max subsidized netProceeds = $62,600.00 - $5,332.00 - $6,234.96 = $51,033.04!
	//
	// Case A: spendingTarget = $51,033.04 (exact maximum feasible in Interval A [0, $62,600.00]).
	//   Naive single-interval binary search would see a non-monotonic dip at W=$62,600.01 (netProceeds drops
	//   to $47,668.01!) and could fail or jump to W ≈ $66,400+. Two-interval solver MUST find exact W=$62,600.00
	//   with acaCliffCrossed=false!
	//
	// Case B: spendingTarget = $51,033.05 ($0.01 above max subsidized netProceeds).
	//   Interval A is infeasible; Interval B [62600.01, 200000.00] MUST find exact cent-minimal unsubsidized W
	//   crossing the cliff (acaCredit=$0.00, acaNet=$9,600.00, acaCliffCrossed=true) covering the $3,365.04 cliff
	//   plus incremental federal tax!
	//   Let's derive exact W for $51,033.05 unsubsidized:
	//   Need W - fedTax(W) - $9,600.00 >= $51,033.05 -> W - fedTax(W) >= $60,633.05.
	//   At W in 22% bracket (top of 12% is $50,400 taxable -> $66,500 gross; tax at $66,500 = $1,240 + 12%*$38,000 = $5,800;
	//   $66,500 - $5,800 = $60,700.00 >= $60,633.05 -> so W is still in 12% bracket!).
	//   In 12% bracket: W - ($1,240 + 0.12*(W - $16,100 - $12,400)) = 0.88*W + $2,180.00 = $60,633.05
	//   => 0.88*W = $58,453.05 => W = $58,453.05 / 0.88 = $66,423.92045... -> $66,423.93 (check: $66,423.92 -> tax $5,790.87 -> net $60,633.05!
	//   Wait: at W = $66,423.92, ordTaxable = $50,323.92, tax = $1,240 + 0.12*$37,923.92 = $1,240 + $4,550.8704 = $5,790.87 -> net = $66,423.92 - $5,790.87 - $9,600.00 = $51,033.05 exact!).
	buildSpendingBoundary := func(spendingCents int64) RetirementStrategyRequest {
		return RetirementStrategyRequest{
			FirstCalendarYear: rsIntPtr(2026),
			Years:             rsIntPtr(1),
			InflationBps:      rsIntPtr(0),
			Household: &RetirementStrategyHousehold{
				FilingStatus:       "single",
				TaxpayerBirthDates: []string{"1966-04-01"},
				BaseAnnualSpending: USDFromCents(spendingCents),
				PretaxAccounts: []RetirementStrategyPretaxAccount{
					{ID: "ira", BirthYear: 1966, PriorDecemberBalance: USDFromCents(20000000)},
				},
				ACA: &RetirementStrategyACAConfig{
					StartYear:               2026,
					EndYear:                 2026,
					State:                   "CA",
					HouseholdSize:           1,
					AnnualBenchmarkPremium:  USDFromCents(960000),
					AnnualEnrollmentPremium: USDFromCents(960000),
				},
			},
			Strategies: []RetirementStrategyConfig{
				{ID: "pretax_only", WithdrawalOrder: RetirementWithdrawalPretaxFirst},
			},
		}
	}

	resSub, err := CompareRetirementStrategy(ctx, buildSpendingBoundary(5103304))
	if err != nil {
		t.Fatalf("ACA spending boundary (subsidized) error: %v", err)
	}
	subY := resSub.Strategies[0].Years[0]
	if subY.PretaxVoluntaryWithdrawal.Cents() != 6260000 || subY.MAGI.Cents() != 6260000 {
		t.Errorf("subsidized boundary draw=%s magi=%s, want 62600.00/62600.00", subY.PretaxVoluntaryWithdrawal, subY.MAGI)
	}
	if subY.FederalTotalTax.Cents() != 533200 || subY.ACACredit.Cents() != 336504 || subY.ACANetPremium.Cents() != 623496 || subY.ACACliffCrossed {
		t.Errorf("subsidized boundary tax=%s credit=%s net=%s cliff=%v, want 5332.00/3365.04/6234.96/false",
			subY.FederalTotalTax, subY.ACACredit, subY.ACANetPremium, subY.ACACliffCrossed)
	}
	if subY.SpendingFunded.Cents() != 5103304 || subY.SpendingShortfall.Cents() != 0 {
		t.Errorf("subsidized boundary funded=%s shortfall=%s, want 51033.04/0.00", subY.SpendingFunded, subY.SpendingShortfall)
	}

	resUnsub, err := CompareRetirementStrategy(ctx, buildSpendingBoundary(5103305))
	if err != nil {
		t.Fatalf("ACA spending boundary (unsubsidized) error: %v", err)
	}
	unsubY := resUnsub.Strategies[0].Years[0]
	if unsubY.PretaxVoluntaryWithdrawal.Cents() != 6642392 {
		t.Errorf("unsubsidized boundary draw=%s, want 66423.92", unsubY.PretaxVoluntaryWithdrawal)
	}
	if unsubY.FederalTotalTax.Cents() != 579087 || unsubY.ACACredit.Cents() != 0 || unsubY.ACANetPremium.Cents() != 960000 || !unsubY.ACACliffCrossed {
		t.Errorf("unsubsidized boundary tax=%s credit=%s net=%s cliff=%v, want 5790.87/0.00/9600.00/true",
			unsubY.FederalTotalTax, unsubY.ACACredit, unsubY.ACANetPremium, unsubY.ACACliffCrossed)
	}
	if unsubY.SpendingFunded.Cents() != 5103305 || unsubY.SpendingShortfall.Cents() != 0 {
		t.Errorf("unsubsidized boundary funded=%s shortfall=%s, want 51033.05/0.00", unsubY.SpendingFunded, unsubY.SpendingShortfall)
	}

	// Verify multi-year ACA FPL & premium indexing (2026 statutory -> 2027 projected_indexed -> 2028 not_applicable).
	reqMultiACA := RetirementStrategyRequest{
		FirstCalendarYear:      rsIntPtr(2026),
		Years:                  rsIntPtr(3),
		InflationBps:           rsIntPtr(300),
		HealthcareInflationBps: rsIntPtr(500),
		Household: &RetirementStrategyHousehold{
			FilingStatus:        "single",
			TaxpayerBirthDates:  []string{"1966-04-01"},
			BaseAnnualSpending:  USDFromCents(0),
			OtherOrdinaryIncome: rsUSDPtr(4000000),
			Cash:                rsUSDPtr(5000000),
			PretaxAccounts: []RetirementStrategyPretaxAccount{
				{ID: "ira", BirthYear: 1966, PriorDecemberBalance: USDFromCents(10000000)},
			},
			ACA: &RetirementStrategyACAConfig{
				StartYear:               2026,
				EndYear:                 2027,
				State:                   "CA",
				HouseholdSize:           1,
				AnnualBenchmarkPremium:  USDFromCents(960000),
				AnnualEnrollmentPremium: USDFromCents(960000),
			},
		},
		Strategies: []RetirementStrategyConfig{
			{
				ID:              "multi_aca_guarded",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
				RothConversion: &RetirementStrategyRothConfig{
					TargetBracketRateBps: rsIntPtr(2200),
					AvoidACACliff:        true,
					ConversionTaxSource:  RetirementConversionTaxOutside,
				},
			},
		},
	}
	resMulti, err := CompareRetirementStrategy(ctx, reqMultiACA)
	if err != nil {
		t.Fatalf("multi-year ACA error: %v", err)
	}
	m0 := resMulti.Strategies[0].Years[0]
	m1 := resMulti.Strategies[0].Years[1]
	m2 := resMulti.Strategies[0].Years[2]
	if m0.TaxRuleBasis.ACA != specialist.TaxRuleBasisStatutory || m1.TaxRuleBasis.ACA != specialist.TaxRuleBasisProjectedIndexed || m2.TaxRuleBasis.ACA != specialist.TaxRuleBasisNotApplicable {
		t.Errorf("multi-year ACA basis tags = [%q, %q, %q], want [statutory, projected_indexed, not_applicable]",
			m0.TaxRuleBasis.ACA, m1.TaxRuleBasis.ACA, m2.TaxRuleBasis.ACA)
	}
	// 2027 gross premium scales $9,600 by 5% healthcareInflationBps -> $10,080.00.
	// 2027 FPL scales $15,650 by 3% inflationBps -> $16,120 -> 400% FPL = $64,480.00.
	if m1.ACAGrossPremium.Cents() != 1008000 || m1.MAGI.Cents() != 6448000 || m1.ACACliffCrossed {
		t.Errorf("2027 indexed ACA gross=%s magi=%s cliff=%v, want 10080.00/64480.00/false",
			m1.ACAGrossPremium, m1.MAGI, m1.ACACliffCrossed)
	}
	if m2.ACAGrossPremium.Cents() != 0 || m2.ACANetPremium.Cents() != 0 || m2.ACACliffCrossed {
		t.Errorf("2028 post-ACA gross=%s net=%s cliff=%v, want 0/0/false", m2.ACAGrossPremium, m2.ACANetPremium, m2.ACACliffCrossed)
	}

	// Verify taxable-funded Roth conversion with unrealized gains accurately accounts for induced LTCG
	// in MAGI so avoidAcaCliff caps total MAGI <= $62,600.00 (capReason = "aca", not "affordability").
	reqTaxableACA := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(1),
		InflationBps:      rsIntPtr(0),
		Household: &RetirementStrategyHousehold{
			FilingStatus:        "single",
			TaxpayerBirthDates:  []string{"1966-04-01"},
			BaseAnnualSpending:  USDFromCents(4000000),
			OtherOrdinaryIncome: rsUSDPtr(4000000),
			Taxable:             rsUSDPtr(5000000),
			TaxableBasis:        rsUSDPtr(2500000), // 50% unrealized gain
			PretaxAccounts: []RetirementStrategyPretaxAccount{
				{ID: "ira", BirthYear: 1966, PriorDecemberBalance: USDFromCents(10000000)},
			},
			ACA: &RetirementStrategyACAConfig{
				StartYear:               2026,
				EndYear:                 2026,
				State:                   "CA",
				HouseholdSize:           1,
				AnnualBenchmarkPremium:  USDFromCents(960000),
				AnnualEnrollmentPremium: USDFromCents(960000),
			},
		},
		Strategies: []RetirementStrategyConfig{
			{
				ID:              "taxable_funded_aca_guarded",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
				RothConversion: &RetirementStrategyRothConfig{
					TargetBracketRateBps: rsIntPtr(2200),
					AvoidACACliff:        true,
					ConversionTaxSource:  RetirementConversionTaxOutside,
				},
			},
		},
	}
	resTaxACA, err := CompareRetirementStrategy(ctx, reqTaxableACA)
	if err != nil {
		t.Fatalf("taxable-funded ACA guardrail error: %v", err)
	}
	taY := resTaxACA.Strategies[0].Years[0]
	if taY.MAGI.Cents() > 6260000 || taY.ACACliffCrossed {
		t.Errorf("taxable-funded ACA guardrail crossed 400%% FPL: magi=%s cliff=%v", taY.MAGI, taY.ACACliffCrossed)
	}
	if taY.RothConversion.Cents() <= 0 || taY.RothConversionCapReason != RetirementRothCapACA {
		t.Errorf("taxable-funded ACA guardrail conv=%s reason=%q, want >0 / aca", taY.RothConversion, taY.RothConversionCapReason)
	}
	if taY.RealizedLTCG.Cents() <= 0 {
		t.Errorf("taxable-funded ACA guardrail expected positive realizedLtcg from conversion tax liquidation, got %s", taY.RealizedLTCG)
	}
}
