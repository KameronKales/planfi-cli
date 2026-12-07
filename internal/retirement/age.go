package retirement

import (
	"math"
	"time"
)

// Age59AndHalf returns the corresponding day six calendar months after the
// 59th birthday, using the last day when that month has no corresponding day.
func Age59AndHalf(birth time.Time) time.Time {
	first := time.Date(birth.Year()+59, birth.Month()+6, 1, 0, 0, 0, 0, time.UTC)
	lastDay := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(birth.Day(), lastDay)-1)
}

// Age70AndHalf returns the corresponding day six calendar months after the
// 70th birthday, clamping to month-end when that month has fewer days.
func Age70AndHalf(birth time.Time) time.Time {
	last := time.Date(birth.Year()+70, birth.Month()+7, 0, 0, 0, 0, 0, time.UTC)
	return time.Date(last.Year(), last.Month(), min(last.Day(), birth.Day()), 0, 0, 0, 0, time.UTC)
}

// RetirementEntitlementMonth maps a fixed claiming age to its calendar month.
// A worker first entitled at 62 must be 62 for the entire month.
func RetirementEntitlementMonth(birth time.Time, startAge float64) time.Time {
	month := time.Date(birth.Year(), birth.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, int(math.Round(12*startAge)), 0)
	if startAge > 62 && birth.Day() == 1 {
		return month.AddDate(0, -1, 0)
	}
	if startAge == 62 && birth.Day() > 2 {
		return month.AddDate(0, 1, 0)
	}
	return month
}

// January 1 births use the preceding cohort. Age is attained the day before
// the birthday, including the preceding month for births on its first day.
func FullRetirementMonth(birth time.Time) time.Time {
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

// MonthsBetween counts complete calendar-month boundaries.
func MonthsBetween(from, to time.Time) int {
	return (to.Year()-from.Year())*12 + int(to.Month()) - int(from.Month())
}

// ReducedRetirementDollars applies POMS RS 00615.101 to a dime-rounded PIA,
// then lowers the gross monthly payment to the whole dollar (RS 00601.020).
func ReducedRetirementDollars(piaCents int64, months int) int64 {
	numerator, denominator := int64(180-months), int64(180)
	if months > 36 {
		numerator, denominator = int64(192-(months-36)), 240
	}
	dimes := piaCents / 10
	return (dimes/denominator*numerator + dimes%denominator*numerator/denominator) / 10
}

// QualifiedWorkplaceRothByAge applies the age and five-taxable-year tests for
// a living participant’s age-based qualified designated Roth distribution.
func QualifiedWorkplaceRothByAge(birth, payment time.Time, firstContributionYear int) bool {
	return firstContributionYear > 0 && payment.Year()-firstContributionYear >= 5 && !payment.Before(Age59AndHalf(birth))
}
