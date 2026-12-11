package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/validation"
	"github.com/KameronKales/planfi-cli/quotes"
)

// BacktestRequest tests historical retirement spending windows using exact USD
// inputs and either bundled or caller-supplied monthly real returns. Supply
// either constant spending (annualSpending and currentAge, with optional
// lifeExpectancy defaulting to 90) or a dated monthly withdrawal schedule
// (withdrawals, whose length defines the horizon in months).
type BacktestRequest struct {
	RetirementBalance        USD                   `json:"retirementBalance"`
	AnnualSpending           USD                   `json:"annualSpending,omitempty"`
	CurrentAge               float64               `json:"currentAge,omitempty"`           // allow-float64: retirement starting age in years for constant-spending mode (pre-existing wire field)
	LifeExpectancy           *float64              `json:"lifeExpectancy,omitempty"`       // allow-float64: horizon ending age in years (pre-existing wire field)
	EquityAllocation         *float64              `json:"equityAllocation,omitempty"`     // allow-float64: invested equity allocation fraction in [0, 1] (pre-existing wire field)
	CashFraction             float64               `json:"cashFraction,omitempty"`         // allow-float64: cash allocation fraction in [0, 1] (pre-existing wire field)
	CashAnnualRealReturn     float64               `json:"cashAnnualRealReturn,omitempty"` // allow-float64: annual real return fraction on cash in [-1, 1] (pre-existing wire field)
	AnnualFee                float64               `json:"annualFee,omitempty"`            // allow-float64: annual portfolio fee fraction in [0, 1] (pre-existing wire field)
	History                  *MonthlyReturnHistory `json:"history,omitempty"`
	IncludeMaxSafeSpending   bool                  `json:"includeMaxSafeSpending,omitempty"`
	SafeSpendingFundingShare *float64              `json:"safeSpendingFundingShare,omitempty"` // allow-float64: target funded-window share in (0, 1] for the safe-spending solver
	IncludeWindows           bool                  `json:"includeWindows,omitempty"`
	Withdrawals              []USD                 `json:"withdrawals,omitempty"`
}

func (q *BacktestRequest) UnmarshalJSON(raw []byte) error {
	type wire struct {
		RetirementBalance        USD                   `json:"retirementBalance"`
		AnnualSpending           *USD                  `json:"annualSpending,omitempty"`
		CurrentAge               *float64              `json:"currentAge,omitempty"`           // allow-float64: retirement starting age in years for constant-spending mode
		LifeExpectancy           *float64              `json:"lifeExpectancy,omitempty"`       // allow-float64: horizon ending age in years for constant-spending mode
		EquityAllocation         *float64              `json:"equityAllocation,omitempty"`     // allow-float64: invested equity allocation fraction in [0, 1]
		CashFraction             float64               `json:"cashFraction,omitempty"`         // allow-float64: cash allocation fraction in [0, 1]
		CashAnnualRealReturn     float64               `json:"cashAnnualRealReturn,omitempty"` // allow-float64: annual real return fraction on cash in [-1, 1]
		AnnualFee                float64               `json:"annualFee,omitempty"`            // allow-float64: annual portfolio fee fraction in [0, 1]
		History                  *MonthlyReturnHistory `json:"history,omitempty"`
		IncludeMaxSafeSpending   bool                  `json:"includeMaxSafeSpending,omitempty"`
		SafeSpendingFundingShare *float64              `json:"safeSpendingFundingShare,omitempty"` // allow-float64: target funded-window share in (0, 1] for the safe-spending solver
		IncludeWindows           bool                  `json:"includeWindows,omitempty"`
		Withdrawals              []USD                 `json:"withdrawals,omitempty"`
	}
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	if w.Withdrawals != nil {
		if len(w.Withdrawals) == 0 {
			return contractjson.At("withdrawals", errors.New("supply at least one monthly withdrawal"))
		}
		if w.AnnualSpending != nil {
			return contractjson.At("annualSpending", errors.New("annualSpending cannot be combined with withdrawals"))
		}
		if w.CurrentAge != nil {
			return contractjson.At("currentAge", errors.New("currentAge cannot be combined with withdrawals"))
		}
		if w.LifeExpectancy != nil {
			return contractjson.At("lifeExpectancy", errors.New("lifeExpectancy cannot be combined with withdrawals"))
		}
	} else {
		if w.AnnualSpending == nil {
			return contractjson.At("annualSpending", errors.New(`missing required field "annualSpending"`))
		}
		if w.CurrentAge == nil {
			return contractjson.At("currentAge", errors.New(`missing required field "currentAge"`))
		}
	}
	*q = BacktestRequest{
		RetirementBalance:        w.RetirementBalance,
		LifeExpectancy:           w.LifeExpectancy,
		EquityAllocation:         w.EquityAllocation,
		CashFraction:             w.CashFraction,
		CashAnnualRealReturn:     w.CashAnnualRealReturn,
		AnnualFee:                w.AnnualFee,
		History:                  w.History,
		IncludeMaxSafeSpending:   w.IncludeMaxSafeSpending,
		SafeSpendingFundingShare: w.SafeSpendingFundingShare,
		IncludeWindows:           w.IncludeWindows,
		Withdrawals:              w.Withdrawals,
	}
	if w.AnnualSpending != nil {
		q.AnnualSpending = *w.AnnualSpending
	}
	if w.CurrentAge != nil {
		q.CurrentAge = *w.CurrentAge
	}
	return nil
}

