package engine

import (
	"context"
	"errors"
	"math"
)

// EarlySequence compares a historical opening with a constant-return baseline
// that compounds to the same end value before withdrawals.
type EarlySequence struct {
	SelectionMonths       int      `json:"opening_months"`
	OpeningReturn         float64  `json:"opening_return_fraction"`
	LevelMonthlyReturn    float64  `json:"matched_constant_monthly_return"`
	Historical            Scenario `json:"historical"`
	BaselineMonthsFunded  int      `json:"baseline_months_funded"`
	BaselineEndingReserve float64  `json:"baseline_ending_reserve_usd"`
}

// PoorOpening compares the eligible window with the weakest first year to a
// level monthly rate over precisely that window. Use all overlapping windows.
func (h History) PoorOpening(input BacktestInput, result *BacktestResult) (*EarlySequence, error) {
	return h.PoorOpeningContext(context.Background(), input, result)
}

// PoorOpeningContext allows cancellation between historical windows.
func (h History) PoorOpeningContext(ctx context.Context, input BacktestInput, result *BacktestResult) (*EarlySequence, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("sequence comparison requires a historical backtest result")
	}
	if err := input.validateAmounts(); err != nil {
		return nil, err
	}
	months := result.RequestedMonths
	if months < 1 || months > len(h.MonthlyReturns) || len(result.Scenarios) != len(h.MonthlyReturns)-months+1 {
		return nil, errors.New("sequence comparison requires every full historical window")
	}
	factors, err := h.growthFactors(input.Options)
	if err != nil {
		return nil, err
	}
	opening := min(12, months)
	worst, low := 0, math.Inf(1)
	for i := range result.Scenarios {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sum := 0.
		for _, factor := range factors[i : i+opening] {
			sum += math.Log(max(0, factor))
		}
		if i == 0 || sum < low {
			worst, low = i, sum
		}
	}
	logTotal := 0.
	for _, factor := range factors[worst : worst+months] {
		logTotal += math.Log(max(0, factor))
	}
	r := math.Expm1(logTotal / float64(months))
	// The monthly factors already include the selected asset weights and fees.
	level := make([]float64, months)
	for i := range level {
		level[i] = 1 + r
	}
	funded, reserve, _, _ := runWindow(level, 0, input.RetirementBalance, input.AnnualSpending/12, months)
	return &EarlySequence{opening, math.Expm1(low), r, result.Scenarios[worst], funded, reserve}, nil
}
