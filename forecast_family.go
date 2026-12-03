package engine

import (
	"github.com/KameronKales/planfi-cli/internal/projection"
	"math"
	"sort"
)

type forecastTaxSplit struct {
	Taxable     float64 `json:"taxable"`
	Traditional float64 `json:"traditional"`
	Roth        float64 `json:"roth"`
}
type forecastEarnerStatus struct {
	Name       string  `json:"name"`
	Age        float64 `json:"age"`
	Retired    bool    `json:"isRetired"`
	Working    bool    `json:"isWorking"`
	Salary     float64 `json:"effectiveSalary"`
	WorkStatus string  `json:"workStatus"`
}
type forecastYear struct {
	perEarnerFlat                                                               []float64
	perEarnerTax                                                                []forecastTaxSplit
	statuses                                                                    []forecastEarnerStatus
	events                                                                      []any
	tax                                                                         forecastTaxSplit
	salary, flatSalary, wages, taxMonthly, spend, ongoingSurvivor, retiredShare float64
	retiredCount                                                                int
}
type forecastFamily struct {
	bills           projection.BudgetExpenseMonths
	enteredSalary   bool
	earners, events []forecastObject
	age, retirement float64
	shares          []float64
	years           map[int]*forecastYear
	input           forecastObject
}

func newForecastFamily(input forecastObject) forecastFamily {
	f := forecastFamily{input: input, bills: projection.NewBudgetExpenseMonths(input.obj("budgetExpenseSchedule")), earners: input.arr("earners"), events: input.arr("lifeEvents"), age: input.f("age"), retirement: input.f("retirementAge", 65), years: make(map[int]*forecastYear)}
	if f.retirement == 0 {
		f.retirement = 65
	}
	if len(f.earners) == 0 {
		return f
	}
	f.age = math.Inf(-1)
	offset := math.Inf(-1)
	sumW := 0.0
	allocation := input.obj("spendingAllocation")
	custom, _ := allocation["customShares"].([]any)
	for i, e := range f.earners {
		f.age = max(f.age, e.f("age"))
		offset = max(offset, e.f("retirementAge")-e.f("age"))
		weight := 1.0
		switch allocation.s("method") {
		case "proportional":
			weight = e.f("annualSalary")
		case "custom":
			if len(custom) == len(f.earners) {
				weight, _ = custom[i].(float64)
			}
		}
		sumW += weight
		f.shares = append(f.shares, weight)
	}
	for i := range f.shares {
		if sumW == 0 {
			f.shares[i] = 1 / float64(len(f.shares))
		} else {
			f.shares[i] /= sumW
		}
	}
	f.retirement = f.age + offset
	return f
}
func forecastEarner(earner forecastObject, events []forecastObject, i, year int) (forecastEarnerStatus, float64, float64) {
	age := earner.f("age") + float64(year)
	state := forecastEarnerStatus{Name: earner.s("name"), Age: age, Retired: age >= earner.f("retirementAge"), WorkStatus: earner.s("workStatus")}
	if state.Retired {
		state.WorkStatus = "retired"
		return state, 0, 0
	}
	grow := 1 + earner.f("annualSalaryGrowthRate")
	salary := earner.f("annualSalary") * jsPow(grow, float64(year))
	part := earner.f("partTimePercent", 50)
	flat := salary
	if state.WorkStatus == "not_working" {
		flat = 0
	} else if state.WorkStatus == "part_time" {
		flat *= part / 100
	}
	earningsStatus := state.WorkStatus
	replacement := math.NaN()
	for _, event := range events {
		if event.f("earnerIndex", -1) != float64(i) || event.f("year") > float64(year) {
			continue
		}
		p := event.obj("parameters")
		switch event.s("type") {
		case "earner_death", "earner_disability":
			replacement = 0
			if event.s("type") == "earner_disability" {
				replacement = p.f("ltdAnnualBenefit")
			}
			state.WorkStatus = "not_working"
			earningsStatus = state.WorkStatus
		case "quit_job":
			state.WorkStatus = "not_working"
			earningsStatus = state.WorkStatus
		case "part_time":
			state.WorkStatus = "part_time"
			earningsStatus = state.WorkStatus
			part = p.f("partTimePercent", 50)
		case "career_break":
			duration := p.f("duration", 1)
			if duration == 0 {
				duration = 1
			}
			if float64(year) < event.f("year")+duration {
				state.WorkStatus = "not_working"
				earningsStatus = state.WorkStatus
			} else {
				earningsStatus = "full_time"
			}
		case "return_to_work":
			state.WorkStatus = "full_time"
			earningsStatus = state.WorkStatus
		case "salary_change":
			if _, ok := p["newSalary"]; ok {
				salary = p.f("newSalary") * jsPow(grow, float64(year)-event.f("year"))
			}
		}
	}
	if earningsStatus == "not_working" {
		salary = 0
	} else if earningsStatus == "part_time" {
		salary *= part / 100
	}
	state.Salary = salary
	if !math.IsNaN(replacement) {
		state.Salary = replacement
		salary = 0
	}
	state.Working = state.Salary > 0
	return state, salary, flat
}
func forecastAccount(a forecastObject, account string, base, age, year, retirement float64) (float64, bool) {
	phases := a.arr("schedule" + account)
	if len(phases) > 0 {
		for i := len(phases) - 1; i >= 0; i-- {
			p := phases[i]
			if p.f("startAge") > age+year {
				continue
			}
			if p.b("stop") {
				return 0, false
			}
			if p.b("employerMatchOnly") {
				return 0, true
			}
			return p.f("amount", base), false
		}
		return base, false
	}
	scale := a.obj("scale" + account)
	if scale.b("enabled") {
		if _, ok := scale["afterYears"]; ok && year >= scale.f("afterYears") {
			return scale.f("newContribution"), scale.b("employerMatchOnly")
		}
		if scale.b("stopAtRetirement") && year >= retirement-age {
			return 0, false
		}
	}
	return base, false
}
func forecastTaxAccounts(e forecastObject, yr int, wages float64) forecastTaxSplit {
	age, retirement, year := e.f("age"), e.f("retirementAge"), float64(yr)
	t := forecastTaxSplit{}
	a := e.obj("taxAdvantagedAccounts")
	if a == nil || age+year >= retirement {
		return t
	}
	if a.b("has401k") && wages > 0 {
		base := a.f("employee401kContribution")
		election, matchOnly := forecastAccount(a, "401k", base, age, year, retirement)
		formula := a.s("employerMatchFormula")
		rate := map[string]float64{"100_3": .03, "100_4": .04, "100_3_50_5": .05, "50_6": .06, "100_6": .06}[formula]
		if matchOnly {
			election = wages * rate
			if (formula == "custom" || formula == "none") && a.f("employerMatch401k") > 0 {
				election = a.obj("scale401k").f("newContribution")
			}
		}
		deferral := min(wages, election)
		match := min(wages*rate, deferral)
		switch formula {
		case "none", "custom":
			match = 0
			if base > 0 {
				match = a.f("employerMatch401k") * deferral / base
			}
		case "50_6":
			match *= .5
		case "100_3_50_5":
			match = min(multiply(wages, .03), deferral) + multiply(min(multiply(wages, .02), max(0, deferral-multiply(wages, .03))), .5)
		}
		t.Traditional = deferral + match
		if a.b("hasAfterTax401k") {
			space := max(0, min(72000, wages)-t.Traditional)
			base := a.f("afterTax401kContribution")
			if base == 0 {
				base = space
			}
			requested, _ := forecastAccount(a, "AfterTax401k", base, age, year, retirement)
			value := min(requested, space)
			if a.b("afterTax401kAutoConvert") {
				t.Roth += value
			} else {
				t.Taxable += value
			}
		}
	}
	if a.b("hasIRA") {
		ira, _ := forecastAccount(a, "IRA", a.f("iraContribution"), age, year, retirement)
		switch {
		case a.b("enableBackdoorRoth") || a.s("iraType") == "roth":
			t.Roth += ira
		case a.s("iraType") == "both":
			t.Roth += ira / 2
			t.Traditional += ira / 2
		default:
			t.Traditional += ira
		}
	}
	if a.b("hasHSA") {
		hsa, _ := forecastAccount(a, "HSA", a.f("hsaContribution"), age, year, retirement)
		t.Traditional += hsa
	}
	return t
}
func forecastEventDescription(event forecastObject, name string) string {
	p := event.obj("parameters")
	switch event.s("type") {
	case "quit_job":
		return name + " stops working"
	case "part_time":
		return name + " goes part-time (" + forecastNumber(p.f("partTimePercent", 50)) + "%)"
	case "career_break":
		d := p.f("duration", 1)
		if d == 0 {
			d = 1
		}
		return name + " takes " + forecastNumber(d) + " year career break"
	case "return_to_work":
		return name + " returns to work"
	case "salary_change":
		if p.f("newSalary") != 0 {
			return name + "'s salary changes to " + forecastEventDollars(p.f("newSalary"))
		}
		return name + "'s salary changes"
	case "have_children":
		if p.f("spendingChange") != 0 {
			return "Have children (+" + forecastEventDollars(p.f("spendingChange")) + "/year)"
		}
		return "Have children"
	case "children_leave":
		if p.f("spendingChange") != 0 {
			return "Children leave home (-" + forecastEventDollars(math.Abs(p.f("spendingChange"))) + "/year)"
		}
		return "Children leave home"
	}
	return event.s("name")
}
func (f *forecastFamily) deceased(index int, elapsed float64) bool {
	for _, e := range f.events {
		if e.s("type") == "earner_death" && e.f("earnerIndex") == float64(index) && e.f("year") <= elapsed {
			return true
		}
	}
	return false
}

