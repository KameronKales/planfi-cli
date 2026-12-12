package specialist

import (
	"math"
	"testing"
)

func TestRetirementTaxRulesScalingHelpers(t *testing.T) {
	// years == 0 or bps == 0 must return exact baseCents untouched.
	for _, base := range []int64{0, 1, 99, 12345, 1240000, 11200000, -500} {
		gotD, err := ScaleDollarsHalfUp(base, 300, 0)
		if err != nil || gotD != base {
			t.Fatalf("ScaleDollarsHalfUp(%d, 300, 0) = (%d, %v), want (%d, nil)", base, gotD, err, base)
		}
		gotD, err = ScaleDollarsHalfUp(base, 0, 10)
		if err != nil || gotD != base {
			t.Fatalf("ScaleDollarsHalfUp(%d, 0, 10) = (%d, %v), want (%d, nil)", base, gotD, err, base)
		}
		gotC, err := ScaleCentsHalfUp(base, 300, 0)
		if err != nil || gotC != base {
			t.Fatalf("ScaleCentsHalfUp(%d, 300, 0) = (%d, %v), want (%d, nil)", base, gotC, err, base)
		}
		gotC, err = ScaleCentsHalfUp(base, 0, 10)
		if err != nil || gotC != base {
			t.Fatalf("ScaleCentsHalfUp(%d, 0, 10) = (%d, %v), want (%d, nil)", base, gotC, err, base)
		}
	}

	// Exact half-up rounding checks.
	// $15,650 * 1.03 = $16,119.50 -> rounds half-up to $16,120.00.
	if got, err := ScaleDollarsHalfUp(1565000, 300, 1); err != nil || got != 1612000 {
		t.Fatalf("ScaleDollarsHalfUp(1565000, 300, 1) = (%d, %v), want 1612000", got, err)
	}
	// $112,000 * 1.03 = $115,360.00 exact.
	if got, err := ScaleDollarsHalfUp(11200000, 300, 1); err != nil || got != 11536000 {
		t.Fatalf("ScaleDollarsHalfUp(11200000, 300, 1) = (%d, %v), want 11536000", got, err)
	}
	// $100.00 * 1.025^2 = $105.0625 -> ScaleDollarsHalfUp = $105.00, ScaleCentsHalfUp = $105.06.
	if got, err := ScaleDollarsHalfUp(10000, 250, 2); err != nil || got != 10500 {
		t.Fatalf("ScaleDollarsHalfUp(10000, 250, 2) = (%d, %v), want 10500", got, err)
	}
	if got, err := ScaleCentsHalfUp(10000, 250, 2); err != nil || got != 10506 {
		t.Fatalf("ScaleCentsHalfUp(10000, 250, 2) = (%d, %v), want 10506", got, err)
	}
	// Exact half-cent tie: 100 cents * (10050/10000) = 100.5 -> 101; 1 cent * 1.5 = 1.5 -> 2.
	if got, err := ScaleCentsHalfUp(1, 5000, 1); err != nil || got != 2 {
		t.Fatalf("ScaleCentsHalfUp(1, 5000, 1) = (%d, %v), want 2", got, err)
	}
	if got, err := ScaleCentsHalfUp(1, 4999, 1); err != nil || got != 1 {
		t.Fatalf("ScaleCentsHalfUp(1, 4999, 1) = (%d, %v), want 1", got, err)
	}

	// MulBpsHalfUp half-up tie & exact cases.
	if got, err := MulBpsHalfUp(1283867, 600); err != nil || got != 77032 {
		t.Fatalf("MulBpsHalfUp(1283867, 600) = (%d, %v), want 77032", got, err)
	}
	if got, err := MulBpsHalfUp(1, 5000); err != nil || got != 1 {
		t.Fatalf("MulBpsHalfUp(1, 5000) = (%d, %v), want 1", got, err)
	}

	// Error & overflow checks.
	if _, err := ScaleDollarsHalfUp(10000, 300, -1); err == nil {
		t.Fatal("expected error for negative years in ScaleDollarsHalfUp")
	}
	if _, err := ScaleCentsHalfUp(10000, 300, -1); err == nil {
		t.Fatal("expected error for negative years in ScaleCentsHalfUp")
	}
	if _, err := ScaleDollarsHalfUp(10000, -10001, 1); err == nil {
		t.Fatal("expected error for bps < -10000 in ScaleDollarsHalfUp")
	}
	if _, err := ScaleCentsHalfUp(10000, -10001, 1); err == nil {
		t.Fatal("expected error for bps < -10000 in ScaleCentsHalfUp")
	}
	if _, err := ScaleCentsHalfUp(math.MaxInt64, 1000, 1); err == nil {
		t.Fatal("expected int64 overflow error in ScaleCentsHalfUp")
	}
	if _, err := ScaleDollarsHalfUp(math.MaxInt64-99, 1000, 1); err == nil {
		t.Fatal("expected int64 overflow error in ScaleDollarsHalfUp")
	}
}

