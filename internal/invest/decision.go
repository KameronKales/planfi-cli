package invest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/projection"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

type DecisionPoint struct {
	Month     int     `json:"month"`
	Age       float64 `json:"age"`
	AmountUSD float64 `json:"amount_usd"`
}
type GoalCoverage struct {
	AdditionalLiquidForTargetUSD float64  `json:"additional_liquid_usd_to_meet_withdrawal_rate_target"`
	RetirementMonth              int      `json:"full_retirement_month"`
	AnnualSpendingUSD            float64  `json:"annual_spending_usd"`
	AnnualRecurringIncomeUSD     float64  `json:"annual_recurring_income_usd"`
	AnnualCapacityUSD            float64  `json:"annual_capacity_at_withdrawal_rate_usd"`
	CoveragePercent              *float64 `json:"coverage_percent"`
	FullyFundedMonths            int      `json:"fully_funded_retirement_months"`
	RetirementMonths             int      `json:"retirement_months"`
}

type DecisionChange struct {
	Lever                  string  `json:"lever"`
	Goal                   string  `json:"criterion"`
	ReductionUSD           int64   `json:"minimum_annual_reduction_usd"`
	NewAnnualWithdrawalUSD float64 `json:"new_annual_withdrawal_usd"`
}

type HistoricalDecision struct {
	Mode                   string                `json:"mode"`
	OpeningLiquidUSD       float64               `json:"opening_liquid_usd"`
	AnnualWithdrawalUSD    float64               `json:"annual_portfolio_withdrawal_usd"`
	CashFraction           float64               `json:"cash_fraction"`
	InvestedEquityFraction float64               `json:"equity_fraction_of_invested_assets"`
	AnnualFeeFraction      float64               `json:"annual_fee_fraction"`
	RequestedMonths        int                   `json:"requested_months"`
	FullyFundedWindows     int                   `json:"fully_funded_windows"`
	TotalWindows           int                   `json:"tested_windows"`
	HardestPeriod          engine.Scenario       `json:"hardest_period"`
	PoorOpening            *engine.EarlySequence `json:"poor_opening_vs_matched_baseline"`
}

type LoanArrearsReport struct {
	FirstPastDueMonth *int    `json:"first_past_due_month,omitempty"`
	PeakUSD           float64 `json:"peak_usd"`
	ClosingUSD        float64 `json:"closing_usd"`
}

func (a LoanArrearsReport) writeText(w io.Writer) {
	fmt.Fprintf(w, "  Loan payments first past due in month %d. Peak arrears $%.2f. Closing arrears $%.2f.\n", *a.FirstPastDueMonth, a.PeakUSD, a.ClosingUSD)
}

type HouseholdHistorical struct {
	RequestedMonths    int             `json:"requestedMonths"`
	FullyFundedWindows int             `json:"fullyFundedWindows"`
	TotalWindows       int             `json:"totalWindows"`
	HardestPeriod      engine.Scenario `json:"hardestPeriod"`
}
type DecisionReport struct {
	HouseholdHistorical            *HouseholdHistorical        `json:"householdHistorical,omitempty"`
	HouseholdHistoricalUnavailable string                      `json:"householdHistoricalUnavailable,omitempty"`
	MissingSurvivorElection        bool                        `json:"missing_survivor_election,omitempty"`
	LoanArrears                    LoanArrearsReport           `json:"loan_arrears"`
	HorizonMonths                  int                         `json:"horizon_months"`
	FirstSpendingShortfall         *DecisionPoint              `json:"first_spending_shortfall"`
	MinimumLiquidity               DecisionPoint               `json:"minimum_liquid_net_worth"`
	RetirementGoalCoverage         *GoalCoverage               `json:"retirement_spending_goal"`
	OtherGoals                     []engine.PlannedGoalFunding `json:"other_goals"`
	Historical                     *HistoricalDecision         `json:"historical"`
	SmallestChange                 *DecisionChange             `json:"smallest_tested_change"`
	HistoricalUnavailable          string                      `json:"historical_unavailable,omitempty"`
}

type decisionRow struct {
	Properties []struct {
		Arrears float64 `json:"mortgageArrears"`
	} `json:"propertyDetails"`
	Purchases []struct {
		Arrears float64 `json:"loanArrears"`
	} `json:"lifestyleGoalDetails"`
	IsFullyRetired bool
	Numeric        struct {
		InstallmentDebtArrears, LiquidNetWorth, UnfundedRetirementSpending, UnfundedWorkingCareSpending, AnnualRetirementSpending, AnnualRetirementIncome, StockValue, CashValue, RequiredRetirementSpending float64
	} `json:"_num"`
}

