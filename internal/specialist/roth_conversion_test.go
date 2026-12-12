package specialist

import (
	"math"
	"testing"
)

func runRothCaptureFixture(t *testing.T, plan map[string]any, sourceID string, month int, months int, availByMonth []float64) *RothConversionEvaluator {
	t.Helper()
	ctx := newEvaluation(environment{})
	capture := &RothConversionCapture{
		SourceID: sourceID,
		Month:    month,
	}
	ctx.RothCapture = capture
	vPlan := fromPlain(plan)
	benefits := ctx.householdBenefits(vPlan, months)
	_ = ctx.householdIRAs(vPlan, months, benefits, nil)
	for m, avail := range availByMonth {
		capture.captureAvailableCash(m, avail)
	}
	eval, err := capture.Evaluator()
	if err != nil {
		t.Fatalf("Evaluator() failed: %v", err)
	}
	return eval
}

func TestCompareRothConversionsBenefitsAndQCDProbeParity(t *testing.T) {
	// 1. Fixed householdBenefits (401k + HSA contributions, Month 6 employee transfer)
	// tightens CashSufficient to protect the later benefit transfer.
	planContrib := map[string]any{
		"inflationRate": 0.0,
		"householdRmd": map[string]any{
			"firstCalendarYear":   2026.0,
			"filingStatus":        "single",
			"otherOrdinaryIncome": 50000.0,
			"accounts": []any{
				map[string]any{
					"id": "traditional", "ownerId": "Juniper", "birthYear": 1966.0,
					"annualReturn": 0.0, "priorDecemberBalance": 100000.0, "openingNondeductibleBasis": 0.0,
				},
			},
			"rothAccounts": []any{
				map[string]any{"id": "roth", "ownerId": "Juniper", "openingBalance": 0.0, "annualReturn": 0.0},
			},
			"seniorDeductions": map[string]any{"taxpayerBirthDates": []any{"1966-01-02"}},
			"incomeTaxFunding": map[string]any{"incomeBasis": "gross", "annualFederalWithholding": 3820.0},
		},
		"householdBenefits": map[string]any{
			"firstCalendarYear": 2026.0,
			"accounts": []any{
				map[string]any{
					"id": "work-401k", "ownerId": "Juniper", "kind": "401k", "birthDate": "1966-01-02",
					"employer": "Acme", "employment": "current", "compensation": 50000.0,
					"openingBalance": 40000.0, "annualReturn": 0.0,
					"events": []any{
						map[string]any{"year": 2026.0, "month": 1.0, "employee": 500.0, "employer": 250.0},
						map[string]any{"year": 2026.0, "month": 6.0, "employee": 1500.0, "employer": 750.0},
					},
				},
				map[string]any{
					"id": "work-hsa", "ownerId": "Juniper", "kind": "hsa", "birthDate": "1966-01-02",
					"hsaCoverage": "self", "eligibleMonths": 12.0,
					"openingBalance": 5000.0, "annualReturn": 0.0,
					"events": []any{
						map[string]any{"year": 2026.0, "month": 1.0, "employee": 400.0, "employer": 100.0},
						map[string]any{"year": 2026.0, "month": 3.0, "qualifiedWithdrawal": 100.0},
					},
				},
			},
		},
	}
	// Opening cash $3,500 -> Month 1 after -$900 benefits = $2,600; Month 3 +$100 = $2,700; Month 6 -$1,500 = $1,200.
	availTight := []float64{3500, 2600, 2600, 2700, 2700, 2700, 1200, 1200, 1200, 1200, 1200, 1200, 1200}
	evalContrib := runRothCaptureFixture(t, planContrib, "traditional", 1, 12, availTight)
	if !evalContrib.NeedsCashReplayVerification() {
		t.Fatal("expected NeedsCashReplayVerification() == true when householdBenefits is present")
	}
	// $10,000.04 -> 12% tax rounds to $1,200.00 (leaves $0.00 in Month 6); $10,000.05 -> $1,200.01 (short by $0.01 in Month 6).
	if pOK := evalContrib.Probe(1000004); !pOK.CashSufficient || pOK.ConversionTax != 1200.00 {
		t.Fatalf("expected $10,000.04 to be cash-sufficient with $1,200.00 tax, got %+v", pOK)
	}
	if pShort := evalContrib.Probe(1000005); pShort.CashSufficient || pShort.ConversionTax != 1200.01 {
		t.Fatalf("expected $10,000.05 to fail cash sufficiency with $1,200.01 tax, got %+v", pShort)
	}

	// 2. Taxable former 401(k) RMD in Month 12 stacks into Probe OrdinaryTaxableBase.
	plan401kRMD := map[string]any{
		"inflationRate": 0.0,
		"householdRmd": map[string]any{
			"firstCalendarYear":   2026.0,
			"filingStatus":        "single",
			"otherOrdinaryIncome": 50000.0,
			"accounts": []any{
				map[string]any{
					"id": "traditional", "ownerId": "Juniper", "birthYear": 1951.0,
					"annualReturn": 0.0, "priorDecemberBalance": 123000.0, "openingNondeductibleBasis": 0.0,
				},
			},
			"rothAccounts": []any{
				map[string]any{"id": "roth", "ownerId": "Juniper", "openingBalance": 0.0, "annualReturn": 0.0},
			},
			"seniorDeductions": map[string]any{"taxpayerBirthDates": []any{"1951-01-02"}},
			"incomeTaxFunding": map[string]any{"incomeBasis": "gross", "annualFederalWithholding": 0.0},
		},
		"householdBenefits": map[string]any{
			"firstCalendarYear": 2026.0,
			"accounts": []any{
				map[string]any{
					"id": "former-401k", "ownerId": "Juniper", "kind": "401k", "birthDate": "1951-01-02",
					"employer": "OldCo", "employment": "former",
					"openingBalance": 246000.0, "annualReturn": 0.0,
				},
			},
		},
	}
	availRich := make([]float64, 13)
	for i := range availRich {
		availRich[i] = 25000
	}
	evalRMD := runRothCaptureFixture(t, plan401kRMD, "traditional", 1, 12, availRich)
	// $50k + $5k IRA RMD + $10k 401(k) RMD - $24,150 deductions = $40,850.00 baseline ordinary taxable.
	p0 := evalRMD.Probe(0)
	if math.Abs(p0.OrdinaryTaxableBase-40850.0) > 1e-6 {
		t.Fatalf("expected baseline OrdinaryTaxableBase 40850.00, got %.6f", p0.OrdinaryTaxableBase)
	}
	// +$9,550.00 fills exact 12% ceiling $50,400.00.
	pCap := evalRMD.Probe(955000)
	if math.Abs(pCap.OrdinaryTaxableBase-50400.0) > 1e-6 {
		t.Fatalf("expected $9,550.00 probe OrdinaryTaxableBase 50400.00, got %.6f", pCap.OrdinaryTaxableBase)
	}

	// 3. Fixed decision-year QCD reduces baseline taxable RMD & IRMAA MAGI, and preserves RMD-first blocking.
	planQCD := map[string]any{
		"inflationRate": 0.0,
		"householdRmd": map[string]any{
			"firstCalendarYear":   2026.0,
			"filingStatus":        "single",
			"otherOrdinaryIncome": 95000.0,
			"accounts": []any{
				map[string]any{
					"id": "traditional", "ownerId": "Juniper", "birthYear": 1951.0,
					"annualReturn": 0.0, "priorDecemberBalance": 246000.0, "openingNondeductibleBasis": 0.0,
				},
			},
			"rothAccounts": []any{
				map[string]any{"id": "roth", "ownerId": "Juniper", "openingBalance": 0.0, "annualReturn": 0.0},
			},
			"qualifiedCharitableDistributions": []any{
				map[string]any{
					"id": "qcd-1", "sourceId": "traditional", "ownerId": "Juniper",
					"ownerBirthDate": "1951-01-02", "recipient": "Example Charity",
					"date": "2026-01-01", "amount": 6000.0,
				},
			},
			"medicareSurcharges": map[string]any{
				"futureTable": "freeze_2027",
				"people": []any{
					map[string]any{
						"personId": "Juniper",
						"partB":    map[string]any{"startMonth": "2026-01", "endMonth": "2028-12"},
						"partD":    map[string]any{"startMonth": "2026-01", "endMonth": "2028-12"},
					},
				},
				"historicalIncome": []any{
					map[string]any{"incomeYear": 2024.0, "filingStatus": "single", "magi": 95000.0},
					map[string]any{"incomeYear": 2025.0, "filingStatus": "single", "magi": 95000.0},
				},
			},
			"seniorDeductions": map[string]any{"taxpayerBirthDates": []any{"1951-01-02"}},
			"incomeTaxFunding": map[string]any{"incomeBasis": "gross", "annualFederalWithholding": 0.0},
		},
	}
	evalQCD := runRothCaptureFixture(t, planQCD, "traditional", 1, 36, availRich)
	if evalQCD.RMDBlocked() {
		t.Fatal("expected non-deferred Jan 1 RMD + QCD to not be RMD-blocked")
	}
	// $246k - $6k QCD - $4k remaining RMD = $236k available to convert.
	if evalQCD.MaxSourceCents() != 23600000 {
		t.Fatalf("expected MaxSourceCents 23600000, got %d", evalQCD.MaxSourceCents())
	}
	pQCD0 := evalQCD.Probe(0)
	// $95k + $4k taxable RMD = $99k MAGI; senior ded = $18,150 + ($6,000 - 0.06*$24,000) = $22,710 -> taxable = $76,290.
	if pQCD0.IRMAAMAGI != 99000.0 || math.Abs(pQCD0.OrdinaryTaxableBase-76290.0) > 1e-6 {
		t.Fatalf("unexpected QCD baseline probe: %+v", pQCD0)
	}

	// Partial QCD with deferFirstRmd=true leaves $4,000 unpaid RMD obligation -> RMDBlocked() == true.
	planDeferPartial := map[string]any{
		"inflationRate": 0.0,
		"householdRmd": map[string]any{
			"firstCalendarYear":   2026.0,
			"filingStatus":        "single",
			"otherOrdinaryIncome": 55000.0,
			"accounts": []any{
				map[string]any{
					"id": "traditional", "ownerId": "Juniper", "birthYear": 1953.0, "deferFirstRmd": true,
					"annualReturn": 0.0, "priorDecemberBalance": 265000.0, "openingNondeductibleBasis": 0.0,
				},
			},
			"rothAccounts": []any{
				map[string]any{"id": "roth", "ownerId": "Juniper", "openingBalance": 0.0, "annualReturn": 0.0},
			},
			"qualifiedCharitableDistributions": []any{
				map[string]any{
					"id": "qcd-partial", "sourceId": "traditional", "ownerId": "Juniper",
					"ownerBirthDate": "1953-01-02", "recipient": "Example Charity",
					"date": "2026-01-15", "amount": 6000.0,
				},
			},
			"seniorDeductions": map[string]any{"taxpayerBirthDates": []any{"1953-01-02"}},
			"incomeTaxFunding": map[string]any{"incomeBasis": "gross", "annualFederalWithholding": 0.0},
		},
	}
	evalDeferPartial := runRothCaptureFixture(t, planDeferPartial, "traditional", 1, 12, availRich)
	if !evalDeferPartial.RMDBlocked() || evalDeferPartial.MaxSourceCents() != 0 {
		t.Fatalf("expected partial QCD on deferred RMD to stay RMD-blocked, got blocked=%v maxSource=%d", evalDeferPartial.RMDBlocked(), evalDeferPartial.MaxSourceCents())
	}
}

