package engine_test

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/planning"
)

func survivorPlan(t *testing.T) planning.Plan {
	t.Helper()
	raw, err := os.ReadFile("examples/survivor-payoffs.json")
	if err != nil {
		t.Fatal(err)
	}
	var plan planning.Plan
	if err = json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

type coverageEstimate struct {
	Life []struct {
		CoverageGap, SelectedDebtPayoff, LiquidAssetsApplied, MortgagePayoff, FinalExpenses float64
		SelectedDebts                                                                       []struct {
			Name    string
			Balance float64
		}
		TermLadder []struct{ Coverage float64 }
	}
}

func survivorEstimate(plan planning.Plan) (coverageEstimate, error) {
	var out coverageEstimate
	raw, err := json.Marshal(plan)
	if err != nil {
		return out, err
	}
	got, err := (engine.History{}).Calculate("insurance-needs", raw)
	if err != nil {
		return out, err
	}
	raw, err = json.Marshal(got)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(raw, &out)
	return out, err
}

func TestSurvivorDebtPayoffs(t *testing.T) {
	p := survivorPlan(t)
	got, err := survivorEstimate(p)
	if err != nil {
		t.Fatal(err)
	}
	r := got.Life[0]
	if r.CoverageGap != 1005000 || r.SelectedDebtPayoff != 25000 || len(r.SelectedDebts) != 1 || r.SelectedDebts[0].Name != "Joint car loan" || r.SelectedDebts[0].Balance != 25000 || r.MortgagePayoff != 250000 || r.FinalExpenses != 0 {
		t.Fatalf("%+v", r)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*planning.Plan)
		path   string
	}{
		{"missing", func(p *planning.Plan) { p.InsuranceNeeds.Earners[0].DebtPayoffs = []string{"Missing"} }, "debtPayoffs[0]"},
		{"ambiguous", func(p *planning.Plan) { p.Debts = append(p.Debts, p.Debts[0]) }, "debtPayoffs[0]"},
		{"duplicate", func(p *planning.Plan) {
			p.InsuranceNeeds.Earners[0].DebtPayoffs = []string{"Joint car loan", "Joint car loan"}
		}, "debtPayoffs[1]"},
		{"mortgage-overlap", func(p *planning.Plan) {
			p.Debts[0].Name = "Primary home"
			p.InsuranceNeeds.Earners[0].DebtPayoffs = []string{"Primary home"}
		}, "debtPayoffs[0]"},
		{"no-earner", func(p *planning.Plan) {
			p.InsuranceNeeds.Earners = append(p.InsuranceNeeds.Earners, p.InsuranceNeeds.Earners[0])
		}, "earners[1].debtPayoffs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := survivorPlan(t)
			tc.mutate(&p)
			_, err := survivorEstimate(p)
			if err == nil || !strings.Contains(err.Error(), tc.path) {
				t.Fatalf("want %s, got %v", tc.path, err)
			}
		})
	}
	p = survivorPlan(t)
	p.Earners = []planning.Earner{{Age: 40, AnnualSalary: p.AnnualSalary}, {Age: 38, AnnualSalary: p.AnnualSalary}}
	second := p.InsuranceNeeds.Earners[0]
	second.DebtPayoffs = nil
	p.InsuranceNeeds.Earners = append(p.InsuranceNeeds.Earners, second)
	got, err = survivorEstimate(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Life) != 2 || got.Life[0].LiquidAssetsApplied != 10000 || got.Life[1].LiquidAssetsApplied != 10000 || got.Life[0].CoverageGap-got.Life[1].CoverageGap != 25000 {
		t.Fatalf("%+v", got)
	}
	p = survivorPlan(t)
	amount := planning.USDFromCents(110499830)
	p.InsuranceNeeds.Earners[0].ExistingCoverage = &amount
	got, err = survivorEstimate(p)
	if err != nil {
		t.Fatal(err)
	}
	r = got.Life[0]
	var ladder float64
	for _, rung := range r.TermLadder {
		ladder += rung.Coverage
	}
	if math.Abs(r.CoverageGap-1.70) > .00001 || math.Abs(r.CoverageGap-ladder) > .00001 {
		t.Fatalf("coverage %f, ladder %f", r.CoverageGap, ladder)
	}
}
