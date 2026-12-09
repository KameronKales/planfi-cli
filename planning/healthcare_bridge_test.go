package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func hbMustParseUSD(t *testing.T, amount string) planning.USD {
	t.Helper()
	u, err := planning.ParseUSD(amount)
	if err != nil {
		t.Fatalf("ParseUSD(%q): %v", amount, err)
	}
	return u
}

func hbAssertUSD(t *testing.T, label string, got planning.USD, want string) {
	t.Helper()
	if got.String() != want {
		t.Fatalf("%s = %s, want %s", label, got.String(), want)
	}
}

func hbAssertIntPtr(t *testing.T, label string, got *int, want int) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %d", label, want)
	}
	if *got != want {
		t.Fatalf("%s = %d, want %d", label, *got, want)
	}
}

func loadCanonicalHealthcareBridgeRequest(t *testing.T) planning.HealthcareBridgeRequest {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "examples", "compare-healthcare-bridge.json"))
	if err != nil {
		t.Fatalf("read canonical fixture: %v", err)
	}
	var req planning.HealthcareBridgeRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatalf("unmarshal canonical fixture: %v", err)
	}
	return req
}

func TestCompareHealthcareBridgeAC1ForecastParityAndCliff(t *testing.T) {
	ctx := context.Background()

	// Load examples/marketplace-household.json, remove the $1.00 conversion, and run planning.Forecast.
	rawPlan, err := os.ReadFile(filepath.Join("..", "examples", "marketplace-household.json"))
	if err != nil {
		t.Fatalf("read marketplace-household.json: %v", err)
	}
	var wrapped struct {
		Plan   planning.Plan `json:"plan"`
		Months int           `json:"months"`
	}
	if err := json.Unmarshal(rawPlan, &wrapped); err != nil {
		t.Fatalf("unmarshal marketplace-household.json: %v", err)
	}
	wrapped.Plan.HouseholdRMD.Conversions = nil
	forecastRows, err := planning.Forecast(ctx, wrapped.Plan, 12)
	if err != nil {
		t.Fatalf("Forecast baseline: %v", err)
	}
	dec := forecastRows[12]
	if dec.MarketplacePremiums == nil || dec.MarketplacePremiums.Annual == nil {
		t.Fatalf("expected December marketplacePremiums.annual in Forecast output")
	}

	// Run CompareHealthcareBridge on Case F1.
	req := planning.HealthcareBridgeRequest{
		CoverageStartMonth: "2026-01",
		MedicareStartMonth: "2027-01",
		State:              "CA",
		HouseholdSize:      new(1),
		FilingStatus:       "single",
		OrdinaryIncome:     new(hbMustParseUSD(t, "62600.00")),
		Marketplace: &planning.HealthcareBridgeMarketplace{
			MonthlyEnrollmentPremium: hbMustParseUSD(t, "1221.30"),
			MonthlyBenchmarkPremium:  hbMustParseUSD(t, "1221.30"),
			Eligibility:              "eligible_federal_coverage",
		},
		CashFlow: &planning.HealthcareBridgeCashFlow{
			OpeningCash:         hbMustParseUSD(t, "100000.00"),
			AnnualOtherSpending: hbMustParseUSD(t, "62600.00"),
		},
		MagiDeltas: []planning.USD{hbMustParseUSD(t, "1.00")},
	}
	res, err := planning.CompareHealthcareBridge(ctx, req)
	if err != nil {
		t.Fatalf("CompareHealthcareBridge F1: %v", err)
	}
	if res.Status != "complete" {
		t.Fatalf("status = %q, want complete", res.Status)
	}
	if res.BridgeMonths != 12 {
		t.Fatalf("bridgeMonths = %d, want 12", res.BridgeMonths)
	}
	if len(res.Strategies) != 1 || res.Strategies[0].Kind != "aca_immediate" {
		t.Fatalf("strategies = %+v, want single aca_immediate", res.Strategies)
	}
	if res.Comparison != nil {
		t.Fatalf("comparison = %+v, want nil when cobra omitted", res.Comparison)
	}

	aca := res.Strategies[0]
	if aca.Years[0].RuleBasis != "enacted_2026" {
		t.Fatalf("ruleBasis = %q, want enacted_2026", aca.Years[0].RuleBasis)
	}
	hbAssertIntPtr(t, "2026 applicablePercentageBps", aca.Years[0].ApplicablePercentageBps, 996)
	hbAssertUSD(t, "totalAcaFederalCredit", aca.TotalAcaFederalCredit, "8420.64")
	hbAssertUSD(t, "totalAcaNetPremium", aca.TotalAcaNetPremium, "6234.96")
	hbAssertUSD(t, "totalFederalIncomeTax", aca.TotalFederalIncomeTax, "5332.00")
	hbAssertUSD(t, "endingCash", aca.CashSummary.EndingCash, "88433.04")

	// Exact penny parity with planning.Forecast.
	if aca.TotalAcaFederalCredit != dec.MarketplacePremiums.Annual.FederalCredit {
		t.Fatalf("credit mismatch vs Forecast: bridge=%s forecast=%s", aca.TotalAcaFederalCredit, dec.MarketplacePremiums.Annual.FederalCredit)
	}
	if aca.TotalAcaNetPremium != dec.MarketplacePremiums.Annual.NetPremium {
		t.Fatalf("netPremium mismatch vs Forecast: bridge=%s forecast=%s", aca.TotalAcaNetPremium, dec.MarketplacePremiums.Annual.NetPremium)
	}
	if aca.TotalFederalIncomeTax != dec.MarketplacePremiums.Annual.FederalIncomeTax {
		t.Fatalf("federalIncomeTax mismatch vs Forecast: bridge=%s forecast=%s", aca.TotalFederalIncomeTax, dec.MarketplacePremiums.Annual.FederalIncomeTax)
	}
	if aca.CashSummary.EndingCash != dec.Cash {
		t.Fatalf("endingCash mismatch vs Forecast: bridge=%s forecast=%s", aca.CashSummary.EndingCash, dec.Cash)
	}

	// Cliff summary & +$1.00 sensitivity point.
	sens := res.MagiSensitivity
	if sens == nil || sens.Cliff400Fpl == nil {
		t.Fatalf("expected magiSensitivity.cliff400Fpl")
	}
	hbAssertUSD(t, "cliffSubsidyLoss", sens.Cliff400Fpl.CliffSubsidyLoss, "8420.64")
	hbAssertUSD(t, "cliff headroom", sens.Cliff400Fpl.HeadroomFromBaseline, "0.00")
	if len(sens.Points) != 1 {
		t.Fatalf("points len = %d, want 1", len(sens.Points))
	}
	pt := sens.Points[0]
	hbAssertUSD(t, "+$1 credit", pt.AcaFederalCredit, "0.00")
	hbAssertUSD(t, "+$1 net", pt.AcaNetPremium, "14655.60")
	hbAssertUSD(t, "+$1 tax", pt.FederalIncomeTax, "5332.12")
	hbAssertUSD(t, "+$1 deltaAcaNet", pt.DeltaAcaNetPremium, "8420.64")
	if !pt.Crosses400FplCliff || pt.ApplicablePercentageBps != nil {
		t.Fatalf("+$1 cliff point = %+v, want crosses400FplCliff=true and nil applicablePercentageBps", pt)
	}
}

