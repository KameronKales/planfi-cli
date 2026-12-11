// Package engine implements household financial calculations in Go.
package engine

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/KameronKales/planfi-cli/quotes"
)

// History accepts the optimized Shiller file used by the planner. BondReturns
// can also be populated from a full equity/bond data series.
type History struct {
	// AsOf pins the calculation calendar for a dated household review.
	AsOf           time.Time      `json:"-"`
	RentalMarkets  []RentalMarket `json:"-"`
	summaryOnly    bool
	Prices         map[string]float64 `json:"prices,omitempty"`
	MonthlyReturns []float64          `json:"monthlyReturns"`
	BondReturns    []float64          `json:"bondMonthlyReturns,omitempty"`
	YearlyDates    []string           `json:"yearlyDates"`
}

type BacktestOptions struct {
	CashAnnualRealReturn     float64  `json:"cashAnnualRealReturn,omitempty"`
	IncludeMaxSafeSpending   bool     `json:"includeMaxSafeSpending"`
	SafeSpendingFundingShare *float64 `json:"safeSpendingFundingShare,omitempty"`
	ScenarioCount            *int     `json:"scenarioCount,omitempty"`
	EquityAllocation         *float64 `json:"equityAllocation,omitempty"`
	AnnualFee                float64  `json:"annualFee"`
	CashFraction             float64  `json:"cashFraction"`
}

type BacktestInput struct {
	RetirementBalance float64         `json:"retirementBalance"`
	AnnualSpending    float64         `json:"annualSpending"`
	CurrentAge        float64         `json:"currentAge"`
	LifeExpectancy    *float64        `json:"lifeExpectancy,omitempty"`
	Options           BacktestOptions `json:"options"`
}

// StartMonth and EndMonth are the inclusive calendar bounds of the full window.
type Scenario struct {
	FirstWithdrawalShortfall float64  `json:"firstWithdrawalShortfall"`
	UnfundedSpending         float64  `json:"unfundedSpending"`
	MaxMarketDrawdown        float64  `json:"maxMarketDrawdown"`
	StartMonth               string   `json:"startMonth"`
	EndMonth                 string   `json:"endMonth"`
	FirstUnfundedMonth       string   `json:"firstUnfundedMonth,omitempty"`
	MonthsFunded             int      `json:"monthsFunded"`
	EndingReserve            float64  `json:"endingReserve"`
	StartYear                int      `json:"startYear"`
	EndYear                  int      `json:"endYear"`
	YearsLasted              float64  `json:"yearsLasted"`
	FinalBalance             *float64 `json:"finalBalance"`
	Success                  bool     `json:"success"`
}

type BacktestResult struct {
	SafeSpendingFundingShare  float64    `json:"safeSpendingFundingShare,omitempty"`
	WorstMarketDrawdown       float64    `json:"worstMarketDrawdown"`
	RequestedMonths           int        `json:"requestedMonths"`
	HardestWindow             Scenario   `json:"hardestWindow"`
	TotalScenarios            int        `json:"totalScenarios"`
	SuccessfulScenarios       int        `json:"successfulScenarios"`
	FailureRate               float64    `json:"failureRate"`
	AverageYearsLasted        float64    `json:"averageYearsLasted"`
	MedianYearsLasted         float64    `json:"medianYearsLasted"`
	WorstCaseYears            float64    `json:"worstCaseYears"`
	BestCaseYears             float64    `json:"bestCaseYears"`
	Confidence95Years         float64    `json:"confidence95Years"`
	Confidence99Years         float64    `json:"confidence99Years"`
	MaximumSafeAnnualSpending *float64   `json:"maximumSafeAnnualSpending,omitempty"`
	Scenarios                 []Scenario `json:"scenarios,omitempty"`
	Methodology               string     `json:"methodology"`
}

