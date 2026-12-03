package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func earlyRothPlan(t *testing.T) planning.Plan {
	t.Helper()
	b, err := os.ReadFile("../../examples/early-roth-spending.json")
	if err != nil {
		t.Fatal(err)
	}
	var input struct{ Plan planning.Plan }
	if err = json.Unmarshal(b, &input); err != nil {
		t.Fatal(err)
	}
	return input.Plan
}

func TestEarlyRothSpending(t *testing.T) {
	for _, tt := range []struct {
		name                                                        string
		age                                                         int
		net, gross, regular, taxable, ordinary, additional, pension int64
	}{
		{"below basis", 50, 900000, 900000, 900000, 0, 0, 0, 0},
		{"at basis", 50, 1000000, 1000000, 1000000, 0, 0, 0, 0},
		{"exceeds basis", 50, 1090000, 1100000, 1000000, 100000, 0, 10000, 0},
		{"taxable ordinary", 50, 1078000, 1100000, 1000000, 100000, 12000, 10000, 5000000},
		{"qualified", 60, 1100000, 1100000, 1000000, 0, 0, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := earlyRothPlan(t)
			cfg := p.HouseholdRMD
			if tt.age == 60 {
				cfg.Accounts[0].BirthYear = 1966
				cfg.WithdrawalOrder[0].OwnerBirthDate = "1966-01-01"
				*p.Age = 60
				*p.RetirementAge = 60
			}
			*p.DesiredAnnualSpend = planning.USDFromCents(tt.net * 12)
			cfg.OtherOrdinaryIncome = planning.USDFromCents(tt.pension)
			rows, err := planning.Forecast(t.Context(), p, 1)
			if err != nil {
				t.Fatal(err)
			}
			row := rows[1]
			d := row.RMD.OrderedDraws[0]
			tax := d.RothTaxation
			if tax == nil || d.Gross.Cents() != tt.gross || d.FederalTax.Cents() != tt.ordinary+tt.additional || d.Net.Cents() != tt.net || tax.RegularContributions.Cents() != tt.regular || tax.TaxableEarnings.Cents() != tt.taxable || tax.OrdinaryTax.Cents() != tt.ordinary || tax.AdditionalTax.Cents() != tt.additional || tax.RemainingOwnerBasis.Cents() != 1000000-tt.regular || row.RMD.RothAccounts[0].Balance.Cents() != 1250000-tt.gross || row.RetirementSpending.Funded.Cents() != tt.net || row.RetirementSpending.Unmet.Cents() != 0 || row.Cash.Cents() != 0 {
				t.Fatalf("draw %+v tax %+v household %+v", d, tax, row)
			}
			c := isolatedCLI(t)
			payload, _ := json.Marshal(map[string]any{"plan": p, "months": 1})
			var cli []planning.MonthBalance
			if err = json.Unmarshal(operationResult(t, c, string(payload), "ops", "forecast"), &cli); err != nil || len(cli) != 2 || !rows[1].Equal(cli[1]) {
				t.Fatalf("CLI disagreement: %v", err)
			}
			if tt.name == "exceeds basis" {
				payload, _ = json.Marshal(map[string]any{"plan": p, "scenario": "early"})
				operationResult(t, c, string(payload), "ops", "create-scenario")
				receipt := operationResult(t, c, `{"scenario":"early","months":1}`, "ops", "saved-forecast-receipt")
				if err = json.Unmarshal(operationResult(t, c, string(receipt), "ops", "replay-forecast"), &cli); err != nil || !rows[1].Equal(cli[1]) {
					t.Fatalf("receipt disagreement: %v", err)
				}
			}
		})
	}
}

