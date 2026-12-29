package specialist

import (
	"fmt"
	"math"
	"slices"
)

// Each account is held separately from brokerage and cash. Scheduled RMDs
// precede all growth and deposits; end-of-month voluntary draws follow them.
// Obligations stay in distribution-year order. Each month records the total
// applied by scheduled and voluntary withdrawals and the closing unpaid amount.
type rmdObligation struct {
	year, scheduleYear, scheduleMonth int
	due                               string
	amount, applied, remaining        float64
}

type iraAccountMonth struct {
	determination                                                        rmdDetermination
	obligations                                                          []rmdObligation
	id                                                                   string
	birthYear                                                            int
	balance, employee, employer, gross, grossToday, voluntary, converted float64
}

type basisMonth struct {
	owner                      string
	taxable, exempt, remaining float64
}

type rothBalance struct {
	id                 string
	balance, converted float64
}

// Withholding leaves the income before cash is credited. December settles the
// remaining baseline only; incremental IRA tax has its own existing posting.
type ordinaryIncomeMonth struct {
	basis                                                                              string
	gross, withheld, net, usedForSpending, liability, settlement, paid, refund, unpaid float64
}

type iraMonth struct {
	marketplace                                                                              marketplaceMonth
	gifts                                                                                    []charitablePayment
	giftYearMAGI                                                                             *float64
	ordered                                                                                  []orderedDraw
	orderedNet                                                                               float64
	medicare                                                                                 medicareMonth
	ss                                                                                       socialSecurityMonth
	income                                                                                   ordinaryIncomeMonth
	roth                                                                                     []rothBalance
	converted, unconverted, conversionTax, conversionExempt, rothTotal                       float64
	basis                                                                                    []basisMonth
	taxTreatment                                                                             string
	calendarYear                                                                             int
	accounts                                                                                 []iraAccountMonth
	balance, employee, employer, gross, grossToday, voluntary, unmet, tax, spending, deposit float64
}

type retirementSchedule struct {
	start, end, base             int
	employee, employer, increase float64
}

