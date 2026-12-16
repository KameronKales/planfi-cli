package specialist

import (
	"strings"
	"testing"
)

func TestPaycheckRulesCitationsAndRegistry2026(t *testing.T) {
	// Verify super_catchup_401k_60_63 cites SECURE 2.0 §109 (not §603) for both 2025 and 2026.
	for _, year := range []int{2025, 2026} {
		fig, err := TaxFigure("super_catchup_401k_60_63", year, "", nil)
		if err != nil {
			t.Fatalf("TaxFigure(super_catchup_401k_60_63, %d): %v", year, err)
		}
		if got := fig["value"]; got != 11250.0 {
			t.Fatalf("super_catchup_401k_60_63 %d value = %v, want 11250", year, got)
		}
		cite, _ := fig["citation"].(string)
		if !strings.Contains(cite, "§109") || strings.Contains(cite, "§603") {
			t.Fatalf("super_catchup_401k_60_63 %d citation = %q, want SECURE 2.0 §109 without §603", year, cite)
		}
		loc, _ := fig["sourceLocator"].(string)
		if !strings.Contains(loc, "https://") || !strings.Contains(loc, "Sec. 109") || !strings.Contains(loc, "414(v)(2)(E)") {
			t.Fatalf("super_catchup_401k_60_63 %d sourceLocator = %q, want https primary source with Sec. 109 and 414(v)(2)(E)", year, loc)
		}
	}

	// Verify all four new 2026 statutory figures and primary https citations.
	cases := []struct {
		param    string
		qual     string
		wantVal  float64
		wantCite string
	}{
		{"roth_catchup_fica_wage_threshold", "", 150000, "§603"},
		{"qualified_plan_compensation_limit", "", 360000, "§401(a)(17)"},
		{"additional_medicare_tax_rate", "", 0.9, "§3101(b)(2)"},
		{"additional_medicare_tax_threshold", "single", 200000, "§3101(b)(2)"},
		{"additional_medicare_tax_threshold", "mfj", 250000, "§3101(b)(2)"},
		{"additional_medicare_tax_threshold", "mfs", 125000, "§3101(b)(2)"},
		{"additional_medicare_tax_threshold", "hoh", 200000, "§3101(b)(2)"},
	}
	for _, tc := range cases {
		fig, err := TaxFigure(tc.param, 2026, tc.qual, nil)
		if err != nil {
			t.Fatalf("TaxFigure(%s, 2026, %q): %v", tc.param, tc.qual, err)
		}
		if got := fig["value"]; got != tc.wantVal {
			t.Fatalf("%s/%s value = %v, want %v", tc.param, tc.qual, got, tc.wantVal)
		}
		cite, _ := fig["citation"].(string)
		if !strings.Contains(cite, tc.wantCite) {
			t.Fatalf("%s/%s citation = %q, want substring %q", tc.param, tc.qual, cite, tc.wantCite)
		}
		loc, _ := fig["sourceLocator"].(string)
		if !strings.Contains(loc, "https://") {
			t.Fatalf("%s/%s sourceLocator = %q, want https:// URL", tc.param, tc.qual, loc)
		}
	}
}