func TestRothPoolOwnerAndQualification(t *testing.T) {
	p := earlyRothPlan(t)
	cfg := p.HouseholdRMD
	first := &cfg.RothAccounts[0]
	second := *first
	second.ID = "other"
	first.OpeningBalance = planning.USDFromCents(600000)
	second.OpeningBalance = planning.USDFromCents(650000)
	cfg.RothAccounts = append(cfg.RothAccounts, second)
	src := cfg.WithdrawalOrder[0]
	src.AccountID = second.ID
	cfg.WithdrawalOrder = append(cfg.WithdrawalOrder, src)
	*p.DesiredAnnualSpend = planning.USDFromCents(1090000 * 12)
	project := func() []planning.MonthBalance {
		t.Helper()
		rs, err := planning.Forecast(t.Context(), p, 2)
		if err != nil {
			t.Fatal(err)
		}
		return rs
	}
	rows := project()
	draws := rows[1].RMD.OrderedDraws
	if draws[0].RothTaxation.RemainingOwnerBasis.Cents() != 400000 || draws[1].RothTaxation.RegularContributions.Cents() != 400000 || draws[1].RothTaxation.AdditionalTax.Cents() != 10000 || rows[2].RMD.OrderedDraws[1].RothTaxation.RegularContributions.Cents() != 0 {
		t.Fatal(draws)
	}
	cfg.RothAccounts[1].OwnerID = "River"
	cfg.WithdrawalOrder[1].OwnerID = "River"
	pool := cfg.RothContributionBasis[0]
	pool.OwnerID = "River"
	pool.RemainingRegularContributions = planning.USDFromCents(0)
	cfg.RothContributionBasis = append(cfg.RothContributionBasis, pool)
	rows = project()
	draws = rows[1].RMD.OrderedDraws
	if draws[1].RothTaxation.RegularContributions.Cents() != 0 || draws[1].RothTaxation.AdditionalTax.Cents() == 0 || draws[0].RothTaxation.RemainingOwnerBasis.Cents() != 400000 {
		t.Fatal(draws)
	}
	// Turns 59½ on February 1. The owner's first Roth year has already seasoned.
	p = earlyRothPlan(t)
	cfg = p.HouseholdRMD
	cfg.Accounts[0].BirthYear = 1966
	cfg.WithdrawalOrder[0].OwnerBirthDate = "1966-08-01"
	cfg.RothContributionBasis[0].RemainingRegularContributions = planning.USDFromCents(0)
	*p.DesiredAnnualSpend = planning.USDFromCents(90000 * 12)
	rows = project()
	if rows[1].RMD.OrderedDraws[0].RothTaxation.AdditionalTax.Cents() != 10000 || rows[2].RMD.OrderedDraws[0].RothTaxation.TaxableEarnings.Cents() != 0 {
		t.Fatal(rows)
	}
	// At or past 59½ but inside the five-tax-year period: taxable earnings, no additional tax.
	cfg.WithdrawalOrder[0].FirstRothContributionYear = new(planning.Integer(2025))
	rows = project()
	if tax := rows[2].RMD.OrderedDraws[0].RothTaxation; tax.AdditionalTax.Cents() != 0 || tax.TaxableEarnings.Cents() != 90000 {
		t.Fatal(tax)
	}
}

func TestRothUsesSmallestGrossAcrossRoundedTaxes(t *testing.T) {
	p := earlyRothPlan(t)
	p.HouseholdRMD.RothContributionBasis[0].RemainingRegularContributions = planning.USDFromCents(0)
	p.HouseholdRMD.RothAccounts[0].OpeningBalance = planning.USDFromCents(100)
	p.HouseholdRMD.OtherOrdinaryIncome = planning.USDFromCents(5000000)
	*p.DesiredAnnualSpend = planning.USDFromCents(48)
	rows, err := planning.Forecast(t.Context(), p, 1)
	if err != nil {
		t.Fatal(err)
	}
	// A 4-cent draw has zero rounded tax. A 5-cent draw costs two cents
	// in separately rounded taxes, and a 6-cent draw funds the same 4 cents.
	draw := rows[1].RMD.OrderedDraws[0]
	if draw.Gross.Cents() != 4 || draw.Net.Cents() != 4 || draw.FederalTax.Cents() != 0 {
		t.Fatal(draw)
	}
}

