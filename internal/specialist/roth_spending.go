package specialist

import (
	"sort"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
)

// IRS Publication 590-B orders regular contributions before earnings across all
// Roth IRAs of one owner. Conversions and exceptions are excluded at validation.
type rothPool struct {
	remaining     float64
	penaltyYear   int
	earlyEarnings float64
	qualifiedAge  time.Time
	firstYear     int
}

type rothDrawTax struct {
	regular, taxable, ordinary, additional, remaining float64
	earlyEarnings                                     float64
}

func rothPools(cfg value) map[string]*rothPool {
	pools := map[string]*rothPool{}
	for _, item := range elements(get(cfg, "rothContributionBasis")) {
		pools[text(get(item, "ownerId"))] = &rothPool{remaining: number(get(item, "remainingRegularContributions"))}
	}
	for _, source := range elements(get(cfg, "withdrawalOrder")) {
		pool := pools[text(get(source, "ownerId"))]
		if pool == nil || nullish(get(source, "firstRothContributionYear")) {
			continue
		}
		dob, _ := time.Parse(time.DateOnly, text(get(source, "ownerBirthDate")))
		pool.qualifiedAge = retirement.Age59AndHalf(dob)
		pool.firstYear = int(number(get(source, "firstRothContributionYear")))
	}
	return pools
}

// Model funding at the beginning of the spending month. Probe without mutating
// the shared pool until the funded gross withdrawal has been selected.
func (p *rothPool) split(gross float64, year, month int) rothDrawTax {
	regular := min(gross, p.remaining)
	d := rothDrawTax{regular: regular, remaining: quotedCents(p.remaining - regular)}
	early := p.qualifiedAge.After(time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC))
	if early || year < p.firstYear+5 {
		d.taxable = quotedCents(gross - regular)
		if early {
			prior := p.earlyEarnings
			if year != p.penaltyYear {
				prior = 0
			}
			d.earlyEarnings = quotedCents(prior + d.taxable)
			d.additional = quotedCents(quotedCents(.10*d.earlyEarnings) - quotedCents(.10*prior))
		}
	}
	return d
}

// grossForRothSpending maximizes funded cents up to target, then minimizes gross.
// Tax cost is nondecreasing. Net proceeds can dip where ordinary and additional
// taxes round up together, so searching directly on net(gross) skips valid draws.
func grossForRothSpending(target, balance int, net func(int) int) int {
	target = min(target, balance)
	// Each shortfall is a lower bound on the gross increase needed: no
	// smaller increase could pay the current tax plus the requested net.
	fund := func(want int) (int, bool) {
		for gross := want; gross <= balance; {
			shortfall := want - net(gross)
			if shortfall <= 0 {
				return gross, true
			}
			if shortfall > balance-gross {
				break
			}
			gross += shortfall
		}
		return 0, false
	}
	if gross, ok := fund(target); ok {
		return gross
	}
	// If the balance is insufficient, the full balance's proceeds are a
	// feasible floor. Feasibility of each higher *target* is monotone.
	floor := max(0, net(balance))
	unfundable := sort.Search(target-floor, func(i int) bool {
		_, ok := fund(floor + i + 1)
		return !ok
	})
	gross, _ := fund(floor + unfundable)
	return gross
}
