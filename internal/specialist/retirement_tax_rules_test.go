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
		std2026 := number(get(federal_tax_STANDARD_DEDUCTION_2026, tc.status))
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
			}
			wantLegacyCents := int64(math.Round(quotedCents(model.federalTax(ctx, 0)) * 100))
			if got.TotalTaxCents != wantLegacyCents {
				t.Fatalf("household_rmd.go parity mismatch status=%s eligible=%d inc=%d: got=%d want=%d",
					tc.status, eligible, incCents, got.TotalTaxCents, wantLegacyCents)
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
