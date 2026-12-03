package specialist

import (
	"fmt"
	"math"
	"math/bits"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

type workplaceRollover struct {
	year                int
	taxable, nontaxable float64
}

type workplaceRothPayout struct {
	gross, basisReturned, taxableEarnings, qualifiedAmount, recaptureAmount, penaltyExempt, additionalTax, paidToIRS, paidToRecipient float64
}

func (p *benefitPosition) initRothPayout(roth value) {
	if x := get(roth, "openingBasis"); !nullish(x) {
		p.hasRothBasis = true
		p.rothBasis = number(x)
	}
	for _, raw := range elements(get(roth, "inPlanRollovers")) {
		p.rollovers = append(p.rollovers, workplaceRollover{year: int(number(get(raw, "year"))), taxable: benefitAmount(raw, "taxableBasis"), nontaxable: benefitAmount(raw, "nontaxableBasis")})
	}
	p.beneficiary = newBeneficiaryRothState(roth)
}

// Pro rata taxable earnings are rounded to cents. The remaining cash is basis,
// so every cent is accounted for even when the mathematical ratio is repeating.
func workplaceRothEarnings(gross, basis, available float64) float64 {
	toCents := func(n float64) uint64 { return uint64(math.Round(n * 100)) }
	v, b, g := toCents(available), toCents(basis), toCents(gross)
	if v <= b || g == 0 {
		return 0
	}
	hi, lo := bits.Mul64(g, v-b)
	q, remainder := bits.Div64(hi, lo, v)
	if remainder >= v-remainder {
		q++
	}
	return float64(q) / 100
}

// Notice 2010-84 Q&A-13 allocates returned basis from a separately maintained
// in-plan rollover account to its vintages first. A pooled payment instead
// consumes other after-tax basis first. Each vintage consumes taxable dollars first.
func (p *benefitPosition) recoverRolloverBasis(recovered float64, separate bool, year int) float64 {
	var outstanding float64
	for _, r := range p.rollovers {
		outstanding += r.taxable + r.nontaxable
	}
	allocate := recovered
	if !separate {
		allocate = quotedCents(max(0, recovered-max(0, p.rothBasis-quotedCents(outstanding))))
	}
	var recapture float64
	for i := range p.rollovers {
		r := &p.rollovers[i]
		used := min(allocate, r.taxable)
		r.taxable = quotedCents(r.taxable - used)
		allocate = quotedCents(allocate - used)
		if year-r.year < 5 {
			recapture += used
		}
		used = min(allocate, r.nontaxable)
		r.nontaxable = quotedCents(r.nontaxable - used)
		allocate = quotedCents(allocate - used)
	}
	return quotedCents(recapture)
}

func (p benefitPosition) separatedException(year, month int) bool {
	if p.employedAtMonthEnd(year, month) {
		return false
	}
	separation := int(benefitAmount(p.input, "separationYear"))
	if !p.retirement.IsZero() {
		separation = p.retirement.Year()
	}
	age := separation - p.birth.Year()
	if age >= 55 {
		return true
	}
	service := get(get(p.input, "designatedRoth"), "publicSafetyServiceAtSeparation")
	return !nullish(service) && (age >= 50 || benefitAmount(service, "yearsOfService") >= 25)
}

func (p *benefitPosition) settleRothPayout(year, month int, payout value, gross, available float64) workplaceRothPayout {
	result := workplaceRothPayout{gross: gross}
	if gross <= 0 {
		return result
	}
	if gross > available {
		path := fmt.Sprintf("householdBenefits.accounts[%d].designatedRoth", p.accountIndex)
		for i, event := range elements(get(p.input, "events")) {
			if int(benefitAmount(event, "year")) == year && int(benefitAmount(event, "month")) == month && !nullish(get(event, "rothCashPayout")) {
				path = fmt.Sprintf("householdBenefits.accounts[%d].events[%d].rothCashPayout.amount", p.accountIndex, i)
				break
			}
		}
		panic(&validation.Error{Path: path, Message: fmt.Sprintf("requested cash distribution exceeds plan %q’s designated Roth value of $%.2f in %04d-%02d", p.id, available, year, month)})
	}
	result.paidToIRS = benefitAmount(payout, "directLevyPayment")
	result.paidToRecipient = quotedCents(gross - result.paidToIRS)
	date := time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC)
	roth := get(p.input, "designatedRoth")
	mature := !date.Before(retirement.Age59AndHalf(p.birth))
	start, end := get(roth, "disabilityDate"), get(roth, "disabilityEndDate")
	disabled := !nullish(start) && retirement.WorkplaceDisability(date, text(start), optionalText(end))
	death := p.beneficiary != nil
	openingBasis := p.rothBasis
	earnings := workplaceRothEarnings(gross, openingBasis, available)
	result.basisReturned = quotedCents(gross - earnings)
	result.recaptureAmount = p.recoverRolloverBasis(result.basisReturned, text(get(payout, "rolloverSource")) == "separate_rollover_account", year)
	p.rothBasis = quotedCents(p.rothBasis - result.basisReturned)
	if (mature || disabled || death) && year-p.firstRothYear >= 5 {
		result.qualifiedAmount = gross
	} else {
		result.taxableEarnings = earnings
	}
	base := quotedCents(result.taxableEarnings + result.recaptureAmount)
	if mature || disabled || death || p.separatedException(year, month) {
		result.penaltyExempt = base
	} else {
		result.penaltyExempt = p.exceptionCredit(payout, result, openingBasis, available, year, month)
	}
	result.additionalTax = quotedCents(.10 * quotedCents(base-result.penaltyExempt))
	return result
}

