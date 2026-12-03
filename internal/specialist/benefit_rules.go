package specialist

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
)

// The inputs are projected statement balances and month-end elections. Employee
// deposits come from modeled cash; employers add outside assets. Payroll cash
// and other ordinary income already reflect any elected contribution exclusion.
type benefitPosition struct {
	inheritedReceipt          *inheritedWorkplaceReceipt
	accountIndex              int
	input                     value
	id, owner, kind, employer string
	birth                     time.Time
	retirement                time.Time
	balance, growth           float64
	events                    map[int]value
	required, satisfied       float64
	rothBalance               float64
	hasRoth                   bool
	firstRothYear             int
	hasRothBasis              bool
	rothBasis                 float64
	rollovers                 []workplaceRollover
	beneficiary               *beneficiaryRothState
}

func benefitAmount(obj value, name string) float64 {
	if v := get(obj, name); !nullish(v) {
		return number(v)
	}
	return 0
}

func benefitError(id string, year, month int, detail string) {
	panic(failure{fmt.Sprintf("householdBenefits account %q (%04d-%02d): %s", id, year, month, detail)})
}

func newBenefitPosition(input value) benefitPosition {
	p := benefitPosition{input: input, id: text(get(input, "id")), owner: text(get(input, "ownerId")), kind: text(get(input, "kind")),
		employer: text(get(input, "employer")), balance: number(get(input, "openingBalance")),
		growth: math.Pow(1+benefitAmount(input, "annualReturn"), 1.0/12), events: map[int]value{}}
	if roth := get(input, "designatedRoth"); !nullish(roth) {
		p.hasRoth = true
		p.rothBalance = benefitAmount(roth, "openingBalance")
		p.balance = quotedCents(p.balance - p.rothBalance)
		p.firstRothYear = int(benefitAmount(roth, "firstContributionYear"))
		p.initRothPayout(roth)
		p.inheritedReceipt = readInheritedWorkplaceReceipt(roth)
		if s := p.inheritedReceipt; s != nil {
			p.hasRothBasis = true
			p.beneficiary.receiptDate = s.date
		}
	}
	var err error
	p.birth, err = time.Parse(time.DateOnly, text(get(input, "birthDate")))
	if err != nil {
		panic(failure{fmt.Sprintf("householdBenefits account %q needs a valid birthDate", p.id)})
	}
	if b := p.beneficiary; b != nil {
		b.calendar.RecipientBirth = p.birth
		b.deadline = b.calendar.DeadlineYear()
	}
	if raw := get(input, "retirementDate"); !nullish(raw) {
		p.retirement, err = time.Parse(time.DateOnly, text(raw))
		if err != nil {
			panic(failure{fmt.Sprintf("householdBenefits account %q needs a valid retirementDate", p.id)})
		}
	}
	for _, event := range elements(get(input, "events")) {
		year, month := int(number(get(event, "year"))), int(number(get(event, "month")))
		key := year*12 + month
		if _, exists := p.events[key]; exists {
			benefitError(p.id, year, month, "combine elections for the same month into one event")
		}
		p.events[key] = event
	}
	return p
}

// Integer months suffice because all payments settle on the last day of
// the indicated month, including birthdays on the last day of a short month.
func (p benefitPosition) ageMonths(year, month int) int {
	return 12*(year-p.birth.Year()) + month - int(p.birth.Month())
}

// Deposits may include pay earned through the separation month. A distribution
// at that month's end occurs on or after the separation date.
func (p benefitPosition) employedInMonth(year, month int) bool {
	return text(get(p.input, "employment")) == "current" && (p.retirement.IsZero() || year*12+month <= p.retirement.Year()*12+int(p.retirement.Month()))
}
func (p benefitPosition) employedAtMonthEnd(year, month int) bool {
	return text(get(p.input, "employment")) == "current" && (p.retirement.IsZero() || year*12+month < p.retirement.Year()*12+int(p.retirement.Month()))
}

type benefitLimits struct{ elective, additions, selfHSA, familyHSA, extraHSA float64 }

func (ctx *evaluation) benefitLimits2026() benefitLimits {
	figure := func(id string, qualifier value) float64 {
		return number(get(ctx.tax_figures_getTaxFigure(id, float64(2026), qualifier), "value"))
	}
	return benefitLimits{
		elective: figure("elective_deferral_401k", undefined), additions: figure("defined_contribution_annual_additions", undefined),
		selfHSA: figure("hsa_contribution_limit", "self_only"), familyHSA: figure("hsa_contribution_limit", "family"),
		extraHSA: figure("hsa_catchup", undefined),
	}
}

type benefitOwnerYear struct {
	hsaDeposits, elective float64
	hsaCoverage           string
	eligibleMonths        int
}
type benefitEmployerYear struct {
	additions, compensation float64
}

