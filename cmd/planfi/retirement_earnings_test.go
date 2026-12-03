package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func earningsPlan(t *testing.T) planning.Plan {
	t.Helper()
	b, err := os.ReadFile("../../examples/social-security-earnings.json")
	if err != nil {
		t.Fatal(err)
	}
	var req struct{ Plan planning.Plan }
	if err = json.Unmarshal(b, &req); err != nil {
		t.Fatal(err)
	}
	return req.Plan
}

func TestRetirementEarningsPublicForecast(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		wages                        int64
		assessed, taxable, tax, cash int64
	}{
		{"annual limit", 2448000, 0, 334000, 117200, 4770800},
		{"six whole checks", 3888000, 720000, 612000, 322000, 5286000},
		{"more than all benefits", 7000000, 2276000, 0, 657000, 7343000},
		{"fraction rounded down", 2448199, 0, 334100, 117230, 4770969},
		{"one dollar", 2448200, 100, 334075, 117228, 4770872},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := earningsPlan(t)
			*p.Earners[0].AnnualSalary = planning.USDFromCents(tc.wages)
			p.HouseholdRMD.OtherOrdinaryIncome = *p.Earners[0].AnnualSalary
			rows, err := planning.Forecast(t.Context(), p, 12)
			if err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(map[string]any{"plan": p, "months": 12})
			if err != nil {
				t.Fatal(err)
			}
			var cli []planning.MonthBalance
			if err = json.Unmarshal(operationResult(t, isolatedCLI(t), string(body), "ops", "forecast"), &cli); err != nil {
				t.Fatal(err)
			}
			if len(cli) != 13 || len(rows) != 13 {
				t.Fatal("expected opening and twelve payment months")
			}
			remaining := tc.assessed
			for i, row := range rows {
				if !row.Equal(cli[i]) {
					t.Fatalf("Go/CLI mismatch in month %d", i)
				}
				if i == 0 {
					continue
				}
				ss := row.RMD.IncomeTax.SocialSecurity
				w := ss.EarningsTest
				deduction := min(int64(120000), remaining)
				remaining -= deduction
				if w == nil || w.GrossEntitlement.Cents() != 120000 || w.WorkWithholding.Cents() != deduction || w.BenefitsPaid.Cents() != 120000-deduction || ss.GrossBenefits != w.BenefitsPaid || w.CountableEarnings.Cents() != tc.wages || w.AnnualAssessed.Cents() != tc.assessed || w.FullRetirementMonth != "2030-01" {
					t.Fatalf("month %d: %+v", i, w)
				}
			}
			end := rows[12]
			cash := end.RMD.IncomeTax
			if cash.SocialSecurity.TaxableBenefits.Cents() != tc.taxable || cash.TotalLiability.Cents() != tc.tax || end.Cash.Cents() != tc.cash {
				t.Fatalf("taxable %s, federal %s, cash %s", cash.SocialSecurity.TaxableBenefits, cash.TotalLiability, end.Cash)
			}
		})
	}
}

