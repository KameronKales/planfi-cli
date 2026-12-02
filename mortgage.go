package engine

import "math"

type MortgageInput struct {
	Principal        float64 `json:"principal"`
	Rate             float64 `json:"mortgageRate"`
	Months           int     `json:"remainingMonths"`
	TaxRate          float64 `json:"marginalTaxRate"`
	InvestmentReturn float64 `json:"expectedInvestmentReturn"`
	Itemizes         bool    `json:"itemizesDeductions"`
	Extra            float64 `json:"extraMonthly"`
	Lump             float64 `json:"lumpSum"`
}

type MortgageResult struct {
	Guaranteed       float64 `json:"guaranteedAfterTaxReturn"`
	Risky            float64 `json:"expectedRiskyReturn"`
	Recommendation   string  `json:"recommendation"`
	InterestSaved    float64 `json:"interestSaved"`
	MonthsSaved      int     `json:"monthsSaved"`
	OpportunityCost  float64 `json:"opportunityCost"`
	PrepaidPrincipal float64 `json:"prepaidPrincipal"`
	InvestmentGrowth float64 `json:"investmentGrowthOnPrepayments"`
}

func MortgagePrepay(input MortgageInput) MortgageResult {
	months := float64(input.Months)
	r := input.Rate / 12
	guaranteed := input.Rate
	if input.Itemizes {
		guaranteed *= 1 - input.TaxRate
	}
	result := MortgageResult{Guaranteed: guaranteed, Risky: input.InvestmentReturn, Recommendation: "toss-up"}
	if guaranteed > input.InvestmentReturn+1e-9 {
		result.Recommendation = "prepay"
	} else if input.InvestmentReturn > guaranteed+1e-9 {
		result.Recommendation = "invest"
	}
	payment := input.Principal / months
	if r > 0 {
		payment = input.Principal * r / -math.Expm1(-months*math.Log1p(r))
	}
	lump := min(input.Principal, input.Lump)
	left := input.Principal - lump
	result.PrepaidPrincipal = lump
	monthlyFactor := jsPow(1+input.InvestmentReturn, 1.0/12)
	alternative := lump
	actualInterest := 0.0
	elapsed := 0
	for left > 0 && elapsed < input.Months {
		interest := left * r
		actualInterest += interest
		afterScheduled := max(0, left+interest-payment)
		extra := min(input.Extra, afterScheduled)
		result.PrepaidPrincipal += extra
		alternative = alternative*monthlyFactor + extra
		left = afterScheduled - extra
		elapsed++
	}
	result.MonthsSaved = input.Months - elapsed
	if input.Lump > 0 || input.Extra > 0 {
		result.InterestSaved = max(0, payment*months-input.Principal-actualInterest)
	}
	alternative *= jsPow(monthlyFactor, float64(input.Months-elapsed))
	result.InvestmentGrowth = alternative - result.PrepaidPrincipal
	result.OpportunityCost = max(0, result.InvestmentGrowth)
	return result
}
