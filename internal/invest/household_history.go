package invest

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	engine "github.com/KameronKales/planfi-cli"
)

// A household window starts at full retirement. The deterministic forecast has
// already priced its opening assets and dated its income and spending. Only
// returns change between windows, so account-specific taxes and payments whose
// amounts depend on future balances cannot be lifted out of that forecast.
func assessHouseholdHistory(ctx context.Context, out DecisionReport, raw json.RawMessage, history engine.History, retired []decisionRow) (DecisionReport, error) {
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return out, err
	}
	if omitted := unsupportedReplayInputs(fields); len(omitted) != 0 {
		out.HouseholdHistoricalUnavailable = "Household historical replay does not model: " + strings.Join(omitted, ", ") + "."
		return out, nil
	}

	withdrawals := make([]float64, len(retired)-1)
	for i := range withdrawals {
		// The close reports spending for the elapsed month. Benefits become
		// payable in the interval beginning at their eligibility age.
		expense := retired[i+1].Numeric.RequiredRetirementSpending
		benefit := retired[i].Numeric.AnnualRetirementIncome / 12
		withdrawals[i] = max(0, expense-benefit)
	}
	fixed := out.Historical
	cash, _ := fields["cash"].(map[string]any)
	cashYield, _ := cash["annualAppreciationRate"].(float64)
	options := engine.BacktestOptions{CashAnnualRealReturn: cashYield, CashFraction: fixed.CashFraction, EquityAllocation: &fixed.InvestedEquityFraction, AnnualFee: fixed.AnnualFeeFraction}
	b, err := history.Summary().ReplayWithdrawalSchedule(ctx, fixed.OpeningLiquidUSD, withdrawals, options)
	if err != nil {
		return out, err
	}
	out.HouseholdHistorical = &HouseholdHistorical{b.RequestedMonths, b.SuccessfulScenarios, b.TotalScenarios, b.HardestWindow}
	return out, nil
}

func unsupportedReplayInputs(fields map[string]any) []string {
	var omitted []string
	for key := range fields {
		switch key {
		case "age", "retirementAge", "years", "lifeExpectancy", "desiredAnnualSpend", "safeWithdrawalRate",
			"inflationRate", "annualSalary", "annualSalaryGrowthRate", "stocks", "cash", "earners",
			"socialSecurity", "guaranteedIncome", "lifeEvents", "budgetExpenseSchedule", "portfolioStrategy", "spendingAllocation":
		default:
			omitted = append(omitted, key)
		}
	}
	if policy, _ := fields["portfolioStrategy"].(map[string]any); policy != nil {
		if path, _ := policy["glidepath"].(map[string]any); path["enabled"] == true {
			omitted = append(omitted, "portfolioStrategy.glidepath")
		}
	}
	if stocks, _ := fields["stocks"].(map[string]any); stocks != nil {
		if fee, _ := stocks["annualFee"].(float64); fee != 0 {
			omitted = append(omitted, "stocks.annualFee (use portfolioStrategy.annualFee for historical windows)")
		}
	}
	// Benefits and spending are read from forecast rows. Specialist-only
	// elections or additional account movements cannot be reconstructed from
	// those rows' net expense and income alone.
	check := func(path string, item map[string]any, allowed ...string) {
		for key := range item {
			if !slices.Contains(allowed, key) {
				omitted = append(omitted, path+"."+key)
			}
		}
	}
	payments, _ := fields["guaranteedIncome"].(map[string]any)
	check("guaranteedIncome", payments, "mode", "currentAge", "pensionMonthly", "pensionStartAge", "pensionCola", "annuityMonthly", "annuityStartAge", "annuityCola", "earnerIndex")
	people, _ := fields["earners"].([]any)
	for i, item := range people {
		check(fmt.Sprintf("earners[%d]", i), item.(map[string]any), "id", "name", "age", "retirementAge", "annualSalary", "annualSalaryGrowthRate", "workStatus", "partTimePercent")
	}
	benefits, _ := fields["socialSecurity"].([]any)
	for i, item := range benefits {
		check(fmt.Sprintf("socialSecurity[%d]", i), item.(map[string]any), "name", "monthlyAmount", "startAge", "earnerIndex")
	}
	events, _ := fields["lifeEvents"].([]any)
	for i, item := range events {
		event := item.(map[string]any)
		switch event["type"] {
		case "have_children", "children_leave":
			params, _ := event["parameters"].(map[string]any)
			check(fmt.Sprintf("lifeEvents[%d].parameters", i), params, "spendingChange", "spendingChangePercent")
		default:
			omitted = append(omitted, fmt.Sprintf("lifeEvents[%d].%v", i, event["type"]))
		}
	}
	sort.Strings(omitted)
	return omitted
}
