package specialist

import (
	"math"
	"testing"
)

func TestHealthcareBridgeStatutoryHelpers(t *testing.T) {
	// Regional 2025 HHS FPL guidelines (governing 2026 coverage).
	if got := MarketplacePovertyLineCents("CA", 1); got != 1565000 {
		t.Fatalf("CA size 1 FPL = %d, want 1565000", got)
	}
	if got := MarketplacePovertyLineCents("AK", 2); got != 2643000 {
		t.Fatalf("AK size 2 FPL = %d, want 2643000", got)
	}
	if got := MarketplacePovertyLineCents("HI", 1); got != 1799000 {
		t.Fatalf("HI size 1 FPL = %d, want 1799000", got)
	}
	if got := MarketplacePovertyLineCents("HI", 2); got != 2432000 {
		t.Fatalf("HI size 2 FPL = %d, want 2432000", got)
	}

	// Verify all 301 integer FPL percentages [100..400] match marketplaceContributionRate.
	fpl := MarketplacePovertyLineCents("CA", 1)
	for pct := 100; pct <= 400; pct++ {
		magi := (fpl * int64(pct)) / 100
		gotWhole, gotBps, ok := MarketplaceContributionRateBps(magi, fpl)
		if !ok || gotWhole != pct {
			t.Fatalf("pct=%d: got whole=%d ok=%v", pct, gotWhole, ok)
		}
		wantRate := marketplaceContributionRate(float64(pct))
		wantBps := int(math.Round(number(wantRate) * 10000))
		if gotBps != wantBps {
			t.Fatalf("pct=%d: gotBps=%d wantBps=%d", pct, gotBps, wantBps)
		}
	}

	// Exact 1-cent boundaries: <100%, 100%, 132.9999% vs 133%, 400% vs 400%+$0.01.
	if whole, bps, ok := MarketplaceContributionRateBps(1564999, fpl); ok || whole != 99 || bps != 0 {
		t.Fatalf("$15,649.99: got whole=%d bps=%d ok=%v", whole, bps, ok)
	}
	if whole, bps, ok := MarketplaceContributionRateBps(1565000, fpl); !ok || whole != 100 || bps != 210 {
		t.Fatalf("$15,650.00: got whole=%d bps=%d ok=%v", whole, bps, ok)
	}
	if whole, bps, ok := MarketplaceContributionRateBps(2081449, fpl); !ok || whole != 132 || bps != 210 {
		t.Fatalf("$20,814.49: got whole=%d bps=%d ok=%v", whole, bps, ok)
	}
	if whole, bps, ok := MarketplaceContributionRateBps(2081450, fpl); !ok || whole != 133 || bps != 314 {
		t.Fatalf("$20,814.50: got whole=%d bps=%d ok=%v", whole, bps, ok)
	}
	if whole, bps, ok := MarketplaceContributionRateBps(6260000, fpl); !ok || whole != 400 || bps != 996 {
		t.Fatalf("$62,600.00: got whole=%d bps=%d ok=%v", whole, bps, ok)
	}
	if whole, bps, ok := MarketplaceContributionRateBps(6260001, fpl); ok || whole != 400 || bps != 0 {
		t.Fatalf("$62,600.01: got whole=%d bps=%d ok=%v", whole, bps, ok)
	}

	// Installments sum exactly to annualCents and match household_rmd.go installment().
	for _, annual := range []int64{0, 1, 100, 623496, 1052971, 4500000, 6260000} {
		var sum int64
		for m := 1; m <= 12; m++ {
			got := InstallmentCents(annual, m)
			want := int64(math.Round(installment(float64(annual)/100, m) * 100))
			if got != want {
				t.Fatalf("annual=%d month=%d: got %d want %d", annual, m, got, want)
			}
			sum += got
		}
		if sum != annual {
			t.Fatalf("annual=%d: sum=%d", annual, sum)
		}
	}

	// 2026 Federal ordinary income tax parity against independent derivations.
	taxCases := []struct {
		income int64
		status string
		want   int64
	}{
		{0, "single", 0},
		{1610000, "single", 0},
		{4500000, "single", 322000},
		{6260000, "single", 533200},
		{6260001, "single", 533200},
		{6260100, "single", 533212},
		{7000000, "single", 657000},
		{10000000, "single", 1317000},
		{10572000, "married_joint", 832640},
	}
	for _, tc := range taxCases {
		got, err := FederalOrdinaryTax2026Cents(tc.income, tc.status)
		if err != nil {
			t.Fatalf("FederalOrdinaryTax2026Cents(%d, %s): %v", tc.income, tc.status, err)
		}
		if got != tc.want {
			t.Fatalf("FederalOrdinaryTax2026Cents(%d, %s) = %d, want %d", tc.income, tc.status, got, tc.want)
		}
	}
}

