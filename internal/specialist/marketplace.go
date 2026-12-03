package specialist

import "fmt"

// Premiums are billed monthly, without advance credits. December reconciles
// the federal credit after the full year's actual taxable flows are known.
type marketplaceMonth struct {
	covered                          bool
	gross, due, paid, unpaid, credit float64
	annual                           *marketplaceAnnual
}

type marketplaceAnnual struct {
	year, months                             int
	magi, gross, benchmark, credit, net, tax float64
}

type marketplacePolicy struct {
	start, end, medicare, treatment, eligibility string
	line, benchmark, enrollment, additional      float64
}

func newMarketplacePolicy(cfg value) *marketplacePolicy {
	if nullish(cfg) {
		return nil
	}
	p := &marketplacePolicy{
		start: text(get(cfg, "startMonth")), end: text(get(cfg, "endMonth")),
		treatment: text(get(cfg, "premiumTreatment")), eligibility: text(get(cfg, "eligibility")),
		line:      marketplacePovertyLine(text(get(cfg, "state")), int(number(get(cfg, "householdSize")))),
		benchmark: number(get(cfg, "monthlyBenchmarkPremium")), enrollment: number(get(cfg, "monthlyEnrollmentPremium")),
		additional: number(get(cfg, "additionalAnnualMagi")),
	}
	if v := get(cfg, "medicareStartMonth"); !nullish(v) {
		p.medicare = text(v)
	}
	return p
}

func (p *marketplacePolicy) covered(month int) bool {
	date := fmt.Sprintf("2026-%02d", month)
	return date >= p.start && date <= p.end && (p.medicare == "" || date < p.medicare)
}

func (p *marketplacePolicy) bill(year, month int) marketplaceMonth {
	if p == nil || year != 2026 || !p.covered(month) {
		return marketplaceMonth{}
	}
	r := marketplaceMonth{covered: true, gross: p.enrollment}
	if p.treatment == "charge_gross" {
		r.due = p.enrollment
	}
	return r
}

func (p *marketplacePolicy) settle(r *marketplaceMonth, income, federalTax float64) {
	a := &marketplaceAnnual{year: 2026, magi: quotedCents(income + p.additional), tax: quotedCents(federalTax)}
	rate := marketplaceContributionRate(a.magi / p.line * 100)
	for m := 1; m <= 12; m++ {
		if !p.covered(m) {
			continue
		}
		a.months++
		if p.eligibility == "eligible_federal_coverage" && !nullish(rate) {
			contribution := installment(quotedCents(a.magi*number(rate)), m)
			a.credit += min(p.enrollment, max(0, p.benchmark-contribution))
		}
	}
	a.credit = quotedCents(a.credit)
	a.gross = quotedCents(float64(a.months) * p.enrollment)
	a.benchmark = quotedCents(float64(a.months) * p.benchmark)
	a.net = quotedCents(a.gross - a.credit)
	r.annual = a
	if p.treatment != "net_in_spending" {
		r.credit = a.credit
	}
}

func (m marketplaceMonth) writeForecast(row *object, period []iraMonth) {
	var gross, paid, credit, due float64
	var covered int
	for _, ir := range period {
		v := ir.marketplace
		if v.covered {
			covered++
		}
		gross += v.gross
		due += v.due
		paid += v.paid
		credit += v.credit
	}
	if covered == 0 && m.annual == nil && m.unpaid == 0 && paid == 0 {
		return
	}
	out := objectOf(entry{"coveredMonths", float64(covered)}, entry{"grossPremium", quotedCents(gross)}, entry{"cashCharge", quotedCents(due)}, entry{"paid", quotedCents(paid)}, entry{"unpaid", m.unpaid}, entry{"creditReceived", quotedCents(credit)})
	if a := m.annual; a != nil {
		set(out, "annual", objectOf(entry{"year", float64(a.year)}, entry{"coveredMonths", float64(a.months)}, entry{"magi", a.magi}, entry{"grossPremium", a.gross}, entry{"benchmarkPremium", a.benchmark}, entry{"federalCredit", a.credit}, entry{"netPremium", a.net}, entry{"federalIncomeTax", a.tax}))
	}
	set(row, "marketplacePremiums", out)
}