func (h History) growthFactors(options BacktestOptions) ([]float64, error) {
	if !finite(options.CashFraction) || options.CashFraction < 0 || options.CashFraction > 1 {
		return nil, fmt.Errorf("cashFraction must be between 0 and 1")
	}
	if !finite(options.AnnualFee) || options.AnnualFee < 0 || options.AnnualFee > 1 {
		return nil, fmt.Errorf("annualFee must be between 0 and 1")
	}
	equity := 1.0
	if options.EquityAllocation != nil {
		equity = *options.EquityAllocation
		if !finite(equity) || equity < 0 || equity > 1 {
			return nil, fmt.Errorf("equityAllocation must be between 0 and 1")
		}
	}
	if !(options.CashAnnualRealReturn >= -1 && options.CashAnnualRealReturn <= 1) {
		return nil, fmt.Errorf("cashAnnualRealReturn must be a finite fraction between -1 and 1")
	}
	monthlyCashReturn := math.Expm1(math.Log1p(options.CashAnnualRealReturn) / 12)
	invested := 1 - options.CashFraction
	bonds := invested > 0 && equity < 1
	if bonds && len(h.BondReturns) != len(h.MonthlyReturns) {
		return nil, &quotes.MarketDataError{Message: "this portfolio uses bonds; supply one bondMonthlyReturns value per equity month or use an equity-only allocation"}
	}
	retention := jsPow(1-options.AnnualFee, 1.0/12)
	factors := make([]float64, len(h.MonthlyReturns))
	for i, r := range h.MonthlyReturns {
		if !finite(r) || r < -1 {
			return nil, fmt.Errorf("monthlyReturns[%d] must be a finite return of at least -1", i)
		}
		if bonds {
			if !finite(h.BondReturns[i]) || h.BondReturns[i] < -1 {
				return nil, fmt.Errorf("bondMonthlyReturns[%d] must be a finite return of at least -1", i)
			}
			r = equity*r + (1-equity)*h.BondReturns[i]
		}
		if options.AnnualFee == 0 {
			factors[i] = 1 + float64(invested*r)
		} else {
			factors[i] = options.CashFraction + invested*((1+r)*retention)
		}
		factors[i] += options.CashFraction * monthlyCashReturn
	}
	return factors, nil
}

// GrowthFactors computes the portfolio's monthly gross real growth factors
// (1 + monthly portfolio real return, net of fees and cash allocation).
func (h History) GrowthFactors(options BacktestOptions) ([]float64, error) {
	return h.growthFactors(options)
}

// MarketDrawdown measures the largest peak-to-trough fall from growth factors
// without cash flows.
func MarketDrawdown(factors []float64) float64 {
	return marketDrawdown(factors)
}

// marketDrawdown measures the largest fall from a previous high without cash flows.
func marketDrawdown(factors []float64) float64 {
	relativeToPeak, worst := 1.0, 0.0
	for _, gross := range factors {
		relativeToPeak = min(1, relativeToPeak*gross)
		worst = max(worst, 1-relativeToPeak)
	}
	return worst
}

// Each monthly return is applied before the scheduled withdrawal. An
// underfunded withdrawal uses the remaining reserve but does not fund the month.
func runWindow(factors []float64, start int, balance, monthlySpend float64, months int) (int, float64, bool, float64) {
	return runWithdrawalSchedule(factors, start, balance, monthlySpend, months, nil)
}

func runWithdrawalSchedule(factors []float64, start int, balance, monthlySpend float64, months int, withdrawals []float64) (int, float64, bool, float64) {
	// Allow only floating-point noise from recurring fractional-dollar payments.
	// The cap is one millionth of a cent, far below any currency payment.
	if withdrawals != nil {
		monthlySpend = withdrawals[0]
	}
	tolerance := min(1e-8, 4*(math.Nextafter(1, 2)-1)*max(balance, monthlySpend)*float64(months))
	var carry float64
	for month, gross := range factors[start : start+months] {
		if withdrawals != nil {
			monthlySpend = withdrawals[month]
		}
		available := max(0, float64(balance*gross))
		remaining := available - monthlySpend
		// Compensated subtraction preserves fractional dollars lost when a
		// small payment is subtracted from a much larger portfolio each month.
		carry = carry*max(0, gross) + ((available - remaining) - monthlySpend)
		balance = remaining + carry
		carry -= balance - remaining
		if balance < -tolerance {
			return month, 0, false, -balance
		}
		if math.Abs(balance) <= tolerance {
			balance, carry = 0, 0
		}
	}
	return months, balance, true, 0
}

func safeSpending(factors []float64, balance float64, months, windows int) float64 {
	return safeSpendingContext(context.Background(), factors, balance, months, windows, .95)
}