type benefitYear struct {
	owners              map[string]benefitOwnerYear
	employers           map[[2]string]benefitEmployerYear
	hsaOwners           map[string]bool
	familyContributions bool
	spouses             []spouseHSARoom
}

func newBenefitYear() benefitYear {
	return benefitYear{owners: make(map[string]benefitOwnerYear), employers: make(map[[2]string]benefitEmployerYear), hsaOwners: make(map[string]bool)}
}

func (b *benefitYear) checkDeposits(p benefitPosition, r benefitRow, limits benefitLimits, year, month int) {
	deposit := quotedCents(r.employee + r.employer)
	if deposit == 0 {
		return
	}
	owner := b.owners[p.owner]
	switch p.kind {
	case "401k":
		if !p.employedInMonth(year, month) {
			benefitError(p.id, year, month, "ordinary payroll contributions require employment with this plan's sponsor")
		}
		owner.elective = quotedCents(owner.elective + r.employee)
		if owner.elective > limits.elective {
			benefitError(p.id, year, month, "employee deferrals exceed the modeled regular 401(k) limit across this owner's plans; catch-up elections are outside this projection")
		}
		company := [2]string{p.owner, p.employer}
		employer, seen := b.employers[company]
		compensation := benefitAmount(p.input, "compensation")
		if seen && employer.compensation != compensation {
			benefitError(p.id, year, month, "use the same annual eligible compensation for an owner's plans at one sponsor")
		}
		employer.compensation = compensation
		employer.additions = quotedCents(employer.additions + deposit)
		if employer.additions > math.Min(compensation, limits.additions) {
			benefitError(p.id, year, month, "employee and employer contributions exceed eligible compensation or the annual employer-plan additions limit")
		}
		b.employers[company] = employer
	case "hsa":
		for i := range b.spouses {
			spouse := &b.spouses[i]
			if spouse.owner != p.owner {
				continue
			}
			if deposit > float64(spouse.limit-spouse.contributed)/100 {
				panic(failure{fmt.Sprintf("householdBenefits.spousalHsaAllocation: %s's employee and employer HSA deposits reach $%.2f in %04d-%02d, above the $%.2f annual owner limit", p.owner, float64(spouse.contributed)/100+deposit, year, month, float64(spouse.limit)/100)})
			}
			spouse.contributed += int64(math.Round(deposit * 100))
			return
		}
		coverage := get(p.input, "hsaCoverage")
		eligible := get(p.input, "eligibleMonths")
		if nullish(coverage) || nullish(eligible) {
			benefitError(p.id, year, month, "provide hsaCoverage and eligibleMonths for the tax year before adding contributions")
		}
		months := int(number(eligible))
		if months < 0 || months > 12 {
			benefitError(p.id, year, month, "eligibleMonths must be between zero and twelve")
		}
		if owner.hsaDeposits > 0 && (owner.hsaCoverage != text(coverage) || owner.eligibleMonths != months) {
			benefitError(p.id, year, month, "an owner's HSA contributions require the same coverage and eligible-month count")
		}
		b.hsaOwners[p.owner] = true
		switch text(coverage) {
		case "family":
			b.familyContributions = true
		case "self":
		default:
			benefitError(p.id, year, month, "hsaCoverage must be self or family")
		}
		if b.familyContributions && len(b.hsaOwners) > 1 {
			benefitError(p.id, year, month, "multiple contributing HSA owners with family coverage need a spouse allocation; this projection supports one contributing owner in that case")
		}
		owner.hsaCoverage, owner.eligibleMonths = text(coverage), months
		owner.hsaDeposits = quotedCents(owner.hsaDeposits + deposit)
		limit := limits.selfHSA
		if text(coverage) == "family" {
			limit = limits.familyHSA
		}
		if year-p.birth.Year() >= 55 {
			limit += limits.extraHSA
		}
		// HSA monthly eligibility determines a fraction of the annual cap.
		// Do not authorize a whole-cent deposit above the unrounded limit.
		limit = math.Floor(limit*100*float64(months)/12) / 100
		if owner.hsaDeposits > limit {
			benefitError(p.id, year, month, "employer and employee contributions across this owner's HSAs exceed the eligible-month contribution limit")
		}
	default:
		benefitError(p.id, year, month, "unsupported benefit account kind")
	}
	b.owners[p.owner] = owner
}

