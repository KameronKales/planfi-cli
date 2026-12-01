package specialist

import "math"

// Household IRA balances are separate assets. Each January the distribution
// uses the previous December close before this year's investment return.
type iraMonth struct {
	balance, gross, tax, spending, deposit float64
}

func (ctx *evaluation) householdIRAs(plan value, months int) []iraMonth {
	cfg := get(plan, "householdRmd")
	if !truth(cfg) {
		return nil
	}
	accounts := elements(get(cfg, "accounts"))
	balances := make([]float64, len(accounts))
	growth := make([]float64, len(accounts))
	rows := make([]iraMonth, months+1)
	for i, account := range accounts {
		balances[i] = number(get(account, "priorDecemberBalance"))
		growth[i] = math.Pow(1+number(get(account, "annualReturn")), 1.0/12)
		rows[0].balance += balances[i]
	}
	firstYear := int(number(get(cfg, "firstCalendarYear")))
	status := get(cfg, "filingStatus")
	ordinary := number(get(cfg, "otherOrdinaryIncome")) - number(get(federal_tax_STANDARD_DEDUCTION_2026, status))
	tax := func(additional float64) float64 {
		return number(call(ctx.federal_tax_federalTax, math.Max(0, ordinary+additional), status))
	}
	baseTax := tax(0)
	for m := 1; m <= months; m++ {
		ctx.checkContext()
		row := &rows[m]
		for i, account := range accounts {
			if (m-1)%12 == 0 {
				year := firstYear + (m-1)/12
				birth := number(get(account, "birthYear"))
				age := float64(year) - birth
				if age >= number(call(ctx.rmd_rmdAgeForBirthYear, birth)) {
					divisor := number(call(ctx.rmd_distributionPeriod, age))
					distribution := min(balances[i], math.Round(balances[i]/divisor*100)/100)
					balances[i] -= distribution
					row.gross += distribution
				}
			}
			balances[i] *= growth[i]
			row.balance += balances[i]
		}
		if row.gross > 0 {
			row.tax = math.Round((tax(row.gross)-baseTax)*100) / 100
		}
		row.deposit = row.gross - row.tax
	}
	return rows
}

// Apply distributed cash to consumption, including spending previously capped by
// the withdrawal policy, before drawing on brokerage or depositing the excess.
func (r *iraMonth) fund(withdrawal, gap float64) (float64, float64) {
	// Post only whole cents from this distribution. Any subcent portion of
	// modeled spending continues through the existing portfolio calculation.
	r.spending = min(r.deposit, math.Floor((gap+withdrawal)*100)/100)
	fromGap := min(r.spending, gap)
	fromPortfolio := r.spending - fromGap
	r.deposit = math.Round((r.deposit-r.spending)*100) / 100
	return withdrawal - fromPortfolio, gap - fromGap
}