func runRothCaptureWithTaxContext(
	t *testing.T,
	status string,
	otherOrdinaryDollars float64,
	sourceBalanceDollars float64,
	hasPref bool,
	prefCents int64,
	hasNII bool,
	niiCents int64,
) *RothConversionEvaluator {
	t.Helper()
	plan := map[string]any{
		"inflationRate": 0.0,
		"householdRmd": map[string]any{
			"firstCalendarYear":   2026.0,
			"filingStatus":        status,
			"otherOrdinaryIncome": otherOrdinaryDollars,
			"accounts": []any{
				map[string]any{
					"id": "traditional", "ownerId": "Juniper", "birthYear": 1970.0,
					"annualReturn": 0.0, "priorDecemberBalance": sourceBalanceDollars, "openingNondeductibleBasis": 0.0,
				},
			},
			"rothAccounts": []any{
				map[string]any{"id": "roth", "ownerId": "Juniper", "openingBalance": 0.0, "annualReturn": 0.0},
			},
			"incomeTaxFunding": map[string]any{"incomeBasis": "gross", "annualFederalWithholding": 0.0},
		},
	}
	ctx := newEvaluation(environment{})
	capture := &RothConversionCapture{
		SourceID:                 "traditional",
		Month:                    1,
		HasPreferentialIncome:    hasPref,
		PreferentialIncomeCents:  prefCents,
		HasNetInvestmentIncome:   hasNII,
		NetInvestmentIncomeCents: niiCents,
	}
	ctx.RothCapture = capture
	vPlan := fromPlain(plan)
	_ = ctx.householdIRAs(vPlan, 12, nil, nil)
	for m := 0; m <= 12; m++ {
		capture.captureAvailableCash(m, 500000.0)
	}
	eval, err := capture.Evaluator()
	if err != nil {
		t.Fatalf("Evaluator(%s) failed: %v", status, err)
	}
	return eval
}

