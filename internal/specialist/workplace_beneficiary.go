package specialist

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

type beneficiaryRothState struct {
	calendar            retirement.WorkplaceBeneficiaryCalendar
	allocated           map[int]float64
	required, satisfied float64
	deadline            int
	receiptDate         time.Time
	initializedYear     int
}

func newBeneficiaryRothState(roth value) *beneficiaryRothState {
	b := get(roth, "beneficiary")
	if nullish(b) {
		return nil
	}
	parse := func(key string) time.Time { date, _ := time.Parse(time.DateOnly, text(get(b, key))); return date }
	s := &beneficiaryRothState{calendar: retirement.WorkplaceBeneficiaryCalendar{
		ParticipantBirth: parse("participantBirthDate"), Death: parse("deathDate"), RequiredBeginningDate: parse("requiredBeginningDate"),
		PlanAtDeath: text(get(b, "planAtDeath")), RecipientClass: text(get(b, "recipientClass")), Election: text(get(b, "election")),
		AdministratorDeadline: int(benefitAmount(get(b, "administratorSchedule"), "deadlineYear")),
	}, allocated: make(map[int]float64)}
	for _, entry := range elements(get(b, "planAllocatedMinimums")) {
		s.allocated[int(number(get(entry, "year")))] = number(get(entry, "amount"))
	}
	return s
}

func singleLifePeriod(age int) float64 {
	return number(get(inherited_ira_SINGLE_LIFE_TABLE, strconv.Itoa(min(120, max(0, age)))))
}

// Section 1.401(a)(9)-5(d). Spouses redetermine life expectancy annually;
// other individuals reduce the initial single-life period by one per year.
// After the RBD an individual can use the longer remaining period. An estate
// uses only the participant's remaining period in that case.
func (s beneficiaryRothState) denominator(year int) float64 {
	c := s.calendar
	first := c.Death.Year() + 1
	participant := singleLifePeriod(c.Death.Year()-c.ParticipantBirth.Year()) - float64(year-c.Death.Year())
	if c.RecipientClass == "estate" {
		return max(1, participant)
	}
	recipient := singleLifePeriod(first-c.RecipientBirth.Year()) - float64(year-first)
	if c.RecipientClass == "spouse" {
		recipient = singleLifePeriod(year - c.RecipientBirth.Year())
	}
	if c.AfterRBD() {
		recipient = max(recipient, participant)
	}
	return max(1, recipient)
}

// Prior December's balance is the denominator calculation's starting balance.
// Only the plan can allocate a mixed plan's aggregate RMD to its Roth source.
func (p *benefitPosition) beginBeneficiaryRothYear(_ *evaluation, year, month int) {
	s := p.beneficiary
	if s == nil || s.initializedYear == year {
		return
	}
	receiptYear, receiptMonth := s.receiptDate.Year(), int(s.receiptDate.Month())
	onReceipt := !s.receiptDate.IsZero() && year == receiptYear && month == receiptMonth
	if !s.receiptDate.IsZero() && (year < receiptYear || year == receiptYear && month < receiptMonth) || (month != 1 && !onReceipt) {
		return
	}
	s.initializedYear = year
	s.calendar.RecipientBirth = p.birth
	s.deadline = s.calendar.DeadlineYear()
	s.required, s.satisfied = 0, 0
	if s.deadline != 0 && year >= s.deadline {
		s.required = p.rothBalance
		return
	}
	if !s.calendar.HasAnnualMinimum(year) {
		return
	}
	if s.calendar.UsesPlanMinimum() || onReceipt {
		required, ok := s.allocated[year]
		if !ok && p.rothBalance > 0 {
			panic(&validation.Error{Path: fmt.Sprintf("householdBenefits.accounts[%d].designatedRoth.beneficiary.planAllocatedMinimums", p.accountIndex), Message: fmt.Sprintf("supply the administrator's planAllocatedMinimums amount for %d (including a documented zero) for this inherited Roth source; remaining plan obligations are separate", year)})
		}
		s.required = required
	} else {
		s.required = quotedCents(p.rothBalance / s.denominator(year))
	}
}

// Include actual cash elections once. Any unmet annual amount is paid at
// December month-end. A terminal payout includes the final month's earnings.
func beneficiaryRothDue(_ *evaluation, p *benefitPosition, year, month int, available, elected float64) float64 {
	s := p.beneficiary
	if s == nil {
		return 0
	}
	if s.deadline != 0 && year >= s.deadline {
		s.required = quotedCents(s.satisfied + available)
	}
	s.satisfied = quotedCents(s.satisfied + elected)
	due := 0.0
	if month == 12 {
		due = quotedCents(math.Min(max(0, available-elected), max(0, s.required-s.satisfied)))
		s.satisfied = quotedCents(s.satisfied + due)
	}
	return due
}
