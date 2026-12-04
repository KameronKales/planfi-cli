package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

// BacktestRequest tests historical retirement spending windows using exact USD
// inputs and either bundled or caller-supplied monthly real returns.
type BacktestRequest struct {
	RetirementBalance    USD                   `json:"retirementBalance"`
	AnnualSpending       USD                   `json:"annualSpending"`
	CurrentAge           float64               `json:"currentAge"`
	LifeExpectancy       *float64              `json:"lifeExpectancy,omitempty"`
	EquityAllocation     *float64              `json:"equityAllocation,omitempty"`
	CashFraction         float64               `json:"cashFraction,omitempty"`
	CashAnnualRealReturn float64               `json:"cashAnnualRealReturn,omitempty"`
	AnnualFee            float64               `json:"annualFee,omitempty"`
	History              *MonthlyReturnHistory `json:"history,omitempty"`
}

func (q *BacktestRequest) UnmarshalJSON(raw []byte) error {
	type wire BacktestRequest
	return contractjson.Object(raw, (*wire)(q))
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

// BacktestSummary reports historical spending outcomes across all complete
// chronological windows in typed USD.
type BacktestSummary struct {
	RequestedMonths     int            `json:"requestedMonths"`
	TotalScenarios      int            `json:"totalScenarios"`
	SuccessfulScenarios int            `json:"successfulScenarios"`
	FailureRate         float64        `json:"failureRate"`
	AverageYearsLasted  float64        `json:"averageYearsLasted"`
	MedianYearsLasted   float64        `json:"medianYearsLasted"`
	WorstCaseYears      float64        `json:"worstCaseYears"`
	BestCaseYears       float64        `json:"bestCaseYears"`
	WorstMarketDrawdown float64        `json:"worstMarketDrawdown"`
	HardestWindow       BacktestWindow `json:"hardestWindow"`
}

// Backtest runs historical retirement spending windows against bundled or
// supplied real monthly returns, returning exact cent-rounded USD balances.
func Backtest(ctx context.Context, q BacktestRequest) (BacktestSummary, error) {
	var empty BacktestSummary
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if q.RetirementBalance.Cents() < 0 {
		return empty, contractjson.At("retirementBalance", errors.New("retirement balance must be non-negative"))
	}
	if q.AnnualSpending.Cents() < 0 {
		return empty, contractjson.At("annualSpending", errors.New("annual spending must be non-negative"))
	}
	if math.IsNaN(q.CurrentAge) || math.IsInf(q.CurrentAge, 0) || q.CurrentAge < 0 || q.CurrentAge > 120 {
		return empty, contractjson.At("currentAge", errors.New("supply an age between 0 and 120"))
	}
	if q.LifeExpectancy != nil && (math.IsNaN(*q.LifeExpectancy) || math.IsInf(*q.LifeExpectancy, 0) || *q.LifeExpectancy <= q.CurrentAge || *q.LifeExpectancy > 130) {
		return empty, contractjson.At("lifeExpectancy", errors.New("lifeExpectancy must exceed currentAge and be at most 130"))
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
	var history engine.History
	if q.History != nil {
		needsBonds := q.EquityAllocation != nil && *q.EquityAllocation < 1 && q.CashFraction < 1
		h, _, err := samplingHistory(q.History, needsBonds)
		if err != nil {
			return empty, contractjson.At("history", err)
		}
		history = engine.History{
			YearlyDates:    []string{h.FirstMonth + "-01"},
			MonthlyReturns: h.EquityReturns,
			BondReturns:    h.BondReturns,
		}
	} else {
		var err error
		history, err = invest.BundledHistory()
		if err != nil {
			return empty, err
		}
	}
	res := history.Backtest(engine.BacktestInput{
		RetirementBalance: float64(q.RetirementBalance.Cents()) / 100.0,
		AnnualSpending:    float64(q.AnnualSpending.Cents()) / 100.0,
		CurrentAge:        q.CurrentAge,
		LifeExpectancy:    q.LifeExpectancy,
		Options: engine.BacktestOptions{
			EquityAllocation:     q.EquityAllocation,
			CashFraction:         q.CashFraction,
			CashAnnualRealReturn: q.CashAnnualRealReturn,
			AnnualFee:            q.AnnualFee,
		},
	})
	if res == nil || res.TotalScenarios == 0 {
		return empty, contractjson.Invalid(errors.New("backtest history does not contain at least one complete window for the requested horizon"))
	}
	shortfall, err := projectedUSD(res.HardestWindow.FirstWithdrawalShortfall)
	if err != nil {
		return empty, err
	}
	unfunded, err := projectedUSD(res.HardestWindow.UnfundedSpending)
	if err != nil {
		return empty, err
	}
	reserve, err := projectedUSD(res.HardestWindow.EndingReserve)
	if err != nil {
		return empty, err
	}
	var finalBal Balance
	if res.HardestWindow.FinalBalance != nil {
		fb, err := projectedUSD(*res.HardestWindow.FinalBalance)
		if err != nil {
			return empty, err
		}
		finalBal = KnownBalance(fb)
	}
	return BacktestSummary{
		RequestedMonths:     res.RequestedMonths,
		TotalScenarios:      res.TotalScenarios,
		SuccessfulScenarios: res.SuccessfulScenarios,
		FailureRate:         res.FailureRate,
		AverageYearsLasted:  res.AverageYearsLasted,
		MedianYearsLasted:   res.MedianYearsLasted,
		WorstCaseYears:      res.WorstCaseYears,
		BestCaseYears:       res.BestCaseYears,
		WorstMarketDrawdown: res.WorstMarketDrawdown,
		HardestWindow: BacktestWindow{
			StartMonth:               res.HardestWindow.StartMonth,
			EndMonth:                 res.HardestWindow.EndMonth,
			FirstUnfundedMonth:       res.HardestWindow.FirstUnfundedMonth,
			MonthsFunded:             res.HardestWindow.MonthsFunded,
			YearsLasted:              res.HardestWindow.YearsLasted,
			Success:                  res.HardestWindow.Success,
			MaxMarketDrawdown:        res.HardestWindow.MaxMarketDrawdown,
			FirstWithdrawalShortfall: shortfall,
			UnfundedSpending:         unfunded,
			EndingReserve:            reserve,
			FinalBalance:             finalBal,
		},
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
