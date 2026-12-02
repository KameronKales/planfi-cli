package specialist

import "fmt"

type medicareIncome struct {
	status string
	magi   float64
}

type medicarePremium struct {
	person, status, edition                   string
	sourceYear, premiumYear, bMonths, dMonths int
	magi, b, d                                float64
}

type medicareMonth struct {
	premiums          []medicarePremium
	due, paid, unpaid float64
}

type medicarePerson struct{ id, bStart, bEnd, dStart, dEnd string }

type medicareLookback struct {
	people     []medicarePerson
	income     map[int]medicareIncome
	additional map[int]float64
}

func newMedicareLookback(cfg value) *medicareLookback {
	if nullish(cfg) {
		return nil
	}
	p := &medicareLookback{income: map[int]medicareIncome{}, additional: map[int]float64{}}
	for _, raw := range elements(get(cfg, "people")) {
		person := medicarePerson{id: text(get(raw, "personId"))}
		if w := get(raw, "partB"); !nullish(w) {
			person.bStart, person.bEnd = text(get(w, "startMonth")), text(get(w, "endMonth"))
		}
		if w := get(raw, "partD"); !nullish(w) {
			person.dStart, person.dEnd = text(get(w, "startMonth")), text(get(w, "endMonth"))
		}
		p.people = append(p.people, person)
	}
	for _, raw := range elements(get(cfg, "historicalIncome")) {
		p.income[int(number(get(raw, "incomeYear")))] = medicareIncome{status: text(get(raw, "filingStatus")), magi: number(get(raw, "magi"))}
	}
	for _, raw := range elements(get(cfg, "additionalIncome")) {
		p.additional[int(number(get(raw, "incomeYear")))] = number(get(raw, "additionalMagi"))
	}
	return p
}

// Actual prior returns and modeled filing-unit income share the same lookback.
// Only the taxable portion of retirement distributions enters MAGI.
func (p *medicareLookback) record(year int, status value, grossOrdinary, taxableDistributions float64) {
	if p != nil {
		p.income[year] = medicareIncome{status: text(status), magi: quotedCents(grossOrdinary + taxableDistributions + p.additional[year])}
	}
}

func (p *medicareLookback) price(year, month int) medicareMonth {
	var out medicareMonth
	if p == nil {
		return out
	}
	date := fmt.Sprintf("%04d-%02d", year, month)
	income := p.income[year-2]
	tableYear := min(year, 2027)
	edition := fmt.Sprintf("CMS_%d", tableYear)
	if year > 2027 {
		edition = "frozen_CMS_2027"
	}
	for _, person := range p.people {
		b := date >= person.bStart && date <= person.bEnd
		d := date >= person.dStart && date <= person.dEnd
		if !b && !d {
			continue
		}
		tier := medicareTierForYear(income.magi, income.status, tableYear)
		r := medicarePremium{person: person.id, status: income.status, edition: edition, sourceYear: year - 2, premiumYear: year, magi: income.magi}
		// The standalone joint tier reports two enrollees. Here only actual coverage counts.
		if b {
			r.bMonths = 1
			r.b = quotedCents(tier.b / float64(tier.people))
		}
		if d {
			r.dMonths = 1
			r.d = quotedCents(tier.d / float64(tier.people))
		}
		out.premiums = append(out.premiums, r)
		out.due += r.b + r.d
	}
	out.due = quotedCents(out.due)
	return out
}

func (m medicareMonth) writeForecast(row *object, period []iraMonth) {
	var order []string
	people := map[string]medicarePremium{}
	var due, paid float64
	for _, month := range period {
		due += month.medicare.due
		paid += month.medicare.paid
		for _, v := range month.medicare.premiums {
			r, ok := people[v.person]
			if !ok {
				order = append(order, v.person)
				r = v
			} else {
				r.bMonths += v.bMonths
				r.dMonths += v.dMonths
				r.b += v.b
				r.d += v.d
			}
			people[v.person] = r
		}
	}
	if len(order) == 0 && paid == 0 && m.unpaid == 0 {
		return
	}
	list := arrayOf()
	for _, id := range order {
		v := people[id]
		list.items = append(list.items, objectOf(entry{"personId", id}, entry{"filingStatus", v.status}, entry{"tableEdition", v.edition}, entry{"premiumYear", float64(v.premiumYear)}, entry{"incomeYear", float64(v.sourceYear)}, entry{"magi", v.magi}, entry{"partBMonths", float64(v.bMonths)}, entry{"partDMonths", float64(v.dMonths)}, entry{"partB", quotedCents(v.b)}, entry{"partD", quotedCents(v.d)}))
	}
	set(row, "medicarePremiums", objectOf(entry{"beneficiaries", list}, entry{"due", quotedCents(due)}, entry{"paid", quotedCents(paid)}, entry{"unpaid", m.unpaid}))
}
