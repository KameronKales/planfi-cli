package engine

import (
	"github.com/KameronKales/planfi-cli/internal/projection"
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
// Each expense uses only funds remaining after preceding withdrawals and goals.
func (e *forecastGoalEvent) debit(balance float64, observe bool) float64 {
	if observe {
		e.observed = true
		e.available = max(0, balance)
	}
	return balance - min(max(0, balance), e.Deduction)
}

type educationYear struct{ starting, ending, contribution float64 }

type forecastGoals struct {
	growth         float64
	purchases      *projection.Purchases
	separate       bool
	lifestyleGoals []forecastObject
	education      []educationYear
	byYear         map[int][]forecastGoalEvent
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

func newForecastGoals(input forecastObject, baseAge float64, horizon ...int) (*forecastGoals, error) {
	family, account := input.obj("familyGoals"), input.obj("educationAccount")
	g := &forecastGoals{growth: account.f("annualGrowthRate", .05), separate: account.b("enabled") && account.s("netWorthTreatment") == "separate", lifestyleGoals: family.arr("lifestyleGoals"), byYear: make(map[int][]forecastGoalEvent)}
	homeGrowth := .03
	if homes := input.arr("realEstate"); len(homes) > 0 {
		homeGrowth = homes[0].f("annualAppreciationRate", .03)
	}
	items, _ := family["lifestyleGoals"].([]any)
	g.purchases = projection.NewPurchases(items, baseAge, homeGrowth)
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
		amount := g.purchases.Funding(i).Target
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