func TestPaycheckRulesResolveLimits2026(t *testing.T) {
	got, err := ResolvePaycheckLimits2026()
	if err != nil {
		t.Fatalf("ResolvePaycheckLimits2026(): %v", err)
	}
	want := PaycheckLimits2026{
		RulesVersion:                                        "2026.7",
		TaxYear:                                             2026,
		ElectiveDeferral401kCents:                           2450000,
		Catchup401k50PlusCents:                              800000,
		SuperCatchup401k60To63Cents:                         1125000,
		RothCatchupFICAWageThresholdCents:                   15000000,
		QualifiedPlanCompensationLimitCents:                 36000000,
		DefinedContributionAnnualAdditionsCents:             7200000,
		HSASelfOnlyLimitCents:                               440000,
		HSAFamilyLimitCents:                                 875000,
		HSACatchup55PlusCents:                               100000,
		AdditionalMedicareTaxRateBps:                        90,
		AdditionalMedicareThresholdSingleCents:              20000000,
		AdditionalMedicareThresholdMFJCents:                 25000000,
		AdditionalMedicareThresholdMFSCents:                 12500000,
		AdditionalMedicareThresholdHOHCents:                 20000000,
		EmployerAdditionalMedicareWithholdingThresholdCents: 20000000,
	}
	if got != want {
		t.Fatalf("ResolvePaycheckLimits2026() = %+v, want %+v", got, want)
	}

	statusThresholds := map[string]int64{
		"single":            20000000,
		"married_joint":     25000000,
		"married_separate":  12500000,
		"head_of_household": 20000000,
	}
	for status, wantThreshold := range statusThresholds {
		th, err := got.AdditionalMedicareThresholdForStatusCents(status)
		if err != nil || th != wantThreshold {
			t.Fatalf("AdditionalMedicareThresholdForStatusCents(%q) = (%d, %v), want (%d, nil)", status, th, err, wantThreshold)
		}
	}
	if _, err := got.AdditionalMedicareThresholdForStatusCents("invalid"); err == nil {
		t.Fatal("AdditionalMedicareThresholdForStatusCents(invalid): expected error, got nil")
	}
}

func TestPaycheckRulesAdditionalMedicareTaxAndWithholding(t *testing.T) {
	liabilityCases := []struct {
		name   string
		wages  int64
		status string
		want   int64
	}{
		// Case B: MFJ $351,750.56 -> excess $101,750.56 * 0.9% = $915.75504 -> $915.76.
		{"case_b_mfj_non_round", 35175056, "married_joint", 91576},
		// Case D: Single $260,000.00 -> excess $60,000.00 * 0.9% = $540.00.
		{"case_d_single_job_change", 26000000, "single", 54000},
		// Case F: MFJ $240,000.00 <= $250,000.00 -> $0.00 liability.
		{"case_f_mfj_below_threshold", 24000000, "married_joint", 0},
		// Exact threshold boundaries.
		{"single_exact_threshold", 20000000, "single", 0},
		{"mfj_exact_threshold", 25000000, "married_joint", 0},
		{"mfs_exact_threshold", 12500000, "married_separate", 0},
		{"hoh_exact_threshold", 20000000, "head_of_household", 0},
		// MFS & HoH above threshold.
		{"mfs_above_threshold", 15000000, "married_separate", 22500},
		{"hoh_above_threshold", 25000000, "head_of_household", 45000},
		// Half-away-from-zero cent rounding boundary: 55c * 90 / 10000 = 0.495c -> 0c; 56c * 90 / 10000 = 0.504c -> 1c.
		{"half_up_below_half_cent", 20000055, "single", 0},
		{"half_up_above_half_cent", 20000056, "single", 1},
		{"zero_wages", 0, "single", 0},
	}
	for _, tc := range liabilityCases {
		got, err := AdditionalMedicareTaxCents(tc.wages, tc.status)
		if err != nil {
			t.Fatalf("%s: AdditionalMedicareTaxCents(%d, %q) err = %v", tc.name, tc.wages, tc.status, err)
		}
		if got != tc.want {
			t.Fatalf("%s: AdditionalMedicareTaxCents(%d, %q) = %d, want %d", tc.name, tc.wages, tc.status, got, tc.want)
		}
	}

	if _, err := AdditionalMedicareTaxCents(-1, "single"); err == nil {
		t.Fatal("AdditionalMedicareTaxCents(-1, single): expected error")
	}
	if _, err := AdditionalMedicareTaxCents(30000000, "bogus"); err == nil {
		t.Fatal("AdditionalMedicareTaxCents(30000000, bogus): expected error")
	}

	withholdingCases := []struct {
		name  string
		wages int64
		want  int64
	}{
		// Case B: each earner under $200k -> $0.00 employer withholding.
		{"case_b_spouse_a", 17562556, 0},
		{"case_b_spouse_b", 17612500, 0},
		// Case D: prior and current employers each under $200k -> $0.00.
		{"case_d_prior_employer", 11000000, 0},
		{"case_d_current_employer", 15000000, 0},
		// Case F: single-earner MFJ $240,000.00 -> employer withholds 0.9% * $40k = $360.00 (refundable credit).
		{"case_f_single_earner_mfj_credit", 24000000, 36000},
		{"exact_200k", 20000000, 0},
		{"half_up_56c_over_200k", 20000056, 1},
	}
	for _, tc := range withholdingCases {
		got, err := EmployerAdditionalMedicareWithholdingCents(tc.wages)
		if err != nil {
			t.Fatalf("%s: EmployerAdditionalMedicareWithholdingCents(%d) err = %v", tc.name, tc.wages, err)
		}
		if got != tc.want {
			t.Fatalf("%s: EmployerAdditionalMedicareWithholdingCents(%d) = %d, want %d", tc.name, tc.wages, got, tc.want)
		}
	}
	if _, err := EmployerAdditionalMedicareWithholdingCents(-1); err == nil {
		t.Fatal("EmployerAdditionalMedicareWithholdingCents(-1): expected error")
	}
}