func TestRetirementTaxRulesFederalBracketsDeductionsAndLTCG(t *testing.T) {
	// 2026 statutory single rules.
	r2026S, err := ResolveFederalRetirementTaxRules(2026, "single", 300)
	if err != nil {
		t.Fatalf("ResolveFederalRetirementTaxRules(2026, single): %v", err)
	}
	if r2026S.BracketsBasis != TaxRuleBasisStatutory {
		t.Fatalf("2026 BracketsBasis = %q, want %q", r2026S.BracketsBasis, TaxRuleBasisStatutory)
	}
	if r2026S.SeniorDeductionBasis != TaxRuleBasisStatutoryActive {
		t.Fatalf("2026 SeniorDeductionBasis = %q, want %q", r2026S.SeniorDeductionBasis, TaxRuleBasisStatutoryActive)
	}
	if r2026S.StandardDeductionCents != 1610000 || r2026S.AdditionalAgedPerFilerCents != 205000 {
		t.Fatalf("2026 single deductions = (%d, %d), want (1610000, 205000)", r2026S.StandardDeductionCents, r2026S.AdditionalAgedPerFilerCents)
	}
	if r2026S.OBBBAEnhancedPerFilerCents != 600000 || r2026S.OBBBAPhaseoutStartCents != 7500000 || r2026S.OBBBAPhaseoutRateBps != 600 {
		t.Fatalf("2026 single OBBBA = (%d, %d, %d), want (600000, 7500000, 600)", r2026S.OBBBAEnhancedPerFilerCents, r2026S.OBBBAPhaseoutStartCents, r2026S.OBBBAPhaseoutRateBps)
	}
	if r2026S.LTCGZeroBracketTopCents != 4945000 || r2026S.LTCGFifteenBracketTopCents != 54550000 {
		t.Fatalf("2026 single LTCG tops = (%d, %d), want (4945000, 54550000)", r2026S.LTCGZeroBracketTopCents, r2026S.LTCGFifteenBracketTopCents)
	}

	// BracketTopCents checks.
	if top, ok := r2026S.BracketTopCents(2200); !ok || top != 10570000 {
		t.Fatalf("2026 single 22%% bracket top = (%d, %v), want (10570000, true)", top, ok)
	}
	if _, ok := r2026S.BracketTopCents(3700); ok {
		t.Fatal("expected open-ended 37% bracket to return ok=false")
	}

	// IRS Pub. 501 day-before-birthday rule for age 65 in 2026:
	// born 1962-01-01 attains age 65 on 2026-12-31 (eligible); born 1962-01-02 is not eligible until 2027.
	if got, err := EligibleSeniorCount(2026, []string{"1962-01-01"}); err != nil || got != 1 {
		t.Fatalf("EligibleSeniorCount(2026, [1962-01-01]) = (%d, %v), want (1, nil)", got, err)
	}
	if got, err := EligibleSeniorCount(2026, []string{"1962-01-02"}); err != nil || got != 0 {
		t.Fatalf("EligibleSeniorCount(2026, [1962-01-02]) = (%d, %v), want (0, nil)", got, err)
	}
	if got, err := EligibleSeniorCount(2027, []string{"1962-01-02", "1963-01-01"}); err != nil || got != 2 {
		t.Fatalf("EligibleSeniorCount(2027, [1962-01-02, 1963-01-01]) = (%d, %v), want (2, nil)", got, err)
	}
	if _, err := EligibleSeniorCount(2026, []string{"1962-02-30"}); err == nil {
		t.Fatal("expected error for invalid Gregorian birth date")
	}

	// PRD Case 1a: unused deduction offsets LTCG -> $0.00 tax.
	c1a, err := r2026S.FederalTaxCents(0, 2400000, 1, 2400000)
	if err != nil {
		t.Fatalf("Case 1a FederalTaxCents: %v", err)
	}
	if c1a.DeductionCents != 2415000 || c1a.OrdinaryTaxableCents != 0 || c1a.LTCGTaxableCents != 0 || c1a.TotalTaxCents != 0 {
		t.Fatalf("Case 1a = %+v, want ded=2415000 ordTx=0 ltcgTx=0 tax=0", c1a)
	}

	// PRD Case 1d: LTCG 15% stacking + OBBBA 6% senior deduction phase-out.
	// otherOrdinary=$60,000, realizedLTCG=$27,838.67 -> MAGI=$87,838.67.
	c1d, err := r2026S.FederalTaxCents(6000000, 2783867, 1, 8783867)
	if err != nil {
		t.Fatalf("Case 1d FederalTaxCents: %v", err)
	}
	if c1d.DeductionCents != 2337968 || c1d.OrdinaryTaxableCents != 3662032 ||
		c1d.LTCGTaxableCents != 2783867 || c1d.OrdinaryTaxCents != 414644 ||
		c1d.LTCGTaxCents != 225135 || c1d.TotalTaxCents != 639779 {
		t.Fatalf("Case 1d = %+v, want ded=2337968 ordTx=3662032 ltcgTx=2783867 ordTax=414644 ltcgTax=225135 total=639779", c1d)
	}

	// Full OBBBA phaseout at $175,000 single ($100,000 excess * 6% = $6,000) and $250,000 MFJ.
	if ded, err := r2026S.DeductionCents(1, 17500000); err != nil || ded != 1815000 {
		t.Fatalf("2026 single full phaseout ded = (%d, %v), want 1815000", ded, err)
	}
	r2026M, err := ResolveFederalRetirementTaxRules(2026, "married_joint", 300)
	if err != nil {
		t.Fatalf("ResolveFederalRetirementTaxRules(2026, married_joint): %v", err)
	}
	if ded, err := r2026M.DeductionForBirthDatesCents([]string{"1960-05-01", "1960-05-01"}, 15000000); err != nil || ded != 4750000 {
		// $32,200 + 2*$1,650 + 2*$6,000 = $47,500.00
		t.Fatalf("2026 MFJ at $150k ded = (%d, %v), want 4750000", ded, err)
	}
	if ded, err := r2026M.DeductionCents(2, 25000000); err != nil || ded != 3550000 {
		// $32,200 + 2*$1,650 + $0 = $35,500.00
		t.Fatalf("2026 MFJ full phaseout ded = (%d, %v), want 3550000", ded, err)
	}

	// LTCG 20% bracket crossover (single: 0% to $49,450, 15% to $545,500, 20% above $545,500).
	// ordinaryTaxable = $500,000, ltcgTaxable = $100,000 -> $45,500 at 15% ($6,825) + $54,500 at 20% ($10,900) = $17,725.
	if ltcgTax, err := r2026S.LTCGTaxCents(50000000, 10000000); err != nil || ltcgTax != 1772500 {
		t.Fatalf("2026 single 15%%/20%% LTCG crossover = (%d, %v), want 1772500", ltcgTax, err)
	}

	// 2027-2028 projected_indexed with unindexed OBBBA still active; 2029 statutory_sunset to $0.00.
	r2028S, err := ResolveFederalRetirementTaxRules(2028, "single", 300)
	if err != nil {
		t.Fatalf("ResolveFederalRetirementTaxRules(2028, single): %v", err)
	}
	if r2028S.BracketsBasis != TaxRuleBasisProjectedIndexed || r2028S.SeniorDeductionBasis != TaxRuleBasisStatutoryActive {
		t.Fatalf("2028 basis = (%q, %q), want (%q, %q)", r2028S.BracketsBasis, r2028S.SeniorDeductionBasis, TaxRuleBasisProjectedIndexed, TaxRuleBasisStatutoryActive)
	}
	// OBBBA remains unindexed $6,000 / $75,000 in 2028 while standard deduction ($16,100 * 1.03^2 = $17,080.49 -> $17,080) and aged ($2,050 * 1.03^2 = $2,174.845 -> $2,175) index.
	if r2028S.StandardDeductionCents != 1708000 || r2028S.AdditionalAgedPerFilerCents != 217500 ||
		r2028S.OBBBAEnhancedPerFilerCents != 600000 || r2028S.OBBBAPhaseoutStartCents != 7500000 {
		t.Fatalf("2028 single deductions = std:%d aged:%d obbba:%d start:%d",
			r2028S.StandardDeductionCents, r2028S.AdditionalAgedPerFilerCents, r2028S.OBBBAEnhancedPerFilerCents, r2028S.OBBBAPhaseoutStartCents)
	}

	r2029S, err := ResolveFederalRetirementTaxRules(2029, "single", 300)
	if err != nil {
		t.Fatalf("ResolveFederalRetirementTaxRules(2029, single): %v", err)
	}
	if r2029S.BracketsBasis != TaxRuleBasisProjectedIndexed || r2029S.SeniorDeductionBasis != TaxRuleBasisStatutorySunset {
		t.Fatalf("2029 basis = (%q, %q), want (%q, %q)", r2029S.BracketsBasis, r2029S.SeniorDeductionBasis, TaxRuleBasisProjectedIndexed, TaxRuleBasisStatutorySunset)
	}
	if r2029S.OBBBAEnhancedPerFilerCents != 0 {
		t.Fatalf("2029 OBBBAEnhancedPerFilerCents = %d, want 0", r2029S.OBBBAEnhancedPerFilerCents)
	}
	// Verify 2029 deduction for 65+ filer excludes OBBBA completely.
	ded2029, err := r2029S.DeductionCents(1, 5000000)
	if err != nil || ded2029 != r2029S.StandardDeductionCents+r2029S.AdditionalAgedPerFilerCents {
		t.Fatalf("2029 single senior ded = (%d, %v), want %d", ded2029, err, r2029S.StandardDeductionCents+r2029S.AdditionalAgedPerFilerCents)
	}

	// Error paths.
	if _, err := ResolveFederalRetirementTaxRules(2025, "single", 0); err == nil {
		t.Fatal("expected error for year < 2026")
	}
	if _, err := ResolveFederalRetirementTaxRules(2026, "married_separate", 0); err == nil {
		t.Fatal("expected error for unsupported filing status")
	}
	if _, err := ResolveFederalRetirementTaxRules(2026, "single", -1); err == nil {
		t.Fatal("expected error for negative inflationBps")
	}
	if _, err := r2026S.DeductionCents(2, 0); err == nil {
		t.Fatal("expected error for 2 seniors on single return")
	}
	if _, err := r2026S.OrdinaryTaxCents(-1); err == nil {
		t.Fatal("expected error for negative ordinary taxable income")
	}
	if _, err := r2026S.LTCGTaxCents(0, -1); err == nil {
		t.Fatal("expected error for negative LTCG taxable income")
	}
}

