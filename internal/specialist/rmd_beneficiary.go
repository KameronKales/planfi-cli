package specialist

import "time"

type rmdDetermination struct {
	table, assumption string
	divisor, required float64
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
