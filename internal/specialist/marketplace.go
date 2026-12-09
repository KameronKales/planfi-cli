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
	start, end, medicare, treatment, eligibility, futureRulesPolicy string
	inflationBps                                                    int
	line, additional                                                float64
	lineCents, benchmarkCents, enrollmentCents                      int64
}

func newMarketplacePolicy(cfg value) *marketplacePolicy {
	if nullish(cfg) {
		return nil
	}
	state := text(get(cfg, "state"))
	size := int(number(get(cfg, "householdSize")))
	p := &marketplacePolicy{
		start:           text(get(cfg, "startMonth")),
		end:             text(get(cfg, "endMonth")),
		treatment:       text(get(cfg, "premiumTreatment")),
		eligibility:     text(get(cfg, "eligibility")),
		line:            marketplacePovertyLine(state, size),
		lineCents:       MarketplacePovertyLineCents(state, size),
		benchmarkCents:  int64(math.Round(number(get(cfg, "monthlyBenchmarkPremium")) * 100)),
		enrollmentCents: int64(math.Round(number(get(cfg, "monthlyEnrollmentPremium")) * 100)),
		additional:      number(get(cfg, "additionalAnnualMagi")),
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
	if p == nil || year < 2026 {
		return false
	}
	if year > 2026 && p.futureRulesPolicy != "freeze_2026" {
		return false
	}
	date := fmt.Sprintf("%04d-%02d", year, month)
	return date >= p.start && date <= p.end && (p.medicare == "" || date < p.medicare)
}

func (p *marketplacePolicy) hasCoveredMonthsInYear(year int) bool {
	if p == nil {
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
		panic(err)
	}
	benchCents, err = InflatedMonthlyPremiumCents(p.benchmarkCents, p.inflationBps, year)
	if err != nil {
		panic(err)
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
	magiCents := int64(math.Round(quotedCents(income+p.additional) * 100))
	taxCents := int64(math.Round(quotedCents(federalTax) * 100))
	enrollCents, benchCents := p.monthlyPremiumsCents(year)
	_, rateBps, eligible := MarketplaceContributionRateBps(magiCents, p.lineCents)
	var annualReq int64
	if eligible {
		annualReq = AnnualRequiredContributionCents(magiCents, rateBps)
	}
	var months int
	var creditCents int64
	for m := 1; m <= 12; m++ {
		if !p.covered(year, m) {
			continue
		}
		months++
		if p.eligibility == "eligible_federal_coverage" && eligible {
			contrib := InstallmentCents(annualReq, m)
			credit := benchCents - contrib
			if credit < 0 {
				credit = 0
			}
			if credit > enrollCents {
				credit = enrollCents
			}
			creditCents += credit
		}
	}
	grossCents := int64(months) * enrollCents
	totalBenchCents := int64(months) * benchCents
	netCents := grossCents - creditCents
	a := &marketplaceAnnual{
		year:      year,
		months:    months,
		magi:      float64(magiCents) / 100,
		gross:     float64(grossCents) / 100,
		benchmark: float64(totalBenchCents) / 100,
		credit:    float64(creditCents) / 100,
		net:       float64(netCents) / 100,
		tax:       float64(taxCents) / 100,
	}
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