// Employment assumptions change annually. A retirement birthday within a
// year changes the funding share at the start of its first eligible month.
// workingMortgageIncome reports the monthly income ceiling for the interval
// beginning at month. Omitted wages preserve net-of-payments savings plans.
func (f *forecastFamily) workingMortgageIncome(month int) float64 {
	if len(f.earners) > 0 {
		return max(0, f.monthState(month).salary) / 12
	}
	if !f.enteredSalary {
		return math.Inf(1)
	}
	return max(0, f.input.f("annualSalary")*jsPow(1+f.input.f("annualSalaryGrowthRate"), float64(month/12))) / 12
}
func (f *forecastFamily) monthState(month int) *forecastYear {
	year := f.at(month / 12)
	state := year
	for i, e := range f.earners {
		elapsed := float64(month) / 12
		retired := !year.statuses[i].Retired && e.f("age")+elapsed+1e-9 >= e.f("retirementAge")
		dead := f.deceased(i, elapsed)
		if !retired && (!dead || f.deceased(i, float64(month/12))) {
			continue
		}
		if state == year {
			copyYear := *year
			copyYear.statuses = append([]forecastEarnerStatus(nil), year.statuses...)
			state = &copyYear
		}
		status := &state.statuses[i]
		t := year.perEarnerTax[i]
		state.taxMonthly -= (t.Taxable + t.Traditional + t.Roth) / 12
		state.tax.Taxable -= t.Taxable
		state.tax.Traditional -= t.Traditional
		state.tax.Roth -= t.Roth
		state.salary -= status.Salary
		status.Age = e.f("age") + float64(month)/12
		status.Working, status.Salary = false, 0
		if retired {
			status.Retired, status.WorkStatus = true, "retired"
			state.retiredCount++
			state.retiredShare += f.shares[i]
			state.flatSalary -= year.perEarnerFlat[i]
		}
		if dead {
			status.WorkStatus = "not_working"
		}
	}
	// Annual state includes events through the start of its modeled year.
	// Apply a death inside this year starting in its first eligible month.
	for _, evt := range f.events {
		if evt.s("type") != "earner_death" || evt.f("year") <= float64(month/12) || evt.f("year") > float64(month)/12+1e-9 {
			continue
		}
		if state == year {
			copyYear := *year
			state = &copyYear
		}
		params := evt.obj("parameters")
		state.spend *= params.f("survivorSpendingFactor", 1)
		state.ongoingSurvivor += max(0, params.f("ssSurvivorAnnualBenefit"))
	}
	return state
}

