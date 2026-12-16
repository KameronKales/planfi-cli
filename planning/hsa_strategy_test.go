package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func mustHSAUSD(t *testing.T, s string) planning.USD {
	t.Helper()
	u, err := planning.ParseUSD(s)
	if err != nil {
		t.Fatalf("ParseUSD(%q): %v", s, err)
	}
	return u
}

func ptrHSAUSD(t *testing.T, s string) *planning.USD {
	t.Helper()
	u := mustHSAUSD(t, s)
	return &u
}

func assertHSAUSD(t *testing.T, label string, got planning.USD, want string) {
	t.Helper()
	if got.String() != want {
		t.Errorf("%s = %s, want %s", label, got.String(), want)
	}
}

func assertHSAPtrUSD(t *testing.T, label string, got *planning.USD, want string) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %s", label, want)
	}
	assertHSAUSD(t, label, *got, want)
}

func assertHSABalanceKnown(t *testing.T, label string, got planning.Balance, want string) {
	t.Helper()
	v, ok := got.Value()
	if !ok {
		t.Fatalf("%s = unknown, want known %s", label, want)
	}
	assertHSAUSD(t, label, v, want)
}

func assertHSABalanceUnknown(t *testing.T, label string, got planning.Balance) {
	t.Helper()
	if v, ok := got.Value(); ok {
		t.Fatalf("%s = known %s, want unknown", label, v.String())
	}
}

func ac1HSARequest(t *testing.T) planning.HSAStrategyComparisonRequest {
	t.Helper()
	return planning.HSAStrategyComparisonRequest{
		StartYear:                      new(2026),
		OwnerAge:                       new(40),
		HorizonYears:                   10,
		OpeningHSABalance:              ptrHSAUSD(t, "10000.00"),
		ExistingUnreimbursedReceipts:   ptrHSAUSD(t, "0.00"),
		AnnualEmployerContribution:     ptrHSAUSD(t, "0.00"),
		AnnualEmployeeContribution:     ptrHSAUSD(t, "0.00"),
		AnnualQualifiedMedicalExpenses: ptrHSAUSD(t, "2000.00"),
		HSAAnnualReturn:                new(0.07),
		AlternativeAnnualReturn:        0.07,
		AlternativeAnnualYieldRate:     0.02,
		AlternativeYieldTaxKind:        "qualified_dividend",
		CurrentOrdinaryMarginalRate:    new(0.22),
		LongTermCapitalGainsRate:       0.15,
		TerminalWithdrawalKind:         "qualified_medical",
	}
}

func TestCompareHSAStrategyAC1BaselineQualifiedMedical(t *testing.T) {
	ctx := context.Background()
	res, err := planning.CompareHSAStrategy(ctx, ac1HSARequest(t))
	if err != nil {
		t.Fatalf("CompareHSAStrategy AC1 failed: %v", err)
	}
	if res.Status != "complete" {
		t.Fatalf("status = %q, want complete (issues: %+v)", res.Status, res.Issues)
	}
	if res.StartYear != 2026 || res.HorizonYears != 10 || res.HorizonOwnerAge != 49 || res.MedicareEnrollmentAge != 65 {
		t.Fatalf("unexpected header: %+v", res)
	}
	if res.RulesVersion == "" {
		t.Fatal("expected non-empty rulesVersion")
	}
	if len(res.Issues) != 0 {
		t.Fatalf("expected empty issues, got %+v", res.Issues)
	}
	if len(res.Exclusions) != 7 {
		t.Fatalf("expected 7 exclusions, got %v", res.Exclusions)
	}
	if res.BreakEvenYear == nil || *res.BreakEvenYear != 1 {
		t.Fatalf("breakEvenYear = %v, want 1", res.BreakEvenYear)
	}
	assertHSAPtrUSD(t, "totalQualifiedMedicalExpenses", res.TotalQualifiedMedicalExpenses, "20000.00")

	if len(res.Years) != 10 {
		t.Fatalf("len(years) = %d, want 10", len(res.Years))
	}
	yr1 := res.Years[0]
	if yr1.Year != 1 || yr1.CalendarYear != 2026 || yr1.OwnerAge != 40 {
		t.Fatalf("unexpected year 1 metadata: %+v", yr1)
	}
	assertHSAUSD(t, "yr1.spendNowHsaDraw", yr1.SpendNowHSADraw, "2000.00")
	assertHSAUSD(t, "yr1.spendNowHsaBalance", yr1.SpendNowHSABalance, "8560.00")
	assertHSAUSD(t, "yr1.spendNowSideBalance", yr1.SpendNowSideBalance, "2134.00")
	assertHSAUSD(t, "yr1.investAndDeferHsaBalance", yr1.InvestAndDeferHSABalance, "10700.00")
	assertHSAUSD(t, "yr1.netAdvantage", yr1.NetAdvantage, "21.00")
	assertHSABalanceUnknown(t, "yr1.statutoryLimit", yr1.StatutoryLimit)

	yr6 := res.Years[5]
	assertHSAUSD(t, "yr6.spendNowHsaDraw", yr6.SpendNowHSADraw, "1718.93")
	assertHSAUSD(t, "yr6.spendNowOutOfPocketSpillover", yr6.SpendNowOutOfPocketSpillover, "281.07")
	assertHSAUSD(t, "yr6.spendNowHsaBalance", yr6.SpendNowHSABalance, "0.00")

	if res.SpendNow == nil || res.InvestAndDefer == nil {
		t.Fatal("expected spendNow and investAndDefer outcomes")
	}
	assertHSAUSD(t, "spendNow.hsaClosingBalance", res.SpendNow.HSAClosingBalance, "0.00")
	assertHSAUSD(t, "spendNow.sideAccountClosingBalance", res.SpendNow.SideAccountClosingBalance, "19248.27")
	assertHSAUSD(t, "spendNow.sideAccountCostBasis", res.SpendNow.SideAccountCostBasis, "13629.37")
	assertHSAUSD(t, "spendNow.cumulativeYieldTaxPaid", res.SpendNow.CumulativeYieldTaxPaid, "337.13")
	assertHSAUSD(t, "spendNow.sideAccountTerminalTax", res.SpendNow.SideAccountTerminalTax, "842.84")
	assertHSAUSD(t, "spendNow.unreimbursedReceipts", res.SpendNow.UnreimbursedReceipts, "8281.07")
	assertHSAUSD(t, "spendNow.terminalAfterTaxWealth", res.SpendNow.TerminalAfterTaxWealth, "18405.43")

	assertHSAUSD(t, "investAndDefer.hsaClosingBalance", res.InvestAndDefer.HSAClosingBalance, "19671.52")
	assertHSAUSD(t, "investAndDefer.unreimbursedReceipts", res.InvestAndDefer.UnreimbursedReceipts, "20000.00")
	assertHSAUSD(t, "investAndDefer.terminalAfterTaxWealth", res.InvestAndDefer.TerminalAfterTaxWealth, "19671.52")

	assertHSAPtrUSD(t, "netAdvantage", res.NetAdvantage, "1266.09")
	assertHSAPtrUSD(t, "qualifiedMedicalNetAdvantage", res.QualifiedMedicalNetAdvantage, "1266.09")
	if res.ShoeboxThenNonQualifiedNetAdvantage == nil {
		t.Fatal("expected shoeboxThenNonQualifiedNetAdvantage observation on complete result")
	}
	assertHSABalanceUnknown(t, "shoeboxThenNonQualifiedNetAdvantage", *res.ShoeboxThenNonQualifiedNetAdvantage)
}

func TestCompareHSAStrategyAC2CatchUpMedicareStopAndFICAInvariance(t *testing.T) {
	ctx := context.Background()
	req := planning.HSAStrategyComparisonRequest{
		StartYear:                      new(2026),
		OwnerAge:                       new(54),
		HorizonYears:                   12,
		Coverage:                       "self_only",
		MedicareEnrollmentAge:          new(65),
		OpeningHSABalance:              ptrHSAUSD(t, "15000.00"),
		ExistingUnreimbursedReceipts:   ptrHSAUSD(t, "1500.00"),
		AnnualEmployerContribution:     ptrHSAUSD(t, "1000.00"),
		AnnualEmployeeContribution:     ptrHSAUSD(t, "4400.00"),
		ContributionChannel:            "payroll_section_125",
		PayrollFICARate:                new(0.0765),
		AnnualQualifiedMedicalExpenses: ptrHSAUSD(t, "2000.00"),
		HSAAnnualReturn:                new(0.07),
		AlternativeAnnualReturn:        0.07,
		AlternativeAnnualYieldRate:     0.02,
		AlternativeYieldTaxKind:        "qualified_dividend",
		CurrentOrdinaryMarginalRate:    new(0.24),
		LongTermCapitalGainsRate:       0.15,
		TerminalWithdrawalKind:         "qualified_medical",
	}

	res, err := planning.CompareHSAStrategy(ctx, req)
	if err != nil {
		t.Fatalf("CompareHSAStrategy AC2 failed: %v", err)
	}
	if res.Status != "complete" {
		t.Fatalf("status = %q, want complete", res.Status)
	}
	assertHSABalanceKnown(t, "yr1.statutoryLimit", res.Years[0].StatutoryLimit, "4400.00")
	assertHSAUSD(t, "yr1.allowedEmployer", res.Years[0].AllowedEmployerContribution, "1000.00")
	assertHSAUSD(t, "yr1.allowedEmployee", res.Years[0].AllowedEmployeeContribution, "3400.00")
	assertHSAUSD(t, "yr1.excessCapped", res.Years[0].ExcessContributionCapped, "1000.00")

	assertHSABalanceKnown(t, "yr2.statutoryLimit", res.Years[1].StatutoryLimit, "5400.00")
	assertHSAUSD(t, "yr2.allowedEmployee", res.Years[1].AllowedEmployeeContribution, "4400.00")
	assertHSAUSD(t, "yr2.excessCapped", res.Years[1].ExcessContributionCapped, "0.00")

	assertHSABalanceKnown(t, "yr12.statutoryLimit", res.Years[11].StatutoryLimit, "0.00")
	assertHSAUSD(t, "yr12.allowedEmployer", res.Years[11].AllowedEmployerContribution, "0.00")
	assertHSAUSD(t, "yr12.allowedEmployee", res.Years[11].AllowedEmployeeContribution, "0.00")
	assertHSAUSD(t, "yr12.excessCapped", res.Years[11].ExcessContributionCapped, "5400.00")

	c := res.Contributions
	assertHSAUSD(t, "totalAllowedEmployer", c.TotalAllowedEmployer, "11000.00")
	assertHSAUSD(t, "totalAllowedEmployee", c.TotalAllowedEmployee, "47400.00")
	assertHSAUSD(t, "totalCappedExcess", c.TotalCappedExcess, "6400.00")
	assertHSAUSD(t, "federalIncomeTaxSaved", c.FederalIncomeTaxSaved, "11376.00")
	assertHSAUSD(t, "payrollFicaTaxSaved", c.PayrollFICATaxSaved, "3626.10")
	assertHSAUSD(t, "totalUpfrontTaxSaved", c.TotalUpfrontTaxSaved, "15002.10")

	assertHSAUSD(t, "spendNow.terminalAfterTaxWealth", res.SpendNow.TerminalAfterTaxWealth, "126825.56")
	assertHSAUSD(t, "spendNow.hsaClosingBalance", res.SpendNow.HSAClosingBalance, "90830.86")
	assertHSAUSD(t, "spendNow.sideAccountClosingBalance", res.SpendNow.SideAccountClosingBalance, "37506.64")
	assertHSAUSD(t, "spendNow.sideAccountTerminalTax", res.SpendNow.SideAccountTerminalTax, "1511.94")
	assertHSAUSD(t, "investAndDefer.terminalAfterTaxWealth", res.InvestAndDefer.TerminalAfterTaxWealth, "129112.15")
	assertHSAUSD(t, "investAndDefer.unreimbursedReceipts", res.InvestAndDefer.UnreimbursedReceipts, "25500.00")
	assertHSAPtrUSD(t, "netAdvantage", res.NetAdvantage, "2286.59")

	// Direct Form 8889 drops FICA savings to $0.00 while netAdvantage stays invariant.
	reqDirect := req
	reqDirect.ContributionChannel = "direct_form_8889"
	reqDirect.PayrollFICARate = nil
	resDirect, err := planning.CompareHSAStrategy(ctx, reqDirect)
	if err != nil {
		t.Fatalf("CompareHSAStrategy AC2 direct failed: %v", err)
	}
	assertHSAUSD(t, "direct.payrollFicaTaxSaved", resDirect.Contributions.PayrollFICATaxSaved, "0.00")
	assertHSAUSD(t, "direct.totalUpfrontTaxSaved", resDirect.Contributions.TotalUpfrontTaxSaved, "11376.00")
	assertHSAPtrUSD(t, "direct.netAdvantage", resDirect.NetAdvantage, "2286.59")
}