func TestRetirementTaxRulesSocialSecurityIRC86(t *testing.T) {
	r2026S, err := ResolveFederalRetirementTaxRules(2026, "single", 0)
	if err != nil {
		t.Fatal(err)
	}

	// PRD Case 2 exact 4 provisional-income points for single born 1961-03-10 (age 65 in 2026), SS = $24,000.
	case2 := []struct {
		otherCents      int64
		wantProvisional int64
		wantSSTaxable   int64
		wantFederalTax  int64
	}{
		{2100000, 3300000, 400000, 8500},
		{2200000, 3400000, 450000, 23500},
		{2400000, 3600000, 620000, 60500},
		{5000000, 6200000, 2040000, 530200},
	}
	for _, tc := range case2 {
		ss, err := TaxableSocialSecurityCents(tc.otherCents, 0, 0, 2400000, "single")
		if err != nil {
			t.Fatalf("other=%d: %v", tc.otherCents, err)
		}
		if ss.RuleBasis != TaxRuleBasisStatutoryUnindexed {
			t.Fatalf("other=%d: RuleBasis=%q, want %q", tc.otherCents, ss.RuleBasis, TaxRuleBasisStatutoryUnindexed)
		}
		if ss.BaseThresholdCents != 2500000 || ss.SecondThresholdCents != 3400000 {
			t.Fatalf("single thresholds = (%d, %d), want (2500000, 3400000)", ss.BaseThresholdCents, ss.SecondThresholdCents)
		}
		if ss.ProvisionalCents != tc.wantProvisional || ss.TaxableCents != tc.wantSSTaxable {
			t.Fatalf("other=%d: got prov=%d taxable=%d, want (%d, %d)",
				tc.otherCents, ss.ProvisionalCents, ss.TaxableCents, tc.wantProvisional, tc.wantSSTaxable)
		}
		ordGross := tc.otherCents + ss.TaxableCents
		tax, err := r2026S.FederalTaxCents(ordGross, 0, 1, ordGross)
		if err != nil {
			t.Fatalf("other=%d tax: %v", tc.otherCents, err)
		}
		if tax.TotalTaxCents != tc.wantFederalTax {
			t.Fatalf("other=%d: federalTotalTax=%d, want %d", tc.otherCents, tax.TotalTaxCents, tc.wantFederalTax)
		}
	}

	// MFJ thresholds ($32k / $44k), including LTCG + tax-exempt interest in provisional income.
	// other=$10k, ltcg=$15k, exempt=$5k, SS=$40k -> provisional = $30k + $20k = $50k.
	// band1 = 0.5 * ($44k - $32k) = $6,000; band2 = 0.85 * ($50k - $44k) = $5,100 -> $11,100 (< 85% * $40k = $34k).
	mfj, err := TaxableSocialSecurityCents(1000000, 1500000, 500000, 4000000, "married_joint")
	if err != nil {
		t.Fatalf("MFJ TaxableSocialSecurityCents: %v", err)
	}
	if mfj.RuleBasis != TaxRuleBasisStatutoryUnindexed || mfj.BaseThresholdCents != 3200000 || mfj.SecondThresholdCents != 4400000 ||
		mfj.ProvisionalCents != 5000000 || mfj.TaxableCents != 1110000 {
		t.Fatalf("MFJ SS = %+v, want prov=5000000 taxable=1110000", mfj)
	}

	// Zero SS benefit returns 0 taxable and still tags statutory_unindexed.
	zeroSS, err := TaxableSocialSecurityCents(5000000, 0, 100000, 0, "single")
	if err != nil || zeroSS.TaxableCents != 0 || zeroSS.ProvisionalCents != 5100000 || zeroSS.RuleBasis != TaxRuleBasisStatutoryUnindexed {
		t.Fatalf("zero SS = (%+v, %v)", zeroSS, err)
	}

	// Odd-cent projected SS benefit uses integer-cent division for ssGross/2 per PRD §4.1.
	// other=$10,000.00 + ssGross=$67,884.49 (ssGross/2 = $33,942.24) -> provisional = $43,942.24 (< $44k MFJ T2).
	// band1 = $43,942.24 - $32,000.00 = $11,942.24 -> 50% = $5,971.12.
	oddSS, err := TaxableSocialSecurityCents(1000000, 0, 0, 6788449, "married_joint")
	if err != nil || oddSS.ProvisionalCents != 4394224 || oddSS.TaxableCents != 597112 {
		t.Fatalf("odd-cent SS = (%+v, %v), want prov=4394224 taxable=597112", oddSS, err)
	}

	// Error cases.
	if _, err := TaxableSocialSecurityCents(-1, 0, 0, 1000, "single"); err == nil {
		t.Fatal("expected error for negative income")
	}
	if _, err := TaxableSocialSecurityCents(0, 0, 0, 1000, "head_of_household"); err == nil {
		t.Fatal("expected error for unsupported filing status")
	}
}

func TestRetirementTaxRulesMedicareIRMAA(t *testing.T) {
	// PRD Case 4: 2028 single frozen_2027 safe ceiling = $112,000.00 -> $0.00; $112,000.01 -> Tier 1 ($1,189.20).
	ceil2028Frozen, basis, err := MedicareIRMAASafeCeilingCents(2028, "single", 1, 300, IRMAAIndexingFrozen)
	if err != nil || ceil2028Frozen != 11200000 || basis != IRMAABasisFrozenCMS2027 {
		t.Fatalf("2028 frozen ceiling = (%d, %q, %v), want (11200000, %q, nil)", ceil2028Frozen, basis, err, IRMAABasisFrozenCMS2027)
	}
	safeRes, err := MedicareIRMAACents(2028, "single", 11200000, 1, 300, 300, IRMAAIndexingFrozen)
	if err != nil || safeRes.Tier != 0 || safeRes.AnnualSurchargeCents != 0 || safeRes.RuleBasis != IRMAABasisFrozenCMS2027 {
		t.Fatalf("2028 frozen at $112,000.00 = (%+v, %v)", safeRes, err)
	}
	cliffRes, err := MedicareIRMAACents(2028, "single", 11200001, 1, 300, 300, IRMAAIndexingFrozen)
	if err != nil || cliffRes.Tier != 1 || cliffRes.AnnualSurchargeCents != 118920 || cliffRes.RuleBasis != IRMAABasisFrozenCMS2027 {
		t.Fatalf("2028 frozen at $112,000.01 = (%+v, %v), want tier=1 annual=118920", cliffRes, err)
	}

	// PRD AC4: projected_indexed at 300 bps indexes 2028 single Tier 1 safe ceiling from $112,000 to $115,360.00.
	ceil2028Proj, basis, err := MedicareIRMAASafeCeilingCents(2028, "single", 1, 300, IRMAAIndexingProjected)
	if err != nil || ceil2028Proj != 11536000 || basis != IRMAABasisProjectedIndexed {
		t.Fatalf("2028 projected ceiling = (%d, %q, %v), want (11536000, %q, nil)", ceil2028Proj, basis, err, IRMAABasisProjectedIndexed)
	}

	// PRD Case 3 roth_24_unguarded exact 2028 tier 4 ($13,502.88) + 2029 tier 2 ($6,281.04) = $19,783.92 for MFJ 2 enrollees at 250 bps.
	t4_2028, err := MedicareIRMAACents(2028, "married_joint", 50000000, 2, 250, 250, IRMAAIndexingProjected)
	if err != nil || t4_2028.Tier != 4 || t4_2028.AnnualSurchargeCents != 1350288 || t4_2028.RuleBasis != IRMAABasisProjectedIndexed {
		t.Fatalf("2028 MFJ tier 4 = (%+v, %v), want tier=4 annual=1350288", t4_2028, err)
	}
	t2_2029, err := MedicareIRMAACents(2029, "married_joint", 31000000, 2, 250, 250, IRMAAIndexingProjected)
	if err != nil || t2_2029.Tier != 2 || t2_2029.AnnualSurchargeCents != 628104 || t2_2029.RuleBasis != IRMAABasisProjectedIndexed {
		t.Fatalf("2029 MFJ tier 2 = (%+v, %v), want tier=2 annual=628104", t2_2029, err)
	}
	if t4_2028.AnnualSurchargeCents+t2_2029.AnnualSurchargeCents != 1978392 {
		t.Fatalf("combined Case 3 IRMAA = %d, want 1978392", t4_2028.AnnualSurchargeCents+t2_2029.AnnualSurchargeCents)
	}

	// Verify exact 1-cent tier boundary consistency across ALL 5 tiers, both filing statuses, and all 4 rule bases.
	configs := []struct {
		year      int
		mode      string
		wantBasis string
	}{
		{2026, IRMAAIndexingProjected, IRMAABasisCMS2026},
		{2027, IRMAAIndexingProjected, IRMAABasisCMS2027},
		{2028, IRMAAIndexingFrozen, IRMAABasisFrozenCMS2027},
		{2028, IRMAAIndexingProjected, IRMAABasisProjectedIndexed},
		{2032, IRMAAIndexingProjected, IRMAABasisProjectedIndexed},
	}
	for _, cfg := range configs {
		for _, status := range []string{"single", "married_joint"} {
			enrollees := 1
			if status == "married_joint" {
				enrollees = 2
			}
			for avoidTier := 1; avoidTier <= 5; avoidTier++ {
				ceil, b, err := MedicareIRMAASafeCeilingCents(cfg.year, status, avoidTier, 300, cfg.mode)
				if err != nil {
					t.Fatalf("year=%d status=%s tier=%d: %v", cfg.year, status, avoidTier, err)
				}
				if b != cfg.wantBasis {
					t.Fatalf("year=%d mode=%s: basis=%q want %q", cfg.year, cfg.mode, b, cfg.wantBasis)
				}
				// Tier 5 safe ceiling must end in 99 cents (low - $0.01); tiers 1-4 must end in 00 cents (whole dollars, low - $1.00).
				if avoidTier == 5 && ceil%100 != 99 {
					t.Fatalf("year=%d status=%s tier 5 ceiling %d does not end in .99", cfg.year, status, ceil)
				}
				if avoidTier < 5 && ceil%100 != 0 {
					t.Fatalf("year=%d status=%s tier %d ceiling %d is not whole dollars", cfg.year, status, avoidTier, ceil)
				}
				atCeil, err := MedicareIRMAACents(cfg.year, status, ceil, enrollees, 300, 400, cfg.mode)
				if err != nil || atCeil.Tier != avoidTier-1 {
					t.Fatalf("year=%d status=%s at ceil=%d: got tier=%d err=%v, want %d", cfg.year, status, ceil, atCeil.Tier, err, avoidTier-1)
				}
				overCeil, err := MedicareIRMAACents(cfg.year, status, ceil+1, enrollees, 300, 400, cfg.mode)
				if err != nil || overCeil.Tier != avoidTier {
					t.Fatalf("year=%d status=%s at ceil+1=%d: got tier=%d err=%v, want %d", cfg.year, status, ceil+1, overCeil.Tier, err, avoidTier)
				}
			}
		}
	}

	// Zero enrollees returns not_applicable and $0.00.
	noEnrollee, err := MedicareIRMAACents(2026, "single", 50000000, 0, 0, 0, IRMAAIndexingProjected)
	if err != nil || noEnrollee.RuleBasis != IRMAABasisNotApplicable || noEnrollee.AnnualSurchargeCents != 0 || noEnrollee.Tier != 0 {
		t.Fatalf("0 enrollees = (%+v, %v)", noEnrollee, err)
	}

	// Separate inflationBps (thresholds) vs healthcareInflationBps (surcharges) in 2028+.
	resSep, err := MedicareIRMAACents(2028, "single", 11536001, 1, 300, 600, IRMAAIndexingProjected)
	// 2027 single tier 1 monthly surcharge = $83.70 + $15.40 = $99.10 -> * 1.06 = $105.046 -> $105.05 -> * 12 = $1,260.60.
	if err != nil || resSep.Tier != 1 || resSep.MonthlyPerEnrolleeCents != 10505 || resSep.AnnualSurchargeCents != 126060 {
		t.Fatalf("2028 separate infl/hc bps = (%+v, %v), want tier=1 monthly=10505 annual=126060", resSep, err)
	}

	// Error cases.
	if _, _, err := MedicareIRMAASafeCeilingCents(2026, "single", 0, 0, ""); err == nil {
		t.Fatal("expected error for avoidTier=0")
	}
	if _, _, err := MedicareIRMAASafeCeilingCents(2026, "single", 6, 0, ""); err == nil {
		t.Fatal("expected error for avoidTier=6")
	}
	if _, err := MedicareIRMAACents(2026, "single", 10000000, 1, 0, 0, "bogus"); err == nil {
		t.Fatal("expected error for unsupported irmaaIndexing")
	}
}

