package specialist

// IRS Publication 915 Worksheet 1. The first band is limited to half the
// benefit; above the second threshold the overall limit is 85 percent.
func taxableSocialSecurity(provisional, benefits float64, status value) float64 {
	first := number(get(ss_tax_torpedo_SS_BASE_THRESHOLD, status))
	second := number(get(ss_tax_torpedo_SS_SECOND_THRESHOLD, status))
	lower := .5 * min(benefits, max(0, min(provisional, second)-first))
	return min(.85*benefits, lower+.85*max(0, provisional-second))
}

type socialSecurityMonth struct {
	adjustment                                                        *reductionFactorAdjustment
	monthIndex                                                        int
	work                                                              *workBenefitMonth
	elected                                                           bool
	annualRate, gross, withheld, annualBenefits, provisional, taxable float64
}

func (s socialSecurityMonth) net() float64 { return quotedCents(s.gross - s.withheld) }

type socialSecurityTaxYear struct {
	months                          [12]socialSecurityMonth
	gross, withheld, exemptInterest float64
}

func (s socialSecurityTaxYear) taxable(other float64, status value) (float64, float64) {
	if s.gross == 0 {
		return quotedCents(other + s.exemptInterest), 0
	}
	provisional := other + s.exemptInterest + s.gross/2
	return quotedCents(provisional), quotedCents(taxableSocialSecurity(provisional, s.gross, status))
}

// Use the same monthly entitlement and survivor windows as spending. Even a
// January-only report needs the year's expected benefits to price a conversion.
func (ctx *evaluation) socialSecurityTaxYear(plan, election value, year int) socialSecurityTaxYear {
	var result socialSecurityTaxYear
	if nullish(election) {
		return result
	}
	result.exemptInterest = number(get(election, "annualTaxExemptInterest"))
	rate := number(get(election, "withholdingRate"))
	startAge := number(call(ctx.household_calculations_getEffectiveAge, plan))
	work := ctx.retirementEarningsYear(plan, year)
	adjustment := ctx.reductionFactor(plan)
	var remaining float64
	if work != nil {
		remaining = work.charge
	}
	for m := range result.months {
		elapsed := float64(year*12+m) / 12
		age := startAge + elapsed
		amount := number(call(ctx.shared_model_getSocialSecurityIncome, plan, age)) + number(call(ctx.shared_model_getSurvivorSSIncome, plan, elapsed))
		gross := quotedCents(amount / 12)
		workMonth := work.month(m, &remaining)
		if workMonth != nil {
			award := work.entitlement
			if adjustment != nil && year*12+m >= adjustment.fraIndex {
				award = adjustment.adjusted
				workMonth.entitlement = award
			}
			if len(work.grace) > 0 {
				// Replace this worker’s approximate age window with the dated award.
				// Keep annualRate on the original clock for the spending offset.
				if ctx.benefitWindows(plan).OwnActive(work.benefitIndex, age) {
					gross -= award
				}
				gross += workMonth.entitlement
			}
			gross = quotedCents(gross - workMonth.withheld)
		}
		withheld := quotedCents(gross * rate)
		result.months[m] = socialSecurityMonth{work: workMonth, adjustment: adjustment, monthIndex: year*12 + m, elected: true, annualRate: amount, gross: gross, withheld: withheld}
		result.gross += gross
		result.withheld += withheld
	}
	result.gross = quotedCents(result.gross)
	result.withheld = quotedCents(result.withheld)
	for m := range result.months {
		result.months[m].annualBenefits = result.gross
	}
	return result
}
