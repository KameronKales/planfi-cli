package planning

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

// Count actual transactions so a future refactor cannot evaluate the options
// using separately refreshed balances, prices, or Budget evidence.
type choiceStore struct {
	household.Store
	reads, writes int
}

func (s *choiceStore) View(ctx context.Context, f func(household.Reader) error) error {
	s.reads++
	return s.Store.View(ctx, f)
}
func (s *choiceStore) Update(ctx context.Context, f func(household.Writer) error) error {
	s.writes++
	return s.Store.Update(ctx, f)
}

func TestCompareRetirementSpendingPublicGo(t *testing.T) {
	ctx := t.Context()
	store := &choiceStore{Store: memory.New()}
	h, err := WithStore(store)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	plan := retirementFixture(0, 1600000, 630000, false)
	plan.Years = 2
	plan.LifeExpectancy = new(90.0)
	if _, err := h.CreateScenario(ctx, "cash", plan); err != nil {
		t.Fatal(err)
	}
	before, err := h.GetScenario(ctx, "cash")
	if err != nil {
		t.Fatal(err)
	}
	m := USDFromCents
	q := SpendingChoicesRequest{Scenario: "cash", Months: 24, CashFloor: m(400000), AnnualSpending: []USD{m(630000), m(600012), m(600000), m(600000)}}
	reads, writes := store.reads, store.writes
	r, err := h.CompareRetirementSpending(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if store.reads != reads+1 || store.writes != writes || r.Revision != before.Revision || r.OpeningCash != m(1600000) || r.PlannedAnnualSpending == nil || *r.PlannedAnnualSpending != m(630000) || len(r.Choices) != 3 || r.Status != "complete" || r.HighestFeasible == nil || *r.HighestFeasible != m(600000) {
		t.Fatal(r, store)
	}
	for i, want := range []struct {
		annual, closing int64
		breach          int
	}{{600000, 400000, -1}, {600012, 399976, 24}, {630000, 340000, 23}} {
		c := r.Choices[i]
		if c.AnnualSpending != m(want.annual) || c.MinimumCash != m(want.closing) || c.TerminalNetWorth != c.MinimumCash || c.TerminalCash != c.MinimumCash || c.MinimumCashMonth != 24 || c.RequiredRetirementSpending != m(want.annual*2) || c.UnmetRetirementSpending != m(0) || len(c.UnpaidObligations) != 0 || c.Feasible != (want.breach < 0) || (c.FirstReserveBreachMonth == nil) != (want.breach < 0) || c.FirstReserveBreachMonth != nil && *c.FirstReserveBreachMonth != want.breach {
			t.Fatal(c)
		}
	}
	q.CashFloor = m(1600001)
	q.AnnualSpending = []USD{m(0)}
	r, err = h.CompareRetirementSpending(ctx, q)
	if err != nil || r.HighestFeasible != nil || r.Status != "none_feasible" || r.Choices[0].MinimumCashMonth != 0 || r.Choices[0].FirstReserveBreachMonth == nil || *r.Choices[0].FirstReserveBreachMonth != 0 {
		t.Fatal(r, err)
	}
	q.CashFloor = m(0)
	q.AnnualSpending = []USD{m(0), m(2400000)}
	r, err = h.CompareRetirementSpending(ctx, q)
	if err != nil || r.HighestFeasible == nil || *r.HighestFeasible != m(0) {
		t.Fatal(r, err)
	}
	short := r.Choices[1]
	if short.FirstReserveBreachMonth != nil || short.FirstUnmetRetirementMonth == nil || *short.FirstUnmetRetirementMonth != 9 || short.UnmetRetirementSpending != m(3200000) || short.Feasible {
		t.Fatal(short)
	}
	after, err := h.GetScenario(ctx, "cash")
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal(before, after, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = h.CompareRetirementSpending(cancelled, q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestSpendingChoiceReportsUnpaidBillsEvenIfSubsequentlyCured(t *testing.T) {
	m := USDFromCents
	rows := []MonthBalance{
		{},
		{Month: 1, DebtBalance: m(90000), MortgageArrears: m(2500), MarketplacePremiums: &MarketplacePremiumFunding{Unpaid: m(4000)}, MedicarePremiums: &MedicarePremiumFunding{Unpaid: m(5000)}, RMD: &DistributionFunding{IncomeTax: &OrdinaryIncomeTax{UnpaidBalance: m(6000)}}, WorkingCareSpending: SpendingFunding{Required: m(2000), Funded: m(500), Unmet: m(1500)}},
		{Month: 2, DebtBalance: m(30000), MarketplacePremiums: &MarketplacePremiumFunding{Unpaid: m(1000)}},
	}
	got, err := summarizeSpendingChoice(rows, m(0), []USD{m(0), m(1200), m(0)})
	if err != nil || got.Feasible || got.FirstReserveBreachMonth != nil || got.TerminalDebt != m(30000) || got.UnmetWorkingCareSpending != m(1500) || got.FirstUnmetWorkingCareMonth == nil || *got.FirstUnmetWorkingCareMonth != 1 {
		t.Fatal(got, err)
	}
	want := []SpendingLiability{{"loan_arrears", 1, m(2500), m(0)}, {"federal_income_tax", 1, m(6000), m(0)}, {"unpaid_move_tax", 1, m(1200), m(0)}, {"marketplace_premiums", 1, m(4000), m(1000)}, {"medicare_premiums", 1, m(5000), m(0)}}
	if !reflect.DeepEqual(got.UnpaidObligations, want) {
		t.Fatal(got.UnpaidObligations, want)
	}
	normal, err := summarizeSpendingChoice([]MonthBalance{{}, {Month: 1, DebtBalance: m(30000)}}, m(0), []USD{{}, {}})
	if err != nil || !normal.Feasible || normal.TerminalDebt != m(30000) {
		t.Fatal(normal, err)
	}
}

func TestSpendingChoicesUseFixedAlternativesAndRetirementMonths(t *testing.T) {
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()
	m := USDFromCents
	for _, specialist := range []bool{false, true} {
		p := retirementFixture(0, 1600000, 630000, specialist)
		p.Age = new(64.0)
		p.Years = 2
		p.LifeExpectancy = new(90.0)
		id := "fast"
		if specialist {
			id = "full"
		}
		if _, err := h.CreateScenario(ctx, id, p); err != nil {
			t.Fatal(err)
		}
		q := SpendingChoicesRequest{Scenario: id, Months: 12, CashFloor: m(0), AnnualSpending: []USD{m(0), m(600000)}}
		if _, err := h.CompareRetirementSpending(ctx, q); err == nil || !strings.Contains(err.Error(), "retired spending share") {
			t.Fatal(specialist, err)
		}
		q.Months = 13
		r, err := h.CompareRetirementSpending(ctx, q)
		if err != nil || r.RetirementSpendingMonths != 1 || len(r.Choices) != 2 || r.Choices[0].RequiredRetirementSpending != m(0) || r.Choices[1].RequiredRetirementSpending != m(50000) || r.OverriddenSpendingStrategy != nil {
			t.Fatal(specialist, r, err)
		}
	}
	p := retirementFixture(0, 1600000, 630000, true)
	p.SpendingStrategy = &SpendingStrategy{Strategy: new(SpendingStrategyStrategyKindConstantPct), PortfolioValue: m(20000000), InitialWithdrawalRate: new(.05)}
	if _, err := h.CreateScenario(ctx, "dynamic", p); err != nil {
		t.Fatal(err)
	}
	original, err := h.Forecast(ctx, "dynamic", 1)
	if err != nil {
		t.Fatal(err)
	}
	q := SpendingChoicesRequest{Scenario: "dynamic", Months: 1, CashFloor: m(0), AnnualSpending: []USD{m(600000), m(1200000)}}
	r, err := h.CompareRetirementSpending(ctx, q)
	if err != nil || r.RetirementSpendingMonths != 1 || !reflect.DeepEqual(r.OverriddenSpendingStrategy, p.SpendingStrategy) || len(r.Choices) != 2 || r.Choices[0].RequiredRetirementSpending != m(50000) || r.Choices[1].RequiredRetirementSpending != m(100000) {
		t.Fatal(r, err)
	}
	originalAgain, err := h.Forecast(ctx, "dynamic", 1)
	if err != nil || original[1].RetirementSpending.Required != m(83333) || !original[1].Equal(originalAgain[1]) {
		t.Fatal(original, originalAgain, err)
	}
}
