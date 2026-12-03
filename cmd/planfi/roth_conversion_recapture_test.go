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
		rows, err = planning.Forecast(t.Context(), p, months)
		if err != nil {
			t.Fatal(err)
		}
		january := rows[1].RMD.OrderedDraws[0].RothTaxation
		if january.TaxableEarnings.Cents() != 0 || january.ConversionLayers[0].RecapturePrincipal.Cents() != 10000 ||
			january.AdditionalTax.Cents() != 1000 || rows[1].RMD.RothAccounts[0].Credited.Cents() != 0 {
			t.Fatalf("annual ordering across %d months: %+v", months, january)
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

func TestRothAnnualOrderForecastAndReceipt(t *testing.T) {
	data, err := os.ReadFile("../../examples/roth-annual-order.json")
	if err != nil {
		t.Fatal(err)
	}
	var req struct {
		Plan   planning.Plan `json:"plan"`
		Months int           `json:"months"`
	}
	if err := json.Unmarshal(data, &req); err != nil {
		t.Fatal(err)
	}
	c := isolatedCLI(t)
	h := req.Plan.HouseholdRMD
	for _, funded := range []int64{0, 1, 4000, 9999, 10000} {
		h.Accounts[0].PriorDecemberBalance = planning.USDFromCents(funded)
		full, err := planning.Forecast(t.Context(), req.Plan, 12)
		if err != nil {
			t.Fatal(err)
		}
		jan := full[1].RMD.OrderedDraws[0]
		d := jan.RothTaxation
		var principal int64
		for _, layer := range d.ConversionLayers {
			principal += layer.RecapturePrincipal.Cents()
			if layer.Year != 2026 || layer.RemainingTaxable.Cents() != 0 {
				t.Fatal(layer)
			}
		}
		if principal != funded || d.TaxableEarnings.Cents() != 10000-funded || d.AdditionalTax.Cents() != 1000 ||
			jan.Net.Cents() != 9000 || full[1].RMD.RothAccounts[1].Balance.Cents() != 0 ||
			full[12].RMD.RothAccounts[1].Credited.Cents() != funded || full[12].RMD.Unconverted.Cents() != 10000-funded {
			t.Fatalf("funded %d: Jan %+v / Dec %+v", funded, jan, full[12].RMD)
		}
		prefix, err := planning.Forecast(t.Context(), req.Plan, 1)
		if err != nil || !slices.EqualFunc(prefix, full[:2], planning.MonthBalance.Equal) {
			t.Fatalf("wrong prefix for %d: %v", funded, err)
		}
	}
	body, err := json.Marshal(map[string]any{"scenario": "annual-layer", "plan": req.Plan})
	if err != nil {
		t.Fatal(err)
	}
	operationResult(t, c, string(body), "ops", "create-scenario")
	receipt := operationResult(t, c, `{"scenario":"annual-layer","months":1}`, "ops", "saved-forecast-receipt")
	want, err := planning.Forecast(t.Context(), req.Plan, 1)
	if err != nil {
		t.Fatal(err)
	}
	var replay []planning.MonthBalance
	if err = json.Unmarshal(operationResult(t, c, string(receipt), "ops", "replay-forecast"), &replay); err != nil || !slices.EqualFunc(replay, want, planning.MonthBalance.Equal) {
		t.Fatalf("annual replay: %v", err)
	}

	h.Conversions[0].Year = 2027
	rows, err := planning.Forecast(t.Context(), req.Plan, 13)
	if err != nil || rows[1].RMD.OrderedDraws[0].RothTaxation.TaxableEarnings.Cents() != 10000 {
		t.Fatalf("cross-year earnings: %v", err)
	}
	h.Conversions[0].Year = 2026
	h.OtherOrdinaryIncome = planning.USDFromCents(4400000)
	req.Months = 1
	input, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	output, err := c.call(string(input), "--json", "ops", "forecast")
	if err == nil || !strings.Contains(output, `"code":"invalid_input"`) ||
		!strings.Contains(output, `"pointer":"/plan/householdRmd/conversions"`) ||
		!strings.Contains(output, "insufficient cash for federal conversion tax in projection month 12") {
		t.Fatalf("elected cash tax on later conversion: %s (%v)", output, err)
	}
	// With later traditional withdrawals, the actual amount available to convert
	// can be zero despite an opening balance and a requested conversion.
	*req.Plan.Age, *req.Plan.RetirementAge = 60, 60
	h.Accounts[0].BirthYear = 1966
	h.WithdrawalOrder[0].OwnerBirthDate = "1966-01-01"
	h.WithdrawalOrder[0].FirstRothContributionYear = new(planning.Integer(2025))
	h.WithdrawalOrder = append(h.WithdrawalOrder, planning.RetirementWithdrawalSource{AccountID: "traditional", OwnerID: "Juniper", OwnerBirthDate: "1966-01-01"})
	rows, err = planning.Forecast(t.Context(), req.Plan, 12)
	if err != nil || rows[1].RMD.OrderedDraws[0].RothTaxation.TaxableEarnings.Cents() != 10000 ||
		rows[12].RMD.Converted.Cents() != 0 {
		t.Fatalf("intervening traditional spending: %v", err)
	}
}

func TestRothAnnualSummaryAndFirstHomeCarry(t *testing.T) {
	data, err := os.ReadFile("../../examples/roth-annual-order.json")
	if err != nil {
		t.Fatal(err)
	}
	var req struct{ Plan planning.Plan }
	if err = json.Unmarshal(data, &req); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(req.Plan)
	if err != nil {
		t.Fatal(err)
	}
	raw := operationResult(t, isolatedCLI(t), string(body), "invest", "forecast", "-")
	var report struct {
		Data struct {
			Summary []struct {
				Draws []struct {
					Gross, Net, FederalTax float64
					Tax                    struct {
						TaxableEarnings  float64
						ConversionLayers []struct{ RecapturePrincipal, RemainingTaxable float64 }
					} `json:"rothTaxation"`
				} `json:"rmdOrderedDraws"`
			}
		}
	}
	if err = json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	year := report.Data.Summary[1].Draws[0]
	if year.Gross != 100 || year.Net != 90 || year.FederalTax != 10 || year.Tax.TaxableEarnings != 0 ||
		len(year.Tax.ConversionLayers) != 1 || year.Tax.ConversionLayers[0].RecapturePrincipal != 100 || year.Tax.ConversionLayers[0].RemainingTaxable != 0 {
		t.Fatalf("annual receipt: %+v", year)
	}

	// For a seasoned home purchase, the prior-year Form 8606 basis chart
	// refigures line 23 before the line 20 homebuyer reduction.
	h := req.Plan.HouseholdRMD
	*req.Plan.DesiredAnnualSpend = planning.USDFromCents(120000)
	h.RothAccounts[0].OpeningBalance = planning.USDFromCents(500000)
	pool := &h.RothContributionBasis[0]
	pool.RemainingRegularContributions = planning.USDFromCents(110000)
	pool.PenaltyException = "documented"
	pool.PriorFirstHomeDistributions = new(planning.USDFromCents(0))
	pool.Exceptions = []planning.RothDistributionException{{Code: "09", Year: 2026, Month: 1, QualifiedAmount: planning.USDFromCents(10000)}}
	rows, err := planning.Forecast(t.Context(), req.Plan, 13)
	if err != nil {
		t.Fatal(err)
	}
	first, next := rows[1].RMD.OrderedDraws[0], rows[13].RMD.OrderedDraws[0]
	if first.Gross.Cents() != 10000 || first.RothTaxation.Exceptions[0].QualifiedDistribution.Cents() != 10000 ||
		rows[12].RMD.RothAccounts[1].Credited.Cents() != 10000 || next.Gross.Cents() != 11111 ||
		next.RothTaxation.TaxableEarnings.Cents() != 11111 || next.RothTaxation.AdditionalTax.Cents() != 1111 {
		t.Fatalf("year-close Form 8606 home carry: %+v / %+v", first, next)
	}
}