// Only the portion of a distribution actually covered by a gross-based exception
// can escape the additional tax. Medical expenses instead relieve documented
// dollars of the additional-tax base (§72(t)(2)(B)).
func (p *benefitPosition) exceptionCredit(payout value, r workplaceRothPayout, basis, available float64, year, month int) float64 {
	ex := get(payout, "penaltyException")
	if nullish(ex) {
		return 0
	}
	claimed := benefitAmount(ex, "amount")
	if text(get(ex, "code")) == "05" {
		return min(claimed, quotedCents(r.taxableEarnings+r.recaptureAmount))
	}
	eligible := benefitAmount(ex, "eligibleGross")
	if text(get(ex, "code")) == "10" {
		eligible = r.paidToIRS
	}
	earnings := min(r.taxableEarnings, workplaceRothEarnings(eligible, basis, available))
	sliceBasis := quotedCents(eligible - earnings)
	otherBasis := quotedCents(r.basisReturned - sliceBasis)
	// Basis attributed to recent taxable rollover vintages need not be spread
	// proportionally. Without an administrator's allocation, only the part
	// that cannot fit in the other slice is known to be covered.
	lower := quotedCents(max(0, r.recaptureAmount-otherBasis))
	upper := min(r.recaptureAmount, sliceBasis)
	attributed := lower
	if n := get(ex, "eligibleRecaptureAmount"); !nullish(n) {
		attributed = number(n)
		if attributed < lower || attributed > upper {
			for i, event := range elements(get(p.input, "events")) {
				if int(benefitAmount(event, "year")) == year && int(benefitAmount(event, "month")) == month {
					panic(&validation.Error{Path: fmt.Sprintf("householdBenefits.accounts[%d].events[%d].rothCashPayout.penaltyException.eligibleRecaptureAmount", p.accountIndex, i), Message: fmt.Sprintf("the plan’s allocated recent taxable rollover basis must be between $%.2f and $%.2f for this qualifying portion", lower, upper)})
				}
			}
		}
	}
	return min(claimed, quotedCents(earnings+attributed))
}

func optionalText(v value) string {
	if nullish(v) {
		return ""
	}
	return text(v)
}
