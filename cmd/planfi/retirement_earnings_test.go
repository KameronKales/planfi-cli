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
