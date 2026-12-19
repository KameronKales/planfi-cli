package planning

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	authorityEstimatedTax   = "IRC §6654(c)(2); IRC §7503"
	authorityRMD            = "IRC §401(a)(9); SECURE 2.0 §107"
	authorityACAOpenEnroll  = "45 CFR §155.410(e)(4)"
	authorityMedicareAEP    = "42 CFR §422.62(a)(2)"
	rmdTableIIIAge72Tenths  = 274
	rmdMinStatutoryStartAge = 72
	medicareAEPEligibleAge  = 64
)

// statutoryRMDAccountInput captures the minimum account and owner metadata
// needed to emit deterministic statutory RMD deadlines under IRC §401(a)(9)
// and SECURE 2.0 §107. PriorDec31Balances maps prior calendar year (distYear-1)
// to the account's known or unknown Dec 31 pretax balance.
type statutoryRMDAccountInput struct {
	AccountID          string
	AccountName        string
	OwnerID            string
	OwnerBirthDate     string
	PriorDec31Balances map[int]Balance
}

func sameUTCDate(a, b time.Time) bool {
	return a.Year() == b.Year() && a.Month() == b.Month() && a.Day() == b.Day()
}

func observedFixedHoliday(year int, month time.Month, day int) (actual, observed time.Time) {
	actual = time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	switch actual.Weekday() {
	case time.Saturday:
		observed = actual.AddDate(0, 0, -1)
	case time.Sunday:
		observed = actual.AddDate(0, 0, 1)
	default:
		observed = actual
	}
	return actual, observed
}

func nthWeekdayOfMonth(year int, month time.Month, weekday time.Weekday, n int) time.Time {
	first := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
	offset := (int(weekday) - int(first.Weekday()) + 7) % 7
	return time.Date(year, month, 1+offset+(n-1)*7, 0, 0, 0, 0, time.UTC)
}

func lastWeekdayOfMonth(year int, month time.Month, weekday time.Weekday) time.Time {
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC)
	offset := (int(last.Weekday()) - int(weekday) + 7) % 7
	return last.AddDate(0, 0, -offset)
}

// isDCLegalHoliday reports whether d is a District of Columbia legal holiday
// recognized under IRC §7503 (26 CFR §301.7503-1(b); D.C. Code §28-2701;
// 5 U.S.C. §6103), including Saturday/Sunday Fri/Mon observations and
// cross-year observation of Jan 1 on Dec 31.
func isDCLegalHoliday(d time.Time) (bool, string) {
	d = time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	y := d.Year()

	type fixedHoliday struct {
		month time.Month
		day   int
		name  string
	}
	fixed := []fixedHoliday{
		{time.January, 1, "New Year's Day"},
		{time.April, 16, "DC Emancipation Day"},
		{time.June, 19, "Juneteenth"},
		{time.July, 4, "Independence Day"},
		{time.November, 11, "Veterans Day"},
		{time.December, 25, "Christmas Day"},
	}
	for _, h := range fixed {
		actual, observed := observedFixedHoliday(y, h.month, h.day)
		if sameUTCDate(d, actual) {
			return true, h.name
		}
		if sameUTCDate(d, observed) {
			return true, h.name + " (observed)"
		}
	}
	// Cross-year observation: if (y+1)-01-01 falls on Saturday, y-12-31 is observed as New Year's Day.
	_, nextNYDObserved := observedFixedHoliday(y+1, time.January, 1)
	if sameUTCDate(d, nextNYDObserved) {
		return true, "New Year's Day (observed)"
	}

	// Inauguration Day (D.C. Code §28-2701; 5 U.S.C. §6103(c)): Jan 20 every
	// fourth year starting 1937, observed Monday Jan 21 when Jan 20 is Sunday
	// (not observed on Friday when Jan 20 is Saturday).
	if y >= 1937 && (y-1937)%4 == 0 {
		inaug := time.Date(y, time.January, 20, 0, 0, 0, 0, time.UTC)
		if sameUTCDate(d, inaug) {
			return true, "Inauguration Day"
		}
		if inaug.Weekday() == time.Sunday && sameUTCDate(d, inaug.AddDate(0, 0, 1)) {
			return true, "Inauguration Day (observed)"
		}
	}

	// Floating federal/DC legal holidays.
	switch {
	case sameUTCDate(d, nthWeekdayOfMonth(y, time.January, time.Monday, 3)):
		return true, "Martin Luther King Jr. Day"
	case sameUTCDate(d, nthWeekdayOfMonth(y, time.February, time.Monday, 3)):
		return true, "Washington's Birthday"
	case sameUTCDate(d, lastWeekdayOfMonth(y, time.May, time.Monday)):
		return true, "Memorial Day"
	case sameUTCDate(d, nthWeekdayOfMonth(y, time.September, time.Monday, 1)):
		return true, "Labor Day"
	case sameUTCDate(d, nthWeekdayOfMonth(y, time.October, time.Monday, 2)):
		return true, "Columbus Day"
	case sameUTCDate(d, nthWeekdayOfMonth(y, time.November, time.Thursday, 4)):
		return true, "Thanksgiving Day"
	}

	return false, ""
}

