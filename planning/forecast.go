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
)

// Account holds USD balances and a fractional annual growth rate (0.05 means 5%).
type Account struct {
	Initial             USD     `json:"initial"`
	MonthlyContribution USD     `json:"monthlyContribution"`
	AnnualGrowthRate    float64 `json:"annualGrowthRate"`
}

func (a *Account) UnmarshalJSON(b []byte) error {
	type fields Account
	return contractjson.Object(b, (*fields)(a))
}

// Plan describes a cash-and-investments scenario. Rates are fractions.
type Plan struct {
	Age            float64 `json:"age"`
	RetirementAge  float64 `json:"retirementAge"`
	Years          int     `json:"years"`
	LifeExpectancy float64 `json:"lifeExpectancy"`
	AnnualSpending USD     `json:"annualSpending"`
	WithdrawalRate float64 `json:"withdrawalRate"`
	InflationRate  float64 `json:"inflationRate"`
	Stocks         Account `json:"stocks"`
	Cash           Account `json:"cash"`
}

func (p *Plan) UnmarshalJSON(b []byte) error {
	type fields Plan
	return contractjson.Object(b, (*fields)(p))
}

// Document exports the full-plan input format understood by Invest and ForecastDocument.
// The calculation engine accepts numeric dollars. Reject amounts it cannot round-trip.
func (p Plan) Document() (json.RawMessage, error) {
	for _, m := range []USD{p.AnnualSpending, p.Stocks.Initial, p.Stocks.MonthlyContribution, p.Cash.Initial, p.Cash.MonthlyContribution} {
		n, err := json.Number(m.String()).Float64()
		if err != nil {
			return nil, err
		}
		back, err := projectedUSD(n)
		if err != nil || back != m {
			return nil, contractjson.Invalid(fmt.Errorf("engine cannot represent USD amount %s to the cent", m))
		}
	}
	account := func(a Account) map[string]any {
		return map[string]any{"initialValue": json.Number(a.Initial.String()), "monthlyContribution": json.Number(a.MonthlyContribution.String()), "annualAppreciationRate": a.AnnualGrowthRate}
	}
	return json.Marshal(map[string]any{
		"age": p.Age, "retirementAge": p.RetirementAge, "years": p.Years, "lifeExpectancy": p.LifeExpectancy,
		"desiredAnnualSpend": json.Number(p.AnnualSpending.String()), "safeWithdrawalRate": p.WithdrawalRate,
		"inflationRate": p.InflationRate, "stocks": account(p.Stocks), "cash": account(p.Cash),
	})
}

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
	raw, err := plan.Document()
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
	// The typed report returns balances only. Historical windows do not
	// contribute to balances and can dominate runtime for a retired household.
	report, err := engine.Forecast(plan, true, months, false, history)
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
