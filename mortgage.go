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
	Guaranteed      float64 `json:"guaranteedAfterTaxReturn"`
	Risky           float64 `json:"expectedRiskyReturn"`
	Recommendation  string  `json:"recommendation"`
	InterestSaved   float64 `json:"interestSaved"`
	MonthsSaved     int     `json:"monthsSaved"`
	OpportunityCost float64 `json:"opportunityCost"`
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
	left := max(0, input.Principal-input.Lump)
	actualInterest := 0.0
	elapsed := 0
	for left > 0 && elapsed < input.Months {
		interest := left * r
		actualInterest += interest
		left = max(0, left-(payment+input.Extra-interest))
		elapsed++
	}
	result.MonthsSaved = input.Months - elapsed
	if input.Lump > 0 || input.Extra > 0 {
		result.InterestSaved = max(0, payment*months-input.Principal-actualInterest)
	}
	futureLump := input.Lump * jsPow(1+input.InvestmentReturn, months/12)
	monthlyReturn := jsPow(1+input.InvestmentReturn, 1.0/12) - 1
	extras := input.Extra * months
	if monthlyReturn > 0 && input.Extra > 0 {
		extras = input.Extra * ((jsPow(1+monthlyReturn, months) - 1) / monthlyReturn)
	}
	result.OpportunityCost = max(0, (futureLump+extras)-(input.Lump+float64(input.Extra*months)))
	return result
}
