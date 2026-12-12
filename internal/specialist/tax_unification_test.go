package specialist

import (
	"math"
	"testing"
)

// TestCrossDomainTaxInvariantsSpecialist proves cent-exact parity across
// internal/specialist's canonical TaxRulesYear engine, RothConversionEvaluator,
// householdIRAs annualOrdinaryTaxModel, FederalRetirementTaxRules, and
// FederalOrdinaryTax2026Cents for Case Groups A-F (parent #637 / #643), plus
// negative-input and int64 overflow-safety invariants.
func TestCrossDomainTaxInvariantsSpecialist(t *testing.T) {
	t.Run("CaseGroupA_OrdinaryStackedLTCGAndNIIT", func(t *testing.T) {
		const (
			ordTaxable = int64(15000003) // $150,000.03
			ltcg       = int64(20000005) // $200,000.05
			magi       = int64(40000008) // $400,000.08
			nii        = int64(20000005) // $200,000.05
		)
		cases := []struct {
			status       string
			wantOrdinary int64
			wantLTCG     int64
			wantNIIT     int64
			wantCombined int64
		}{
			{"single", 2859801, 3000001, 760000, 6619802},
			{"married_joint", 2242401, 3000001, 570000, 5812402},
			{"married_separate", 2859801, 3215751, 760000, 6835552},
			{"head_of_household", 2678701, 3000001, 760000, 6438702},
		}

		for _, tc := range cases {
			rules, err := ResolveTaxRulesYear(2026, tc.status, 0)
			if err != nil {
				t.Fatalf("ResolveTaxRulesYear(2026, %s): %v", tc.status, err)
			}

			// 1. Canonical TaxRulesYear.
			gotOrd, err := rules.OrdinaryTaxCents(ordTaxable)
			if err != nil || gotOrd != tc.wantOrdinary {
				t.Fatalf("TaxRulesYear %s ordinary = (%d, %v), want %d", tc.status, gotOrd, err, tc.wantOrdinary)
			}
			gotIncOrd, err := rules.OrdinaryTaxIncrementalCents(0, ordTaxable)
			if err != nil || gotIncOrd != tc.wantOrdinary {
				t.Fatalf("TaxRulesYear %s incremental ordinary = (%d, %v), want %d", tc.status, gotIncOrd, err, tc.wantOrdinary)
			}
			gotLTCG, err := rules.LTCGTaxCents(ordTaxable, ltcg)
			if err != nil || gotLTCG != tc.wantLTCG {
				t.Fatalf("TaxRulesYear %s LTCG = (%d, %v), want %d", tc.status, gotLTCG, err, tc.wantLTCG)
			}
			gotNIIT, err := rules.NIITTaxCents(magi, nii)
			if err != nil || gotNIIT != tc.wantNIIT {
				t.Fatalf("TaxRulesYear %s NIIT = (%d, %v), want %d", tc.status, gotNIIT, err, tc.wantNIIT)
			}
			if gotOrd+gotLTCG+gotNIIT != tc.wantCombined {
				t.Fatalf("TaxRulesYear %s combined = %d, want %d", tc.status, gotOrd+gotLTCG+gotNIIT, tc.wantCombined)
			}

			// 2. annualOrdinaryTaxModel & RothConversionEvaluator parity across all four statuses.
			stdDollars := float64(rules.StandardDeductionCents) / 100
			evalFromZero := runRothCaptureWithTaxContext(t, tc.status, stdDollars, 500000.0, true, ltcg, true, nii)
			pOrd := evalFromZero.Probe(ordTaxable)
			if got := dollarsToCents(pOrd.ConversionTax); got != tc.wantOrdinary {
				t.Fatalf("RothConversionEvaluator %s ordinary = %d, want %d", tc.status, got, tc.wantOrdinary)
			}
			if got := pOrd.PreferentialTaxCents; got != tc.wantLTCG {
				t.Fatalf("RothConversionEvaluator %s stacked LTCG = %d, want %d", tc.status, got, tc.wantLTCG)
			}
			if got := dollarsToCents(evalFromZero.capture.taxModel.federalTax(float64(ordTaxable) / 100)); got != tc.wantOrdinary {
				t.Fatalf("annualOrdinaryTaxModel %s ordinary = %d, want %d", tc.status, got, tc.wantOrdinary)
			}
			// Exact MAGI=$400,000.08 ($200,000.03 ordinary + $200,000.05 LTCG) matches Case Group A NIIT.
			evalMAGI := runRothCaptureWithTaxContext(t, tc.status, 200000.03, 500000.0, true, ltcg, true, nii)
			pMagi := evalMAGI.Probe(0)
			if pMagi.NIITMAGICents != magi || pMagi.NIITTaxCents != tc.wantNIIT {
				t.Fatalf("RothConversionEvaluator %s NIIT = (magi=%d, niit=%d), want (%d, %d)", tc.status, pMagi.NIITMAGICents, pMagi.NIITTaxCents, magi, tc.wantNIIT)
			}

			// 3. FederalRetirementTaxRules & FederalOrdinaryTax2026Cents parity on single & married_joint.
			if tc.status == "single" || tc.status == "married_joint" {
				retRules, err := ResolveFederalRetirementTaxRules(2026, tc.status, 0)
				if err != nil {
					t.Fatalf("ResolveFederalRetirementTaxRules(2026, %s): %v", tc.status, err)
				}
				if retOrd, err := retRules.OrdinaryTaxCents(ordTaxable); err != nil || retOrd != tc.wantOrdinary {
					t.Fatalf("FederalRetirementTaxRules %s ordinary = (%d, %v), want %d", tc.status, retOrd, err, tc.wantOrdinary)
				}
				if retLTCG, err := retRules.LTCGTaxCents(ordTaxable, ltcg); err != nil || retLTCG != tc.wantLTCG {
					t.Fatalf("FederalRetirementTaxRules %s LTCG = (%d, %v), want %d", tc.status, retLTCG, err, tc.wantLTCG)
				}
				grossCents := ordTaxable + rules.StandardDeductionCents
				if hcOrd, err := FederalOrdinaryTax2026Cents(grossCents, tc.status); err != nil || hcOrd != tc.wantOrdinary {
					t.Fatalf("FederalOrdinaryTax2026Cents(%d, %s) = (%d, %v), want %d", grossCents, tc.status, hcOrd, err, tc.wantOrdinary)
				}
			}
		}
	})

	t.Run("CaseGroupB_MFS35To37Divergence", func(t *testing.T) {
		const ordTaxable = int64(40000003) // $400,000.03
		cases := []struct {
			status       string
			wantOrdinary int64
		}{
			{"single", 10876926},
			{"married_joint", 8119601},
			{"married_separate", 10908226},
			{"head_of_household", 10696101},
		}
		var singleTax, mfsTax int64
		for _, tc := range cases {
			rules, err := ResolveTaxRulesYear(2026, tc.status, 0)
			if err != nil {
				t.Fatalf("ResolveTaxRulesYear(2026, %s): %v", tc.status, err)
			}
			got, err := rules.OrdinaryTaxCents(ordTaxable)
			if err != nil || got != tc.wantOrdinary {
				t.Fatalf("TaxRulesYear Group B %s = (%d, %v), want %d", tc.status, got, err, tc.wantOrdinary)
			}
			stdDollars := float64(rules.StandardDeductionCents) / 100
			evalB := runRothCaptureWithTaxContext(t, tc.status, stdDollars, 500000.0, false, 0, false, 0)
			pB := evalB.Probe(ordTaxable)
			if gotRoth := dollarsToCents(pB.ConversionTax); gotRoth != tc.wantOrdinary {
				t.Fatalf("RothConversionEvaluator Group B %s = %d, want %d", tc.status, gotRoth, tc.wantOrdinary)
			}
			if gotModel := dollarsToCents(evalB.capture.taxModel.federalTax(float64(ordTaxable) / 100)); gotModel != tc.wantOrdinary {
				t.Fatalf("annualOrdinaryTaxModel Group B %s = %d, want %d", tc.status, gotModel, tc.wantOrdinary)
			}
			if tc.status == "single" {
				singleTax = got
			}
			if tc.status == "married_separate" {
				mfsTax = got
			}
		}
		if diff := mfsTax - singleTax; diff != 31300 {
			t.Fatalf("Group B MFS - single divergence = %d cents, want 31300 (+$313.00)", diff)
		}
	})

	t.Run("CaseGroupC_ThreeBandLTCG", func(t *testing.T) {
		const (
			ordTaxable = int64(4500001)  // $45,000.01
			ltcg       = int64(51000003) // $510,000.03
		)
		cases := []struct {
			status   string
			wantLTCG int64
		}{
			{"single", 7630751},
			{"married_joint", 6841501},
			{"married_separate", 8824001},
			{"head_of_household", 7332001},
		}
		for _, tc := range cases {
			rules, err := ResolveTaxRulesYear(2026, tc.status, 0)
			if err != nil {
				t.Fatalf("ResolveTaxRulesYear(2026, %s): %v", tc.status, err)
			}
			got, err := rules.LTCGTaxCents(ordTaxable, ltcg)
			if err != nil || got != tc.wantLTCG {
				t.Fatalf("TaxRulesYear Group C %s = (%d, %v), want %d", tc.status, got, err, tc.wantLTCG)
			}
			grossC := float64(ordTaxable)/100 + float64(rules.StandardDeductionCents)/100
			evalC := runRothCaptureWithTaxContext(t, tc.status, grossC, 500000.0, true, ltcg, false, 0)
			if gotRoth := evalC.Probe(0).PreferentialTaxCents; gotRoth != tc.wantLTCG {
				t.Fatalf("RothConversionEvaluator Group C %s = %d, want %d", tc.status, gotRoth, tc.wantLTCG)
			}
		}
	})

	t.Run("CaseGroupsDToF_AMT_SALT_1250_121_Supplemental_Mortgage_2027Indexing", func(t *testing.T) {
		// Group D: 2026 OBBBA AMT phaseout & 28% breakpoint across all four statuses.
		groupD := []struct {
			status        string
			amtiCents     int64
			wantExemption int64
			wantExcess    int64
			wantTMT       int64
		}{
			{"single", 50000000, 9010000, 40990000, 10988200},
			{"single", 60000001, 4009999, 55990002, 15188201},
			{"single", 68020000, 0, 68020000, 18556600},
			{"married_joint", 100000000, 14020000, 85980000, 23585400},
			{"married_joint", 110000001, 9019999, 100980002, 27785401},
			{"married_joint", 128040000, 0, 128040000, 35362200},
			{"married_separate", 50000000, 7010000, 42990000, 11792700},
			{"married_separate", 55000001, 4509999, 50490002, 13892701},
			{"married_separate", 64020000, 0, 64020000, 17681100},
			{"head_of_household", 60000001, 4009999, 55990002, 15188201},
		}
		for _, tc := range groupD {
			yr, err := ResolveTaxRulesYear(2026, tc.status, 0)
			if err != nil {
				t.Fatal(err)
			}
			ex, excess, tmt, err := yr.TentativeMinimumTaxCents(tc.amtiCents)
			if err != nil || ex != tc.wantExemption || excess != tc.wantExcess || tmt != tc.wantTMT {
				t.Fatalf("Group D %s AMTI=%d = (%d, %d, %d, %v), want (%d, %d, %d, nil)",
					tc.status, tc.amtiCents, ex, excess, tmt, err, tc.wantExemption, tc.wantExcess, tc.wantTMT)
			}
		}

		// Group E: 2026 OBBBA SALT phaseout & 2030 sunset.
		for _, status := range []string{"single", "married_joint", "head_of_household"} {
			yr2026, err := ResolveTaxRulesYear(2026, status, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, pt := range []struct{ magi, want int64 }{
				{50500000, 4040000},
				{55500000, 2540000},
				{62500000, 1000000},
			} {
				if got, err := yr2026.EffectiveSALTCapCents(pt.magi); err != nil || got != pt.want {
					t.Fatalf("Group E 2026 %s MAGI=%d = (%d, %v), want %d", status, pt.magi, got, err, pt.want)
				}
			}
			yr2030, err := ResolveTaxRulesYear(2030, status, 250)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := yr2030.EffectiveSALTCapCents(99999999); err != nil || got != 1000000 || yr2030.SALTBasis != TaxRuleBasisStatutorySunset {
				t.Fatalf("Group E 2030 %s sunset = (%d, %q, %v), want (1000000, statutory_sunset, nil)", status, got, yr2030.SALTBasis, err)
			}
		}
		mfs2026, err := ResolveTaxRulesYear(2026, "married_separate", 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, pt := range []struct{ magi, want int64 }{
			{25250000, 2020000},
			{30250000, 520000},
			{37250000, 500000},
		} {
			if got, err := mfs2026.EffectiveSALTCapCents(pt.magi); err != nil || got != pt.want {
				t.Fatalf("Group E 2026 MFS MAGI=%d = (%d, %v), want %d", pt.magi, got, err, pt.want)
			}
		}
		mfs2030, err := ResolveTaxRulesYear(2030, "married_separate", 250)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := mfs2030.EffectiveSALTCapCents(0); err != nil || got != 500000 || mfs2030.SALTBasis != TaxRuleBasisStatutorySunset {
			t.Fatalf("Group E 2030 MFS sunset = (%d, %q, %v), want (500000, statutory_sunset, nil)", got, mfs2030.SALTBasis, err)
		}

		// Group F: §1250, §121, supplemental withholding, mortgage debt limit, and 2027 indexing.
		s2026, err := ResolveTaxRulesYear(2026, "single", 0)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := s2026.Unrecaptured1250TaxCents(19177500, 10000000); err != nil || got != 2490000 {
			t.Fatalf("Group F §1250 round = (%d, %v), want 2490000", got, err)
		}
		if got, err := s2026.Unrecaptured1250TaxCents(19177503, 10000005); err != nil || got != 2490001 {
			t.Fatalf("Group F §1250 non-round = (%d, %v), want 2490001", got, err)
		}
		if got, err := s2026.SupplementalWithholdingCents(95000000, 10000001); err != nil || got != 2950000 {
			t.Fatalf("Group F supplemental withholding = (%d, %v), want 2950000", got, err)
		}
		if limit, err := DefaultMortgageAcquisitionDebtLimitCents(2026); err != nil || limit != 75000000 {
			t.Fatalf("Group F DefaultMortgageAcquisitionDebtLimitCents(2026) = (%d, %v), want 75000000", limit, err)
		}
		for _, tc := range []struct {
			status  string
			want121 int64
		}{
			{"single", 25000000},
			{"married_joint", 50000000},
			{"married_separate", 25000000},
			{"head_of_household", 25000000},
		} {
			yr, err := ResolveTaxRulesYear(2026, tc.status, 0)
			if err != nil {
				t.Fatal(err)
			}
			if yr.Section121ExclusionCapCents != tc.want121 {
				t.Fatalf("Group F %s Section121ExclusionCapCents = %d, want %d", tc.status, yr.Section121ExclusionCapCents, tc.want121)
			}
		}

		// 2027 indexing (inflationBps = 250): indexed fields scale, unindexed fields stay fixed.
		s2027, err := ResolveTaxRulesYear(2027, "single", 250)
		if err != nil {
			t.Fatal(err)
		}
		if s2027.StandardDeductionCents != 1650300 ||
			s2027.AMTExemptionCents != 9235300 ||
			s2027.AMTPhaseoutStartCents != 51250000 ||
			s2027.AMT28BreakpointCents != 25061300 {
			t.Fatalf("Group F 2027 single indexed mismatch: %+v", s2027)
		}
		if s2027.NIITThresholdCents != s2026.NIITThresholdCents ||
			s2027.CapitalLossCapCents != s2026.CapitalLossCapCents ||
			s2027.MortgageAcquisitionDebtLimitCents != s2026.MortgageAcquisitionDebtLimitCents ||
			s2027.Section121ExclusionCapCents != s2026.Section121ExclusionCapCents ||
			s2027.SupplementalWithholdingThresholdCents != s2026.SupplementalWithholdingThresholdCents {
			t.Fatalf("Group F 2027 single unindexed constants must remain fixed at 2026 values")
		}
		mfs2027, err := ResolveTaxRulesYear(2027, "married_separate", 250)
		if err != nil {
			t.Fatal(err)
		}
		if top35, ok := mfs2027.BracketTopCents(3500); !ok || top35 != 39395900 || mfs2027.AMT28BreakpointCents != 12530600 {
			t.Fatalf("Group F 2027 MFS indexed mismatch: top35=(%d,%v) amt28=%d", top35, ok, mfs2027.AMT28BreakpointCents)
		}
	})

	t.Run("NegativeInputsAndOverflowSafety", func(t *testing.T) {
		yr, err := ResolveTaxRulesYear(2026, "single", 0)
		if err != nil {
			t.Fatal(err)
		}
		// Negative inputs must fail closed across all cent-exact helpers.
		if _, err := yr.OrdinaryTaxCents(-1); err == nil {
			t.Fatal("expected error for negative OrdinaryTaxCents")
		}
		if _, err := yr.OrdinaryTaxIncrementalCents(-1, 100); err == nil {
			t.Fatal("expected error for negative base in OrdinaryTaxIncrementalCents")
		}
		if _, err := yr.OrdinaryTaxIncrementalCents(100, -1); err == nil {
			t.Fatal("expected error for negative added in OrdinaryTaxIncrementalCents")
		}
		if _, err := yr.LTCGTaxCents(-1, 100); err == nil {
			t.Fatal("expected error for negative ordinary in LTCGTaxCents")
		}
		if _, err := yr.LTCGTaxCents(100, -1); err == nil {
			t.Fatal("expected error for negative LTCG in LTCGTaxCents")
		}
		if _, err := yr.NIITTaxCents(-1, 100); err == nil {
			t.Fatal("expected error for negative MAGI in NIITTaxCents")
		}
		if _, err := yr.NIITTaxCents(30000000, -1); err == nil {
			t.Fatal("expected error for negative NII in NIITTaxCents")
		}
		if _, err := yr.Unrecaptured1250TaxCents(-1, 100); err == nil {
			t.Fatal("expected error for negative ordinary in Unrecaptured1250TaxCents")
		}
		if _, err := yr.Unrecaptured1250TaxCents(100, -1); err == nil {
			t.Fatal("expected error for negative gain in Unrecaptured1250TaxCents")
		}
		if _, _, _, err := yr.TentativeMinimumTaxCents(-1); err == nil {
			t.Fatal("expected error for negative AMTI in TentativeMinimumTaxCents")
		}
		if _, err := yr.EffectiveSALTCapCents(-1); err == nil {
			t.Fatal("expected error for negative MAGI in EffectiveSALTCapCents")
		}
		if _, err := yr.SupplementalWithholdingCents(-1, 100); err == nil {
			t.Fatal("expected error for negative prior in SupplementalWithholdingCents")
		}
		if _, err := yr.SupplementalWithholdingCents(100, -1); err == nil {
			t.Fatal("expected error for negative current in SupplementalWithholdingCents")
		}

		// Overflow safety: int64 sums exceeding math.MaxInt64 must return errors instead of wrapping.
		if _, err := yr.OrdinaryTaxIncrementalCents(math.MaxInt64, 1); err == nil {
			t.Fatal("expected overflow error in OrdinaryTaxIncrementalCents")
		}
		if _, err := yr.LTCGTaxCents(math.MaxInt64, 1); err == nil {
			t.Fatal("expected overflow error in LTCGTaxCents")
		}
		if _, err := yr.Unrecaptured1250TaxCents(math.MaxInt64, 1); err == nil {
			t.Fatal("expected overflow error in Unrecaptured1250TaxCents")
		}
		if _, err := yr.SupplementalWithholdingCents(math.MaxInt64, 1); err == nil {
			t.Fatal("expected overflow error in SupplementalWithholdingCents")
		}
	})
}
