package specialist

import (
	"math"
	"strconv"
	"time"
)

// January 1 births use the preceding cohort. Age is attained the day before
// the birthday, including the preceding month for births on its first day.
func fullRetirementMonth(birth time.Time) time.Time {
	cohort := birth.Year()
	if birth.Month() == time.January && birth.Day() == 1 {
		cohort--
	}
	months := 65*12 + 2*min(6, max(0, cohort-1937)) + 2*min(6, max(0, cohort-1954))
	if birth.Day() == 1 {
		months--
	}
	return time.Date(birth.Year(), birth.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, months, 0)
}

type workBenefitYear struct {
	owner                                  int
	fullRetirementMonth                    string
	countable, exempt, entitlement, charge float64
	eligibleMonths                         int
}

type workBenefitMonth struct {
	rule                  *workBenefitYear
	entitlement, withheld float64
}

func (ctx *evaluation) retirementEarningsYear(plan value, yearIndex int) *workBenefitYear {
	cfg := get(get(plan, "householdRmd"), "retirementEarningsTest")
	if nullish(cfg) || yearIndex != 0 {
		return nil
	}
	year := int(number(get(cfg, "year")))
	birth, _ := time.Parse(time.DateOnly, text(get(cfg, "birthDate")))
	fra := fullRetirementMonth(birth)
	r := &workBenefitYear{owner: int(number(get(cfg, "earnerIndex"))), fullRetirementMonth: fra.Format("2006-01")}
	for _, benefit := range elements(get(plan, "socialSecurity")) {
		if get(benefit, "earnerIndex") == float64(r.owner) {
			r.entitlement = number(get(benefit, "monthlyAmount"))
		}
	}
	if fra.Year() < year {
		return r
	}
	record := get(get(tax_figures_TAX_FIGURES, "ss_earnings_test_exempt"), strconv.Itoa(year))
	divisor := 2.0
	limit := "value"
	r.eligibleMonths = 12
	if fra.Year() == year {
		divisor = 3
		limit = "attainmentYearLimit"
		r.eligibleMonths = int(fra.Month()) - 1
	}
	r.exempt = number(get(record, limit))
	if get(cfg, "earningsSource") == "monthly_countable_earnings" {
		for _, amount := range elements(get(cfg, "monthlyCountableEarnings"))[:r.eligibleMonths] {
			r.countable += number(amount)
		}
	} else {
		member := get(get(plan, "earners"), float64(r.owner))
		events := get(plan, "lifeEvents")
		if nullish(events) {
			events = arrayOf()
		}
		pay := ctx.household_calculations_getEarnerEarningsAtYear(member, float64(r.owner), float64(yearIndex), events)
		rate := number(get(pay, "payrollWages"))
		untilRetirement := number(get(member, "retirementAge")) - number(get(member, "age"))
		for m := 0; m < r.eligibleMonths; m++ {
			if float64(m)/12+1e-9 < untilRetirement {
				r.countable += rate / 12
			}
		}
	}
	r.countable = quotedCents(r.countable)
	r.charge = math.Floor(max(0, r.countable-r.exempt) / divisor)
	return r
}

// Annual reconciliation allocates the assessed dollars to the earliest
// payable entitlements. An actual full-check suspension/refund can occur later.
func (rule *workBenefitYear) month(m int, remaining *float64) *workBenefitMonth {
	if rule == nil {
		return nil
	}
	out := &workBenefitMonth{rule: rule, entitlement: rule.entitlement}
	if m < rule.eligibleMonths {
		out.withheld = min(rule.entitlement, *remaining)
		*remaining = quotedCents(*remaining - out.withheld)
	}
	return out
}

func (r workBenefitMonth) write(row *object, period []iraMonth) {
	var gross, withheld float64
	for _, m := range period {
		if m.ss.work != nil {
			gross += m.ss.work.entitlement
			withheld += m.ss.work.withheld
		}
	}
	set(row, "retirementEarningsTest", objectOf(
		entry{"earnerIndex", float64(r.rule.owner)}, entry{"fullRetirementMonth", r.rule.fullRetirementMonth},
		entry{"countableEarnings", r.rule.countable}, entry{"exemptAmount", r.rule.exempt},
		entry{"annualAssessed", r.rule.charge}, entry{"grossEntitlement", quotedCents(gross)},
		entry{"workWithholding", quotedCents(withheld)}, entry{"benefitsPaid", quotedCents(gross - withheld)},
	))
}