func TestCompareHSAStrategyAC3PenaltyCliffAge64Vs65(t *testing.T) {
	ctx := context.Background()
	base := func(horizon int, horOrd float64) planning.HSAStrategyComparisonRequest {
		return planning.HSAStrategyComparisonRequest{
			StartYear:                      new(2026),
			OwnerAge:                       new(60),
			HorizonYears:                   horizon,
			OpeningHSABalance:              ptrHSAUSD(t, "20000.00"),
			ExistingUnreimbursedReceipts:   ptrHSAUSD(t, "0.00"),
			AnnualEmployerContribution:     ptrHSAUSD(t, "0.00"),
			AnnualEmployeeContribution:     ptrHSAUSD(t, "0.00"),
			AnnualQualifiedMedicalExpenses: ptrHSAUSD(t, "2000.00"),
			HSAAnnualReturn:                new(0.07),
			AlternativeAnnualReturn:        0.07,
			AlternativeAnnualYieldRate:     0.02,
			AlternativeYieldTaxKind:        "qualified_dividend",
			CurrentOrdinaryMarginalRate:    new(0.22),
			LongTermCapitalGainsRate:       0.15,
			HorizonOrdinaryMarginalRate:    new(horOrd),
			TerminalWithdrawalKind:         "shoebox_then_nonqualified",
		}
	}

	// 3a: Age 64 -> 20% penalty
	r3a, err := planning.CompareHSAStrategy(ctx, base(5, 0.22))
	if err != nil {
		t.Fatalf("AC3a failed: %v", err)
	}
	assertHSAUSD(t, "3a.spendNow.penalty", r3a.SpendNow.HSATerminalPenalty, "3148.89")
	assertHSAUSD(t, "3a.investAndDefer.penalty", r3a.InvestAndDefer.HSATerminalPenalty, "3610.21")
	assertHSAUSD(t, "3a.spendNow.wealth", r3a.SpendNow.TerminalAfterTaxWealth, "21084.48")
	assertHSAUSD(t, "3a.investAndDefer.wealth", r3a.InvestAndDefer.TerminalAfterTaxWealth, "20469.59")
	assertHSAPtrUSD(t, "3a.netAdvantage", r3a.NetAdvantage, "-614.89")
	if r3a.BreakEvenYear != nil {
		t.Fatalf("3a.breakEvenYear = %d, want nil", *r3a.BreakEvenYear)
	}
	assertHSAPtrUSD(t, "3a.qualifiedMedicalNetAdvantage", r3a.QualifiedMedicalNetAdvantage, "353.88")
	assertHSABalanceKnown(t, "3a.shoeboxThenNonQualifiedNetAdvantage", *r3a.ShoeboxThenNonQualifiedNetAdvantage, "-614.89")

	// 3b: Age 65 @ 22% ord -> penalty drops to 0.00
	r3b, err := planning.CompareHSAStrategy(ctx, base(6, 0.22))
	if err != nil {
		t.Fatalf("AC3b failed: %v", err)
	}
	assertHSAUSD(t, "3b.spendNow.penalty", r3b.SpendNow.HSATerminalPenalty, "0.00")
	assertHSAUSD(t, "3b.investAndDefer.penalty", r3b.InvestAndDefer.HSATerminalPenalty, "0.00")
	assertHSAUSD(t, "3b.spendNow.wealth", r3b.SpendNow.TerminalAfterTaxWealth, "26268.65")
	assertHSAUSD(t, "3b.investAndDefer.wealth", r3b.InvestAndDefer.TerminalAfterTaxWealth, "26051.39")
	assertHSAPtrUSD(t, "3b.netAdvantage", r3b.NetAdvantage, "-217.26")
	if r3b.BreakEvenYear != nil {
		t.Fatalf("3b.breakEvenYear = %d, want nil", *r3b.BreakEvenYear)
	}
	assertHSAPtrUSD(t, "3b.qualifiedMedicalNetAdvantage", r3b.QualifiedMedicalNetAdvantage, "510.51")

	// 3c: Age 65 @ 12% ord -> invest_and_defer wins at year 6
	r3c, err := planning.CompareHSAStrategy(ctx, base(6, 0.12))
	if err != nil {
		t.Fatalf("AC3c failed: %v", err)
	}
	assertHSAUSD(t, "3c.spendNow.wealth", r3c.SpendNow.TerminalAfterTaxWealth, "27739.30")
	assertHSAUSD(t, "3c.investAndDefer.wealth", r3c.InvestAndDefer.TerminalAfterTaxWealth, "27852.85")
	assertHSAPtrUSD(t, "3c.netAdvantage", r3c.NetAdvantage, "113.55")
	if r3c.BreakEvenYear == nil || *r3c.BreakEvenYear != 6 {
		t.Fatalf("3c.breakEvenYear = %v, want 6", r3c.BreakEvenYear)
	}
}

func TestCompareHSAStrategyAC4CashDragAndHYSABasisStepUp(t *testing.T) {
	ctx := context.Background()

	// 4a: Uninvested HSA cash drag reversal
	req4a := ac1HSARequest(t)
	req4a.HSAAnnualReturn = new(0.005)
	r4a, err := planning.CompareHSAStrategy(ctx, req4a)
	if err != nil {
		t.Fatalf("AC4a failed: %v", err)
	}
	assertHSAUSD(t, "4a.spendNow.wealth", r4a.SpendNow.TerminalAfterTaxWealth, "16237.89")
	assertHSAUSD(t, "4a.investAndDefer.wealth", r4a.InvestAndDefer.TerminalAfterTaxWealth, "10511.41")
	assertHSAPtrUSD(t, "4a.netAdvantage", r4a.NetAdvantage, "-5726.48")
	if r4a.BreakEvenYear != nil {
		t.Fatalf("4a.breakEvenYear = %d, want nil", *r4a.BreakEvenYear)
	}

	// 4b: HYSA ordinary interest steps up basis -> $0.00 terminal LTCG
	req4b := planning.HSAStrategyComparisonRequest{
		StartYear:                      new(2026),
		OwnerAge:                       new(40),
		HorizonYears:                   5,
		OpeningHSABalance:              ptrHSAUSD(t, "10000.00"),
		ExistingUnreimbursedReceipts:   ptrHSAUSD(t, "0.00"),
		AnnualEmployerContribution:     ptrHSAUSD(t, "0.00"),
		AnnualEmployeeContribution:     ptrHSAUSD(t, "0.00"),
		AnnualQualifiedMedicalExpenses: ptrHSAUSD(t, "2000.00"),
		HSAAnnualReturn:                new(0.07),
		AlternativeAnnualReturn:        0.04,
		AlternativeAnnualYieldRate:     0.04,
		AlternativeYieldTaxKind:        "ordinary_interest",
		CurrentOrdinaryMarginalRate:    new(0.24),
		LongTermCapitalGainsRate:       0.15,
		TerminalWithdrawalKind:         "qualified_medical",
	}
	r4b, err := planning.CompareHSAStrategy(ctx, req4b)
	if err != nil {
		t.Fatalf("AC4b failed: %v", err)
	}
	assertHSAUSD(t, "4b.cumulativeYieldTaxPaid", r4b.SpendNow.CumulativeYieldTaxPaid, "299.94")
	assertHSAUSD(t, "4b.sideAccountClosingBalance", r4b.SpendNow.SideAccountClosingBalance, "10949.82")
	assertHSAUSD(t, "4b.sideAccountCostBasis", r4b.SpendNow.SideAccountCostBasis, "10949.82")
	assertHSAUSD(t, "4b.sideAccountTerminalTax", r4b.SpendNow.SideAccountTerminalTax, "0.00")
	assertHSAUSD(t, "4b.spendNow.wealth", r4b.SpendNow.TerminalAfterTaxWealth, "12668.75")
	assertHSAUSD(t, "4b.investAndDefer.wealth", r4b.InvestAndDefer.TerminalAfterTaxWealth, "14025.52")
	assertHSAPtrUSD(t, "4b.netAdvantage", r4b.NetAdvantage, "1356.77")
	if r4b.BreakEvenYear == nil || *r4b.BreakEvenYear != 1 {
		t.Fatalf("4b.breakEvenYear = %v, want 1", r4b.BreakEvenYear)
	}
}

