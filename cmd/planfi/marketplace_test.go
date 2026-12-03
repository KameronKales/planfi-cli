package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func marketplacePlan(t *testing.T) planning.Plan {
	t.Helper()
	raw, err := os.ReadFile("../../examples/marketplace-household.json")
	if err != nil {
		t.Fatal(err)
	}
	var req struct{ Plan planning.Plan }
	if err = json.Unmarshal(raw, &req); err != nil {
		t.Fatal(err)
	}
	return req.Plan
}

func TestMarketplaceCashPublicContracts(t *testing.T) {
	p := marketplacePlan(t)
	for _, convert := range []bool{true, false} {
		cash, credit, net, tax, magi := int64(8001228), int64(0), int64(1465560), int64(533212), int64(6260100)
		if !convert {
			p.HouseholdRMD.Conversions = nil
			cash, credit, net, tax, magi = 8843304, 842064, 623496, 533200, 6260000
		}
		rows, err := planning.Forecast(t.Context(), p, 12)
		if err != nil {
			t.Fatal(err)
		}
		req, err := json.Marshal(map[string]any{"plan": p, "months": 12})
		if err != nil {
			t.Fatal(err)
		}
		var cli []planning.MonthBalance
		if err = json.Unmarshal(operationResult(t, isolatedCLI(t), string(req), "ops", "forecast"), &cli); err != nil {
			t.Fatal(err)
		}
		if len(cli) != 13 || len(rows) != 13 || rows[0].MarketplacePremiums != nil {
			t.Fatal("opening/row count")
		}
		for i, row := range rows {
			if !row.Equal(cli[i]) {
				t.Fatalf("Go/CLI differ in month %d", i)
			}
			if i > 0 {
				m := row.MarketplacePremiums
				if m == nil || m.Paid.Cents() != 122130 || m.Unpaid.Cents() != 0 || (i < 12 && (m.Annual != nil || m.CreditReceived.Cents() != 0)) {
					t.Fatalf("month %d: %+v", i, m)
				}
			}
		}
		v := rows[12].MarketplacePremiums.Annual
		if v == nil || v.Year != 2026 || v.CoveredMonths != 12 || v.GrossPremium.Cents() != 1465560 || v.BenchmarkPremium.Cents() != 1465560 || v.FederalCredit.Cents() != credit || v.MAGI.Cents() != magi || v.NetPremium.Cents() != net || v.FederalIncomeTax.Cents() != tax || rows[12].Cash.Cents() != cash {
			t.Fatal(v, rows[12].Cash)
		}
	}
}

// Monthly policy choices must reconcile with the independent annual result.
func TestMarketplaceScopeAndCash(t *testing.T) {
	for _, tc := range []struct {
		name                string
		change              func(*planning.Plan)
		covered             int
		gross, credit, cash int64
	}{
		{"Medicare begins July", func(p *planning.Plan) { s := "2026-07"; p.HouseholdRMD.MarketplaceCoverage.MedicareStartMonth = &s }, 6, 732780, 421032, 9155052},
		{"April through September", func(p *planning.Plan) {
			c := p.HouseholdRMD.MarketplaceCoverage
			c.StartMonth = "2026-04"
			c.EndMonth = "2026-09"
		}, 6, 732780, 421032, 9155052},
		{"gross premiums budgeted manually", func(p *planning.Plan) {
			p.HouseholdRMD.MarketplaceCoverage.PremiumTreatment = "gross_in_spending"
			*p.DesiredAnnualSpend = planning.USDFromCents(7725560)
		}, 12, 1465560, 842064, 8843304},
		{"net premiums budgeted manually", func(p *planning.Plan) {
			p.HouseholdRMD.MarketplaceCoverage.PremiumTreatment = "net_in_spending"
			*p.DesiredAnnualSpend = planning.USDFromCents(6883496)
		}, 12, 1465560, 842064, 8843304},
		{"credit capped by enrollment premium", func(p *planning.Plan) {
			p.HouseholdRMD.MarketplaceCoverage.MonthlyEnrollmentPremium = planning.USDFromCents(50000)
		}, 12, 600000, 600000, 9466800},
		{"additional MAGI over cliff", func(p *planning.Plan) {
			p.HouseholdRMD.MarketplaceCoverage.AdditionalAnnualMAGI = planning.USDFromCents(100)
		}, 12, 1465560, 0, 8001240},
		{"coverage without federal eligibility", func(p *planning.Plan) { p.HouseholdRMD.MarketplaceCoverage.Eligibility = "no_federal_credit" }, 12, 1465560, 0, 8001240},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := marketplacePlan(t)
			p.HouseholdRMD.Conversions = nil
			tc.change(&p)
			rows, err := planning.Forecast(t.Context(), p, 12)
			if err != nil {
				t.Fatal(err)
			}
			a := rows[12].MarketplacePremiums.Annual
			if a.CoveredMonths != tc.covered || a.GrossPremium.Cents() != tc.gross || a.FederalCredit.Cents() != tc.credit || rows[12].Cash.Cents() != tc.cash {
				t.Fatal(a, rows[12].Cash)
			}
		})
	}
	p := marketplacePlan(t)
	p.HouseholdRMD.MarketplaceCoverage = nil
	rows, err := planning.Forecast(t.Context(), p, 12)
	if err != nil || rows[12].Cash.Cents() != 9466788 || rows[12].MarketplacePremiums != nil {
		t.Fatal(err, rows)
	}
}

