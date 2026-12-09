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

func TestMarketplaceMultiYearFreeze2026ParityAndRejection(t *testing.T) {
	ctx := t.Context()
	freeze := planning.HouseholdRMDMarketplaceCoverageFutureRulesPolicyKindFreeze2026

	// 1. Rejection checks when futureRulesPolicy is omitted for 2027+ or bounds are violated.
	for _, tc := range []struct {
		name   string
		mutate func(p *planning.Plan)
	}{
		{
			name: "endMonth 2027 without futureRulesPolicy",
			mutate: func(p *planning.Plan) {
				p.HouseholdRMD.MarketplaceCoverage.EndMonth = "2027-12"
			},
		},
		{
			name: "startMonth and endMonth 2027 without futureRulesPolicy",
			mutate: func(p *planning.Plan) {
				p.HouseholdRMD.FirstCalendarYear = 2027
				p.HouseholdRMD.Conversions = nil
				p.HouseholdRMD.MarketplaceCoverage.StartMonth = "2027-01"
				p.HouseholdRMD.MarketplaceCoverage.EndMonth = "2027-12"
			},
		},
		{
			name: "inflation bps negative",
			mutate: func(p *planning.Plan) {
				p.HouseholdRMD.MarketplaceCoverage.EndMonth = "2027-12"
				p.HouseholdRMD.MarketplaceCoverage.FutureRulesPolicy = &freeze
				p.HouseholdRMD.MarketplaceCoverage.AnnualPremiumInflationBps = new(planning.Integer(-1))
			},
		},
		{
			name: "inflation bps above 2500",
			mutate: func(p *planning.Plan) {
				p.HouseholdRMD.MarketplaceCoverage.EndMonth = "2027-12"
				p.HouseholdRMD.MarketplaceCoverage.FutureRulesPolicy = &freeze
				p.HouseholdRMD.MarketplaceCoverage.AnnualPremiumInflationBps = new(planning.Integer(2501))
			},
		},
		{
			name: "invalid futureRulesPolicy",
			mutate: func(p *planning.Plan) {
				bad := planning.HouseholdRMDMarketplaceCoverageFutureRulesPolicyKind("unfreeze")
				p.HouseholdRMD.MarketplaceCoverage.FutureRulesPolicy = &bad
			},
		},
		{
			name: "missing incomeTaxFunding for covered year 2027",
			mutate: func(p *planning.Plan) {
				p.HouseholdRMD.Conversions = nil
				funding := p.HouseholdRMD.IncomeTaxFunding
				p.HouseholdRMD.IncomeTaxFunding = nil
				p.HouseholdRMD.AnnualTaxAssumptions = []planning.DistributionTaxYear{
					{Year: 2026, IncomeTaxFunding: funding},
				}
				p.HouseholdRMD.MarketplaceCoverage.EndMonth = "2027-12"
				p.HouseholdRMD.MarketplaceCoverage.FutureRulesPolicy = &freeze
			},
		},
		{
			name: "missing socialSecurityTax override in covered year 2027",
			mutate: func(p *planning.Plan) {
				*p.Age = 65
				*p.RetirementAge = 65
				p.HouseholdRMD.Conversions = nil
				p.SocialSecurity = []planning.SocialSecurity{{StartAge: 65, MonthlyAmount: planning.USDFromCents(100000)}}
				p.HouseholdRMD.IncomeTaxFunding.SocialSecurityTax = &planning.SocialSecurityTaxElection{}
				p.HouseholdRMD.AnnualTaxAssumptions = []planning.DistributionTaxYear{
					{
						Year: 2027,
						IncomeTaxFunding: &planning.IncomeTaxFunding{
							IncomeBasis:              planning.IncomeBasisGross,
							AnnualFederalWithholding: planning.USDFromCents(0),
						},
					},
				}
				p.HouseholdRMD.MarketplaceCoverage.EndMonth = "2027-12"
				p.HouseholdRMD.MarketplaceCoverage.FutureRulesPolicy = &freeze
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := marketplacePlan(t)
			tc.mutate(&p)
			if _, err := planning.Forecast(ctx, p, 24); err == nil {
				t.Fatalf("%s: expected error, got nil", tc.name)
			}
		})
	}

	// 2. Multi-year 24-month CLI ops forecast & saved-forecast vs compare-healthcare-bridge exact-cent parity
	//    with 500 bps inflation and annualTaxAssumptions override crossing the 400% FPL cliff in 2027.
	p := marketplacePlan(t)
	p.HouseholdRMD.Conversions = nil
	p.HouseholdRMD.MarketplaceCoverage.EndMonth = "2027-12"
	p.HouseholdRMD.MarketplaceCoverage.FutureRulesPolicy = &freeze
	p.HouseholdRMD.MarketplaceCoverage.AnnualPremiumInflationBps = new(planning.Integer(500))
	overCliff := planning.USDFromCents(6260100)
	p.HouseholdRMD.AnnualTaxAssumptions = []planning.DistributionTaxYear{
		{Year: 2027, OtherOrdinaryIncome: &overCliff},
	}

	reqBytes, err := json.Marshal(map[string]any{"plan": p, "months": 24})
	if err != nil {
		t.Fatal(err)
	}
	c := isolatedCLI(t)
	var cliRows []planning.MonthBalance
	if err := json.Unmarshal(operationResult(t, c, string(reqBytes), "ops", "forecast"), &cliRows); err != nil {
		t.Fatal(err)
	}
	if len(cliRows) != 25 {
		t.Fatalf("len(cliRows) = %d, want 25", len(cliRows))
	}
	// Verify monthly inflated billing in 2027 (months 13..24): $1,282.37/mo.
	for m := 13; m <= 24; m++ {
		mp := cliRows[m].MarketplacePremiums
		if mp == nil || mp.GrossPremium.Cents() != 128237 || mp.CashCharge.Cents() != 128237 {
			t.Fatalf("month %d inflated billing = %+v, want $1,282.37", m, mp)
		}
	}

	// Save scenario and compare ops saved-forecast and ops compare-healthcare-bridge via CLI.
	db := c.dir + "/mp-multiyear.sqlite"
	createReq, err := json.Marshal(map[string]any{"scenario": "mp24", "plan": p})
	if err != nil {
		t.Fatal(err)
	}
	c.must(string(createReq), "--db", db, "--json", "ops", "create-scenario")
	var savedRows []planning.MonthBalance
	if err := json.Unmarshal(operationResult(t, c, `{"scenario":"mp24","months":24}`, "--db", db, "ops", "saved-forecast"), &savedRows); err != nil {
		t.Fatal(err)
	}
	for i := range cliRows {
		if !cliRows[i].Equal(savedRows[i]) {
			t.Fatalf("ops forecast vs ops saved-forecast mismatch at month %d", i)
		}
	}

	var bridge planning.HealthcareBridgeResult
	if err := json.Unmarshal(operationResult(t, c, `{"scenario":"mp24"}`, "--db", db, "ops", "compare-healthcare-bridge"), &bridge); err != nil {
		t.Fatal(err)
	}
	if bridge.Status != "complete" || len(bridge.Strategies) != 1 || len(bridge.Strategies[0].Years) != 2 {
		t.Fatalf("unexpected bridge result: %+v", bridge)
	}
	y26, y27 := bridge.Strategies[0].Years[0], bridge.Strategies[0].Years[1]
	a26, a27 := cliRows[12].MarketplacePremiums.Annual, cliRows[24].MarketplacePremiums.Annual
	if a26 == nil || a27 == nil {
		t.Fatalf("expected December annual reconciliations for 2026 and 2027: a26=%+v a27=%+v", a26, a27)
	}
	if a26.Year != 2026 || a26.FederalCredit.Cents() != 842064 || a26.NetPremium.Cents() != 623496 || a26.FederalCredit != y26.AcaFederalCredit || a26.NetPremium != y26.AcaNetPremium {
		t.Fatalf("2026 mismatch: forecast=%+v bridge=%+v", a26, y26)
	}
	if a27.Year != 2027 || a27.GrossPremium.Cents() != 1538844 || a27.FederalCredit.Cents() != 0 || a27.NetPremium.Cents() != 1538844 || a27.FederalIncomeTax.Cents() != 533212 ||
		a27.GrossPremium != y27.AcaGrossPremium || a27.FederalCredit != y27.AcaFederalCredit || a27.NetPremium != y27.AcaNetPremium || a27.FederalIncomeTax != y27.FederalIncomeTax {
		t.Fatalf("2027 mismatch: forecast=%+v bridge=%+v", a27, y27)
	}
	if cliRows[24].Cash != bridge.Strategies[0].CashSummary.EndingCash {
		t.Fatalf("24m ending cash mismatch: forecast=%s bridge=%s", cliRows[24].Cash, bridge.Strategies[0].CashSummary.EndingCash)
	}

	// 3. Partial second year (medicareStartMonth = 2027-07) still reconciles 6 covered months in Dec 2027.
	pPartial := marketplacePlan(t)
	pPartial.HouseholdRMD.Conversions = nil
	pPartial.HouseholdRMD.MarketplaceCoverage.EndMonth = "2027-12"
	med := "2027-07"
	pPartial.HouseholdRMD.MarketplaceCoverage.MedicareStartMonth = &med
	pPartial.HouseholdRMD.MarketplaceCoverage.FutureRulesPolicy = &freeze
	pPartial.HouseholdRMD.MarketplaceCoverage.AnnualPremiumInflationBps = new(planning.Integer(500))
	partialRows, err := planning.Forecast(ctx, pPartial, 24)
	if err != nil {
		t.Fatalf("partial 2027 forecast: %v", err)
	}
	if partialRows[19].MarketplacePremiums != nil {
		t.Fatalf("expected no marketplace premiums in Jul 2027 after Medicare starts, got %+v", partialRows[19].MarketplacePremiums)
	}
	aPart := partialRows[24].MarketplacePremiums.Annual
	if aPart == nil || aPart.Year != 2027 || aPart.CoveredMonths != 6 || aPart.GrossPremium.Cents() != 6*128237 {
		t.Fatalf("partial 2027 Dec reconciliation = %+v, want 6 months gross $7,694.22", aPart)
	}

	// 4. Starting directly in 2027 with futureRulesPolicy: "freeze_2026" and per-year annualTaxAssumptions funding.
	p2027 := marketplacePlan(t)
	p2027.HouseholdRMD.FirstCalendarYear = 2027
	p2027.HouseholdRMD.Conversions = nil
	funding := p2027.HouseholdRMD.IncomeTaxFunding
	p2027.HouseholdRMD.IncomeTaxFunding = nil
	p2027.HouseholdRMD.AnnualTaxAssumptions = []planning.DistributionTaxYear{
		{Year: 2027, IncomeTaxFunding: funding},
	}
	p2027.HouseholdRMD.MarketplaceCoverage.StartMonth = "2027-01"
	p2027.HouseholdRMD.MarketplaceCoverage.EndMonth = "2027-12"
	p2027.HouseholdRMD.MarketplaceCoverage.FutureRulesPolicy = &freeze
	p2027.HouseholdRMD.MarketplaceCoverage.AnnualPremiumInflationBps = new(planning.Integer(500))
	rows2027, err := planning.Forecast(ctx, p2027, 12)
	if err != nil {
		t.Fatalf("2027-only freeze_2026 forecast: %v", err)
	}
	if a := rows2027[12].MarketplacePremiums.Annual; a == nil || a.Year != 2027 || a.GrossPremium.Cents() != 1538844 || a.FederalCredit.Cents() != 915348 {
		t.Fatalf("2027-only reconciliation = %+v", a)
	}
}
