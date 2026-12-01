// Package planning provides in-process USD investment forecasts, monthly budget
// overviews and dated household reviews using the same engines and household store contract as PlanFi CLI.
package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/planwire"
)

// MonthBalance uses month 0 for opening balances and month N for the Nth projection.
type MonthBalance struct {
	Month          int `json:"month"`
	NetWorth       USD `json:"netWorth"`
	LiquidNetWorth USD `json:"liquidNetWorth"`
	Cash           USD `json:"cash"`
}

func rowMoney(row map[string]*float64, key string) (USD, error) {
	n := row[key]
	if n == nil {
		return USD{}, fmt.Errorf("missing monetary balance %q", key)
	}
	m, err := projectedUSD(*n)
	if err != nil {
		return USD{}, fmt.Errorf("%s: %w", key, err)
	}
	return m, nil
}
func balances(row map[string]*float64, index int) (MonthBalance, error) {
	r := MonthBalance{Month: index}
	var err error
	if r.NetWorth, err = rowMoney(row, "totalNetWorth"); err != nil {
		return MonthBalance{}, err
	}
	if r.LiquidNetWorth, err = rowMoney(row, "liquidNetWorth"); err != nil {
		return MonthBalance{}, err
	}
	r.Cash, err = rowMoney(row, "cashValue")
	return r, err
}

// Forecast returns opening balances and one row per requested month, using only
// the supplied plan and bundled data. It never opens the user's database.
func Forecast(ctx context.Context, plan Plan, months int) ([]MonthBalance, error) {
	raw, err := plan.engineDocument()
	if err != nil {
		return nil, err
	}
	return forecastEnginePlan(ctx, raw, months)
}

// ForecastDocument accepts canonical plan JSON and uses bundled reference data.
// Use Household.Forecast for saved quotes, custom history and Budget links.
func ForecastDocument(ctx context.Context, plan json.RawMessage, months int) ([]MonthBalance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	enginePlan, err := planwire.ToEngine(plan)
	if err != nil {
		return nil, err
	}
	return forecastEnginePlan(ctx, enginePlan, months)
}

func forecastEnginePlan(ctx context.Context, plan json.RawMessage, months int) ([]MonthBalance, error) {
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
	// The typed report returns balances only. Historical windows do not
	// contribute to balances and can dominate runtime for a retired household.
	report, err := engine.Project(planwire.Projection{Numeric: plan, Reported: plan}, true, months, false, history)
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
				Numeric map[string]*float64 `json:"_num"`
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
		result[i], err = balances(row.Numeric, i)
		if err != nil {
			return nil, fmt.Errorf("month %d: %w", i, err)
		}
	}
	return result, nil
}

func validateMonths(months int) error {
	if months < 1 || months > 1440 {
		return contractjson.Invalid(errors.New("months must be between 1 and 1440"))
	}
	return nil
}
