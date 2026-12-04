package planning_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestTypedBacktestAndSpecialistCalculate(t *testing.T) {
	ctx := t.Context()

	// 1. Typed backtest with bundled Shiller history.
	life := 90.0
	res, err := planning.Backtest(ctx, planning.BacktestRequest{
		RetirementBalance: planning.USDFromCents(100000000),
		AnnualSpending:    planning.USDFromCents(4000000),
		CurrentAge:        65,
		LifeExpectancy:    &life,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.RequestedMonths != 300 || res.TotalScenarios == 0 || res.HardestWindow.StartMonth == "" {
		t.Fatalf("unexpected backtest summary: %+v", res)
	}

	// 2. Typed specialist calculator dispatch (mortgage-prepay).
	calc, err := planning.Calculate(ctx, planning.CalculateRequest{
		Calculator: "mortgage-prepay",
		Input:      json.RawMessage(`{"principal":100000,"mortgageRate":0.06,"remainingMonths":360,"extraMonthly":500,"expectedInvestmentReturn":0.07,"marginalTaxRate":0.32,"itemizesDeductions":false}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var prepay map[string]any
	if err := json.Unmarshal(calc.Output, &prepay); err != nil || len(prepay) == 0 {
		t.Fatalf("expected non-empty calculator output: %s (%v)", calc.Output, err)
	}

	// 3. Unknown calculator returns ErrInvalidInput with /calculator pointer.
	if _, err := planning.Calculate(ctx, planning.CalculateRequest{
		Calculator: "not-a-calculator",
		Input:      json.RawMessage(`{}`),
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/calculator" {
		t.Fatalf("expected /calculator pointer, got %q (%v)", ptr, ok)
	}
}