func TestRetirementTaxRulesMarketplaceACA(t *testing.T) {
	// PRD Case 5: 2026 CA size 1 -> FPL=$15,650, 400% FPL=$62,600.00.
	cliff2026, basis, err := Marketplace400FPLCents(2026, "CA", 1, 300)
	if err != nil || cliff2026 != 6260000 || basis != TaxRuleBasisStatutory {
		t.Fatalf("2026 CA 400%% FPL = (%d, %q, %v), want (6260000, %q, nil)", cliff2026, basis, err, TaxRuleBasisStatutory)
	}
	atCliff, err := MarketplacePTCCents(2026, "CA", 1, 300, 6260000, 960000, 960000)
	if err != nil {
		t.Fatalf("Case 5 at cliff: %v", err)
	}
	if !atCliff.Eligible || atCliff.CliffCrossed || atCliff.AnnualCreditCents != 336504 ||
		atCliff.AnnualNetPremiumCents != 623496 || atCliff.RuleBasis != TaxRuleBasisStatutory {
		t.Fatalf("Case 5 at $62,600.00 = %+v", atCliff)
	}
	overCliff, err := MarketplacePTCCents(2026, "CA", 1, 300, 6260001, 960000, 960000)
	if err != nil {
		t.Fatalf("Case 5 over cliff: %v", err)
	}
	if overCliff.Eligible || !overCliff.CliffCrossed || overCliff.AnnualCreditCents != 0 || overCliff.AnnualNetPremiumCents != 960000 {
		t.Fatalf("Case 5 at $62,600.01 = %+v", overCliff)
	}

	// Below 100% FPL: ineligible, but CliffCrossed must be false.
	belowFPL, err := MarketplacePTCCents(2026, "CA", 1, 0, 1564999, 960000, 960000)
	if err != nil || belowFPL.Eligible || belowFPL.CliffCrossed || belowFPL.AnnualCreditCents != 0 || belowFPL.AnnualNetPremiumCents != 960000 {
		t.Fatalf("below 100%% FPL = (%+v, %v)", belowFPL, err)
	}

	// Regional AK and HI baselines + 2027 projected_indexed scaling.
	ak2026, _, err := Marketplace400FPLCents(2026, "AK", 2, 0)
	if err != nil || ak2026 != 4*2643000 {
		t.Fatalf("2026 AK size 2 400%% FPL = (%d, %v), want %d", ak2026, err, 4*2643000)
	}
	hi2026, _, err := Marketplace400FPLCents(2026, "HI", 1, 0)
	if err != nil || hi2026 != 4*1799000 {
		t.Fatalf("2026 HI size 1 400%% FPL = (%d, %v), want %d", hi2026, err, 4*1799000)
	}
	// 2027 CA size 1 at 300 bps: FPL = $16,120.00, 400% FPL = $64,480.00.
	cliff2027, basis2027, err := Marketplace400FPLCents(2027, "CA", 1, 300)
	if err != nil || cliff2027 != 6448000 || basis2027 != TaxRuleBasisProjectedIndexed {
		t.Fatalf("2027 CA 400%% FPL = (%d, %q, %v), want (6448000, %q, nil)", cliff2027, basis2027, err, TaxRuleBasisProjectedIndexed)
	}
	ptc2027At, err := MarketplacePTCCents(2027, "CA", 1, 300, 6448000, 1000000, 1000000)
	if err != nil || !ptc2027At.Eligible || ptc2027At.CliffCrossed || ptc2027At.RuleBasis != TaxRuleBasisProjectedIndexed {
		t.Fatalf("2027 at $64,480.00 = (%+v, %v)", ptc2027At, err)
	}
	ptc2027Over, err := MarketplacePTCCents(2027, "CA", 1, 300, 6448001, 1000000, 1000000)
	if err != nil || ptc2027Over.Eligible || !ptc2027Over.CliffCrossed || ptc2027Over.AnnualCreditCents != 0 {
		t.Fatalf("2027 at $64,480.01 = (%+v, %v)", ptc2027Over, err)
	}

	// Credit is capped at annualEnrollmentPremiumCents when benchmark > enrollment.
	capped, err := MarketplacePTCCents(2026, "CA", 1, 0, 2000000, 1200000, 700000)
	if err != nil || capped.AnnualCreditCents != 700000 || capped.AnnualNetPremiumCents != 0 {
		t.Fatalf("capped enrollment premium = (%+v, %v), want credit=700000 net=0", capped, err)
	}

	// Error cases.
	if _, _, err := Marketplace400FPLCents(2025, "CA", 1, 0); err == nil {
		t.Fatal("expected error for year < 2026")
	}
	if _, _, err := Marketplace400FPLCents(2026, "", 1, 0); err == nil {
		t.Fatal("expected error for empty state")
	}
	if _, _, err := Marketplace400FPLCents(2026, "CA", 0, 0); err == nil {
		t.Fatal("expected error for householdSize < 1")
	}
}

