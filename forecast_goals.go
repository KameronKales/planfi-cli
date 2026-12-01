package engine

import (
	"math"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

type forecastGoalEvent struct {
	Name, Type        string
	Amount, Deduction float64
	LifestyleIndex    int
	available         float64
	observed          bool
}

// debit observes the brokerage dollars available at the actual posting point.
// The next event sees the balance after this deduction, even when it is negative.
func (e *forecastGoalEvent) debit(balance float64, observe bool) float64 {
	if observe {
		e.observed = true
		e.available = max(0, balance)
	}
	return balance - e.Deduction
}

type educationYear struct{ starting, ending, contribution float64 }

type forecastGoals struct {
	baseAge, growth, homeGrowth float64
	separate                    bool
	lifestyleGoals              []forecastObject
	education                   []educationYear
	byYear                      map[int][]forecastGoalEvent
}

// The household forecast calls the same tax calculators exposed by the API.
func forecastSpecialist(name string, input forecastObject) (forecastObject, error) {
	normalized, err := validation.Normalize(name, map[string]any(input))
	if err != nil {
		return nil, err
	}
	result, err := specialist.Calculate(name, normalized)
	if err != nil {
		return nil, err
	}
	obj, _ := result.(map[string]any)
	return forecastObject(obj), nil
}

func forecastScheduledMonthly(account forecastObject, age float64) float64 {
	var active forecastObject
	for _, phase := range account.arr("contributionSchedule") {
		if phase.f("startAge") > age {
			break
		}
		active = phase
	}
	if active.b("stop") {
		return 0
	}
	if active["amount"] != nil {
		return active.f("amount") / 12
	}
	return account.f("monthlyContribution")
}

func goalName(goal forecastObject, fallback string) string {
	if name := goal.s("name"); name != "" {
		return name
	}
	return fallback
}

func purchaseTarget(g forecastObject) float64 {
	switch g.s("type") {
	case "vehicle":
		return g.f("downPayment")
	case "vacation_property":
		return g.f("downPaymentSavings")
	default:
		return g.f("totalCost")
	}
}

func newForecastGoals(input forecastObject, baseAge float64, horizon ...int) (*forecastGoals, error) {
	family, account := input.obj("familyGoals"), input.obj("educationAccount")
	g := &forecastGoals{baseAge: baseAge, growth: account.f("annualGrowthRate", .05), homeGrowth: .03, separate: account.b("enabled") && account.s("netWorthTreatment") == "separate", lifestyleGoals: family.arr("lifestyleGoals"), byYear: make(map[int][]forecastGoalEvent)}
	if homes := input.arr("realEstate"); len(homes) > 0 {
		g.homeGrowth = homes[0].f("annualAppreciationRate", .03)
	}
	tuition := func(kid forecastObject, year float64) float64 {
		return multiply(kid.f("collegeAnnualWithdrawal"), jsPow(1+account.f("collegeCostInflationRate"), year))
	}
	kids := family.arr("kids")
	costs := map[float64]float64{}
	for _, kid := range kids {
		for i := 0; i < 4; i++ {
			year := kid.f("plannedAgeAtBirth") + 18 - baseAge + float64(i)
			if year >= 0 {
				costs[year] += tuition(kid, year)
			}
		}
	}
	shortfalls := map[float64]float64{}
	if account.b("enabled") {
		balance := account.f("initialBalance")
		if opt := account.obj("optimization"); opt != nil {
			res, err := forecastSpecialist("account-529-optimization", opt)
			if err != nil {
				return nil, err
			}
			balance += res.obj("superfunding").f("giftTaxFreeAmount")
		}
		last := int(input.f("years"))
		if len(horizon) > 0 {
			last = max(last, horizon[0])
		}
		for year := 0; year <= last; year++ {
			starting := balance
			contribYear := year
			if g.separate {
				contribYear = max(0, year-1)
			}
			age := baseAge + float64(contribYear)
			contribution := 0.0
			if !g.separate || year > 0 {
				if age < account.f("contributionEndAge", math.Inf(1)) {
					contribution = forecastScheduledMonthly(account, age) * 12
				}
				balance += multiply(balance, g.growth) + contribution
			}
			cost := costs[float64(year)]
			funded := min(balance, cost)
			balance -= funded
			if cost > 0 {
				shortfalls[float64(year)] = cost - funded
			}
			g.education = append(g.education, educationYear{starting, balance, contribution})
		}
	}
	add := func(year float64, name, kind string, amount, deduction float64) *forecastGoalEvent {
		if year < 0 || year != math.Trunc(year) {
			return nil
		}
		y := int(year)
		g.byYear[y] = append(g.byYear[y], forecastGoalEvent{Name: name, Type: kind, Amount: amount, Deduction: deduction})
		return &g.byYear[y][len(g.byYear[y])-1]
	}
	for i, goal := range g.lifestyleGoals {
		var name string
		switch goal.s("type") {
		case "vacation_property":
			name = goalName(goal, "Vacation Property") + " - Down Payment"
		case "boat":
			name = goalName(goal, "Boat") + " - Purchase"
		case "vehicle":
			name = goalName(goal, "Vehicle") + " - Down Payment"
		case "renovation":
			name = goalName(goal, "Renovation")
		default:
			continue
		}
		amount := purchaseTarget(goal)
		if e := add(goal.f("purchaseAge")-baseAge, name, "purchase", amount, amount); e != nil {
			e.LifestyleIndex = i
		}
	}
	for _, kid := range kids {
		name := goalName(kid, "Child")
		birth := kid.f("plannedAgeAtBirth") - baseAge
		care, end := kid.f("annualChildcareCost"), kid.f("childcareEndAge", 5)
		if care > 0 && end > 0 {
			draw := care
			if kid.b("childcareCDCCEligible") || kid.b("childcareCTCEligible") || kid.f("dependentCareFSAContribution") > 0 {
				status := input.obj("fundingWaterfall").s("filingStatus")
				if status == "" {
					status = "single"
				}
				children13, children17 := 0., 0.
				if kid.b("childcareCDCCEligible") {
					children13 = 1
				}
				if kid.b("childcareCTCEligible") {
					children17 = 1
				}
				res, err := forecastSpecialist("childcare-tax-offsets", forecastObject{"filingStatus": status, "householdAGI": input.f("annualSalary"), "numChildrenUnder13": children13, "numChildrenUnder17": children17, "annualChildcareCost": care, "dependentCareFSAContribution": kid.f("dependentCareFSAContribution")})
				if err != nil {
					return nil, err
				}
				draw = max(0, res.f("netChildcareCost"))
			}
			for age := 0; float64(age) < end; age++ {
				add(birth+float64(age), name+" - Childcare (age "+strconv.Itoa(age)+")", "childcare", care, draw)
			}
		}
		for i := 0; i < 4; i++ {
			year := kid.f("plannedAgeAtBirth") + 18 - baseAge + float64(i)
			cost := costs[year]
			shortfall, ok := shortfalls[year]
			if !ok {
				shortfall = cost
			}
			fraction := 0.
			if cost > 0 {
				fraction = shortfall / cost
			}
			amount := tuition(kid, year)
			add(year, name+" - College Year "+strconv.Itoa(i+1), "college", amount, amount*fraction)
		}
		wedding := kid.f("plannedAgeAtBirth") + kid.f("weddingAgeOfKid")
		add(wedding-baseAge, name+" - Wedding", "wedding", kid.f("weddingBudget"), kid.f("weddingBudget"))
		add(wedding+kid.f("houseDownYearsPostWedding")-baseAge, name+" - House Down Payment", "house_down_payment", kid.f("houseDownPayment"), kid.f("houseDownPayment"))
	}
	return g, nil
}

func (g *forecastGoals) events(year int) []forecastGoalEvent { return g.byYear[year] }
func (g *forecastGoals) educationBalance(year, month int) (float64, bool) {
	if !g.separate {
		return 0, false
	}
	row := g.education[year]
	if year == 0 && month == 0 {
		return row.starting, true
	}
	if month == 0 {
		return row.ending, true
	}
	t := float64(month) / 12
	return multiply(row.ending, jsPow(1+g.growth, t)) + multiply(g.education[year+1].contribution, t), true
}

func (g *forecastGoals) lifestyle(t float64, monthly bool) (value, equityBoost, cashFlowImpact float64, details []any) {
	details = make([]any, 0, len(g.lifestyleGoals))
	multiplier := 12.
	if monthly {
		multiplier = 1
	}
	for _, goal := range g.lifestyleGoals {
		kind := goal.s("type")
		owned := t - (goal.f("purchaseAge") - g.baseAge)
		detail := forecastObject{"type": kind, "name": goalName(goal, kind), "currentValue": 0., "isOwned": owned >= 0}
		if id, ok := goal["id"]; ok {
			detail["id"] = id
		}
		if owned >= 0 {
			cost := goal.f("totalCost")
			payment := func(down float64) float64 {
				principal := max(0, cost-down)
				rate := goal.f("loanRate")
				term := goal.f("loanTermYears")
				if principal == 0 || rate <= 0 || term <= owned {
					return 0
				}
				return newForecastLoan(forecastObject{"principal": principal, "annualInterestRate": rate, "years": term}).required
			}
			var current float64
			switch kind {
			case "vacation_property":
				detail["name"] = goalName(goal, "Vacation Property")
				current = multiply(cost, jsPow(1+goal.f("annualAppreciationRate", .03), owned))
				annualMortgage := payment(goal.f("downPaymentSavings")) * 12
				net := goal.f("grossRevenueBase") * (1 - goal.f("managementFeePct"))
				fixed := goal.f("fixedCosts")
				cashFlowImpact += multiply((net-fixed-annualMortgage)/12, multiplier)
				detail["monthlyCost"] = fixed/12 + annualMortgage/12
				detail["monthlyIncome"] = net / 12
			case "boat", "vehicle":
				dep, expense := .05, goal.f("annualRunningCosts")
				label := "Boat"
				if kind == "vehicle" {
					dep = .15
					expense = goal.f("annualInsuranceMaintenance")
					label = "Vehicle"
				}
				current = multiply(cost, jsPow(1-goal.f("depreciationRate", dep), owned))
				cashFlowImpact -= multiply(expense/12, multiplier)
				if kind == "vehicle" {
					principal := max(0, cost-goal.f("downPayment")-goal.f("tradeInValue"))
					rate, term := goal.f("loanRate"), goal.f("loanTermYears")
					if principal > 0 && rate > 0 && owned < term {
						cashFlowImpact -= multiply(newForecastLoan(forecastObject{"principal": principal, "annualInterestRate": rate, "years": term}).required, multiplier)
					}
				}
				detail["name"] = goalName(goal, label)
				detail["monthlyCost"] = expense / 12
			case "renovation":
				if goal.b("increasesHomeValue") && goal.f("homeValueIncreasePct") > 0 {
					boost := math.Floor(cost*goal.f("homeValueIncreasePct")/100 + .5)
					current = multiply(boost, jsPow(1+g.homeGrowth, owned))
					equityBoost += current
				}
				detail["name"] = goalName(goal, "Renovation")
			default:
				continue
			}
			detail["currentValue"] = current
			if kind != "renovation" {
				value += current
			}
		}
		details = append(details, detail)
	}
	return
}