func TestCompareHealthcareBridgeAC2AndAC3MultiYearCobraAndSensitivity(t *testing.T) {
	ctx := context.Background()
	req := loadCanonicalHealthcareBridgeRequest(t)

	res, err := planning.CompareHealthcareBridge(ctx, req)
	if err != nil {
		t.Fatalf("CompareHealthcareBridge AC2: %v", err)
	}
	if res.Status != "complete" {
		t.Fatalf("status = %q, want complete", res.Status)
	}
	wantAssumptions := []string{
		"no_advance_ptc_credits",
		"federal_standard_deduction_only",
		"cobra_premium_quoted_verbatim",
		"future_rules_frozen_2026",
	}
	if !reflect.DeepEqual(res.Assumptions, wantAssumptions) {
		t.Fatalf("assumptions = %v, want %v", res.Assumptions, wantAssumptions)
	}
	if len(res.Strategies) != 2 || res.Strategies[0].Kind != "aca_immediate" || res.Strategies[1].Kind != "cobra_first" {
		t.Fatalf("unexpected strategies: %+v", res.Strategies)
	}

	aca, cobra := res.Strategies[0], res.Strategies[1]
	if aca.Years[0].RuleBasis != "enacted_2026" || aca.Years[1].RuleBasis != "frozen_2026_schedule" {
		t.Fatalf("unexpected ruleBasis: %q / %q", aca.Years[0].RuleBasis, aca.Years[1].RuleBasis)
	}
	hbAssertUSD(t, "aca totalGross", aca.TotalAcaGrossPremium, "29311.20")
	hbAssertUSD(t, "aca totalCredit", aca.TotalAcaFederalCredit, "20707.20")
	hbAssertUSD(t, "aca totalNet", aca.TotalNetPremium, "8604.00")
	hbAssertUSD(t, "aca totalCombined", aca.TotalHealthcareAndTax, "15044.00")
	hbAssertUSD(t, "aca endingCash", aca.CashSummary.EndingCash, "9956.00")
	hbAssertUSD(t, "aca lowestCash", aca.CashSummary.LowestCash, "4043.70")
	if aca.CashSummary.LowestCashMonth != "2027-11" || !aca.CashSummary.Sufficient {
		t.Fatalf("aca cashSummary = %+v", aca.CashSummary)
	}

	hbAssertUSD(t, "cobra 2026 cobraPremium", cobra.Years[0].CobraPremium, "9600.00")
	hbAssertUSD(t, "cobra 2027 cobraPremium", cobra.Years[1].CobraPremium, "4800.00")
	hbAssertUSD(t, "cobra 2027 acaGross", cobra.Years[1].AcaGrossPremium, "7327.80")
	hbAssertUSD(t, "cobra 2027 acaCredit", cobra.Years[1].AcaFederalCredit, "5176.80")
	hbAssertUSD(t, "cobra 2027 acaNet", cobra.Years[1].AcaNetPremium, "2151.00")
	hbAssertUSD(t, "cobra totalGross", cobra.TotalGrossPremium, "21727.80")
	hbAssertUSD(t, "cobra totalNet", cobra.TotalNetPremium, "16551.00")
	hbAssertUSD(t, "cobra totalCombined", cobra.TotalHealthcareAndTax, "22991.00")
	hbAssertUSD(t, "cobra endingCash", cobra.CashSummary.EndingCash, "2009.00")
	hbAssertUSD(t, "cobra lowestCash", cobra.CashSummary.LowestCash, "1273.50")
	if cobra.CashSummary.LowestCashMonth != "2027-11" {
		t.Fatalf("cobra lowestCashMonth = %q, want 2027-11", cobra.CashSummary.LowestCashMonth)
	}

	foundSplitWarning := false
	for _, w := range res.Warnings {
		if w.Code == "split_year_full_year_magi" && w.Strategy == "cobra_first" && w.Year != nil && *w.Year == 2027 {
			foundSplitWarning = true
		}
	}
	if !foundSplitWarning {
		t.Fatalf("expected split_year_full_year_magi warning on cobra_first 2027, got %+v", res.Warnings)
	}

	if res.Comparison == nil || res.Comparison.LowerNetPremiumStrategy != "aca_immediate" {
		t.Fatalf("comparison = %+v, want aca_immediate", res.Comparison)
	}
	hbAssertUSD(t, "netPremiumSavings", res.Comparison.NetPremiumSavings, "7947.00")
	hbAssertUSD(t, "cobraFirstMinusAca", res.Comparison.CobraFirstMinusAca, "7947.00")

	// AC3: 7-tier FPL thresholds and exact MAGI sensitivity points.
	sens := res.MagiSensitivity
	if len(sens.FplThresholds) != 7 {
		t.Fatalf("fplThresholds len = %d, want 7", len(sens.FplThresholds))
	}
	wantTiers := []struct {
		pct      int
		thresh   string
		rateBps  int
		headroom string
		status   string
	}{
		{100, "15650.00", 210, "-29350.00", "below_baseline"},
		{133, "20814.50", 314, "-24185.50", "below_baseline"},
		{150, "23475.00", 419, "-21525.00", "below_baseline"},
		{200, "31300.00", 660, "-13700.00", "below_baseline"},
		{250, "39125.00", 844, "-5875.00", "below_baseline"},
		{300, "46950.00", 996, "1950.00", "above_baseline"},
		{400, "62600.00", 996, "17600.00", "above_baseline"},
	}
	for i, wt := range wantTiers {
		got := sens.FplThresholds[i]
		if got.FplPercent != wt.pct || got.MagiThreshold.String() != wt.thresh || got.ApplicablePercentageBps != wt.rateBps ||
			got.HeadroomFromBaseline.String() != wt.headroom || got.Status != wt.status {
			t.Fatalf("tier[%d] = %+v, want %+v", i, got, wt)
		}
	}

	if len(sens.Points) != 5 {
		t.Fatalf("points len = %d, want 5", len(sens.Points))
	}
	// -$5,000
	p0 := sens.Points[0]
	hbAssertUSD(t, "p0 deltaMagi", p0.DeltaMagi, "-5000.00")
	hbAssertUSD(t, "p0 dTotal", p0.DeltaTotalCost, "-1466.00")
	if p0.MarginalFederalTaxRateBps != 1200 || p0.MarginalAcaSurtaxRateBps != 1732 || p0.MarginalCombinedRateBps != 2932 {
		t.Fatalf("p0 marginal bps = %d/%d/%d, want 1200/1732/2932", p0.MarginalFederalTaxRateBps, p0.MarginalAcaSurtaxRateBps, p0.MarginalCombinedRateBps)
	}
	// +$1,000
	p1 := sens.Points[1]
	hbAssertUSD(t, "p1 dTotal", p1.DeltaTotalCost, "303.00")
	if p1.MarginalFederalTaxRateBps != 1200 || p1.MarginalAcaSurtaxRateBps != 1830 || p1.MarginalCombinedRateBps != 3030 {
		t.Fatalf("p1 marginal bps = %d/%d/%d, want 1200/1830/3030", p1.MarginalFederalTaxRateBps, p1.MarginalAcaSurtaxRateBps, p1.MarginalCombinedRateBps)
	}
	// +$5,000
	p2 := sens.Points[2]
	hbAssertUSD(t, "p2 dTotal", p2.DeltaTotalCost, "1278.00")
	if p2.MarginalFederalTaxRateBps != 1200 || p2.MarginalAcaSurtaxRateBps != 1356 || p2.MarginalCombinedRateBps != 2556 {
		t.Fatalf("p2 marginal bps = %d/%d/%d, want 1200/1356/2556", p2.MarginalFederalTaxRateBps, p2.MarginalAcaSurtaxRateBps, p2.MarginalCombinedRateBps)
	}
	// +$17,600.00
	p3 := sens.Points[3]
	hbAssertUSD(t, "p3 dTax", p3.DeltaFederalIncomeTax, "2112.00")
	hbAssertUSD(t, "p3 dNet", p3.DeltaAcaNetPremium, "1932.96")
	if p3.Crosses400FplCliff {
		t.Fatalf("p3 should not cross 400%% FPL cliff")
	}
	// +$17,600.01
	p4 := sens.Points[4]
	hbAssertUSD(t, "p4 dTax", p4.DeltaFederalIncomeTax, "2112.00")
	hbAssertUSD(t, "p4 dNet", p4.DeltaAcaNetPremium, "10353.60")
	hbAssertUSD(t, "p4 dTotal", p4.DeltaTotalCost, "12465.60")
	if !p4.Crosses400FplCliff {
		t.Fatalf("p4 should cross 400%% FPL cliff")
	}

	// Default omitted magiDeltas -> [+$1,000, +$5,000, +$10,000].
	reqDefaultDeltas := req
	reqDefaultDeltas.MagiDeltas = nil
	resDefault, err := planning.CompareHealthcareBridge(ctx, reqDefaultDeltas)
	if err != nil {
		t.Fatalf("default magiDeltas: %v", err)
	}
	if len(resDefault.MagiSensitivity.Points) != 3 ||
		resDefault.MagiSensitivity.Points[0].DeltaMagi.String() != "1000.00" ||
		resDefault.MagiSensitivity.Points[1].DeltaMagi.String() != "5000.00" ||
		resDefault.MagiSensitivity.Points[2].DeltaMagi.String() != "10000.00" {
		t.Fatalf("unexpected default magiDeltas points: %+v", resDefault.MagiSensitivity.Points)
	}

	// Adjacent decision flip at $70,000 ordinary income (> 400% FPL).
	reqFlip := req
	reqFlip.OrdinaryIncome = new(hbMustParseUSD(t, "70000.00"))
	resFlip, err := planning.CompareHealthcareBridge(ctx, reqFlip)
	if err != nil {
		t.Fatalf("CompareHealthcareBridge AC2 flip: %v", err)
	}
	if resFlip.Comparison.LowerNetPremiumStrategy != "cobra_first" {
		t.Fatalf("flip strategy = %q, want cobra_first", resFlip.Comparison.LowerNetPremiumStrategy)
	}
	hbAssertUSD(t, "flip savings", resFlip.Comparison.NetPremiumSavings, "7583.40")
	hbAssertUSD(t, "flip cobraFirstMinusAca", resFlip.Comparison.CobraFirstMinusAca, "-7583.40")
	hbAssertUSD(t, "flip aca totalTax", resFlip.Strategies[0].TotalFederalIncomeTax, "13140.00")
	hbAssertUSD(t, "flip cobra totalTax", resFlip.Strategies[1].TotalFederalIncomeTax, "13140.00")
}