func TestCompareHSAStrategyAC5ProrationQMEGrowthMidYearMedicareAndZeroQME(t *testing.T) {
	ctx := context.Background()

	// 5a: Family 7-month floor proration + non-round cents + QME growth
	req5a := planning.HSAStrategyComparisonRequest{
		StartYear:                      new(2026),
		OwnerAge:                       new(40),
		HorizonYears:                   3,
		Coverage:                       "family",
		FirstYearEligibleMonths:        new(7),
		OpeningHSABalance:              ptrHSAUSD(t, "10000.07"),
		ExistingUnreimbursedReceipts:   ptrHSAUSD(t, "500.03"),
		AnnualEmployerContribution:     ptrHSAUSD(t, "1000.00"),
		AnnualEmployeeContribution:     ptrHSAUSD(t, "5000.00"),
		ContributionChannel:            "payroll_section_125",
		PayrollFICARate:                new(0.0765),
		AnnualQualifiedMedicalExpenses: ptrHSAUSD(t, "1234.57"),
		AnnualMedicalExpenseGrowthRate: new(0.035),
		HSAAnnualReturn:                new(0.065),
		AlternativeAnnualReturn:        0.065,
		AlternativeAnnualYieldRate:     0.0175,
		AlternativeYieldTaxKind:        "qualified_dividend",
		CurrentOrdinaryMarginalRate:    new(0.22),
		LongTermCapitalGainsRate:       0.15,
		TerminalWithdrawalKind:         "qualified_medical",
	}
	r5a, err := planning.CompareHSAStrategy(ctx, req5a)
	if err != nil {
		t.Fatalf("AC5a failed: %v", err)
	}
	assertHSABalanceKnown(t, "5a.yr1.statutoryLimit", r5a.Years[0].StatutoryLimit, "5104.16")
	assertHSAUSD(t, "5a.yr1.allowedEmployee", r5a.Years[0].AllowedEmployeeContribution, "4104.16")
	assertHSAUSD(t, "5a.yr1.excessCapped", r5a.Years[0].ExcessContributionCapped, "895.84")
	assertHSAUSD(t, "5a.yr1.qme", r5a.Years[0].QualifiedMedicalExpense, "1234.57")
	assertHSAUSD(t, "5a.yr2.qme", r5a.Years[1].QualifiedMedicalExpense, "1277.78")
	assertHSAUSD(t, "5a.yr3.qme", r5a.Years[2].QualifiedMedicalExpense, "1322.50")
	assertHSAPtrUSD(t, "5a.totalQME", r5a.TotalQualifiedMedicalExpenses, "3834.85")
	assertHSAUSD(t, "5a.federalIncomeTaxSaved", r5a.Contributions.FederalIncomeTaxSaved, "3102.92")
	assertHSAUSD(t, "5a.payrollFicaTaxSaved", r5a.Contributions.PayrollFICATaxSaved, "1078.97")
	assertHSAUSD(t, "5a.spendNow.wealth", r5a.SpendNow.TerminalAfterTaxWealth, "31362.60")
	assertHSAUSD(t, "5a.investAndDefer.wealth", r5a.InvestAndDefer.TerminalAfterTaxWealth, "31440.49")
	assertHSAPtrUSD(t, "5a.netAdvantage", r5a.NetAdvantage, "77.89")

	// 5b: Mid-year age-65 Medicare enrollment
	req5b := ac1HSARequest(t)
	req5b.OwnerAge = new(65)
	req5b.MedicareEnrollmentAge = new(65)
	req5b.Coverage = "self_only"
	req5b.FirstYearEligibleMonths = new(6)
	req5b.HorizonYears = 2
	r5b, err := planning.CompareHSAStrategy(ctx, req5b)
	if err != nil {
		t.Fatalf("AC5b failed: %v", err)
	}
	assertHSABalanceKnown(t, "5b.yr1.statutoryLimit", r5b.Years[0].StatutoryLimit, "2700.00")
	assertHSABalanceKnown(t, "5b.yr2.statutoryLimit", r5b.Years[1].StatutoryLimit, "0.00")

	// 5c: Zero-QME tie
	req5c := ac1HSARequest(t)
	req5c.AnnualQualifiedMedicalExpenses = ptrHSAUSD(t, "0.00")
	r5c, err := planning.CompareHSAStrategy(ctx, req5c)
	if err != nil {
		t.Fatalf("AC5c failed: %v", err)
	}
	assertHSAPtrUSD(t, "5c.netAdvantage", r5c.NetAdvantage, "0.00")
	if r5c.BreakEvenYear != nil {
		t.Fatalf("5c.breakEvenYear = %d, want nil", *r5c.BreakEvenYear)
	}
}

func TestCompareHSAStrategyAC6BoundariesAndPrecedence(t *testing.T) {
	ctx := context.Background()

	// (a) CA and NJ unsupported; TX complete
	for _, st := range []string{"CA", "NJ"} {
		req := ac1HSARequest(t)
		req.State = st
		res, err := planning.CompareHSAStrategy(ctx, req)
		if err != nil {
			t.Fatalf("state=%s failed: %v", st, err)
		}
		if res.Status != "unsupported" {
			t.Fatalf("state=%s status = %q, want unsupported", st, res.Status)
		}
		if len(res.Issues) != 1 || res.Issues[0].Code != "state_hsa_nonconformity" || res.Issues[0].Pointer != "/state" {
			t.Fatalf("state=%s unexpected issues: %+v", st, res.Issues)
		}
		if len(res.Years) != 0 || res.SpendNow != nil || res.InvestAndDefer != nil || res.NetAdvantage != nil {
			t.Fatalf("state=%s should omit comparative fields and years", st)
		}
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("marshal non-complete: %v", err)
		}
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("unmarshal non-complete: %v", err)
		}
		for _, forbidden := range []string{"spendNow", "investAndDefer", "netAdvantage", "breakEvenYear", "contributions", "totalQualifiedMedicalExpenses", "qualifiedMedicalNetAdvantage", "shoeboxThenNonQualifiedNetAdvantage"} {
			if _, exists := obj[forbidden]; exists {
				t.Errorf("non-complete JSON should omit %q", forbidden)
			}
		}
	}
	reqTX := ac1HSARequest(t)
	reqTX.State = "TX"
	if resTX, err := planning.CompareHSAStrategy(ctx, reqTX); err != nil || resTX.Status != "complete" {
		t.Fatalf("state=TX got status=%q err=%v, want complete", resTX.Status, err)
	}

	// (b) Unsupported tax year 2027
	req2027 := ac1HSARequest(t)
	req2027.StartYear = new(2027)
	res2027, err := planning.CompareHSAStrategy(ctx, req2027)
	if err != nil || res2027.Status != "unsupported" || len(res2027.Issues) != 1 || res2027.Issues[0].Code != "unsupported_tax_year" || res2027.Issues[0].Pointer != "/startYear" {
		t.Fatalf("startYear=2027 got %+v err=%v", res2027, err)
	}

	// (c) requiredTaxTreatments
	reqTreat := ac1HSARequest(t)
	reqTreat.RequiredTaxTreatments = []string{"niit", "spousal_hsa_allocation"}
	resTreat, err := planning.CompareHSAStrategy(ctx, reqTreat)
	if err != nil || resTreat.Status != "unsupported" || len(resTreat.Issues) != 2 ||
		resTreat.Issues[0].Pointer != "/requiredTaxTreatments/0" || resTreat.Issues[1].Pointer != "/requiredTaxTreatments/1" {
		t.Fatalf("requiredTaxTreatments got %+v err=%v", resTreat, err)
	}

	// (d) employee contrib without coverage & contributionChannel
	reqD := ac1HSARequest(t)
	reqD.AnnualEmployeeContribution = ptrHSAUSD(t, "1000.00")
	resD, err := planning.CompareHSAStrategy(ctx, reqD)
	if err != nil || resD.Status != "insufficient_input" || len(resD.Issues) != 2 ||
		resD.Issues[0].Pointer != "/coverage" || resD.Issues[1].Pointer != "/contributionChannel" {
		t.Fatalf("missing coverage/channel got %+v err=%v", resD, err)
	}

	// (e) payroll_section_125 without payrollFicaRate
	reqE := ac1HSARequest(t)
	reqE.Coverage = "self_only"
	reqE.AnnualEmployeeContribution = ptrHSAUSD(t, "1000.00")
	reqE.ContributionChannel = "payroll_section_125"
	resE, err := planning.CompareHSAStrategy(ctx, reqE)
	if err != nil || resE.Status != "insufficient_input" || len(resE.Issues) != 1 || resE.Issues[0].Pointer != "/payrollFicaRate" {
		t.Fatalf("missing payrollFicaRate got %+v err=%v", resE, err)
	}

	// (f) shoebox_then_nonqualified without horizonOrdinaryMarginalRate
	reqF := ac1HSARequest(t)
	reqF.TerminalWithdrawalKind = "shoebox_then_nonqualified"
	resF, err := planning.CompareHSAStrategy(ctx, reqF)
	if err != nil || resF.Status != "insufficient_input" || len(resF.Issues) != 1 || resF.Issues[0].Pointer != "/horizonOrdinaryMarginalRate" {
		t.Fatalf("missing horizonOrdinaryMarginalRate got %+v err=%v", resF, err)
	}

	// (g) Precedence: unsupported (CA) wins over insufficient_input (missing coverage)
	reqG := ac1HSARequest(t)
	reqG.State = "CA"
	reqG.AnnualEmployeeContribution = ptrHSAUSD(t, "1000.00")
	resG, err := planning.CompareHSAStrategy(ctx, reqG)
	if err != nil || resG.Status != "unsupported" || len(resG.Issues) != 1 || resG.Issues[0].Pointer != "/state" {
		t.Fatalf("precedence CA+missing coverage got %+v err=%v", resG, err)
	}

	// (h) invalid_input boundaries with exact RFC 6901 pointers
	invalidCases := []struct {
		name    string
		mutate  func(*planning.HSAStrategyComparisonRequest)
		pointer string
	}{
		{
			name:    "yield_gt_return",
			mutate:  func(r *planning.HSAStrategyComparisonRequest) { r.AlternativeAnnualYieldRate = 0.08 },
			pointer: "/alternativeAnnualYieldRate",
		},
		{
			name: "direct_with_fica",
			mutate: func(r *planning.HSAStrategyComparisonRequest) {
				r.ContributionChannel = "direct_form_8889"
				r.PayrollFICARate = new(0.0765)
			},
			pointer: "/payrollFicaRate",
		},
		{
			name:    "invalid_state",
			mutate:  func(r *planning.HSAStrategyComparisonRequest) { r.State = "XX" },
			pointer: "/state",
		},
		{
			name: "eligible_months_after_medicare_age",
			mutate: func(r *planning.HSAStrategyComparisonRequest) {
				r.OwnerAge = new(66)
				r.MedicareEnrollmentAge = new(65)
				r.FirstYearEligibleMonths = new(6)
			},
			pointer: "/firstYearEligibleMonths",
		},
		{
			name:    "negative_opening_balance",
			mutate:  func(r *planning.HSAStrategyComparisonRequest) { r.OpeningHSABalance = ptrHSAUSD(t, "-1.00") },
			pointer: "/openingHsaBalance",
		},
		{
			name:    "unknown_required_tax_treatment",
			mutate:  func(r *planning.HSAStrategyComparisonRequest) { r.RequiredTaxTreatments = []string{"not_a_code"} },
			pointer: "/requiredTaxTreatments/0",
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			req := ac1HSARequest(t)
			tc.mutate(&req)
			_, err := planning.CompareHSAStrategy(ctx, req)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			ptr, ok := planning.InputPointer(err)
			if !ok || ptr != tc.pointer {
				t.Fatalf("pointer = %q (ok=%v), want %q (err=%v)", ptr, ok, tc.pointer, err)
			}
		})
	}

	// Unknown JSON field rejected at RFC 6901 pointer
	var dec planning.HSAStrategyComparisonRequest
	err = json.Unmarshal([]byte(`{"startYear":2026,"unknownField":1}`), &dec)
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unknown JSON field, got %v", err)
	}
	if ptr, _ := planning.InputPointer(err); ptr != "/unknownField" {
		t.Fatalf("unknown field pointer = %q, want /unknownField", ptr)
	}
}

