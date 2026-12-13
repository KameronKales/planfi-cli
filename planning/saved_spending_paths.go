package planning

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
)

// SavedSpendingPathsRequest runs repeatable sequence-of-returns stress testing
// against a saved household scenario, using its effective linked Budget cash,
// optional selected investment accounts, saved quotes and stored return history.
type SavedSpendingPathsRequest struct {
	Scenario              string                 `json:"scenario"`
	AccountIDs            []string               `json:"accountIds,omitempty"`
	ExpectedRevisions     map[string]Revision    `json:"expectedRevisions,omitempty"`
	ExpectedSourceVersion *ForecastSourceVersion `json:"expectedSourceVersion,omitempty"`
	Months                int                    `json:"months"`
	WithdrawalMode        string                 `json:"withdrawalMode,omitempty"`
	MonthlyWithdrawal     *USD                   `json:"monthlyWithdrawal,omitempty"`
	Seed                  uint32                 `json:"seed"`
	PathCount             int                    `json:"pathCount"`
	BlockMonths           *int                   `json:"blockMonths,omitempty"`
	EquityAllocation      *float64               `json:"equityAllocation,omitempty"`     // allow-float64: portfolio equity allocation fraction in [0,1] (pre-existing wire field)
	CashFraction          float64                `json:"cashFraction,omitempty"`         // allow-float64: cash allocation fraction in [0,1] (pre-existing wire field)
	CashAnnualRealReturn  float64                `json:"cashAnnualRealReturn,omitempty"` // allow-float64: annual real cash return fraction in [-1,1] (pre-existing wire field)
	AnnualFee             float64                `json:"annualFee,omitempty"`            // allow-float64: annual portfolio fee fraction in [0,1] (pre-existing wire field)
	SpendingPolicy        *SpendingPolicy        `json:"spendingPolicy,omitempty"`
}