func TestCompareHealthcareBridgeAC4PerYearOverridesAndInflationInvariant(t *testing.T) {
	ctx := context.Background()
	req := loadCanonicalHealthcareBridgeRequest(t)
	req.Marketplace.AnnualPremiumInflationBps = 500
	req.AnnualIncome = []planning.HealthcareBridgeAnnualIncome{
		{Year: 2026, OrdinaryIncome: hbMustParseUSD(t, "100000.00")},
		{Year: 2027, OrdinaryIncome: hbMustParseUSD(t, "45000.00")},
	}
	res, err := planning.CompareHealthcareBridge(ctx, req)
	if err != nil {
		t.Fatalf("CompareHealthcareBridge AC4: %v", err)
	}
	aca, cobra := res.Strategies[0], res.Strategies[1]
	hbAssertUSD(t, "2026 fedTax", aca.Years[0].FederalIncomeTax, "13170.00")
	hbAssertUSD(t, "aca 2027 gross", aca.Years[1].AcaGrossPremium, "15388.44")
	hbAssertUSD(t, "aca 2027 credit", aca.Years[1].AcaFederalCredit, "11086.44")
	hbAssertUSD(t, "aca 2027 net invariant", aca.Years[1].AcaNetPremium, "4302.00")
	hbAssertUSD(t, "cobra 2027 6m gross", cobra.Years[1].AcaGrossPremium, "7694.22")
	hbAssertUSD(t, "cobra 2027 6m credit", cobra.Years[1].AcaFederalCredit, "5543.22")
	hbAssertUSD(t, "cobra 2027 6m net invariant", cobra.Years[1].AcaNetPremium, "2151.00")
	if res.Comparison.LowerNetPremiumStrategy != "cobra_first" {
		t.Fatalf("AC4 winner = %q, want cobra_first", res.Comparison.LowerNetPremiumStrategy)
	}
	hbAssertUSD(t, "AC4 savings", res.Comparison.NetPremiumSavings, "2406.60")
}

func TestCompareHealthcareBridgeAC5RegionalBoundariesAndCash(t *testing.T) {
	ctx := context.Background()

	// F5(a): AK MFJ size 2 at $105,720.00 vs $105,720.01.
	akReq := planning.HealthcareBridgeRequest{
		CoverageStartMonth: "2026-01",
		MedicareStartMonth: "2027-01",
		State:              "AK",
		HouseholdSize:      new(2),
		FilingStatus:       "married_joint",
		OrdinaryIncome:     new(hbMustParseUSD(t, "105720.00")),
		Marketplace: &planning.HealthcareBridgeMarketplace{
			MonthlyEnrollmentPremium: hbMustParseUSD(t, "2400.00"),
			MonthlyBenchmarkPremium:  hbMustParseUSD(t, "2600.00"),
			Eligibility:              "eligible_federal_coverage",
		},
		MagiDeltas: []planning.USD{hbMustParseUSD(t, "0.01")},
	}
	akRes, err := planning.CompareHealthcareBridge(ctx, akReq)
	if err != nil {
		t.Fatalf("F5(a): %v", err)
	}
	hbAssertUSD(t, "AK credit at 400%", akRes.Strategies[0].TotalAcaFederalCredit, "20670.29")
	hbAssertUSD(t, "AK net at 400%", akRes.Strategies[0].TotalAcaNetPremium, "8129.71")
	hbAssertUSD(t, "AK MFJ fedTax", akRes.Strategies[0].TotalFederalIncomeTax, "8326.40")
	hbAssertUSD(t, "AK +$0.01 credit", akRes.MagiSensitivity.Points[0].AcaFederalCredit, "0.00")
	hbAssertUSD(t, "AK +$0.01 net", akRes.MagiSensitivity.Points[0].AcaNetPremium, "28800.00")
	if !akRes.MagiSensitivity.Points[0].Crosses400FplCliff {
		t.Fatalf("expected AK +$0.01 to cross 400%% FPL cliff")
	}

	// F5(b): Single CA $20,814.49 vs $20,814.50 (133% step).
	stepReq := planning.HealthcareBridgeRequest{
		CoverageStartMonth: "2026-01",
		MedicareStartMonth: "2027-01",
		State:              "CA",
		HouseholdSize:      new(1),
		FilingStatus:       "single",
		OrdinaryIncome:     new(hbMustParseUSD(t, "20814.49")),
		Marketplace: &planning.HealthcareBridgeMarketplace{
			MonthlyEnrollmentPremium: hbMustParseUSD(t, "1221.30"),
			MonthlyBenchmarkPremium:  hbMustParseUSD(t, "1221.30"),
			Eligibility:              "eligible_federal_coverage",
		},
		MagiDeltas: []planning.USD{hbMustParseUSD(t, "0.01")},
	}
	stepRes, err := planning.CompareHealthcareBridge(ctx, stepReq)
	if err != nil {
		t.Fatalf("F5(b): %v", err)
	}
	hbAssertIntPtr(t, "$20,814.49 bps", stepRes.Strategies[0].Years[0].ApplicablePercentageBps, 210)
	hbAssertUSD(t, "$20,814.49 net", stepRes.Strategies[0].TotalAcaNetPremium, "437.10")
	hbAssertIntPtr(t, "$20,814.50 bps", stepRes.MagiSensitivity.Points[0].ApplicablePercentageBps, 314)
	hbAssertUSD(t, "$20,814.50 net", stepRes.MagiSensitivity.Points[0].AcaNetPremium, "653.58")

	// F5(c): Single CA $15,649.99 vs $15,650.00 (100% floor).
	floorReq := stepReq
	floorReq.OrdinaryIncome = new(hbMustParseUSD(t, "15649.99"))
	floorRes, err := planning.CompareHealthcareBridge(ctx, floorReq)
	if err != nil {
		t.Fatalf("F5(c): %v", err)
	}
	hbAssertUSD(t, "$15,649.99 credit", floorRes.Strategies[0].TotalAcaFederalCredit, "0.00")
	hbAssertUSD(t, "$15,649.99 net", floorRes.Strategies[0].TotalAcaNetPremium, "14655.60")
	foundBelow100 := false
	for _, w := range floorRes.Warnings {
		if w.Code == "below_100_fpl_no_federal_credit" {
			foundBelow100 = true
		}
	}
	if !foundBelow100 {
		t.Fatalf("expected below_100_fpl_no_federal_credit warning, got %+v", floorRes.Warnings)
	}
	ptFloor := floorRes.MagiSensitivity.Points[0]
	hbAssertUSD(t, "$15,650.00 credit", ptFloor.AcaFederalCredit, "14326.95")
	hbAssertUSD(t, "$15,650.00 net", ptFloor.AcaNetPremium, "328.65")
	if !ptFloor.Crosses100FplFloor || ptFloor.Below100FplIneligible {
		t.Fatalf("unexpected 100%% floor crossing flags: %+v", ptFloor)
	}

	// F5(d): Enrollment $500 < SLCSP $1,221.30 at $62,600 -> credit capped at $6,000, net $0.
	capReq := stepReq
	capReq.OrdinaryIncome = new(hbMustParseUSD(t, "62600.00"))
	capReq.Marketplace = &planning.HealthcareBridgeMarketplace{
		MonthlyEnrollmentPremium: hbMustParseUSD(t, "500.00"),
		MonthlyBenchmarkPremium:  hbMustParseUSD(t, "1221.30"),
		Eligibility:              "eligible_federal_coverage",
	}
	capRes, err := planning.CompareHealthcareBridge(ctx, capReq)
	if err != nil {
		t.Fatalf("F5(d): %v", err)
	}
	hbAssertUSD(t, "capped credit", capRes.Strategies[0].TotalAcaFederalCredit, "6000.00")
	hbAssertUSD(t, "capped net", capRes.Strategies[0].TotalAcaNetPremium, "0.00")

	// no_federal_credit
	noCredReq := capReq
	noCredReq.Marketplace = &planning.HealthcareBridgeMarketplace{
		MonthlyEnrollmentPremium: hbMustParseUSD(t, "1221.30"),
		MonthlyBenchmarkPremium:  hbMustParseUSD(t, "1221.30"),
		Eligibility:              "no_federal_credit",
	}
	noCredReq.MagiDeltas = []planning.USD{hbMustParseUSD(t, "1000.00")}
	noCredRes, err := planning.CompareHealthcareBridge(ctx, noCredReq)
	if err != nil {
		t.Fatalf("no_federal_credit: %v", err)
	}
	if noCredRes.MagiSensitivity.Cliff400Fpl != nil {
		t.Fatalf("expected nil cliff400Fpl for no_federal_credit")
	}
	if noCredRes.Strategies[0].Years[0].ApplicablePercentageBps != nil {
		t.Fatalf("expected nil applicablePercentageBps for no_federal_credit")
	}
	hbAssertUSD(t, "no_federal_credit credit", noCredRes.Strategies[0].TotalAcaFederalCredit, "0.00")
	if noCredRes.MagiSensitivity.Points[0].MarginalAcaSurtaxRateBps != 0 {
		t.Fatalf("marginalAcaSurtaxRateBps = %d, want 0", noCredRes.MagiSensitivity.Points[0].MarginalAcaSurtaxRateBps)
	}

	// F6(a): Mid-year cash dip ($12,000 opening cash).
	dipReq := planning.HealthcareBridgeRequest{
		CoverageStartMonth: "2026-01",
		MedicareStartMonth: "2027-01",
		State:              "CA",
		HouseholdSize:      new(1),
		FilingStatus:       "single",
		OrdinaryIncome:     new(hbMustParseUSD(t, "62600.00")),
		Marketplace: &planning.HealthcareBridgeMarketplace{
			MonthlyEnrollmentPremium: hbMustParseUSD(t, "1221.30"),
			MonthlyBenchmarkPremium:  hbMustParseUSD(t, "1221.30"),
			Eligibility:              "eligible_federal_coverage",
		},
		CashFlow: &planning.HealthcareBridgeCashFlow{
			OpeningCash:         hbMustParseUSD(t, "12000.00"),
			AnnualOtherSpending: hbMustParseUSD(t, "62600.00"),
		},
	}
	dipRes, err := planning.CompareHealthcareBridge(ctx, dipReq)
	if err != nil {
		t.Fatalf("F6(a): %v", err)
	}
	cs := dipRes.Strategies[0].CashSummary
	hbAssertUSD(t, "F6a endingCash", cs.EndingCash, "433.04")
	hbAssertUSD(t, "F6a lowestCash", cs.LowestCash, "-1434.30")
	hbAssertUSD(t, "F6a maxShortfall", cs.MaxShortfall, "1434.30")
	if cs.LowestCashMonth != "2026-11" || cs.Sufficient {
		t.Fatalf("F6a cashSummary = %+v", cs)
	}

	// F6(b): 6-month partial year (2026-01..2026-07) + COBRA 18m truncated to 6m.
	partReq := dipReq
	partReq.MedicareStartMonth = "2026-07"
	partReq.Cobra = &planning.HealthcareBridgeCobra{
		MonthlyPremium: hbMustParseUSD(t, "800.00"),
		Months:         18,
	}
	partReq.CashFlow = &planning.HealthcareBridgeCashFlow{
		OpeningCash:         hbMustParseUSD(t, "10000.00"),
		AnnualOtherSpending: hbMustParseUSD(t, "62600.00"),
	}
	partRes, err := planning.CompareHealthcareBridge(ctx, partReq)
	if err != nil {
		t.Fatalf("F6(b): %v", err)
	}
	acaPart, cobraPart := partRes.Strategies[0], partRes.Strategies[1]
	hbAssertUSD(t, "F6b 6m credit", acaPart.TotalAcaFederalCredit, "4210.32")
	hbAssertUSD(t, "F6b 6m net", acaPart.TotalAcaNetPremium, "3117.48")
	hbAssertUSD(t, "F6b 6m cobra", cobraPart.TotalCobraPremium, "4800.00")
	if cobraPart.CobraMonths != 6 || cobraPart.AcaMonths != 0 {
		t.Fatalf("F6b cobra months = %d/%d, want 6/0", cobraPart.CobraMonths, cobraPart.AcaMonths)
	}
	hbAssertUSD(t, "F6b endingCash", acaPart.CashSummary.EndingCash, "2672.20")
	hbAssertUSD(t, "F6b unsettledCredit", acaPart.CashSummary.UnsettledFinalYearCredit, "4210.32")
	hbAssertUSD(t, "F6b unsettledTax", acaPart.CashSummary.UnsettledFinalYearFederalTax, "5332.00")
	warnCodes := map[string]bool{}
	for _, w := range partRes.Warnings {
		warnCodes[w.Code] = true
	}
	if !warnCodes["cobra_truncated_at_medicare"] || !warnCodes["partial_year_full_year_magi_and_tax"] {
		t.Fatalf("F6b missing expected warnings, got %+v", partRes.Warnings)
	}
}