func TestLegacyHealthcareCalculatorOptimalStrategyAgreement(t *testing.T) {
	baseInput := func() map[string]any {
		return map[string]any{
			"annualOutOfPocketMedical": 2000.0,
			"assumeSubsidyExtension":   false,
			"cobraAvailable":           false,
			"currentAge":               60.0,
			"currentHSABalance":        0.0,
			"hasExistingHSA":           false,
			"householdSize":            1.0,
			"hsaCoverageType":          "individual",
			"hsaInvestmentReturn":      0.07,
			"includeRothConversions":   false,
			"marginalTaxRate":          0.24,
			"medicalInflationRate":     0.05,
			"medicareEligibilityAge":   65.0,
			"planToContributeToHSA":    false,
			"projectedMAGI":            62600.0,
			"retirementAge":            60.0,
			"state":                    "CA",
			"tobaccoUser":              false,
		}
	}

	cases := []struct {
		name   string
		mutate func(m map[string]any)
	}{
		{
			name:   "ca_62600_aca_only",
			mutate: func(m map[string]any) {},
		},
		{
			name: "ca_62600_with_cobra_18m",
			mutate: func(m map[string]any) {
				m["cobraAvailable"] = true
				m["cobraMonthlyPremium"] = 800.0
				m["cobraMonthsRemaining"] = 18.0
			},
		},
		{
			name: "ca_62600_with_cobra_and_hsa",
			mutate: func(m map[string]any) {
				m["cobraAvailable"] = true
				m["cobraMonthlyPremium"] = 800.0
				m["cobraMonthsRemaining"] = 18.0
				m["planToContributeToHSA"] = true
				m["hsaAnnualContribution"] = 4300.0
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := baseInput()
			tc.mutate(in)
			raw, err := Calculate("healthcare-calculator", in)
			if err != nil {
				t.Fatalf("Calculate(healthcare-calculator): %v", err)
			}
			res, ok := raw.(map[string]any)
			if !ok {
				t.Fatalf("unexpected result type %T", raw)
			}
			summary := res["summary"].(map[string]any)
			optimal := summary["optimalStrategy"].(string)
			strategies := res["strategies"].([]any)
			if len(strategies) == 0 {
				t.Fatal("expected at least one strategy")
			}
			recCount := 0
			var recName string
			var recNet, minNet float64
			for i, s := range strategies {
				sm := s.(map[string]any)
				net := sm["netCost"].(float64)
				if i == 0 || net < minNet {
					minNet = net
				}
				if sm["isRecommended"].(bool) {
					recCount++
					recName = sm["name"].(string)
					recNet = net
				}
			}
			if recCount != 1 {
				t.Fatalf("expected exactly 1 recommended strategy, got %d (strategies=%+v)", recCount, strategies)
			}
			if optimal != recName {
				t.Fatalf("summary.optimalStrategy = %q disagrees with isRecommended strategy %q", optimal, recName)
			}
			if recNet != minNet {
				t.Fatalf("recommended strategy %q has netCost=%.2f, want min netCost=%.2f", recName, recNet, minNet)
			}
		})
	}
}
