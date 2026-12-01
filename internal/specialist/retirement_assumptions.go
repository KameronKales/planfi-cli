package specialist

import (
	"github.com/KameronKales/planfi-cli/internal/projection"
	"math"
)

func stockReturns(input value) projection.StockReturns {
	stocks := get(input, "stocks")
	overrides, _ := get(stocks, "annualReturns").(*array)
	rates := projection.StockReturns{Ongoing: number(get(stocks, "annualAppreciationRate"))}
	if overrides != nil {
		rates.Annual = overrides.items
	}
	return rates
}

func specialistBridgePremium(input, elapsed value) float64 {
	members, ok := get(input, "earners").(*array)
	if !ok {
		return 0
	}
	total := 0.0
	events := coalesce(get(input, "lifeEvents"), func() value { return arrayOf() })
	for index, earner := range members.items {
		bridge := get(earner, "healthCoverageBridge")
		if !isUndefined(bridge) && !specialistDeceased(events, index, number(elapsed)) {
			total += projection.BridgePremium(number(get(earner, "age"))+number(elapsed), number(get(earner, "retirementAge")), number(get(bridge, "endAgeExclusive")), number(get(bridge, "monthlyPremium")))
		}
	}
	return total
}

func (ctx *evaluation) benefitWindows(input value) []projection.BenefitWindow {
	key := input.(*object)
	if w, ok := ctx.benefitWindowCache[key]; ok {
		return w
	}
	data := map[string]any{}
	for _, key := range []string{"age", "earners", "lifeEvents", "socialSecurity"} {
		data[key] = plain(get(input, key))
	}
	w := projection.BenefitWindows(data)
	if ctx.benefitWindowCache == nil {
		ctx.benefitWindowCache = map[*object][]projection.BenefitWindow{}
	}
	ctx.benefitWindowCache[key] = w
	return w
}

func (ctx *evaluation) careSchedule(panel *object) projection.CareSchedule {
	if c, ok := ctx.careScheduleCache[panel]; ok {
		return c
	}
	c := projection.CareFromInput(plain(panel).(map[string]any))
	if ctx.careScheduleCache == nil {
		ctx.careScheduleCache = map[*object]projection.CareSchedule{}
	}
	ctx.careScheduleCache[panel] = c
	return c
}

func specialistDeceased(events value, index int, elapsed float64) bool {
	for _, event := range elements(events) {
		if get(event, "type") == "earner_death" && get(event, "earnerIndex") == float64(index) && number(get(event, "year")) <= elapsed+1e-9 {
			return true
		}
	}
	return false
}

// Salary rates change annually. Retirement birthdays and deaths change status monthly.
func (ctx *evaluation) monthlyEarnerStatuses(input, year, elapsed value) (value, float64) {
	earners := get(input, "earners").(*array)
	events := or(get(input, "lifeEvents"), func() value { return arrayOf() })
	statuses := ctx.household_calculations_getEarnerStatuses(earners, year, events).(*array)
	salary := 0.0
	for i, status := range statuses.items {
		age := number(get(earners.items[i], "age")) + number(elapsed)
		if !truth(get(status, "isRetired")) && age+1e-9 >= number(get(earners.items[i], "retirementAge")) {
			statuses.items[i] = objectOf(spread{status}, entry{"age", age}, entry{"isRetired", true}, entry{"isWorking", false}, entry{"effectiveSalary", 0.0}, entry{"workStatus", "retired"})
		}
		if specialistDeceased(events, i, number(elapsed)) {
			statuses.items[i] = objectOf(spread{statuses.items[i]}, entry{"isWorking", false}, entry{"effectiveSalary", 0.0}, entry{"workStatus", "not_working"})
		} else {
			salary += number(get(statuses.items[i], "effectiveSalary"))
		}
	}
	return statuses, salary
}

// Income and spending can change at a death within a modeled year even though
// salary rates and other household spending inputs are set annually.
func (ctx *evaluation) monthlyAdjustedSpend(base, year, elapsed, events value) float64 {
	s := number(ctx.household_calculations_getAdjustedAnnualSpend(base, year, events))
	for _, event := range elements(events) {
		when := number(get(event, "year"))
		if get(event, "type") == "earner_death" && when > number(year) && when <= number(elapsed)+1e-9 {
			s *= number(coalesce(optionalValue(get(event, "parameters"), func(p value) value { return get(p, "survivorSpendingFactor") }), func() value { return 1.0 }))
		}
	}
	return s
}

func (ctx *evaluation) monthlyTaxContributions(earners, year, elapsed, events value) float64 {
	if isUndefined(events) {
		events = arrayOf()
	}
	total := number(ctx.tax_advantaged_calculations_getMonthlyTaxAdvantagedForYear(earners, year, events))
	for index, member := range elements(earners) {
		remaining := number(get(member, "retirementAge")) - number(get(member, "age"))
		if remaining > number(year) && (remaining <= number(elapsed)+1e-9 || specialistDeceased(events, index, number(elapsed))) {
			wages := get(ctx.household_calculations_getEarnerEarningsAtYear(member, float64(index), year, events), "payrollWages")
			total -= number(ctx.tax_advantaged_calculations_getTaxAdvantagedForEarnerYear(member, year, wages)) / 12
		}
	}
	return max(0, total)
}

func (ctx *evaluation) workingMortgageIncome(input value, month int) float64 {
	members := elements(coalesce(get(input, "earners"), func() value { return arrayOf() }))
	year := float64(month / 12)
	if len(members) == 0 {
		if !ctx.enteredSalary {
			return math.Inf(1)
		}
		return max(0, number(call(ctx.household_calculations_getEffectiveAnnualSalary, input, year))) / 12
	}
	events := coalesce(get(input, "lifeEvents"), func() value { return arrayOf() })
	return max(0, ctx.monthlyCombinedSalary(get(input, "earners"), year, float64(month)/12, events)) / 12
}

func (ctx *evaluation) monthlyCombinedSalary(earners, year, elapsed, events value) float64 {
	total := 0.0
	for index, member := range elements(earners) {
		if number(get(member, "age"))+number(elapsed)+1e-9 < number(get(member, "retirementAge")) && !specialistDeceased(events, index, number(elapsed)) {
			total += number(ctx.household_calculations_getEarnerSalaryAtYear(member, float64(index), year, events))
		}
	}
	return total
}