func TestHouseholdCompareHSAStrategySavedAccountAndScenario(t *testing.T) {
	ctx := context.Background()
	stores := []struct {
		name string
		open func(t *testing.T) *planning.Household
	}{
		{
			name: "memory",
			open: func(t *testing.T) *planning.Household {
				h, err := planning.WithStore(memory.New())
				if err != nil {
					t.Fatalf("open memory household: %v", err)
				}
				return h
			},
		},
		{
			name: "sqlite",
			open: func(t *testing.T) *planning.Household {
				requireSQLite(t)
				h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "household.sqlite"))
				if err != nil {
					t.Fatalf("open sqlite household: %v", err)
				}
				return h
			},
		},
	}

	for _, st := range stores {
		t.Run(st.name, func(t *testing.T) {
			h := st.open(t)
			defer h.Close()

			// 1. Save an active HSA investment account and verify exact parity with inline AC1.
			_, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "main-hsa",
					Name:        "Main HSA",
					Owners:      []string{"Alex"},
					Institution: "Fidelity",
					Kind:        "hsa",
					AsOf:        "2025-12-31",
					Balance:     planning.KnownBalance(mustHSAUSD(t, "10000.00")),
				},
			})
			if err != nil {
				t.Fatalf("SaveInvestmentAccount(main-hsa): %v", err)
			}

			inlineRes, err := planning.CompareHSAStrategy(ctx, ac1HSARequest(t))
			if err != nil {
				t.Fatalf("inline AC1: %v", err)
			}
			savedAcctReq := ac1HSARequest(t)
			savedAcctReq.HSAAccountID = "main-hsa"
			savedAcctReq.OpeningHSABalance = nil
			savedAcctRes, err := h.CompareHSAStrategy(ctx, savedAcctReq)
			if err != nil {
				t.Fatalf("Household.CompareHSAStrategy(hsaAccountId): %v", err)
			}
			if !reflect.DeepEqual(savedAcctRes, inlineRes) {
				t.Fatalf("saved HSA account result differs from inline:\ngot:  %+v\nwant: %+v", savedAcctRes, inlineRes)
			}

			// Standalone rejects hsaAccountId.
			if _, err := planning.CompareHSAStrategy(ctx, savedAcctReq); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for standalone hsaAccountId, got %v", err)
			}

			// Unknown saved HSA balance returns insufficient_input at /hsaAccountId.
			_, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "unknown-hsa",
					Name:        "Unknown HSA",
					Owners:      []string{"Alex"},
					Institution: "Fidelity",
					Kind:        "hsa",
					Balance:     planning.Balance{},
				},
			})
			if err != nil {
				t.Fatalf("SaveInvestmentAccount(unknown-hsa): %v", err)
			}
			unkReq := savedAcctReq
			unkReq.HSAAccountID = "unknown-hsa"
			unkRes, err := h.CompareHSAStrategy(ctx, unkReq)
			if err != nil || unkRes.Status != "insufficient_input" || len(unkRes.Issues) != 1 || unkRes.Issues[0].Pointer != "/hsaAccountId" {
				t.Fatalf("unknown saved HSA balance got %+v err=%v", unkRes, err)
			}

			// Non-HSA saved account rejected at /hsaAccountId.
			_, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "taxable",
					Name:        "Taxable",
					Owners:      []string{"Alex"},
					Institution: "Fidelity",
					Kind:        "brokerage",
					AsOf:        "2025-12-31",
					Balance:     planning.KnownBalance(mustHSAUSD(t, "5000.00")),
				},
			})
			if err != nil {
				t.Fatalf("SaveInvestmentAccount(taxable): %v", err)
			}
			wrongKindReq := savedAcctReq
			wrongKindReq.HSAAccountID = "taxable"
			if _, err := h.CompareHSAStrategy(ctx, wrongKindReq); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for non-HSA account, got %v", err)
			}

			// Missing saved account returns household.ErrNotFound.
			missAcctReq := savedAcctReq
			missAcctReq.HSAAccountID = "no-such-hsa"
			if _, err := h.CompareHSAStrategy(ctx, missAcctReq); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound for missing HSA account, got %v", err)
			}

			// 2. Save a scenario with householdBenefits HSA account and verify exact parity with inline AC2.
			covSelf := planning.HouseholdBenefitsAccountsHSACoverageKindSelf
			plan := planning.Plan{
				Years: 1,
				Cash: &planning.Cash{
					InitialValue: mustHSAUSD(t, "5000.00"),
				},
				Stocks: planning.Stocks{
					InitialValue:           mustHSAUSD(t, "25000.00"),
					AnnualAppreciationRate: 0.07,
				},
				HouseholdBenefits: &planning.HouseholdBenefits{
					FirstCalendarYear:    2026,
					OrdinaryMarginalRate: new(0.24),
					Accounts: []planning.BenefitAccount{
						{
							ID:             "alex-hsa",
							OwnerID:        "Alex",
							Kind:           planning.HouseholdBenefitsAccountsKindKindHSA,
							BirthDate:      "1972-06-15",
							OpeningBalance: mustHSAUSD(t, "15000.00"),
							AnnualReturn:   0.07,
							HSACoverage:    &covSelf,
							EligibleMonths: new(planning.Integer(12)),
							Events: []planning.BenefitAccountEvent{
								{
									Year:     2026,
									Month:    1,
									Employer: ptrHSAUSD(t, "1000.00"),
									Employee: ptrHSAUSD(t, "4400.00"),
								},
							},
						},
					},
				},
			}
			if _, err := h.CreateScenario(ctx, "hsa-base", plan); err != nil {
				t.Fatalf("CreateScenario(hsa-base): %v", err)
			}

			scenReq := planning.HSAStrategyComparisonRequest{
				Scenario:                       "hsa-base",
				HorizonYears:                   12,
				ExistingUnreimbursedReceipts:   ptrHSAUSD(t, "1500.00"),
				ContributionChannel:            "payroll_section_125",
				PayrollFICARate:                new(0.0765),
				AnnualQualifiedMedicalExpenses: ptrHSAUSD(t, "2000.00"),
				AlternativeAnnualReturn:        0.07,
				AlternativeAnnualYieldRate:     0.02,
				AlternativeYieldTaxKind:        "qualified_dividend",
				LongTermCapitalGainsRate:       0.15,
				TerminalWithdrawalKind:         "qualified_medical",
			}
			scenRes, err := h.CompareHSAStrategy(ctx, scenReq)
			if err != nil {
				t.Fatalf("Household.CompareHSAStrategy(scenario): %v", err)
			}
			if scenRes.Status != "complete" {
				t.Fatalf("scenario status = %q, want complete (%+v)", scenRes.Status, scenRes.Issues)
			}
			assertHSAPtrUSD(t, "scenario.netAdvantage", scenRes.NetAdvantage, "2286.59")
			assertHSAUSD(t, "scenario.payrollFicaTaxSaved", scenRes.Contributions.PayrollFICATaxSaved, "3626.10")

			// Standalone rejects scenario.
			if _, err := planning.CompareHSAStrategy(ctx, scenReq); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for standalone scenario, got %v", err)
			}

			// Missing scenario returns ErrScenarioNotFound.
			missScen := scenReq
			missScen.Scenario = "missing-scenario"
			if _, err := h.CompareHSAStrategy(ctx, missScen); !errors.Is(err, planning.ErrScenarioNotFound) {
				t.Fatalf("expected ErrScenarioNotFound for missing scenario, got %v", err)
			}

			// Both hsaAccountId and openingHsaBalance (without scenario) rejected.
			bothReq := ac1HSARequest(t)
			bothReq.HSAAccountID = "main-hsa"
			if _, err := h.CompareHSAStrategy(ctx, bothReq); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for hsaAccountId + openingHsaBalance, got %v", err)
			}

			// Archived saved HSA account rejected at /hsaAccountId.
			_, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "old-hsa",
					Name:        "Old HSA",
					Owners:      []string{"Alex"},
					Institution: "Fidelity",
					Kind:        "hsa",
					AsOf:        "2025-12-31",
					Balance:     planning.KnownBalance(mustHSAUSD(t, "5000.00")),
					Archived:    true,
				},
			})
			if err != nil {
				t.Fatalf("SaveInvestmentAccount(old-hsa): %v", err)
			}
			archReq := savedAcctReq
			archReq.HSAAccountID = "old-hsa"
			if _, err := h.CompareHSAStrategy(ctx, archReq); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for archived HSA account, got %v", err)
			}

			// Multi-HSA scenario requires hsaAccountId disambiguation; supplying it selects the matching account.
			multiHB := *plan.HouseholdBenefits
			multiHB.Accounts = append([]planning.BenefitAccount(nil), plan.HouseholdBenefits.Accounts...)
			multiHB.Accounts = append(multiHB.Accounts, planning.BenefitAccount{
				ID:             "second-hsa",
				OwnerID:        "Alex",
				Kind:           planning.HouseholdBenefitsAccountsKindKindHSA,
				BirthDate:      "1972-06-15",
				OpeningBalance: mustHSAUSD(t, "10000.00"),
				AnnualReturn:   0.07,
				HSACoverage:    &covSelf,
				EligibleMonths: new(planning.Integer(12)),
			})
			multiPlan := plan
			multiPlan.HouseholdBenefits = &multiHB
			if _, err := h.CreateScenario(ctx, "hsa-multi", multiPlan); err != nil {
				t.Fatalf("CreateScenario(hsa-multi): %v", err)
			}
			multiReq := scenReq
			multiReq.Scenario = "hsa-multi"
			if _, err := h.CompareHSAStrategy(ctx, multiReq); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for ambiguous multi-HSA scenario, got %v", err)
			}
			multiReq.HSAAccountID = "alex-hsa"
			multiRes, err := h.CompareHSAStrategy(ctx, multiReq)
			if err != nil || multiRes.Status != "complete" {
				t.Fatalf("multi-HSA disambiguated failed: %+v (%v)", multiRes, err)
			}
			assertHSAPtrUSD(t, "multi.netAdvantage", multiRes.NetAdvantage, "2286.59")

			// Scenario inheriting CA state returns unsupported state_hsa_nonconformity.
			caPlan := plan
			caPlan.HouseholdCashFlow = &planning.HouseholdCashFlow{StateCode: new("CA")}
			if _, err := h.CreateScenario(ctx, "hsa-ca", caPlan); err != nil {
				t.Fatalf("CreateScenario(hsa-ca): %v", err)
			}
			caReq := scenReq
			caReq.Scenario = "hsa-ca"
			caRes, err := h.CompareHSAStrategy(ctx, caReq)
			if err != nil || caRes.Status != "unsupported" || len(caRes.Issues) != 1 || caRes.Issues[0].Code != "state_hsa_nonconformity" {
				t.Fatalf("CA scenario got %+v err=%v", caRes, err)
			}
		})
	}

	// Off-grid 7-decimal rate rejected at JSON decode with RFC 6901 pointer.
	var offGrid planning.HSAStrategyComparisonRequest
	err := json.Unmarshal([]byte(`{
		"startYear": 2026,
		"ownerAge": 40,
		"horizonYears": 10,
		"openingHsaBalance": {"currency": "USD", "amount": "10000.00"},
		"existingUnreimbursedReceipts": {"currency": "USD", "amount": "0.00"},
		"annualEmployerContribution": {"currency": "USD", "amount": "0.00"},
		"annualEmployeeContribution": {"currency": "USD", "amount": "0.00"},
		"annualQualifiedMedicalExpenses": {"currency": "USD", "amount": "2000.00"},
		"hsaAnnualReturn": 0.0700001,
		"alternativeAnnualReturn": 0.07,
		"alternativeAnnualYieldRate": 0.02,
		"alternativeYieldTaxKind": "qualified_dividend",
		"currentOrdinaryMarginalRate": 0.22,
		"longTermCapitalGainsRate": 0.15,
		"terminalWithdrawalKind": "qualified_medical"
	}`), &offGrid)
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for off-grid rate, got %v", err)
	}
	if ptr, _ := planning.InputPointer(err); ptr != "/hsaAnnualReturn" {
		t.Fatalf("off-grid rate pointer = %q, want /hsaAnnualReturn", ptr)
	}
}

