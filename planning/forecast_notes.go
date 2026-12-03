package planning

import "strconv"

// ForecastNote explains how a supplied field affects the monthly household
// projection. Code is stable for application logic. Field uses PlanFi's dotted
// field paths. Calculator, when set, is the name accepted by invest calculate.
type ForecastNote struct {
	Code       string `json:"code"`
	Field      string `json:"field"`
	Message    string `json:"message"`
	Calculator string `json:"calculator,omitempty"`
}

// ForecastNotes identifies material modeling assumptions for fields the caller
// supplied. Use after input validation. Notes do not require market data or a
// household store and do not run the projection.
func ForecastNotes(plan Plan) []ForecastNote {
	notes := []ForecastNote{}
	if care := plan.LongTermCare; care != nil {
		if care.ProbabilityNeedCare != nil {
			notes = append(notes, ForecastNote{"specified_care_episode", "longTermCare.probabilityNeedCare", "The household forecast charges the specified care episode in full. The specialist uses the probability for its expected-cost comparison.", "long-term-care"})
		}
		if care.DiscountRate != nil || care.PortfolioReturnReal != nil || care.OtherTaxableIncome != nil || care.AGI != nil || care.SurvivorLiquidAssets != nil || care.SurvivorSpendingFactor != nil {
			notes = append(notes, ForecastNote{"care_policy_comparison", "longTermCare", "The household cash flows use the episode costs, premiums and payable benefits. Discounting, tax and survivor comparisons are available in the specialist analysis.", "long-term-care"})
		}
	}
	if plan.HouseholdRMD != nil {
		notes = append(notes, ForecastNote{"household_ira_distributions", "householdRmd", "Traditional account balances track entered contributions and scheduled gross withdrawals. Linked workplace contributions are assigned to one earner account. RMDs use the previous December close and count toward the annual gross target. For each traditional IRA, enter its sole spouse beneficiary to use the joint table when the spouse is more than ten years younger. January reports the table, divisor and required amount. Payments start in January by default. An account electing first-year deferral schedules its first two RMDs for April 1 of the second year. GrossToday uses first-calendar-year purchasing power. The federal estimate uses fixed 2026 brackets and the base standard deduction. Supplying seniorDeductions adds the age-based standard deduction and the income-tested temporary deduction in eligible payment years; early-distribution penalties, plan-specific eligibility and future contribution limits require separate assumptions.", "rmd-projection"})
	} else if plan.RMD != nil || plan.SpendingStrategy != nil {
		field := "spendingStrategy"
		if plan.RMD != nil {
			field = "rmd"
		}
		notes = append(notes, ForecastNote{"account_distributions", field, "The monthly spending target measures household consumption. Calculate required distributions for each eligible owner and account using the applicable prior year-end balance.", "rmd-projection"})
	}
	if plan.HouseholdRMD != nil && len(plan.HouseholdRMD.RothContributionBasis) > 0 {
		notes = append(notes, ForecastNote{Code: "roth_contribution_basis", Field: "householdRmd.rothContributionBasis", Message: "Regular contributions fund named Roth draws first across each owner's Roth IRAs. The opening basis covers all prior regular contributions and distributions. This election assumes no conversion layers, additional contributions, or penalty exceptions. The gross draw funds any ordinary and additional federal tax."})
	}
	if plan.HouseholdRMD != nil && plan.HouseholdRMD.RetirementEarningsTest != nil {
		scope := earningsTestScope
		if plan.HouseholdRMD.RetirementEarningsTest.ClaimStatus == "initial_grace_year" {
			scope = graceYearScope
		}
		if plan.HouseholdRMD.RetirementEarningsTest.ReductionFactorAdjustment != nil {
			scope = reductionFactorScope
		}
		notes = append(notes, ForecastNote{Code: "retirement_earnings_test", Field: "householdRmd.retirementEarningsTest", Message: scope})
	}
	if plan.EmergencyFund != nil {
		notes = append(notes, ForecastNote{"reserve_target", "emergencyFund", "The reserve analysis compares savings with essential expenses. Enter cash on the household balance sheet once in cash.initialValue.", "emergency-fund"})
	}
	if len(plan.Stocks.IndividualHoldings) > 0 {
		notes = append(notes, ForecastNote{"holding_valuations", "stocks.individualHoldings", "Projected holdings require a price for each nonzero position. Supply local prices with the Invest report or load quotes into the saved household before forecasting.", ""})
	}
	for i, property := range plan.RealEstate {
		if property.PurchaseYearsFromNow != nil && *property.PurchaseYearsFromNow > 0 {
			notes = append(notes, ForecastNote{"property_closing_cash", "realEstate." + strconv.Itoa(i) + ".purchaseYearsFromNow", "The purchase requires household cash for the price less mortgage financing in the closing month, after spending. A shortfall returns an input error.", ""})
		}
	}
	return notes
}