func (ctx *evaluation) setWorkplaceRequirement(p *benefitPosition, year int) {
	p.required, p.satisfied = 0, 0
	if p.kind != "401k" || p.beneficiary != nil {
		return
	}
	age := year - p.birth.Year()
	start := int(number(ctx.rmd_rmdAgeForBirthYear(float64(p.birth.Year()))))
	if age < start {
		return
	}
	if p.employedAtMonthEnd(year, 12) && truth(get(p.input, "stillWorkingDeferral")) && !truth(get(p.input, "moreThanFivePercentOwner")) {
		return
	}
	divisor := number(ctx.rmd_distributionPeriod(float64(age)))
	p.required = quotedCents(p.balance / divisor)
}

func (p *benefitPosition) settle(ctx *evaluation, year, month int, rate float64, annual *benefitYear, limits benefitLimits) benefitRow {
	r := benefitRow{id: p.id, kind: p.kind, hasRoth: p.hasRoth, hasRothBasis: p.hasRothBasis}
	var cashPayout value
	if event, exists := p.events[year*12+month]; exists {
		r.employee, r.employer = benefitAmount(event, "employee"), benefitAmount(event, "employer")
		r.qualified, r.other = benefitAmount(event, "qualifiedWithdrawal"), benefitAmount(event, "otherWithdrawal")
		r.rothEmployee, r.rothWithdrawal = benefitAmount(event, "rothEmployee"), benefitAmount(event, "rothWithdrawal")
		cashPayout = get(event, "rothCashPayout")
		r.employee = quotedCents(r.employee + r.rothEmployee)
	}
	annual.checkDeposits(*p, r, limits, year, month)
	available := quotedCents(quotedCents(p.balance*p.growth) + r.employee - r.rothEmployee + r.employer)
	if p.hasRoth {
		rothAvailable := quotedCents(quotedCents(p.rothBalance*p.growth) + r.rothEmployee)
		if p.hasRothBasis {
			p.rothBasis = quotedCents(p.rothBasis + r.rothEmployee)
		}
		rothAvailable = p.settleInheritedReceipt(ctx, &r, year, month, rothAvailable)
		if !nullish(cashPayout) || p.beneficiary != nil {
			elected := benefitAmount(cashPayout, "amount")
			extra := float64(0)
			if p.beneficiary != nil {
				extra = p.inheritedDue(ctx, year, month, rothAvailable, elected)
			}
			r.rothWithdrawal = quotedCents(elected + extra)
			r.rothPayout = p.settleRothPayout(year, month, cashPayout, r.rothWithdrawal, rothAvailable)
		} else if r.rothWithdrawal > 0 {
			payment := time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC)
			if !retirement.QualifiedWorkplaceRothByAge(p.birth, payment, p.firstRothYear) {
				benefitError(p.id, year, month, "rothWithdrawal requires age 59½ and five taxable years from this plan's documented first contribution; enter rothCashPayout for a nonqualified, disability or beneficiary cash payment")
			}
			if p.employedAtMonthEnd(year, month) && !truth(get(p.input, "allowInService")) {
				benefitError(p.id, year, month, "a qualified designated Roth payment while employed also needs current-plan in-service permission")
			}
			if r.rothWithdrawal > rothAvailable {
				benefitError(p.id, year, month, "requested designated Roth distribution exceeds the Roth portion")
			}
		}
		if p.hasRothBasis && nullish(cashPayout) && p.beneficiary == nil && r.rothWithdrawal > 0 {
			r.rothPayout = p.settleRothPayout(year, month, nil, r.rothWithdrawal, rothAvailable)
		}
		p.rothBalance = quotedCents(rothAvailable - r.rothWithdrawal)
		r.rothBasis = p.rothBasis
	}
	voluntary := quotedCents(r.qualified + r.other)
	if voluntary > available {
		benefitError(p.id, year, month, "requested distributions exceed this account's available balance")
	}
	r.taxable = quotedCents(r.other + r.rothPayout.taxableEarnings)
	if p.kind == "hsa" {
		if p.ageMonths(year, month) < 65*12 {
			r.penalty = quotedCents(0.20 * r.other)
		}
	} else {
		if r.qualified > 0 {
			benefitError(p.id, year, month, "qualified medical reimbursements require an HSA")
		}
		if r.other > 0 {
			current := p.employedAtMonthEnd(year, month)
			early := p.ageMonths(year, month) < 59*12+6
			if current && (early || !truth(get(p.input, "allowInService"))) {
				benefitError(p.id, year, month, "a voluntary current-plan payment needs plan permission and age 59½; special early-distribution exceptions are outside this projection")
			}
			if early {
				separation := get(p.input, "separationYear")
				if !p.retirement.IsZero() {
					separation = p.retirement.Year()
				}
				if nullish(separation) || int(number(separation)) > year || int(number(separation)) < p.birth.Year() {
					benefitError(p.id, year, month, "provide the actual separationYear for an early former-plan withdrawal")
				}
				if int(number(separation))-p.birth.Year() < 55 {
					r.penalty = quotedCents(0.10 * r.other)
				}
			}
		}
		p.satisfied = quotedCents(p.satisfied + r.other)
		if month == 12 {
			r.required = quotedCents(math.Max(0, p.required-p.satisfied))
			if r.required > quotedCents(available-voluntary) {
				benefitError(p.id, year, month, "remaining assets are insufficient for this plan's outstanding minimum distribution")
			}
			r.taxable = quotedCents(r.taxable + r.required)
		}
	}
	r.penalty = quotedCents(r.penalty + r.rothPayout.additionalTax)
	r.tax = quotedCents(r.taxable * rate)
	r.cashChange = quotedCents(voluntary + r.rothWithdrawal - r.rothPayout.paidToIRS + r.required - r.employee - r.tax - r.penalty)
	p.balance = quotedCents(available - voluntary - r.required)
	r.preTaxBalance, r.rothBalance = p.balance, p.rothBalance
	r.balance = quotedCents(p.balance + p.rothBalance)
	return r
}