func TestCompareHealthcareBridgeAC6StatusesAndValidationPointers(t *testing.T) {
	ctx := context.Background()
	base := loadCanonicalHealthcareBridgeRequest(t)

	// insufficient_input: 24m bridge with futureRulesPolicy omitted.
	insuffReq := base
	insuffReq.FutureRulesPolicy = ""
	insuffRes, err := planning.CompareHealthcareBridge(ctx, insuffReq)
	if err != nil {
		t.Fatalf("insufficient_input err: %v", err)
	}
	if insuffRes.Status != "insufficient_input" || len(insuffRes.Strategies) != 0 || insuffRes.Comparison != nil || insuffRes.MagiSensitivity != nil {
		t.Fatalf("unexpected insufficient_input result: %+v", insuffRes)
	}
	if len(insuffRes.Issues) != 1 || insuffRes.Issues[0].Code != "missing_future_rules_policy" || insuffRes.Issues[0].Pointer != "/futureRulesPolicy" {
		t.Fatalf("unexpected insufficient_input issues: %+v", insuffRes.Issues)
	}

	// unsupported: pre-2026 coverageStartMonth.
	pre2026 := base
	pre2026.CoverageStartMonth = "2025-01"
	pre2026.SensitivityYear = new(2025)
	resPre, err := planning.CompareHealthcareBridge(ctx, pre2026)
	if err != nil {
		t.Fatalf("pre2026 err: %v", err)
	}
	if resPre.Status != "unsupported" || len(resPre.Issues) != 1 || resPre.Issues[0].Code != "unsupported_tax_year" || resPre.Issues[0].Pointer != "/coverageStartMonth" {
		t.Fatalf("unexpected pre2026 result: %+v", resPre)
	}

	// unsupported: married_separate.
	mfs := base
	mfs.FilingStatus = "married_separate"
	resMFS, err := planning.CompareHealthcareBridge(ctx, mfs)
	if err != nil {
		t.Fatalf("mfs err: %v", err)
	}
	if resMFS.Status != "unsupported" || len(resMFS.Issues) != 1 || resMFS.Issues[0].Code != "unsupported_filing_status" || resMFS.Issues[0].Pointer != "/filingStatus" {
		t.Fatalf("unexpected mfs result: %+v", resMFS)
	}

	// unsupported: requiredTreatments returns all issues with indexed pointers.
	reqTreat := base
	reqTreat.RequiredTreatments = []string{"enhanced_arpa_ira_subsidies", "state_aca_subsidy"}
	resTreat, err := planning.CompareHealthcareBridge(ctx, reqTreat)
	if err != nil {
		t.Fatalf("requiredTreatments err: %v", err)
	}
	if resTreat.Status != "unsupported" || len(resTreat.Issues) != 2 ||
		resTreat.Issues[0].Code != "enhanced_arpa_ira_subsidies" || resTreat.Issues[0].Pointer != "/requiredTreatments/0" ||
		resTreat.Issues[1].Code != "state_aca_subsidy" || resTreat.Issues[1].Pointer != "/requiredTreatments/1" {
		t.Fatalf("unexpected requiredTreatments result: %+v", resTreat)
	}

	// Validation errors with exact RFC 6901 pointers.
	invalidCases := []struct {
		name    string
		mutate  func(r *planning.HealthcareBridgeRequest)
		pointer string
	}{
		{"invalid state", func(r *planning.HealthcareBridgeRequest) { r.State = "PR" }, "/state"},
		{"medicare <= start", func(r *planning.HealthcareBridgeRequest) { r.MedicareStartMonth = "2026-01" }, "/medicareStartMonth"},
		{"cobra months 0", func(r *planning.HealthcareBridgeRequest) { r.Cobra.Months = 0 }, "/cobra/months"},
		{"zero magi delta", func(r *planning.HealthcareBridgeRequest) { r.MagiDeltas = []planning.USD{hbMustParseUSD(t, "0.00")} }, "/magiDeltas/0"},
		{"negative income delta", func(r *planning.HealthcareBridgeRequest) {
			r.MagiDeltas = []planning.USD{hbMustParseUSD(t, "-50000.00")}
		}, "/magiDeltas/0"},
		{"mfj householdSize 1", func(r *planning.HealthcareBridgeRequest) { r.FilingStatus = "married_joint"; r.HouseholdSize = new(1) }, "/householdSize"},
		{"unknown treatment", func(r *planning.HealthcareBridgeRequest) { r.RequiredTreatments = []string{"unknown_rule"} }, "/requiredTreatments/0"},
		{"scenario on standalone", func(r *planning.HealthcareBridgeRequest) { r.Scenario = "retire" }, "/scenario"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			r := loadCanonicalHealthcareBridgeRequest(t)
			tc.mutate(&r)
			_, err := planning.CompareHealthcareBridge(ctx, r)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			ptr, ok := planning.InputPointer(err)
			if !ok || ptr != tc.pointer {
				t.Fatalf("pointer = %q (ok=%v), want %q (err=%v)", ptr, ok, tc.pointer, err)
			}
		})
	}

	// Unknown JSON field rejected at exact pointer.
	var decoded planning.HealthcareBridgeRequest
	if err := json.Unmarshal([]byte(`{"coverageStartMonth":"2026-01","unknownKey":true}`), &decoded); err == nil {
		t.Fatalf("expected error on unknown JSON field")
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/unknownKey" {
		t.Fatalf("unknown field pointer = %q (ok=%v), want /unknownKey", ptr, ok)
	}
}

