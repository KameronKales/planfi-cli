package planning

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
)

func insuredMortgageFixture(t *testing.T) Plan {
	t.Helper()
	data, err := os.ReadFile("../examples/mortgage-insurance.json")
	if err != nil {
		t.Fatal(err)
	}
	var input struct{ Plan Plan }
	if err := json.Unmarshal(data, &input); err != nil {
		t.Fatal(err)
	}
	return input.Plan
}

func TestMortgageInsurancePublicForecast(t *testing.T) {
	plan := insuredMortgageFixture(t)
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()
	if _, err := h.CreateScenario(ctx, "home", plan); err != nil {
		t.Fatal(err)
	}
	saved, err := h.Forecast(ctx, "home", 6)
	if err != nil {
		t.Fatal(err)
	}
	direct, err := Forecast(ctx, plan, 6)
	if err != nil {
		t.Fatal(err)
	}
	// An inactive specialist panel switches dispatch to the detailed engine.
	plan.InsuranceNeeds = &InsuranceNeeds{Enabled: new(false)}
	detailed, err := Forecast(ctx, plan, 6)
	if err != nil {
		t.Fatal(err)
	}
	for i := range direct {
		if !slices.Equal(direct[i].PrivateMortgageInsurance, detailed[i].PrivateMortgageInsurance) || direct[i].Cash != detailed[i].Cash || direct[i].DebtBalance != detailed[i].DebtBalance {
			t.Fatalf("detailed mortgage engine diverged at %d: %+v / %+v", i, direct[i], detailed[i])
		}
	}
	expected := []int64{8050573, 8000899, 7950976, 7900804, 7850381, 7799706}
	for i, want := range expected {
		row := saved[i+1]
		if !row.Equal(direct[i+1]) {
			t.Fatalf("saved forecast differed at payment %d", i+1)
		}
		p := row.PrivateMortgageInsurance[0]
		if p.Payment != i+1 || p.ScheduledPrincipal.Cents() != want || row.RestrictedEscrow != nil {
			t.Fatal(row)
		}
	}
	p := saved[6].PrivateMortgageInsurance[0]
	if saved[1].Cash.Cents() != 901973 || saved[1].DebtBalance.Cents() != 8050573 || p.FirstEligiblePayment != 3 || p.Scheduled78Payment != 6 || p.Status != "automatic_78" {
		t.Fatal(saved)
	}
}

func TestMortgageInsuranceSpendingBoundary(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		cash     int64
		debt     int64
		feasible bool
	}{{98026, 8050574, false}, {98027, 8050573, true}} {
		plan := insuredMortgageFixture(t)
		plan.RetirementAge = new(65.0)
		m := USDFromCents
		plan.Cash.InitialValue = m(tc.cash)
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.CreateScenario(ctx, "retired", plan); err != nil {
			t.Fatal(err)
		}
		rows, err := h.Forecast(ctx, "retired", 1)
		if err != nil {
			t.Fatal(err)
		}
		r := rows[1]
		if r.Cash != m(0) || r.DebtBalance != m(tc.debt) || r.MortgageArrears != m(tc.debt-8050573) {
			t.Fatal(r)
		}
		choice, err := h.CompareRetirementSpending(ctx, SpendingChoicesRequest{Scenario: "retired", Months: 1, CashFloor: m(0), AnnualSpending: []USD{m(0)}})
		if err != nil || len(choice.Choices) != 1 {
			t.Fatal(choice, err)
		}
		c := choice.Choices[0]
		if c.Feasible != tc.feasible || c.FirstReserveBreachMonth != nil || (len(c.UnpaidObligations) == 0) != tc.feasible {
			t.Fatal(c)
		}
		h.Close()
	}
}