func TestRothMaximizesFundedSpendingWithLimitedBalances(t *testing.T) {
	p := earlyRothPlan(t)
	cfg := p.HouseholdRMD
	cfg.RothContributionBasis[0].RemainingRegularContributions = planning.USDFromCents(0)
	cfg.RothAccounts[0].OpeningBalance = planning.USDFromCents(5)
	cfg.OtherOrdinaryIncome = planning.USDFromCents(5000000)
	*p.DesiredAnnualSpend = planning.USDFromCents(60)
	rows, err := planning.Forecast(t.Context(), p, 1)
	if err != nil {
		t.Fatal(err)
	}
	if r := rows[1]; r.RetirementSpending.Funded.Cents() != 4 || r.RetirementSpending.Unmet.Cents() != 1 || r.RMD.RothAccounts[0].Balance.Cents() != 1 {
		t.Fatal(r)
	}
	second := cfg.RothAccounts[0]
	second.ID = "second"
	second.OpeningBalance = planning.USDFromCents(10)
	cfg.RothAccounts = append(cfg.RothAccounts, second)
	source := cfg.WithdrawalOrder[0]
	source.AccountID = "second"
	cfg.WithdrawalOrder = append(cfg.WithdrawalOrder, source)
	rows, err = planning.Forecast(t.Context(), p, 1)
	if err != nil {
		t.Fatal(err)
	}
	d := rows[1].RMD.OrderedDraws
	if rows[1].RetirementSpending.Funded.Cents() != 5 || d[0].Gross.Cents() != 4 || d[1].Gross.Cents() != 3 || d[1].FederalTax.Cents() != 2 {
		t.Fatal(rows[1], d)
	}
}

func TestRothMonthEndBirthday(t *testing.T) {
	p := earlyRothPlan(t)
	cfg := p.HouseholdRMD
	cfg.Accounts[0].BirthYear = 1966
	cfg.WithdrawalOrder[0].OwnerBirthDate = "1966-08-31"
	cfg.RothContributionBasis[0].RemainingRegularContributions = planning.USDFromCents(0)
	*p.DesiredAnnualSpend = planning.USDFromCents(120000)
	rows, err := planning.Forecast(t.Context(), p, 3)
	if err != nil {
		t.Fatal(err)
	}
	if rows[2].RMD.OrderedDraws[0].RothTaxation.AdditionalTax.Cents() == 0 || rows[3].RMD.OrderedDraws[0].RothTaxation.TaxableEarnings.Cents() != 0 {
		t.Fatal(rows)
	}
}

func TestEarlyRothInputScope(t *testing.T) {
	for _, tt := range []struct {
		name, path string
		mutate     func(*planning.HouseholdRMD)
	}{
		{"unknown basis", "ownerBirthDate", func(h *planning.HouseholdRMD) { h.RothContributionBasis = nil }},
		{"duplicate owner", "ownerId", func(h *planning.HouseholdRMD) {
			h.RothContributionBasis = append(h.RothContributionBasis, h.RothContributionBasis[0])
		}},
		{"conversion history", "basisHistory", func(h *planning.HouseholdRMD) { h.RothContributionBasis[0].BasisHistory = "conversion_layers" }},
		{"exception", "penaltyException", func(h *planning.HouseholdRMD) { h.RothContributionBasis[0].PenaltyException = "education" }},
		{"no linked withdrawal", "withdrawalOrder", func(h *planning.HouseholdRMD) { h.WithdrawalOrder = nil }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := earlyRothPlan(t)
			tt.mutate(p.HouseholdRMD)
			_, err := planning.Forecast(t.Context(), p, 1)
			if err == nil || !strings.Contains(err.Error(), tt.path) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