func TestHouseholdCompareHealthcareBridgeSavedScenarioAndLinkedCash(t *testing.T) {
	ctx := context.Background()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	// Save examples/marketplace-household.json (without conversion) as a scenario.
	rawPlan, err := os.ReadFile(filepath.Join("..", "examples", "marketplace-household.json"))
	if err != nil {
		t.Fatalf("read marketplace-household.json: %v", err)
	}
	var wrapped struct {
		Plan planning.Plan `json:"plan"`
	}
	if err := json.Unmarshal(rawPlan, &wrapped); err != nil {
		t.Fatalf("unmarshal plan: %v", err)
	}
	wrapped.Plan.HouseholdRMD.Conversions = nil

	info, err := h.CreateScenario(ctx, "marketplace", wrapped.Plan)
	if err != nil {
		t.Fatalf("CreateScenario: %v", err)
	}

	// Run solely from saved scenario -> reproduces Case F1.
	res, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{
		Scenario:   "marketplace",
		MagiDeltas: []planning.USD{hbMustParseUSD(t, "1.00")},
	})
	if err != nil {
		t.Fatalf("Household.CompareHealthcareBridge: %v", err)
	}
	if res.Status != "complete" {
		t.Fatalf("status = %q, want complete", res.Status)
	}
	hbAssertUSD(t, "saved credit", res.Strategies[0].TotalAcaFederalCredit, "8420.64")
	hbAssertUSD(t, "saved endingCash", res.Strategies[0].CashSummary.EndingCash, "88433.04")

	// Link Budget opening cash ($12,000.00) and verify linked cash flows into cashSummary -> F6(a) cash dip!
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", hbMustParseUSD(t, "12000.00"), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
		Scenario: info.Scenario,
		Revision: info.Revision,
		Action:   planning.LinkBudgetCash,
		Month:    "opening",
	}); err != nil {
		t.Fatalf("UseBudgetCash: %v", err)
	}
	linkedRes, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{
		Scenario: "marketplace",
		Cobra: &planning.HealthcareBridgeCobra{
			MonthlyPremium: hbMustParseUSD(t, "800.00"),
			Months:         12,
		},
	})
	if err != nil {
		t.Fatalf("linked Household.CompareHealthcareBridge: %v", err)
	}
	hbAssertUSD(t, "linked openingCash", linkedRes.Strategies[0].CashSummary.OpeningCash, "12000.00")
	hbAssertUSD(t, "linked lowestCash", linkedRes.Strategies[0].CashSummary.LowestCash, "-1434.30")
	if linkedRes.Strategies[0].CashSummary.Sufficient {
		t.Fatalf("expected linked cash dip to report sufficient=false")
	}
	if linkedRes.Comparison == nil || linkedRes.Comparison.LowerNetPremiumStrategy != "aca_immediate" {
		t.Fatalf("expected inline cobra override on saved scenario to compare strategies, got %+v", linkedRes.Comparison)
	}

	// Missing scenario returns ErrNotFound.
	_, err = h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{Scenario: "does-not-exist"})
	if !errors.Is(err, household.ErrNotFound) {
		t.Fatalf("missing scenario err = %v, want ErrNotFound", err)
	}

	// Saved scenario without householdRmd.marketplaceCoverage rejected at /scenario when marketplace omitted.
	plainPlan := wrapped.Plan
	plainPlan.HouseholdRMD = nil
	if _, err := h.CreateScenario(ctx, "plain", plainPlan); err != nil {
		t.Fatalf("CreateScenario plain: %v", err)
	}
	_, err = h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{Scenario: "plain"})
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("plain scenario err = %v, want ErrInvalidInput", err)
	}
	if ptr, ok := planning.InputPointer(err); !ok || ptr != "/scenario" {
		t.Fatalf("plain scenario pointer = %q (ok=%v), want /scenario", ptr, ok)
	}
}

