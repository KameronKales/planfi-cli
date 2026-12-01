package projection

// RetirementSpending calculates the expense assigned to retired household members
// and how much to request from the portfolio in this reporting period.
// The partial-retirement withdrawal cap applies to ordinary spending. A retiring
// earner's bridge premium is an additional fixed obligation until coverage ends.
func RetirementSpending(annualExpense, annualIncome, retiredShare, monthlyPremium, annualCap, months float64) (required, withdrawal, policyGap float64) {
	base := max(0, annualExpense) * retiredShare
	income := annualIncome * retiredShare
	premium := monthlyPremium * 12
	baseNeed := max(0, base-income)
	need := max(0, base+premium-income)
	blocked := max(0, baseNeed-max(0, annualCap))
	return (base + premium) * months / 12, (need - blocked) * months / 12, blocked * months / 12
}
