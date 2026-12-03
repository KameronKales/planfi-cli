package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func exceptionPlan(t *testing.T) planning.Plan {
	t.Helper()
	raw, err := os.ReadFile("../../examples/roth-exception-education.json")
	if err != nil {
		t.Fatal(err)
	}
	var q struct{ Plan planning.Plan }
	if err = json.Unmarshal(raw, &q); err != nil {
		t.Fatal(err)
	}
	return q.Plan
}

func TestRothExceptionPublicForecast(t *testing.T) {
	for _, tc := range []struct {
		code                                               planning.RothExceptionCode
		first                                              int
		qualified, exempt, taxable, ordinary, penalty, net int64
	}{
		{"02", 2021, 0, 400000, 600000, 72000, 20000, 508000},
		{"03", 2021, 400000, 0, 200000, 24000, 20000, 556000},
		{"03", 2022, 0, 400000, 600000, 72000, 20000, 508000},
		{"05", 2021, 0, 400000, 600000, 72000, 20000, 508000},
		{"07", 2021, 0, 400000, 600000, 72000, 20000, 508000},
		{"08", 2021, 0, 400000, 600000, 72000, 20000, 508000},
		{"09", 2021, 400000, 0, 200000, 24000, 20000, 556000},
		{"09", 2022, 0, 400000, 600000, 72000, 20000, 508000},
		{"10", 2021, 0, 400000, 600000, 72000, 20000, 508000},
		{"11", 2021, 0, 400000, 600000, 72000, 20000, 508000},
		{"19", 2021, 0, 100000, 600000, 72000, 50000, 478000},
		{"20", 2021, 0, 400000, 600000, 72000, 20000, 508000},
		{"22", 2021, 0, 250000, 600000, 72000, 35000, 493000},
		{"23", 2021, 0, 100000, 600000, 72000, 50000, 478000},
	} {
		t.Run(string(tc.code), func(t *testing.T) {
			p := exceptionPlan(t)
			cfg := p.HouseholdRMD
			b := &cfg.RothContributionBasis[0]
			e := &b.Exceptions[0]
			e.Code = tc.code
			cfg.WithdrawalOrder[0].FirstRothContributionYear = new(planning.Integer(tc.first))
			switch tc.code {
			case "09":
				b.PriorFirstHomeDistributions = new(planning.USDFromCents(600000))
			case "19", "22":
				e.EventID = new("event-a")
				e.EventDate = new("2025-01-02")
				e.PriorEventDistributions = new(planning.USDFromCents(400000))
				if tc.code == "22" {
					e.PriorEventDistributions = new(planning.USDFromCents(50000))
					e.AccountID = new("roth")
				}
			case "20":
				e.EventDate = new("2026-01-01")
			case "23":
				e.AccountID = new("roth")
			}
			rows, err := planning.Forecast(t.Context(), p, 1)
			if err != nil {
				t.Fatal(err)
			}
			d := rows[1].RMD.OrderedDraws[0]
			tax := d.RothTaxation
			evidence := tax.Exceptions[0]
			if d.Gross.Cents() != 600000 || d.Net.Cents() != tc.net || tax.TaxableEarnings.Cents() != tc.taxable || tax.OrdinaryTax.Cents() != tc.ordinary || tax.AdditionalTax.Cents() != tc.penalty || evidence.Code != string(tc.code) || evidence.QualifiedDistribution.Cents() != tc.qualified || evidence.PenaltyExempt.Cents() != tc.exempt || rows[1].RetirementSpending.Funded.Cents() != tc.net || rows[1].RMD.RothAccounts[0].Balance.Cents() != 0 {
				t.Fatalf("draw %+v, taxation %+v, evidence %+v", d, tax, evidence)
			}
			if tc.code == "09" && tc.first == 2021 {
				if tax.FirstHomeLifetimeUsed.Cents() != 1000000 {
					t.Fatal(tax)
				}
				c := isolatedCLI(t)
				body, _ := json.Marshal(map[string]any{"plan": p, "scenario": "exception"})
				operationResult(t, c, string(body), "ops", "create-scenario")
				receipt := operationResult(t, c, `{"scenario":"exception","months":1}`, "ops", "saved-forecast-receipt")
				var replay []planning.MonthBalance
				if err := json.Unmarshal(operationResult(t, c, string(receipt), "ops", "replay-forecast"), &replay); err != nil || !rows[1].Equal(replay[1]) {
					t.Fatal(replay, err)
				}
			}
		})
	}
}