func TestMarketplaceInputAndUnpaidPremiums(t *testing.T) {
	for _, bad := range []func(*planning.Plan){
		func(p *planning.Plan) { p.HouseholdRMD.MarketplaceCoverage.StartMonth = "2027-01" },
		func(p *planning.Plan) { p.HouseholdRMD.MarketplaceCoverage.State = "PR" },
		func(p *planning.Plan) { p.HouseholdRMD.MarketplaceCoverage.HouseholdSize = 1.5 },
		func(p *planning.Plan) { p.HouseholdRMD.IncomeTaxFunding = nil },
	} {
		p := marketplacePlan(t)
		bad(&p)
		if _, err := planning.Forecast(t.Context(), p, 12); err == nil {
			t.Fatal("unsupported input accepted")
		}
	}
	p := marketplacePlan(t)
	p.Cash.InitialValue = planning.USDFromCents(0)
	p.HouseholdRMD.Conversions = nil
	rows, err := planning.Forecast(t.Context(), p, 1)
	if err != nil {
		t.Fatal(err)
	}
	if rows[1].MarketplacePremiums.Unpaid.Cents() <= 0 || rows[1].DebtBalance != rows[1].MarketplacePremiums.Unpaid || rows[1].Cash.Cents() != 0 {
		t.Fatal(rows[1])
	}
}

func TestMarketplaceMAGIIncludesFullBenefitsAndExemptInterest(t *testing.T) {
	p := marketplacePlan(t)
	*p.Age = 65
	*p.RetirementAge = 65
	p.HouseholdRMD.OtherOrdinaryIncome = planning.USDFromCents(2100000)
	p.SocialSecurity = []planning.SocialSecurity{{StartAge: 65, MonthlyAmount: planning.USDFromCents(200000)}}
	if _, err := planning.Forecast(t.Context(), p, 12); err == nil {
		t.Fatal("missing benefit tax election was accepted")
	}
	p.HouseholdRMD.IncomeTaxFunding.SocialSecurityTax = &planning.SocialSecurityTaxElection{AnnualTaxExemptInterest: planning.USDFromCents(10000)}
	rows, err := planning.Forecast(t.Context(), p, 12)
	if err != nil {
		t.Fatal(err)
	}
	// Gross ordinary $21,000 + full SS $24,000 + exempt interest $100 + conversion $1.
	if a := rows[12].MarketplacePremiums.Annual; a.MAGI.Cents() != 4510100 {
		t.Fatal(a)
	}
}

func TestMarketplaceSurvivorOnlyBenefitMAGI(t *testing.T) {
	p := marketplacePlan(t)
	p.Earners = []planning.Earner{{Age: 70}, {Age: 70}}
	p.LifeEvents = []planning.LifeEvent{{Type: "earner_death", EarnerIndex: 0, Year: 0, Parameters: &planning.LifeEventParameters{
		SSSurvivorElection: &planning.SurvivorElection{EarnerIndex: 1, MonthlyEntitlement: planning.USDFromCents(240000), StartAge: 70},
	}}}
	if _, err := planning.Forecast(t.Context(), p, 12); err == nil {
		t.Fatal("a survivor entitlement alone also requires the Social Security tax election")
	}
	p.HouseholdRMD.IncomeTaxFunding.SocialSecurityTax = &planning.SocialSecurityTaxElection{}
	rows, err := planning.Forecast(t.Context(), p, 12)
	if err != nil {
		t.Fatal(err)
	}
	if a := rows[12].MarketplacePremiums.Annual; a.MAGI.Cents() != 9140100 {
		t.Fatalf("expected $62,600 ordinary + $1 conversion + 12 × $2,400 survivor benefit, got %+v", a)
	}
}
