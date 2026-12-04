package planning

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
)

// SavedSpendingPathsRequest runs repeatable sequence-of-returns stress testing
// against a saved household scenario, using its effective linked Budget cash,
// saved quotes and stored return history.
type SavedSpendingPathsRequest struct {
	Scenario             string   `json:"scenario"`
	Months               int      `json:"months"`
	MonthlyWithdrawal    *USD     `json:"monthlyWithdrawal,omitempty"`
	Seed                 uint32   `json:"seed"`
	PathCount            int      `json:"pathCount"`
	BlockMonths          *int     `json:"blockMonths,omitempty"`
	EquityAllocation     *float64 `json:"equityAllocation,omitempty"`
	CashFraction         float64  `json:"cashFraction,omitempty"`
	CashAnnualRealReturn float64  `json:"cashAnnualRealReturn,omitempty"`
	AnnualFee            float64  `json:"annualFee,omitempty"`
}

func (q *SavedSpendingPathsRequest) UnmarshalJSON(raw []byte) error {
	type wire SavedSpendingPathsRequest
	return contractjson.Object(raw, (*wire)(q))
}

// SavedSpendingPathsResult pairs the resolved household inputs with the seeded
// path severity assessment.
type SavedSpendingPathsResult struct {
	Scenario          string               `json:"scenario"`
	ScenarioRevision  int64                `json:"scenarioRevision"`
	CashSource        string               `json:"cashSource"`
	StartingBalance   USD                  `json:"startingBalance"`
	MonthlyWithdrawal USD                  `json:"monthlyWithdrawal"`
	Months            int                  `json:"months"`
	Simulation        SeededSpendingResult `json:"simulation"`
}

// SimulateSpendingPaths resolves a saved scenario's opening liquid net worth
// (including linked Budget cash and saved quotes), spending draw and return
// history, then runs SimulateSpendingPaths deterministically.
func (h *Household) SimulateSpendingPaths(ctx context.Context, q SavedSpendingPathsRequest) (SavedSpendingPathsResult, error) {
	var empty SavedSpendingPathsResult
	if err := validScenarioID(q.Scenario); err != nil {
		return empty, contractjson.At("scenario", err)
	}
	if q.Months < 1 || q.Months > 1200 {
		return empty, contractjson.At("months", errors.New("supply 1 through 1200 months"))
	}
	var evidence invest.MarketEvidence
	inputs, err := h.forecastInputs(ctx, q.Scenario, 1, &evidence)
	if err != nil {
		return empty, err
	}
	rows, err := project(ctx, inputs.Scenario.Input, 1, inputs.History)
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
	var monthly USD
	if q.MonthlyWithdrawal != nil {
		if q.MonthlyWithdrawal.Cents() < 0 {
			return empty, contractjson.At("monthlyWithdrawal", errors.New("monthly withdrawal must be non-negative"))
		}
		monthly = *q.MonthlyWithdrawal
	} else {
		plan, err := decodeStoredPlan(inputs.Scenario.Input)
		if err != nil {
			return empty, err
		}
		if plan.DesiredAnnualSpend != nil && plan.DesiredAnnualSpend.Cents() > 0 {
			monthly = USDFromCents(int64(math.Round(float64(plan.DesiredAnnualSpend.Cents()) / 12.0)))
		}
	}
	withdrawals := make([]USD, q.Months)
	for i := range withdrawals {
		withdrawals[i] = monthly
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
	})
	if err != nil {
		return empty, err
	}
	cashSource := "scenario assumption"
	if inputs.Scenario.CashSource != "" {
		cashSource = "budget:" + inputs.Scenario.CashSource
	}
	return SavedSpendingPathsResult{
		Scenario:          inputs.Scenario.ID,
		ScenarioRevision:  inputs.Scenario.Revision,
		CashSource:        cashSource,
		StartingBalance:   starting,
		MonthlyWithdrawal: monthly,
		Months:            q.Months,
		Simulation:        sim,
	}, nil
}
