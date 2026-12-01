package projection

import (
	"math"

	"github.com/KameronKales/planfi-cli/internal/jsmath"
)

// CareSchedule describes a specified care episode. Costs and coverage increase
// on each care anniversary. A policy day is 1/365 of a modeled year.
type CareSchedule struct {
	CurrentAge, StartAge, Duration, AnnualCost, CostGrowth    float64
	AnnualPremium, PremiumYears, AnnualBenefit, BenefitGrowth float64
	BenefitYears, WaitingDays                                 float64
}

func CareFromInput(m map[string]any) CareSchedule {
	if m == nil {
		return CareSchedule{}
	}
	num := func(m map[string]any, key string, fallback float64) float64 {
		if v, ok := m[key].(float64); ok {
			return v
		}
		return fallback
	}
	defaultCost := 70000.0
	switch m["careType"] {
	case "nursing_home":
		defaultCost = 120000
	case "custodial_home":
		defaultCost = 75000
	}
	c := CareSchedule{CurrentAge: num(m, "currentAge", 0), StartAge: num(m, "careStartAge", 84), Duration: num(m, "careDurationYears", 3), AnnualCost: num(m, "annualCareCostToday", defaultCost), CostGrowth: num(m, "careInflationRealRate", .015)}
	if m["strategy"] == "traditional" || m["strategy"] == "hybrid" {
		p, _ := m["policy"].(map[string]any)
		c.AnnualPremium = num(p, "annualPremium", 0)
		c.PremiumYears = num(p, "premiumPayYears", 0)
		c.AnnualBenefit = num(p, "annualBenefit", 0)
		c.BenefitGrowth = num(p, "inflationProtectionPct", 0)
		c.BenefitYears = num(p, "benefitPeriodYears", 0)
		c.WaitingDays = num(p, "eliminationPeriodDays", 90)
	}
	return c
}

// CoveredCareYears returns the eligible portion of the interval measured from
// care onset. Positive benefit duration counts payable years after the wait.
func CoveredCareYears(from, to, waitDays, benefitYears float64) float64 {
	begin := waitDays / 365
	if benefitYears > 0 {
		to = min(to, begin+benefitYears)
	}
	return max(0, to-max(from, begin))
}

// MonthlyCost charges the part of the episode in the next modeled month.
// Successive differences of accrued cents reconcile with the yearly cost even
// when the annual amount cannot be divided into twelve equal penny amounts.
func (c CareSchedule) MonthlyCost(age float64) float64 {
	const month = 1. / 12
	roundCents := func(v float64) float64 { return math.Round(v*100) / 100 }
	premium := func(at float64) float64 {
		return roundCents(c.AnnualPremium * min(c.PremiumYears, max(0, at-c.CurrentAge)))
	}
	cost := premium(age+month) - premium(age)
	from, to := max(0, age-c.StartAge), min(c.Duration, age+month-c.StartAge)
	for from+1e-10 < to {
		y := math.Floor(from + 1e-10)
		end := min(y+1, to)
		yearsOfGrowth := c.StartAge + y - c.CurrentAge
		gross := c.AnnualCost * jsmath.Pow(1+c.CostGrowth, yearsOfGrowth)
		covered := min(gross, c.AnnualBenefit*jsmath.Pow(1+c.BenefitGrowth, yearsOfGrowth))
		accrued := func(t float64) float64 {
			return roundCents(gross*(t-y) - covered*CoveredCareYears(y, t, c.WaitingDays, c.BenefitYears))
		}
		cost += accrued(end) - accrued(from)
		from = end
	}
	return max(0, roundCents(cost))
}

// CareFunding allocates one month's uncovered care and policy premiums once.
// The working share is a separate incremental expense; the retired share and
// bridge premiums are fixed obligations outside the ordinary withdrawal cap.
type CareFunding struct {
	Working, RetiredHealth, CashNeed float64
}

func MonthlyCareFunding(cost, bridge, retiredShare float64) CareFunding {
	working := math.Round(cost*(1-retiredShare)*100) / 100
	return CareFunding{Working: working, RetiredHealth: cost - working + bridge}
}

// Reserve takes the working share from available investments before optional
// goals. Any remainder can draw household cash after retirement spending.
func (c *CareFunding) Reserve(investments float64) float64 {
	paid := min(c.Working, max(0, investments))
	c.CashNeed = c.Working - paid
	return investments - paid
}