func (ctx *evaluation) householdBenefits(plan value, months int) []benefitMonth {
	cfg := get(plan, "householdBenefits")
	if nullish(cfg) {
		return nil
	}
	first := int(number(get(cfg, "firstCalendarYear")))
	rate := benefitAmount(cfg, "ordinaryMarginalRate")
	var positions []benefitPosition
	births := map[string]time.Time{}
	for i, input := range elements(get(cfg, "accounts")) {
		p := newBenefitPosition(input)
		p.accountIndex = i
		if birth, seen := births[p.owner]; seen && !birth.Equal(p.birth) {
			benefitError(p.id, first, 1, "accounts for one owner need the same birth date")
		}
		births[p.owner] = p.birth
		positions = append(positions, p)
	}
	statePolicy := workplaceStateElection(get(cfg, "stateTax"))
	limits := ctx.benefitLimits2026()
	var spouseLimits []spouseHSARoom
	if election := get(cfg, "spousalHsaAllocation"); !nullish(election) {
		years := make(map[string]int, len(births))
		for id, birth := range births {
			years[id] = birth.Year()
		}
		spouseLimits = spousalHSALimits(election, limits, years)
	}
	rows := make([]benefitMonth, months+1)
	var annual benefitYear
	for i := range rows {
		ctx.checkContext()
		year, month := first+(i-1)/12, (i-1)%12+1
		if month == 1 {
			annual = newBenefitYear()
			if len(spouseLimits) > 0 && year == spouseLimits[0].year {
				annual.spouses = slices.Clone(spouseLimits)
			}
		}
		row := &rows[i]
		if i == 0 {
			row.hsaRooms = slices.Clone(spouseLimits)
		}
		row.stateElected = statePolicy != nil
		for n := range positions {
			p := &positions[n]
			r := benefitRow{id: p.id, kind: p.kind, balance: quotedCents(p.balance + p.rothBalance), hasRoth: p.hasRoth, preTaxBalance: p.balance, rothBalance: p.rothBalance, hasRothBasis: p.hasRothBasis, rothBasis: p.rothBasis}
			if i > 0 {
				if month == 1 {
					ctx.setWorkplaceRequirement(p, year)
					if s := p.inheritedReceipt; s == nil || year > s.date.Year() {
						p.beginBeneficiaryRothYear(ctx, year, month)
					}
				}
				r = p.settle(ctx, year, month, rate, &annual, limits)
				if payment := statePolicy.post(ctx, year, month, &r); payment != nil {
					row.payments = append(row.payments, *payment)
				}
			}
			if b := p.beneficiary; b != nil {
				r.isBeneficiary = true
				if b.calendar.Election == "administrator_schedule" {
					schedule := get(get(get(p.input, "designatedRoth"), "beneficiary"), "administratorSchedule")
					r.beneficiaryTaxRecipient, r.beneficiaryRecipientID = text(get(schedule, "taxRecipient")), p.owner
				}
				if s := p.inheritedReceipt; s != nil {
					r.hasReceipt = true
					if i > 0 && year == b.calendar.Death.Year() && year == s.date.Year() && month >= int(s.date.Month()) {
						r.deathRequired, r.deathSatisfied = s.deathRequired, s.deathSatisfied
					}
				}
				r.beneficiaryRequired, r.beneficiarySatisfied, r.beneficiaryDeadline = b.required, b.satisfied, b.deadline
			}
			row.accounts = append(row.accounts, r)
			row.balance = quotedCents(row.balance + r.balance)
			row.cashChange = quotedCents(row.cashChange + r.cashChange)
		}
		if i > 0 {
			row.hsaRooms = slices.Clone(annual.spouses)
		}
	}
	return rows
}