// rollForwardIRC7503 advances nominal forward day by day across weekends
// (Saturday/Sunday) and District of Columbia legal holidays until the next
// succeeding day that is not a Saturday, Sunday, or DC legal holiday.
func rollForwardIRC7503(nominal time.Time) (effective time.Time, shifted bool, reasons []string) {
	d := time.Date(nominal.Year(), nominal.Month(), nominal.Day(), 0, 0, 0, 0, time.UTC)
	start := d
	for {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			if !slices.Contains(reasons, "weekend") {
				reasons = append(reasons, "weekend")
			}
			d = d.AddDate(0, 0, 1)
			continue
		}
		if holiday, name := isDCLegalHoliday(d); holiday {
			if !slices.Contains(reasons, name) {
				reasons = append(reasons, name)
			}
			d = d.AddDate(0, 0, 1)
			continue
		}
		break
	}
	return d, !sameUTCDate(start, d), reasons
}

// statutoryEstimatedTaxDeadlines computes deterministic federal quarterly
// estimated tax installments under IRC §6654(c)(2) with exact IRC §7503
// weekend and DC legal holiday roll-forward for all installments whose
// effective due date falls within [from, through].
func statutoryEstimatedTaxDeadlines(
	from, through, asOf string,
	amountForQuarter func(taxYear, quarter int) Balance,
) ([]HouseholdDeadlineItem, error) {
	fromTime, throughTime, err := validateStatutoryWindow(from, through, asOf)
	if err != nil {
		return nil, err
	}

	type quarterSpec struct {
		quarter   int
		subtype   string
		yearDelta int
		month     time.Month
		day       int
	}
	quarters := []quarterSpec{
		{1, DeadlineSubtypeEstimatedTaxQ1, 0, time.April, 15},
		{2, DeadlineSubtypeEstimatedTaxQ2, 0, time.June, 15},
		{3, DeadlineSubtypeEstimatedTaxQ3, 0, time.September, 15},
		{4, DeadlineSubtypeEstimatedTaxQ4, 1, time.January, 15},
	}

	items := make([]HouseholdDeadlineItem, 0)
	for taxYear := fromTime.Year() - 1; taxYear <= throughTime.Year(); taxYear++ {
		for _, q := range quarters {
			nominal := time.Date(taxYear+q.yearDelta, q.month, q.day, 0, 0, 0, 0, time.UTC)
			effective, shifted, reasons := rollForwardIRC7503(nominal)
			effectiveStr := effective.Format(time.DateOnly)
			if effectiveStr < from || effectiveStr > through {
				continue
			}

			nominalStr := nominal.Format(time.DateOnly)
			statutoryDate := ""
			description := fmt.Sprintf("Federal Q%d %d estimated tax installment.", q.quarter, taxYear)
			if shifted {
				statutoryDate = nominalStr
				description = fmt.Sprintf(
					"Federal Q%d %d estimated tax installment shifted from %s under IRC §7503 (%s).",
					q.quarter, taxYear, nominalStr, strings.Join(reasons, ", "),
				)
			}

			status := deadlineStatusForDate(effectiveStr, asOf)
			severity := deadlineSeverityWithStatus(DeadlineSeverityWarning, status)
			var amount Balance
			if amountForQuarter != nil {
				amount = amountForQuarter(taxYear, q.quarter)
			}

			items = append(items, HouseholdDeadlineItem{
				ID:            fmt.Sprintf("estimated-tax:%04d-q%d", taxYear, q.quarter),
				Category:      DeadlineCategoryEstimatedTax,
				Subtype:       q.subtype,
				DueDate:       effectiveStr,
				StatutoryDate: statutoryDate,
				Status:        status,
				Severity:      severity,
				Title:         fmt.Sprintf("%d Q%d Federal Estimated Tax", taxYear, q.quarter),
				Description:   description,
				Amount:        amount,
				Source:        "statutory",
				Authority:     authorityEstimatedTax,
				TaxYear:       taxYear,
			})
		}
	}

	SortHouseholdDeadlines(items)
	return items, nil
}