func TestCompareHSAStrategyDualSpouseForm8889AndSavedScenarios(t *testing.T) {
	ctx := t.Context()
	startYear := 2026
	age54 := 54
	age55 := 55
	age64 := 64
	medicare65 := 65
	zero := planning.USDFromCents(0)
	hsaRet := 0.07
	ordRate := 0.22
	fica := 0.0765
	qme := planning.USDFromCents(200000)

	baseCoupleReq := func(primaryAge, spouseAge, horizon int, primaryEmp, primaryEE, spouseEmp, spouseEE planning.USD) planning.HSAStrategyComparisonRequest {
		pAge := primaryAge
		return planning.HSAStrategyComparisonRequest{
			StartYear:                      &startYear,
			OwnerAge:                       &pAge,
			HorizonYears:                   horizon,
			Coverage:                       "family",
			MedicareEnrollmentAge:          &medicare65,
			OpeningHSABalance:              &zero,
			ExistingUnreimbursedReceipts:   &zero,
			AnnualEmployerContribution:     &primaryEmp,
			AnnualEmployeeContribution:     &primaryEE,
			ContributionChannel:            "payroll_section_125",
			PayrollFICARate:                &fica,
			AnnualQualifiedMedicalExpenses: &qme,
			HSAAnnualReturn:                &hsaRet,
			AlternativeAnnualReturn:        0.07,
			AlternativeAnnualYieldRate:     0.02,
			AlternativeYieldTaxKind:        "qualified_dividend",
			CurrentOrdinaryMarginalRate:    &ordRate,
			LongTermCapitalGainsRate:       0.15,
			TerminalWithdrawalKind:         "qualified_medical",
			RequiredTaxTreatments:          []string{"spousal_hsa_allocation"},
			Spouse: &planning.HSAStrategySpouseInput{
				OwnerAge:                   spouseAge,
				MedicareEnrollmentAge:      &medicare65,
				AnnualEmployerContribution: &spouseEmp,
				AnnualEmployeeContribution: &spouseEE,
				ContributionChannel:        "payroll_section_125",
				PayrollFICARate:            &fica,
			},
		}
	}

	// 1. Age 54 / Age 55 catch-up isolation:
	// Default 50/50 split of $8,750 = $4,375 each.
	// Primary (age 54) cap = $4,375 (cannot use spouse's $1,000 catch-up); wants $5,000 -> $625 capped.
	// Spouse (age 55) cap = $4,375 + $1,000 = $5,375; wants $5,000 -> full $5,000 allowed.
	req5455 := baseCoupleReq(age54, age55, 1, zero, planning.USDFromCents(500000), zero, planning.USDFromCents(500000))
	res5455, err := planning.CompareHSAStrategy(ctx, req5455)
	if err != nil || res5455.Status != "complete" {
		t.Fatalf("dual-spouse 54/55 failed: %+v (%v)", res5455, err)
	}
	for _, ex := range res5455.Exclusions {
		if ex == "spousal_hsa_allocation" {
			t.Fatalf("spousal_hsa_allocation should be omitted from exclusions when spouse is supplied: %v", res5455.Exclusions)
		}
	}
	if lim, known := res5455.Years[0].StatutoryLimit.Value(); !known || lim.Cents() != 975000 {
		t.Fatalf("expected combined statutory limit $9,750.00, got %+v", res5455.Years[0].StatutoryLimit)
	}
	if res5455.Years[0].AllowedEmployeeContribution.Cents() != 937500 || res5455.Years[0].ExcessContributionCapped.Cents() != 62500 {
		t.Fatalf("expected $9,375.00 allowed and $625.00 excess capped, got %+v", res5455.Years[0])
	}

	// 2. Age 55 / Age 55 dual catch-up: $5,375 each = $10,750 combined, $0 excess.
	req5555 := baseCoupleReq(age55, age55, 1, zero, planning.USDFromCents(537500), zero, planning.USDFromCents(537500))
	res5555, err := planning.CompareHSAStrategy(ctx, req5555)
	if err != nil || res5555.Status != "complete" {
		t.Fatalf("dual-spouse 55/55 failed: %+v (%v)", res5555, err)
	}
	if lim, known := res5555.Years[0].StatutoryLimit.Value(); !known || lim.Cents() != 1075000 {
		t.Fatalf("expected combined statutory limit $10,750.00, got %+v", res5555.Years[0].StatutoryLimit)
	}
	if res5555.Years[0].AllowedEmployeeContribution.Cents() != 1075000 || res5555.Years[0].ExcessContributionCapped.Cents() != 0 {
		t.Fatalf("expected $10,750.00 allowed and $0.00 excess, got %+v", res5555.Years[0])
	}

	// 3. Custom primaryFamilyLimitShare ($8,750 to primary age 54; spouse age 55 retains own $1,000 catch-up).
	fullFamily := planning.USDFromCents(875000)
	reqCustom := baseCoupleReq(age54, age55, 1, zero, planning.USDFromCents(875000), zero, planning.USDFromCents(100000))
	reqCustom.Spouse.PrimaryFamilyLimitShare = &fullFamily
	resCustom, err := planning.CompareHSAStrategy(ctx, reqCustom)
	if err != nil || resCustom.Status != "complete" {
		t.Fatalf("dual-spouse custom share failed: %+v (%v)", resCustom, err)
	}
	if resCustom.Years[0].AllowedEmployeeContribution.Cents() != 975000 || resCustom.Years[0].ExcessContributionCapped.Cents() != 0 {
		t.Fatalf("expected $9,750.00 allowed and $0.00 excess with full primary share + spouse catch-up, got %+v", resCustom.Years[0])
	}
	overShare := planning.USDFromCents(875001)
	reqOver := reqCustom
	reqOver.Spouse.PrimaryFamilyLimitShare = &overShare
	if _, err := planning.CompareHSAStrategy(ctx, reqOver); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for primaryFamilyLimitShare > $8,750, got %v", err)
	} else if ptr, _ := planning.InputPointer(err); ptr != "/spouse/primaryFamilyLimitShare" {
		t.Fatalf("expected /spouse/primaryFamilyLimitShare pointer, got %q", ptr)
	}

	// 4. Asymmetric Medicare cessation: primary age 64, spouse age 65.
	// Year 1: primary gets full family + catch-up = $9,750, spouse gets $0 (enrolled in Medicare).
	// Year 2: primary turns 65 -> both $0.
	reqMed := baseCoupleReq(age64, age55+10, 2, zero, planning.USDFromCents(975000), zero, planning.USDFromCents(100000))
	resMed, err := planning.CompareHSAStrategy(ctx, reqMed)
	if err != nil || resMed.Status != "complete" {
		t.Fatalf("asymmetric Medicare cessation failed: %+v (%v)", resMed, err)
	}
	if lim0, _ := resMed.Years[0].StatutoryLimit.Value(); lim0.Cents() != 975000 {
		t.Fatalf("expected year 1 limit $9,750.00, got %s", lim0)
	}
	if resMed.Years[0].AllowedEmployeeContribution.Cents() != 975000 || resMed.Years[0].ExcessContributionCapped.Cents() != 100000 {
		t.Fatalf("expected year 1 $9,750.00 allowed and $1,000.00 spouse excess capped, got %+v", resMed.Years[0])
	}
	if lim1, _ := resMed.Years[1].StatutoryLimit.Value(); lim1.Cents() != 0 || resMed.Years[1].AllowedEmployeeContribution.Cents() != 0 {
		t.Fatalf("expected year 2 limit and allowed $0.00, got %+v", resMed.Years[1])
	}

	// 5. Saved scenario with SpousalHSAAllocation: clean 2-spouse resolution + fail-closed unsupported guards.
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	const basePlanJSON = `{"age":54,"retirementAge":65,"years":2,"lifeExpectancy":90,"desiredAnnualSpend":{"currency":"USD","amount":"60000.00"},"safeWithdrawalRate":0.04,"cash":{"initialValue":{"currency":"USD","amount":"10000.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0},"stocks":{"initialValue":{"currency":"USD","amount":"50000.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0.07}}`
	var couplePlan planning.Plan
	if err := json.Unmarshal([]byte(basePlanJSON), &couplePlan); err != nil {
		t.Fatal(err)
	}
	famCov := planning.HouseholdBenefitsAccountsHSACoverageKindFamily
	ee5000 := planning.USDFromCents(500000)
	couplePlan.HouseholdBenefits = &planning.HouseholdBenefits{
		FirstCalendarYear:    2026,
		OrdinaryMarginalRate: &ordRate,
		Accounts: []planning.BenefitAccount{
			{
				ID:             "alex-hsa",
				OwnerID:        "alex",
				Kind:           planning.HouseholdBenefitsAccountsKindKindHSA,
				BirthDate:      "1972-03-15", // age 54 in 2026
				OpeningBalance: planning.USDFromCents(1000000),
				AnnualReturn:   0.07,
				HSACoverage:    &famCov,
				Events:         []planning.BenefitAccountEvent{{Year: 2026, Month: 1, Employee: &ee5000}},
			},
			{
				ID:             "blair-hsa",
				OwnerID:        "blair",
				Kind:           planning.HouseholdBenefitsAccountsKindKindHSA,
				BirthDate:      "1971-04-10", // age 55 in 2026
				OpeningBalance: planning.USDFromCents(500000),
				AnnualReturn:   0.07,
				HSACoverage:    &famCov,
				Events:         []planning.BenefitAccountEvent{{Year: 2026, Month: 1, Employee: &ee5000}},
			},
		},
		SpousalHSAAllocation: &planning.SpousalHSAAllocation{
			Year: 2026,
			Spouses: []planning.HSASpouse{
				{OwnerID: "alex", Coverage: []planning.HSACoveragePeriod{{StartMonth: 1, EndMonth: 12, Coverage: planning.HSAEligibilityFamily}}},
				{OwnerID: "blair", Coverage: []planning.HSACoveragePeriod{{StartMonth: 1, EndMonth: 12, Coverage: planning.HSAEligibilityFamily}}},
			},
		},
	}
	if _, err := h.CreateScenario(ctx, "couple-hsa", couplePlan); err != nil {
		t.Fatal(err)
	}

	scenReq := planning.HSAStrategyComparisonRequest{
		Scenario:                       "couple-hsa",
		HorizonYears:                   1,
		ExistingUnreimbursedReceipts:   &zero,
		ContributionChannel:            "payroll_section_125",
		PayrollFICARate:                &fica,
		AnnualQualifiedMedicalExpenses: &qme,
		AlternativeAnnualReturn:        0.07,
		AlternativeAnnualYieldRate:     0.02,
		AlternativeYieldTaxKind:        "qualified_dividend",
		LongTermCapitalGainsRate:       0.15,
		TerminalWithdrawalKind:         "qualified_medical",
	}
	scenRes, err := h.CompareHSAStrategy(ctx, scenReq)
	if err != nil || scenRes.Status != "complete" {
		t.Fatalf("saved spousal scenario failed: %+v (%v)", scenRes, err)
	}
	// Must enforce $4,375 cap on Alex (age 54, $625 excess) and $5,000 allowed on Blair (age 55), NOT $8,750 on one owner.
	if lim, _ := scenRes.Years[0].StatutoryLimit.Value(); lim.Cents() != 975000 {
		t.Fatalf("expected saved spousal limit $9,750.00, got %s", lim)
	}
	if scenRes.Years[0].AllowedEmployeeContribution.Cents() != 937500 || scenRes.Years[0].ExcessContributionCapped.Cents() != 62500 {
		t.Fatalf("expected saved spousal $9,375.00 allowed and $625.00 excess, got %+v", scenRes.Years[0])
	}

	// Selecting a single hsaAccountId from a SpousalHSAAllocation scenario must fail closed (status: unsupported).
	singleIDReq := scenReq
	singleIDReq.HSAAccountID = "alex-hsa"
	singleIDRes, err := h.CompareHSAStrategy(ctx, singleIDReq)
	if err != nil || singleIDRes.Status != "unsupported" || len(singleIDRes.Issues) != 1 || singleIDRes.Issues[0].Code != "spousal_hsa_allocation" {
		t.Fatalf("expected unsupported spousal_hsa_allocation when pinning single hsaAccountId, got %+v (%v)", singleIDRes, err)
	}

	// Mixed self/family mid-year transition in SpousalHSAAllocation must also fail closed (status: unsupported).
	mixedPlan := couplePlan
	mixedBenefits := *couplePlan.HouseholdBenefits
	mixedAccounts := append([]planning.BenefitAccount(nil), couplePlan.HouseholdBenefits.Accounts...)
	mixedAccounts[0].HSACoverage = nil
	mixedBenefits.Accounts = mixedAccounts
	mixedBenefits.SpousalHSAAllocation = &planning.SpousalHSAAllocation{
		Year: 2026,
		Spouses: []planning.HSASpouse{
			{OwnerID: "alex", Coverage: []planning.HSACoveragePeriod{
				{StartMonth: 1, EndMonth: 6, Coverage: planning.HSAEligibilitySelf},
				{StartMonth: 7, EndMonth: 12, Coverage: planning.HSAEligibilityFamily},
			}},
			{OwnerID: "blair", Coverage: []planning.HSACoveragePeriod{
				{StartMonth: 1, EndMonth: 12, Coverage: planning.HSAEligibilityFamily},
			}},
		},
	}
	mixedPlan.HouseholdBenefits = &mixedBenefits
	if _, err := h.CreateScenario(ctx, "couple-mixed-hsa", mixedPlan); err != nil {
		t.Fatal(err)
	}
	mixedReq := scenReq
	mixedReq.Scenario = "couple-mixed-hsa"
	mixedRes, err := h.CompareHSAStrategy(ctx, mixedReq)
	if err != nil || mixedRes.Status != "unsupported" || len(mixedRes.Issues) != 1 || mixedRes.Issues[0].Code != "spousal_hsa_allocation" {
		t.Fatalf("expected unsupported spousal_hsa_allocation for mixed self/family coverage, got %+v (%v)", mixedRes, err)
	}

	// 6. Straddling age 65: shoebox_then_nonqualified fails closed (unsupported), and
	// qualified_medical with horizonOrdinaryMarginalRate leaves shoeboxThenNonQualifiedNetAdvantage unknown.
	horizonOrd := 0.22
	straddleReq := baseCoupleReq(66, 55, 1, zero, zero, zero, zero)
	straddleReq.OpeningHSABalance = &zero
	spouseBal := planning.USDFromCents(5000000)
	straddleReq.Spouse.OpeningHSABalance = &spouseBal
	straddleReq.HorizonOrdinaryMarginalRate = &horizonOrd
	straddleReq.TerminalWithdrawalKind = "shoebox_then_nonqualified"
	straddleRes, err := planning.CompareHSAStrategy(ctx, straddleReq)
	if err != nil || straddleRes.Status != "unsupported" || len(straddleRes.Issues) != 1 || straddleRes.Issues[0].Code != "spousal_age_65_penalty_mismatch" {
		t.Fatalf("expected unsupported spousal_age_65_penalty_mismatch when straddling age 65, got %+v (%v)", straddleRes, err)
	}
	straddleQualReq := straddleReq
	straddleQualReq.TerminalWithdrawalKind = "qualified_medical"
	straddleQualRes, err := planning.CompareHSAStrategy(ctx, straddleQualReq)
	if err != nil || straddleQualRes.Status != "complete" {
		t.Fatalf("expected complete for qualified_medical straddling age 65, got %+v (%v)", straddleQualRes, err)
	}
	if _, known := straddleQualRes.ShoeboxThenNonQualifiedNetAdvantage.Value(); known {
		t.Fatalf("expected unknown shoeboxThenNonQualifiedNetAdvantage when straddling age 65 at horizon, got %+v", straddleQualRes.ShoeboxThenNonQualifiedNetAdvantage)
	}

	// 7. primaryFamilyLimitShare without coverage:"family" must be rejected even with $0 contributions.
	noCovReq := baseCoupleReq(54, 55, 1, zero, zero, zero, zero)
	noCovReq.Coverage = ""
	noCovReq.Spouse.PrimaryFamilyLimitShare = &fullFamily
	if _, err := planning.CompareHSAStrategy(ctx, noCovReq); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for primaryFamilyLimitShare without family coverage, got %v", err)
	} else if ptr, _ := planning.InputPointer(err); ptr != "/coverage" {
		t.Fatalf("expected /coverage pointer, got %q", ptr)
	}
}