// A canceled computation is discarded by backtest before returning a result.
func safeSpendingContext(ctx context.Context, factors []float64, balance float64, months, windows int, share float64) float64 {
	if balance <= 0 {
		return 0
	}
	needed := int(math.Round(float64(windows) * share))
	if float64(needed)/float64(windows) < share {
		needed++
	}
	passes := func(spend float64) bool {
		survivors := 0
		for i := 0; i < windows; i++ {
			if ctx.Err() != nil {
				return false
			}
			_, _, ok, _ := runWindow(factors, i, balance, spend/12, months)
			if ok {
				survivors++
			}
			if survivors >= needed {
				return true
			}
			if survivors+windows-i-1 < needed {
				return false
			}
		}
		return false
	}
	const maxSafe = 9007199254740991
	// For positive gross returns the largest sustainable monthly withdrawal is
	// balance divided by the sum of discounted monthly withdrawals. Estimate the
	// limiting historical window, then verify both sides of the integer boundary
	// with the monthly simulation.
	limits := make([]float64, windows)
	for start := range windows {
		if ctx.Err() != nil {
			return 0
		}
		discount, sum := 1.0, 0.0
		for _, gross := range factors[start : start+months] {
			discount /= gross
			sum += discount
		}
		limits[start] = balance / sum * 12
	}
	sort.Float64s(limits)
	candidate := math.Floor(limits[windows-needed])
	if candidate >= 0 && candidate < maxSafe && passes(candidate) && !passes(candidate+1) {
		return candidate
	}
	lo, hi := 0.0, min(float64(maxSafe), max(1, math.Ceil(balance*0.08)))
	for passes(hi) {
		lo = hi
		if hi == maxSafe {
			return hi
		}
		hi = min(float64(maxSafe), hi*2)
	}
	for hi-lo > 1 {
		mid := lo + math.Floor((hi-lo)/2)
		if passes(mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo
}

// Backtest returns nil when a historical result cannot be computed. Use
// BacktestJSON to receive a diagnostic for missing market observations.
func (h History) Backtest(input BacktestInput) *BacktestResult {
	r, _ := h.backtest(context.Background(), input)
	return r
}

func (input BacktestInput) validateAmounts() error {
	if !finite(input.RetirementBalance) || input.RetirementBalance < 0 {
		return fmt.Errorf("retirementBalance must be finite and nonnegative")
	}
	if !finite(input.AnnualSpending) || input.AnnualSpending < 0 {
		return fmt.Errorf("annualSpending must be finite and nonnegative")
	}
	return nil
}

func (h History) backtest(ctx context.Context, input BacktestInput) (*BacktestResult, error) {
	return h.backtestSchedule(ctx, input, nil)
}

// ReplayWithdrawalSchedule tests a dated sequence of nonnegative month-end
// withdrawals in real dollars over every complete window of the supplied returns.
func (h History) ReplayWithdrawalSchedule(ctx context.Context, balance float64, withdrawals []float64, options BacktestOptions) (*BacktestResult, error) {
	if len(withdrawals) == 0 {
		return nil, fmt.Errorf("at least one withdrawal month is required")
	}
	for i, spend := range withdrawals {
		if !finite(spend) || spend < 0 {
			return nil, fmt.Errorf("withdrawal for month %d must be finite and nonnegative", i+1)
		}
	}
	if options.IncludeMaxSafeSpending || options.SafeSpendingFundingShare != nil {
		return nil, fmt.Errorf("constant safe spending does not apply to a dated withdrawal schedule")
	}
	years := float64(len(withdrawals)) / 12
	return h.backtestSchedule(ctx, BacktestInput{RetirementBalance: balance, LifeExpectancy: &years, Options: options}, withdrawals)
}

func (h History) backtestSchedule(ctx context.Context, input BacktestInput, withdrawals []float64) (*BacktestResult, error) {
	if err := input.validateAmounts(); err != nil {
		return nil, err
	}
	if input.Options.ScenarioCount != nil && *input.Options.ScenarioCount <= 0 {
		return nil, fmt.Errorf("scenarioCount must be at least 1")
	}
	share := .95
	if input.Options.SafeSpendingFundingShare != nil {
		share = *input.Options.SafeSpendingFundingShare
		if !(share > 0 && share <= 1) {
			return nil, fmt.Errorf("safeSpendingFundingShare must be greater than 0 and at most 1")
		}
	}
	life := 90.0
	if input.LifeExpectancy != nil {
		life = *input.LifeExpectancy
	}
	duration := (life - input.CurrentAge) * 12
	if math.IsNaN(duration) || math.IsInf(duration, 0) || duration <= 0 {
		return nil, fmt.Errorf("lifeExpectancy must be greater than currentAge")
	}
	// An age expressed in fractional years can introduce rounding error at a
	// month boundary. A genuine partial month requires one more withdrawal.
	if whole := math.Round(duration); whole > 0 && math.Abs(duration-whole) <= 1e-9 {
		duration = whole
	}
	duration = math.Ceil(duration)
	if duration > float64(len(h.MonthlyReturns)) {
		return nil, fmt.Errorf("market history must cover the full retirement period: %.0f months required, %d available", duration, len(h.MonthlyReturns))
	}
	months := int(duration)
	last := len(h.MonthlyReturns) - months
	windows := last + 1
	count := windows
	if input.Options.ScenarioCount != nil {
		count = min(count, *input.Options.ScenarioCount)
	}
	factors, err := h.growthFactors(input.Options)
	if err != nil {
		return nil, err
	}
	if len(h.YearlyDates) == 0 {
		return nil, fmt.Errorf("market history needs a start date")
	}
	first, err := monthDate(h.YearlyDates[0])
	if err != nil {
		return nil, err
	}
	result := &BacktestResult{RequestedMonths: months, Methodology: "historical-windows", TotalScenarios: count}
	if !h.summaryOnly {
		result.Scenarios = make([]Scenario, count)
	}
	years := make([]float64, count)
	for i := range count {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		start := i
		if count > 1 && count < windows {
			start = int(math.Floor(float64(i)*(float64(last)/float64(count-1)) + 0.5))
		}
		elapsed, ending, survived, firstShortfall := runWithdrawalSchedule(factors, start, input.RetirementBalance, input.AnnualSpending/12, months, withdrawals)
		if math.IsInf(ending, 0) || math.IsNaN(ending) {
			return nil, fmt.Errorf("historical window at month %d produced an ending reserve outside the supported numeric range", start+1)
		}
		drawdown := marketDrawdown(factors[start : start+months])
		result.WorstMarketDrawdown = max(result.WorstMarketDrawdown, drawdown)
		s := Scenario{MaxMarketDrawdown: drawdown, MonthsFunded: elapsed, YearsLasted: float64(elapsed) / 12, Success: survived, EndingReserve: ending, FinalBalance: &ending}
		if !survived {
			s.FirstWithdrawalShortfall = firstShortfall
			s.UnfundedSpending = firstShortfall + float64(months-elapsed-1)*(input.AnnualSpending/12)
			if withdrawals != nil {
				s.UnfundedSpending = firstShortfall
				for _, spend := range withdrawals[elapsed+1:] {
					s.UnfundedSpending += spend
				}
			}
			if !finite(s.UnfundedSpending) {
				return nil, fmt.Errorf("historical window at month %d produced an unfunded spending amount outside the supported numeric range", start+1)
			}
		}
		hardest := result.HardestWindow
		isHardest := i == 0 || elapsed < hardest.MonthsFunded || (elapsed == hardest.MonthsFunded && (s.UnfundedSpending > hardest.UnfundedSpending || ending < hardest.EndingReserve))
		if isHardest || !h.summaryOnly {
			begin, end := first.AddDate(0, start, 0), first.AddDate(0, start+months-1, 0)
			s.StartMonth, s.EndMonth = begin.Format("2006-01"), end.Format("2006-01")
			s.StartYear, s.EndYear = begin.Year(), end.Year()
			if !survived {
				s.FirstUnfundedMonth = first.AddDate(0, start+elapsed, 0).Format("2006-01")
			}
			if isHardest {
				result.HardestWindow = s
			}
		}
		if survived {
			result.SuccessfulScenarios++
		}
		if !h.summaryOnly {
			result.Scenarios[i] = s
		}
		years[i] = s.YearsLasted
	}
	sort.Float64s(years)
	for _, y := range years {
		result.AverageYearsLasted += y
	}
	result.AverageYearsLasted /= float64(count)
	result.FailureRate = float64(count-result.SuccessfulScenarios) / float64(count) * 100
	result.MedianYearsLasted = (years[(count-1)/2] + years[count/2]) / 2
	result.WorstCaseYears = years[0]
	result.BestCaseYears = years[count-1]
	result.Confidence95Years = years[int(float64(count)*0.05)]
	result.Confidence99Years = years[int(float64(count)*0.01)]
	if input.Options.IncludeMaxSafeSpending {
		result.SafeSpendingFundingShare = share
		v := safeSpendingContext(ctx, factors, input.RetirementBalance, months, windows, share)
		result.MaximumSafeAnnualSpending = &v
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// BacktestJSON validates the requested window sample before running the simulation.
func (h History) BacktestJSON(input BacktestInput) (any, error) {
	return h.BacktestJSONContext(context.Background(), input)
}

// BacktestJSONContext permits cancellation while simulating historical windows.
func (h History) BacktestJSONContext(ctx context.Context, input BacktestInput) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r, err := h.backtest(ctx, input)
	if err != nil {
		return nil, err
	}
	return r, nil
}