func TestRothExceptionSourcesAndCarryforward(t *testing.T) {
	p := exceptionPlan(t)
	h := p.HouseholdRMD
	b := &h.RothContributionBasis[0]
	h.OtherOrdinaryIncome = planning.USDFromCents(0)
	second := h.RothAccounts[0]
	second.ID = "second"
	second.OpeningBalance = planning.USDFromCents(350000)
	h.RothAccounts[0].OpeningBalance = planning.USDFromCents(250000)
	h.RothAccounts = append(h.RothAccounts, second)
	src := h.WithdrawalOrder[0]
	src.AccountID = "second"
	h.WithdrawalOrder = append(h.WithdrawalOrder, src)
	project := func(months int) []planning.MonthBalance {
		t.Helper()
		rows, err := planning.Forecast(t.Context(), p, months)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	rows := project(1)
	draws := rows[1].RMD.OrderedDraws
	if draws[0].RothTaxation.Exceptions[0].PenaltyExempt.Cents() != 250000 || draws[1].RothTaxation.Exceptions[0].PenaltyExempt.Cents() != 150000 || draws[1].RothTaxation.AdditionalTax.Cents() != 20000 {
		t.Fatal(draws)
	}
	// A spouse does not receive the first owner's unused election.
	h.RothAccounts[1].OwnerID = "River"
	h.WithdrawalOrder[1].OwnerID = "River"
	h.RothContributionBasis = append(h.RothContributionBasis, planning.RothContributionBasisElection{OwnerID: "River", BasisHistory: "regular_contributions_and_earnings_only", PenaltyException: "none"})
	if d := project(1)[1].RMD.OrderedDraws[1]; d.RothTaxation.AdditionalTax.Cents() != 35000 || len(d.RothTaxation.Exceptions) != 0 {
		t.Fatal(d)
	}
	p = exceptionPlan(t)
	h = p.HouseholdRMD
	h.OtherOrdinaryIncome = planning.USDFromCents(0)
	b = &h.RothContributionBasis[0]
	p.DesiredAnnualSpend = new(planning.USDFromCents(120000))
	b.RemainingRegularContributions = planning.USDFromCents(120000)
	e := &b.Exceptions[0]
	e.Code = "09"
	e.QualifiedAmount = planning.USDFromCents(10000)
	b.PriorFirstHomeDistributions = new(planning.USDFromCents(0))
	rows = project(13)
	if jan := rows[13].RMD.OrderedDraws[0]; jan.Gross.Cents() != 11111 || jan.RothTaxation.RegularContributions.Cents() != 0 || jan.RothTaxation.TaxableEarnings.Cents() != 11111 || jan.RothTaxation.AdditionalTax.Cents() != 1111 {
		t.Fatal(jan)
	}
	// Form 8606's conversion-basis worksheet uses the same prior gross distribution adjustment.
	b.RemainingRegularContributions = planning.USDFromCents(0)
	b.BasisHistory = "regular_contributions_conversions_and_earnings"
	b.ConversionLayers = []planning.OpeningRothConversion{{Year: 2020, RemainingNontaxable: planning.USDFromCents(120000)}}
	rows = project(13)
	if jan := rows[13].RMD.OrderedDraws[0]; jan.RothTaxation.TaxableEarnings.Cents() != 11111 || jan.RothTaxation.ConversionLayers[0].RemainingNontaxable.Cents() != 0 {
		t.Fatal(jan)
	}
}

func TestRothExceptionInputEvidence(t *testing.T) {
	for _, change := range []func(*planning.RothContributionBasisElection){
		func(b *planning.RothContributionBasisElection) { b.Exceptions = nil },
		func(b *planning.RothContributionBasisElection) { b.PenaltyException = "none" },
		func(b *planning.RothContributionBasisElection) { b.Exceptions[0].Code = "04" },
		func(b *planning.RothContributionBasisElection) { b.Exceptions[0].Code = "21" },
		func(b *planning.RothContributionBasisElection) { b.Exceptions[0].Code = "99" },
		func(b *planning.RothContributionBasisElection) { b.Exceptions[0].Code = "09" },
		func(b *planning.RothContributionBasisElection) {
			b.Exceptions[0].Code = "09"
			b.PriorFirstHomeDistributions = new(planning.USDFromCents(1000001))
		},
		func(b *planning.RothContributionBasisElection) { b.Exceptions[0].AccountID = new("other-owners-ira") },
		func(b *planning.RothContributionBasisElection) { b.Exceptions = append(b.Exceptions, b.Exceptions[0]) },
		func(b *planning.RothContributionBasisElection) {
			b.Exceptions[0].Code = "20"
			b.Exceptions[0].EventDate = new("2026-01-02")
		},
		func(b *planning.RothContributionBasisElection) {
			b.Exceptions[0].Code = "19"
			b.Exceptions[0].EventDate = new("2025-01-01")
			b.Exceptions[0].EventID = new("event")
			b.Exceptions[0].PriorEventDistributions = new(planning.USDFromCents(0))
		},
		func(b *planning.RothContributionBasisElection) {
			b.Exceptions[0].Code = "22"
			b.Exceptions[0].Year = 2027
		},
		func(b *planning.RothContributionBasisElection) {
			b.Exceptions[0].Code = "23"
			b.Exceptions[0].AccountID = new("roth")
			next := b.Exceptions[0]
			next.Year = 2029
			b.Exceptions = append(b.Exceptions, next)
		},
	} {
		p := exceptionPlan(t)
		change(&p.HouseholdRMD.RothContributionBasis[0])
		if _, err := planning.Forecast(t.Context(), p, 1); err == nil {
			t.Fatal("accepted", p.HouseholdRMD.RothContributionBasis[0])
		}
	}
}

func TestDocumentedReliefOnConversionRecapture(t *testing.T) {
	p := exceptionPlan(t)
	h := p.HouseholdRMD
	b := &h.RothContributionBasis[0]
	b.BasisHistory = "regular_contributions_conversions_and_earnings"
	b.ConversionLayers = []planning.OpeningRothConversion{{Year: 2025, RemainingTaxable: planning.USDFromCents(600000)}}
	for _, test := range []struct {
		additional, net int64
		second          bool
	}{{20000, 580000, false}, {0, 600000, true}} {
		if test.second {
			second := b.Exceptions[0]
			second.Code = "05"
			b.Exceptions = append(b.Exceptions, second)
		}
		rows, err := planning.Forecast(t.Context(), p, 1)
		if err != nil {
			t.Fatal(err)
		}
		d := rows[1].RMD.OrderedDraws[0]
		tax := d.RothTaxation
		if d.Net.Cents() != test.net || tax.AdditionalTax.Cents() != test.additional || tax.OrdinaryTax.Cents() != 0 || tax.TaxableEarnings.Cents() != 0 || tax.ConversionLayers[0].RecapturePrincipal.Cents() != 600000 || tax.Exceptions[0].PenaltyExempt.Cents() != 400000 {
			t.Fatal(d, tax)
		}
		if test.second && (tax.Exceptions[1].PenaltyExempt.Cents() != 200000 || tax.Exceptions[1].RemainingEligible.Cents() != 200000) {
			t.Fatal(tax.Exceptions)
		}
	}
}
