package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func conversionLayerPlan(t *testing.T) planning.Plan {
	t.Helper()
	input, err := os.ReadFile("../../examples/roth-conversion-recapture.json")
	if err != nil {
		t.Fatal(err)
	}
	var q struct{ Plan planning.Plan }
	if err = json.Unmarshal(input, &q); err != nil {
		t.Fatal(err)
	}
	return q.Plan
}

func TestRothConversionLayerReceipt(t *testing.T) {
	p := conversionLayerPlan(t)
	cfg := p.HouseholdRMD
	slices.Reverse(cfg.RothContributionBasis[0].ConversionLayers)
	rows, err := planning.Forecast(t.Context(), p, 1)
	if err != nil {
		t.Fatal(err)
	}
	a, b := rows[1].RMD.OrderedDraws[0], rows[1].RMD.OrderedDraws[1]
	first, second := a.RothTaxation.ConversionLayers, b.RothTaxation.ConversionLayers
	if a.RothTaxation.RegularContributions.Cents() != 10000 || first[0].Year != 2021 || first[0].PreviouslyTaxable.Cents() != 10000 || first[0].PreviouslyNontaxable.Cents() != 5000 || first[0].RemainingNontaxable.Cents() != 5000 || second[0].PreviouslyNontaxable.Cents() != 5000 || second[1].RecapturePrincipal.Cents() != 40000 || second[1].RemainingNontaxable.Cents() != 10000 || b.RothTaxation.AdditionalTax.Cents() != 4000 || b.RothTaxation.OrdinaryTax.Cents() != 0 || rows[1].RetirementSpending.Funded.Cents() != 66000 {
		t.Fatalf("input-order-independent, owner-shared draw: %+v %+v", first, second)
	}
	c := isolatedCLI(t)
	payload, err := json.Marshal(map[string]any{"scenario": "layers", "plan": p})
	if err != nil {
		t.Fatal(err)
	}
	operationResult(t, c, string(payload), "ops", "create-scenario")
	raw := operationResult(t, c, `{"scenario":"layers","months":1}`, "ops", "saved-forecast-receipt")
	var replay []planning.MonthBalance
	if err = json.Unmarshal(operationResult(t, c, string(raw), "ops", "replay-forecast"), &replay); err != nil || !slices.EqualFunc(rows, replay, planning.MonthBalance.Equal) {
		t.Fatalf("receipt: %v", err)
	}
	for i := range cfg.WithdrawalOrder {
		cfg.WithdrawalOrder[i].OwnerBirthDate = "1966-07-01"
	}
	cfg.Accounts[0].BirthYear = 1966
	rows, err = planning.Forecast(t.Context(), p, 1)
	if err != nil || rows[1].RMD.OrderedDraws[1].RothTaxation.AdditionalTax.Cents() != 0 || rows[1].RetirementSpending.Funded.Cents() != 70000 {
		t.Fatalf("already age 59½ at opening: %v", err)
	}
}

