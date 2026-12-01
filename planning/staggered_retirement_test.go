package planning

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"testing"
)

// Cross-check the distributed household against an independent period ledger.
// Salaries cover the working share. Once both retire, deposits stop. Benefits
// enter the ledger only when the household reaches its specified claim age.
func TestStaggeredRetirementLedger(t *testing.T) {
	raw, err := os.ReadFile("../examples/staggered-retirement.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, full := range []bool{false, true} {
		var p Plan
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		if full {
			p.MortgagePrepay = &MortgagePrepay{}
		}
		rows, err := Forecast(t.Context(), p, 396)
		if err != nil {
			t.Fatal(err)
		}
		stocks, cash := 825000.0, 25000.0
		for m := 1; m <= 396; m++ {
			rate := .035
			if m <= 12 {
				rate = -.20
			}
			stocks *= math.Pow(1+rate, 1./12)
			spend, deposit, benefits := 6000.0, 0.0, 0.0
			if m <= 36 {
				spend, deposit = 3650, 700
			}
			if m > 96 {
				benefits = 4200
			}
			stocks += deposit + benefits - spend
			cashUsed := math.Min(cash, math.Max(0, -stocks))
			cash -= cashUsed
			unmet := math.Max(0, -stocks-cashUsed)
			stocks = math.Max(0, stocks)
			row := rows[m]
			for _, check := range []struct {
				name   string
				actual USD
				want   float64
			}{
				{"cash", row.Cash, cash}, {"net worth", row.NetWorth, stocks + cash}, {"required", row.RetirementSpending.Required, spend}, {"funded", row.RetirementSpending.Funded, spend - unmet}, {"unmet", row.RetirementSpending.Unmet, unmet}, {"cash draw", row.RetirementSpending.CashDraw, cashUsed},
			} {
				if check.actual.Cents() != int64(math.Round(check.want*100)) {
					t.Fatalf("full=%v month %d %s: got %s, expected %.2f", full, m, check.name, check.actual, check.want)
				}
			}
		}
	}
}

func TestReturnOverridesEndAtYearBoundary(t *testing.T) {
	raw, err := os.ReadFile("../examples/one-year-stock-loss.json")
	if err != nil {
		t.Fatal(err)
	}
	var p Plan
	if err = json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	p.Years = 3
	p.Stocks.AnnualAppreciationRate = 0.1
	for _, full := range []bool{false, true} {
		if full {
			p.MortgagePrepay = &MortgagePrepay{}
		}
		for _, tc := range []struct {
			annual []float64
			stock  []int64
		}{
			{[]float64{-.2, .25}, []int64{2000000, 2500000, 2750000}},
			{[]float64{0, -1}, []int64{2500000, 0, 0}},
		} {
			p.Stocks.AnnualReturns = tc.annual
			rows, err := Forecast(t.Context(), p, 36)
			if err != nil {
				t.Fatal(err)
			}
			for y, want := range tc.stock {
				row := rows[12*(y+1)]
				if got := row.NetWorth.Cents() - row.Cash.Cents(); got != want {
					t.Errorf("full=%v rates=%v year %d stocks %d cents, want %d", full, tc.annual, y+1, got, want)
				}
			}
		}
	}
}

// Cancel on a selected cooperative check so the test exercises in-flight work
// without assuming CPU speed or relying on a goroutine scheduling deadline.
type cancelDuringForecast struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *cancelDuringForecast) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestForecastCancellationDuringMonthlyCalculations(t *testing.T) {
	raw, err := os.ReadFile("../examples/staggered-retirement.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, full := range []bool{false, true} {
		var p Plan
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		if full {
			p.MortgagePrepay = &MortgagePrepay{}
		}
		for _, op := range []string{"forecast", "compare"} {
			ctx, cancel := context.WithCancel(t.Context())
			c := &cancelDuringForecast{ctx, cancel, 20}
			if op == "forecast" {
				rows, err := Forecast(c, p, 396)
				if !errors.Is(err, context.Canceled) || rows != nil {
					t.Fatal(full, op, len(rows), err)
				}
			} else {
				_, err := ComparePlans(c, p, p)
				if !errors.Is(err, context.Canceled) {
					t.Fatal(full, op, err)
				}
			}
			cancel()
		}
	}
}
