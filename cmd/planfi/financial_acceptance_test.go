package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
)

// The expected outcomes below are calculated from the stated cash flows.
// Each case uses public commands, synthetic money and a private temporary store.
func TestRetirementFundingAtPublicCLI(t *testing.T) {
	c := isolatedCLI(t)
	t.Setenv("HOME", c.dir)
	history := c.write("flat.json", `{"monthlyReturns":[0,0,0,0,0,0,0,0,0,0,0,0],"yearlyDates":["2000-09"]}`)
	for _, tc := range []struct {
		balance float64
		months  int
		ok      bool
		missed  string
	}{{1200, 12, true, ""}, {1199.99, 11, false, "2001-08"}, {1000, 10, false, "2001-07"}} {
		body := fmt.Sprintf(`{"retirementBalance":%v,"annualSpending":1200,"currentAge":65,"lifeExpectancy":66}`, tc.balance)
		out := c.must(body, "invest", "backtest", "-market", history, "-")
		var r struct {
			RequestedMonths int
			HardestWindow   struct {
				StartMonth, EndMonth, FirstUnfundedMonth string
				MonthsFunded                             int
				EndingReserve                            *float64
				Success                                  bool
			}
		}
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}
		s := r.HardestWindow
		if r.RequestedMonths != 12 || s.StartMonth != "2000-09" || s.EndMonth != "2001-08" || s.MonthsFunded != tc.months || s.FirstUnfundedMonth != tc.missed || s.Success != tc.ok || s.EndingReserve == nil || *s.EndingReserve != 0 {
			t.Fatal(out)
		}
	}
	zero := c.must(`{"retirementBalance":0,"annualSpending":0,"currentAge":65,"lifeExpectancy":66}`, "invest", "backtest", "-market", history, "-")
	var noWithdrawals struct {
		SuccessfulScenarios int
		HardestWindow       struct{ MonthsFunded int }
	}
	if err := json.Unmarshal([]byte(zero), &noWithdrawals); err != nil || noWithdrawals.SuccessfulScenarios != 1 || noWithdrawals.HardestWindow.MonthsFunded != 12 {
		t.Fatal(zero, err)
	}
	if _, err := c.call(`{"annualSpending":0,"currentAge":65,"lifeExpectancy":66}`, "invest", "backtest", "-market", history, "-"); err == nil {
		t.Fatal("missing starting reserve accepted")
	}
	const backtest = `{"retirementBalance":100000,"annualSpending":1200,"currentAge":65,"lifeExpectancy":90}`
	if _, err := c.call(backtest, "invest", "backtest", "-market", history, "-"); err == nil || !strings.Contains(err.Error(), "300 months required, 12 available") {
		t.Fatalf("insufficient history: %v", err)
	}
	const plan = `{"age":65,"retirementAge":65,"years":1,"lifeExpectancy":90,"desiredAnnualSpend":{"currency":"USD","amount":"1200.00"},"safeWithdrawalRate":0.04,"inflationRate":0,"stocks":{"initialValue":{"currency":"USD","amount":"100000.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0},"cash":{"initialValue":{"currency":"USD","amount":"0.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0}}`
	out := c.must(plan, "invest", "forecast", "-market", history, "-")
	var projection struct {
		Data struct {
			Summary []struct {
				BacktestingResults json.RawMessage
				Amounts            struct{ LiquidNetWorth float64 } `json:"_num"`
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &projection); err != nil {
		t.Fatal(err)
	}
	rows := projection.Data.Summary
	if len(rows) != 2 || string(rows[0].BacktestingResults) != "null" || string(rows[1].BacktestingResults) != "null" || rows[0].Amounts.LiquidNetWorth != 100000 || rows[1].Amounts.LiquidNetWorth != 98800 {
		t.Fatalf("forecast rows: %+v", rows)
	}
}

func TestTaxAndDebtAtPublicCLI(t *testing.T) {
	c := isolatedCLI(t)
	t.Setenv("HOME", c.dir)
	// Single, 2026: $12,400 of taxable income at 10%, then $5,000 at 12%.
	tax := c.must(`[17400,"single"]`, "invest", "routine", "federal-tax.federalTax", "-")
	if strings.TrimSpace(tax) != "1840" {
		t.Fatalf("federal tax on $17,400: %s", tax)
	}
	// One month of 12% APR on $1,000 accrues $10; $1,010 retires the loan.
	input := `{"debts":[{"balance":1000,"rate":0.12,"min_payment":1010,"name":"Loan"}],"extraMonthlyPayment":0}`
	out := c.must(input, "invest", "calculate", "debt-payoff", "-")
	type payoff struct {
		Months   int     `json:"months_to_debt_free"`
		Interest float64 `json:"total_interest_paid"`
	}
	var r struct{ Avalanche, Snowball payoff }
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	for _, s := range []payoff{r.Avalanche, r.Snowball} {
		if s.Months != 1 || s.Interest != 10 {
			t.Fatal(out)
		}
	}
}

func TestSurvivorAtPublicCLI(t *testing.T) {
	c := isolatedCLI(t)
	t.Setenv("HOME", c.dir)
	const couple = `{"age":60,"retirementAge":61,"years":2,"lifeExpectancy":63,"desiredAnnualSpend":{"currency":"USD","amount":"10000.00"},"safeWithdrawalRate":0.04,"inflationRate":0,"stocks":{"initialValue":{"currency":"USD","amount":"100000.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0},"cash":{"initialValue":{"currency":"USD","amount":"0.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0},"earners":[{"id":"first","name":"First","age":60,"retirementAge":61,"annualSalary":{"currency":"USD","amount":"0.00"},"annualSalaryGrowthRate":0,"workStatus":"full_time"},{"id":"second","name":"Second","age":60,"retirementAge":61,"annualSalary":{"currency":"USD","amount":"0.00"},"annualSalaryGrowthRate":0,"workStatus":"full_time"}]}`
	// $100,000 / ($10,000 / .04) starts at 40% of the retirement target.
	// On death, $100,000 of insurance pays once and spending drops to $5,000.
	for _, tc := range []struct {
		plan     string
		year     int
		benefit  float64
		claimAge int
		want     float64
	}{
		{couple, 0, 0, 60, 160}, {couple, 1, 0, 60, 160}, {couple, 2, 100, 60, 40}, {couple, 1, 100, 60, 200000 / (3800 / .04) * 100},
		// A younger survivor who plans to claim at 61 is only 60 at the event.
		{strings.Replace(couple, `"Second","age":60,"retirementAge":61`, `"Second","age":59,"retirementAge":60`, 1), 1, 100, 61, 160},
	} {
		body := fmt.Sprintf(`[%s,{"scenario":"earner_death","earnerIndex":0,"year":%d,"lifeInsuranceLumpSum":100000,"survivorSpendingFactor":0.5,"ssSurvivorMonthlyBenefit":%v,"ssSurvivorStartAge":%d}]`, tc.plan, tc.year, tc.benefit, tc.claimAge)
		out := c.must(body, "invest", "routine", "survivor-stress-test.runSurvivorStressTest", "-")
		var r struct{ BaselineFirePct, SurvivorFirePct float64 }
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}
		if r.BaselineFirePct != 40 || math.Abs(r.SurvivorFirePct-tc.want) > 1e-9 {
			t.Fatalf("event year %d at retirement in year one: got %s, want 40/%v", tc.year, out, tc.want)
		}
	}
}