func TestRetirementEarningsAttainmentAndOwner(t *testing.T) {
	for _, tc := range []struct {
		birth, fra     string
		age, preMonths int
	}{
		{"1959-09-02", "2026-07", 67, 6}, {"1959-09-01", "2026-06", 67, 5},
		{"1960-01-01", "2026-10", 66, 9}, {"1960-01-02", "2027-01", 66, 12},
		{"1958-01-02", "2024-09", 68, 0},
	} {
		t.Run(tc.birth, func(t *testing.T) {
			p := earningsPlan(t)
			e := p.HouseholdRMD.RetirementEarningsTest
			e.BirthDate = tc.birth
			p.Earners[0].Age = float64(tc.age)
			e.EarningsSource = "monthly_countable_earnings"
			e.MonthlyCountableEarnings = make([]planning.USD, 12)
			for i := range e.MonthlyCountableEarnings {
				e.MonthlyCountableEarnings[i] = planning.USDFromCents(1600000)
			}
			other := p.Earners[0]
			otherName := "Other"
			other.Name = &otherName
			pay := planning.USDFromCents(9000000)
			other.AnnualSalary = &pay
			p.Earners = append(p.Earners, other)
			idx := planning.Integer(1)
			p.SocialSecurity = append(p.SocialSecurity, planning.SocialSecurity{StartAge: 62, MonthlyAmount: planning.USDFromCents(60000), EarnerIndex: &idx})
			rows, err := planning.Forecast(t.Context(), p, 12)
			if err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= 12; i++ {
				ss := rows[i].RMD.IncomeTax.SocialSecurity
				w := ss.EarningsTest
				if w.FullRetirementMonth != tc.fra || w.CountableEarnings.Cents() != int64(tc.preMonths)*1600000 || (i > tc.preMonths && w.WorkWithholding.Cents() != 0) || ss.GrossBenefits.Cents() != w.BenefitsPaid.Cents()+60000 {
					t.Fatalf("month %d: %+v", i, w)
				}
			}
			first := rows[1].RMD.IncomeTax.SocialSecurity.EarningsTest
			if tc.preMonths == 6 && (first.AnnualAssessed.Cents() != 1028000 || first.ExemptAmount.Cents() != 6516000) {
				t.Fatal(first)
			}
		})
	}
}

func TestRetirementEarningsInputScopeAndLegacy(t *testing.T) {
	for _, tc := range []struct {
		field string
		edit  func(*planning.Plan)
	}{
		{"benefitBasis", func(p *planning.Plan) { p.HouseholdRMD.RetirementEarningsTest.BenefitBasis = "already_adjusted" }},
		{"claimStatus", func(p *planning.Plan) { p.HouseholdRMD.RetirementEarningsTest.ClaimStatus = "special_monthly_rule" }},
		{"monthlyCountableEarnings", func(p *planning.Plan) {
			p.HouseholdRMD.RetirementEarningsTest.EarningsSource = "monthly_countable_earnings"
		}},
		{"earningsSource", func(p *planning.Plan) {
			p.LifeEvents = []planning.LifeEvent{{Type: "salary_change", EarnerIndex: 0, Year: .5}}
		}},
		{"birthDate", func(p *planning.Plan) { p.HouseholdRMD.RetirementEarningsTest.BirthDate = "1963-02-30" }},
		{"year", func(p *planning.Plan) { p.HouseholdRMD.RetirementEarningsTest.Year = 2027 }},
		{"earnerIndex", func(p *planning.Plan) { p.HouseholdRMD.RetirementEarningsTest.EarnerIndex = 1 }},
		{"socialSecurityTax", func(p *planning.Plan) { p.HouseholdRMD.IncomeTaxFunding.SocialSecurityTax = nil }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			p := earningsPlan(t)
			tc.edit(&p)
			_, err := planning.Forecast(t.Context(), p, 12)
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("got %v", err)
			}
		})
	}
	p := earningsPlan(t)
	p.HouseholdRMD.RetirementEarningsTest = nil
	rows, err := planning.Forecast(t.Context(), p, 12)
	if err != nil {
		t.Fatal(err)
	}
	ss := rows[12].RMD.IncomeTax.SocialSecurity
	if ss.EarningsTest != nil || ss.AnnualBenefits.Cents() != 1440000 || rows[12].Cash.Cents() != 5932560 {
		t.Fatal(ss, rows[12].Cash)
	}
}