func (f *forecastFamily) at(year int) *forecastYear {
	if cached := f.years[year]; cached != nil {
		return cached
	}
	y := &forecastYear{spend: f.input.f("desiredAnnualSpend"), statuses: []forecastEarnerStatus{}, events: []any{}}
	sorted := append([]forecastObject(nil), f.events...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].f("year") < sorted[j].f("year") })
	for i, e := range f.earners {
		status, wages, flat := forecastEarner(e, sorted, i, year)
		dead := f.deceased(i, float64(year))
		if dead {
			status.WorkStatus, status.Salary, status.Working, wages = "not_working", 0, false, 0
		}
		y.statuses = append(y.statuses, status)
		y.salary += status.Salary
		y.wages += wages
		y.flatSalary += flat
		y.perEarnerFlat = append(y.perEarnerFlat, flat)
		if status.Retired {
			y.retiredCount++
			y.retiredShare += f.shares[i]
		}
		var t forecastTaxSplit
		if !dead {
			t = forecastTaxAccounts(e, year, wages)
		}
		y.perEarnerTax = append(y.perEarnerTax, t)
		y.tax.Taxable += t.Taxable
		y.tax.Roth += t.Roth
		y.tax.Traditional += t.Traditional
		y.taxMonthly += t.Traditional + t.Roth + t.Taxable
	}
	y.taxMonthly /= 12
	for _, event := range sorted {
		if event.f("year") > float64(year) {
			continue
		}
		p := event.obj("parameters")
		if event.s("type") == "have_children" || event.s("type") == "children_leave" {
			if delta := p.f("spendingChange"); delta != 0 {
				y.spend += delta
			} else {
				y.spend *= 1 + p.f("spendingChangePercent")/100
			}
		}
	}
	for _, event := range sorted {
		if event.f("year") <= float64(year) && event.s("type") == "earner_death" {
			p := event.obj("parameters")
			y.spend *= p.f("survivorSpendingFactor", 1)
			y.ongoingSurvivor += max(0, p.f("ssSurvivorAnnualBenefit"))
		}
	}
	y.spend = max(0, y.spend)
	for _, event := range f.events {
		if event.f("year") != float64(year) {
			continue
		}
		i := int(event.f("earnerIndex"))
		name := "Person " + forecastNumber(float64(i+1))
		if i >= 0 && i < len(f.earners) && f.earners[i].s("name") != "" {
			name = f.earners[i].s("name")
		}
		y.events = append(y.events, map[string]any{"earnerName": name, "eventType": event.s("type"), "description": forecastEventDescription(event, name)})
	}
	f.years[year] = y
	return y
}
func forecastMonthly(account forecastObject, year int, age float64) (float64, bool) {
	phases := account.arr("contributionSchedule")
	if len(phases) > 0 {
		for i := len(phases) - 1; i >= 0; i-- {
			p := phases[i]
			if p.f("startAge") <= age {
				if p.b("stop") {
					return 0, false
				}
				if _, ok := p["amount"]; ok {
					return p.f("amount") / 12, false
				}
				break
			}
		}
	} else if after := account.f("scaleBackAfterYears"); after != 0 && float64(year) >= after {
		return account.f("scaleBackMonthlyContribution", account.f("monthlyContribution")), true
	}
	return account.f("monthlyContribution"), true
}
func (f *forecastFamily) brokerage(year int, age float64) (stocks, cash float64) {
	s := f.input.obj("stocks")
	stocks, grows := forecastMonthly(s, year, age)
	cash = f.input.obj("cash").f("monthlyContribution")
	if len(f.earners) > 0 {
		factor := 1.0
		y := f.monthState(int(math.Round((age - f.age) * 12)))
		if len(f.events) > 0 && y.flatSalary > 0 {
			factor = max(0, y.salary/y.flatSalary)
		}
		return stocks * factor, cash * factor
	}
	if grows {
		stocks *= jsPow(1+f.input.f("annualSalaryGrowthRate"), float64(year))
	}
	return stocks, cash
}
func forecastBench(age int) float64 {
	ages := [...]int{30, 35, 40, 45, 50, 55, 60, 67}
	multiples := [...]float64{1, 2, 3, 4, 6, 7, 8, 10}
	if age < ages[0] {
		return 0
	}
	for i := 1; i < len(ages); i++ {
		if age < ages[i] {
			fraction := float64(age-ages[i-1]) / float64(ages[i]-ages[i-1])
			return multiples[i-1] + float64(fraction*(multiples[i]-multiples[i-1]))
		}
	}
	return 10
}