func TestRetirementTaxRules2026ParityWithExistingEngine(t *testing.T) {
	ctx := newEvaluation(environment{})

	// 1. Parity with household_rmd.go (seniorPolicy + annualOrdinaryTaxModel) and healthcare_bridge.go (FederalOrdinaryTax2026Cents).
	for _, tc := range []struct {
		status     string
		birthDates []string
		incomes    []int64
	}{
		{"single", []string{"1970-06-15"}, []int64{0, 1610000, 4500000, 6260000, 10000000, 25000000}},
		{"single", []string{"1960-06-15"}, []int64{0, 2415000, 5000000, 7500000, 10000000, 17500000, 25000000}},
		{"married_joint", []string{"1970-06-15", "1972-03-01"}, []int64{0, 3220000, 10572000, 25000000, 50000000}},
		{"married_joint", []string{"1960-06-15", "1960-09-01"}, []int64{0, 4750000, 10000000, 15000000, 20000000, 25000000, 40000000}},
	} {
		rules, err := ResolveFederalRetirementTaxRules(2026, tc.status, 0)
		if err != nil {
			t.Fatal(err)
		}
		bdsVal := arrayOf()
		for _, bd := range tc.birthDates {
			bdsVal.items = append(bdsVal.items, bd)
		}
		seniorInput := objectOf(entry{"taxpayerBirthDates", bdsVal})
		eligible, err := EligibleSeniorCount(2026, tc.birthDates)
		if err != nil {
			t.Fatal(err)
		}
		taxYear2026, err := ResolveTaxRulesYear(2026, tc.status, 0)
		if err != nil {
			t.Fatal(err)
		}
		std2026 := float64(taxYear2026.StandardDeductionCents) / 100
		for _, incCents := range tc.incomes {
			got, err := rules.FederalTaxCents(incCents, 0, eligible, incCents)
			if err != nil {
				t.Fatalf("status=%s inc=%d: %v", tc.status, incCents, err)
			}
			incDollars := float64(incCents) / 100
			policy := ctx.seniorPolicy(seniorInput, tc.status, 2026, incDollars)
			model := annualOrdinaryTaxModel{
				status:        tc.status,
				grossOrdinary: incDollars,
				ordinary:      incDollars - std2026,
				policy:        policy,
				rules:         taxYear2026,
			}
			wantModelCents := int64(math.Round(quotedCents(model.federalTax(0)) * 100))
			if got.TotalTaxCents != wantModelCents {
				t.Fatalf("household_rmd.go parity mismatch status=%s eligible=%d inc=%d: got=%d want=%d",
					tc.status, eligible, incCents, got.TotalTaxCents, wantModelCents)
			}
			if eligible == 0 {
				wantBridge, err := FederalOrdinaryTax2026Cents(incCents, tc.status)
				if err != nil {
					t.Fatal(err)
				}
				if got.TotalTaxCents != wantBridge {
					t.Fatalf("healthcare_bridge.go parity mismatch status=%s inc=%d: got=%d want=%d",
						tc.status, incCents, got.TotalTaxCents, wantBridge)
				}
			}
		}
	}

	// 2. Parity with social_security_tax.go across single and married_joint.
	for _, status := range []string{"single", "married_joint"} {
		for _, otherCents := range []int64{0, 1000000, 2100000, 2200000, 2400000, 3200000, 4400000, 5000000, 10000000} {
			for _, ssCents := range []int64{0, 1200000, 2400000, 4800000} {
				got, err := TaxableSocialSecurityCents(otherCents, 0, 150000, ssCents, status)
				if err != nil {
					t.Fatal(err)
				}
				ssYear := socialSecurityTaxYear{
					gross:          float64(ssCents) / 100,
					exemptInterest: 1500,
				}
				wantProv, wantTax := ssYear.taxable(float64(otherCents)/100, status)
				wantProvCents := int64(math.Round(wantProv * 100))
				wantTaxCents := int64(math.Round(wantTax * 100))
				if got.ProvisionalCents != wantProvCents || got.TaxableCents != wantTaxCents {
					t.Fatalf("social_security_tax.go parity mismatch status=%s other=%d ss=%d: got=(%d,%d) want=(%d,%d)",
						status, otherCents, ssCents, got.ProvisionalCents, got.TaxableCents, wantProvCents, wantTaxCents)
				}
			}
		}
	}

	// 3. Parity with medicare.go (medicareLookback.price) and tax_rules.go (medicareTierForYear) in 2026 & 2027.
	for _, year := range []int{2026, 2027} {
		for _, status := range []string{"single", "married_joint"} {
			enrollees := 1
			peopleCfg := arrayOf(objectOf(
				entry{"personId", "p1"},
				entry{"partB", objectOf(entry{"startMonth", "2026-01"}, entry{"endMonth", "2027-12"})},
				entry{"partD", objectOf(entry{"startMonth", "2026-01"}, entry{"endMonth", "2027-12"})},
			))
			if status == "married_joint" {
				enrollees = 2
				peopleCfg.items = append(peopleCfg.items, objectOf(
					entry{"personId", "p2"},
					entry{"partB", objectOf(entry{"startMonth", "2026-01"}, entry{"endMonth", "2027-12"})},
					entry{"partD", objectOf(entry{"startMonth", "2026-01"}, entry{"endMonth", "2027-12"})},
				))
			}
			for _, magiCents := range []int64{8000000, 10900000, 10900001, 11200000, 11200001, 15000000, 22400000, 22400001, 35000000, 49999999, 50000000, 74999999, 75000000} {
				got, err := MedicareIRMAACents(year, status, magiCents, enrollees, 0, 0, IRMAAIndexingProjected)
				if err != nil {
					t.Fatal(err)
				}
				magiDollars := float64(magiCents) / 100
				tier := medicareTierForYear(magiDollars, status, year)
				wantAnnualCents := int64(math.Round(tier.annual * 100))
				if got.Tier != tier.index || got.AnnualSurchargeCents != wantAnnualCents {
					t.Fatalf("tax_rules.go IRMAA parity mismatch year=%d status=%s magi=%d: got=(tier %d, %d) want=(tier %d, %d)",
						year, status, magiCents, got.Tier, got.AnnualSurchargeCents, tier.index, wantAnnualCents)
				}

				lbCfg := objectOf(
					entry{"people", peopleCfg},
					entry{"historicalIncome", arrayOf(objectOf(
						entry{"incomeYear", float64(year - 2)},
						entry{"filingStatus", status},
						entry{"magi", magiDollars},
					))},
				)
				lb := newMedicareLookback(lbCfg)
				var legacyAnnual float64
				for m := 1; m <= 12; m++ {
					legacyAnnual += lb.price(year, m).due
				}
				legacyAnnualCents := int64(math.Round(quotedCents(legacyAnnual) * 100))
				if got.AnnualSurchargeCents != legacyAnnualCents {
					t.Fatalf("medicare.go parity mismatch year=%d status=%s magi=%d: got=%d want=%d",
						year, status, magiCents, got.AnnualSurchargeCents, legacyAnnualCents)
				}
			}
		}
	}

	// 4. Parity with marketplace.go (marketplacePolicy.settle) in 2026 across 12 covered months.
	mpCfg := objectOf(
		entry{"startMonth", "2026-01"},
		entry{"endMonth", "2026-12"},
		entry{"premiumTreatment", "charge_gross"},
		entry{"eligibility", "eligible_federal_coverage"},
		entry{"state", "CA"},
		entry{"householdSize", float64(1)},
		entry{"monthlyBenchmarkPremium", float64(800)},
		entry{"monthlyEnrollmentPremium", float64(800)},
		entry{"additionalAnnualMagi", float64(0)},
	)
	mp := newMarketplacePolicy(mpCfg)
	for _, magiCents := range []int64{1500000, 1565000, 2081450, 3130000, 4695000, 6260000, 6260001, 8000000} {
		got, err := MarketplacePTCCents(2026, "CA", 1, 0, magiCents, 960000, 960000)
		if err != nil {
			t.Fatal(err)
		}
		var mm marketplaceMonth
		mp.settle(&mm, 2026, float64(magiCents)/100, 0)
		wantCreditCents := int64(math.Round(mm.annual.credit * 100))
		wantNetCents := int64(math.Round(mm.annual.net * 100))
		if got.AnnualCreditCents != wantCreditCents || got.AnnualNetPremiumCents != wantNetCents {
			t.Fatalf("marketplace.go parity mismatch magi=%d: got=(credit %d, net %d) want=(credit %d, net %d)",
				magiCents, got.AnnualCreditCents, got.AnnualNetPremiumCents, wantCreditCents, wantNetCents)
		}
	}
}