func TestRetirementEarningsCashTaxAndMAGI(t *testing.T) {
	p := earningsPlan(t)
	p.HouseholdRMD.MarketplaceCoverage = marketplacePlan(t).HouseholdRMD.MarketplaceCoverage
	rate := .1
	p.HouseholdRMD.IncomeTaxFunding.SocialSecurityTax.WithholdingRate = rate
	other := p.Earners[0]
	name := "Spouse"
	other.Name = &name
	pay := planning.USDFromCents(7500000)
	other.AnnualSalary = &pay
	p.Earners = append(p.Earners, other)
	rows, err := planning.Forecast(t.Context(), p, 12)
	if err != nil {
		t.Fatal(err)
	}
	end := rows[12]
	if end.MarketplacePremiums.Annual.MAGI.Cents() != 4608000 || end.RMD.IncomeTax.SocialSecurity.EarningsTest.CountableEarnings.Cents() != 3888000 || rows[6].RMD.IncomeTax.SocialSecurity.Withholding.Cents() != 0 || rows[7].RMD.IncomeTax.SocialSecurity.Withholding.Cents() != 12000 || end.RMD.IncomeTax.SettlementPaid.Cents() != 250000 {
		t.Fatal(end.MarketplacePremiums.Annual, end.RMD.IncomeTax)
	}
}

func TestRetirementEarningsPriorClaimAndExpiration(t *testing.T) {
	p := earningsPlan(t)
	p.Earners[0].Age = 62
	rows, err := planning.Forecast(t.Context(), p, 13)
	if err != nil {
		t.Fatal(err)
	}
	if rows[1].RMD.IncomeTax.SocialSecurity.EarningsTest == nil || rows[13].RMD.IncomeTax.SocialSecurity.EarningsTest != nil || rows[13].RMD.IncomeTax.SocialSecurity.GrossBenefits.Cents() != 120000 {
		t.Fatal("annual election did not expire")
	}
	p.HouseholdRMD.RetirementEarningsTest.BirthDate = "1964-01-02"
	if _, err := planning.Forecast(t.Context(), p, 12); err == nil {
		t.Fatal("new claimant accepted as previously entitled")
	}
}

func graceYearPlan(t *testing.T) planning.Plan {
	t.Helper()
	b, err := os.ReadFile("../../examples/social-security-grace-year.json")
	if err != nil {
		t.Fatal(err)
	}
	var request struct{ Plan planning.Plan }
	if err = json.Unmarshal(b, &request); err != nil {
		t.Fatal(err)
	}
	return request.Plan
}

func TestInitialGracePublicForecast(t *testing.T) {
	p := graceYearPlan(t)
	rows, err := planning.Forecast(t.Context(), p, 13)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"plan": p, "months": 13})
	var cli []planning.MonthBalance
	if err = json.Unmarshal(operationResult(t, isolatedCLI(t), string(body), "ops", "forecast"), &cli); err != nil {
		t.Fatal(err)
	}
	short, err := planning.Forecast(t.Context(), p, 7)
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range rows {
		if !row.Equal(cli[i]) || i < len(short) && !row.Equal(short[i]) {
			t.Fatalf("mismatched row %d", i)
		}
		if i == 0 {
			continue
		}
		ss := row.RMD.IncomeTax.SocialSecurity
		w := ss.EarningsTest
		if i == 13 {
			if w != nil || ss.GrossBenefits.Cents() != 120000 {
				t.Fatal("grace year did not expire", ss)
			}
			continue
		}
		status := "pre_entitlement"
		var gross, paid int64
		if i >= 7 {
			gross = 120000
			status = "nonservice"
			paid = gross
		}
		if i >= 10 {
			status = "service"
			paid = 0
		}
		if w.GraceYear.Status != status || !w.GraceYear.Established || w.GraceYear.EntitlementMonth != "2026-07" || w.GrossEntitlement.Cents() != gross || w.BenefitsPaid.Cents() != paid || w.WorkWithholding.Cents() != gross-paid || ss.GrossBenefits != w.BenefitsPaid || ss.TaxableBenefits.Cents() != 306000 || w.AnnualAssessed.Cents() != 776000 {
			t.Fatalf("month %d: %+v, %+v", i, w, w.GraceYear)
		}
	}
}

