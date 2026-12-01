package planning

import (
	"errors"
	"math"
	"testing"
)

func retirementFixture(stocks, cash, annual int64, fullPath bool) Plan {
	p := Plan{Age: new(65.0), RetirementAge: new(65.0), Years: 1, LifeExpectancy: new(66.0),
		DesiredAnnualSpend: new(USDFromCents(annual)), SafeWithdrawalRate: new(0.04),
		Stocks: Stocks{InitialValue: USDFromCents(stocks)}, Cash: &Cash{InitialValue: USDFromCents(cash)}}
	if fullPath {
		p.MortgagePrepay = &MortgagePrepay{}
	}
	return p
}

func TestMonthlyRetirementFunding(t *testing.T) {
	for _, full := range []bool{false, true} {
		// With $100 stock, no interest and no income, $100/month runs out after
		// month one. $200/month misses $100 immediately despite identical balances.
		var forecasts [][]MonthBalance
		for _, annual := range []int64{120000, 240000} {
			rows, err := Forecast(t.Context(), retirementFixture(10000, 0, annual, full), 12)
			if err != nil {
				t.Fatal(err)
			}
			if rows[0].RetirementSpending != (SpendingFunding{}) {
				t.Fatal("opening spending", rows[0])
			}
			if s := rows[1].RetirementSpending; s.Required.cents != annual/12 || s.Funded.cents != 10000 || s.Unmet.cents != annual/12-10000 {
				t.Fatal(s)
			}
			forecasts = append(forecasts, rows)
		}
		c, err := CompareForecasts(forecasts[0], forecasts[1])
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []*ForecastSummary{&c.Baseline, &c.Alternative} {
			if s.FirstShortfallMonth == nil || s.FirstCashDrawMonth != nil || s.ClosingNetWorth.cents != 0 {
				t.Fatal(s)
			}
		}
		if *c.Baseline.FirstShortfallMonth != 2 || *c.Alternative.FirstShortfallMonth != 1 || c.Baseline.RetirementSpending.Unmet.cents != 110000 || c.Alternative.RetirementSpending.Unmet.cents != 230000 || c.Difference.UnmetSpending.cents != 120000 {
			t.Fatal(c)
		}

		// $25/month pension and $75/month taken from $900 of cash meets $100/month.
		p := retirementFixture(0, 90000, 120000, full)
		p.SocialSecurity = []SocialSecurity{{StartAge: 65, MonthlyAmount: USDFromCents(2500)}}
		rows, err := Forecast(t.Context(), p, 12)
		if err != nil {
			t.Fatal(err)
		}
		s, err := SummarizeForecast(rows)
		if err != nil || s.FirstShortfallMonth != nil || s.FirstCashDrawMonth == nil || *s.FirstCashDrawMonth != 1 || s.RetirementSpending.Funded.cents != 120000 || s.RetirementSpending.CashDraw.cents != 90000 || s.ClosingNetWorth.cents != 0 {
			t.Fatal(s, err)
		}
	}
}

func TestPartialRetirementFunding(t *testing.T) {
	for _, full := range []bool{false, true} {
		// Retired half owes $100/month plus the entire $20 premium. Policy limits
		// ordinary stock withdrawals to 4% of $3,000 per year ($10 in month one).
		p := retirementFixture(300000, 0, 240000, full)
		p.Earners = []Earner{
			{Name: new("First"), Age: 62, RetirementAge: new(62.0), AnnualSalary: new(USD{}), AnnualSalaryGrowthRate: new(0.0), WorkStatus: new(EarnersWorkStatusKindFullTime), HealthCoverageBridge: &HealthCoverageBridge{MonthlyPremium: USDFromCents(2000), EndAgeExclusive: 65}},
			{Name: new("Second"), Age: 62, RetirementAge: new(65.0), AnnualSalary: new(USD{}), AnnualSalaryGrowthRate: new(0.0), WorkStatus: new(EarnersWorkStatusKindFullTime)},
		}
		rows, err := Forecast(t.Context(), p, 1)
		if err != nil {
			t.Fatal(err)
		}
		want := SpendingFunding{Required: USDFromCents(12000), Funded: USDFromCents(3000), Unmet: USDFromCents(9000)}
		if got := rows[1].RetirementSpending; got != want || rows[1].LiquidNetWorth.cents != 297000 {
			t.Fatalf("full=%v got %+v balance %s want %+v", full, got, rows[1].LiquidNetWorth, want)
		}
	}
}

func TestFundingInvalidSeries(t *testing.T) {
	if _, err := CompareForecasts(nil, make([]MonthBalance, 2)); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	rows := []MonthBalance{{}, {Month: 2}}
	if _, err := SummarizeForecast(rows); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	rows = []MonthBalance{{}, {Month: 1, RetirementSpending: SpendingFunding{Required: USDFromCents(math.MaxInt64), Funded: USDFromCents(math.MaxInt64)}}, {Month: 2, RetirementSpending: SpendingFunding{Required: USDFromCents(1), Unmet: USDFromCents(1)}}}
	if _, err := SummarizeForecast(rows); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
}

func TestSpendingCashDrawRounding(t *testing.T) {
	// The underlying funded remainder is eight tenths of a cent. Displayed
	// required and unmet round to one cent each, leaving no payable full cent.
	row := forecastReportRow{Numeric: map[string]*float64{
		"totalNetWorth": new(0.0), "liquidNetWorth": new(0.0), "cashValue": new(0.0), "debtBalance": new(0.0),
		"requiredWorkingCareSpending": new(0.0), "requiredRetirementSpending": new(.014), "unfundedRetirementSpending": new(.006), "retirementCashDraw": new(.008),
	}}
	r, err := row.monthBalance(1)
	if err != nil || r.RetirementSpending != (SpendingFunding{Required: USDFromCents(1), Unmet: USDFromCents(1)}) {
		t.Fatal(r, err)
	}
}
