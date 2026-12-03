package specialist

import (
	"time"
)

// The named recipient's asset enters after this month's opening assets grow
// and before month-end distributions. The transfer itself never creates cash.
type inheritedWorkplaceReceipt struct {
	date                                        time.Time
	value, basis, deathRequired, deathSatisfied float64
}

func readInheritedWorkplaceReceipt(roth value) *inheritedWorkplaceReceipt {
	raw := get(get(roth, "beneficiary"), "receipt")
	if nullish(raw) {
		return nil
	}
	date, _ := time.Parse(time.DateOnly, text(get(raw, "date")))
	return &inheritedWorkplaceReceipt{date: date, value: benefitAmount(raw, "value"), basis: benefitAmount(raw, "basis"), deathRequired: benefitAmount(raw, "deathYearUnpaidMinimum")}
}

func (p *benefitPosition) settleInheritedReceipt(ctx *evaluation, r *benefitRow, year, month int, available float64) float64 {
	s := p.inheritedReceipt
	if s == nil || year != s.date.Year() || month != int(s.date.Month()) {
		return available
	}
	p.rothBasis = s.basis
	p.rothBalance = s.value
	r.receivedValue, r.receivedBasis = s.value, s.basis
	p.beginBeneficiaryRothYear(ctx, year, month)
	return quotedCents(available + s.value)
}

// The participant's unpaid death-year amount is separate from the first
// beneficiary year. Only the plan-confirmed portion charged to this retained
// asset is reported here. Cash paid above it is still an ordinary distribution.
func (p *benefitPosition) inheritedDue(ctx *evaluation, year, month int, available, elected float64) float64 {
	s := p.inheritedReceipt
	if s == nil {
		return beneficiaryRothDue(ctx, p, year, month, available, elected)
	}
	close := time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC)
	if close.Before(s.date) {
		return 0
	}
	if year != p.beneficiary.calendar.Death.Year() {
		return beneficiaryRothDue(ctx, p, year, month, available, elected)
	}
	// On an accelerated terminal deadline, allocate the disbursement to the
	// participant obligation first. Its dollars cannot also be credited to the
	// beneficiary's residual terminal requirement.
	remaining := quotedCents(max(0, s.deathRequired-s.deathSatisfied))
	gross := elected
	if month == 12 {
		gross = max(gross, min(available, remaining))
	}
	b := p.beneficiary
	if b.deadline == year {
		b.required = quotedCents(b.satisfied + max(0, available-remaining))
		if month == 12 {
			gross = max(gross, available)
		}
		b.satisfied = quotedCents(b.satisfied + max(0, gross-remaining))
	}
	s.deathSatisfied = quotedCents(s.deathSatisfied + min(gross, remaining))
	return quotedCents(gross - elected)
}
