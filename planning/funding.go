package planning

import (
	"errors"
	"fmt"
	"math"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/projection"
)

// SpendingFunding accounts for one category of required expenses.
// CashDraw is the amount taken from modeled cash,
// already included in Funded. Funded + Unmet always equals Required.
type SpendingFunding struct {
	Required USD `json:"required"`
	Funded   USD `json:"funded"`
	Unmet    USD `json:"unmet"`
	CashDraw USD `json:"cashDraw"`
}

// LoanArrears summarizes past-due owner mortgages, modeled consumer debts and
// financed lifestyle purchases. Peak and Closing are outstanding amounts.
type LoanArrears struct {
	FirstPastDueMonth *int `json:"firstPastDueMonth,omitempty"`
	Peak              USD  `json:"peak"`
	Closing           USD  `json:"closing"`
}

// ForecastSummary describes what happens within the projected months. A missing
// first month means the event did not occur in this horizon.
type ForecastSummary struct {
	LoanArrears                    LoanArrears     `json:"loanArrears"`
	Months                         int             `json:"months"`
	RetirementSpending             SpendingFunding `json:"retirementSpending"`
	WorkingCareSpending            SpendingFunding `json:"workingCareSpending"`
	FirstWorkingCareShortfallMonth *int            `json:"firstWorkingCareShortfallMonth,omitempty"`
	FirstWorkingCareCashDrawMonth  *int            `json:"firstWorkingCareCashDrawMonth,omitempty"`
	FirstShortfallMonth            *int            `json:"firstShortfallMonth,omitempty"`
	FirstCashDrawMonth             *int            `json:"firstCashDrawMonth,omitempty"`
	MonthsWithShortfall            int             `json:"monthsWithShortfall"`
	MinimumLiquidityMonth          int             `json:"minimumLiquidityMonth"`
	MinimumLiquidNetWorth          USD             `json:"minimumLiquidNetWorth"`
	ClosingNetWorth                USD             `json:"closingNetWorth"`
}

func monthLoanArrears(row MonthBalance) (USD, error) {
	total := USD{}
	add := func(amount USD) error {
		if amount.cents < 0 {
			return contractjson.Invalid(errors.New("loan arrears must be nonnegative"))
		}
		var err error
		total, err = addMoney(total, amount)
		return err
	}
	if err := add(row.MortgageArrears); err != nil {
		return USD{}, err
	}
	if err := add(row.DebtService.Arrears); err != nil {
		return USD{}, err
	}
	for _, p := range row.PurchaseLoans {
		if err := add(p.Arrears); err != nil {
			return USD{}, err
		}
	}
	return total, nil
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
	var arrears projection.Arrears
	for i, row := range rows {
		if row.Month != i {
			return ForecastSummary{}, contractjson.Invalid(fmt.Errorf("expected consecutive month %d, got %d", i, row.Month))
		}
		pastDue, err := monthLoanArrears(row)
		if err != nil {
			return ForecastSummary{}, err
		}
		arrears.Observe(i, pastDue.cents)
		f := row.RetirementSpending
		if err := accumulateFunding(&s.RetirementSpending, f, i, "retirement spending"); err != nil {
			return ForecastSummary{}, err
		}
		w := row.WorkingCareSpending
		if err := accumulateFunding(&s.WorkingCareSpending, w, i, "working care spending"); err != nil {
			return ForecastSummary{}, err
		}
		if w.Unmet.cents > 0 && s.FirstWorkingCareShortfallMonth == nil {
			s.FirstWorkingCareShortfallMonth = &i
		}
		if w.CashDraw.cents > 0 && s.FirstWorkingCareCashDrawMonth == nil {
			s.FirstWorkingCareCashDrawMonth = &i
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
	s.LoanArrears = LoanArrears{arrears.FirstPastDueMonth, USDFromCents(arrears.PeakCents), USDFromCents(arrears.ClosingCents)}
	return s, nil
}

func accumulateFunding(total *SpendingFunding, f SpendingFunding, i int, label string) error {
	var err error
	if f.Unmet.cents < 0 || f.Unmet.cents > f.Required.cents || f.Funded.cents != f.Required.cents-f.Unmet.cents || f.CashDraw.cents < 0 || f.CashDraw.cents > f.Funded.cents || i == 0 && f != (SpendingFunding{}) {
		return contractjson.Invalid(fmt.Errorf("invalid %s in month %d", label, i))
	}
	if total.Required, err = addMoney(total.Required, f.Required); err != nil {
		return err
	}
	if total.Unmet, err = addMoney(total.Unmet, f.Unmet); err != nil {
		return err
	}
	if total.CashDraw, err = addMoney(total.CashDraw, f.CashDraw); err != nil {
		return err
	}
	total.Funded = USDFromCents(total.Required.cents - total.Unmet.cents)
	return nil
}

type ForecastDifference struct {
	UnmetWorkingCareSpending USD `json:"unmetWorkingCareSpending"`
	UnmetSpending            USD `json:"unmetSpending"`
	ClosingNetWorth          USD `json:"closingNetWorth"`
	MinimumLiquidNetWorth    USD `json:"minimumLiquidNetWorth"`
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
	if d.UnmetWorkingCareSpending, err = moneyDifference(a.WorkingCareSpending.Unmet, b.WorkingCareSpending.Unmet); err != nil {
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