func TestPaycheckRulesEvaluateSafeHarborCents(t *testing.T) {
	t.Run("CaseE1_MFS_PriorAGI_75000_01_110Pct", func(t *testing.T) {
		got, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "married_separate",
			ProjectedTotalFederalTaxCents:  1317000, // $13,170.00
			ProjectedTotalWithholdingCents: 1120000, // $11,200.00
			PriorYearReturnFiled:           true,
			PriorYearTotalTaxCents:         1100000, // $11,000.00
			PriorYearAGICents:              7500001, // $75,000.01 (> $75,000.00 -> 110%)
		})
		if err != nil {
			t.Fatalf("EvaluateSafeHarborCents(E1): %v", err)
		}
		want := SafeHarborResultCents{
			SafeHarborMet:                       false,
			BindingMethod:                       SafeHarborMethodCurrentYear90,
			CurrentYear90TargetCents:            1185300, // $11,853.00
			HasPriorYearTarget:                  true,
			PriorYearTargetCents:                1210000, // $12,100.00 (110%)
			PriorYearHighIncomeThresholdCents:   7500000, // $75,000.00
			PriorYearPctBps:                     11000,
			RequiredAnnualPaymentCents:          1185300,
			TaxMinusWithholdingCents:            197000, // $1,970.00
			SafeHarborShortfallCents:            65300,  // $653.00
			SafeHarborSurplusCents:              0,
			ExtraWithholdingForSafeHarborCents:  65300,
			ExtraWithholdingForZeroBalanceCents: 197000,
		}
		if got != want {
			t.Fatalf("Case E1 got %+v, want %+v", got, want)
		}
	})

	t.Run("CaseE2_MFS_PriorAGI_75000_00_100Pct", func(t *testing.T) {
		got, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "married_separate",
			ProjectedTotalFederalTaxCents:  1317000, // $13,170.00
			ProjectedTotalWithholdingCents: 1120000, // $11,200.00
			PriorYearReturnFiled:           true,
			PriorYearTotalTaxCents:         1100000, // $11,000.00
			PriorYearAGICents:              7500000, // $75,000.00 (<= $75,000.00 -> 100%)
		})
		if err != nil {
			t.Fatalf("EvaluateSafeHarborCents(E2): %v", err)
		}
		want := SafeHarborResultCents{
			SafeHarborMet:                       true,
			BindingMethod:                       SafeHarborMethodPriorYear100,
			CurrentYear90TargetCents:            1185300, // $11,853.00
			HasPriorYearTarget:                  true,
			PriorYearTargetCents:                1100000, // $11,000.00 (100%)
			PriorYearHighIncomeThresholdCents:   7500000, // $75,000.00
			PriorYearPctBps:                     10000,
			RequiredAnnualPaymentCents:          1100000,
			TaxMinusWithholdingCents:            197000, // $1,970.00
			SafeHarborShortfallCents:            0,
			SafeHarborSurplusCents:              20000, // $200.00
			ExtraWithholdingForSafeHarborCents:  0,
			ExtraWithholdingForZeroBalanceCents: 197000,
		}
		if got != want {
			t.Fatalf("Case E2 got %+v, want %+v", got, want)
		}
	})

	t.Run("CaseE3_Below1000_999_99_Met_Vs_1000_00_Shortfall_0_01", func(t *testing.T) {
		// $999.99 Section 31 gap -> safe harbor met even though WH ($3,552.01) < 90% ($4,096.80).
		met, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "single",
			ProjectedTotalFederalTaxCents:  455200, // $4,552.00
			ProjectedTotalWithholdingCents: 355201, // $3,552.01 -> gap $999.99
		})
		if err != nil {
			t.Fatalf("EvaluateSafeHarborCents(E3 met): %v", err)
		}
		wantMet := SafeHarborResultCents{
			SafeHarborMet:                       true,
			BindingMethod:                       SafeHarborMethodBelow1000,
			CurrentYear90TargetCents:            409680,
			RequiredAnnualPaymentCents:          409680,
			TaxMinusWithholdingCents:            99999,
			SafeHarborShortfallCents:            0,
			SafeHarborSurplusCents:              0,
			ExtraWithholdingForSafeHarborCents:  0,
			ExtraWithholdingForZeroBalanceCents: 99999,
		}
		if met != wantMet {
			t.Fatalf("Case E3 ($999.99) got %+v, want %+v", met, wantMet)
		}

		// $1,000.00 Section 31 gap -> safe harbor NOT met; min extra withholding is $0.01 (vs $544.80 to 90%).
		unmet, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "single",
			ProjectedTotalFederalTaxCents:  455200, // $4,552.00
			ProjectedTotalWithholdingCents: 355200, // $3,552.00 -> gap $1,000.00
		})
		if err != nil {
			t.Fatalf("EvaluateSafeHarborCents(E3 unmet): %v", err)
		}
		wantUnmet := SafeHarborResultCents{
			SafeHarborMet:                       false,
			BindingMethod:                       SafeHarborMethodBelow1000,
			CurrentYear90TargetCents:            409680,
			RequiredAnnualPaymentCents:          409680,
			TaxMinusWithholdingCents:            100000,
			SafeHarborShortfallCents:            1, // $0.01
			SafeHarborSurplusCents:              0,
			ExtraWithholdingForSafeHarborCents:  1, // $0.01
			ExtraWithholdingForZeroBalanceCents: 100000,
		}
		if unmet != wantUnmet {
			t.Fatalf("Case E3 ($1,000.00) got %+v, want %+v", unmet, wantUnmet)
		}
	})

	t.Run("Section31WithholdingOnlyRuleExcludesEstimatedPayments", func(t *testing.T) {
		// Tax $4,552.00, Section 31 WH $3,500.00, quarterly estimated payment $500.00.
		// Total payments = $4,000.00 (< 90% $4,096.80), so requiredAnnualPayment is NOT met.
		// Tax - Section 31 WH = $1,052.00 (>= $1,000.00), so IRC §6654(e)(1) is NOT met
		// even though Tax - (WH + Est) = $552.00 < $1,000.00!
		// Extra Section 31 WH needed: min(gapToRequired=$96.80, gapToBelow1000=$52.01) = $52.01.
		got, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "single",
			ProjectedTotalFederalTaxCents:  455200,
			ProjectedTotalWithholdingCents: 350000,
			EstimatedTaxPaymentsMadeCents:  50000,
		})
		if err != nil {
			t.Fatalf("EvaluateSafeHarborCents(Sec31): %v", err)
		}
		if got.SafeHarborMet || got.BindingMethod != SafeHarborMethodBelow1000 || got.SafeHarborShortfallCents != 5201 || got.TaxMinusWithholdingCents != 105200 || got.ExtraWithholdingForZeroBalanceCents != 55200 {
			t.Fatalf("Section 31 exclusion got %+v", got)
		}

		// When estimated payments push totalPayments >= 90% ($4,096.80), requiredAnnualPayment IS met.
		metViaEst, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "single",
			ProjectedTotalFederalTaxCents:  455200,
			ProjectedTotalWithholdingCents: 350000,
			EstimatedTaxPaymentsMadeCents:  60000,
		})
		if err != nil {
			t.Fatalf("EvaluateSafeHarborCents(Sec31 metViaEst): %v", err)
		}
		if !metViaEst.SafeHarborMet || metViaEst.BindingMethod != SafeHarborMethodCurrentYear90 || metViaEst.SafeHarborSurplusCents != 320 || metViaEst.ExtraWithholdingForZeroBalanceCents != 45200 {
			t.Fatalf("estimated payments meeting 90%% got %+v", metViaEst)
		}
	})

	t.Run("Cases_A_B_D_F_And_Prior110Binding", func(t *testing.T) {
		// Case A: Single tax $12,620.00, WH $10,000.00, prior $11,500.00 @ AGI $110k -> current_year_90 shortfall $1,358.00.
		caseA, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "single",
			ProjectedTotalFederalTaxCents:  1262000,
			ProjectedTotalWithholdingCents: 1000000,
			PriorYearReturnFiled:           true,
			PriorYearTotalTaxCents:         1150000,
			PriorYearAGICents:              11000000,
		})
		if err != nil || caseA.SafeHarborMet || caseA.BindingMethod != SafeHarborMethodCurrentYear90 || caseA.SafeHarborShortfallCents != 135800 || caseA.ExtraWithholdingForZeroBalanceCents != 262000 {
			t.Fatalf("Case A got (%+v, %v)", caseA, err)
		}

		// Case B: MFJ tax $62,803.89, WH $55,200.00, prior $58,000.00 @ AGI $320k -> 90% $56,523.50, shortfall $1,323.50.
		caseB, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "married_joint",
			ProjectedTotalFederalTaxCents:  6280389,
			ProjectedTotalWithholdingCents: 5520000,
			PriorYearReturnFiled:           true,
			PriorYearTotalTaxCents:         5800000,
			PriorYearAGICents:              32000000,
		})
		if err != nil || caseB.SafeHarborMet || caseB.CurrentYear90TargetCents != 5652350 || caseB.PriorYearTargetCents != 6380000 || caseB.PriorYearPctBps != 11000 || caseB.PriorYearHighIncomeThresholdCents != 15000000 || caseB.SafeHarborShortfallCents != 132350 || caseB.ExtraWithholdingForZeroBalanceCents != 760389 {
			t.Fatalf("Case B got (%+v, %v)", caseB, err)
		}

		// Case D: Single tax $47,204.00, WH $42,600.00 -> met via current_year_90 ($42,483.60), surplus $116.40.
		caseD, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "single",
			ProjectedTotalFederalTaxCents:  4720400,
			ProjectedTotalWithholdingCents: 4260000,
		})
		if err != nil || !caseD.SafeHarborMet || caseD.BindingMethod != SafeHarborMethodCurrentYear90 || caseD.SafeHarborSurplusCents != 11640 || caseD.ExtraWithholdingForZeroBalanceCents != 460400 {
			t.Fatalf("Case D got (%+v, %v)", caseD, err)
		}

		// Case F: MFJ tax $44,196.00, WH $38,360.00 -> 90% $39,776.40, shortfall $1,416.40.
		caseF, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "married_joint",
			ProjectedTotalFederalTaxCents:  4419600,
			ProjectedTotalWithholdingCents: 3836000,
		})
		if err != nil || caseF.SafeHarborMet || caseF.CurrentYear90TargetCents != 3977640 || caseF.SafeHarborShortfallCents != 141640 || caseF.ExtraWithholdingForZeroBalanceCents != 583600 {
			t.Fatalf("Case F got (%+v, %v)", caseF, err)
		}

		// HoH $150,000.01 -> prior_year_110 binding when 110% prior ($33,000) < 90% current ($45,000).
		prior110, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "head_of_household",
			ProjectedTotalFederalTaxCents:  5000000,
			ProjectedTotalWithholdingCents: 3200000,
			PriorYearReturnFiled:           true,
			PriorYearTotalTaxCents:         3000000,
			PriorYearAGICents:              15000001,
		})
		if err != nil || prior110.SafeHarborMet || prior110.BindingMethod != SafeHarborMethodPriorYear110 || prior110.PriorYearTargetCents != 3300000 || prior110.SafeHarborShortfallCents != 100000 {
			t.Fatalf("prior_year_110 binding got (%+v, %v)", prior110, err)
		}

		// Prior year $0 tax return filed -> required annual payment is $0.00, safe harbor met.
		zeroPrior, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "single",
			ProjectedTotalFederalTaxCents:  1000000,
			ProjectedTotalWithholdingCents: 0,
			PriorYearReturnFiled:           true,
			PriorYearTotalTaxCents:         0,
			PriorYearAGICents:              2000000,
		})
		if err != nil || !zeroPrior.SafeHarborMet || zeroPrior.BindingMethod != SafeHarborMethodPriorYear100 || zeroPrior.RequiredAnnualPaymentCents != 0 || zeroPrior.ExtraWithholdingForZeroBalanceCents != 1000000 {
			t.Fatalf("zero prior tax got (%+v, %v)", zeroPrior, err)
		}

		// Both below $1,000 and >= 90% met: selects method with larger cushion.
		bothLowTax, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "single",
			ProjectedTotalFederalTaxCents:  500000, // 90% = $4,500.00
			ProjectedTotalWithholdingCents: 480000, // requiredSurplus $300.00 vs below1000Surplus $799.99
		})
		if err != nil || !bothLowTax.SafeHarborMet || bothLowTax.BindingMethod != SafeHarborMethodBelow1000 || bothLowTax.SafeHarborSurplusCents != 79999 {
			t.Fatalf("both met (low tax) got (%+v, %v)", bothLowTax, err)
		}
		bothHighTax, err := EvaluateSafeHarborCents(SafeHarborInputCents{
			FilingStatus:                   "single",
			ProjectedTotalFederalTaxCents:  2000000, // 90% = $18,000.00
			ProjectedTotalWithholdingCents: 1950000, // requiredSurplus $1,500.00 vs below1000Surplus $499.99
		})
		if err != nil || !bothHighTax.SafeHarborMet || bothHighTax.BindingMethod != SafeHarborMethodCurrentYear90 || bothHighTax.SafeHarborSurplusCents != 150000 {
			t.Fatalf("both met (high tax) got (%+v, %v)", bothHighTax, err)
		}
	})

	t.Run("ValidationErrors", func(t *testing.T) {
		invalid := []SafeHarborInputCents{
			{FilingStatus: "bad"},
			{FilingStatus: "single", ProjectedTotalFederalTaxCents: -1},
			{FilingStatus: "single", ProjectedTotalWithholdingCents: -1},
			{FilingStatus: "single", EstimatedTaxPaymentsMadeCents: -1},
			{FilingStatus: "single", PriorYearReturnFiled: true, PriorYearTotalTaxCents: -1},
			{FilingStatus: "single", PriorYearReturnFiled: true, PriorYearAGICents: -1},
		}
		for i, in := range invalid {
			if _, err := EvaluateSafeHarborCents(in); err == nil {
				t.Fatalf("invalid case %d (%+v): expected error, got nil", i, in)
			}
		}
	})
}