// rmdBeginningAge returns the statutory RMD beginning age under IRC §401(a)(9)
// and SECURE 2.0 Act §107:
//   - 72 for birth year <= 1950
//   - 73 for birth year 1951..1959
//   - 75 for birth year >= 1960
func rmdBeginningAge(birthYear int) int {
	switch {
	case birthYear <= 1950:
		return 72
	case birthYear <= 1959:
		return 73
	default:
		return 75
	}
}

// rmdUniformDivisorTenths returns the IRS Pub. 590-B Table III (Uniform
// Lifetime Table, 26 CFR §1.401(a)(9)-9(c)) divisor in exact tenths of a year
// for attained age >= 72, reusing specialist.RMDLifetimeDivisorTenths for ages
// 73..120 (and 27.4 for age 72, 2.0 for age 120+).
func rmdUniformDivisorTenths(ownerAge int) (int64, bool) {
	if ownerAge < rmdMinStatutoryStartAge {
		return 0, false
	}
	if ownerAge == rmdMinStatutoryStartAge {
		return rmdTableIIIAge72Tenths, true
	}
	cappedAge := min(ownerAge, 120)
	_, divisorTenths, ok := specialist.RMDLifetimeDivisorTenths(cappedAge, false, 0)
	if !ok {
		return 0, false
	}
	return divisorTenths, true
}

// computeStatutoryRMDAmount computes exact-cent required gross RMD from a
// nonnegative prior December 31 balance using Table III and roundDivTenths
// (half-away-from-zero). Unknown prior balances remain unknown.
func computeStatutoryRMDAmount(ownerAge int, priorDec31Balance Balance) (Balance, int64, bool) {
	divisorTenths, ok := rmdUniformDivisorTenths(ownerAge)
	if !ok {
		return Balance{}, 0, false
	}
	bal, known := priorDec31Balance.Value()
	if !known || bal.Cents() < 0 {
		return Balance{}, divisorTenths, true
	}
	return KnownBalance(USDFromCents(roundDivTenths(bal.Cents(), divisorTenths))), divisorTenths, true
}

