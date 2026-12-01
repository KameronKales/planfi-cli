package planning

import (
	"errors"
	"fmt"
	"math"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// SpendingFunding covers retired household members' allocated spending, including
// their health coverage bridge. CashDraw is the amount taken from modeled cash,
// already included in Funded. Funded + Unmet always equals Required.
type SpendingFunding struct {
	Required USD `json:"required"`
	Funded   USD `json:"funded"`
	Unmet    USD `json:"unmet"`
	CashDraw USD `json:"cashDraw"`
}

// ForecastSummary describes what happens within the projected months. A missing
// first month means the event did not occur in this horizon.
type ForecastSummary struct {
	Months                int             `json:"months"`
	RetirementSpending    SpendingFunding `json:"retirementSpending"`
	FirstShortfallMonth   *int            `json:"firstShortfallMonth,omitempty"`
	FirstCashDrawMonth    *int            `json:"firstCashDrawMonth,omitempty"`
	MonthsWithShortfall   int             `json:"monthsWithShortfall"`
	MinimumLiquidityMonth int             `json:"minimumLiquidityMonth"`
	MinimumLiquidNetWorth USD             `json:"minimumLiquidNetWorth"`
	ClosingNetWorth       USD             `json:"closingNetWorth"`
}

func addMoney(a, b USD) (USD, error) {
	if (b.cents > 0 && a.cents > math.MaxInt64-b.cents) || (b.cents < 0 && a.cents < math.MinInt64-b.cents) {
		return USD{}, contractjson.Invalid(errors.New("monetary total exceeds signed 64-bit cents"))
	}
	return USDFromCents(a.cents + b.cents), nil
}

// SummarizeForecast aggregates reported whole cents from a complete sequence
// returned by Forecast. Row zero represents the opening balances.
func SummarizeForecast(rows []MonthBalance) (ForecastSummary, error) {
	if len(rows) < 2 || len(rows) > 1441 {
		return ForecastSummary{}, contractjson.Invalid(errors.New("expected opening balances and 1 to 1440 monthly rows"))
	}
	s := ForecastSummary{Months: len(rows) - 1, ClosingNetWorth: rows[len(rows)-1].NetWorth, MinimumLiquidNetWorth: rows[0].LiquidNetWorth}
	var err error
	for i, row := range rows {
		if row.Month != i {
			return ForecastSummary{}, contractjson.Invalid(fmt.Errorf("expected consecutive month %d, got %d", i, row.Month))
		}
		f := row.RetirementSpending
		if f.Unmet.cents < 0 || f.Unmet.cents > f.Required.cents || f.Funded.cents != f.Required.cents-f.Unmet.cents || f.CashDraw.cents < 0 || f.CashDraw.cents > f.Funded.cents || i == 0 && f != (SpendingFunding{}) {
			return ForecastSummary{}, contractjson.Invalid(fmt.Errorf("invalid retirement spending in month %d", i))
		}
		if s.RetirementSpending.Required, err = addMoney(s.RetirementSpending.Required, f.Required); err != nil {
			return ForecastSummary{}, err
		}
		if s.RetirementSpending.Unmet, err = addMoney(s.RetirementSpending.Unmet, f.Unmet); err != nil {
			return ForecastSummary{}, err
		}
		if s.RetirementSpending.CashDraw, err = addMoney(s.RetirementSpending.CashDraw, f.CashDraw); err != nil {
			return ForecastSummary{}, err
		}
		if f.Unmet.cents > 0 {
			s.MonthsWithShortfall++
			if s.FirstShortfallMonth == nil {
				s.FirstShortfallMonth = &i
			}
		}
		if f.CashDraw.cents > 0 && s.FirstCashDrawMonth == nil {
			s.FirstCashDrawMonth = &i
		}
		if row.LiquidNetWorth.cents < s.MinimumLiquidNetWorth.cents {
			s.MinimumLiquidNetWorth, s.MinimumLiquidityMonth = row.LiquidNetWorth, i
		}
	}
	s.RetirementSpending.Funded = USDFromCents(s.RetirementSpending.Required.cents - s.RetirementSpending.Unmet.cents)
	return s, nil
}

type ForecastDifference struct {
	UnmetSpending         USD `json:"unmetSpending"`
	ClosingNetWorth       USD `json:"closingNetWorth"`
	MinimumLiquidNetWorth USD `json:"minimumLiquidNetWorth"`
}

type ForecastComparison struct {
	Baseline    ForecastSummary    `json:"baseline"`
	Alternative ForecastSummary    `json:"alternative"`
	Difference  ForecastDifference `json:"alternativeMinusBaseline"`
}

func moneyDifference(a, b USD) (USD, error) {
	if b.cents > 0 && a.cents < math.MinInt64+b.cents || b.cents < 0 && a.cents > math.MaxInt64+b.cents {
		return USD{}, contractjson.Invalid(errors.New("monetary difference exceeds signed 64-bit cents"))
	}
	return USDFromCents(a.cents - b.cents), nil
}

// CompareForecasts compares two projections with the same time horizon.
func CompareForecasts(baseline, alternative []MonthBalance) (ForecastComparison, error) {
	if len(baseline) != len(alternative) {
		return ForecastComparison{}, contractjson.Invalid(errors.New("forecasts must have the same number of months"))
	}
	b, err := SummarizeForecast(baseline)
	if err != nil {
		return ForecastComparison{}, fmt.Errorf("baseline: %w", err)
	}
	a, err := SummarizeForecast(alternative)
	if err != nil {
		return ForecastComparison{}, fmt.Errorf("alternative: %w", err)
	}
	var d ForecastDifference
	if d.UnmetSpending, err = moneyDifference(a.RetirementSpending.Unmet, b.RetirementSpending.Unmet); err != nil {
		return ForecastComparison{}, err
	}
	if d.ClosingNetWorth, err = moneyDifference(a.ClosingNetWorth, b.ClosingNetWorth); err != nil {
		return ForecastComparison{}, err
	}
	if d.MinimumLiquidNetWorth, err = moneyDifference(a.MinimumLiquidNetWorth, b.MinimumLiquidNetWorth); err != nil {
		return ForecastComparison{}, err
	}
	return ForecastComparison{b, a, d}, nil
}