func TestCompareHSAStrategyLastMonthRuleAndTestingPeriod(t *testing.T) {
	ctx := context.Background()
	baseReq := func() planning.HSAStrategyComparisonRequest {
		return planning.HSAStrategyComparisonRequest{
			StartYear:                      new(2026),
			OwnerAge:                       new(40),
			HorizonYears:                   2,
			Coverage:                       "self_only",
			FirstYearEligibleMonths:        new(1),
			OpeningHSABalance:              ptrHSAUSD(t, "0.00"),
			ExistingUnreimbursedReceipts:   ptrHSAUSD(t, "0.00"),
			AnnualEmployerContribution:     ptrHSAUSD(t, "1000.00"),
			AnnualEmployeeContribution:     ptrHSAUSD(t, "3400.00"),
			ContributionChannel:            "payroll_section_125",
			PayrollFICARate:                new(0.0765),
			AnnualQualifiedMedicalExpenses: ptrHSAUSD(t, "1000.00"),
			HSAAnnualReturn:                new(0.07),
			AlternativeAnnualReturn:        0.07,
			AlternativeAnnualYieldRate:     0.02,
			AlternativeYieldTaxKind:        "qualified_dividend",
			CurrentOrdinaryMarginalRate:    new(0.24),
			LongTermCapitalGainsRate:       0.15,
			TerminalWithdrawalKind:         "qualified_medical",
		}
	}

	// 1. Omitted lastMonthRule preserves monthly proration and omits testingPeriod* JSON keys byte-for-byte.
	regularRes, err := planning.CompareHSAStrategy(ctx, baseReq())
	if err != nil {
		t.Fatalf("regular monthly proration failed: %v", err)
	}
	assertHSABalanceKnown(t, "regular.yr1.statutoryLimit", regularRes.Years[0].StatutoryLimit, "366.66")
	assertHSAUSD(t, "regular.yr1.allowedEmployer", regularRes.Years[0].AllowedEmployerContribution, "366.66")
	assertHSAUSD(t, "regular.yr1.allowedEmployee", regularRes.Years[0].AllowedEmployeeContribution, "0.00")
	assertHSAUSD(t, "regular.yr1.excessCapped", regularRes.Years[0].ExcessContributionCapped, "4033.34")
	if regularRes.Contributions.TestingPeriodRecapture != nil || regularRes.Years[1].TestingPeriodRecapture != nil {
		t.Fatalf("expected nil testing-period fields when lastMonthRule is omitted")
	}
	rawRegular, err := json.Marshal(regularRes)
	if err != nil {
		t.Fatalf("marshal regular: %v", err)
	}
	if json.Valid(rawRegular) && (containsSubstring(string(rawRegular), "testingPeriodRecapture") || containsSubstring(string(rawRegular), "testingPeriodPenalty")) {
		t.Fatalf("omitted lastMonthRule emitted testingPeriod fields: %s", string(rawRegular))
	}

	// 2. Dec-1 last-month rule passing the 12-month testing period grants full 12/12 Year 1 limit and zero recapture.
	passReq := baseReq()
	passReq.LastMonthRule = &planning.HSALastMonthRuleInput{EligibleDec1: true, SatisfiesTestingPeriod: true}
	passReq.RequiredTaxTreatments = []string{"last_month_rule"}
	passRes, err := planning.CompareHSAStrategy(ctx, passReq)
	if err != nil || passRes.Status != "complete" {
		t.Fatalf("last-month pass failed: %+v (%v)", passRes, err)
	}
	for _, ex := range passRes.Exclusions {
		if ex == "last_month_rule" {
			t.Fatalf("expected last_month_rule removed from exclusions: %v", passRes.Exclusions)
		}
	}
	assertHSABalanceKnown(t, "pass.yr1.statutoryLimit", passRes.Years[0].StatutoryLimit, "4400.00")
	assertHSAUSD(t, "pass.yr1.allowedEmployer", passRes.Years[0].AllowedEmployerContribution, "1000.00")
	assertHSAUSD(t, "pass.yr1.allowedEmployee", passRes.Years[0].AllowedEmployeeContribution, "3400.00")
	assertHSAUSD(t, "pass.yr1.excessCapped", passRes.Years[0].ExcessContributionCapped, "0.00")
	assertHSAPtrUSD(t, "pass.contributions.recapture", passRes.Contributions.TestingPeriodRecapture, "0.00")
	assertHSAPtrUSD(t, "pass.contributions.incomeTax", passRes.Contributions.TestingPeriodIncomeTax, "0.00")
	assertHSAPtrUSD(t, "pass.contributions.penalty", passRes.Contributions.TestingPeriodPenalty, "0.00")
	if passRes.Years[0].TestingPeriodRecapture != nil {
		t.Fatalf("expected nil testingPeriodRecapture on Year 1 row")
	}
	assertHSAPtrUSD(t, "pass.yr2.recapture", passRes.Years[1].TestingPeriodRecapture, "0.00")
	assertHSAPtrUSD(t, "pass.netAdvantage", passRes.NetAdvantage, "32.41")

	// 3. Dec-1 last-month rule failing the testing period computes Year 2 recapture income + ordinary tax + 10% IRC §223(b)(8)(B)(i) penalty.
	failReq := baseReq()
	failReq.LastMonthRule = &planning.HSALastMonthRuleInput{EligibleDec1: true, SatisfiesTestingPeriod: false}
	failReq.RequiredTaxTreatments = []string{"last_month_rule"}
	failRes, err := planning.CompareHSAStrategy(ctx, failReq)
	if err != nil || failRes.Status != "complete" {
		t.Fatalf("last-month fail failed: %+v (%v)", failRes, err)
	}
	assertHSABalanceKnown(t, "fail.yr1.statutoryLimit", failRes.Years[0].StatutoryLimit, "4400.00")
	assertHSAPtrUSD(t, "fail.contributions.recapture", failRes.Contributions.TestingPeriodRecapture, "4033.34")
	assertHSAPtrUSD(t, "fail.contributions.incomeTax", failRes.Contributions.TestingPeriodIncomeTax, "968.00")
	assertHSAPtrUSD(t, "fail.contributions.penalty", failRes.Contributions.TestingPeriodPenalty, "403.33")
	assertHSAPtrUSD(t, "fail.yr2.recapture", failRes.Years[1].TestingPeriodRecapture, "4033.34")
	assertHSAPtrUSD(t, "fail.yr2.incomeTax", failRes.Years[1].TestingPeriodIncomeTax, "968.00")
	assertHSAPtrUSD(t, "fail.yr2.penalty", failRes.Years[1].TestingPeriodPenalty, "403.33")
	assertHSAPtrUSD(t, "fail.netAdvantage", failRes.NetAdvantage, "32.41")

	// 4. Partial Year 1 contribution below full cap recaptures only actual contribution above prorated limit; <= prorated limit recaptures $0.00.
	partialReq := failReq
	partialReq.AnnualEmployerContribution = ptrHSAUSD(t, "0.00")
	partialReq.AnnualEmployeeContribution = ptrHSAUSD(t, "2000.00")
	partialRes, err := planning.CompareHSAStrategy(ctx, partialReq)
	if err != nil || partialRes.Status != "complete" {
		t.Fatalf("partial fail failed: %+v (%v)", partialRes, err)
	}
	assertHSAPtrUSD(t, "partial.recapture", partialRes.Contributions.TestingPeriodRecapture, "1633.34")
	assertHSAPtrUSD(t, "partial.incomeTax", partialRes.Contributions.TestingPeriodIncomeTax, "392.00")
	assertHSAPtrUSD(t, "partial.penalty", partialRes.Contributions.TestingPeriodPenalty, "163.33")

	belowProratedReq := failReq
	belowProratedReq.AnnualEmployerContribution = ptrHSAUSD(t, "0.00")
	belowProratedReq.AnnualEmployeeContribution = ptrHSAUSD(t, "300.00")
	belowRes, err := planning.CompareHSAStrategy(ctx, belowProratedReq)
	if err != nil || belowRes.Status != "complete" {
		t.Fatalf("below-prorated fail failed: %+v (%v)", belowRes, err)
	}
	assertHSAPtrUSD(t, "below.recapture", belowRes.Contributions.TestingPeriodRecapture, "0.00")
	assertHSAPtrUSD(t, "below.penalty", belowRes.Contributions.TestingPeriodPenalty, "0.00")

	// 5. eligibleDec1: false uses regular monthly proration and incurs zero recapture.
	notDec1Req := baseReq()
	notDec1Req.LastMonthRule = &planning.HSALastMonthRuleInput{EligibleDec1: false, SatisfiesTestingPeriod: false}
	notDec1Res, err := planning.CompareHSAStrategy(ctx, notDec1Req)
	if err != nil || notDec1Res.Status != "complete" {
		t.Fatalf("eligibleDec1=false failed: %+v (%v)", notDec1Res, err)
	}
	assertHSABalanceKnown(t, "notDec1.yr1.statutoryLimit", notDec1Res.Years[0].StatutoryLimit, "366.66")
	assertHSAPtrUSD(t, "notDec1.recapture", notDec1Res.Contributions.TestingPeriodRecapture, "0.00")

	// 6. Fail-closed boundaries: missing firstYearEligibleMonths on failure -> insufficient_input;
	// horizonYears < 2 on failure, Medicare in Year 1/2, or firstYearEligibleMonths=0 -> ErrInvalidInput.
	missingMonthsReq := failReq
	missingMonthsReq.FirstYearEligibleMonths = nil
	missingRes, err := planning.CompareHSAStrategy(ctx, missingMonthsReq)
	if err != nil || missingRes.Status != "insufficient_input" || len(missingRes.Issues) != 1 || missingRes.Issues[0].Pointer != "/firstYearEligibleMonths" {
		t.Fatalf("expected insufficient_input at /firstYearEligibleMonths, got %+v (%v)", missingRes, err)
	}

	shortHorReq := failReq
	shortHorReq.HorizonYears = 1
	if _, err := planning.CompareHSAStrategy(ctx, shortHorReq); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for horizonYears=1 with satisfiesTestingPeriod=false, got %v", err)
	} else if ptr, _ := planning.InputPointer(err); ptr != "/horizonYears" {
		t.Fatalf("expected /horizonYears pointer, got %q", ptr)
	}

	medYear1Req := passReq
	medYear1Req.OwnerAge = new(65)
	if _, err := planning.CompareHSAStrategy(ctx, medYear1Req); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for eligibleDec1=true on Medicare in Year 1, got %v", err)
	} else if ptr, _ := planning.InputPointer(err); ptr != "/lastMonthRule/eligibleDec1" {
		t.Fatalf("expected /lastMonthRule/eligibleDec1 pointer, got %q", ptr)
	}

	medYear2Req := passReq
	medYear2Req.OwnerAge = new(64)
	if _, err := planning.CompareHSAStrategy(ctx, medYear2Req); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for satisfiesTestingPeriod=true when Medicare begins in Year 2, got %v", err)
	} else if ptr, _ := planning.InputPointer(err); ptr != "/lastMonthRule/satisfiesTestingPeriod" {
		t.Fatalf("expected /lastMonthRule/satisfiesTestingPeriod pointer, got %q", ptr)
	}

	zeroMonthReq := passReq
	zeroMonthReq.FirstYearEligibleMonths = new(0)
	if _, err := planning.CompareHSAStrategy(ctx, zeroMonthReq); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for eligibleDec1=true with firstYearEligibleMonths=0, got %v", err)
	} else if ptr, _ := planning.InputPointer(err); ptr != "/lastMonthRule/eligibleDec1" {
		t.Fatalf("expected /lastMonthRule/eligibleDec1 pointer, got %q", ptr)
	}

	// JSON strict decoding rejects missing satisfiesTestingPeriod.
	var badWire planning.HSAStrategyComparisonRequest
	if err := json.Unmarshal([]byte(`{"lastMonthRule":{"eligibleDec1":true}}`), &badWire); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for incomplete lastMonthRule JSON, got %v", err)
	}
}

