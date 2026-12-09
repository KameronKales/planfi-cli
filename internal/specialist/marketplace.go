package specialist

import (
	"fmt"
	"math"
)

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
	futureRulesPolicy                            string
	inflationBps                                 int
	line, benchmark, enrollment, additional      float64
	fplCents, benchmarkCents, enrollmentCents    int64
}

func newMarketplacePolicy(cfg value) *marketplacePolicy {
	if nullish(cfg) {
		return nil
	}
	state := text(get(cfg, "state"))
	size := int(number(get(cfg, "householdSize")))
	bench := number(get(cfg, "monthlyBenchmarkPremium"))
	enroll := number(get(cfg, "monthlyEnrollmentPremium"))
	p := &marketplacePolicy{
		start:           text(get(cfg, "startMonth")),
		end:             text(get(cfg, "endMonth")),
		treatment:       text(get(cfg, "premiumTreatment")),
		eligibility:     text(get(cfg, "eligibility")),
		line:            marketplacePovertyLine(state, size),
		benchmark:       bench,
		enrollment:      enroll,
		additional:      number(get(cfg, "additionalAnnualMagi")),
		fplCents:        MarketplacePovertyLineCents(state, size),
		benchmarkCents:  int64(math.Round(bench * 100)),
		enrollmentCents: int64(math.Round(enroll * 100)),
	}
	if v := get(cfg, "medicareStartMonth"); !nullish(v) {
		p.medicare = text(v)
	}
	if v := get(cfg, "futureRulesPolicy"); !nullish(v) {
		p.futureRulesPolicy = text(v)
	}
	if v := get(cfg, "annualPremiumInflationBps"); !nullish(v) {
		p.inflationBps = int(math.Round(number(v)))
	}
	return p
}

func (p *marketplacePolicy) covered(year, month int) bool {
	if p == nil || year < 2026 || (year > 2026 && p.futureRulesPolicy != "freeze_2026") {
		return false
	}
	date := fmt.Sprintf("%04d-%02d", year, month)
	return date >= p.start && date <= p.end && (p.medicare == "" || date < p.medicare)
}

func (p *marketplacePolicy) hasCoveredMonthsInYear(year int) bool {
	if p == nil || year < 2026 || (year > 2026 && p.futureRulesPolicy != "freeze_2026") {
		return false
	}
	for m := 1; m <= 12; m++ {
		if p.covered(year, m) {
			return true
		}
	}
	return false
}

func (p *marketplacePolicy) monthlyPremiumsCents(year int) (enrollCents, benchCents int64) {
	enrollCents, err := InflatedMonthlyPremiumCents(p.enrollmentCents, p.inflationBps, year)
	if err != nil {
		enrollCents = p.enrollmentCents
	}
	benchCents, err = InflatedMonthlyPremiumCents(p.benchmarkCents, p.inflationBps, year)
	if err != nil {
		benchCents = p.benchmarkCents
	}
	return enrollCents, benchCents
}

func (p *marketplacePolicy) bill(year, month int) marketplaceMonth {
	if p == nil || !p.covered(year, month) {
		return marketplaceMonth{}
	}
	enrollCents, _ := p.monthlyPremiumsCents(year)
	enroll := float64(enrollCents) / 100
	r := marketplaceMonth{covered: true, gross: enroll}
	if p.treatment == "charge_gross" {
		r.due = enroll
	}
	return r
}

func (p *marketplacePolicy) settle(r *marketplaceMonth, year int, income, federalTax float64) {
	magi := quotedCents(income + p.additional)
	magiCents := int64(math.Round(magi * 100))
	enrollCents, benchCents := p.monthlyPremiumsCents(year)
	_, rateBps, eligible := MarketplaceContributionRateBps(magiCents, p.fplCents)
	var annualReqCents int64
	if eligible {
		annualReqCents = AnnualRequiredContributionCents(magiCents, rateBps)
	}
	a := &marketplaceAnnual{year: year, magi: magi, tax: quotedCents(federalTax)}
	var creditCents int64
	for m := 1; m <= 12; m++ {
		if !p.covered(year, m) {
			continue
		}
		a.months++
		if p.eligibility == "eligible_federal_coverage" && eligible {
			contribCents := InstallmentCents(annualReqCents, m)
			creditCents += min(enrollCents, max(int64(0), benchCents-contribCents))
		}
	}
	grossCents := int64(a.months) * enrollCents
	totalBenchCents := int64(a.months) * benchCents
	netCents := grossCents - creditCents
	a.credit = float64(creditCents) / 100
	a.gross = float64(grossCents) / 100
	a.benchmark = float64(totalBenchCents) / 100
	a.net = float64(netCents) / 100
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
