package retirement

import "time"

// WorkplaceBeneficiaryCalendar describes one original beneficiary who retains
// the interest in the defined contribution plan. Dates and elections have
// been confirmed by the administrator; receiving a designated Roth subaccount
// alone does not establish that the participant's entire plan was Roth.
type WorkplaceBeneficiaryCalendar struct {
	ParticipantBirth, RecipientBirth, Death, RequiredBeginningDate time.Time
	PlanAtDeath, RecipientClass, Election                          string
	AdministratorDeadline                                          int
}

// ApplicableAgeYear is the year the participant would reach the statutory
// applicable age, also used for the sole surviving spouse's permitted delay.
func (c WorkplaceBeneficiaryCalendar) ApplicableAgeYear() int {
	birth := c.ParticipantBirth
	switch {
	case birth.Before(time.Date(1949, 7, 1, 0, 0, 0, 0, time.UTC)):
		return birth.AddDate(70, 6, 0).Year()
	case birth.Year() < 1951:
		return birth.Year() + 72
	default:
		return birth.Year() + RMDStartAge(float64(birth.Year()))
	}
}

func (c WorkplaceBeneficiaryCalendar) AfterRBD() bool {
	if c.PlanAtDeath != "all_roth" {
		return c.PlanAtDeath == "mixed_after_rbd"
	}
	return c.Death.Year() < 2024 && !c.RequiredBeginningDate.IsZero() && !c.Death.Before(c.RequiredBeginningDate)
}

// DeadlineYear returns the last calendar year for a complete payout, or zero
// if the applicable original beneficiary has only a lifetime schedule.
func (c WorkplaceBeneficiaryCalendar) DeadlineYear() int {
	switch c.Election {
	case "administrator_schedule":
		return c.AdministratorDeadline
	case "five_year":
		return c.Death.Year() + 5
	case "ten_year":
		return c.Death.Year() + 10
	}
	if c.RecipientClass == "minor_child" {
		return c.RecipientBirth.Year() + 21 + 10
	}
	return 0
}

func (c WorkplaceBeneficiaryCalendar) HasAnnualMinimum(year int) bool {
	if year <= c.Death.Year() || (c.DeadlineYear() != 0 && year >= c.DeadlineYear()) {
		return false
	}
	if c.Election == "administrator_schedule" || c.AfterRBD() {
		return true
	}
	switch c.Election {
	case "life_expectancy":
		return true
	case "spouse_delay", "spouse_as_employee":
		return year >= c.ApplicableAgeYear()
	default:
		return false
	}
}

func (c WorkplaceBeneficiaryCalendar) UsesPlanMinimum() bool {
	return c.Election == "administrator_schedule" || c.PlanAtDeath != "all_roth" || c.Election == "spouse_as_employee"
}