// BacktestWindow summarizes one complete historical window in typed USD.
type BacktestWindow struct {
	StartMonth               string  `json:"startMonth"`
	EndMonth                 string  `json:"endMonth"`
	FirstUnfundedMonth       string  `json:"firstUnfundedMonth,omitempty"`
	MonthsFunded             int     `json:"monthsFunded"`
	YearsLasted              float64 `json:"yearsLasted"`
	Success                  bool    `json:"success"`
	MaxMarketDrawdown        float64 `json:"maxMarketDrawdown"`
	FirstWithdrawalShortfall USD     `json:"firstWithdrawalShortfall"`
	UnfundedSpending         USD     `json:"unfundedSpending"`
	EndingReserve            USD     `json:"endingReserve"`
	FinalBalance             Balance `json:"finalBalance"`
}

// BacktestCohortPercentiles reports deterministic nearest-rank percentiles of
// ending reserves in typed USD across all evaluated historical windows.
type BacktestCohortPercentiles struct {
	P10 USD `json:"p10"`
	P25 USD `json:"p25"`
	P50 USD `json:"p50"`
	P75 USD `json:"p75"`
	P90 USD `json:"p90"`
}

// BacktestSummary reports historical spending outcomes across all complete
// chronological windows in typed USD.
type BacktestSummary struct {
	RequestedMonths           int                       `json:"requestedMonths"`
	TotalScenarios            int                       `json:"totalScenarios"`
	SuccessfulScenarios       int                       `json:"successfulScenarios"`
	SurvivalRate              float64                   `json:"survivalRate"`                       // allow-float64: percentage (0-100) of historical windows funded, symmetric with FailureRate
	FailureRate               float64                   `json:"failureRate"`                        // allow-float64: percentage (0-100) of historical windows unfunded (pre-existing wire field)
	AverageYearsLasted        float64                   `json:"averageYearsLasted"`                 // allow-float64: mean funded duration in years across historical windows (pre-existing wire field)
	MedianYearsLasted         float64                   `json:"medianYearsLasted"`                  // allow-float64: median funded duration in years across historical windows (pre-existing wire field)
	WorstCaseYears            float64                   `json:"worstCaseYears"`                     // allow-float64: minimum funded duration in years across historical windows (pre-existing wire field)
	BestCaseYears             float64                   `json:"bestCaseYears"`                      // allow-float64: maximum funded duration in years across historical windows (pre-existing wire field)
	Confidence95Years         float64                   `json:"confidence95Years"`                  // allow-float64: lower-tail historical funded duration in years at rank floor(0.05*count)
	Confidence99Years         float64                   `json:"confidence99Years"`                  // allow-float64: lower-tail historical funded duration in years at rank floor(0.01*count)
	WorstMarketDrawdown       float64                   `json:"worstMarketDrawdown"`                // allow-float64: worst peak-to-trough market drawdown fraction in [0, 1] (pre-existing wire field)
	SafeSpendingFundingShare  float64                   `json:"safeSpendingFundingShare,omitempty"` // allow-float64: applied funded-window share in (0, 1] when includeMaxSafeSpending is true
	MaximumSafeAnnualSpending *USD                      `json:"maximumSafeAnnualSpending,omitempty"`
	CohortPercentiles         BacktestCohortPercentiles `json:"cohortPercentiles"`
	History                   SampledHistory            `json:"history"`
	HardestWindow             BacktestWindow            `json:"hardestWindow"`
	Windows                   []BacktestWindow          `json:"windows,omitempty"`
}