func TestHouseholdCompareHealthcareBridgeSavedScenarioMAGIParity(t *testing.T) {
	ctx := context.Background()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	rawPlan, err := os.ReadFile(filepath.Join("..", "examples", "marketplace-household.json"))
	if err != nil {
		t.Fatalf("read marketplace-household.json: %v", err)
	}
	var wrapped struct {
		Plan planning.Plan `json:"plan"`
	}
	if err := json.Unmarshal(rawPlan, &wrapped); err != nil {
		t.Fatalf("unmarshal plan: %v", err)
	}

	// 1. Saved examples/marketplace-household.json WITH its $1.00 Roth conversion intact
	// must match planning.Forecast to the exact cent (crossing 400% FPL cliff -> $0.00 credit).
	if _, err := h.CreateScenario(ctx, "marketplace-with-conv", wrapped.Plan); err != nil {
		t.Fatalf("CreateScenario: %v", err)
	}
	rows, err := planning.Forecast(ctx, wrapped.Plan, 12)
	if err != nil {
		t.Fatalf("Forecast: %v", err)
	}
	annual := rows[12].MarketplacePremiums.Annual
	res, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{
		Scenario: "marketplace-with-conv",
	})
	if err != nil {
		t.Fatalf("CompareHealthcareBridge: %v", err)
	}
	if res.Status != "complete" {
		t.Fatalf("status = %q, want complete (issues=%+v)", res.Status, res.Issues)
	}
	s := res.Strategies[0]
	hbAssertUSD(t, "conv MAGI", s.Years[0].Magi, annual.MAGI.String())
	hbAssertUSD(t, "conv credit", s.TotalAcaFederalCredit, annual.FederalCredit.String())
	hbAssertUSD(t, "conv net premium", s.TotalAcaNetPremium, annual.NetPremium.String())
	hbAssertUSD(t, "conv federal tax", s.TotalFederalIncomeTax, annual.FederalIncomeTax.String())
	hbAssertUSD(t, "conv ending cash", s.CashSummary.EndingCash, rows[12].Cash.String())
	hbAssertUSD(t, "conv ending cash literal", s.CashSummary.EndingCash, "80012.28")

	// 2. Saved scenario with Social Security + tax-exempt interest + $1.00 conversion
	// must match planning.Forecast MAGI ($45,101.00) and federal ACA credit to the exact cent.
	ssPlan := wrapped.Plan
	age65 := 65.0
	ssPlan.Age = &age65
	ssPlan.RetirementAge = &age65
	ssRMD := *wrapped.Plan.HouseholdRMD
	ssRMD.OtherOrdinaryIncome = hbMustParseUSD(t, "21000.00")
	ssFunding := *wrapped.Plan.HouseholdRMD.IncomeTaxFunding
	ssFunding.SocialSecurityTax = &planning.SocialSecurityTaxElection{
		AnnualTaxExemptInterest: hbMustParseUSD(t, "100.00"),
	}
	ssRMD.IncomeTaxFunding = &ssFunding
	ssPlan.HouseholdRMD = &ssRMD
	ssPlan.SocialSecurity = []planning.SocialSecurity{{
		StartAge:      65,
		MonthlyAmount: hbMustParseUSD(t, "2000.00"),
	}}
	if _, err := h.CreateScenario(ctx, "marketplace-ss-exempt", ssPlan); err != nil {
		t.Fatalf("CreateScenario ss: %v", err)
	}
	ssRows, err := planning.Forecast(ctx, ssPlan, 12)
	if err != nil {
		t.Fatalf("Forecast ss: %v", err)
	}
	ssAnnual := ssRows[12].MarketplacePremiums.Annual
	ssRes, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{
		Scenario: "marketplace-ss-exempt",
	})
	if err != nil {
		t.Fatalf("CompareHealthcareBridge ss: %v", err)
	}
	if ssRes.Status != "complete" {
		t.Fatalf("ss status = %q, want complete (issues=%+v)", ssRes.Status, ssRes.Issues)
	}
	hbAssertUSD(t, "ss+exempt MAGI", ssRes.Strategies[0].Years[0].Magi, "45101.00")
	hbAssertUSD(t, "ss+exempt MAGI parity", ssRes.Strategies[0].Years[0].Magi, ssAnnual.MAGI.String())
	hbAssertUSD(t, "ss+exempt credit parity", ssRes.Strategies[0].TotalAcaFederalCredit, ssAnnual.FederalCredit.String())

	// 3. Fail closed (status: "unsupported") on unmodeled saved-scenario MAGI drivers.
	t.Run("unsupported_rmd_during_bridge", func(t *testing.T) {
		p := wrapped.Plan
		rmdCopy := *wrapped.Plan.HouseholdRMD
		rmdCopy.Conversions = nil
		accts := append([]planning.HouseholdIRA(nil), wrapped.Plan.HouseholdRMD.Accounts...)
		accts[0].BirthYear = 1953 // age 73 in 2026 -> active RMD
		rmdCopy.Accounts = accts
		p.HouseholdRMD = &rmdCopy
		if _, err := h.CreateScenario(ctx, "marketplace-rmd-73", p); err != nil {
			t.Fatalf("CreateScenario: %v", err)
		}
		got, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{Scenario: "marketplace-rmd-73"})
		if err != nil {
			t.Fatalf("CompareHealthcareBridge: %v", err)
		}
		if got.Status != "unsupported" || len(got.Issues) == 0 || got.Issues[0].Code != "scenario_rmd_during_bridge" || got.Issues[0].Pointer != "/scenario" {
			t.Fatalf("got status=%q issues=%+v, want unsupported scenario_rmd_during_bridge at /scenario", got.Status, got.Issues)
		}
	})

	t.Run("unsupported_survivor_social_security", func(t *testing.T) {
		p := wrapped.Plan
		rmdCopy := *wrapped.Plan.HouseholdRMD
		fundingCopy := *wrapped.Plan.HouseholdRMD.IncomeTaxFunding
		fundingCopy.SocialSecurityTax = &planning.SocialSecurityTaxElection{}
		rmdCopy.IncomeTaxFunding = &fundingCopy
		p.HouseholdRMD = &rmdCopy
		p.Earners = []planning.Earner{{Age: 62}, {Age: 62}}
		p.LifeEvents = []planning.LifeEvent{{
			Type:        "earner_death",
			EarnerIndex: 0,
			Year:        0,
			Parameters: &planning.LifeEventParameters{
				SSSurvivorElection: &planning.SurvivorElection{
					EarnerIndex:        1,
					MonthlyEntitlement: hbMustParseUSD(t, "2000.00"),
					StartAge:           62,
				},
			},
		}}
		if _, err := h.CreateScenario(ctx, "marketplace-survivor", p); err != nil {
			t.Fatalf("CreateScenario: %v", err)
		}
		got, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{Scenario: "marketplace-survivor"})
		if err != nil {
			t.Fatalf("CompareHealthcareBridge: %v", err)
		}
		if got.Status != "unsupported" || len(got.Issues) == 0 || got.Issues[0].Code != "scenario_survivor_social_security" {
			t.Fatalf("got status=%q issues=%+v, want unsupported scenario_survivor_social_security", got.Status, got.Issues)
		}
	})

	t.Run("unsupported_nondeductible_basis_with_conversion", func(t *testing.T) {
		p := wrapped.Plan
		rmdCopy := *wrapped.Plan.HouseholdRMD
		accts := append([]planning.HouseholdIRA(nil), wrapped.Plan.HouseholdRMD.Accounts...)
		basis := hbMustParseUSD(t, "10000.00")
		accts[0].OpeningNondeductibleBasis = &basis
		rmdCopy.Accounts = accts
		p.HouseholdRMD = &rmdCopy
		if _, err := h.CreateScenario(ctx, "marketplace-basis-conv", p); err != nil {
			t.Fatalf("CreateScenario: %v", err)
		}
		got, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{Scenario: "marketplace-basis-conv"})
		if err != nil {
			t.Fatalf("CompareHealthcareBridge: %v", err)
		}
		if got.Status != "unsupported" || len(got.Issues) == 0 || got.Issues[0].Code != "scenario_nondeductible_ira_basis" {
			t.Fatalf("got status=%q issues=%+v, want unsupported scenario_nondeductible_ira_basis", got.Status, got.Issues)
		}
	})

	t.Run("inline_ordinary_override_bypasses_rmd_and_withdrawal_order", func(t *testing.T) {
		p := wrapped.Plan
		rmdCopy := *wrapped.Plan.HouseholdRMD
		rmdCopy.WithdrawalOrder = []planning.RetirementWithdrawalSource{{
			AccountID:      "traditional",
			OwnerID:        "Juniper",
			OwnerBirthDate: "1966-01-02",
		}}
		p.HouseholdRMD = &rmdCopy
		if _, err := h.CreateScenario(ctx, "marketplace-withdrawal-order", p); err != nil {
			t.Fatalf("CreateScenario: %v", err)
		}
		// Without inline ordinaryIncome -> fail closed.
		got, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{Scenario: "marketplace-withdrawal-order"})
		if err != nil {
			t.Fatalf("CompareHealthcareBridge: %v", err)
		}
		if got.Status != "unsupported" || len(got.Issues) == 0 || got.Issues[0].Code != "scenario_retirement_withdrawals" {
			t.Fatalf("got status=%q issues=%+v, want unsupported scenario_retirement_withdrawals", got.Status, got.Issues)
		}
		// With inline ordinaryIncome (without additionalMagi) -> completes cleanly!
		ord := hbMustParseUSD(t, "62600.00")
		overrideRes, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{
			Scenario:       "marketplace-withdrawal-order",
			OrdinaryIncome: &ord,
		})
		if err != nil {
			t.Fatalf("CompareHealthcareBridge override: %v", err)
		}
		if overrideRes.Status != "complete" {
			t.Fatalf("override status = %q, want complete (issues=%+v)", overrideRes.Status, overrideRes.Issues)
		}
		hbAssertUSD(t, "override credit", overrideRes.Strategies[0].TotalAcaFederalCredit, "8420.64")
		hbAssertUSD(t, "override ending cash", overrideRes.Strategies[0].CashSummary.EndingCash, "88433.04")
	})

	t.Run("unsupported_derived_ss_with_earnings_history_and_inline_additional_override", func(t *testing.T) {
		p := ssPlan
		by := planning.Integer(1961)
		p.SocialSecurity = []planning.SocialSecurity{{
			StartAge:      65,
			MonthlyAmount: hbMustParseUSD(t, "2000.00"),
			BirthYear:     &by,
			EarningsHistory: []planning.EarningsRecord{{
				Year:     2020,
				Earnings: hbMustParseUSD(t, "80000.00"),
			}},
		}}
		if _, err := h.CreateScenario(ctx, "marketplace-derived-ss", p); err != nil {
			t.Fatalf("CreateScenario: %v", err)
		}
		got, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{Scenario: "marketplace-derived-ss"})
		if err != nil {
			t.Fatalf("CompareHealthcareBridge: %v", err)
		}
		if got.Status != "unsupported" || len(got.Issues) == 0 || got.Issues[0].Code != "scenario_derived_social_security" {
			t.Fatalf("got status=%q issues=%+v, want unsupported scenario_derived_social_security", got.Status, got.Issues)
		}
		// Supplying inline additionalMagi bypasses SS fail-closed cleanly.
		add := hbMustParseUSD(t, "24100.00")
		overrideRes, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{
			Scenario:       "marketplace-derived-ss",
			AdditionalMagi: &add,
		})
		if err != nil {
			t.Fatalf("CompareHealthcareBridge additionalMagi override: %v", err)
		}
		if overrideRes.Status != "complete" {
			t.Fatalf("override status = %q, want complete (issues=%+v)", overrideRes.Status, overrideRes.Issues)
		}
		hbAssertUSD(t, "override MAGI", overrideRes.Strategies[0].Years[0].Magi, "45101.00")
	})
}

func TestCompareHealthcareBridgeTieHawaiiDedupAndAdditionalMagi(t *testing.T) {
	ctx := context.Background()

	// Hawaii size 2 FPL = $17,990 + $6,330 = $24,320; 400% = $97,280.
	// Tie comparison when cobra monthlyPremium equals aca monthlyEnrollmentPremium under no_federal_credit.
	req := planning.HealthcareBridgeRequest{
		CoverageStartMonth: "2026-01",
		MedicareStartMonth: "2027-01",
		State:              "HI",
		HouseholdSize:      new(2),
		FilingStatus:       "married_joint",
		OrdinaryIncome:     new(hbMustParseUSD(t, "50000.00")),
		AdditionalMagi:     new(hbMustParseUSD(t, "5000.00")),
		AnnualIncome: []planning.HealthcareBridgeAnnualIncome{
			{Year: 2026, OrdinaryIncome: hbMustParseUSD(t, "50000.00")}, // inherits AdditionalMagi=$5,000
		},
		Marketplace: &planning.HealthcareBridgeMarketplace{
			MonthlyEnrollmentPremium: hbMustParseUSD(t, "900.00"),
			MonthlyBenchmarkPremium:  hbMustParseUSD(t, "900.00"),
			Eligibility:              "no_federal_credit",
		},
		Cobra: &planning.HealthcareBridgeCobra{
			MonthlyPremium: hbMustParseUSD(t, "900.00"),
			Months:         6,
		},
		// Unsorted + duplicate deltas -> deduplicated and sorted ascending.
		MagiDeltas: []planning.USD{
			hbMustParseUSD(t, "5000.00"),
			hbMustParseUSD(t, "-1000.00"),
			hbMustParseUSD(t, "5000.00"),
		},
	}
	res, err := planning.CompareHealthcareBridge(ctx, req)
	if err != nil {
		t.Fatalf("CompareHealthcareBridge tie/HI: %v", err)
	}
	hbAssertUSD(t, "HI size 2 FPL", res.Strategies[0].Years[0].FederalPovertyLine, "24320.00")
	hbAssertUSD(t, "inherited additionalMagi", res.Strategies[0].Years[0].AdditionalMagi, "5000.00")
	hbAssertUSD(t, "combined MAGI", res.Strategies[0].Years[0].Magi, "55000.00")
	if res.Comparison.LowerNetPremiumStrategy != "tie" {
		t.Fatalf("comparison = %+v, want tie", res.Comparison)
	}
	hbAssertUSD(t, "tie savings", res.Comparison.NetPremiumSavings, "0.00")
	if len(res.MagiSensitivity.Points) != 2 ||
		res.MagiSensitivity.Points[0].DeltaMagi.String() != "-1000.00" ||
		res.MagiSensitivity.Points[1].DeltaMagi.String() != "5000.00" {
		t.Fatalf("dedup/sort points = %+v", res.MagiSensitivity.Points)
	}
}