func (q *SavedSpendingPathsRequest) UnmarshalJSON(raw []byte) error {
	type wire struct {
		Scenario              string                 `json:"scenario"`
		AccountIDs            []string               `json:"accountIds,omitempty"`
		ExpectedRevisions     map[string]Revision    `json:"expectedRevisions,omitempty"`
		ExpectedSourceVersion *ForecastSourceVersion `json:"expectedSourceVersion,omitempty"`
		Months                int                    `json:"months"`
		WithdrawalMode        *string                `json:"withdrawalMode,omitempty"`
		MonthlyWithdrawal     *USD                   `json:"monthlyWithdrawal,omitempty"`
		Seed                  uint32                 `json:"seed"`
		PathCount             int                    `json:"pathCount"`
		BlockMonths           *int                   `json:"blockMonths,omitempty"`
		EquityAllocation      *float64               `json:"equityAllocation,omitempty"`     // allow-float64: portfolio equity allocation fraction in [0,1] (pre-existing wire field)
		CashFraction          float64                `json:"cashFraction,omitempty"`         // allow-float64: cash allocation fraction in [0,1] (pre-existing wire field)
		CashAnnualRealReturn  float64                `json:"cashAnnualRealReturn,omitempty"` // allow-float64: annual real cash return fraction in [-1,1] (pre-existing wire field)
		AnnualFee             float64                `json:"annualFee,omitempty"`            // allow-float64: annual portfolio fee fraction in [0,1] (pre-existing wire field)
		SpendingPolicy        *SpendingPolicy        `json:"spendingPolicy,omitempty"`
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
	*q = SavedSpendingPathsRequest{
		Scenario:              w.Scenario,
		AccountIDs:            w.AccountIDs,
		ExpectedRevisions:     w.ExpectedRevisions,
		ExpectedSourceVersion: w.ExpectedSourceVersion,
		Months:                w.Months,
		WithdrawalMode:        mode,
		MonthlyWithdrawal:     w.MonthlyWithdrawal,
		Seed:                  w.Seed,
		PathCount:             w.PathCount,
		BlockMonths:           w.BlockMonths,
		EquityAllocation:      w.EquityAllocation,
		CashFraction:          w.CashFraction,
		CashAnnualRealReturn:  w.CashAnnualRealReturn,
		AnnualFee:             w.AnnualFee,
		SpendingPolicy:        w.SpendingPolicy,
	}
	return nil
}

// SavedSpendingPathsResult pairs the resolved household inputs and provenance
// with the seeded path severity assessment.
type SavedSpendingPathsResult struct {
	Scenario          string                    `json:"scenario"`
	ScenarioRevision  Revision                  `json:"scenarioRevision"`
	CashSource        string                    `json:"cashSource"`
	Sources           []InventoryForecastSource `json:"sources,omitempty"`
	SourceVersion     *ForecastSourceVersion    `json:"sourceVersion,omitempty"`
	HistorySource     string                    `json:"historySource"`
	QuoteCount        int                       `json:"quoteCount"`
	StartingBalance   USD                       `json:"startingBalance"`
	WithdrawalMode    string                    `json:"withdrawalMode"`
	MonthlyWithdrawal USD                       `json:"monthlyWithdrawal"`
	Withdrawals       []USD                     `json:"withdrawals,omitempty"`
	Months            int                       `json:"months"`
	Simulation        SeededSpendingResult      `json:"simulation"`
}

// SimulateSpendingPaths resolves a saved scenario's opening liquid net worth
// (including optional selected investment accounts, linked Budget cash and
// saved quotes), spending draw and return history, then runs
// SimulateSpendingPaths deterministically.
func (h *Household) SimulateSpendingPaths(ctx context.Context, q SavedSpendingPathsRequest) (SavedSpendingPathsResult, error) {
	var empty SavedSpendingPathsResult
	if err := validScenarioID(q.Scenario); err != nil {
		return empty, contractjson.At("scenario", err)
	}
	if q.Months < 1 || q.Months > 1200 {
		return empty, contractjson.At("months", errors.New("supply 1 through 1200 months"))
	}
	mode := q.WithdrawalMode
	if mode == "" {
		mode = "constant"
	}
	switch mode {
	case "constant":
		if q.MonthlyWithdrawal != nil && q.MonthlyWithdrawal.Cents() <= 0 {
			return empty, contractjson.At("monthlyWithdrawal", errors.New("monthly withdrawal must be positive"))
		}
	case "scenario_net":
		if q.MonthlyWithdrawal != nil {
			return empty, contractjson.At("monthlyWithdrawal", errors.New("monthlyWithdrawal cannot be supplied when withdrawalMode is scenario_net"))
		}
	default:
		return empty, contractjson.At("withdrawalMode", errors.New("withdrawalMode must be constant or scenario_net"))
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
		monthly           USD
		withdrawals       []USD
		resultWithdrawals []USD
	)
	if mode == "constant" {
		if q.MonthlyWithdrawal != nil {
			monthly = *q.MonthlyWithdrawal
		} else {
			plan, err := decodeStoredPlan(inputs.Scenario.Input)
			if err != nil {
				return empty, err
			}
			if plan.DesiredAnnualSpend == nil || plan.DesiredAnnualSpend.Cents() <= 0 {
				return empty, contractjson.At("monthlyWithdrawal", errors.New("supply positive monthlyWithdrawal or configure positive desiredAnnualSpend on the scenario"))
			}
			monthly = USDFromCents(int64(math.Round(float64(plan.DesiredAnnualSpend.Cents()) / 12.0)))
			if monthly.Cents() <= 0 {
				return empty, contractjson.At("monthlyWithdrawal", errors.New("resolved monthly withdrawal must be positive"))
			}
		}
		withdrawals = make([]USD, q.Months)
		for i := range withdrawals {
			withdrawals[i] = monthly
		}
	} else {
		if len(netSchedule) < q.Months+1 {
			return empty, errors.New("scenario projection returned fewer rows than requested months")
		}
		withdrawals = make([]USD, q.Months)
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
		monthly = withdrawals[0]
		resultWithdrawals = withdrawals
	}

	var history *MonthlyReturnHistory
	if len(inputs.History.YearlyDates) > 0 && len(inputs.History.MonthlyReturns) > 0 {
		first, parseErr := time.Parse(time.DateOnly, inputs.History.YearlyDates[0])
		if parseErr != nil {
			first, parseErr = time.Parse("2006-01", inputs.History.YearlyDates[0])
		}
		if parseErr == nil {
			source := evidence.HistorySource
			if source == "" {
				source = "PlanFi household return history"
			}
			history = &MonthlyReturnHistory{
				Source:        source,
				FirstMonth:    first.Format("2006-01"),
				EquityReturns: inputs.History.MonthlyReturns,
				BondReturns:   inputs.History.BondReturns,
			}
		}
	}
	var policy *SpendingPolicy
	if q.SpendingPolicy != nil {
		cp := *q.SpendingPolicy
		if cp.Kind == SpendingPolicySmile && cp.StartAge == nil {
			plan, err := decodeStoredPlan(inputs.Scenario.Input)
			if err != nil {
				return empty, err
			}
			if plan.Age != nil {
				age := int(*plan.Age)
				cp.StartAge = &age
			}
		}
		policy = &cp
	}

	sim, err := SimulateSpendingPaths(ctx, SeededSpendingRequest{
		StartingBalance:      starting,
		Withdrawals:          withdrawals,
		Seed:                 q.Seed,
		PathCount:            q.PathCount,
		BlockMonths:          q.BlockMonths,
		History:              history,
		EquityAllocation:     q.EquityAllocation,
		CashFraction:         q.CashFraction,
		CashAnnualRealReturn: q.CashAnnualRealReturn,
		AnnualFee:            q.AnnualFee,
		SpendingPolicy:       policy,
	})
	if err != nil {
		return empty, err
	}
	cashSource := "scenario assumption"
	if inputs.Scenario.CashSource != "" {
		cashSource = "budget:" + inputs.Scenario.CashSource
	}
	historySource := evidence.HistorySource
	if historySource == "" {
		historySource = sim.History.Source
	}
	return SavedSpendingPathsResult{
		Scenario:          inputs.Scenario.ID,
		ScenarioRevision:  RevisionFromInt64(inputs.Scenario.Revision),
		CashSource:        cashSource,
		Sources:           sources,
		SourceVersion:     sourceVersion,
		HistorySource:     historySource,
		QuoteCount:        len(evidence.Quotes),
		StartingBalance:   starting,
		WithdrawalMode:    mode,
		MonthlyWithdrawal: monthly,
		Withdrawals:       resultWithdrawals,
		Months:            q.Months,
		Simulation:        sim,
	}, nil
}