func convertBacktestWindow(s engine.Scenario) (BacktestWindow, error) {
	shortfall, err := projectedUSD(s.FirstWithdrawalShortfall)
	if err != nil {
		return BacktestWindow{}, fmt.Errorf("firstWithdrawalShortfall: %w", err)
	}
	unfunded, err := projectedUSD(s.UnfundedSpending)
	if err != nil {
		return BacktestWindow{}, fmt.Errorf("unfundedSpending: %w", err)
	}
	reserve, err := projectedUSD(s.EndingReserve)
	if err != nil {
		return BacktestWindow{}, fmt.Errorf("endingReserve: %w", err)
	}
	var finalBal Balance
	if s.FinalBalance != nil {
		fb, err := projectedUSD(*s.FinalBalance)
		if err != nil {
			return BacktestWindow{}, fmt.Errorf("finalBalance: %w", err)
		}
		finalBal = KnownBalance(fb)
	}
	return BacktestWindow{
		StartMonth:               s.StartMonth,
		EndMonth:                 s.EndMonth,
		FirstUnfundedMonth:       s.FirstUnfundedMonth,
		MonthsFunded:             s.MonthsFunded,
		YearsLasted:              s.YearsLasted,
		Success:                  s.Success,
		MaxMarketDrawdown:        s.MaxMarketDrawdown,
		FirstWithdrawalShortfall: shortfall,
		UnfundedSpending:         unfunded,
		EndingReserve:            reserve,
		FinalBalance:             finalBal,
	}, nil
}

