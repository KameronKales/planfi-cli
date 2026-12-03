package invest

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/planwire"
)

func decisionFixture(t *testing.T, stocks, annualSpend float64, extras map[string]any) json.RawMessage {
	t.Helper()
	plan := map[string]any{"age": 65, "retirementAge": 65, "years": 1, "lifeExpectancy": 66, "desiredAnnualSpend": annualSpend, "safeWithdrawalRate": .04,
		"stocks": map[string]any{"initialValue": stocks, "annualAppreciationRate": 0, "monthlyContribution": 0},
		"cash":   map[string]any{"initialValue": 0, "annualAppreciationRate": 0, "monthlyContribution": 0}}
	for k, v := range extras {
		plan[k] = v
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDecisionMonthlyGapAndSmallestChange(t *testing.T) {
	h := engine.History{MonthlyReturns: make([]float64, 24), YearlyDates: []string{"2000-01", "2001-01"}}
	report, err := AnalyzeDecision(decisionFixture(t, 150, 1200, nil), h)
	if err != nil {
		t.Fatal(err)
	}
	if p := report.FirstSpendingShortfall; p == nil || p.Month != 2 || p.AmountUSD != 50 {
		t.Fatalf("first unfunded monthly spending: %+v", p)
	}
	if p := report.MinimumLiquidity; p.Month != 2 || p.AmountUSD != 0 {
		t.Fatalf("first liquidity minimum: %+v", p)
	}
	if g := report.RetirementGoalCoverage; g == nil || g.RetirementMonth != 0 || g.FullyFundedMonths != 1 || g.RetirementMonths != 12 || g.CoveragePercent == nil || *g.CoveragePercent != .5 {
		t.Fatalf("goal coverage %+v", g)
	}
	if g := report.Historical; g == nil || g.FullyFundedWindows != 0 || g.TotalWindows != 13 || g.HardestPeriod.StartMonth != "2000-01" || g.HardestPeriod.EndMonth != "2000-12" {
		t.Fatalf("windows %+v", g)
	}
	if c := report.SmallestChange; c == nil || c.ReductionUSD != 1050 || c.NewAnnualWithdrawalUSD != 150 {
		t.Fatalf("minimum spending cut: %+v", c)
	}
	// Fractional spending needs a whole-dollar change, including a boundary
	// where ceil(target minus the whole-dollar ceiling) is one dollar too large.
	fractional, err := AnalyzeDecision(decisionFixture(t, 150.90, 151.75, nil), h)
	if err != nil || fractional.SmallestChange.ReductionUSD != 1 {
		t.Fatal(fractional.SmallestChange, err)
	}
}
func TestDecisionPoorOpeningVersusSameCompoundedReturn(t *testing.T) {
	h := engine.History{MonthlyReturns: make([]float64, 12), YearlyDates: []string{"1999-07"}}
	h.MonthlyReturns[0], h.MonthlyReturns[1] = -.8, 4
	r, err := AnalyzeDecision(decisionFixture(t, 1200, 1200, nil), h)
	if err != nil {
		t.Fatal(err)
	}
	early := r.Historical.PoorOpening
	if early.Historical.MonthsFunded != 8 || early.BaselineMonthsFunded != 12 || early.Historical.FirstUnfundedMonth != "2000-03" || math.Abs(early.LevelMonthlyReturn) > 1e-10 {
		t.Fatalf("%+v", early)
	}
	if r.FirstSpendingShortfall != nil || r.RetirementGoalCoverage.FullyFundedMonths != 12 {
		t.Fatal("historical stress contaminated deterministic spending")
	}
}
func TestDecisionEducationAndLifestyleGoals(t *testing.T) {
	h := engine.History{MonthlyReturns: make([]float64, 6), YearlyDates: []string{"2000-01"}}
	plan := decisionFixture(t, 50000, 0, map[string]any{
		"emergencyFund":    map[string]any{"monthlyEssentialExpenses": 1000, "currentLiquidSavings": 2000},
		"educationAccount": map[string]any{"enabled": true, "netWorthTreatment": "separate", "initialBalance": 1000, "annualGrowthRate": 0, "monthlyContribution": 0, "collegeCostInflationRate": 0},
		"familyGoals": map[string]any{"kids": []any{map[string]any{"name": "Student", "plannedAgeAtBirth": 47, "collegeAnnualWithdrawal": 1500, "annualChildcareCost": 0, "weddingBudget": 0, "houseDownPayment": 0}},
			"lifestyleGoals": []any{map[string]any{"id": "boat", "name": "Small boat", "type": "boat", "purchaseAge": 66, "totalCost": 5000}}}})
	r, err := AnalyzeDecision(plan, h)
	if err != nil {
		t.Fatal(err)
	}
	foundCollege, foundBoat, foundReserve := false, false, false
	for _, g := range r.OtherGoals {
		switch g.Name {
		case "Student - College Year 1":
			foundCollege = g.FundedUSD != nil && *g.FundedUSD == 1500 && g.TargetUSD != nil && *g.TargetUSD == 1500 && g.Status == "covered" && g.DedicatedEducationUSD != nil && *g.DedicatedEducationUSD == 1000 && g.PortfolioFundedUSD != nil && *g.PortfolioFundedUSD == 500
		case "Emergency reserve":
			foundReserve = g.FundedUSD != nil && *g.FundedUSD == 2000 && g.TargetUSD != nil && *g.TargetUSD > 2000
		case "Small boat":
			foundBoat = g.Status == "covered" && g.FundedUSD != nil && *g.FundedUSD == 5000 && g.TargetUSD != nil && *g.TargetUSD == 5000 && g.Basis != ""
		}
	}
	if !foundCollege || !foundBoat || !foundReserve || r.Historical != nil || r.HistoricalUnavailable == "" {
		t.Fatalf("%+v", r)
	}
}

func TestDecisionAllocatesSharedPortfolioOnce(t *testing.T) {
	h := engine.History{Prices: map[string]float64{"SYNTH": 25}}
	extras := map[string]any{
		"cash":   map[string]any{"initialValue": 10000, "monthlyContribution": 0, "annualAppreciationRate": 0},
		"stocks": map[string]any{"initialValue": 500, "monthlyContribution": 0, "annualAppreciationRate": 0, "individualHoldings": []any{map[string]any{"ticker": "SYNTH", "shares": 20}}},
		"familyGoals": map[string]any{
			"lifestyleGoals": []any{map[string]any{"id": "a", "name": "Car", "type": "vehicle", "purchaseAge": 66, "totalCost": 2000, "downPayment": 250}, map[string]any{"id": "b", "name": "Boat", "type": "boat", "purchaseAge": 66, "totalCost": 500}},
			"kids": []any{
				map[string]any{"name": "Older", "plannedAgeAtBirth": 40, "weddingAgeOfKid": 26, "weddingBudget": 500, "houseDownYearsPostWedding": 0, "houseDownPayment": 200, "annualChildcareCost": 0, "collegeAnnualWithdrawal": 0},
				map[string]any{"name": "Younger", "plannedAgeAtBirth": 66, "annualChildcareCost": 100, "childcareEndAge": 1, "collegeAnnualWithdrawal": 0, "weddingBudget": 0, "houseDownPayment": 0},
			},
		},
	}
	r, err := AnalyzeDecision(decisionFixture(t, 0, 0, extras), h)
	if err != nil {
		t.Fatal(err)
	}
	// $500 of stock and 20 shares at $25 feed the same $1,000 balance. The
	// separate $10,000 cash account does not post payments for these goals.
	want := []struct {
		name, status            string
		target, available, paid float64
	}{
		{"Car", "covered", 250, 1000, 250}, {"Boat", "covered", 500, 750, 500},
		{"Older - Wedding", "partially_covered", 500, 250, 250}, {"Older - House Down Payment", "uncovered", 200, 0, 0},
		{"Younger - Childcare (age 0)", "uncovered", 100, 0, 0},
	}
	if len(r.OtherGoals) != len(want) {
		t.Fatalf("%+v", r.OtherGoals)
	}
	for i, w := range want {
		g := r.OtherGoals[i]
		if g.Name != w.name || g.Status != w.status || g.Month == nil || *g.Month != 12 || g.TargetUSD == nil || *g.TargetUSD != w.target || g.FundedUSD == nil || *g.FundedUSD != w.paid || g.PortfolioAvailableBeforeUSD == nil || *g.PortfolioAvailableBeforeUSD != w.available || g.PortfolioFundedUSD == nil || *g.PortfolioFundedUSD != w.paid {
			t.Fatalf("goal %s: %+v", w.name, g)
		}
	}
	if car := r.OtherGoals[0]; car.PurchasePriceUSD == nil || *car.PurchasePriceUSD != 2000 {
		t.Fatal(car)
	}
	// The specialist projection records its purchase closings, while other
	// family expenses do not expose individual brokerage attribution.
	extras["portfolioStrategy"] = map[string]any{"useTargetAllocation": true, "targetEquityAllocation": 1, "annualFee": 0}
	r, err = AnalyzeDecision(decisionFixture(t, 0, 0, extras), h)
	if err != nil {
		t.Fatal(err)
	}
	for i, g := range r.OtherGoals {
		if i < 2 {
			if g.Status != "covered" || g.FundedUSD == nil || *g.FundedUSD != want[i].paid {
				t.Fatal(g)
			}
			continue
		}
		if g.Status != "unassessed" || g.FundedUSD != nil || g.PortfolioAvailableBeforeUSD != nil {
			t.Fatalf("unsupported payment presented as observed: %+v", g)
		}
	}
}

func TestDecisionReportsIndependentGoalFundingSources(t *testing.T) {
	extras := map[string]any{
		"annualSalary": 75000,
		"familyGoals":  map[string]any{"kids": []any{map[string]any{"name": "Child", "plannedAgeAtBirth": 66, "annualChildcareCost": 3000, "childcareEndAge": 1, "childcareCDCCEligible": true, "collegeAnnualWithdrawal": 0, "weddingBudget": 0, "houseDownPayment": 0}}},
	}
	report, err := AnalyzeDecision(decisionFixture(t, 1400, 0, extras), engine.History{})
	if err != nil {
		t.Fatal(err)
	}
	g := report.OtherGoals[0]
	// $3,000 less the modeled $600 credit leaves $2,400 to pay; brokerage
	// can cover $1,400, giving $2,000 total coverage of the original expense.
	if g.Kind != "childcare" || g.ChildcareOffsetsUSD == nil || *g.ChildcareOffsetsUSD != 600 || g.PortfolioFundedUSD == nil || *g.PortfolioFundedUSD != 1400 || g.FundedUSD == nil || *g.FundedUSD != 2000 || g.Status != "partially_covered" {
		t.Fatal(g)
	}
	extras["portfolioStrategy"] = map[string]any{"useTargetAllocation": true, "targetEquityAllocation": 1}
	extras["familyGoals"] = map[string]any{"kids": []any{map[string]any{"name": "Student", "plannedAgeAtBirth": 47, "annualChildcareCost": 0, "collegeAnnualWithdrawal": 1500, "weddingBudget": 0, "houseDownPayment": 0}}}
	extras["educationAccount"] = map[string]any{"enabled": true, "netWorthTreatment": "separate", "initialBalance": 1000, "annualGrowthRate": 0, "monthlyContribution": 0}
	report, err = AnalyzeDecision(decisionFixture(t, 10000, 0, extras), engine.History{})
	if err != nil {
		t.Fatal(err)
	}
	g = report.OtherGoals[0]
	if g.Kind != "college" || g.Status != "unassessed" || g.FundedUSD != nil || g.DedicatedEducationUSD == nil || *g.DedicatedEducationUSD != 1000 || g.PortfolioFundedUSD != nil {
		t.Fatal(g)
	}
}

func TestCompareDecisionAndLegacyOutput(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PLANFI_DB", filepath.Join(dir, "finance.sqlite"))
	first, second := filepath.Join(dir, "base.json"), filepath.Join(dir, "alternative.json")
	for path, raw := range map[string][]byte{first: decisionFixture(t, 150, 1200, nil), second: decisionFixture(t, 1200, 1200, nil)} {
		wire, err := planwire.FromEngine(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, wire, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := Run([]string{"compare", first, second}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Bytes()) == 0 || out.Bytes()[0] != '[' {
		t.Fatal("legacy output changed")
	}
	out.Reset()
	if err := Run([]string{"compare", "-decision", first, second}, nil, &out); err != nil {
		t.Fatal(err)
	}
	var r struct {
		Baseline, Scenario DecisionReport
		Difference         decisionDelta `json:"scenario_minus_baseline"`
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Baseline.FirstSpendingShortfall == nil || r.Scenario.FirstSpendingShortfall != nil || r.Difference.CoveragePoints == nil {
		t.Fatal(err, r)
	}
	out.Reset()
	if err := Run([]string{"compare", "-decision", "-text", first, second}, nil, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"$50.00 in month 2", "Hardest period", "matched level-return baseline", "Scenario minus baseline"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in text report", want)
		}
	}
}

func TestCompareDatedHouseholdWindows(t *testing.T) {
	raw, err := os.ReadFile("../../examples/household-historical.json")
	if err != nil {
		t.Fatal(err)
	}
	var q struct {
		Baseline, Alternative json.RawMessage
		Options               struct{ Market json.RawMessage }
	}
	if err := json.Unmarshal(raw, &q); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, raw []byte) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	args := []string{"compare", "-decision", "-household-history", "-market", write("market", q.Options.Market), write("base", q.Baseline), write("benefit", q.Alternative)}
	var out bytes.Buffer
	if err := Run(append([]string{"--db", filepath.Join(dir, "house.sqlite")}, args...), nil, &out); err != nil {
		t.Fatal(err)
	}
	var result decisionComparison
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if h := result.Scenario.HouseholdHistorical; h == nil || h.FullyFundedWindows != 13 || h.HardestPeriod.EndingReserve != 6000 || result.Baseline.HouseholdHistorical.HardestPeriod.UnfundedSpending != 18000 {
		t.Fatal(h)
	}
}