func TestInitialGraceClaimAndFRADates(t *testing.T) {
	for _, tc := range []struct {
		birth      string
		start, age int
		claim      string
		paid       int64
	}{
		{"1963-07-01", 63, 63, "2026-06", 840000}, {"1963-07-02", 63, 63, "2026-07", 720000},
		{"1964-07-01", 62, 62, "2026-07", 720000}, {"1964-07-03", 62, 62, "2026-08", 600000},
	} {
		t.Run(tc.birth, func(t *testing.T) {
			p := graceYearPlan(t)
			e := p.HouseholdRMD.RetirementEarningsTest
			p.Earners[0].Age = float64(tc.age)
			p.SocialSecurity[0].StartAge = float64(tc.start)
			e.BirthDate = tc.birth
			e.MonthlyWork = make([]planning.RetirementWorkMonth, 12)
			rows, err := planning.Forecast(t.Context(), p, 12)
			if err != nil {
				t.Fatal(err)
			}
			ss := rows[12].RMD.IncomeTax.SocialSecurity
			if ss.AnnualBenefits.Cents() != tc.paid || ss.EarningsTest.GraceYear.EntitlementMonth != tc.claim {
				t.Fatal(ss, ss.EarningsTest.GraceYear)
			}
		})
	}
	p := graceYearPlan(t)
	e := p.HouseholdRMD.RetirementEarningsTest
	p.Earners[0].Age = 67
	e.BirthDate = "1959-09-02" // FRA July.
	e.MonthlyWork = make([]planning.RetirementWorkMonth, 12)
	e.MonthlyWork[0].Wages = planning.USDFromCents(20000000)
	e.MonthlyWork[1].Wages = planning.USDFromCents(543000)
	e.MonthlyWork[2].Wages = planning.USDFromCents(543001)
	e.MonthlyWork[6].Wages = planning.USDFromCents(30000000)
	rows, err := planning.Forecast(t.Context(), p, 12)
	if err != nil {
		t.Fatal(err)
	}
	for month, payment := range map[int]int64{1: 0, 2: 120000, 3: 0, 7: 120000} {
		w := rows[month].RMD.IncomeTax.SocialSecurity.EarningsTest
		if w.GraceYear.MonthlyExemptAmount.Cents() != 543000 || w.BenefitsPaid.Cents() != payment || w.CountableEarnings.Cents() != 21086001 {
			t.Fatalf("month %d: %+v", month, w)
		}
	}
}

func TestInitialGraceValidation(t *testing.T) {
	for _, tc := range []struct {
		field string
		edit  func(*planning.RetirementEarningsTestElection)
	}{
		{"monthlyWork", func(e *planning.RetirementEarningsTestElection) { e.MonthlyWork = e.MonthlyWork[:11] }},
		{"monthlyWork", func(e *planning.RetirementEarningsTestElection) {
			e.MonthlyCountableEarnings = make([]planning.USD, 12)
		}},
		{"earningsSource", func(e *planning.RetirementEarningsTestElection) { e.EarningsSource = "modeled_payroll" }},
		{"earningsSource", func(e *planning.RetirementEarningsTestElection) { e.ClaimStatus = "prior_entitlement_no_grace_months" }},
	} {
		p := graceYearPlan(t)
		tc.edit(p.HouseholdRMD.RetirementEarningsTest)
		if _, err := planning.Forecast(t.Context(), p, 1); err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Fatalf("%s: %v", tc.field, err)
		}
	}
}

func fraAdjustmentPlan(t *testing.T) planning.Plan {
	t.Helper()
	data, err := os.ReadFile("../../examples/social-security-fra-adjustment.json")
	if err != nil {
		t.Fatal(err)
	}
	var request struct{ Plan planning.Plan }
	if err = json.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	return request.Plan
}