// statutoryRMDDeadlines emits deterministic IRS RMD deadlines under
// IRC §401(a)(9) and SECURE 2.0 §107 for the supplied accounts whose statutory
// due dates (April 1 of Y+1 for first distribution year first_year_rbd, and
// December 31 of Y for subsequent annual_rmd years) fall inside [from, through].
func statutoryRMDDeadlines(
	from, through, asOf string,
	accounts []statutoryRMDAccountInput,
) ([]HouseholdDeadlineItem, error) {
	fromTime, throughTime, err := validateStatutoryWindow(from, through, asOf)
	if err != nil {
		return nil, err
	}

	items := make([]HouseholdDeadlineItem, 0)
	for i, acct := range accounts {
		birth, err := validateHouseholdDeadlineCivilDate("birthDate", acct.OwnerBirthDate)
		if err != nil {
			return nil, contractjson.At("accounts", contractjson.At(fmt.Sprintf("%d", i), contractjson.At("birthDate", err)))
		}
		birthYear := birth.Year()
		startAge := rmdBeginningAge(birthYear)
		firstDistYear := birthYear + startAge

		minDistYear := max(firstDistYear, fromTime.Year()-1)
		maxDistYear := throughTime.Year()
		for distYear := minDistYear; distYear <= maxDistYear; distYear++ {
			var dueDate, subtype, title string
			if distYear == firstDistYear {
				dueDate = fmt.Sprintf("%04d-04-01", distYear+1)
				subtype = DeadlineSubtypeFirstYearRBD
				title = fmt.Sprintf("%d First-Year RMD (Required Beginning Date)", distYear)
			} else {
				dueDate = fmt.Sprintf("%04d-12-31", distYear)
				subtype = DeadlineSubtypeAnnualRMD
				title = fmt.Sprintf("%d Annual Required Minimum Distribution", distYear)
			}
			if dueDate < from || dueDate > through {
				continue
			}

			ownerAge := distYear - birthYear
			var priorBal Balance
			if acct.PriorDec31Balances != nil {
				priorBal = acct.PriorDec31Balances[distYear-1]
			}
			amount, divisorTenths, ok := computeStatutoryRMDAmount(ownerAge, priorBal)
			if !ok {
				continue
			}

			idKey := acct.AccountID
			source := "investment"
			if idKey == "" {
				idKey = acct.OwnerID
				source = "statutory"
			}
			if acct.AccountName != "" {
				title = fmt.Sprintf("%s — %s", title, acct.AccountName)
			}

			status := deadlineStatusForDate(dueDate, asOf)
			severity := deadlineSeverityWithStatus(DeadlineSeverityCritical, status)
			desc := fmt.Sprintf(
				"Distribution year %d (attained age %d, IRS Pub. 590-B Table III divisor %d.%d).",
				distYear, ownerAge, divisorTenths/10, divisorTenths%10,
			)

			items = append(items, HouseholdDeadlineItem{
				ID:          fmt.Sprintf("rmd:%s:%04d:%s", idKey, distYear, subtype),
				Category:    DeadlineCategoryRMD,
				Subtype:     subtype,
				DueDate:     dueDate,
				Status:      status,
				Severity:    severity,
				Title:       title,
				Description: desc,
				Amount:      amount,
				Source:      source,
				SourceID:    acct.AccountID,
				Owner:       acct.OwnerID,
				Authority:   authorityRMD,
				TaxYear:     distYear,
			})
		}
	}

	SortHouseholdDeadlines(items)
	return items, nil
}