// Backtest runs historical retirement spending windows against bundled or
// supplied real monthly returns, returning exact cent-rounded USD balances.
func Backtest(ctx context.Context, q BacktestRequest) (BacktestSummary, error) {
	var empty BacktestSummary
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	balance, err := pathInputDollars(q.RetirementBalance)
	if err != nil {
		return empty, contractjson.At("retirementBalance", err)
	}
	if q.EquityAllocation != nil && (math.IsNaN(*q.EquityAllocation) || math.IsInf(*q.EquityAllocation, 0) || *q.EquityAllocation < 0 || *q.EquityAllocation > 1) {
		return empty, contractjson.At("equityAllocation", errors.New("equityAllocation must be between 0 and 1"))
	}
	if math.IsNaN(q.CashFraction) || math.IsInf(q.CashFraction, 0) || q.CashFraction < 0 || q.CashFraction > 1 {
		return empty, contractjson.At("cashFraction", errors.New("cashFraction must be between 0 and 1"))
	}
	if math.IsNaN(q.CashAnnualRealReturn) || math.IsInf(q.CashAnnualRealReturn, 0) || q.CashAnnualRealReturn < -1 || q.CashAnnualRealReturn > 1 {
		return empty, contractjson.At("cashAnnualRealReturn", errors.New("cashAnnualRealReturn must be between -1 and 1"))
	}
	if math.IsNaN(q.AnnualFee) || math.IsInf(q.AnnualFee, 0) || q.AnnualFee < 0 || q.AnnualFee > 1 {
		return empty, contractjson.At("annualFee", errors.New("annualFee must be between 0 and 1"))
	}
	if q.SafeSpendingFundingShare != nil && (math.IsNaN(*q.SafeSpendingFundingShare) || math.IsInf(*q.SafeSpendingFundingShare, 0) || *q.SafeSpendingFundingShare <= 0 || *q.SafeSpendingFundingShare > 1) {
		return empty, contractjson.At("safeSpendingFundingShare", errors.New("safeSpendingFundingShare must be greater than 0 and at most 1"))
	}

	var (
		annualSpending float64
		withdrawals    []float64
	)
	if q.Withdrawals != nil {
		if len(q.Withdrawals) == 0 {
			return empty, contractjson.At("withdrawals", errors.New("supply at least one monthly withdrawal"))
		}
		if q.AnnualSpending.Cents() != 0 {
			return empty, contractjson.At("annualSpending", errors.New("annualSpending cannot be combined with withdrawals"))
		}
		if q.CurrentAge != 0 {
			return empty, contractjson.At("currentAge", errors.New("currentAge cannot be combined with withdrawals"))
		}
		if q.LifeExpectancy != nil {
			return empty, contractjson.At("lifeExpectancy", errors.New("lifeExpectancy cannot be combined with withdrawals"))
		}
		if q.IncludeMaxSafeSpending {
			return empty, contractjson.At("includeMaxSafeSpending", errors.New("constant safe spending does not apply to a dated withdrawal schedule"))
		}
		if q.SafeSpendingFundingShare != nil {
			return empty, contractjson.At("safeSpendingFundingShare", errors.New("constant safe spending does not apply to a dated withdrawal schedule"))
		}
		withdrawals = make([]float64, len(q.Withdrawals))
		for i, w := range q.Withdrawals {
			withdrawals[i], err = pathInputDollars(w)
			if err != nil {
				return empty, contractjson.At("withdrawals", contractjson.At(fmt.Sprint(i), err))
			}
		}
	} else {
		annualSpending, err = pathInputDollars(q.AnnualSpending)
		if err != nil {
			return empty, contractjson.At("annualSpending", err)
		}
		if math.IsNaN(q.CurrentAge) || math.IsInf(q.CurrentAge, 0) || q.CurrentAge < 0 || q.CurrentAge > 120 {
			return empty, contractjson.At("currentAge", errors.New("supply an age between 0 and 120"))
		}
		if q.LifeExpectancy != nil {
			if math.IsNaN(*q.LifeExpectancy) || math.IsInf(*q.LifeExpectancy, 0) || *q.LifeExpectancy <= q.CurrentAge || *q.LifeExpectancy > 130 {
				return empty, contractjson.At("lifeExpectancy", errors.New("lifeExpectancy must exceed currentAge and be at most 130"))
			}
		} else if q.CurrentAge >= 90 {
			return empty, contractjson.At("lifeExpectancy", errors.New("supply lifeExpectancy greater than currentAge when currentAge is 90 or above"))
		}
	}

	needsBonds := q.EquityAllocation != nil && *q.EquityAllocation < 1 && q.CashFraction < 1
	h, dates, err := samplingHistory(q.History, needsBonds)
	if err != nil {
		if q.History != nil {
			return empty, contractjson.At("history", err)
		}
		return empty, err
	}
	fingerprint := (SpendingReturnPath{EquityReturns: h.EquityReturns, BondReturns: h.BondReturns}).sequenceKey()
	historyInfo := SampledHistory{
		Source:        h.Source,
		FirstMonth:    dates[0],
		LastMonth:     dates[len(dates)-1],
		Months:        len(dates),
		ReturnsSHA256: fmt.Sprintf("%x", fingerprint),
	}
	history := engine.History{
		YearlyDates:    []string{h.FirstMonth + "-01"},
		MonthlyReturns: h.EquityReturns,
		BondReturns:    h.BondReturns,
	}
	opts := engine.BacktestOptions{
		EquityAllocation:         q.EquityAllocation,
		CashFraction:             q.CashFraction,
		CashAnnualRealReturn:     q.CashAnnualRealReturn,
		AnnualFee:                q.AnnualFee,
		IncludeMaxSafeSpending:   q.IncludeMaxSafeSpending,
		SafeSpendingFundingShare: q.SafeSpendingFundingShare,
	}

	var res *engine.BacktestResult
	if withdrawals != nil {
		res, err = history.ReplayWithdrawalSchedule(ctx, balance, withdrawals, opts)
	} else {
		var raw any
		raw, err = history.BacktestJSONContext(ctx, engine.BacktestInput{
			RetirementBalance: balance,
			AnnualSpending:    annualSpending,
			CurrentAge:        q.CurrentAge,
			LifeExpectancy:    q.LifeExpectancy,
			Options:           opts,
		})
		if err == nil {
			res, _ = raw.(*engine.BacktestResult)
		}
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return empty, err
		}
		var marketErr *quotes.MarketDataError
		if errors.As(err, &marketErr) {
			return empty, contractjson.At("history", err)
		}
		if q.History != nil && strings.Contains(err.Error(), "market history must cover the full retirement period") {
			return empty, contractjson.At("history", err)
		}
		return empty, contractjson.Invalid(err)
	}
	if res == nil || res.TotalScenarios == 0 || len(res.Scenarios) == 0 {
		return empty, contractjson.Invalid(errors.New("backtest history does not contain at least one complete window for the requested horizon"))
	}

	hardest, err := convertBacktestWindow(res.HardestWindow)
	if err != nil {
		return empty, contractjson.Invalid(fmt.Errorf("hardestWindow: %w", err))
	}

	endingCents := make([]int64, len(res.Scenarios))
	var windows []BacktestWindow
	if q.IncludeWindows {
		windows = make([]BacktestWindow, len(res.Scenarios))
	}
	for i, s := range res.Scenarios {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		if q.IncludeWindows {
			w, err := convertBacktestWindow(s)
			if err != nil {
				return empty, contractjson.Invalid(fmt.Errorf("windows[%d]: %w", i, err))
			}
			windows[i] = w
			endingCents[i] = w.EndingReserve.Cents()
		} else {
			reserve, err := projectedUSD(s.EndingReserve)
			if err != nil {
				return empty, contractjson.Invalid(fmt.Errorf("window %d endingReserve: %w", i+1, err))
			}
			endingCents[i] = reserve.Cents()
		}
	}
	slices.Sort(endingCents)
	n := len(endingCents)
	percentiles := BacktestCohortPercentiles{
		P10: USDFromCents(endingCents[nearestRankIndex(n, 10)]),
		P25: USDFromCents(endingCents[nearestRankIndex(n, 25)]),
		P50: USDFromCents(endingCents[nearestRankIndex(n, 50)]),
		P75: USDFromCents(endingCents[nearestRankIndex(n, 75)]),
		P90: USDFromCents(endingCents[nearestRankIndex(n, 90)]),
	}

	var maxSafe *USD
	if res.MaximumSafeAnnualSpending != nil {
		v, err := projectedUSD(*res.MaximumSafeAnnualSpending)
		if err != nil {
			return empty, contractjson.Invalid(fmt.Errorf("maximumSafeAnnualSpending: %w", err))
		}
		maxSafe = &v
	}

	return BacktestSummary{
		RequestedMonths:           res.RequestedMonths,
		TotalScenarios:            res.TotalScenarios,
		SuccessfulScenarios:       res.SuccessfulScenarios,
		SurvivalRate:              float64(res.SuccessfulScenarios) / float64(res.TotalScenarios) * 100,
		FailureRate:               res.FailureRate,
		AverageYearsLasted:        res.AverageYearsLasted,
		MedianYearsLasted:         res.MedianYearsLasted,
		WorstCaseYears:            res.WorstCaseYears,
		BestCaseYears:             res.BestCaseYears,
		Confidence95Years:         res.Confidence95Years,
		Confidence99Years:         res.Confidence99Years,
		WorstMarketDrawdown:       res.WorstMarketDrawdown,
		SafeSpendingFundingShare:  res.SafeSpendingFundingShare,
		MaximumSafeAnnualSpending: maxSafe,
		CohortPercentiles:         percentiles,
		History:                   historyInfo,
		HardestWindow:             hardest,
		Windows:                   windows,
	}, nil
}

