package specialist

import (
	"math"
	"slices"
)

type rothException struct {
	code, account, event string
	year, month          int
	remaining            float64
}

type rothExceptionUse struct {
	index                        int
	code, event                  string
	year, month                  int
	qualified, exempt, remaining float64
}

// Form 8606 treats seasoned home purchases as qualified before applying basis
// this year. Its next-year lines 22/24 worksheets use prior gross distributions
// before line 20, so they also consume any basis still available at year end.
func (p *rothPool) beginExceptionYear(year int) {
	if p.homeYear != 0 && p.homeYear != year && p.yearQualifiedHome > 0 {
		left := p.yearQualifiedHome
		take := func(balance *float64) {
			used := min(*balance, left)
			*balance = quotedCents(*balance - used)
			left = quotedCents(left - used)
		}
		take(&p.remaining)
		for i := range p.layers {
			take(&p.layers[i].taxable)
			take(&p.layers[i].nontaxable)
		}
		p.yearQualifiedHome = 0
	}
	p.homeYear = year
}

func (p *rothPool) loadExceptions(item value) {
	if prior := get(item, "priorFirstHomeDistributions"); !nullish(prior) {
		p.homeUsed = number(prior)
		p.trackHome = true
	}
	p.eventUsed = map[string]float64{}
	for _, raw := range elements(get(item, "exceptions")) {
		e := rothException{code: text(get(raw, "code")), year: int(number(get(raw, "year"))), month: int(number(get(raw, "month"))), remaining: number(get(raw, "qualifiedAmount"))}
		if v := get(raw, "accountId"); !nullish(v) {
			e.account = text(v)
		}
		if v := get(raw, "eventId"); !nullish(v) {
			e.event = text(v)
			p.eventUsed[e.eventKey()] = number(get(raw, "priorEventDistributions"))
		}
		p.exceptions = append(p.exceptions, e)
	}
	// Fully qualified disability can preserve the scarce lifetime home limit.
	// For nonqualified draws, use other supported relief before charging that limit.
	slices.SortStableFunc(p.exceptions, func(a, b rothException) int {
		if a.code == "09" && b.code != "09" {
			return 1
		}
		if b.code == "09" && a.code != "09" {
			return -1
		}
		return 0
	})
}

func (e rothException) eventKey() string {
	if e.code == "22" {
		return e.code
	}
	return e.code + "/" + e.event
}

func (p *rothPool) eligibleExceptions(year, month int, account string, balance float64) []rothExceptionUse {
	var out []rothExceptionUse
	for i, e := range p.exceptions {
		if e.year != year || e.month != month || e.account != "" && e.account != account {
			continue
		}
		limit := e.remaining
		switch e.code {
		case "09":
			limit = min(limit, 10000-p.homeUsed)
		case "19":
			limit = min(limit, 5000-p.eventUsed[e.eventKey()])
		case "22":
			limit = min(limit, min(10500, math.Floor(balance*100/2+1e-7)/100)-p.eventUsed[e.eventKey()])
		case "23":
			limit = min(limit, 1000, balance-1000)
		}
		out = append(out, rothExceptionUse{index: i, code: e.code, event: e.event, year: year, month: month, remaining: quotedCents(max(0, limit))})
	}
	return out
}

func (p *rothPool) commitExceptions(draw rothDrawTax) {
	for _, use := range draw.exceptions {
		used := quotedCents(use.qualified + use.exempt)
		e := &p.exceptions[use.index]
		e.remaining = quotedCents(e.remaining - used)
		switch use.code {
		case "09":
			p.homeUsed = quotedCents(p.homeUsed + used)
			p.yearQualifiedHome = quotedCents(p.yearQualifiedHome + use.qualified)
		case "19", "22":
			p.eventUsed[e.eventKey()] = quotedCents(p.eventUsed[e.eventKey()] + used)
		}
	}
}

func (r iraMonth) writeRothExceptions(taxation *object, period []iraMonth, source int) {
	var uses []rothExceptionUse
	var home *float64
	for _, month := range period {
		d := month.ordered[source].rothTaxation
		if d == nil {
			continue
		}
		if d.homeUsed != nil {
			home = d.homeUsed
		}
		for _, e := range d.exceptions {
			found := slices.IndexFunc(uses, func(u rothExceptionUse) bool { return u.index == e.index })
			if found < 0 {
				uses = append(uses, e)
				continue
			}
			u := &uses[found]
			u.qualified = quotedCents(u.qualified + e.qualified)
			u.exempt = quotedCents(u.exempt + e.exempt)
			u.remaining = e.remaining
		}
	}
	if home != nil {
		set(taxation, "firstHomeLifetimeUsed", *home)
	}
	if len(uses) == 0 {
		return
	}
	list := arrayOf()
	for _, u := range uses {
		v := objectOf(entry{"code", u.code}, entry{"year", float64(u.year)}, entry{"month", float64(u.month)}, entry{"qualifiedDistribution", u.qualified}, entry{"penaltyExempt", u.exempt}, entry{"remainingEligible", u.remaining})
		if u.event != "" {
			set(v, "eventId", u.event)
		}
		list.items = append(list.items, v)
	}
	set(taxation, "exceptions", list)
}
