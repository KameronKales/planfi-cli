// Package planning provides in-process USD investment forecasts, monthly budget
// overviews and dated household reviews using the same engines and SQLite schema as PlanFi CLI.
package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/invest"
)

// Account holds dollar amounts and a fractional annual growth rate (0.05 means 5%).
type Account struct {
	InitialUSD             float64 `json:"initialValue"`
	MonthlyContributionUSD float64 `json:"monthlyContribution"`
	AnnualGrowthRate       float64 `json:"annualAppreciationRate"`
}

// Plan describes a cash-and-investments scenario. Use ForecastDocument for
// existing PlanFi JSON with additional features such as debts, pensions or property.
type Plan struct {
	Age               float64 `json:"age"`
	RetirementAge     float64 `json:"retirementAge"`
	Years             int     `json:"years"`
	LifeExpectancy    float64 `json:"lifeExpectancy"`
	AnnualSpendingUSD float64 `json:"desiredAnnualSpend"`
	WithdrawalRate    float64 `json:"safeWithdrawalRate"`
	InflationRate     float64 `json:"inflationRate"`
	Stocks            Account `json:"stocks"`
	Cash              Account `json:"cash"`
}

// MonthBalance uses month 0 for opening balances and month N for the Nth projection.
type MonthBalance struct {
	Month             int
	NetWorthUSD       float64
	LiquidNetWorthUSD float64
	CashUSD           float64
}

// Forecast returns opening balances and one row per requested month, using only
// the supplied plan and bundled data. It never opens the user's database.
func Forecast(ctx context.Context, plan Plan, months int) ([]MonthBalance, error) {
	raw, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	return ForecastDocument(ctx, raw, months)
}

// ForecastDocument accepts full investment-plan JSON and uses bundled reference data.
// Use Household.Forecast for saved quotes, custom history and Budget links.
func ForecastDocument(ctx context.Context, plan json.RawMessage, months int) ([]MonthBalance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateMonths(months); err != nil {
		return nil, err
	}
	history, err := invest.BundledHistory()
	if err != nil {
		return nil, err
	}
	return project(ctx, plan, months, history)
}

func project(ctx context.Context, plan json.RawMessage, months int, history engine.History) ([]MonthBalance, error) {
	report, err := engine.Forecast(plan, true, months, true, history)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	var wire struct {
		Data struct {
			Summary []struct {
				Numeric struct {
					Net    *float64 `json:"totalNetWorth"`
					Liquid *float64 `json:"liquidNetWorth"`
					Cash   *float64 `json:"cashValue"`
				} `json:"_num"`
			}
		}
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, err
	}
	if len(wire.Data.Summary) != months+1 {
		return nil, errors.New("incomplete monthly forecast")
	}
	result := make([]MonthBalance, len(wire.Data.Summary))
	for i, row := range wire.Data.Summary {
		n := row.Numeric
		if n.Net == nil || n.Liquid == nil || n.Cash == nil {
			return nil, fmt.Errorf("missing monetary balance at month %d", i)
		}
		result[i] = MonthBalance{Month: i, NetWorthUSD: *n.Net, LiquidNetWorthUSD: *n.Liquid, CashUSD: *n.Cash}
	}
	return result, nil
}

func validateMonths(months int) error {
	if months < 1 || months > 1440 {
		return errors.New("months must be between 1 and 1440")
	}
	return nil
}