func TestTaxRulesYearCaseGroupsAToF(t *testing.T) {
	// Case Group A: Cross-domain Ordinary + Stacked LTCG + NIIT Invariant (2026).
	// Inputs: ordinaryTaxable=$150,000.03, ltcgTaxable=$200,000.05, magi=$400,000.08, nii=$200,000.05.
	groupA := []struct {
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
	for _, tc := range groupA {
		yr, err := ResolveTaxRulesYear(2026, tc.status, 0)
		if err != nil {
			t.Fatalf("Group A ResolveTaxRulesYear(2026, %s): %v", tc.status, err)
		}
		if yr.BracketsBasis != TaxRuleBasisStatutory || yr.SALTBasis != TaxRuleBasisStatutory {
			t.Fatalf("Group A %s basis = (%q, %q), want statutory", tc.status, yr.BracketsBasis, yr.SALTBasis)
		}
		ordTax, err := yr.OrdinaryTaxCents(15000003)
		if err != nil || ordTax != tc.wantOrdinary {
			t.Fatalf("Group A %s OrdinaryTaxCents = (%d, %v), want %d", tc.status, ordTax, err, tc.wantOrdinary)
		}
		ltcgTax, err := yr.LTCGTaxCents(15000003, 20000005)
		if err != nil || ltcgTax != tc.wantLTCG {
			t.Fatalf("Group A %s LTCGTaxCents = (%d, %v), want %d", tc.status, ltcgTax, err, tc.wantLTCG)
		}
		niitTax, err := yr.NIITTaxCents(40000008, 20000005)
		if err != nil || niitTax != tc.wantNIIT {
			t.Fatalf("Group A %s NIITTaxCents = (%d, %v), want %d", tc.status, niitTax, err, tc.wantNIIT)
		}
		if ordTax+ltcgTax+niitTax != tc.wantCombined {
			t.Fatalf("Group A %s combined = %d, want %d", tc.status, ordTax+ltcgTax+niitTax, tc.wantCombined)
		}
	}

	// Case Group B: MFS 35%->37% divergence vs Single (2026), ordinaryTaxable = $400,000.03.
	groupB := []struct {
		status string
		want   int64
	}{
		{"single", 10876926},
		{"married_joint", 8119601},
		{"married_separate", 10908226},
		{"head_of_household", 10696101},
	}
	var singleB, mfsB int64
	for _, tc := range groupB {
		yr, err := ResolveTaxRulesYear(2026, tc.status, 0)
		if err != nil {
			t.Fatalf("Group B ResolveTaxRulesYear(2026, %s): %v", tc.status, err)
		}
		got, err := yr.OrdinaryTaxCents(40000003)
		if err != nil || got != tc.want {
			t.Fatalf("Group B %s OrdinaryTaxCents(40000003) = (%d, %v), want %d", tc.status, got, err, tc.want)
		}
		if tc.status == "single" {
			singleB = got
		}
		if tc.status == "married_separate" {
			mfsB = got
		}
	}
	if mfsB-singleB != 31300 {
		t.Fatalf("Group B MFS - single divergence = %d cents, want 31300 (+$313.00)", mfsB-singleB)
	}

	// Case Group C: LTCG spanning all three bands (0%/15%/20%, 2026).
	// ordinaryTaxable = $45,000.01, ltcgTaxable = $510,000.03.
	groupC := []struct {
		status string
		want   int64
	}{
		{"single", 7630751},
		{"married_joint", 6841501},
		{"married_separate", 8824001},
		{"head_of_household", 7332001},
	}
	for _, tc := range groupC {
		yr, err := ResolveTaxRulesYear(2026, tc.status, 0)
		if err != nil {
			t.Fatalf("Group C ResolveTaxRulesYear(2026, %s): %v", tc.status, err)
		}
		got, err := yr.LTCGTaxCents(4500001, 51000003)
		if err != nil || got != tc.want {
			t.Fatalf("Group C %s LTCGTaxCents = (%d, %v), want %d", tc.status, got, err, tc.want)
		}
	}

	// Case Group D: 2026 OBBBA AMT phaseout (50%) & 28% breakpoint ($244,500 / $122,250 MFS).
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
			t.Fatalf("Group D ResolveTaxRulesYear(2026, %s): %v", tc.status, err)
		}
		ex, excess, tmt, err := yr.TentativeMinimumTaxCents(tc.amtiCents)
		if err != nil || ex != tc.wantExemption || excess != tc.wantExcess || tmt != tc.wantTMT {
			t.Fatalf("Group D %s AMTI=%d: got=(%d, %d, %d, %v), want=(%d, %d, %d, nil)",
				tc.status, tc.amtiCents, ex, excess, tmt, err, tc.wantExemption, tc.wantExcess, tc.wantTMT)
		}
	}

	// Case Group E: 2026 OBBBA SALT cap, 30% phaseout, floor, 2027-2029 scheduled progression & 2030 sunset.
	for _, status := range []string{"single", "married_joint", "head_of_household"} {
		yr2026, err := ResolveTaxRulesYear(2026, status, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, sc := range []struct {
			magi int64
			want int64
		}{
			{50500000, 4040000},
			{55500000, 2540000},
			{62500000, 1000000},
		} {
			got, err := yr2026.EffectiveSALTCapCents(sc.magi)
			if err != nil || got != sc.want {
				t.Fatalf("Group E 2026 %s MAGI=%d: got=(%d, %v), want %d", status, sc.magi, got, err, sc.want)
			}
		}

		// 2027-2029 statutory_scheduled (+100 bps/yr independent of general inflationBps=250).
		yr2027, err := ResolveTaxRulesYear(2027, status, 250)
		if err != nil {
			t.Fatal(err)
		}
		if yr2027.SALTBasis != TaxRuleBasisStatutoryScheduled || yr2027.SALTCapCents != 4080400 || yr2027.SALTPhaseoutThresholdCents != 51005000 {
			t.Fatalf("Group E 2027 %s SALT = (basis=%q cap=%d thr=%d), want (statutory_scheduled, 4080400, 51005000)",
				status, yr2027.SALTBasis, yr2027.SALTCapCents, yr2027.SALTPhaseoutThresholdCents)
		}
		yr2029, err := ResolveTaxRulesYear(2029, status, 250)
		if err != nil {
			t.Fatal(err)
		}
		if yr2029.SALTBasis != TaxRuleBasisStatutoryScheduled || yr2029.SALTCapCents != 4162400 || yr2029.SALTPhaseoutThresholdCents != 52030200 {
			t.Fatalf("Group E 2029 %s SALT = (basis=%q cap=%d thr=%d), want (statutory_scheduled, 4162400, 52030200)",
				status, yr2029.SALTBasis, yr2029.SALTCapCents, yr2029.SALTPhaseoutThresholdCents)
		}

		// 2030+ statutory_sunset to $10,000 independent of MAGI.
		yr2030, err := ResolveTaxRulesYear(2030, status, 250)
		if err != nil {
			t.Fatal(err)
		}
		if yr2030.SALTBasis != TaxRuleBasisStatutorySunset || yr2030.SALTCapCents != 1000000 {
			t.Fatalf("Group E 2030 %s SALT = (basis=%q cap=%d), want (statutory_sunset, 1000000)", status, yr2030.SALTBasis, yr2030.SALTCapCents)
		}
		for _, magi := range []int64{0, 20000000, 100000000} {
			got, err := yr2030.EffectiveSALTCapCents(magi)
			if err != nil || got != 1000000 {
				t.Fatalf("Group E 2030 %s MAGI=%d: got=(%d, %v), want 1000000", status, magi, got, err)
			}
		}
	}
	// MFS 2026 & 2030 SALT checks.
	mfs2026, err := ResolveTaxRulesYear(2026, "married_separate", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, sc := range []struct {
		magi int64
		want int64
	}{
		{25250000, 2020000},
		{30250000, 520000},
		{37250000, 500000},
	} {
		got, err := mfs2026.EffectiveSALTCapCents(sc.magi)
		if err != nil || got != sc.want {
			t.Fatalf("Group E 2026 MFS MAGI=%d: got=(%d, %v), want %d", sc.magi, got, err, sc.want)
		}
	}
	mfs2030, err := ResolveTaxRulesYear(2030, "married_separate", 250)
	if err != nil {
		t.Fatal(err)
	}
	if mfs2030.SALTBasis != TaxRuleBasisStatutorySunset || mfs2030.SALTCapCents != 500000 {
		t.Fatalf("Group E 2030 MFS SALT = (basis=%q cap=%d), want (statutory_sunset, 500000)", mfs2030.SALTBasis, mfs2030.SALTCapCents)
	}
	if got, err := mfs2030.EffectiveSALTCapCents(0); err != nil || got != 500000 {
		t.Fatalf("Group E 2030 MFS MAGI=0: got=(%d, %v), want 500000", got, err)
	}

	// Case Group F: Unrecaptured §1250, Supplemental Withholding, and 2027 Indexing (250 bps).
	single2026, err := ResolveTaxRulesYear(2026, "single", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := single2026.Unrecaptured1250TaxCents(19177500, 10000000); err != nil || got != 2490000 {
		t.Fatalf("Group F §1250 round = (%d, %v), want 2490000", got, err)
	}
	if got, err := single2026.Unrecaptured1250TaxCents(19177503, 10000005); err != nil || got != 2490001 {
		t.Fatalf("Group F §1250 non-round = (%d, %v), want 2490001", got, err)
	}
	if got, err := single2026.SupplementalWithholdingCents(95000000, 10000001); err != nil || got != 2950000 {
		t.Fatalf("Group F supplemental withholding = (%d, %v), want 2950000", got, err)
	}

	// 2027 indexing at 250 bps.
	single2027, err := ResolveTaxRulesYear(2027, "single", 250)
	if err != nil {
		t.Fatal(err)
	}
	if single2027.BracketsBasis != TaxRuleBasisProjectedIndexed {
		t.Fatalf("2027 single BracketsBasis = %q, want %q", single2027.BracketsBasis, TaxRuleBasisProjectedIndexed)
	}
	if single2027.StandardDeductionCents != 1650300 ||
		single2027.AMTExemptionCents != 9235300 ||
		single2027.AMTPhaseoutStartCents != 51250000 ||
		single2027.AMT28BreakpointCents != 25061300 {
		t.Fatalf("Group F 2027 single indexed = (std=%d amtEx=%d amtStart=%d amt28=%d), want (1650300, 9235300, 51250000, 25061300)",
			single2027.StandardDeductionCents, single2027.AMTExemptionCents, single2027.AMTPhaseoutStartCents, single2027.AMT28BreakpointCents)
	}
	// Statutorily unindexed parameters must remain FIXED at 2026 values in 2027 and 2030.
	if single2027.NIITThresholdCents != single2026.NIITThresholdCents ||
		single2027.NIITRateBps != single2026.NIITRateBps ||
		single2027.CapitalLossCapCents != single2026.CapitalLossCapCents ||
		single2027.MortgageAcquisitionDebtLimitCents != single2026.MortgageAcquisitionDebtLimitCents ||
		single2027.Section121ExclusionCapCents != single2026.Section121ExclusionCapCents ||
		single2027.Unrecaptured1250MaxRateBps != single2026.Unrecaptured1250MaxRateBps ||
		single2027.SupplementalWithholdingThresholdCents != single2026.SupplementalWithholdingThresholdCents ||
		single2027.SupplementalWithholdingLowerRateBps != single2026.SupplementalWithholdingLowerRateBps ||
		single2027.SupplementalWithholdingUpperRateBps != single2026.SupplementalWithholdingUpperRateBps ||
		single2027.AMTPhaseoutRateBps != single2026.AMTPhaseoutRateBps ||
		single2027.AMTLowerRateBps != single2026.AMTLowerRateBps ||
		single2027.AMTUpperRateBps != single2026.AMTUpperRateBps ||
		single2027.SALTPhaseoutRateBps != single2026.SALTPhaseoutRateBps ||
		single2027.SALTPhaseoutFloorCents != single2026.SALTPhaseoutFloorCents {
		t.Fatalf("Group F 2027 single unindexed parameters drifted from 2026")
	}

	mfs2027, err := ResolveTaxRulesYear(2027, "married_separate", 250)
	if err != nil {
		t.Fatal(err)
	}
	if mfs2027.AMT28BreakpointCents != 12530600 {
		t.Fatalf("Group F 2027 MFS AMT28BreakpointCents = %d, want 12530600", mfs2027.AMT28BreakpointCents)
	}
	top35, ok := mfs2027.BracketTopCents(3500)
	if !ok || top35 != 39395900 {
		t.Fatalf("Group F 2027 MFS 35%% bracket top = (%d, %v), want (39395900, true)", top35, ok)
	}
	if mfs2027.MortgageAcquisitionDebtLimitCents != 37500000 || mfs2027.CapitalLossCapCents != 150000 || mfs2027.NIITThresholdCents != 12500000 || mfs2027.Section121ExclusionCapCents != 25000000 {
		t.Fatalf("Group F 2027 MFS unindexed caps drifted: mortgage=%d capLoss=%d niit=%d s121=%d",
			mfs2027.MortgageAcquisitionDebtLimitCents, mfs2027.CapitalLossCapCents, mfs2027.NIITThresholdCents, mfs2027.Section121ExclusionCapCents)
	}
}

func TestTaxRulesYearHelpersValidationAndOverflow(t *testing.T) {
	// DefaultMortgageAcquisitionDebtLimitCents across years.
	if limit, err := DefaultMortgageAcquisitionDebtLimitCents(2026); err != nil || limit != 75000000 {
		t.Fatalf("DefaultMortgageAcquisitionDebtLimitCents(2026) = (%d, %v), want (75000000, nil)", limit, err)
	}
	if limit, err := DefaultMortgageAcquisitionDebtLimitCents(2032); err != nil || limit != 75000000 {
		t.Fatalf("DefaultMortgageAcquisitionDebtLimitCents(2032) = (%d, %v), want (75000000, nil)", limit, err)
	}
	if _, err := DefaultMortgageAcquisitionDebtLimitCents(2025); err == nil {
		t.Fatal("expected error for DefaultMortgageAcquisitionDebtLimitCents(2025)")
	}

	yr, err := ResolveTaxRulesYear(2026, "single", 0)
	if err != nil {
		t.Fatal(err)
	}

	// OrdinaryTaxIncrementalCents exact additivity invariant.
	baseTax, err := yr.OrdinaryTaxCents(10000003)
	if err != nil {
		t.Fatal(err)
	}
	incTax, err := yr.OrdinaryTaxIncrementalCents(10000003, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	totalTax, err := yr.OrdinaryTaxCents(15000003)
	if err != nil {
		t.Fatal(err)
	}
	if baseTax+incTax != totalTax {
		t.Fatalf("OrdinaryTaxIncrementalCents additivity failed: %d + %d != %d", baseTax, incTax, totalTax)
	}
	if zeroInc, err := yr.OrdinaryTaxIncrementalCents(10000003, 0); err != nil || zeroInc != 0 {
		t.Fatalf("OrdinaryTaxIncrementalCents(base, 0) = (%d, %v), want (0, nil)", zeroInc, err)
	}

	// NextOrdinaryBracketCeilingCents boundaries.
	if ceil, ok := yr.NextOrdinaryBracketCeilingCents(0); !ok || ceil != 1240000 {
		t.Fatalf("NextOrdinaryBracketCeilingCents(0) = (%d, %v), want (1240000, true)", ceil, ok)
	}
	if ceil, ok := yr.NextOrdinaryBracketCeilingCents(1240000); !ok || ceil != 1240000 {
		t.Fatalf("NextOrdinaryBracketCeilingCents(1240000) = (%d, %v), want (1240000, true)", ceil, ok)
	}
	if ceil, ok := yr.NextOrdinaryBracketCeilingCents(1240001); !ok || ceil != 5040000 {
		t.Fatalf("NextOrdinaryBracketCeilingCents(1240001) = (%d, %v), want (5040000, true)", ceil, ok)
	}
	if ceil, ok := yr.NextOrdinaryBracketCeilingCents(64060000); !ok || ceil != 64060000 {
		t.Fatalf("NextOrdinaryBracketCeilingCents(64060000) = (%d, %v), want (64060000, true)", ceil, ok)
	}
	if _, ok := yr.NextOrdinaryBracketCeilingCents(64060001); ok {
		t.Fatal("expected NextOrdinaryBracketCeilingCents above top finite bracket to return ok=false")
	}

	// MFS 35% ceiling boundary.
	yrMFS, err := ResolveTaxRulesYear(2026, "married_separate", 0)
	if err != nil {
		t.Fatal(err)
	}
	if ceil, ok := yrMFS.NextOrdinaryBracketCeilingCents(38435000); !ok || ceil != 38435000 {
		t.Fatalf("MFS NextOrdinaryBracketCeilingCents(38435000) = (%d, %v), want (38435000, true)", ceil, ok)
	}
	if _, ok := yrMFS.NextOrdinaryBracketCeilingCents(38435001); ok {
		t.Fatal("expected MFS NextOrdinaryBracketCeilingCents(38435001) to return ok=false")
	}

	// DeductionSplitCents: deduction smaller than ordinary vs spilling into LTCG vs exceeding both.
	if ord, ltcg, err := yr.DeductionSplitCents(5000000, 2000000, 1610000); err != nil || ord != 3390000 || ltcg != 2000000 {
		t.Fatalf("DeductionSplitCents(50k, 20k, 16.1k) = (%d, %d, %v), want (3390000, 2000000, nil)", ord, ltcg, err)
	}
	if ord, ltcg, err := yr.DeductionSplitCents(1000000, 2000000, 1610000); err != nil || ord != 0 || ltcg != 1390000 {
		t.Fatalf("DeductionSplitCents(10k, 20k, 16.1k) = (%d, %d, %v), want (0, 1390000, nil)", ord, ltcg, err)
	}
	if ord, ltcg, err := yr.DeductionSplitCents(500000, 500000, 1610000); err != nil || ord != 0 || ltcg != 0 {
		t.Fatalf("DeductionSplitCents(5k, 5k, 16.1k) = (%d, %d, %v), want (0, 0, nil)", ord, ltcg, err)
	}

	// Resolution input validation.
	if _, err := ResolveTaxRulesYear(2025, "single", 0); err == nil {
		t.Fatal("expected error for calendarYear < 2026")
	}
	if _, err := ResolveTaxRulesYear(2026, "single", -1); err == nil {
		t.Fatal("expected error for negative inflationBps")
	}
	if _, err := ResolveTaxRulesYear(2026, "widow", 0); err == nil {
		t.Fatal("expected error for unsupported filingStatus")
	}

	// Negative monetary input rejection across all cent-exact methods.
	if _, err := yr.OrdinaryTaxCents(-1); err == nil {
		t.Fatal("expected error for negative ordinaryTaxableCents")
	}
	if _, err := yr.OrdinaryTaxIncrementalCents(-1, 100); err == nil {
		t.Fatal("expected error for negative baseOrdinaryTaxableCents")
	}
	if _, err := yr.OrdinaryTaxIncrementalCents(100, -1); err == nil {
		t.Fatal("expected error for negative addedOrdinaryCents")
	}
	if _, err := yr.LTCGTaxCents(-1, 100); err == nil {
		t.Fatal("expected error for negative ordinaryTaxableCents in LTCGTaxCents")
	}
	if _, err := yr.LTCGTaxCents(100, -1); err == nil {
		t.Fatal("expected error for negative ltcgTaxableCents")
	}
	if _, err := yr.NIITTaxCents(-1, 100); err == nil {
		t.Fatal("expected error for negative magiCents in NIITTaxCents")
	}
	if _, err := yr.NIITTaxCents(30000000, -1); err == nil {
		t.Fatal("expected error for negative niiCents in NIITTaxCents")
	}
	if _, err := yr.Unrecaptured1250TaxCents(-1, 100); err == nil {
		t.Fatal("expected error for negative ordinaryTaxableCents in Unrecaptured1250TaxCents")
	}
	if _, err := yr.Unrecaptured1250TaxCents(100, -1); err == nil {
		t.Fatal("expected error for negative unrecaptured1250Cents")
	}
	if _, _, _, err := yr.TentativeMinimumTaxCents(-1); err == nil {
		t.Fatal("expected error for negative amtiCents")
	}
	if _, err := yr.EffectiveSALTCapCents(-1); err == nil {
		t.Fatal("expected error for negative magiCents in EffectiveSALTCapCents")
	}
	if _, err := yr.SupplementalWithholdingCents(-1, 100); err == nil {
		t.Fatal("expected error for negative priorSupplementalCents")
	}
	if _, err := yr.SupplementalWithholdingCents(100, -1); err == nil {
		t.Fatal("expected error for negative currentSupplementalCents")
	}
	if _, _, err := yr.DeductionSplitCents(-1, 0, 0); err == nil {
		t.Fatal("expected error for negative ordinaryGrossCents")
	}
	if _, _, err := yr.DeductionSplitCents(0, -1, 0); err == nil {
		t.Fatal("expected error for negative ltcgGrossCents")
	}
	if _, _, err := yr.DeductionSplitCents(0, 0, -1); err == nil {
		t.Fatal("expected error for negative deductionCents")
	}

	// Overflow safety checks.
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
	// AMT phaseout with extreme AMTI does not overflow and phases exemption cleanly to 0.
	ex, excess, tmt, err := yr.TentativeMinimumTaxCents(math.MaxInt64)
	if err != nil || ex != 0 || excess != math.MaxInt64 || tmt <= 0 {
		t.Fatalf("TentativeMinimumTaxCents(MaxInt64) = (%d, %d, %d, %v), want clean non-overflow result", ex, excess, tmt, err)
	}
}

func TestFederalRetirementTaxRulesDelegation(t *testing.T) {
	for _, year := range []int{2026, 2027, 2029} {
		for _, status := range []string{"single", "married_joint"} {
			ret, err := ResolveFederalRetirementTaxRules(year, status, 250)
			if err != nil {
				t.Fatalf("ResolveFederalRetirementTaxRules(%d, %s): %v", year, status, err)
			}
			yr, err := ResolveTaxRulesYear(year, status, 250)
			if err != nil {
				t.Fatalf("ResolveTaxRulesYear(%d, %s): %v", year, status, err)
			}
			if ret.BracketsBasis != yr.BracketsBasis ||
				ret.StandardDeductionCents != yr.StandardDeductionCents ||
				ret.LTCGZeroBracketTopCents != yr.LTCGZeroBracketTopCents ||
				ret.LTCGFifteenBracketTopCents != yr.LTCGFifteenBracketTopCents ||
				len(ret.OrdinaryBrackets) != len(yr.OrdinaryBrackets) {
				t.Fatalf("year=%d status=%s retirement rules diverged from TaxRulesYear", year, status)
			}
			retOrd, err := ret.OrdinaryTaxCents(15000003)
			if err != nil {
				t.Fatal(err)
			}
			yrOrd, err := yr.OrdinaryTaxCents(15000003)
			if err != nil {
				t.Fatal(err)
			}
			if retOrd != yrOrd {
				t.Fatalf("year=%d status=%s OrdinaryTaxCents mismatch: ret=%d yr=%d", year, status, retOrd, yrOrd)
			}
			retLTCG, err := ret.LTCGTaxCents(4500001, 51000003)
			if err != nil {
				t.Fatal(err)
			}
			yrLTCG, err := yr.LTCGTaxCents(4500001, 51000003)
			if err != nil {
				t.Fatal(err)
			}
			if retLTCG != yrLTCG {
				t.Fatalf("year=%d status=%s LTCGTaxCents mismatch: ret=%d yr=%d", year, status, retLTCG, yrLTCG)
			}
			retTop, retOk := ret.BracketTopCents(2400)
			yrTop, yrOk := yr.BracketTopCents(2400)
			if retOk != yrOk || retTop != yrTop {
				t.Fatalf("year=%d status=%s BracketTopCents(2400) mismatch: ret=(%d,%v) yr=(%d,%v)", year, status, retTop, retOk, yrTop, yrOk)
			}
		}
	}
	// Retirement wrapper still preserves its single/married_joint filing-status contract.
	for _, unsupported := range []string{"married_separate", "head_of_household"} {
		if _, err := ResolveFederalRetirementTaxRules(2026, unsupported, 0); err == nil {
			t.Fatalf("expected ResolveFederalRetirementTaxRules to reject %q", unsupported)
		}
	}
}

func TestFederalOrdinaryTax2026CentsDelegation(t *testing.T) {
	for _, status := range []string{"single", "married_joint", "married_separate", "head_of_household"} {
		yr, err := ResolveTaxRulesYear(2026, status, 0)
		if err != nil {
			t.Fatal(err)
		}
		// Gross income = standard deduction + $400,000.03 taxable -> matches Case Group B exactly.
		gross := yr.StandardDeductionCents + 40000003
		got, err := FederalOrdinaryTax2026Cents(gross, status)
		if err != nil {
			t.Fatalf("FederalOrdinaryTax2026Cents(%d, %s): %v", gross, status, err)
		}
		want, err := yr.OrdinaryTaxCents(40000003)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("FederalOrdinaryTax2026Cents(%d, %s) = %d, want %d", gross, status, got, want)
		}
		// Gross <= standard deduction returns $0.00.
		if zero, err := FederalOrdinaryTax2026Cents(yr.StandardDeductionCents, status); err != nil || zero != 0 {
			t.Fatalf("FederalOrdinaryTax2026Cents(std, %s) = (%d, %v), want (0, nil)", status, zero, err)
		}
	}
	if _, err := FederalOrdinaryTax2026Cents(-1, "single"); err == nil {
		t.Fatal("expected error for negative income in FederalOrdinaryTax2026Cents")
	}
	if _, err := FederalOrdinaryTax2026Cents(100000, "invalid"); err == nil {
		t.Fatal("expected error for invalid filing status in FederalOrdinaryTax2026Cents")
	}
}
