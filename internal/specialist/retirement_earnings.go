package specialist

import (
	"math"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
)

type workBenefitYear struct {
	owner                                  int
	fullRetirementMonth                    string
	countable, exempt, entitlement, charge float64
	eligibleMonths                         int
	grace                                  []value
	graceEstablished                       bool
	claimMonth                             time.Time
	firstMonth, benefitIndex               int
}

type workBenefitMonth struct {
	rule                  *workBenefitYear
	entitlement, withheld float64
	index                 int
	status                string
}

func (ctx *evaluation) retirementEarningsYear(plan value, yearIndex int) *workBenefitYear {
	cfg := get(get(plan, "householdRmd"), "retirementEarningsTest")
	if nullish(cfg) || yearIndex != 0 {
		return nil
	}
	year := int(number(get(cfg, "year")))
	birth, _ := time.Parse(time.DateOnly, text(get(cfg, "birthDate")))
	fra := retirement.FullRetirementMonth(birth)
	r := &workBenefitYear{owner: int(number(get(cfg, "earnerIndex"))), fullRetirementMonth: fra.Format("2006-01")}
	r.grace = elements(get(cfg, "monthlyWork"))
	for i, benefit := range elements(get(plan, "socialSecurity")) {
		if get(benefit, "earnerIndex") == float64(r.owner) {
			r.entitlement = number(get(benefit, "monthlyAmount"))
			r.benefitIndex = i
			r.claimMonth = retirement.RetirementEntitlementMonth(birth, number(get(benefit, "startAge")))
			if r.claimMonth.Year() == year {
				r.firstMonth = int(r.claimMonth.Month()) - 1
			}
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
	if len(r.grace) > 0 {
		for i, month := range r.grace[:r.eligibleMonths] {
			if i >= r.firstMonth && r.nonservice(month) {
				r.graceEstablished = true
			}
			r.countable += number(get(month, "wages")) + number(get(month, "netSelfEmploymentEarnings"))
		}
		r.countable = max(0, r.countable)
	} else if get(cfg, "earningsSource") == "monthly_countable_earnings" {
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

func (rule *workBenefitYear) nonservice(month value) bool {
	return number(get(month, "wages")) <= rule.exempt/12 && !truth(get(month, "substantialSelfEmployment"))
}

// Annual reconciliation allocates the assessed dollars to the earliest
// payable entitlements. An actual full-check suspension/refund can occur later.
func (rule *workBenefitYear) month(m int, remaining *float64) *workBenefitMonth {
	if rule == nil {
		return nil
	}
	out := &workBenefitMonth{rule: rule, entitlement: rule.entitlement, index: m}
	if len(rule.grace) > 0 {
		record := rule.grace[m]
		switch {
		case m < rule.firstMonth:
			out.entitlement = 0
			out.status = "pre_entitlement"
		case m >= rule.eligibleMonths:
			out.status = "at_or_after_fra"
		case rule.nonservice(record):
			out.status = "nonservice"
		default:
			out.status = "service"
		}
		if out.status != "service" {
			return out
		}
	}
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
	report := objectOf(
		entry{"earnerIndex", float64(r.rule.owner)}, entry{"fullRetirementMonth", r.rule.fullRetirementMonth},
		entry{"countableEarnings", r.rule.countable}, entry{"exemptAmount", r.rule.exempt},
		entry{"annualAssessed", r.rule.charge}, entry{"grossEntitlement", quotedCents(gross)},
		entry{"workWithholding", quotedCents(withheld)}, entry{"benefitsPaid", quotedCents(gross - withheld)},
	)
	if len(r.rule.grace) > 0 {
		record := r.rule.grace[r.index]
		set(report, "graceYear", objectOf(entry{"entitlementMonth", r.rule.claimMonth.Format("2006-01")}, entry{"established", r.rule.graceEstablished}, entry{"monthlyExemptAmount", r.rule.exempt / 12}, entry{"monthlyWages", get(record, "wages")}, entry{"substantialSelfEmployment", get(record, "substantialSelfEmployment")}, entry{"status", r.status}))
	}
	set(row, "retirementEarningsTest", report)
}

// reductionFactorAdjustment prices a single worker's fixed-PIA benefit.
// Credit months come from the identical annual/grace settlement used for cash.
type reductionFactorAdjustment struct {
	index, owner, fraIndex, originalMonths, prior, later, workMonths, remaining int
	fraMonth                                                                    string
	original, adjusted                                                          float64
	creditedThrough                                                             [12]int
}

func (ctx *evaluation) reductionFactor(plan value) *reductionFactorAdjustment {
	cfg := get(get(get(plan, "householdRmd"), "retirementEarningsTest"), "reductionFactorAdjustment")
	if nullish(cfg) {
		return nil
	}
	key := plan.(*object)
	if cached := ctx.reductionCache[key]; cached != nil {
		return cached
	}
	work := ctx.retirementEarningsYear(plan, 0)
	fra, _ := time.Parse("2006-01", work.fullRetirementMonth)
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := &reductionFactorAdjustment{index: work.benefitIndex, owner: work.owner, fraIndex: retirement.MonthsBetween(jan, fra), fraMonth: work.fullRetirementMonth, originalMonths: retirement.MonthsBetween(work.claimMonth, fra), prior: int(number(get(cfg, "priorCreditingMonths"))), later: int(number(get(cfg, "post2026CreditingMonths"))), original: work.entitlement}
	remaining := work.charge
	for i := range a.creditedThrough {
		if work.month(i, &remaining).withheld > 0 {
			a.workMonths++
		}
		a.creditedThrough[i] = a.workMonths
	}
	a.remaining = a.originalMonths - a.prior - a.workMonths - a.later
	a.adjusted = float64(retirement.ReducedRetirementDollars(int64(math.Round(number(get(cfg, "primaryInsuranceAmount"))*100)), a.remaining))
	if ctx.reductionCache == nil {
		ctx.reductionCache = make(map[*object]*reductionFactorAdjustment)
	}
	ctx.reductionCache[key] = a
	return a
}

func (a *reductionFactorAdjustment) write(row *object, month int) {
	through := a.workMonths
	if month < 12 {
		through = a.creditedThrough[month]
	}
	set(row, "reductionFactorAdjustment", objectOf(
		entry{"earnerIndex", float64(a.owner)}, entry{"fullRetirementMonth", a.fraMonth}, entry{"effective", month >= a.fraIndex},
		entry{"originalReductionMonths", float64(a.originalMonths)}, entry{"priorCreditingMonths", float64(a.prior)},
		entry{"workCreditingMonths", float64(a.workMonths)}, entry{"workCreditingMonthsToDate", float64(through)}, entry{"post2026CreditingMonths", float64(a.later)},
		entry{"adjustedReductionMonths", float64(a.remaining)}, entry{"originalMonthlyBenefit", a.original}, entry{"adjustedMonthlyBenefit", a.adjusted},
	))
}