func TestCompareHealthcareBridgeSplitAgeCoupleTransition(t *testing.T) {
	ctx := context.Background()

	// 1. Mid-year July transition (2026-01..2027-01, firstMedicareStartMonth=2026-07):
	// MFJ CA householdSize=2 -> 2026 FPL = $21,150.00.
	// MAGI = $63,450.00 (exact 300% FPL -> 996 bps -> annual required contribution $6,319.62).
	// Pre-transition (Jan-Jun, 6m): $2,200.00/mo enroll & bench; COBRA $1,800.00/mo.
	// Post-transition (Jul-Dec, 6m): $1,100.00/mo enroll & bench; COBRA $900.00/mo (9m total COBRA).
	// aca_immediate: gross = 6*$2,200 + 6*$1,100 = $19,800.00; credit = $19,800.00 - $6,319.62 = $13,480.38; net = $6,319.62.
	// cobra_first (9m): 6*$1,800 + 3*$900 = $13,500.00 COBRA; 3m ACA (Oct-Dec) gross = 3*$1,100 = $3,300.00.
	// Required treatments ["couple_split_age_medicare"] is satisfied (status == "complete").
	midReq := planning.HealthcareBridgeRequest{
		CoverageStartMonth: "2026-01",
		MedicareStartMonth: "2027-01",
		State:              "CA",
		HouseholdSize:      new(2),
		FilingStatus:       "married_joint",
		OrdinaryIncome:     new(hbMustParseUSD(t, "63450.00")),
		Marketplace: &planning.HealthcareBridgeMarketplace{
			MonthlyEnrollmentPremium: hbMustParseUSD(t, "2200.00"),
			MonthlyBenchmarkPremium:  hbMustParseUSD(t, "2200.00"),
			Eligibility:              "eligible_federal_coverage",
		},
		Cobra: &planning.HealthcareBridgeCobra{
			MonthlyPremium: hbMustParseUSD(t, "1800.00"),
			Months:         9,
		},
		SpouseTransition: &planning.HealthcareBridgeSpouseTransition{
			FirstMedicareStartMonth: "2026-07",
			PostTransitionMarketplace: &planning.HealthcareBridgeMarketplace{
				MonthlyEnrollmentPremium: hbMustParseUSD(t, "1100.00"),
				MonthlyBenchmarkPremium:  hbMustParseUSD(t, "1100.00"),
				Eligibility:              "eligible_federal_coverage",
			},
			PostTransitionCobra: &planning.HealthcareBridgePostTransitionCobra{
				MonthlyPremium: hbMustParseUSD(t, "900.00"),
			},
		},
		RequiredTreatments: []string{"couple_split_age_medicare"},
	}
	midRes, err := planning.CompareHealthcareBridge(ctx, midReq)
	if err != nil {
		t.Fatalf("mid-year split-age err: %v", err)
	}
	if midRes.Status != "complete" || len(midRes.Issues) != 0 {
		t.Fatalf("mid-year split-age status=%q issues=%+v", midRes.Status, midRes.Issues)
	}
	for _, ex := range midRes.Exclusions {
		if ex == "couple_split_age_medicare" {
			t.Fatalf("expected couple_split_age_medicare omitted from exclusions, got %v", midRes.Exclusions)
		}
	}
	hasAssumption := false
	for _, a := range midRes.Assumptions {
		if a == "split_age_couple_medicare_transition" {
			hasAssumption = true
		}
	}
	if !hasAssumption {
		t.Fatalf("missing split_age_couple_medicare_transition assumption: %v", midRes.Assumptions)
	}
	acaMid, cobraMid := midRes.Strategies[0], midRes.Strategies[1]
	hbAssertUSD(t, "mid-year FPL", acaMid.Years[0].FederalPovertyLine, "21150.00")
	hbAssertUSD(t, "mid-year ACA gross", acaMid.TotalAcaGrossPremium, "19800.00")
	hbAssertUSD(t, "mid-year ACA credit", acaMid.TotalAcaFederalCredit, "13480.38")
	hbAssertUSD(t, "mid-year ACA net", acaMid.TotalAcaNetPremium, "6319.62")
	hbAssertUSD(t, "mid-year COBRA total", cobraMid.TotalCobraPremium, "13500.00")
	hbAssertUSD(t, "mid-year COBRA-first ACA gross", cobraMid.TotalAcaGrossPremium, "3300.00")
	hbAssertUSD(t, "mid-year cliff over-cliff", midRes.MagiSensitivity.Cliff400Fpl.NetPremiumOverCliff, "19800.00")
	hbAssertUSD(t, "mid-year cliff subsidy loss", midRes.MagiSensitivity.Cliff400Fpl.CliffSubsidyLoss, "11373.84")

	// 2. Multi-year full-year post-transition (2026-01..2028-01, firstMedicareStartMonth=2027-01, freeze_2026):
	// 2026 (both on ACA): $2,200/mo -> $26,400 gross, credit $20,080.38, net $6,319.62.
	// 2027 (younger spouse only, $1,000 base + 5% inflation = $1,050/mo): $12,600 gross,
	// 2-person FPL stays $21,150.00 (300%, 996 bps), credit $6,280.38, net $6,319.62.
	fullReq := planning.HealthcareBridgeRequest{
		CoverageStartMonth: "2026-01",
		MedicareStartMonth: "2028-01",
		State:              "CA",
		HouseholdSize:      new(2),
		FilingStatus:       "married_joint",
		OrdinaryIncome:     new(hbMustParseUSD(t, "63450.00")),
		Marketplace: &planning.HealthcareBridgeMarketplace{
			MonthlyEnrollmentPremium: hbMustParseUSD(t, "2200.00"),
			MonthlyBenchmarkPremium:  hbMustParseUSD(t, "2200.00"),
			Eligibility:              "eligible_federal_coverage",
		},
		SpouseTransition: &planning.HealthcareBridgeSpouseTransition{
			FirstMedicareStartMonth: "2027-01",
			PostTransitionMarketplace: &planning.HealthcareBridgeMarketplace{
				MonthlyEnrollmentPremium:  hbMustParseUSD(t, "1000.00"),
				MonthlyBenchmarkPremium:   hbMustParseUSD(t, "1000.00"),
				Eligibility:               "eligible_federal_coverage",
				AnnualPremiumInflationBps: 500,
			},
		},
		FutureRulesPolicy:  "freeze_2026",
		RequiredTreatments: []string{"couple_split_age_medicare"},
	}
	fullRes, err := planning.CompareHealthcareBridge(ctx, fullReq)
	if err != nil || fullRes.Status != "complete" {
		t.Fatalf("full-year split-age failed: %+v (%v)", fullRes, err)
	}
	y26, y27 := fullRes.Strategies[0].Years[0], fullRes.Strategies[0].Years[1]
	hbAssertUSD(t, "2026 gross", y26.AcaGrossPremium, "26400.00")
	hbAssertUSD(t, "2026 credit", y26.AcaFederalCredit, "20080.38")
	hbAssertUSD(t, "2027 FPL unchanged", y27.FederalPovertyLine, "21150.00")
	hbAssertUSD(t, "2027 gross", y27.AcaGrossPremium, "12600.00")
	hbAssertUSD(t, "2027 credit", y27.AcaFederalCredit, "6280.38")
	hbAssertUSD(t, "2027 net", y27.AcaNetPremium, "6319.62")

	// 3. Invalid pointer checks.
	invalidCases := []struct {
		name    string
		mutate  func(r *planning.HealthcareBridgeRequest)
		pointer string
	}{
		{
			name: "single with spouseTransition",
			mutate: func(r *planning.HealthcareBridgeRequest) {
				r.FilingStatus = "single"
				r.HouseholdSize = new(1)
			},
			pointer: "/spouseTransition",
		},
		{
			name: "firstMedicareStartMonth == coverageStartMonth",
			mutate: func(r *planning.HealthcareBridgeRequest) {
				r.SpouseTransition.FirstMedicareStartMonth = "2026-01"
			},
			pointer: "/spouseTransition/firstMedicareStartMonth",
		},
		{
			name: "firstMedicareStartMonth == medicareStartMonth",
			mutate: func(r *planning.HealthcareBridgeRequest) {
				r.SpouseTransition.FirstMedicareStartMonth = "2027-01"
			},
			pointer: "/spouseTransition/firstMedicareStartMonth",
		},
		{
			name: "missing postTransitionMarketplace",
			mutate: func(r *planning.HealthcareBridgeRequest) {
				r.SpouseTransition.PostTransitionMarketplace = nil
			},
			pointer: "/spouseTransition/postTransitionMarketplace",
		},
		{
			name: "postTransitionCobra without cobra",
			mutate: func(r *planning.HealthcareBridgeRequest) {
				r.Cobra = nil
			},
			pointer: "/spouseTransition/postTransitionCobra",
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			req := midReq
			stCopy := *midReq.SpouseTransition
			if midReq.SpouseTransition.PostTransitionMarketplace != nil {
				mpCopy := *midReq.SpouseTransition.PostTransitionMarketplace
				stCopy.PostTransitionMarketplace = &mpCopy
			}
			if midReq.SpouseTransition.PostTransitionCobra != nil {
				cCopy := *midReq.SpouseTransition.PostTransitionCobra
				stCopy.PostTransitionCobra = &cCopy
			}
			req.SpouseTransition = &stCopy
			tc.mutate(&req)
			_, err := planning.CompareHealthcareBridge(ctx, req)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			ptr, ok := planning.InputPointer(err)
			if !ok || ptr != tc.pointer {
				t.Fatalf("pointer = %q (ok=%v), want %q (err=%v)", ptr, ok, tc.pointer, err)
			}
		})
	}
}

