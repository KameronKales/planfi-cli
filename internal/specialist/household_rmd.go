package specialist

import "math"

// Each account is held separately from brokerage and cash. January RMDs
// precede all growth and deposits; end-of-month voluntary draws follow them.
type iraAccountMonth struct {
	id                                                        string
	birthYear                                                 int
	balance, employee, employer, gross, grossToday, voluntary float64
}

type iraMonth struct {
	calendarYear                                                                             int
	accounts                                                                                 []iraAccountMonth
	balance, employee, employer, gross, grossToday, voluntary, unmet, tax, spending, deposit float64
}

type retirementSchedule struct {
	start, end, base             int
	employee, employer, increase float64
}

type iraAccount struct {
	id                         string
	birth, rmdAge, sourceIndex int
	balance, growth            float64
	schedules                  []retirementSchedule
}

func quotedCents(amount float64) float64 { return math.Round(amount*100) / 100 }

// Difference between consecutive rounded year-to-date amounts ensures twelve
// monthly installments post exactly the specified annual amount to the cent.
func installment(annual float64, month int) float64 {
	return quotedCents(quotedCents(annual*float64(month)/12) - quotedCents(annual*float64(month-1)/12))
}

func (ctx *evaluation) householdIRAs(plan value, months int) []iraMonth {
	cfg := get(plan, "householdRmd")
	if !truth(cfg) {
		return nil
	}
	firstYear := int(number(get(cfg, "firstCalendarYear")))
	inflation := number(get(plan, "inflationRate"))
	withdrawals := get(cfg, "withdrawals")
	// Existing plans retain RC24 rounding. For explicitly modeled accounts,
	// reconcile each reported December closing balance before calculating its RMD.
	reconcileAccounts := !nullish(withdrawals)
	inputs := elements(get(cfg, "accounts"))
	earners := elements(get(plan, "earners"))
	events := coalesce(get(plan, "lifeEvents"), func() value { return arrayOf() })
	accounts := make([]iraAccount, len(inputs))
	rows := make([]iraMonth, months+1)
	rows[0].calendarYear = firstYear
	rows[0].accounts = make([]iraAccountMonth, len(inputs))
	for i, input := range inputs {
		a := &accounts[i]
		if !nullish(get(input, "id")) || !nullish(get(input, "sourceEarnerId")) || !nullish(get(input, "contributions")) {
			reconcileAccounts = true
		}
		a.sourceIndex = -1
		if source := get(input, "sourceEarnerId"); !nullish(source) {
			for index, earner := range earners {
				if get(earner, "id") == source {
					a.sourceIndex = index
					break
				}
			}
		}
		if id := get(input, "id"); !nullish(id) {
			a.id = text(id)
		}
		birth := number(get(input, "birthYear"))
		a.birth = int(birth)
		a.rmdAge = int(number(call(ctx.rmd_rmdAgeForBirthYear, birth)))
		a.balance = number(get(input, "priorDecemberBalance"))
		a.growth = math.Pow(1+number(get(input, "annualReturn")), 1.0/12)
		for _, s := range elements(get(input, "contributions")) {
			rate := 0.
			if v := get(s, "annualIncreaseRate"); !nullish(v) {
				rate = number(v)
			}
			base := firstYear
			if v := get(s, "amountBaseYear"); !nullish(v) {
				base = int(number(v))
			}
			a.schedules = append(a.schedules, retirementSchedule{base: base,
				start: int(number(get(s, "startYear"))), end: int(number(get(s, "endYear"))),
				employee: number(get(s, "annualEmployee")), employer: number(get(s, "annualEmployer")), increase: rate,
			})
		}
		rows[0].accounts[i] = iraAccountMonth{id: a.id, birthYear: a.birth, balance: a.balance}
		rows[0].balance += a.balance
	}

	assumptions := map[int]value{}
	for _, item := range elements(get(cfg, "annualTaxAssumptions")) {
		assumptions[int(number(get(item, "year")))] = item
	}
	var status value
	var ordinary, baseTax float64
	tax := func(distributions float64) float64 {
		return number(call(ctx.federal_tax_federalTax, math.Max(0, ordinary+distributions), status))
	}
	var distributedYTD, taxYTD, rmdCredit float64
	for m := 1; m <= months; m++ {
		ctx.checkContext()
		row := &rows[m]
		yearIndex, month := (m-1)/12, (m-1)%12+1
		year := firstYear + yearIndex
		row.calendarYear = year
		inflationFactor := math.Pow(1+inflation, float64(yearIndex))
		if month == 1 {
			status = get(cfg, "filingStatus")
			other := get(cfg, "otherOrdinaryIncome")
			if override, ok := assumptions[year]; ok {
				if s := get(override, "filingStatus"); !nullish(s) {
					status = s
				}
				if amount := get(override, "otherOrdinaryIncome"); !nullish(amount) {
					other = amount
				}
			}
			ordinary = number(other) - number(get(federal_tax_STANDARD_DEDUCTION_2026, status))
			baseTax = tax(0)
			distributedYTD, taxYTD, rmdCredit = 0, 0, 0
		}
		row.accounts = make([]iraAccountMonth, len(accounts))
		for i := range accounts {
			a := &accounts[i]
			owner := &row.accounts[i]
			owner.id, owner.birthYear = a.id, a.birth
			if age := year - a.birth; month == 1 && age >= a.rmdAge {
				divisor := number(call(ctx.rmd_distributionPeriod, float64(age)))
				balance := a.balance
				if reconcileAccounts {
					balance = quotedCents(balance)
				}
				owner.gross = min(balance, quotedCents(balance/divisor))
				owner.grossToday = quotedCents(owner.gross / inflationFactor)
				a.balance = max(0, a.balance-owner.gross)
				row.gross += owner.gross
				row.grossToday += owner.grossToday
			}
			// An explicit contribution schedule replaces the linked workplace election.
			// Retirement and death also stop scheduled contributions for linked workers.
			employee, employer, working := 0., 0., true
			if a.sourceIndex >= 0 {
				employee, employer, working = ctx.linkedWorkplace(earners[a.sourceIndex], a.sourceIndex, float64(yearIndex), float64(m-1)/12, events)
				if len(a.schedules) == 0 {
					owner.employee = installment(employee, month)
					owner.employer = installment(employer, month)
				}
			}
			for _, s := range a.schedules {
				if !working || year < s.start || year > s.end {
					continue
				}
				factor := math.Pow(1+s.increase, float64(year-s.base))
				owner.employee += installment(s.employee*factor, month)
				owner.employer += installment(s.employer*factor, month)
			}
			row.employee += owner.employee
			row.employer += owner.employer
			a.balance = a.balance*a.growth + owner.employee + owner.employer
		}

		if !nullish(withdrawals) && year >= int(number(get(withdrawals, "startYear"))) && year <= int(number(get(withdrawals, "endYear"))) {
			rmdCredit += row.gross
			target := installment(number(get(withdrawals, "annualGrossTarget"))*inflationFactor, month)
			credit := min(rmdCredit, target)
			rmdCredit = quotedCents(rmdCredit - credit)
			row.drawProRata(accounts, quotedCents(target-credit))
		}
		for i, a := range accounts {
			row.accounts[i].balance = quotedCents(a.balance)
			if reconcileAccounts {
				row.balance += row.accounts[i].balance
			} else {
				row.balance += a.balance
			}
		}
		gross := row.gross + row.voluntary
		if gross > 0 {
			distributedYTD += gross
			newTaxYTD := quotedCents(tax(distributedYTD) - baseTax)
			row.tax = quotedCents(newTaxYTD - taxYTD)
			taxYTD = newTaxYTD
		}
		row.deposit = quotedCents(gross - row.tax)
	}
	return rows
}

