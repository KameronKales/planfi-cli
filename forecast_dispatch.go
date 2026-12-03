package engine

import (
	"context"
	"encoding/json"
	"math"

	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// The typed projection handles these household inputs directly. Other panels
// run the full generated Go projection, including their interactions.
func fastForecastInput(input forecastObject) bool {
	for key, v := range input {
		if v == nil {
			continue
		}
		switch key {
		case "studentLoans", "debtConsolidation":
			// These panels can be saved while disabled. Only an enabled model
			// contributes a debt to the projection.
			if input.obj(key).b("enabled") {
				return false
			}
		case "emergencyFund", "householdShape", "milestoneEvents":
			// Informational panels are echoed in data.input.
			continue
		case "budgetExpenseSchedule", "accountBalances", "age", "annualSalary", "annualSalaryGrowthRate", "cash",
			"cashFlowIncomes", "debts", "desiredAnnualSpend", "divorceQdro", "earners",
			"educationAccount", "effectiveTaxRate", "estimatedTaxAnnualized", "familyGoals",
			"fundingWaterfall", "guaranteedIncome", "hasBonus", "hasInheritance", "householdSavings",
			"inflationRate", "inheritanceAmount", "inheritanceStocksPct", "inheritanceYear",
			"lifeEvents", "lifeExpectancy", "longTermCare", "lumpSumIncomes", "marginalTaxRate",
			"multiStatePartYearTax", "realEstate", "relocation", "retirementAge", "safeWithdrawalRate",
			"selfEmployed", "socialSecurity", "speculativeInvestments", "spendingAllocation",
			"stocks", "years":
			continue
		default:
			return false
		}
	}
	for _, s := range input.arr("socialSecurity") {
		if len(s.arr("earningsHistory")) > 0 {
			return false
		}
	}
	// The full projection preserves JavaScript's null serialization for
	// non-finite numeric fields in incomplete or zero-withdrawal inputs.
	for _, key := range []string{"stocks", "cash"} {
		account := input.obj(key)
		if key == "cash" && account == nil {
			continue
		}
		for _, name := range []string{"initialValue", "monthlyContribution", "annualAppreciationRate"} {
			if _, ok := account[name].(float64); !ok {
				return false
			}
		}
	}
	for _, e := range input.arr("earners") {
		if e["name"] == nil || e["workStatus"] == nil || e["annualSalary"] == nil || e["annualSalaryGrowthRate"] == nil || e["retirementAge"] == nil {
			return false
		}
	}
	years := input.f("years")
	return years == math.Trunc(years) && years >= 0 && years <= 100 && input["years"] != nil && input.obj("stocks") != nil && input["desiredAnnualSpend"] != nil && input.f("safeWithdrawalRate") > 0
}

// SpecialistMarket supplies the same quotes and backtest history to the complete model.
func (h History) SpecialistMarket() specialist.MarketData {
	return h.specialistMarket(context.Background())
}
func (h History) specialistMarket(ctx context.Context) specialist.MarketData {
	m := specialist.MarketData{Context: ctx, AsOf: h.AsOf, Prices: h.Prices, RentalMarkets: h.RentalMarkets}
	if len(h.MonthlyReturns) == 0 {
		return m
	}
	m.Backtest = func(input map[string]any) (any, error) {
		data, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var request BacktestInput
		if err = json.Unmarshal(data, &request); err != nil {
			return nil, err
		}
		result, err := h.BacktestJSONContext(ctx, request)
		if err != nil || result == nil {
			return result, err
		}
		detail, ok := result.(*BacktestResult)
		if !ok {
			return result, nil
		}
		// Forecast formulas read the summary statistics. They carry the window
		// details through to JSON without inspecting them. Keep the original
		// typed slice instead of boxing every number in every historical window.
		summary := *detail
		summary.Scenarios = nil
		data, err = json.Marshal(summary)
		if err != nil {
			return nil, err
		}
		var fields map[string]any
		if err = json.Unmarshal(data, &fields); err != nil {
			return nil, err
		}
		if detail.Scenarios != nil {
			fields["scenarios"] = detail.Scenarios
		}
		return fields, nil
	}
	return m
}
func generatedForecast(input forecastObject, raw json.RawMessage, monthly bool, months int, includeBacktesting bool, h History) (any, error) {
	var request struct {
		AnnualSalary json.RawMessage `json:"annualSalary"`
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return nil, err
	}
	return generatedWithMarket(input, raw, monthly, months, includeBacktesting, h.SpecialistMarket(), len(request.AnnualSalary) > 0)
}
func generatedWithMarket(input forecastObject, raw json.RawMessage, monthly bool, months int, includeBacktesting bool, market specialist.MarketData, enteredSalary bool) (any, error) {
	result, err := specialist.Forecast(map[string]any(input), monthly, months, includeBacktesting, market, enteredSalary)
	if err != nil {
		return nil, err
	}
	report := result.(map[string]any)
	if data, ok := report["data"].(map[string]any); ok {
		data["input"] = raw
	}
	return report, nil
}
