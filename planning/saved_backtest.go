package planning

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
)

// SavedBacktestRequest runs rolling historical retirement backtesting against a
// saved household scenario, using its effective linked Budget cash, optional
// selected investment accounts, saved quotes, and stored return history (or the
// bundled Shiller dataset when no custom history is stored).
type SavedBacktestRequest struct {
	Scenario              string                 `json:"scenario"`
	AccountIDs            []string               `json:"accountIds,omitempty"`
	ExpectedRevisions     map[string]Revision    `json:"expectedRevisions,omitempty"`
	ExpectedSourceVersion *ForecastSourceVersion `json:"expectedSourceVersion,omitempty"`
	Months                int                    `json:"months"`
	WithdrawalMode        string                 `json:"withdrawalMode,omitempty"`
	AnnualSpending        *USD                   `json:"annualSpending,omitempty"`
	EquityAllocation      *float64               `json:"equityAllocation,omitempty"`     // allow-float64: portfolio equity allocation fraction in [0, 1]
	CashFraction          float64                `json:"cashFraction,omitempty"`         // allow-float64: cash allocation fraction in [0, 1]
	CashAnnualRealReturn  float64                `json:"cashAnnualRealReturn,omitempty"` // allow-float64: annual real cash return fraction in [-1, 1]
	AnnualFee             float64                `json:"annualFee,omitempty"`            // allow-float64: annual portfolio fee fraction in [0, 1]
}

func (q *SavedBacktestRequest) UnmarshalJSON(raw []byte) error {
	type wire struct {
		Scenario              string                 `json:"scenario"`
		AccountIDs            []string               `json:"accountIds,omitempty"`
		ExpectedRevisions     map[string]Revision    `json:"expectedRevisions,omitempty"`
		ExpectedSourceVersion *ForecastSourceVersion `json:"expectedSourceVersion,omitempty"`
		Months                int                    `json:"months"`
		WithdrawalMode        *string                `json:"withdrawalMode,omitempty"`
		AnnualSpending        *USD                   `json:"annualSpending,omitempty"`
		EquityAllocation      *float64               `json:"equityAllocation,omitempty"`     // allow-float64: portfolio equity allocation fraction in [0, 1]
		CashFraction          float64                `json:"cashFraction,omitempty"`         // allow-float64: cash allocation fraction in [0, 1]
		CashAnnualRealReturn  float64                `json:"cashAnnualRealReturn,omitempty"` // allow-float64: annual real cash return fraction in [-1, 1]
		AnnualFee             float64                `json:"annualFee,omitempty"`            // allow-float64: annual portfolio fee fraction in [0, 1]
	}
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	mode := ""
	if w.WithdrawalMode != nil {
		if strings.TrimSpace(*w.WithdrawalMode) == "" {
			return contractjson.At("withdrawalMode", errors.New("withdrawalMode must be constant or scenario_net"))
		}
		mode = *w.WithdrawalMode
	}
	*q = SavedBacktestRequest{
		Scenario:              w.Scenario,
		AccountIDs:            w.AccountIDs,
		ExpectedRevisions:     w.ExpectedRevisions,
		ExpectedSourceVersion: w.ExpectedSourceVersion,
		Months:                w.Months,
		WithdrawalMode:        mode,
		AnnualSpending:        w.AnnualSpending,
		EquityAllocation:      w.EquityAllocation,
		CashFraction:          w.CashFraction,
		CashAnnualRealReturn:  w.CashAnnualRealReturn,
		AnnualFee:             w.AnnualFee,
	}
	return nil
}

// SavedBacktestResult pairs the resolved household scenario inputs and
// provenance with the rolling historical backtest summary.
type SavedBacktestResult struct {
	Scenario         string                    `json:"scenario"`
	ScenarioRevision Revision                  `json:"scenarioRevision"`
	CashSource       string                    `json:"cashSource"`
	Sources          []InventoryForecastSource `json:"sources,omitempty"`
	SourceVersion    *ForecastSourceVersion    `json:"sourceVersion,omitempty"`
	HistorySource    string                    `json:"historySource"`
	QuoteCount       int                       `json:"quoteCount"`
	StartingBalance  USD                       `json:"startingBalance"`
	WithdrawalMode   string                    `json:"withdrawalMode"`
	AnnualSpending   *USD                      `json:"annualSpending,omitempty"`
	Withdrawals      []USD                     `json:"withdrawals,omitempty"`
	Months           int                       `json:"months"`
	Backtest         BacktestSummary           `json:"backtest"`
}

