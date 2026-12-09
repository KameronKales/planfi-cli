package specialist

import (
	"math"
	"strconv"
	"time"
)

type rmdDetermination struct {
	table, assumption string
	divisor, required float64
}

// RMDLifetimeDivisorTenths returns the IRS Pub. 590-B lifetime table ("II" or "III")
// and distribution period in exact tenths of a year for an owner attained age in 73..120.
// When soleSpouse is true and the spouse attained age (0..120) is more than 10 years
// younger than the owner, Joint and Last Survivor Table II is selected; otherwise
// Uniform Lifetime Table III is selected.
func RMDLifetimeDivisorTenths(ownerAge int, soleSpouse bool, spouseAge int) (table string, divisorTenths int64, ok bool) {
	if ownerAge < 73 || ownerAge > 120 {
		return "", 0, false
	}
	if soleSpouse {
		if spouseAge < 0 || spouseAge > 120 {
			return "", 0, false
		}
		if ownerAge-spouseAge > 10 {
			return "II", int64(jointLifeTenths[ownerAge-73][spouseAge]), true
		}
	}
	v := readProperty(rmd_UNIFORM_LIFETIME_TABLE, strconv.Itoa(ownerAge))
	return "III", int64(math.Round(number(v) * 10)), true
}

// RMDSingleLifeDivisorTenths returns the IRS Pub. 590-B Table I (Single Life
// Expectancy, 26 CFR §1.401(a)(9)-9(b)) distribution period in exact tenths of a
// year for an attained age in 0..120.
func RMDSingleLifeDivisorTenths(age int) (table string, divisorTenths int64, ok bool) {
	if age < 0 || age > 120 {
		return "", 0, false
	}
	v := readProperty(inherited_ira_SINGLE_LIFE_TABLE, strconv.Itoa(age))
	return "I", int64(math.Round(number(v) * 10)), true
}

// The ages attained on birthdays in the distribution year determine both
// eligibility and the table entry. The return filing status is independent.
func (ctx *evaluation) determineRMD(age, year int, beneficiary value) rmdDetermination {
	d := rmdDetermination{table: "III", assumption: "unspecified", divisor: number(ctx.rmd_distributionPeriod(float64(age)))}
	if nullish(beneficiary) {
		return d
	}
	d.assumption = text(get(beneficiary, "designation"))
	if d.assumption != "sole_spouse" {
		return d
	}
	if until := get(beneficiary, "throughYear"); !nullish(until) && year > int(number(until)) {
		d.assumption = "not_sole_spouse"
		return d
	}
	birth, _ := time.Parse(time.DateOnly, text(get(beneficiary, "spouseBirthDate"))) // validated at input
	spouseAge := year - birth.Year()
	if age-spouseAge > 10 {
		d.table = "II"
		d.divisor = float64(jointLifeTenths[min(age, 120)-73][min(spouseAge, 120)]) / 10
	}
	return d
}
