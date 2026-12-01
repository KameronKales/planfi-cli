package main

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
)

const postedCashPlan = `"age":40,"retirementAge":41,"lifeExpectancy":90,"years":2,"desiredAnnualSpend":{"currency":"USD","amount":"0.00"},"safeWithdrawalRate":0.04,"inflationRate":0,"cash":{"initialValue":{"currency":"USD","amount":"0.00"},"monthlyContribution":{"currency":"USD","amount":"100.00"},"annualAppreciationRate":0.12%s},"stocks":{"initialValue":{"currency":"USD","amount":"0.00"},"monthlyContribution":{"currency":"USD","amount":"100.00"},"annualAppreciationRate":0.12}`

func TestCashDepositsPostAtMonthEnd(t *testing.T) {
	c := isolatedCLI(t)
	for _, schedule := range []string{"", `,"contributionSchedule":[{"startAge":40,"amount":{"currency":"USD","amount":"1200.00"}}]`, `,"contributionSchedule":[{"startAge":40.5,"stop":true}]`} {
		lastCashDeposit := 12
		if strings.Contains(schedule, "40.5") {
			lastCashDeposit = 6
		}
		for _, specialist := range []string{"", `,"portfolioStrategy":{"useTargetAllocation":true,"targetEquityAllocation":1}`} {
			plan := "{" + fmt.Sprintf(postedCashPlan, schedule) + specialist + "}"
			out := c.must(plan, "invest", "forecast", "-monthly", "-months", "13", "-")
			var report struct {
				Data struct {
					Summary []struct {
						Numeric struct{ CashValue, StockValue float64 } `json:"_num"`
					}
				}
			}
			if err := json.Unmarshal([]byte(out), &report); err != nil {
				t.Fatal(err)
			}
			if len(report.Data.Summary) != 14 {
				t.Fatal(len(report.Data.Summary))
			}
			growth := math.Pow(1.12, 1.0/12)
			want, stock := 0.0, 0.0
			for month, r := range report.Data.Summary {
				if month > 0 {
					want *= growth
					stock *= growth
					if month <= lastCashDeposit {
						want += 100
					}
					if month <= 12 {
						stock += 100
					}
				}
				if math.Abs(r.Numeric.CashValue-want) > 1e-8 || math.Abs(r.Numeric.StockValue-stock) > 1e-8 {
					t.Fatalf("schedule=%s specialist=%s month %d: cash %.9f stocks %.9f, want %.9f", schedule, specialist, month, r.Numeric.CashValue, r.Numeric.StockValue, want)
				}
			}
		}
	}
}

func TestEmbeddedBacktestUsesExactRemainingMonths(t *testing.T) {
	c := isolatedCLI(t)
	market := c.write("flat.json", `{"monthlyReturns":[0,0,0,0,0,0,0,0,0,0,0,0],"yearlyDates":["2000-01"]}`)
	base := `"age":65,"retirementAge":65,"lifeExpectancy":66,"years":1,"desiredAnnualSpend":{"currency":"USD","amount":"1200.00"},"safeWithdrawalRate":0.04,"inflationRate":0,"stocks":{"initialValue":{"currency":"USD","amount":"40000.00"},"annualAppreciationRate":0,"monthlyContribution":{"currency":"USD","amount":"0.00"}},"cash":{"initialValue":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0,"monthlyContribution":{"currency":"USD","amount":"0.00"}}`
	for _, family := range []string{"", `,"earners":[{"id":"one","name":"One","age":67,"retirementAge":67,"annualSalary":{"currency":"USD","amount":"0.00"},"workStatus":"not_working"},{"id":"two","name":"Two","age":65,"retirementAge":65,"annualSalary":{"currency":"USD","amount":"0.00"},"workStatus":"not_working"}]`} {
		for _, specialist := range []string{"", `,"portfolioStrategy":{"useTargetAllocation":false}`} {
			out := c.must("{"+base+family+specialist+"}", "invest", "forecast", "-market", market, "-monthly", "-months", "11", "-")
			type hist struct {
				RequestedMonths, TotalScenarios, SuccessfulScenarios int
				HardestWindow                                        struct {
					MonthsFunded  int
					EndingReserve float64
				}
			}
			var r struct {
				Data struct {
					Summary []struct {
						H *hist                            `json:"backtestingResults"`
						N struct{ LiquidNetWorth float64 } `json:"_num"`
					}
				}
			}
			if err := json.Unmarshal([]byte(out), &r); err != nil {
				t.Fatal(err)
			}
			for month, row := range r.Data.Summary {
				if row.H == nil {
					t.Fatalf("missing history at %d for family=%s specialist=%s", month, family, specialist)
				}
				direct := fmt.Sprintf(`{"retirementBalance":%g,"annualSpending":1200,"currentAge":%.17g,"lifeExpectancy":66}`, row.N.LiquidNetWorth, 65+float64(month)/12)
				var want hist
				if err := json.Unmarshal([]byte(c.must(direct, "invest", "backtest", "-market", market, "-")), &want); err != nil {
					t.Fatal(err)
				}
				if want.RequestedMonths != 12-month || want.TotalScenarios != month+1 || !reflect.DeepEqual(*row.H, want) {
					t.Fatalf("at month %d got %+v, direct %+v", month, *row.H, want)
				}
			}
		}
	}
}

func TestDebtRolloverAndIncompleteSchedules(t *testing.T) {
	c := isolatedCLI(t)
	run := func(input string) map[string]any {
		var r map[string]any
		if err := json.Unmarshal([]byte(c.must(input, "invest", "calculate", "debt-payoff", "-")), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := run(`{"debts":[{"name":"A","balance":1000,"rate":0,"min_payment":1000},{"name":"B","balance":100,"rate":0.12,"min_payment":0}],"extraMonthlyPayment":0}`)
	for _, k := range []string{"avalanche", "snowball"} {
		s := r[k].(map[string]any)
		if s["months_to_debt_free"] != float64(2) || s["total_interest_paid"] != 2.01 || s["paid_off"] != true || !reflect.DeepEqual(s["payoff_order"], []any{"A", "B"}) {
			t.Fatal(s)
		}
	}
	if r["invest_instead"].(map[string]any)["highest_debt_rate_pct"] != float64(12) || len(r["unpayableDebts"].([]any)) != 0 {
		t.Fatal(r)
	}
	for _, tc := range []struct{ input, status string }{
		{`{"debts":[{"name":"B","balance":100,"rate":0.12,"min_payment":1}],"extraMonthlyPayment":0}`, "insufficient_payment"},
		{`{"debts":[{"name":"B","balance":1201,"rate":0,"min_payment":1}],"extraMonthlyPayment":0}`, "horizon_exceeded"},
	} {
		r := run(tc.input)
		s := r["avalanche"].(map[string]any)
		if s["months_to_debt_free"] != nil || s["years_to_debt_free"] != nil || s["status"] != tc.status || s["paid_off"] != false || r["interest_saved_avalanche_vs_snowball"] != nil || !reflect.DeepEqual(s["remaining_debts"], []any{"B"}) {
			t.Fatal(r)
		}
	}
}