// Backtest resolves a saved scenario's opening liquid net worth (including
// optional selected investment accounts, linked Budget cash, and saved quotes),
// withdrawal schedule (constant or scenario_net), and stored household return
// history (falling back to the bundled Shiller series), then runs a rolling
// historical backtest deterministically.
func (h *Household) Backtest(ctx context.Context, q SavedBacktestRequest) (SavedBacktestResult, error) {
	var empty SavedBacktestResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := validScenarioID(q.Scenario); err != nil {
		return empty, contractjson.At("scenario", err)
	}
	if err := validateMonths(q.Months); err != nil {
		return empty, err
	}
	mode := q.WithdrawalMode
	if mode == "" {
		mode = "constant"
	}
	switch mode {
	case "constant":
		if q.AnnualSpending != nil && q.AnnualSpending.Cents() <= 0 {
			return empty, contractjson.At("annualSpending", errors.New("annual spending must be positive"))
		}
	case "scenario_net":
		if q.AnnualSpending != nil {
			return empty, contractjson.At("annualSpending", errors.New("annualSpending cannot be supplied when withdrawalMode is scenario_net"))
		}
	default:
		return empty, contractjson.At("withdrawalMode", errors.New("withdrawalMode must be constant or scenario_net"))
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

	projectMonths := 1
	if mode == "scenario_net" {
		projectMonths = q.Months
	}

	var (
		evidence      invest.MarketEvidence
		inputs        invest.ForecastInputs
		sources       []InventoryForecastSource
		sourceVersion *ForecastSourceVersion
		err           error
	)
	if len(q.AccountIDs) > 0 || len(q.ExpectedRevisions) > 0 || q.ExpectedSourceVersion != nil {
		legacyExpected, convErr := expectedRevisionsToInt64(q.ExpectedRevisions)
		if convErr != nil {
			return empty, convErr
		}
		var invResult InventoryForecastResult
		inputs, invResult, err = h.inventoryInputs(ctx, InventoryForecastRequest{
			Scenario:              q.Scenario,
			AccountIDs:            q.AccountIDs,
			ExpectedRevisions:     legacyExpected,
			ExpectedSourceVersion: q.ExpectedSourceVersion,
			Months:                projectMonths,
		}, &evidence)
		if err != nil {
			return empty, err
		}
		sources = invResult.Sources
		sv := invResult.SourceVersion
		sourceVersion = &sv
	} else {
		inputs, err = h.forecastInputs(ctx, q.Scenario, projectMonths, &evidence)
		if err != nil {
			return empty, err
		}
	}

	var netSchedule []USD
	var observe func(forecastReportRow) error
	if mode == "scenario_net" {
		netSchedule = make([]USD, 0, projectMonths+1)
		observe = func(row forecastReportRow) error {
			var reqSpend, ongoing, share float64
			if v := row.Numeric["requiredRetirementSpending"]; v != nil {
				reqSpend = *v
			}
			if v := row.Numeric["annualRetirementIncome"]; v != nil {
				ongoing = *v
			}
			if v := row.Numeric["retirementSpendingShare"]; v != nil {
				share = *v
			}
			net := max(0.0, reqSpend-(ongoing*share/12.0))
			u, err := projectedUSD(net)
			if err != nil {
				return err
			}
			netSchedule = append(netSchedule, u)
			return nil
		}
	}

	rows, err := projectMonthly(ctx, inputs.Scenario.Input, projectMonths, inputs.History, observe)
	if err != nil {
		return empty, err
	}
	if len(rows) == 0 {
		return empty, errors.New("scenario returned no opening balance")
	}
	starting := rows[0].LiquidNetWorth
	if starting.Cents() < 0 {
		return empty, contractjson.At("scenario", errors.New("scenario opening liquid net worth must be non-negative"))
	}

	var (
		annualSpend          USD
		resultAnnualSpending *USD
		resultWithdrawals    []USD
	)
	if mode == "constant" {
		if q.AnnualSpending != nil {
			annualSpend = *q.AnnualSpending
		} else {
			plan, err := decodeStoredPlan(inputs.Scenario.Input)
			if err != nil {
				return empty, err
			}
			if plan.DesiredAnnualSpend == nil || plan.DesiredAnnualSpend.Cents() <= 0 {
				return empty, contractjson.At("annualSpending", errors.New("supply positive annualSpending or configure positive desiredAnnualSpend on the scenario"))
			}
			annualSpend = *plan.DesiredAnnualSpend
		}
		spendCopy := annualSpend
		resultAnnualSpending = &spendCopy
	} else {
		if len(netSchedule) < q.Months+1 {
			return empty, errors.New("scenario projection returned fewer rows than requested months")
		}
		withdrawals := make([]USD, q.Months)
		hasPositive := false
		for i := 0; i < q.Months; i++ {
			w := netSchedule[i+1]
			if w.Cents() > 0 {
				hasPositive = true
			}
			withdrawals[i] = w
		}
		if !hasPositive {
			return empty, contractjson.At("withdrawalMode", errors.New("scenario_net produced no positive retirement withdrawals over the requested horizon"))
		}
		resultWithdrawals = withdrawals
	}

	var history *MonthlyReturnHistory
	if len(inputs.History.YearlyDates) > 0 && len(inputs.History.MonthlyReturns) > 0 {
		if firstMonth, ok := parseHistoryFirstMonth(inputs.History.YearlyDates[0]); ok {
			source := strings.TrimSpace(evidence.HistorySource)
			if source == "" {
				source = "PlanFi household return history"
			}
			history = &MonthlyReturnHistory{
				Source:        source,
				FirstMonth:    firstMonth,
				EquityReturns: inputs.History.MonthlyReturns,
				BondReturns:   inputs.History.BondReturns,
			}
		}
	}

	var summary BacktestSummary
	if mode == "constant" {
		years := float64(q.Months) / 12.0
		summary, err = Backtest(ctx, BacktestRequest{
			RetirementBalance:    starting,
			AnnualSpending:       annualSpend,
			CurrentAge:           0,
			LifeExpectancy:       &years,
			EquityAllocation:     q.EquityAllocation,
			CashFraction:         q.CashFraction,
			CashAnnualRealReturn: q.CashAnnualRealReturn,
			AnnualFee:            q.AnnualFee,
			History:              history,
		})
		if err != nil {
			return empty, err
		}
	} else {
		summary, err = replaySavedWithdrawalSchedule(ctx, starting, resultWithdrawals, q, history)
		if err != nil {
			return empty, err
		}
	}

	cashSource := "scenario assumption"
	if inputs.Scenario.CashSource != "" {
		cashSource = "budget:" + inputs.Scenario.CashSource
	}
	historySource := strings.TrimSpace(evidence.HistorySource)
	if historySource == "" {
		historySource = "bundled"
	}
	return SavedBacktestResult{
		Scenario:         inputs.Scenario.ID,
		ScenarioRevision: RevisionFromInt64(inputs.Scenario.Revision),
		CashSource:       cashSource,
		Sources:          sources,
		SourceVersion:    sourceVersion,
		HistorySource:    historySource,
		QuoteCount:       len(evidence.Quotes),
		StartingBalance:  starting,
		WithdrawalMode:   mode,
		AnnualSpending:   resultAnnualSpending,
		Withdrawals:      resultWithdrawals,
		Months:           q.Months,
		Backtest:         summary,
	}, nil
}

func parseHistoryFirstMonth(label string) (string, bool) {
	for _, layout := range []string{time.DateOnly, "2006-01", "2006"} {
		if t, err := time.Parse(layout, label); err == nil && t.Year() > 0 {
			return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01"), true
		}
	}
	return "", false
}

func replaySavedWithdrawalSchedule(ctx context.Context, starting USD, withdrawals []USD, q SavedBacktestRequest, history *MonthlyReturnHistory) (BacktestSummary, error) {
	var empty BacktestSummary
	needsBonds := q.EquityAllocation != nil && *q.EquityAllocation < 1 && q.CashFraction < 1
	resolved, _, err := samplingHistory(history, needsBonds)
	if err != nil {
		return empty, contractjson.At("history", err)
	}
	engineHistory := engine.History{
		YearlyDates:    []string{resolved.FirstMonth + "-01"},
		MonthlyReturns: resolved.EquityReturns,
		BondReturns:    resolved.BondReturns,
	}
	floatWithdrawals := make([]float64, len(withdrawals))
	for i, w := range withdrawals {
		floatWithdrawals[i] = float64(w.Cents()) / 100.0
	}
	res, err := engineHistory.ReplayWithdrawalSchedule(ctx, float64(starting.Cents())/100.0, floatWithdrawals, engine.BacktestOptions{
		EquityAllocation:     q.EquityAllocation,
		CashFraction:         q.CashFraction,
		CashAnnualRealReturn: q.CashAnnualRealReturn,
		AnnualFee:            q.AnnualFee,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return empty, err
		}
		return empty, contractjson.Invalid(err)
	}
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