type iraAccount struct {
	deferFirst                 bool
	obligations                []rmdObligation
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

type seniorTax struct {
	treatment                                  string
	eligible                                   int
	aged, enhanced, threshold, rate, otherMAGI float64
}

// The ordinary brackets and age-based standard deduction use the fixed 2026 edition.
// Eligibility and expiration of the temporary deduction follow the payment tax year.
func (ctx *evaluation) seniorPolicy(input, status value, year int, income float64) seniorTax {
	policy := seniorTax{treatment: "base_only_2026"}
	if nullish(input) {
		return policy
	}
	policy.treatment = "age_aware_2026"
	cutoff := fmt.Sprintf("%04d-01-01", year-64) // Age is attained the day before the birthday.
	for _, date := range elements(get(input, "taxpayerBirthDates")) {
		if text(date) <= cutoff {
			policy.eligible++
		}
	}
	if policy.eligible == 0 {
		return policy
	}
	qualifier := "single"
	if status == "married_joint" {
		qualifier = "mfj"
	}
	figure := func(name string, q value) float64 {
		return number(get(ctx.tax_figures_getTaxFigure(name, float64(2026), q), "value"))
	}
	policy.aged = figure("additional_aged_standard_deduction", qualifier)
	if year >= 2025 && year <= 2028 {
		policy.enhanced = figure("enhanced_senior_deduction", undefined)
		policy.rate = figure("senior_deduction_phaseout_rate", undefined)
		policy.threshold = figure("senior_deduction_phaseout_start", qualifier)
		policy.otherMAGI = income
		if v := get(input, "otherMagi"); !nullish(v) {
			policy.otherMAGI = number(v)
		}
	}
	return policy
}

func (s seniorTax) deduction(distributed float64) float64 {
	reduction := s.rate * max(0, s.otherMAGI+distributed-s.threshold)
	return float64(s.eligible) * (s.aged + max(0, s.enhanced-reduction))
}

// annualOrdinaryTaxModel computes federal ordinary taxable income and tax for
// one tax year. Both householdIRAs and CompareRothConversions share this exact
// formula so bracket headroom and forecast replays agree to the cent.
type annualOrdinaryTaxModel struct {
	status        value
	grossOrdinary float64
	ordinary      float64
	policy        seniorTax
	ssYear        socialSecurityTaxYear
	rules         TaxRulesYear
}

func (m annualOrdinaryTaxModel) netOrdinaryBeforeFloor(distributions float64) (netBeforeFloor float64, ssTaxable float64) {
	_, ssTaxable = m.ssYear.taxable(m.grossOrdinary+distributions, m.status)
	added := distributions + ssTaxable
	return m.ordinary + added - m.policy.deduction(added), ssTaxable
}

func (m annualOrdinaryTaxModel) taxableIncome(distributions float64) float64 {
	netBeforeFloor, _ := m.netOrdinaryBeforeFloor(distributions)
	return math.Max(0, netBeforeFloor)
}

func (m annualOrdinaryTaxModel) federalTax(distributions float64) float64 {
	rules := m.rules
	if len(rules.OrdinaryBrackets) == 0 {
		resolved, err := ResolveTaxRulesYear(retirementTaxBaseYear, text(m.status), 0)
		if err != nil {
			return 0
		}
		rules = resolved
	}
	taxCents, err := rules.OrdinaryTaxCents(dollarsToCents(m.taxableIncome(distributions)))
	if err != nil {
		return 0
	}
	return float64(taxCents) / 100
}

func (ctx *evaluation) householdIRAs(plan value, months int, benefits []benefitMonth, projection *orderedProjection) []iraMonth {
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
	requestedMonths := months
	gifts := scheduledCharitablePayments(cfg, firstYear)
	order := orderedSources(cfg)
	pools := rothPools(cfg)
	var owners []string
	openingBasis := map[string]float64{}
	for _, input := range inputs {
		if amount := get(input, "openingNondeductibleBasis"); !nullish(amount) {
			owner := text(get(input, "ownerId"))
			owners = append(owners, owner)
			openingBasis[owner] = number(amount)
		}
	}
	annualBasis := len(owners) > 0 && len(order) == 0
	if annualBasis {
		months = ((months + 11) / 12) * 12
	}
	rows := make([]iraMonth, months+1)
	for _, owner := range owners {
		rows[0].basis = append(rows[0].basis, basisMonth{owner: owner, remaining: openingBasis[owner]})
	}
	for _, source := range order {
		draw := orderedDraw{orderedSource: source}
		if pool := pools[source.owner]; source.kind != "traditional" && pool != nil {
			draw.kind = "rothIRA"
			opening := pool.split(0, firstYear, 1, "", 0)
			draw.rothTaxation = &opening
		}
		rows[0].ordered = append(rows[0].ordered, draw)
	}
	rows[0].calendarYear = firstYear
	rows[0].accounts = make([]iraAccountMonth, len(inputs))
	destinations := map[string]int{}
	var growth []float64
	for _, input := range elements(get(cfg, "rothAccounts")) {
		id := text(get(input, "id"))
		destinations[id] = len(growth)
		growth = append(growth, math.Pow(1+number(get(input, "annualReturn")), 1.0/12))
		balance := number(get(input, "openingBalance"))
		rows[0].roth = append(rows[0].roth, rothBalance{id: id, balance: balance})
		rows[0].rothTotal += balance
	}
	scheduled := map[int][]value{}
	for _, event := range elements(get(cfg, "conversions")) {
		m := (int(number(get(event, "year")))-firstYear)*12 + int(number(get(event, "month")))
		scheduled[m] = append(scheduled[m], event)
	}

	for i, input := range inputs {
		a := &accounts[i]
		if !nullish(get(input, "id")) || !nullish(get(input, "sourceEarnerId")) || !nullish(get(input, "contributions")) {
			reconcileAccounts = true
		}
		a.deferFirst = truth(get(input, "deferFirstRmd"))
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
	var policy seniorTax
	var ordinary, baseTax, annualNet, annualWithheld float64
	var incomeBasis string
	var grossOrdinary float64
	var ssYear socialSecurityTaxYear
	var taxModel annualOrdinaryTaxModel
	tax := func(distributions float64) float64 {
		return taxModel.federalTax(distributions)
	}
	marketplace := newMarketplacePolicy(get(cfg, "marketplaceCoverage"))
	medicare := newMedicareLookback(get(cfg, "medicareSurcharges"))
	var distributedYTD, taxYTD, rmdCredit float64
	for m := 1; m <= months; m++ {
		ctx.checkContext()
		row := &rows[m]
		yearIndex, month := (m-1)/12, (m-1)%12+1
		year := firstYear + yearIndex
		row.calendarYear = year
		inflationFactor := math.Pow(1+inflation, float64(yearIndex))
		if month == 1 {
			for owner, pool := range pools {
				pool.beginExceptionYear(year)
				pool.unposted, pool.hasPosted = 0, false
				if projection != nil && pool.layered {
					pool.unposted = float64(projection.annual[rothOwnerYear{owner, year}]) / 100
					if pool.unposted > 0 {
						pool.creditConversion(year, pool.unposted)
					}
				}
			}
			status = get(cfg, "filingStatus")
			other := get(cfg, "otherOrdinaryIncome")
			filers := get(cfg, "seniorDeductions")
			funding := get(cfg, "incomeTaxFunding")
			if override, ok := assumptions[year]; ok {
				if v := get(override, "incomeTaxFunding"); !nullish(v) {
					funding = v
				}
				if v := get(override, "seniorDeductions"); !nullish(v) {
					filers = v
				}
				if s := get(override, "filingStatus"); !nullish(s) {
					status = s
				}
				if amount := get(override, "otherOrdinaryIncome"); !nullish(amount) {
					other = amount
				}
			}
			gross := number(other)
			incomeBasis = ""
			if !nullish(funding) {
				incomeBasis = text(get(funding, "incomeBasis"))
				annualWithheld = number(get(funding, "annualFederalWithholding"))
				if incomeBasis == "net" {
					gross = quotedCents(gross + annualWithheld)
				}
				annualNet = quotedCents(gross - annualWithheld)
			}
			grossOrdinary = gross
			ssYear = ctx.socialSecurityTaxYear(plan, get(funding, "socialSecurityTax"), yearIndex)
			rules, err := ResolveTaxRulesYear(retirementTaxBaseYear, text(status), 0)
			if err != nil {
				panic(failure{err.Error()})
			}
			ordinary = gross - float64(rules.StandardDeductionCents)/100
			policy = ctx.seniorPolicy(filers, status, year, gross)
			taxModel = annualOrdinaryTaxModel{status: status, grossOrdinary: grossOrdinary, ordinary: ordinary, policy: policy, ssYear: ssYear, rules: rules}
			if m == 1 {
				rows[0].taxTreatment = policy.treatment
			}
			baseTax = tax(0)
			distributedYTD, taxYTD, rmdCredit = 0, 0, 0
		}
		if incomeBasis != "" {
			row.ss = ssYear.months[month-1]
			row.income.basis = incomeBasis
			row.income.net = installment(annualNet, month)
			row.income.withheld = installment(annualWithheld, month)
			row.income.gross = quotedCents(row.income.net + row.income.withheld)
			if m == 1 {
				rows[0].income.basis = incomeBasis
			}
			if month == 12 {
				row.income.liability = quotedCents(baseTax)
				row.income.settlement = quotedCents(baseTax - annualWithheld - ssYear.withheld)
			}
		}
		row.marketplace = marketplace.bill(year, month)
		row.medicare = medicare.price(year, month)
		row.taxTreatment = policy.treatment
		row.accounts = make([]iraAccountMonth, len(accounts))
		for i := range accounts {
			a := &accounts[i]
			owner := &row.accounts[i]
			owner.id, owner.birthYear = a.id, a.birth
			age := year - a.birth
			if month == 1 && age >= a.rmdAge {
				owner.determination = ctx.determineRMD(age, year, get(inputs[i], "beneficiary"))
				balance := a.balance
				if reconcileAccounts || a.deferFirst {
					balance = quotedCents(balance)
				}
				required := min(balance, quotedCents(balance/owner.determination.divisor))
				owner.determination.required = required
				if a.deferFirst || gifts.accounts[a.id] {
					a.openObligation(year, age, required)
				} else {
					owner.gross = required
				}
			}
			// Scheduled RMDs are paid at the opening of their month. A dated
			// first-day trustee transfer is processed first; later gifts cannot
			// satisfy an obligation already paid to the household.
			payments := gifts.byAccountMonth[giftMonth{a.id, m}]
			for _, gift := range payments {
				if gift.date[8:] == "01" {
					row.postCharitablePayment(a, gift, year, month)
				}
			}
			if a.deferFirst || gifts.accounts[a.id] {
				owner.gross = a.applyRMD(quotedCents(a.balance), year, month, true)
			}
			if owner.gross > 0 {
				owner.grossToday = quotedCents(owner.gross / inflationFactor)
				a.balance = max(0, a.balance-owner.gross)
				row.gross += owner.gross
				row.grossToday += owner.grossToday
			}
			for _, gift := range payments {
				if gift.date[8:] != "01" {
					row.postCharitablePayment(a, gift, year, month)
				}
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
		for i := range accounts {
			a := &accounts[i]
			if len(a.obligations) > 0 {
				a.applyRMD(row.accounts[i].voluntary, year, month, false)
				row.accounts[i].obligations = slices.Clone(a.obligations)
				for j := range a.obligations {
					a.obligations[j].applied = 0
				}
			}
		}
		row.roth = slices.Clone(rows[m-1].roth)
		for i := range row.roth {
			row.roth[i].balance = quotedCents(row.roth[i].balance * growth[i])
			row.roth[i].converted = 0
		}
		if capture := ctx.RothCapture; capture != nil && capture.SourceID != "" && m == capture.Month {
			capture.captureConversionWindow(accounts, inputs)
		}
		for _, e := range scheduled[m] {
			for i := range accounts {
				a := &accounts[i]
				if a.id != text(get(e, "sourceId")) {
					continue
				}
				requested := number(get(e, "amount"))
				available := a.balance
				// Required distributions must be satisfied before converting.
				// This forecast satisfies each IRA's requirement separately.
				for _, ob := range a.obligations {
					if ob.remaining > 0 {
						available = 0
						break
					}
				}
				converted := min(requested, math.Floor((available+1e-9)*100)/100)
				a.balance -= converted
				row.accounts[i].converted += converted
				dest := &row.roth[destinations[text(get(e, "destinationId"))]]
				dest.balance = quotedCents(dest.balance + converted)
				dest.converted += converted
				row.converted += converted
				ownerID := text(get(inputs[i], "ownerId"))
				if pool := pools[ownerID]; converted > 0 && pool != nil && pool.layered {
					pool.hasPosted = true
					if projection != nil && projection.posted != nil {
						projection.posted[rothOwnerYear{ownerID, year}] += int64(math.Round(converted * 100))
					}
					reserved := min(pool.unposted, converted)
					pool.unposted = quotedCents(pool.unposted - reserved)
					if converted > reserved {
						pool.creditConversion(year, quotedCents(converted-reserved))
					}
				}
				row.unconverted += quotedCents(requested - converted)
			}
		}
		for _, dest := range row.roth {
			row.rothTotal += dest.balance
		}
		for i := range accounts {
			a := &accounts[i]
			row.accounts[i].balance = quotedCents(a.balance)
			if reconcileAccounts || a.deferFirst {
				row.balance += row.accounts[i].balance
			} else {
				row.balance += a.balance
			}
		}
		if annualBasis && month != 12 {
			continue
		}
		start := m
		if annualBasis {
			start = m - 11
			if capture := ctx.RothCapture; capture != nil && capture.SourceID != "" && m == 12 {
				capture.captureYearOnePreReconcile(firstYear, taxModel, baseTax, inputs, owners, openingBasis, rows[1:13], benefits, marketplace, medicare)
			}
			reconcileIRABasis(rows[start:m+1], inputs, owners, openingBasis)
		}
		for index := start; index <= m; index++ {
			flow := &rows[index]
			gross := flow.gross + flow.voluntary
			taxable := gross
			for _, owner := range flow.basis {
				taxable -= owner.exempt
			}
			taxable += flow.conversionExempt
			distributedYTD += taxable
			withoutConversion := quotedCents(tax(distributedYTD) - baseTax)
			distributedYTD += flow.converted - flow.conversionExempt
			newTaxYTD := quotedCents(tax(distributedYTD) - baseTax)
			flow.tax = quotedCents(newTaxYTD - taxYTD)
			flow.conversionTax = quotedCents(newTaxYTD - withoutConversion)
			taxYTD = newTaxYTD
			flow.deposit = quotedCents(gross - flow.tax + flow.conversionTax)
			// Benefits share this filing unit's cumulative brackets and deductions.
			// IRA withdrawals and conversions precede benefit payments within a month.
			if index < len(benefits) {
				for j := range benefits[index].accounts {
					b := &benefits[index].accounts[j]
					distributedYTD += b.taxable
					total := quotedCents(tax(distributedYTD) - baseTax)
					taxChange := quotedCents(total - taxYTD - b.tax)
					b.tax = quotedCents(b.tax + taxChange)
					b.cashChange = quotedCents(b.cashChange - taxChange)
					benefits[index].cashChange = quotedCents(benefits[index].cashChange - taxChange)
					taxYTD = total
				}
			}
			if len(order) > 0 && projection != nil && index < len(projection.needs) {
				flow.drawOrdered(projection.needs[index], order, accounts, pools, tax, &distributedYTD, &taxYTD, baseTax, month)
				if len(owners) > 0 {
					reconcileIRABasis(rows[index:index+1], inputs, owners, openingBasis)
				}
			}
			if flow.ss.elected {
				flow.ss.provisional, flow.ss.taxable = ssYear.taxable(grossOrdinary+distributedYTD, status)
			}
		}
		if capture := ctx.RothCapture; capture != nil && capture.SourceID != "" && m == 12 {
			capture.captureYearOnePostReconcile(rows[1:13], benefits)
		}
		if marketplace != nil && month == 12 && marketplace.hasCoveredMonthsInYear(year) {
			marketplace.settle(&row.marketplace, year, grossOrdinary+distributedYTD+ssYear.gross+ssYear.exemptInterest, tax(distributedYTD))
		}
		if month == 12 && (medicare != nil || gifts.years[year]) {
			_, taxableSocial := ssYear.taxable(grossOrdinary+distributedYTD, status)
			magi := medicare.record(year, status, grossOrdinary+ssYear.exemptInterest+taxableSocial, distributedYTD)
			if gifts.years[year] {
				row.giftYearMAGI = &magi
			}
		}
	}
	return rows[:requestedMonths+1]
}

func reconcileIRABasis(year []iraMonth, accounts []value, owners []string, basis map[string]float64) {
	for _, owner := range owners {
		var denominator float64
		gross := make([]float64, len(year))
		conversions := make([]float64, len(year))
		for i, account := range accounts {
			if text(get(account, "ownerId")) != owner {
				continue
			}
			denominator += year[len(year)-1].accounts[i].balance
			for month, row := range year {
				conversions[month] += row.accounts[i].converted
				flow := row.accounts[i].gross + row.accounts[i].voluntary + row.accounts[i].converted
				gross[month] += flow
				denominator += flow
			}
		}
		opening := basis[owner]
		ratio := 0.
		if denominator > 0 {
			ratio = min(1, opening/denominator)
		}
		var ytd, alreadyExempt float64
		for i, amount := range gross {
			ytd += amount
			totalExempt := quotedCents(ytd * ratio)
			exempt := quotedCents(totalExempt - alreadyExempt)
			if amount > 0 {
				year[i].conversionExempt += quotedCents(exempt * conversions[i] / amount)
			}
			remaining := quotedCents(opening - totalExempt)
			year[i].basis = append(year[i].basis, basisMonth{owner, quotedCents(amount - exempt), exempt, remaining})
			alreadyExempt = totalExempt
		}
		basis[owner] = quotedCents(opening - alreadyExempt)
	}

}

// Keep unpaid prior obligations visible across deadlines. The first and second
// obligations are both scheduled on April 1 of the second year. Later years
// return to January. All dates precede growth and end-of-month contributions.
func (a *iraAccount) openObligation(year, age int, required float64) {
	a.obligations = slices.DeleteFunc(a.obligations, func(o rmdObligation) bool { return o.remaining == 0 })
	o := rmdObligation{year: year, scheduleYear: year, scheduleMonth: 1,
		due: fmt.Sprintf("%04d-12-31", year), amount: required, remaining: required}
	if !a.deferFirst {
		a.obligations = append(a.obligations, o)
		return
	}
	switch age - a.rmdAge {
	case 0:
		o.scheduleYear, o.scheduleMonth = year+1, 4
		o.due = fmt.Sprintf("%04d-04-01", year+1)
	case 1:
		o.scheduleMonth = 4
	}
	a.obligations = append(a.obligations, o)
}

// Actual withdrawals meet this account's oldest unpaid obligation first.
// Voluntary withdrawals can satisfy an obligation before its scheduled date.
func (a *iraAccount) applyRMD(available float64, year, month int, scheduled bool) float64 {
	applied := 0.
	for i := range a.obligations {
		o := &a.obligations[i]
		if scheduled && (year < o.scheduleYear || year == o.scheduleYear && month < o.scheduleMonth) {
			continue
		}
		payment := min(o.remaining, quotedCents(available-applied))
		o.remaining = quotedCents(o.remaining - payment)
		o.applied = quotedCents(o.applied + payment)
		applied = quotedCents(applied + payment)
	}
	return applied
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
	r.writeCharitablePayments(row, period)
	r.writeOrderedForecast(row, period)
	r.medicare.writeForecast(row, period)
	r.marketplace.writeForecast(row, period)
	set(row, "rmdTaxTreatment", r.taxTreatment)
	numeric := get(row, "_num").(*object)
	if r.income.basis != "" || r.income.paid != 0 || r.income.unpaid != 0 {
		set(row, "rmdIncomeBasis", r.income.basis)
		var gross, withheld, net, base, paid, refund, incremental float64
		for _, month := range period {
			cash := month.income
			gross += cash.gross
			withheld += cash.withheld
			net += cash.net
			base += cash.liability
			paid += cash.paid
			refund += cash.refund
			incremental += month.tax
		}
		set(numeric, "incomeGross", quotedCents(gross))
		set(numeric, "incomeWithheld", quotedCents(withheld))
		set(numeric, "incomeNet", quotedCents(net))
		set(numeric, "incomeBaselineLiability", quotedCents(base))
		set(numeric, "incomeTotalLiability", quotedCents(base+incremental))
		set(numeric, "incomeSettlementPaid", quotedCents(paid))
		set(numeric, "incomeRefund", quotedCents(refund))
		set(numeric, "incomeTaxUnpaid", r.income.unpaid)
		if r.ss.elected {
			if r.ss.adjustment != nil {
				r.ss.adjustment.write(row, r.ss.monthIndex)
			}
			if r.ss.work != nil {
				r.ss.work.write(row, period)
			}
			var grossSS, withheldSS float64
			for _, m := range period {
				grossSS += m.ss.gross
				withheldSS += m.ss.withheld
			}
			set(numeric, "ssGrossBenefits", quotedCents(grossSS))
			set(numeric, "ssWithholding", quotedCents(withheldSS))
			set(numeric, "ssAnnualBenefits", r.ss.annualBenefits)
			set(numeric, "ssProvisionalIncome", r.ss.provisional)
			set(numeric, "ssTaxableBenefits", r.ss.taxable)
		}
	}
	set(numeric, "rmdCalendarYear", float64(r.calendarYear))
	set(numeric, "rmdAccountBalance", r.balance)
	set(numeric, "rmdGross", r.gross)
	set(numeric, "rmdGrossToday", r.grossToday)
	set(numeric, "rmdVoluntaryWithdrawal", r.voluntary)
	set(numeric, "rmdUnmetWithdrawalTarget", r.unmet)
	set(numeric, "rmdEmployeeContribution", r.employee)
	set(numeric, "rmdEmployerContribution", r.employer)
	set(numeric, "rmdFederalTax", r.tax)
	set(numeric, "rmdSpending", quotedCents(r.spending+r.orderedNet))
	set(numeric, "rmdCashDeposit", r.deposit)
	// For annual reports, owner balances are December closes and flows are
	// annual totals, just like the household numeric series.
	if len(r.roth) > 0 {
		dest := arrayOf()
		var converted, unconverted, tax float64
		for _, m := range period {
			converted += m.converted
			unconverted += m.unconverted
			tax += m.conversionTax
		}
		for i, b := range r.roth {
			var credited float64
			for _, m := range period {
				credited += m.roth[i].converted
			}
			dest.items = append(dest.items, objectOf(entry{"id", b.id}, entry{"balance", b.balance}, entry{"credited", quotedCents(credited)}))
		}
		set(row, "rmdRothAccounts", dest)
		set(numeric, "rothConverted", quotedCents(converted))
		set(numeric, "rothUnconverted", quotedCents(unconverted))
		set(numeric, "rothTaxFromCash", quotedCents(tax))
	}
	if len(r.basis) > 0 {
		details := arrayOf()
		for i, o := range r.basis {
			var exempt, taxable float64
			for _, month := range period {
				exempt += month.basis[i].exempt
				taxable += month.basis[i].taxable
			}
			details.items = append(details.items, objectOf(entry{"ownerId", o.owner}, entry{"taxable", quotedCents(taxable)}, entry{"nontaxable", quotedCents(exempt)}, entry{"remaining", o.remaining}))
		}
		set(row, "rmdBasis", details)
	}
	details := arrayOf()
	obligations := arrayOf()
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
		detail := objectOf(entry{"accountIndex", float64(i)}, entry{"birthYear", float64(a.birthYear)}, entry{"age", float64(r.calendarYear - a.birthYear)},
			entry{"accountBalance", a.balance}, entry{"employeeContribution", employee},
			entry{"employerContribution", employer}, entry{"gross", gross}, entry{"grossToday", grossToday}, entry{"voluntaryWithdrawal", voluntary})
		for _, month := range period {
			if d := month.accounts[i].determination; d.table != "" {
				set(detail, "determination", objectOf(entry{"table", d.table}, entry{"divisor", d.divisor}, entry{"beneficiaryAssumption", d.assumption}, entry{"requiredGross", d.required}))
				break
			}
		}
		if a.id != "" {
			set(detail, "id", a.id)
		}
		details.items = append(details.items, detail)
		// Obligations are opened/pruned only in January, so their order is
		// stable for all rows in this calendar-year reporting period.
		for j, o := range a.obligations {
			applied := 0.
			for _, m := range period {
				applied += m.accounts[i].obligations[j].applied
			}
			obligations.items = append(obligations.items, objectOf(
				entry{"accountIndex", float64(i)}, entry{"distributionYear", float64(o.year)},
				entry{"dueDate", o.due}, entry{"amount", o.amount},
				entry{"applied", quotedCents(applied)}, entry{"remaining", o.remaining}))
		}
	}
	set(row, "rmdAccounts", details)
	if len(obligations.items) > 0 {
		set(row, "rmdObligations", obligations)
	}
}

// Apply distributed cash to consumption, including spending previously capped by
// the withdrawal policy, before drawing on brokerage or depositing the excess.
func (r *iraMonth) fund(withdrawal, gap float64) (float64, float64) {
	if net := r.income.net + r.ss.net(); net > 0 {
		r.income.usedForSpending = min(net, max(0, withdrawal+gap))
		fromGapIncome := min(r.income.usedForSpending, gap)
		gap -= fromGapIncome
		withdrawal = max(0, withdrawal-(r.income.usedForSpending-fromGapIncome))
	}
	r.spending = min(r.deposit, math.Floor((gap+withdrawal)*100)/100)
	fromGap := min(r.spending, gap)
	fromPortfolio := r.spending - fromGap
	r.deposit = quotedCents(r.deposit - r.spending)
	return withdrawal - fromPortfolio, gap - fromGap
}