func TestCompareHSAStrategyMedicarePartALookback(t *testing.T) {
	ctx := context.Background()
	baseReq := func(ownerAge, medicareAge, partAMonth int) planning.HSAStrategyComparisonRequest {
		return planning.HSAStrategyComparisonRequest{
			StartYear:                      new(2026),
			OwnerAge:                       new(ownerAge),
			HorizonYears:                   2,
			Coverage:                       "self_only",
			MedicareEnrollmentAge:          new(medicareAge),
			MedicarePartAEffectiveMonth:    new(partAMonth),
			OpeningHSABalance:              ptrHSAUSD(t, "0.00"),
			ExistingUnreimbursedReceipts:   ptrHSAUSD(t, "0.00"),
			AnnualEmployerContribution:     ptrHSAUSD(t, "0.00"),
			AnnualEmployeeContribution:     ptrHSAUSD(t, "5400.00"),
			ContributionChannel:            "direct_form_8889",
			AnnualQualifiedMedicalExpenses: ptrHSAUSD(t, "2000.00"),
			HSAAnnualReturn:                new(0.07),
			AlternativeAnnualReturn:        0.07,
			AlternativeAnnualYieldRate:     0.02,
			AlternativeYieldTaxKind:        "qualified_dividend",
			CurrentOrdinaryMarginalRate:    new(0.22),
			LongTermCapitalGainsRate:       0.15,
			TerminalWithdrawalKind:         "qualified_medical",
			RequiredTaxTreatments:          []string{"medicare_retroactive_lookback"},
		}
	}

	// 1. Age 66 delayed Part A effective October (10): 6-month lookback -> April (4), leaving Jan-Mar = 3 months ($1,350.00).
	resOct, err := planning.CompareHSAStrategy(ctx, baseReq(66, 66, 10))
	if err != nil || resOct.Status != "complete" {
		t.Fatalf("age 66 Oct lookback failed: %+v (%v)", resOct, err)
	}
	for _, ex := range resOct.Exclusions {
		if ex == "medicare_retroactive_lookback" {
			t.Fatalf("expected medicare_retroactive_lookback removed from exclusions: %v", resOct.Exclusions)
		}
	}
	assertHSABalanceKnown(t, "oct.yr1.statutoryLimit", resOct.Years[0].StatutoryLimit, "1350.00")
	assertHSAUSD(t, "oct.yr1.allowedEmployee", resOct.Years[0].AllowedEmployeeContribution, "1350.00")
	assertHSAUSD(t, "oct.yr1.excessCapped", resOct.Years[0].ExcessContributionCapped, "4050.00")
	assertHSABalanceKnown(t, "oct.yr2.statutoryLimit", resOct.Years[1].StatutoryLimit, "0.00")
	assertHSAUSD(t, "oct.contributions.totalAllowedEmployee", resOct.Contributions.TotalAllowedEmployee, "1350.00")
	assertHSAUSD(t, "oct.contributions.federalIncomeTaxSaved", resOct.Contributions.FederalIncomeTaxSaved, "297.00")
	assertHSAPtrUSD(t, "oct.netAdvantage", resOct.NetAdvantage, "29.59")

	// 2. Age 65 -> 66 delayed Part A effective April (4) of age-66 year: cross-year lookback to Oct of age-65 year -> 9 months ($4,050.00) in Year 1, 0 in Year 2.
	resCross, err := planning.CompareHSAStrategy(ctx, baseReq(65, 66, 4))
	if err != nil || resCross.Status != "complete" {
		t.Fatalf("age 65->66 cross-year lookback failed: %+v (%v)", resCross, err)
	}
	assertHSABalanceKnown(t, "cross.yr1.statutoryLimit", resCross.Years[0].StatutoryLimit, "4050.00")
	assertHSABalanceKnown(t, "cross.yr2.statutoryLimit", resCross.Years[1].StatutoryLimit, "0.00")
	assertHSAPtrUSD(t, "cross.netAdvantage", resCross.NetAdvantage, "64.83")

	// 3. Age 64 -> 65 Part A effective April (4) of age-65 year: 6-month lookback clamped at age-65 month (Jan of age-65 year) -> Year 1 (age 64) keeps full 12 months ($5,400.00), Year 2 = $0.00.
	resClamped, err := planning.CompareHSAStrategy(ctx, baseReq(64, 65, 4))
	if err != nil || resClamped.Status != "complete" {
		t.Fatalf("age 64->65 clamped lookback failed: %+v (%v)", resClamped, err)
	}
	assertHSABalanceKnown(t, "clamped.yr1.statutoryLimit", resClamped.Years[0].StatutoryLimit, "5400.00")
	assertHSABalanceKnown(t, "clamped.yr2.statutoryLimit", resClamped.Years[1].StatutoryLimit, "0.00")
	assertHSAPtrUSD(t, "clamped.netAdvantage", resClamped.NetAdvantage, "64.83")

	// 4. Boundary months at age 66: July (7) -> 0 months; August (8) -> 1 month ($450.00).
	resJul, err := planning.CompareHSAStrategy(ctx, baseReq(66, 66, 7))
	if err != nil || resJul.Status != "complete" {
		t.Fatalf("age 66 Jul lookback failed: %+v (%v)", resJul, err)
	}
	assertHSABalanceKnown(t, "jul.yr1.statutoryLimit", resJul.Years[0].StatutoryLimit, "0.00")
	resAug, err := planning.CompareHSAStrategy(ctx, baseReq(66, 66, 8))
	if err != nil || resAug.Status != "complete" {
		t.Fatalf("age 66 Aug lookback failed: %+v (%v)", resAug, err)
	}
	assertHSABalanceKnown(t, "aug.yr1.statutoryLimit", resAug.Years[0].StatutoryLimit, "450.00")

	// 5. Dual-spouse combined lastMonthRule + medicarePartAEffectiveMonth satisfies all 3 optional exclusions.
	dualReq := baseReq(66, 66, 10)
	dualReq.Coverage = "family"
	dualReq.RequiredTaxTreatments = []string{"spousal_hsa_allocation", "last_month_rule", "medicare_retroactive_lookback"}
	dualReq.Spouse = &planning.HSAStrategySpouseInput{
		OwnerAge:                   55,
		FirstYearEligibleMonths:    new(1),
		LastMonthRule:              &planning.HSALastMonthRuleInput{EligibleDec1: true, SatisfiesTestingPeriod: false},
		AnnualEmployeeContribution: ptrHSAUSD(t, "9750.00"),
		ContributionChannel:        "direct_form_8889",
	}
	dualRes, err := planning.CompareHSAStrategy(ctx, dualReq)
	if err != nil || dualRes.Status != "complete" {
		t.Fatalf("dual spouse combined failed: %+v (%v)", dualRes, err)
	}
	if len(dualRes.Exclusions) != 4 {
		t.Fatalf("expected 4 remaining exclusions when all 3 opt-ins are active, got %v", dualRes.Exclusions)
	}
	// Primary has 3 joint family months ($2,187.50/2 + $250 catchup = $1,343.75); spouse has 12 months ($8,750 - $1,093.75 + $1,000 = $8,656.25); combined = $10,000.00.
	assertHSABalanceKnown(t, "dual.yr1.statutoryLimit", dualRes.Years[0].StatutoryLimit, "10000.00")

	// 6. Cross-year lookback entering Year 2 rejects lastMonthRule.satisfiesTestingPeriod=true.
	crossLM := baseReq(64, 66, 4)
	crossLM.HorizonYears = 3
	crossLM.FirstYearEligibleMonths = new(1)
	crossLM.LastMonthRule = &planning.HSALastMonthRuleInput{EligibleDec1: true, SatisfiesTestingPeriod: true}
	if _, err := planning.CompareHSAStrategy(ctx, crossLM); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when Year 3 Part A lookback reaches into Year 2 testing period, got %v", err)
	} else if ptr, _ := planning.InputPointer(err); ptr != "/lastMonthRule/satisfiesTestingPeriod" {
		t.Fatalf("expected /lastMonthRule/satisfiesTestingPeriod pointer, got %q", ptr)
	}

	// 7. Invalid medicarePartAEffectiveMonth bounds and firstYearEligibleMonths > lookback months.
	badMonth := baseReq(66, 66, 13)
	if _, err := planning.CompareHSAStrategy(ctx, badMonth); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for medicarePartAEffectiveMonth=13, got %v", err)
	} else if ptr, _ := planning.InputPointer(err); ptr != "/medicarePartAEffectiveMonth" {
		t.Fatalf("expected /medicarePartAEffectiveMonth pointer, got %q", ptr)
	}

	overMonths := baseReq(66, 66, 10)
	overMonths.FirstYearEligibleMonths = new(4)
	if _, err := planning.CompareHSAStrategy(ctx, overMonths); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for firstYearEligibleMonths exceeding lookback months, got %v", err)
	} else if ptr, _ := planning.InputPointer(err); ptr != "/firstYearEligibleMonths" {
		t.Fatalf("expected /firstYearEligibleMonths pointer, got %q", ptr)
	}
}

func containsSubstring(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && func() bool {
		for i := 0; i <= len(s)-len(sub); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	}())
}
