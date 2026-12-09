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
