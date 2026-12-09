package main

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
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

	// 1. Omitting futureRulesPolicy for 2027+ coverage continues to be rejected.
	pRej := marketplacePlan(t)
	pRej.HouseholdRMD.Conversions = nil
	pRej.HouseholdRMD.OtherOrdinaryIncome = planning.USDFromCents(4500000)
	pRej.HouseholdRMD.MarketplaceCoverage.StartMonth = "2026-01"
	pRej.HouseholdRMD.MarketplaceCoverage.EndMonth = "2027-12"
	if _, err := planning.Forecast(ctx, pRej, 24); err == nil {
		t.Fatal("expected Forecast to reject 2027+ marketplaceCoverage when futureRulesPolicy is omitted")
	}

	// 2. Opt-in futureRulesPolicy: "freeze_2026" across 24 months (both 0 bps and 500 bps inflation)
	// reconciles December 2026 and December 2027 to the exact cent against CompareHealthcareBridge.
	for _, inflBps := range []int{0, 500} {
		t.Run(fmt.Sprintf("inflation_%dbps", inflBps), func(t *testing.T) {
			p := marketplacePlan(t)
			p.HouseholdRMD.Conversions = nil
			p.HouseholdRMD.OtherOrdinaryIncome = planning.USDFromCents(4500000)
			mc := p.HouseholdRMD.MarketplaceCoverage
			mc.StartMonth = "2026-01"
			mc.EndMonth = "2027-12"
			pol := planning.HouseholdRMDMarketplaceCoverageFutureRulesPolicyKindFreeze2026
			mc.FutureRulesPolicy = &pol
			if inflBps > 0 {
				v := planning.Integer(inflBps)
				mc.AnnualPremiumInflationBps = &v
			}

			rows, err := planning.Forecast(ctx, p, 24)
			if err != nil {
				t.Fatalf("24-month freeze_2026 Forecast failed: %v", err)
			}
			if len(rows) != 25 {
				t.Fatalf("expected 25 rows (0..24), got %d", len(rows))
			}

			// Compare directly against CompareHealthcareBridge (aca_immediate).
			sz := 1
			ord := planning.USDFromCents(4500000)
			hbRes, err := planning.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{
				CoverageStartMonth: "2026-01",
				MedicareStartMonth: "2028-01",
				State:              "CA",
				HouseholdSize:      &sz,
				FilingStatus:       "single",
				OrdinaryIncome:     &ord,
				Marketplace: &planning.HealthcareBridgeMarketplace{
					MonthlyEnrollmentPremium:  planning.USDFromCents(122130),
					MonthlyBenchmarkPremium:   planning.USDFromCents(122130),
					Eligibility:               "eligible_federal_coverage",
					AnnualPremiumInflationBps: inflBps,
				},
				FutureRulesPolicy: "freeze_2026",
			})
			if err != nil || hbRes.Status != "complete" || len(hbRes.Strategies) != 1 || len(hbRes.Strategies[0].Years) != 2 {
				t.Fatalf("CompareHealthcareBridge failed: %+v (%v)", hbRes, err)
			}

			for idx, monthIdx := range []int{12, 24} {
				mp := rows[monthIdx].MarketplacePremiums
				if mp == nil || mp.Annual == nil {
					t.Fatalf("month %d missing marketplacePremiums.annual", monthIdx)
				}
				a := mp.Annual
				want := hbRes.Strategies[0].Years[idx]
				if a.Year != want.Year ||
					a.CoveredMonths != want.AcaMonths ||
					a.MAGI.Cents() != want.Magi.Cents() ||
					a.GrossPremium.Cents() != want.AcaGrossPremium.Cents() ||
					a.BenchmarkPremium.Cents() != want.AcaBenchmarkPremium.Cents() ||
					a.FederalCredit.Cents() != want.AcaFederalCredit.Cents() ||
					a.NetPremium.Cents() != want.AcaNetPremium.Cents() ||
					a.FederalIncomeTax.Cents() != want.FederalIncomeTax.Cents() {
					t.Fatalf("year %d parity mismatch:\nforecast: %+v\nbridge:   %+v", want.Year, a, want)
				}
			}

			// 3. Verify saved scenario forwards futureRulesPolicy & annualPremiumInflationBps into (*Household).CompareHealthcareBridge.
			if inflBps == 500 {
				t.Run("saved_scenario", func(t *testing.T) {
					h, err := planning.WithStore(memory.New())
					if err != nil {
						t.Fatal(err)
					}
					defer h.Close()
					if _, err := h.CreateScenario(ctx, "multi-aca", p); err != nil {
						t.Fatal(err)
					}
					savedHB, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{
						Scenario: "multi-aca",
					})
					if err != nil || savedHB.Status != "complete" || len(savedHB.Strategies) != 1 || len(savedHB.Strategies[0].Years) != 2 {
						t.Fatalf("saved scenario CompareHealthcareBridge failed: %+v (%v)", savedHB, err)
					}
					if savedHB.Strategies[0].TotalNetPremium.Cents() != hbRes.Strategies[0].TotalNetPremium.Cents() {
						t.Fatalf("saved scenario totalNetPremium = %s, want %s", savedHB.Strategies[0].TotalNetPremium, hbRes.Strategies[0].TotalNetPremium)
					}
				})
			}
		})
	}
}
