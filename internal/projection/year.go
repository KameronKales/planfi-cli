// Package projection groups monthly model outputs for annual presentation.
package projection

import "github.com/KameronKales/planfi-cli/internal/jsmath"

// Year aggregates interval flows. Balances, rates and monthly run rates are
// point-in-time values and come from the final month in the displayed year.
type Year struct {
	flows         map[string]float64
	priorNetWorth float64
}

func (y *Year) Include(month int, row, numeric map[string]any) bool {
	worth, _ := numeric["totalNetWorth"].(float64)
	if month == 0 {
		y.priorNetWorth = worth
		return true
	}
	if y.flows == nil {
		y.flows = make(map[string]float64)
	}
	for _, key := range []string{"investmentGrowth", "recurringInvestmentDeposits", "debtPaymentRollover", "debtExtraPayments", "debtPayments", "installmentDebtInterest", "retirementCashDraw", "requiredRetirementSpending", "requiredWorkingCareSpending", "workingCareCashDraw", "unfundedWorkingCareSpending", "unfundedRetirementSpending", "advancedTaxesPaid", "rmdGross", "rmdGrossToday", "rmdVoluntaryWithdrawal", "rmdUnmetWithdrawalTarget", "rmdEmployeeContribution", "rmdEmployerContribution", "rmdFederalTax", "rmdSpending", "rmdCashDeposit"} {
		if amount, present := numeric[key].(float64); present {
			y.flows[key] += amount
		}
	}
	if month%12 != 0 {
		return false
	}
	for key, sum := range y.flows {
		numeric[key] = sum
	}
	if tax, present := y.flows["advancedTaxesPaid"]; present {
		row["advancedTaxesPaid"] = jsmath.USD(tax)
	}
	clear(y.flows)
	row["year"] = float64(month / 12)
	change := worth - y.priorNetWorth
	numeric["netWorthChange"] = change
	row["netWorthChange"] = jsmath.USD(change)
	y.priorNetWorth = worth
	return true
}