// statutoryOpenEnrollmentDeadlines emits deterministic federal ACA Marketplace
// cutoffs (45 CFR §155.410(e)(4): Y-12-15 Jan 1 coverage cutoff and
// (Y+1)-01-15 final federal close) and Medicare Annual Election Period
// (42 CFR §422.62(a)(2): Y-12-07 strictly when any known owner attains age >= 64
// in year Y) falling within [from, through].
func statutoryOpenEnrollmentDeadlines(
	from, through, asOf string,
	owners []RMDOwnerInput,
) ([]HouseholdDeadlineItem, error) {
	fromTime, throughTime, err := validateStatutoryWindow(from, through, asOf)
	if err != nil {
		return nil, err
	}

	ownerBirthYears := make([]int, 0, len(owners))
	for i, owner := range owners {
		birth, err := validateHouseholdDeadlineCivilDate("birthDate", owner.BirthDate)
		if err != nil {
			return nil, contractjson.At("owners", contractjson.At(fmt.Sprintf("%d", i), contractjson.At("birthDate", err)))
		}
		ownerBirthYears = append(ownerBirthYears, birth.Year())
	}

	items := make([]HouseholdDeadlineItem, 0)

	// Federal ACA Marketplace open enrollment cutoffs (45 CFR §155.410(e)(4)).
	for cycleYear := fromTime.Year() - 1; cycleYear <= throughTime.Year(); cycleYear++ {
		planYear := cycleYear + 1

		dec15 := fmt.Sprintf("%04d-12-15", cycleYear)
		if dec15 >= from && dec15 <= through {
			status := deadlineStatusForDate(dec15, asOf)
			items = append(items, HouseholdDeadlineItem{
				ID:          fmt.Sprintf("open-enrollment:aca-jan1-cutoff:%04d", planYear),
				Category:    DeadlineCategoryOpenEnrollment,
				Subtype:     DeadlineSubtypeACAJan1CoverageCutoff,
				DueDate:     dec15,
				Status:      status,
				Severity:    deadlineSeverityWithStatus(DeadlineSeverityWarning, status),
				Title:       fmt.Sprintf("%d ACA Marketplace Jan 1 Coverage Cutoff", planYear),
				Description: fmt.Sprintf("Enroll by %s for %d-01-01 federal ACA Marketplace coverage.", dec15, planYear),
				Amount:      Balance{},
				Source:      "statutory",
				Authority:   authorityACAOpenEnroll,
				TaxYear:     planYear,
			})
		}

		jan15 := fmt.Sprintf("%04d-01-15", planYear)
		if jan15 >= from && jan15 <= through {
			status := deadlineStatusForDate(jan15, asOf)
			items = append(items, HouseholdDeadlineItem{
				ID:          fmt.Sprintf("open-enrollment:aca-final-close:%04d", planYear),
				Category:    DeadlineCategoryOpenEnrollment,
				Subtype:     DeadlineSubtypeACAFinalClose,
				DueDate:     jan15,
				Status:      status,
				Severity:    deadlineSeverityWithStatus(DeadlineSeverityWarning, status),
				Title:       fmt.Sprintf("%d ACA Marketplace Open Enrollment Close", planYear),
				Description: fmt.Sprintf("Final federal ACA Marketplace open enrollment close for %d coverage.", planYear),
				Amount:      Balance{},
				Source:      "statutory",
				Authority:   authorityACAOpenEnroll,
				TaxYear:     planYear,
			})
		}
	}

	// Medicare Annual Election Period (42 CFR §422.62(a)(2)): Dec 7 of year Y
	// strictly when any known owner attains age >= 64 in year Y.
	for year := fromTime.Year(); year <= throughTime.Year(); year++ {
		dec7 := fmt.Sprintf("%04d-12-07", year)
		if dec7 < from || dec7 > through {
			continue
		}
		eligible := false
		for _, birthYear := range ownerBirthYears {
			if year-birthYear >= medicareAEPEligibleAge {
				eligible = true
				break
			}
		}
		if !eligible {
			continue
		}
		planYear := year + 1
		status := deadlineStatusForDate(dec7, asOf)
		items = append(items, HouseholdDeadlineItem{
			ID:          fmt.Sprintf("open-enrollment:medicare-aep:%04d", year),
			Category:    DeadlineCategoryOpenEnrollment,
			Subtype:     DeadlineSubtypeMedicareAEP,
			DueDate:     dec7,
			Status:      status,
			Severity:    deadlineSeverityWithStatus(DeadlineSeverityWarning, status),
			Title:       fmt.Sprintf("%d Medicare Annual Election Period Close", planYear),
			Description: fmt.Sprintf("Medicare Annual Election Period (Oct 15 – Dec 7) close for %d coverage.", planYear),
			Amount:      Balance{},
			Source:      "statutory",
			Authority:   authorityMedicareAEP,
			TaxYear:     planYear,
		})
	}

	SortHouseholdDeadlines(items)
	return items, nil
}

func validateStatutoryWindow(from, through, asOf string) (fromTime, throughTime time.Time, err error) {
	fromTime, err = validateHouseholdDeadlineCivilDate("from", from)
	if err != nil {
		return time.Time{}, time.Time{}, contractjson.At("from", err)
	}
	throughTime, err = validateHouseholdDeadlineCivilDate("through", through)
	if err != nil {
		return time.Time{}, time.Time{}, contractjson.At("through", err)
	}
	span := civilDaySpan(fromTime, throughTime)
	if span < 0 {
		return time.Time{}, time.Time{}, contractjson.At("through", errors.New("through must be on or after from"))
	}
	if span > HouseholdDeadlinesMaxWindowDays {
		return time.Time{}, time.Time{}, contractjson.At("through", fmt.Errorf("window from %s through %s is %d days; maximum allowed is %d days", from, through, span, HouseholdDeadlinesMaxWindowDays))
	}
	if _, err := validateHouseholdDeadlineCivilDate("asOf", asOf); err != nil {
		return time.Time{}, time.Time{}, contractjson.At("asOf", err)
	}
	return fromTime, throughTime, nil
}
