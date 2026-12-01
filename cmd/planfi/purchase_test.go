package main

import (
	"encoding/json"
	"math"
	"strconv"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

type purchaseProjectionRow struct {
	Numeric struct {
		TotalNetWorth, StockValue, CashValue, DebtBalance, LifestyleGoalValue, UnfundedRetirementSpending float64
	} `json:"_num"`
	Details []struct {
		IsOwned                                                                   bool
		CurrentValue, OutstandingLoan, PurchaseCashPaid, BrokerageAvailableBefore float64
	} `json:"lifestyleGoalDetails"`
}

func purchaseDollars(dollars int64) planning.USD {
	return planning.USDFromCents(dollars * 100)
}

func purchaseFixture(age float64, stock, cash int64, goals ...map[string]any) map[string]any {
	account := func(amount int64) map[string]any {
		return map[string]any{"initialValue": purchaseDollars(amount), "annualAppreciationRate": 0, "monthlyContribution": purchaseDollars(0)}
	}
	return map[string]any{"age": age, "retirementAge": 65, "years": 3, "lifeExpectancy": 90, "desiredAnnualSpend": purchaseDollars(0), "safeWithdrawalRate": .04, "stocks": account(stock), "cash": account(cash), "familyGoals": map[string]any{"lifestyleGoals": goals}}
}

func purchaseProjection(c cliTest, plan map[string]any, months int, advanced bool) []purchaseProjectionRow {
	c.t.Helper()
	if advanced {
		plan["portfolioStrategy"] = map[string]any{"useTargetAllocation": true, "targetEquityAllocation": 1, "annualFee": 0}
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		c.t.Fatal(err)
	}
	out := c.must(string(raw), "invest", "forecast", "-monthly", "-months", strconv.Itoa(months), "-")
	var report struct {
		Data struct{ Summary []purchaseProjectionRow }
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil || len(report.Data.Summary) != months+1 {
		c.t.Fatalf("monthly projection: %v", err)
	}
	return report.Data.Summary
}

func TestLifestyleFinancingAtPublicCLI(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		c := isolatedCLI(t)
		car := map[string]any{"type": "vehicle", "id": "car", "purchaseAge": 41, "totalCost": purchaseDollars(20000), "downPayment": purchaseDollars(2000), "tradeInValue": purchaseDollars(0), "loanTermYears": 1, "loanRate": .12, "depreciationRate": 0, "annualInsuranceMaintenance": purchaseDollars(0)}
		for _, kind := range []string{"vehicle", "vacation_property"} {
			goal := car
			if kind == "vacation_property" {
				goal = map[string]any{"type": kind, "id": "home", "purchaseAge": 41, "totalCost": purchaseDollars(20000), "downPaymentSavings": purchaseDollars(2000), "loanTermYears": 1, "loanRate": .12, "annualAppreciationRate": 0, "fixedCosts": purchaseDollars(0), "grossRevenueBase": purchaseDollars(0)}
			}
			rows := purchaseProjection(c, purchaseFixture(40, 2000, 25000, goal), 24, advanced)
			start, first, end := rows[12], rows[13], rows[24]
			// Twelve equal end-of-month installments amortize $18,000 at 1% per month.
			payment := 18000 * .01 / (1 - math.Pow(1.01, -12))
			if !start.Details[0].IsOwned || start.Numeric.TotalNetWorth != 27000 || start.Numeric.StockValue != 0 || start.Details[0].OutstandingLoan != 18000 || start.Numeric.DebtBalance != 18000 || start.Numeric.CashValue != 25000 {
				t.Fatalf("%s closing: %+v", kind, start)
			}
			if math.Abs(first.Numeric.DebtBalance-(18180-payment)) > 1e-7 || math.Abs(first.Numeric.CashValue-(25000-payment)) > 1e-7 || math.Abs(first.Numeric.TotalNetWorth-26820) > 1e-7 {
				t.Fatalf("%s first installment: %+v", kind, first)
			}
			if end.Numeric.DebtBalance != 0 || math.Abs(end.Numeric.CashValue-(25000-12*payment)) > 1e-7 {
				t.Fatalf("%s payoff: %+v", kind, end)
			}
		}
		car["loanRate"] = 0
		car["purchaseAge"] = 40.5
		rows := purchaseProjection(c, purchaseFixture(40, 2000, 2000, car), 8, advanced)
		if rows[5].Details[0].IsOwned || rows[6].Numeric.DebtBalance != 18000 || rows[7].Numeric.DebtBalance != 16500 || rows[7].Numeric.CashValue != 500 || rows[8].Numeric.CashValue != 0 || rows[8].Numeric.DebtBalance != 16000 {
			t.Fatalf("zero-interest loan with partial payment: %+v", rows[5:])
		}
		// With no cash available for payments, principal stays outstanding and
		// interest accrues rather than producing equity from unpaid installments.
		car["loanRate"] = .12
		rows = purchaseProjection(c, purchaseFixture(40, 2000, 0, car), 8, advanced)
		if rows[7].Numeric.DebtBalance != 18180 || math.Abs(rows[8].Numeric.DebtBalance-18361.8) > 1e-7 {
			t.Fatalf("unpaid installments: %+v", rows[7:])
		}
	}
}

func TestUnfundedLifestylePurchaseAtPublicCLI(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		c := isolatedCLI(t)
		boat := map[string]any{"type": "boat", "id": "boat", "totalCost": purchaseDollars(100), "purchaseAge": 66, "annualRunningCosts": purchaseDollars(120), "depreciationRate": 0}
		plan := purchaseFixture(65, 1200, 0, boat)
		plan["desiredAnnualSpend"] = purchaseDollars(1200)
		rows := purchaseProjection(c, plan, 12, advanced)
		end := rows[12]
		if rows[11].Numeric.StockValue != 100 || end.Numeric.UnfundedRetirementSpending != 0 || end.Numeric.TotalNetWorth != 0 || end.Numeric.LifestyleGoalValue != 0 || end.Details[0].IsOwned {
			t.Fatalf("last $100 retirement withdrawal: %+v", end)
		}
		// $75 cannot buy the first $100 item; all $75 remains for the next
		// $60 purchase. No costs from the skipped boat are posted next month.
		boat["purchaseAge"] = 65
		second := map[string]any{"type": "boat", "id": "second", "purchaseAge": 65, "totalCost": purchaseDollars(60), "annualRunningCosts": purchaseDollars(0), "depreciationRate": 0}
		rows = purchaseProjection(c, purchaseFixture(65, 75, 200, boat, second), 1, advanced)
		start := rows[0]
		if start.Details[0].IsOwned || start.Details[0].BrokerageAvailableBefore != 75 || start.Details[0].PurchaseCashPaid != 0 || !start.Details[1].IsOwned || start.Details[1].PurchaseCashPaid != 60 || start.Numeric.StockValue != 15 || rows[1].Numeric.CashValue != 200 || start.Numeric.TotalNetWorth != 275 {
			t.Fatalf("shared brokerage: %+v", rows)
		}
	}
}