// Allocate whole cents across all accounts in input order. Rounding cumulative
// shares gives the final eligible account the residual cent without overdrafts.
func (r *iraMonth) drawProRata(accounts []iraAccount, target float64) {
	if target <= 0 {
		return
	}
	available := 0.
	for _, a := range accounts {
		available += quotedCents(a.balance)
	}
	available = quotedCents(available)
	funded := min(target, available)
	r.unmet = quotedCents(target - funded)
	if funded <= 0 {
		return
	}
	r.voluntary = funded
	var cumulative, allocated float64
	for i := range accounts {
		a := &accounts[i]
		cumulative += quotedCents(a.balance)
		through := quotedCents(funded * cumulative / available)
		draw := quotedCents(through - allocated)
		a.balance = max(0, a.balance-draw)
		r.accounts[i].voluntary = draw
		allocated = through
	}
}

func (r iraMonth) writeForecast(row *object, period []iraMonth) {
	numeric := get(row, "_num").(*object)
	set(numeric, "rmdCalendarYear", float64(r.calendarYear))
	set(numeric, "rmdAccountBalance", r.balance)
	set(numeric, "rmdGross", r.gross)
	set(numeric, "rmdGrossToday", r.grossToday)
	set(numeric, "rmdVoluntaryWithdrawal", r.voluntary)
	set(numeric, "rmdUnmetWithdrawalTarget", r.unmet)
	set(numeric, "rmdEmployeeContribution", r.employee)
	set(numeric, "rmdEmployerContribution", r.employer)
	set(numeric, "rmdFederalTax", r.tax)
	set(numeric, "rmdSpending", r.spending)
	set(numeric, "rmdCashDeposit", r.deposit)
	// For annual reports, owner balances are December closes and flows are
	// annual totals, just like the household numeric series.
	details := arrayOf()
	for i, a := range r.accounts {
		var employee, employer, gross, grossToday, voluntary float64
		for _, month := range period {
			o := month.accounts[i]
			employee += o.employee
			employer += o.employer
			gross += o.gross
			grossToday += o.grossToday
			voluntary += o.voluntary
		}
		entry := objectOf(entry{"accountIndex", float64(i)}, entry{"birthYear", float64(a.birthYear)}, entry{"age", float64(r.calendarYear - a.birthYear)},
			entry{"accountBalance", a.balance}, entry{"employeeContribution", employee},
			entry{"employerContribution", employer}, entry{"gross", gross}, entry{"grossToday", grossToday}, entry{"voluntaryWithdrawal", voluntary})
		if a.id != "" {
			set(entry, "id", a.id)
		}
		details.items = append(details.items, entry)
	}
	set(row, "rmdAccounts", details)
}

// Apply distributed cash to consumption, including spending previously capped by
// the withdrawal policy, before drawing on brokerage or depositing the excess.
func (r *iraMonth) fund(withdrawal, gap float64) (float64, float64) {
	r.spending = min(r.deposit, math.Floor((gap+withdrawal)*100)/100)
	fromGap := min(r.spending, gap)
	fromPortfolio := r.spending - fromGap
	r.deposit = quotedCents(r.deposit - r.spending)
	return withdrawal - fromPortfolio, gap - fromGap
}