func TestProjectedRothConversionLayers(t *testing.T) {
	p := conversionLayerPlan(t)
	h := p.HouseholdRMD
	h.RothContributionBasis[0].ConversionLayers = []planning.OpeningRothConversion{}
	h.RothContributionBasis[0].RemainingRegularContributions = planning.USDFromCents(0)
	h.RothAccounts = h.RothAccounts[:1]
	h.RothAccounts[0].OpeningBalance = planning.USDFromCents(0)
	h.WithdrawalOrder = h.WithdrawalOrder[:1]
	h.Accounts[0].PriorDecemberBalance = planning.USDFromCents(10000)
	h.Conversions = []planning.HouseholdRothConversion{{SourceID: "traditional", DestinationID: "roth", Year: 2026, Month: 1, Amount: planning.USDFromCents(10000), TaxPaymentSource: "cash"}}
	h.OtherOrdinaryIncome = planning.USDFromCents(5000000)
	p.Cash.InitialValue = planning.USDFromCents(1200)
	*p.DesiredAnnualSpend = planning.USDFromCents(9000 * 12)
	rows, err := planning.Forecast(t.Context(), p, 1)
	if err != nil {
		t.Fatal(err)
	}
	r := rows[1].RMD
	draw := r.OrderedDraws[0]
	if r.ConversionTaxFromCash.Cents() != 1200 || draw.RothTaxation.OrdinaryTax.Cents() != 0 || draw.RothTaxation.ConversionLayers[0].Year != 2026 || draw.RothTaxation.ConversionLayers[0].RecapturePrincipal.Cents() != 10000 || draw.Net.Cents() != 9000 {
		t.Fatal(r, draw)
	}
	h.OtherOrdinaryIncome = planning.USDFromCents(0)
	p.Cash.InitialValue = planning.USDFromCents(0)
	h.Conversions[0].Month = 2
	h.RothAccounts[0].OpeningBalance = planning.USDFromCents(10000)
	h.RothContributionBasis[0].RemainingRegularContributions = planning.USDFromCents(9000)
	rows, err = planning.Forecast(t.Context(), p, 2)
	if err != nil || rows[2].RMD.OrderedDraws[0].RothTaxation.AdditionalTax.Cents() != 1000 {
		t.Fatalf("regular-covered earlier draw: %v", err)
	}
	h.RothContributionBasis[0].RemainingRegularContributions = planning.USDFromCents(0)
	for _, months := range []int{1, 2} {
		_, err = planning.Forecast(t.Context(), p, months)
		if err == nil || !strings.Contains(err.Error(), "2026-02") || !strings.Contains(err.Error(), "2026-01") {
			t.Fatalf("annual recapture order across %d months: %v", months, err)
		}
	}
	h.Accounts[0].PriorDecemberBalance = planning.USDFromCents(0)
	if _, err = planning.Forecast(t.Context(), p, 1); err != nil {
		t.Fatalf("unfunded later conversion: %v", err)
	}
	h.Accounts[0].PriorDecemberBalance = planning.USDFromCents(10000)
	second := h.RothAccounts[0]
	second.ID = "outside"
	second.OwnerID = "River"
	h.RothAccounts = append(h.RothAccounts, second)
	h.Accounts[0].OwnerID = new("River")
	h.Conversions[0].DestinationID = "outside"
	if _, err = planning.Forecast(t.Context(), p, 1); err != nil {
		t.Fatalf("another owner's conversion: %v", err)
	}
}

func TestRothConversionLayerInput(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*planning.RothContributionBasisElection)
	}{
		{"missing complete history", func(p *planning.RothContributionBasisElection) { p.ConversionLayers = nil }},
		{"duplicate year", func(p *planning.RothContributionBasisElection) { p.ConversionLayers[1].Year = 2021 }},
		{"not an opening year", func(p *planning.RothContributionBasisElection) { p.ConversionLayers[0].Year = 2026 }},
		{"precedes first Roth", func(p *planning.RothContributionBasisElection) { p.ConversionLayers[0].Year = 2014 }},
		{"regular-only history", func(p *planning.RothContributionBasisElection) {
			p.BasisHistory = "regular_contributions_and_earnings_only"
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := conversionLayerPlan(t)
			test.change(&p.HouseholdRMD.RothContributionBasis[0])
			_, err := planning.Forecast(t.Context(), p, 1)
			if err == nil || !strings.Contains(err.Error(), "conversionLayers") {
				t.Fatal(err)
			}
		})
	}
}

func TestRothConversionRecaptureHalfCentAcrossMonths(t *testing.T) {
	p := conversionLayerPlan(t)
	h := p.HouseholdRMD
	h.RothAccounts = h.RothAccounts[:1]
	h.WithdrawalOrder = h.WithdrawalOrder[:1]
	h.RothAccounts[0].OpeningBalance = planning.USDFromCents(42)
	h.OtherOrdinaryIncome = planning.USDFromCents(5000000)
	*p.DesiredAnnualSpend = planning.USDFromCents(15 * 12)
	pool := &h.RothContributionBasis[0]
	pool.RemainingRegularContributions = planning.USDFromCents(2)
	pool.ConversionLayers = []planning.OpeningRothConversion{
		{Year: 2021, RemainingTaxable: planning.USDFromCents(4)},
		{Year: 2022, RemainingTaxable: planning.USDFromCents(1), RemainingNontaxable: planning.USDFromCents(1)},
	}
	rows, err := planning.Forecast(t.Context(), p, 3)
	if err != nil {
		t.Fatal(err)
	}
	d := rows[3].RMD.OrderedDraws[0]
	if d.Gross.Cents() != 5 || d.Net.Cents() != 4 || rows[3].RMD.RothAccounts[0].Balance.Cents() != 1 {
		t.Fatalf("month 3 should preserve the last cent when a 6-cent gross would round the annual additional tax up: %+v", d)
	}
}
