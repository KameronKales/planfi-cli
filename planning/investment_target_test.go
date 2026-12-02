package planning

import (
	"context"
	"errors"
	"math"
	"testing"
)

func TestInvestmentTarget(t *testing.T) {
	for _, tc := range []struct {
		name            string
		initial, target int64
		months          int
		rate, fee       float64
		deposit, end    int64
	}{
		{"whole cents", 100000, 200000, 3, 0, 0, 33334, 200002},
		{"growth covers target", 100000, 110000, 12, .10, 0, 0, 110000},
		{"annual fee", 1000000, 990000, 12, 0, .01, 0, 990000},
		{"loss before deposit", 10000, 8500, 1, -1 + 1.0/4096, 0, 3500, 8500},
		{"half cent rounds up", 1, 1, 1, -1 + 1.0/4096, 0, 0, 1},
		{"total loss each month", 100000, 1007, 1440, -1, 0, 1007, 1007},
		{"full fee each month", 100000, 1007, 12, .07, 1, 1007, 1007},
		{"zero target", 1007, 0, 12, 0, 0, 0, 1007},
		{"large cent boundary", math.MaxInt64 - 2, math.MaxInt64, 2, 0, 0, 1, math.MaxInt64},
		{"one month", 0, math.MaxInt64, 1, .07, .01, math.MaxInt64, math.MaxInt64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := InvestmentTargetRequest{InitialBalance: USDFromCents(tc.initial), TargetBalance: USDFromCents(tc.target), Months: tc.months, AnnualReturn: tc.rate, AnnualFee: tc.fee}
			got, err := InvestmentTarget(t.Context(), q)
			if err != nil || got.MonthlyContribution.Cents() != tc.deposit || got.ProjectedBalance.Cents() != tc.end {
				t.Fatalf("got %+v, error %v, want %d/month ending at %d cents", got, err, tc.deposit, tc.end)
			}
		})
	}
}

func TestInvestmentTargetValidation(t *testing.T) {
	q := InvestmentTargetRequest{Months: 1}
	for _, tc := range []struct {
		field  string
		change func(*InvestmentTargetRequest)
	}{
		{"months", func(q *InvestmentTargetRequest) { q.Months = 0 }},
		{"months", func(q *InvestmentTargetRequest) { q.Months = 1441 }},
		{"initialBalance", func(q *InvestmentTargetRequest) { q.InitialBalance = USDFromCents(-1) }},
		{"targetBalance", func(q *InvestmentTargetRequest) { q.TargetBalance = USDFromCents(-1) }},
		{"annualReturn", func(q *InvestmentTargetRequest) { q.AnnualReturn = math.NaN() }},
		{"annualReturn", func(q *InvestmentTargetRequest) { q.AnnualReturn = 1.01 }},
		{"annualReturn", func(q *InvestmentTargetRequest) { q.AnnualReturn = -1.01 }},
		{"annualFee", func(q *InvestmentTargetRequest) { q.AnnualFee = math.Inf(1) }},
		{"annualFee", func(q *InvestmentTargetRequest) { q.AnnualFee = -.01 }},
	} {
		bad := q
		tc.change(&bad)
		_, err := InvestmentTarget(t.Context(), bad)
		if path, _ := InputPointer(err); path != "/"+tc.field {
			t.Fatalf("want field %s, got %s (%v)", tc.field, path, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := InvestmentTarget(ctx, q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	q.InitialBalance = USDFromCents(math.MaxInt64)
	q.AnnualReturn = 1
	if _, err := InvestmentTarget(t.Context(), q); err == nil {
		t.Fatal("accepted an unreportable closing balance")
	}
}

func TestTargetDepositInMonthlyForecast(t *testing.T) {
	q := InvestmentTargetRequest{InitialBalance: USDFromCents(123407), TargetBalance: USDFromCents(250003), Months: 18, AnnualReturn: .06, AnnualFee: .01}
	goal, err := InvestmentTarget(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	p := Plan{Age: new(35.0), RetirementAge: new(65.0), Years: 2, SafeWithdrawalRate: new(.04), DesiredAnnualSpend: new(USDFromCents(100000)), Cash: &Cash{}, Stocks: Stocks{InitialValue: q.InitialBalance, MonthlyContribution: goal.MonthlyContribution, AnnualAppreciationRate: q.AnnualReturn, AnnualFee: &q.AnnualFee}}
	rows, err := Forecast(t.Context(), p, q.Months)
	if err != nil || rows[q.Months].LiquidNetWorth != goal.ProjectedBalance || goal.ProjectedBalance.Cents() < q.TargetBalance.Cents() {
		t.Fatalf("forecast and goal differ: %+v %v", goal, err)
	}
	p.Stocks.MonthlyContribution = USDFromCents(goal.MonthlyContribution.Cents() - 1)
	rows, err = Forecast(t.Context(), p, q.Months)
	if err != nil || rows[q.Months].LiquidNetWorth.Cents() >= q.TargetBalance.Cents() {
		t.Fatalf("smaller deposit reached the target: %v", err)
	}
}