func TestReductionFactorPublicForecast(t *testing.T) {
	for _, tc := range []struct{ janAdjustment, credits, feb, award int64 }{
		{-438300, 0, 146000, 146000}, {-438000, 1, 146000, 147000}, {-300, 1, 146000, 147000}, {0, 2, 145900, 148000},
	} {
		p := fraAdjustmentPlan(t)
		e := p.HouseholdRMD.RetirementEarningsTest
		e.MonthlyCountableEarnings[0] = planning.USDFromCents(1159050 + tc.janAdjustment)
		rows, err := planning.Forecast(t.Context(), p, 13)
		if err != nil {
			t.Fatal(err)
		}
		req, _ := json.Marshal(map[string]any{"plan": p, "months": 13})
		var cli []planning.MonthBalance
		if err = json.Unmarshal(operationResult(t, isolatedCLI(t), string(req), "ops", "forecast"), &cli); err != nil {
			t.Fatal(err)
		}
		short, err := planning.Forecast(t.Context(), p, 2)
		if err != nil {
			t.Fatal(err)
		}
		for i, row := range rows {
			if !row.Equal(cli[i]) || i < len(short) && !row.Equal(short[i]) {
				t.Fatalf("month %d changed in CLI or short projection", i)
			}
			if i == 0 {
				continue
			}
			ss := row.RMD.IncomeTax.SocialSecurity
			a := ss.ReductionFactorAdjustment
			if a == nil || a.Effective != (i >= 7) || a.FullRetirementMonth != "2026-07" || a.OriginalReductionMonths != 34 || int64(a.WorkCreditingMonths) != tc.credits || a.AdjustedReductionMonths != 34-int(tc.credits) || a.AdjustedMonthlyBenefit.Cents() != tc.award || int64(a.WorkCreditingMonthsToDate) != min(int64(i), tc.credits) {
				t.Fatalf("month %d: %+v", i, a)
			}
			if i == 2 && ss.GrossBenefits.Cents() != tc.feb || i >= 7 && ss.GrossBenefits.Cents() != tc.award {
				t.Fatal(i, ss)
			}
			if i >= 7 && i <= 12 && ss.EarningsTest.GrossEntitlement != ss.GrossBenefits {
				t.Fatal(i, ss.EarningsTest)
			}
		}
	}
}