// Match the public month's rounding: owner mortgages are reported as one
// amount, consumer debts as one amount, and each purchase loan separately.
func (r decisionRow) arrearsCents() (int64, error) {
	mortgages := 0.0
	for _, p := range r.Properties {
		mortgages += p.Arrears
	}
	total := int64(0)
	add := func(amount float64) error {
		cents, err := planwire.ProjectedCents(amount)
		if err != nil {
			return err
		}
		if cents < 0 || total > math.MaxInt64-cents {
			return errors.New("loan arrears outside supported range")
		}
		total += cents
		return nil
	}
	if err := add(mortgages); err != nil {
		return 0, err
	}
	if err := add(r.Numeric.InstallmentDebtArrears); err != nil {
		return 0, err
	}
	for _, p := range r.Purchases {
		if err := add(p.Arrears); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// AnalyzeDecision projects the household month by month and evaluates the
// first full-retirement balance using all available historical start months.
func AnalyzeDecision(raw json.RawMessage, h engine.History) (DecisionReport, error) {
	return AnalyzeDecisionContext(context.Background(), raw, h)
}

func AnalyzeDecisionContext(ctx context.Context, raw json.RawMessage, h engine.History) (DecisionReport, error) {
	return analyzeDecision(ctx, raw, h, false)
}

func analyzeDecision(ctx context.Context, raw json.RawMessage, h engine.History, householdHistory bool) (DecisionReport, error) {
	var out DecisionReport
	if err := ctx.Err(); err != nil {
		return out, err
	}
	parsed, err := validation.Parse("NetWorthInputSchema", raw)
	if err != nil {
		return out, err
	}
	plan := parsed.(map[string]any)
	members, _ := plan["earners"].([]any)
	benefits, _ := plan["socialSecurity"].([]any)
	events, _ := plan["lifeEvents"].([]any)
	for _, raw := range events {
		event := raw.(map[string]any)
		params, _ := event["parameters"].(map[string]any)
		if len(members) >= 2 && len(benefits) > 0 && event["type"] == "earner_death" && event["year"].(float64) < plan["years"].(float64) && params["ssSurvivorElection"] == nil && params["ssSurvivorAnnualBenefit"] == nil {
			out.MissingSurvivorElection = true
		}
	}
	out.HorizonMonths = int(math.Round(plan["years"].(float64) * 12))
	canonical, err := planwire.FromEngine(raw)
	if err != nil {
		return out, err
	}
	value, goals, err := engine.ForecastWithGoalOutcomesContext(ctx, canonical, out.HorizonMonths, h)
	if err != nil {
		return out, err
	}
	rows, err := engine.DecodeMonthlyRows[decisionRow](ctx, value, out.HorizonMonths)
	if err != nil {
		return out, err
	}
	baseAge, _ := plan["age"].(float64)
	earners, _ := plan["earners"].([]any)
	if len(earners) > 0 {
		baseAge = 0
		for _, e := range earners {
			if item, ok := e.(map[string]any); ok {
				if age, ok := item["age"].(float64); ok {
					baseAge = max(baseAge, age)
				}
			}
		}
	}
	retire, _ := plan["retirementAge"].(float64)
	if retire == 0 {
		retire = 65
	}
	retireMonth := -1
	out.MinimumLiquidity = DecisionPoint{0, baseAge, rows[0].Numeric.LiquidNetWorth}
	var arrears projection.Arrears
	for month, r := range rows {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		total, err := r.arrearsCents()
		if err != nil {
			return out, fmt.Errorf("month %d loan arrears: %w", month, err)
		}
		arrears.Observe(month, total)
		age := baseAge + float64(month)/12
		p := DecisionPoint{month, age, r.Numeric.LiquidNetWorth}
		if p.AmountUSD < out.MinimumLiquidity.AmountUSD {
			out.MinimumLiquidity = p
		}
		if short := r.Numeric.UnfundedRetirementSpending + r.Numeric.UnfundedWorkingCareSpending; short >= .005 && out.FirstSpendingShortfall == nil {
			out.FirstSpendingShortfall = &DecisionPoint{month, age, short}
		}
		if retireMonth < 0 && ((len(earners) == 0 && age >= retire) || (len(earners) > 0 && r.IsFullyRetired)) {
			retireMonth = month
		}
	}
	out.LoanArrears = LoanArrearsReport{arrears.FirstPastDueMonth, float64(arrears.PeakCents) / 100, float64(arrears.ClosingCents) / 100}
	out.OtherGoals = goals
	if retireMonth < 0 {
		out.HistoricalUnavailable = "Full retirement falls beyond this projection."
		return out, nil
	}
	r := rows[retireMonth].Numeric
	goal := &GoalCoverage{RetirementMonth: retireMonth, AnnualSpendingUSD: r.AnnualRetirementSpending, AnnualRecurringIncomeUSD: r.AnnualRetirementIncome,
		AnnualCapacityUSD: max(0, r.LiquidNetWorth)*plan["safeWithdrawalRate"].(float64) + r.AnnualRetirementIncome, RetirementMonths: out.HorizonMonths - retireMonth}
	goal.AdditionalLiquidForTargetUSD = max(0, max(0, goal.AnnualSpendingUSD-goal.AnnualRecurringIncomeUSD)/plan["safeWithdrawalRate"].(float64)-r.LiquidNetWorth)
	if goal.AnnualRecurringIncomeUSD >= goal.AnnualSpendingUSD {
		goal.AdditionalLiquidForTargetUSD = 0
	}
	if goal.AnnualSpendingUSD > 0 {
		pct := goal.AnnualCapacityUSD / goal.AnnualSpendingUSD * 100
		goal.CoveragePercent = &pct
	}
	for _, later := range rows[retireMonth+1:] {
		if later.Numeric.UnfundedRetirementSpending < .005 {
			goal.FullyFundedMonths++
		}
	}
	out.RetirementGoalCoverage = goal
	if goal.RetirementMonths == 0 {
		out.HistoricalUnavailable = "The last projected month is the start of full retirement; no retirement withdrawals follow within this horizon."
		return out, nil
	}
	if goal.RetirementMonths > len(h.MonthlyReturns) {
		out.HistoricalUnavailable = fmt.Sprintf("This projection requires %d retirement months and history supplies %d.", goal.RetirementMonths, len(h.MonthlyReturns))
		return out, nil
	}
	out, err = assessRetirementHistory(ctx, out, r.CashValue, r.StockValue, r.LiquidNetWorth, plan, h)
	if err != nil || !householdHistory || out.Historical == nil {
		return out, err
	}
	return assessHouseholdHistory(ctx, out, raw, h, rows[retireMonth:])
}

func assessRetirementHistory(ctx context.Context, out DecisionReport, cashValue, stockValue, liquid float64, plan map[string]any, h engine.History) (DecisionReport, error) {
	goal := out.RetirementGoalCoverage
	cash := 0.
	if total := cashValue + stockValue; total > 0 {
		cash = max(0, min(1, cashValue/total))
	}
	equity, fee := 1., 0.
	if p, ok := plan["portfolioStrategy"].(map[string]any); ok {
		if active, _ := p["useTargetAllocation"].(bool); active {
			equity, _ = p["targetEquityAllocation"].(float64)
		}
		fee, _ = p["annualFee"].(float64)
	}
	if cash < 1 && equity < 1 && len(h.BondReturns) != len(h.MonthlyReturns) {
		out.HistoricalUnavailable = "The selected portfolio includes bonds, but the history lacks a matching bond return for every month."
		return out, nil
	}
	spend := max(0, goal.AnnualSpendingUSD-goal.AnnualRecurringIncomeUSD)
	// The engine consumes an age difference; expressing this horizon from zero
	// avoids introducing an extra rounding step at the actual retirement age.
	yearsToTest := float64(goal.RetirementMonths) / 12
	in := engine.BacktestInput{RetirementBalance: max(0, liquid), AnnualSpending: spend, CurrentAge: 0, LifeExpectancy: &yearsToTest,
		Options: engine.BacktestOptions{CashFraction: cash, EquityAllocation: &equity, AnnualFee: fee, IncludeMaxSafeSpending: true}}
	back, err := h.BacktestJSONContext(ctx, in)
	if err != nil {
		return out, err
	}
	b, ok := back.(*engine.BacktestResult)
	if !ok || b.TotalScenarios == 0 {
		return out, errors.New("expected tested retirement windows")
	}
	early, err := h.PoorOpeningContext(ctx, in, b)
	if err != nil {
		return out, err
	}
	out.Historical = &HistoricalDecision{"constant_withdrawal", in.RetirementBalance, spend, cash, equity, fee, b.RequestedMonths, b.SuccessfulScenarios, b.TotalScenarios, b.HardestWindow, early}
	// The backtest's annual ceiling is in whole dollars. Test the two adjacent
	// reductions as actual withdrawals can contain cents.
	if b.MaximumSafeAnnualSpending != nil && spend <= 9007199254740991 {
		reduction := int64(max(0, math.Ceil(spend-*b.MaximumSafeAnnualSpending)))
		criterion := func(cut int64) (bool, error) {
			req := in
			req.Options.IncludeMaxSafeSpending = false
			req.AnnualSpending = max(0, spend-float64(cut))
			report, err := h.Summary().BacktestJSONContext(ctx, req)
			if err != nil {
				return false, err
			}
			trial := report.(*engine.BacktestResult)
			return trial.SuccessfulScenarios*100 >= trial.TotalScenarios*95, nil
		}
		if b.SuccessfulScenarios*100 >= b.TotalScenarios*95 {
			reduction = 0
		} else if reduction > 0 {
			pass, err := criterion(reduction - 1)
			if err != nil {
				return out, err
			}
			if pass {
				reduction--
			}
		}
		out.SmallestChange = &DecisionChange{"Reduce the constant annual portfolio withdrawal in whole USD.", "Fund every scheduled withdrawal in at least 95% of the tested historical windows.", reduction, max(0, spend-float64(reduction))}
	}
	return out, nil
}

type decisionDelta struct {
	HouseholdPassRatePoints *float64 `json:"householdHistoricalFundingPercentagePoints,omitempty"`
	MinimumLiquidityUSD     float64  `json:"minimum_liquidity_usd"`
	FirstShortfallMonths    *int     `json:"first_shortfall_months_later,omitempty"`
	CoveragePoints          *float64 `json:"retirement_coverage_percentage_points,omitempty"`
	PassRatePoints          *float64 `json:"historical_funding_percentage_points,omitempty"`
}

type decisionComparison struct {
	Baseline   DecisionReport `json:"baseline"`
	Scenario   DecisionReport `json:"scenario"`
	Difference decisionDelta  `json:"scenario_minus_baseline"`
}

// CompareDecisions evaluates the full deterministic and historical decision reports for two engine documents.
func CompareDecisions(inputs [2]json.RawMessage, h engine.History) (*decisionComparison, error) {
	return CompareDecisionsContext(context.Background(), inputs, h)
}
func CompareDecisionsContext(ctx context.Context, inputs [2]json.RawMessage, h engine.History) (*decisionComparison, error) {
	return CompareDecisionsWithHistory(ctx, inputs, h, false)
}

func CompareDecisionsWithHistory(ctx context.Context, inputs [2]json.RawMessage, h engine.History, householdHistory bool) (*decisionComparison, error) {
	b, err := analyzeDecision(ctx, inputs[0], h, householdHistory)
	if err != nil {
		return nil, fmt.Errorf("baseline: %w", err)
	}
	s, err := analyzeDecision(ctx, inputs[1], h, householdHistory)
	if err != nil {
		return nil, fmt.Errorf("scenario: %w", err)
	}
	d := decisionDelta{MinimumLiquidityUSD: s.MinimumLiquidity.AmountUSD - b.MinimumLiquidity.AmountUSD}
	if b.FirstSpendingShortfall != nil && s.FirstSpendingShortfall != nil {
		v := s.FirstSpendingShortfall.Month - b.FirstSpendingShortfall.Month
		d.FirstShortfallMonths = &v
	}
	if b.RetirementGoalCoverage != nil && s.RetirementGoalCoverage != nil && b.RetirementGoalCoverage.CoveragePercent != nil && s.RetirementGoalCoverage.CoveragePercent != nil {
		v := *s.RetirementGoalCoverage.CoveragePercent - *b.RetirementGoalCoverage.CoveragePercent
		d.CoveragePoints = &v
	}
	if b.Historical != nil && s.Historical != nil && b.Historical.RequestedMonths == s.Historical.RequestedMonths {
		v := 100 * float64(s.Historical.FullyFundedWindows-b.Historical.FullyFundedWindows) / float64(b.Historical.TotalWindows)
		d.PassRatePoints = &v
	}
	if b.HouseholdHistorical != nil && s.HouseholdHistorical != nil && b.HouseholdHistorical.RequestedMonths == s.HouseholdHistorical.RequestedMonths {
		points := 100 * float64(s.HouseholdHistorical.FullyFundedWindows-b.HouseholdHistorical.FullyFundedWindows) / float64(b.HouseholdHistorical.TotalWindows)
		d.HouseholdPassRatePoints = &points
	}
	return &decisionComparison{b, s, d}, nil
}