func TestRothConversionAndHouseholdRMDCentParityWithTaxRulesYear(t *testing.T) {
	// Case Group A: ordinaryTaxable=$150,000.03, ltcgTaxable=$200,000.05, magi=$400,000.08, nii=$200,000.05.
	groupA := []struct {
		status       string
		wantOrdinary int64
		wantLTCG     int64
		wantNIIT     int64
	}{
		{"single", 2859801, 3000001, 760000},
		{"married_joint", 2242401, 3000001, 570000},
		{"married_separate", 2859801, 3215751, 760000},
		{"head_of_household", 2678701, 3000001, 760000},
	}
	for _, tc := range groupA {
		rules, err := ResolveTaxRulesYear(2026, tc.status, 0)
		if err != nil {
			t.Fatalf("ResolveTaxRulesYear(2026, %s): %v", tc.status, err)
		}
		stdDollars := float64(rules.StandardDeductionCents) / 100

		// 1. annualOrdinaryTaxModel matches TaxRulesYear.OrdinaryTaxCents on Case Group A.
		grossA := float64(15000003)/100 + stdDollars
		modelA := annualOrdinaryTaxModel{
			status:        tc.status,
			grossOrdinary: grossA,
			ordinary:      grossA - stdDollars,
			rules:         rules,
		}
		if gotCents := dollarsToCents(modelA.federalTax(0)); gotCents != tc.wantOrdinary {
			t.Fatalf("Group A %s annualOrdinaryTaxModel = %d, want %d", tc.status, gotCents, tc.wantOrdinary)
		}

		// 2. RothConversionEvaluator stacked LTCG matches Case Group A exactly,
		// and NIIT matches TaxRulesYear.NIITTaxCents for the exact captured MAGI.
		evalA := runRothCaptureWithTaxContext(t, tc.status, grossA, 500000.0, true, 20000005, true, 20000005)
		p0 := evalA.Probe(0)
		if p0.PreferentialTaxCents != tc.wantLTCG {
			t.Fatalf("Group A %s RothConversionEvaluator LTCG = %d, want %d", tc.status, p0.PreferentialTaxCents, tc.wantLTCG)
		}
		wantNIITForCapturedMAGI, err := rules.NIITTaxCents(p0.NIITMAGICents, 20000005)
		if err != nil {
			t.Fatal(err)
		}
		if p0.NIITTaxCents != wantNIITForCapturedMAGI {
			t.Fatalf("Group A %s RothConversionEvaluator NIIT(magi=%d) = %d, want %d", tc.status, p0.NIITMAGICents, p0.NIITTaxCents, wantNIITForCapturedMAGI)
		}

		// 3. Exact MAGI=$400,000.08 ($200,000.03 ordinary + $200,000.05 LTCG) matches Case Group A NIIT.
		evalMAGI := runRothCaptureWithTaxContext(t, tc.status, 200000.03, 500000.0, true, 20000005, true, 20000005)
		pMagi := evalMAGI.Probe(0)
		if pMagi.NIITMAGICents != 40000008 || pMagi.NIITTaxCents != tc.wantNIIT {
			t.Fatalf("Group A %s exact MAGI probe = (magi=%d, niit=%d), want (40000008, %d)", tc.status, pMagi.NIITMAGICents, pMagi.NIITTaxCents, tc.wantNIIT)
		}

		// 4. Transitional tlh_tax.go thin wrapper matches TaxRulesYear on Case Group A.
		params, err := LoadFederalTLHTaxParams2026(tc.status)
		if err != nil {
			t.Fatalf("LoadFederalTLHTaxParams2026(%s): %v", tc.status, err)
		}
		if got := ComputeProgressiveOrdinaryTaxCents(15000003, params.OrdinaryBrackets); got != tc.wantOrdinary {
			t.Fatalf("tlh_tax Group A %s ordinary = %d, want %d", tc.status, got, tc.wantOrdinary)
		}
		if got := ComputeStackedLTCGTaxCents(15000003, 20000005, params.LTCG0TopCents, params.LTCG15TopCents); got != tc.wantLTCG {
			t.Fatalf("tlh_tax Group A %s LTCG = %d, want %d", tc.status, got, tc.wantLTCG)
		}
		if got := ComputeNIITCents(40000008, 20000005, params.NIITThresholdCents, params.NIITRateBps); got != tc.wantNIIT {
			t.Fatalf("tlh_tax Group A %s NIIT = %d, want %d", tc.status, got, tc.wantNIIT)
		}
	}

	// Case Group B: MFS 35%->37% divergence vs Single (2026), ordinaryTaxable=$400,000.03.
	groupB := []struct {
		status           string
		wantOrdinary     int64
		topFiniteCeiling float64
	}{
		{"single", 10876926, 640600.00},
		{"married_joint", 8119601, 768700.00},
		{"married_separate", 10908226, 384350.00},
		{"head_of_household", 10696101, 640600.00},
	}
	var singleConvCents, mfsConvCents int64
	for _, tc := range groupB {
		rules, err := ResolveTaxRulesYear(2026, tc.status, 0)
		if err != nil {
			t.Fatal(err)
		}
		stdDollars := float64(rules.StandardDeductionCents) / 100

		// Baseline ordinary = stdDed ($0 taxable), convert $400,000.03 -> exact Group B ordinary tax.
		evalB := runRothCaptureWithTaxContext(t, tc.status, stdDollars, 500000.0, false, 0, false, 0)
		pB := evalB.Probe(40000003)
		gotConvCents := dollarsToCents(pB.ConversionTax)
		if gotConvCents != tc.wantOrdinary {
			t.Fatalf("Group B %s RothConversionEvaluator ConversionTax = %d, want %d", tc.status, gotConvCents, tc.wantOrdinary)
		}
		if tc.status == "single" {
			singleConvCents = gotConvCents
		}
		if tc.status == "married_separate" {
			mfsConvCents = gotConvCents
		}

		// householdIRAs annualOrdinaryTaxModel agrees with RothConversionEvaluator to the cent.
		if gotModelCents := dollarsToCents(evalB.capture.taxModel.federalTax(400000.03)); gotModelCents != tc.wantOrdinary {
			t.Fatalf("Group B %s householdIRAs annualOrdinaryTaxModel = %d, want %d", tc.status, gotModelCents, tc.wantOrdinary)
		}

		// OrdinaryBracketCeiling delegates to NextOrdinaryBracketCeilingCents across all four statuses.
		if ceil, ok := evalB.OrdinaryBracketCeiling(tc.topFiniteCeiling); !ok || ceil != tc.topFiniteCeiling {
			t.Fatalf("Group B %s OrdinaryBracketCeiling(%.2f) = (%.2f, %v), want (%.2f, true)", tc.status, tc.topFiniteCeiling, ceil, ok, tc.topFiniteCeiling)
		}
		if _, ok := evalB.OrdinaryBracketCeiling(tc.topFiniteCeiling + 0.01); ok {
			t.Fatalf("Group B %s OrdinaryBracketCeiling(%.2f) = true, want false", tc.status, tc.topFiniteCeiling+0.01)
		}

		// Transitional tlh_tax.go thin wrapper agrees on Case Group B (no private bracket halving).
		params, err := LoadFederalTLHTaxParams2026(tc.status)
		if err != nil {
			t.Fatal(err)
		}
		if got := ComputeProgressiveOrdinaryTaxCents(40000003, params.OrdinaryBrackets); got != tc.wantOrdinary {
			t.Fatalf("tlh_tax Group B %s ordinary = %d, want %d", tc.status, got, tc.wantOrdinary)
		}
	}
	if mfsConvCents-singleConvCents != 31300 {
		t.Fatalf("Group B MFS - single conversion tax divergence = %d cents, want 31300 (+$313.00)", mfsConvCents-singleConvCents)
	}

	// Case Group C: 3-band stacked LTCG (0%/15%/20%), ordinaryTaxable=$45,000.01, ltcgTaxable=$510,000.03.
	groupC := []struct {
		status   string
		wantLTCG int64
	}{
		{"single", 7630751},
		{"married_joint", 6841501},
		{"married_separate", 8824001},
		{"head_of_household", 7332001},
	}
	for _, tc := range groupC {
		rules, err := ResolveTaxRulesYear(2026, tc.status, 0)
		if err != nil {
			t.Fatal(err)
		}
		grossC := float64(4500001)/100 + float64(rules.StandardDeductionCents)/100
		evalC := runRothCaptureWithTaxContext(t, tc.status, grossC, 500000.0, true, 51000003, false, 0)
		pC := evalC.Probe(0)
		if pC.PreferentialTaxCents != tc.wantLTCG {
			t.Fatalf("Group C %s RothConversionEvaluator LTCG = %d, want %d", tc.status, pC.PreferentialTaxCents, tc.wantLTCG)
		}
		params, err := LoadFederalTLHTaxParams2026(tc.status)
		if err != nil {
			t.Fatal(err)
		}
		if got := ComputeStackedLTCGTaxCents(4500001, 51000003, params.LTCG0TopCents, params.LTCG15TopCents); got != tc.wantLTCG {
			t.Fatalf("tlh_tax Group C %s LTCG = %d, want %d", tc.status, got, tc.wantLTCG)
		}
	}
}
