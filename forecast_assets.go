package engine

import "math"

type forecastDebt struct{ balance, rate, minimum, extra, payoff float64 }

func (d forecastDebt) remaining(months float64) float64 {
	if months <= 0 || d.balance <= 0 {
		return max(0, d.balance)
	}
	payment := d.minimum + d.extra
	r := d.rate / 12
	if payment <= 0 {
		return multiply(d.balance, jsPow(1+r, months))
	}
	if r <= 0 {
		return max(0, d.balance-multiply(payment, months))
	}
	factor := jsPow(1+r, months)
	return max(0, multiply(d.balance, factor)-multiply(payment, (factor-1)/r))
}

func forecastPaymentFlows(debts []forecastDebt, start, months float64) (rollover, extra float64) {
	for _, d := range debts {
		active := min(months, max(0, d.payoff-start))
		payment := d.minimum + d.extra
		rollover += multiply(months-active, payment)
		extra += multiply(active, d.extra)
		if start < d.payoff && d.payoff <= start+months {
			rollover += max(0, payment-multiply(d.remaining(d.payoff-1), 1+d.rate/12))
		}
	}
	return
}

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
	social          []forecastObject
	guaranteed, ltc forecastObject
}

func (v forecastIncome) ongoing(age float64, state *forecastYear) float64 {
	total := 0.0
	for _, s := range v.social {
		if age >= s.f("startAge") {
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
	if age >= start {
		total += multiply(g.f(prefix+"Monthly")*12, jsPow(1+g.f(prefix+"Cola"), math.Floor(age-start)))
	}
	return total
}
func (v forecastIncome) careCost(age float64) float64 {
	l := v.ltc
	if l == nil {
		return 0
	}
	start, duration, base := l.f("careStartAge", 84), l.f("careDurationYears", 3), l.f("currentAge")
	insured := l.s("strategy") != "" && l.s("strategy") != "self_insure"
	p := l.obj("policy")
	cost := 0.0
	if age >= start && age < start+duration {
		defaultCost := 70000.0
		switch l.s("careType") {
		case "nursing_home":
			defaultCost = 120000
		case "custodial_home":
			defaultCost = 75000
		}
		cost = multiply(l.f("annualCareCostToday", defaultCost), jsPow(1+l.f("careInflationRealRate", .015), age-base))
		if age-start >= math.Floor(duration) {
			cost *= duration - math.Floor(duration)
		}
		if insured {
			benefit := multiply(p.f("annualBenefit"), jsPow(1+p.f("inflationProtectionPct"), age-base))
			if age == start {
				benefit *= max(0, (365-p.f("eliminationPeriodDays", 90))/365)
			}
			cost = max(0, cost-min(cost, benefit))
		}
	}
	if insured && age >= base && age < base+p.f("premiumPayYears") {
		cost += p.f("annualPremium")
	}
	return cost
}