func TestLaterReductionFactorAndOwner(t *testing.T) {
	p := fraAdjustmentPlan(t)
	e := p.HouseholdRMD.RetirementEarningsTest
	e.BirthDate = "1963-01-02"
	p.Earners[0].Age = 63
	p.SocialSecurity[0].StartAge = 62
	p.SocialSecurity[0].MonthlyAmount = planning.USDFromCents(126000)
	e.ReductionFactorAdjustment.PriorCreditingMonths = 1
	e.ReductionFactorAdjustment.Post2026CreditingMonths = 2
	e.MonthlyCountableEarnings = make([]planning.USD, 12)
	e.MonthlyCountableEarnings[0] = planning.USDFromCents(2700200)
	other := p.Earners[0]
	p.Earners = append(p.Earners, other)
	idx := planning.Integer(1)
	p.SocialSecurity = append(p.SocialSecurity, planning.SocialSecurity{StartAge: 62, EarnerIndex: &idx, MonthlyAmount: planning.USDFromCents(50000)})
	rows, err := planning.Forecast(t.Context(), p, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []int{48, 49, 50} {
		ss := rows[m].RMD.IncomeTax.SocialSecurity
		if a := ss.ReductionFactorAdjustment; a.OriginalReductionMonths != 60 || a.AdjustedReductionMonths != 55 || a.Effective != (m >= 49) || a.AdjustedMonthlyBenefit.Cents() != 129700 {
			t.Fatal(m, a)
		}
		if m == 48 && ss.GrossBenefits.Cents() != 176000 || m >= 49 && ss.GrossBenefits.Cents() != 179700 {
			t.Fatal(m, ss)
		}
	}
}

func TestReductionFactorRespectsNonserviceMonths(t *testing.T) {
	p := graceYearPlan(t)
	e := p.HouseholdRMD.RetirementEarningsTest
	// $1,800 PIA with 60 early months pays $1,260. Three protected months give no credit.
	p.SocialSecurity[0].MonthlyAmount = planning.USDFromCents(126000)
	e.ReductionFactorAdjustment = &planning.ReductionFactorAdjustmentElection{PrimaryInsuranceAmount: planning.USDFromCents(180000)}
	rows, err := planning.Forecast(t.Context(), p, 12)
	if err != nil {
		t.Fatal(err)
	}
	a := rows[9].RMD.IncomeTax.SocialSecurity.ReductionFactorAdjustment
	if a.WorkCreditingMonths != 3 || a.WorkCreditingMonthsToDate != 0 || a.AdjustedMonthlyBenefit.Cents() != 128200 || rows[9].RMD.IncomeTax.SocialSecurity.GrossBenefits.Cents() != 126000 {
		t.Fatal(a)
	}
}

func TestReductionFactorValidation(t *testing.T) {
	for _, tc := range []struct {
		field string
		edit  func(*planning.Plan)
	}{
		{"primaryInsuranceAmount", func(p *planning.Plan) {
			p.HouseholdRMD.RetirementEarningsTest.ReductionFactorAdjustment.PrimaryInsuranceAmount = planning.USDFromCents(180001)
		}},
		{"primaryInsuranceAmount", func(p *planning.Plan) { p.SocialSecurity[0].MonthlyAmount = planning.USDFromCents(150000) }},
		{"priorCreditingMonths", func(p *planning.Plan) {
			p.HouseholdRMD.RetirementEarningsTest.ReductionFactorAdjustment.PriorCreditingMonths = 29
		}},
		{"post2026CreditingMonths", func(p *planning.Plan) {
			p.HouseholdRMD.RetirementEarningsTest.ReductionFactorAdjustment.Post2026CreditingMonths = 1
		}},
	} {
		p := fraAdjustmentPlan(t)
		tc.edit(&p)
		if _, err := planning.Forecast(t.Context(), p, 1); err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Fatal(tc.field, err)
		}
	}
	p := fraAdjustmentPlan(t)
	p.HouseholdRMD.RetirementEarningsTest.ReductionFactorAdjustment = nil
	rows, err := planning.Forecast(t.Context(), p, 13)
	if err != nil {
		t.Fatal(err)
	}
	ss := rows[13].RMD.IncomeTax.SocialSecurity
	if ss.ReductionFactorAdjustment != nil || ss.GrossBenefits.Cents() != 146000 {
		t.Fatal(ss)
	}
}

func TestReductionFactorCrossesThirtySixMonthBreakpoint(t *testing.T) {
	p := fraAdjustmentPlan(t)
	e := p.HouseholdRMD.RetirementEarningsTest
	p.SocialSecurity[0].StartAge = 63.75
	p.SocialSecurity[0].MonthlyAmount = planning.USDFromCents(79600)
	e.ReductionFactorAdjustment.PrimaryInsuranceAmount = planning.USDFromCents(100090)
	e.MonthlyCountableEarnings = make([]planning.USD, 12)
	for _, tc := range []struct{ earnings, credits, award int64 }{{6754800, 1, 80000}, {6755100, 2, 80600}} {
		e.MonthlyCountableEarnings[0] = planning.USDFromCents(tc.earnings)
		rows, err := planning.Forecast(t.Context(), p, 7)
		if err != nil {
			t.Fatal(err)
		}
		a := rows[7].RMD.IncomeTax.SocialSecurity.ReductionFactorAdjustment
		if a.OriginalReductionMonths != 37 || int64(a.WorkCreditingMonths) != tc.credits || a.AdjustedMonthlyBenefit.Cents() != tc.award {
			t.Fatal(a)
		}
	}
}