// CalculateRequest invokes one named specialist calculator with its JSON input object.
type CalculateRequest struct {
	Calculator string          `json:"calculator"`
	Input      json.RawMessage `json:"input"`
}

func (q *CalculateRequest) UnmarshalJSON(raw []byte) error {
	type wire CalculateRequest
	return contractjson.Object(raw, (*wire)(q))
}

// CalculateResult carries the calculator name and its structured JSON result.
type CalculateResult struct {
	Calculator string          `json:"calculator"`
	Output     json.RawMessage `json:"output"`
}

// Calculate validates and executes a named PlanFi specialist calculator offline
// using the bundled reference datasets and tax rules.
func Calculate(ctx context.Context, q CalculateRequest) (CalculateResult, error) {
	var empty CalculateResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	name := strings.TrimSpace(q.Calculator)
	if !validation.IsCalculator(name) {
		return empty, contractjson.At("calculator", fmt.Errorf("unknown calculator %q; run planfi invest calculators", q.Calculator))
	}
	if len(q.Input) == 0 {
		return empty, contractjson.At("input", errors.New("supply a JSON input object for the calculator"))
	}
	history, err := invest.BundledHistory()
	if err != nil {
		return empty, err
	}
	out, err := history.Calculate(name, q.Input)
	if err != nil {
		return empty, contractjson.At("input", contractjson.Invalid(err))
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return empty, err
	}
	return CalculateResult{Calculator: name, Output: raw}, nil
}