func TestCompareHealthcareBridgeMultiYearForecastParityAndForwarding(t *testing.T) {
	ctx := context.Background()

	loadBasePlan := func() planning.Plan {
		t.Helper()
		rawPlan, err := os.ReadFile(filepath.Join("..", "examples", "marketplace-household.json"))
		if err != nil {
			t.Fatalf("read marketplace-household.json: %v", err)
		}
		var wrapped struct {
			Plan planning.Plan `json:"plan"`
		}
		if err := json.Unmarshal(rawPlan, &wrapped); err != nil {
			t.Fatalf("unmarshal marketplace-household.json: %v", err)
		}
		wrapped.Plan.HouseholdRMD.Conversions = nil
		return wrapped.Plan
	}

	freeze := planning.HouseholdRMDMarketplaceCoverageFutureRulesPolicyKindFreeze2026

	for _, tc := range []struct {
		name           string
		endMonth       string
		months         int
		inflationBps   *planning.Integer
		want2027Gross  string
		want2027Credit string
		want2027Net    string
		want2028Gross  string
		wantEndingCash string
	}{
		{
			name:           "24m_0bps",
			endMonth:       "2027-12",
			months:         24,
			inflationBps:   new(planning.Integer(0)),
			want2027Gross:  "14655.60",
			want2027Credit: "8420.64",
			want2027Net:    "6234.96",
			wantEndingCash: "76866.08",
		},
		{
			name:           "24m_500bps",
			endMonth:       "2027-12",
			months:         24,
			inflationBps:   new(planning.Integer(500)),
			want2027Gross:  "15388.44", // 12 * $1,282.37 (half-away-from-zero of 122130 * 1.05 = 128236.5)
			want2027Credit: "9153.48",
			want2027Net:    "6234.96",
			wantEndingCash: "76866.08",
		},
		{
			name:           "36m_500bps",
			endMonth:       "2028-12",
			months:         36,
			inflationBps:   new(planning.Integer(500)),
			want2027Gross:  "15388.44",
			want2027Credit: "9153.48",
			want2027Net:    "6234.96",
			want2028Gross:  "16157.76", // 12 * $1,346.48 (exact rational 122130 * 1.05^2 = 134648.325)
			wantEndingCash: "65299.12",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := loadBasePlan()
			p.HouseholdRMD.MarketplaceCoverage.EndMonth = tc.endMonth
			p.HouseholdRMD.MarketplaceCoverage.FutureRulesPolicy = &freeze
			p.HouseholdRMD.MarketplaceCoverage.AnnualPremiumInflationBps = tc.inflationBps

			// Run planning.Forecast directly.
			rows, err := planning.Forecast(ctx, p, tc.months)
			if err != nil {
				t.Fatalf("Forecast(%s): %v", tc.name, err)
			}

			// Save into an in-memory household to test saved-forecast and saved-scenario forwarding.
			h, err := planning.WithStore(memory.New())
			if err != nil {
				t.Fatalf("WithStore: %v", err)
			}
			defer h.Close()
			if _, err := h.CreateScenario(ctx, "multiyear", p); err != nil {
				t.Fatalf("CreateScenario: %v", err)
			}
			savedRows, err := h.Forecast(ctx, "multiyear", tc.months)
			if err != nil {
				t.Fatalf("h.Forecast: %v", err)
			}
			for i := range rows {
				if !rows[i].Equal(savedRows[i]) {
					t.Fatalf("Forecast vs saved-forecast mismatch at month %d", i)
				}
			}

			// Call CompareHealthcareBridge with ONLY scenario (proving FutureRulesPolicy and AnnualPremiumInflationBps forwarding).
			res, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{
				Scenario: "multiyear",
			})
			if err != nil {
				t.Fatalf("CompareHealthcareBridge(%s): %v", tc.name, err)
			}
			if res.Status != "complete" {
				t.Fatalf("status = %q, issues = %+v, want complete", res.Status, res.Issues)
			}
			if res.BridgeMonths != tc.months {
				t.Fatalf("bridgeMonths = %d, want %d", res.BridgeMonths, tc.months)
			}
			aca := res.Strategies[0]
			if len(aca.Years) != tc.months/12 {
				t.Fatalf("years len = %d, want %d", len(aca.Years), tc.months/12)
			}

			// Check exact cent parity on every December reconciliation row.
			for yIdx, yr := range aca.Years {
				decMonth := (yIdx + 1) * 12
				dec := rows[decMonth]
				if dec.MarketplacePremiums == nil || dec.MarketplacePremiums.Annual == nil {
					t.Fatalf("month %d missing marketplacePremiums.annual", decMonth)
				}
				ann := dec.MarketplacePremiums.Annual
				if ann.Year != yr.Year || ann.CoveredMonths != yr.AcaMonths {
					t.Fatalf("year %d meta mismatch: forecast=(%d, %d) bridge=(%d, %d)", yr.Year, ann.Year, ann.CoveredMonths, yr.Year, yr.AcaMonths)
				}
				if ann.MAGI != yr.Magi || ann.GrossPremium != yr.AcaGrossPremium || ann.BenchmarkPremium != yr.AcaBenchmarkPremium || ann.FederalCredit != yr.AcaFederalCredit || ann.NetPremium != yr.AcaNetPremium || ann.FederalIncomeTax != yr.FederalIncomeTax {
					t.Fatalf("year %d December reconciliation mismatch:\nforecast=%+v\nbridge=%+v", yr.Year, ann, yr)
				}
			}
			hbAssertUSD(t, "2027 gross", aca.Years[1].AcaGrossPremium, tc.want2027Gross)
			hbAssertUSD(t, "2027 credit", aca.Years[1].AcaFederalCredit, tc.want2027Credit)
			hbAssertUSD(t, "2027 net", aca.Years[1].AcaNetPremium, tc.want2027Net)
			if tc.want2028Gross != "" {
				hbAssertUSD(t, "2028 gross", aca.Years[2].AcaGrossPremium, tc.want2028Gross)
			}
			hbAssertUSD(t, "ending cash", aca.CashSummary.EndingCash, tc.wantEndingCash)
			if aca.CashSummary.EndingCash != rows[tc.months].Cash {
				t.Fatalf("ending cash mismatch: bridge=%s forecast=%s", aca.CashSummary.EndingCash, rows[tc.months].Cash)
			}

			// Verify inline Marketplace override takes precedence over saved AnnualPremiumInflationBps.
			if tc.inflationBps != nil && *tc.inflationBps > 0 {
				overRes, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{
					Scenario: "multiyear",
					Marketplace: &planning.HealthcareBridgeMarketplace{
						MonthlyEnrollmentPremium:  hbMustParseUSD(t, "1221.30"),
						MonthlyBenchmarkPremium:   hbMustParseUSD(t, "1221.30"),
						Eligibility:               "eligible_federal_coverage",
						AnnualPremiumInflationBps: 0,
					},
				})
				if err != nil || overRes.Status != "complete" {
					t.Fatalf("inline override failed: %+v (%v)", overRes, err)
				}
				hbAssertUSD(t, "inline override 2027 gross", overRes.Strategies[0].Years[1].AcaGrossPremium, "14655.60")
			}
		})
	}
}
