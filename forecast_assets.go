package engine

import (
	"github.com/KameronKales/planfi-cli/internal/projection"
	"math"
)

type forecastLump struct {
	name, kind  string
	amount, pct float64
}

func forecastLumps(input forecastObject) map[float64][]forecastLump {
	out := make(map[float64][]forecastLump)
	for _, entry := range input.arr("lumpSumIncomes") {
		year := entry.f("year")
		out[year] = append(out[year], forecastLump{entry.s("name"), entry.s("type"), entry.f("amount"), entry.f("stocksPercent", 100)})
	}
	if a := input.f("inheritanceAmount"); input.b("hasInheritance") && a > 0 {
		year := input.f("inheritanceYear", 5)
		out[year] = append(out[year], forecastLump{"Inheritance", "inheritance", a, input.f("inheritanceStocksPct", 100)})
	}
	for _, event := range input.arr("lifeEvents") {
		if a := event.obj("parameters").f("lifeInsuranceLumpSum"); event.s("type") == "earner_death" && a > 0 {
			year := event.f("year")
			out[year] = append(out[year], forecastLump{"Life insurance payout", "life_insurance", a, 100})
		}
	}
	return out
}

func forecastSpeculative(assets []forecastObject, t, cashRate float64) (held, sales float64, details []any) {
	for _, a := range assets {
		exit := a.f("holdPeriodYears")
		loss := a.b("isCompleteLoss")
		if exit == 0 && !loss {
			exit = math.Inf(1)
		}
		name := a.s("name")
		value := 0.0
		switch {
		case t < exit:
			value = multiply(a.f("initialValue"), jsPow(1+a.f("annualGrowthRate"), t))
			held += value
		case loss:
			name += " (total loss)"
		default:
			proceeds := multiply(a.f("initialValue"), jsPow(1+a.f("annualGrowthRate"), exit))
			sales += multiply(proceeds, jsPow(1+cashRate, t-exit))
			name += " (sold)"
		}
		details = append(details, forecastObject{"name": name, "currentValue": forecastMoney(value)})
	}
	return
}

type forecastIncome struct {
	social     []forecastObject
	windows    []projection.BenefitWindow
	guaranteed forecastObject
	payment    projection.GuaranteedPayment
	care       projection.CareSchedule
}

func (v forecastIncome) ongoing(age float64, state *forecastYear) float64 {
	total := 0.0
	for i, s := range v.social {
		if v.windows[i].Active(age) {
			total += multiply(s.f("monthlyAmount"), 12)
		}
	}
	total += state.ongoingSurvivor
	g := v.guaranteed
	if g == nil {
		return total
	}
	prefix := "annuity"
	if g.s("mode") == "pension" {
		prefix = "pension"
	}
	start := g.f(prefix + "StartAge")
	fraction := v.payment.Fraction(age, start)
	age = v.payment.RecipientAge(age)
	if age >= start {
		total += fraction * multiply(g.f(prefix+"Monthly")*12, jsPow(1+g.f(prefix+"Cola"), math.Floor(age-start)))
	}
	return total
}
