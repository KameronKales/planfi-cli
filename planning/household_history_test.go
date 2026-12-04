package planning_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestHouseholdHistory(t *testing.T) {
	raw, err := os.ReadFile("../examples/household-historical.json")
	if err != nil {
		t.Fatal(err)
	}
	var q struct {
		Baseline, Alternative planning.Plan
		Options               planning.DecisionOptions
	}
	if err = json.Unmarshal(raw, &q); err != nil {
		t.Fatal(err)
	}
	run := func() planning.DecisionComparison {
		t.Helper()
		c, err := planning.ComparePlansWithOptions(t.Context(), q.Baseline, q.Alternative, q.Options)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := run()
	first, later := c.Baseline.HouseholdHistorical, c.Alternative.HouseholdHistorical
	if first.FullyFundedWindows != 0 || first.TotalWindows != 13 || first.UnfundedSpending.Cents() != 1800000 || first.HardestPeriod.MonthsFunded != 18 || first.HardestPeriod.FirstUnfundedMonth != "2001-07" {
		t.Fatal(first)
	}
	if later.FullyFundedWindows != 13 || later.HardestPeriod.EndingReserve.Cents() != 600000 || later.HardestPeriod.MonthsFunded != 36 || c.Alternative.Historical.FullyFundedWindows != 0 {
		t.Fatal(later, c.Alternative.Historical)
	}
	if first.HardestPeriod != c.Baseline.Historical.HardestPeriod {
		t.Fatal("constant withdrawal parity", first.HardestPeriod, c.Baseline.Historical.HardestPeriod)
	}
	if got := *c.Difference.HouseholdHistoricalFundingPercentagePoints; got != 100 {
		t.Fatal(got)
	}
	q.Alternative.SocialSecurity[0].StartAge = 65.5
	if got := run().Alternative.HouseholdHistorical.HardestPeriod.EndingReserve.Cents(); got != 1200000 {
		t.Fatal("six-month bridge", got)
	}
	q.Alternative.LifeEvents = []planning.LifeEvent{{Type: planning.LifeEventsTypeKindChildrenLeave, Year: 1, Parameters: &planning.LifeEventParameters{SpendingChange: new(planning.USDFromCents(-600000))}}}
	q.Alternative.SocialSecurity = nil
	if got := run().Alternative.HouseholdHistorical.UnfundedSpending.Cents(); got != 600000 {
		t.Fatal("spend drops by $500 a month in year two", got)
	}
	cashPlan := q.Baseline
	cashPlan.Cash = new(*q.Baseline.Cash)
	cashPlan.Stocks.InitialValue = planning.USDFromCents(0)
	cashPlan.Cash.InitialValue = planning.USDFromCents(3400000)
	cashPlan.Cash.AnnualAppreciationRate = .12
	cash, err := planning.ComparePlansWithOptions(t.Context(), cashPlan, cashPlan, q.Options)
	if err != nil || cash.Baseline.HouseholdHistorical.HardestPeriod.EndingReserve.Cents() != 509321 {
		t.Fatal("cash yield", cash, err)
	}
	q.Alternative.LifeEvents[0].Type = planning.LifeEventsTypeKindCareerBreak
	if r := run().Alternative; r.HouseholdHistorical != nil || !strings.Contains(r.HouseholdHistoricalUnavailable, "career_break") {
		t.Fatal(r.HouseholdHistoricalUnavailable)
	}
	q.Options.Market.MonthlyReturns = q.Options.Market.MonthlyReturns[:24]
	q.Options.Market.YearlyDates = q.Options.Market.YearlyDates[:2]
	if r := run().Baseline; r.HouseholdHistorical != nil || !strings.Contains(r.HistoricalUnavailable, "36 retirement months") {
		t.Fatal(r)
	}
	q.Options.HouseholdHistory = false
	q.Options.Market = nil
	if r := run().Baseline; r.HouseholdHistorical != nil || r.Historical == nil {
		t.Fatal("default mode changed", r)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := planning.ComparePlansWithOptions(ctx, q.Baseline, q.Alternative, q.Options); err != context.Canceled {
		t.Fatal(err)
	}
	var market planning.DecisionMarket
	if err := json.Unmarshal([]byte(`{"yearlyDates":["2000-01"],"monthlyReturns":[null]}`), &market); err == nil {
		t.Fatal("missing observation became zero")
	}
}

func TestHistoricalReplayOfSavedBudgetDues(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	var q struct {
		Baseline planning.Plan
		Options  planning.DecisionOptions
	}
	raw, err := os.ReadFile("../examples/household-historical.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &q); err != nil {
		t.Fatal(err)
	}
	plan := q.Baseline
	plan.DesiredAnnualSpend = new(planning.USDFromCents(0))
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "bills.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	dues := planning.Entry{ID: "dues", Name: "Monthly dues", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-04", Amount: planning.USDFromCents(10000)}
	if _, err := h.SaveEntry(ctx, dues, ""); err != nil {
		t.Fatal(err)
	}
	plan.BudgetExpenseLinks = &planning.BudgetExpenseLinks{FirstMonth: "2026-01", Entries: []planning.BudgetExpenseElection{{EntryID: "dues", FromDate: "2026-01-01", ThroughDate: "2028-12-31"}}}
	if _, err := h.CreateScenario(ctx, "dues", plan); err != nil {
		t.Fatal(err)
	}
	if _, err := planning.ComparePlansWithOptions(ctx, plan, plan, q.Options); err == nil {
		t.Fatal("accepted unresolved household bills")
	}
	frozen, err := h.ExtractScenario(ctx, "dues")
	if err != nil {
		t.Fatal(err)
	}
	r, err := planning.ComparePlansWithOptions(ctx, frozen, frozen, q.Options)
	if err != nil {
		t.Fatal(err)
	}
	house := r.Baseline.HouseholdHistorical
	if house == nil || house.TotalWindows != 13 || house.FullyFundedWindows != 13 || house.HardestPeriod.EndingReserve.Cents() != 1440000 {
		t.Fatalf("36 monthly $100 dues from $18,000: %+v (%s)", house, r.Baseline.HouseholdHistoricalUnavailable)
	}
}
