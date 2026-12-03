package specialist

import (
	"math"
	"slices"
	"sort"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
)

// For all Roth IRAs of one owner, IRS Publication 590-B orders regular
// contributions first, conversion years oldest first, and earnings last.
type rothPool struct {
	exceptions                           []rothException
	eventUsed                            map[string]float64
	homeUsed, yearQualifiedHome          float64
	trackHome                            bool
	homeYear                             int
	layers                               []rothLayer
	layered                              bool
	lastEarningsYear, firstEarningsMonth int
	remaining                            float64
	penaltyYear                          int
	penaltyBaseCents                     int64
	qualifiedAge                         time.Time
	firstYear                            int
}

type rothLayer struct {
	year                int
	taxable, nontaxable float64 // Remaining principal, classified at conversion.
}

type rothLayerDraw struct {
	rothLayer
	fromTaxable, fromNontaxable, recapture float64
}

type rothDrawTax struct {
	exceptions                                        []rothExceptionUse
	homeUsed                                          *float64
	layers                                            []rothLayerDraw
	regular, taxable, ordinary, additional, remaining float64
	penaltyBaseCents                                  int64
}

func rothPools(cfg value) map[string]*rothPool {
	pools := map[string]*rothPool{}
	for _, item := range elements(get(cfg, "rothContributionBasis")) {
		pool := &rothPool{remaining: number(get(item, "remainingRegularContributions")), layered: text(get(item, "basisHistory")) == "regular_contributions_conversions_and_earnings"}
		pool.loadExceptions(item)
		for _, l := range elements(get(item, "conversionLayers")) {
			pool.layers = append(pool.layers, rothLayer{int(number(get(l, "year"))), number(get(l, "remainingTaxable")), number(get(l, "remainingNontaxable"))})
		}
		slices.SortFunc(pool.layers, func(a, b rothLayer) int { return a.year - b.year })
		pools[text(get(item, "ownerId"))] = pool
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
func (p *rothPool) split(gross float64, year, month int, account string, balance float64) rothDrawTax {
	d := rothDrawTax{}
	early := p.qualifiedAge.After(time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC))
	seasoned := year >= p.firstYear+5
	homeUsed := p.homeUsed
	if account != "" {
		d.exceptions = p.eligibleExceptions(year, month, account, balance)
		if early && seasoned {
			for i := range d.exceptions {
				e := &d.exceptions[i]
				if e.code != "09" && e.code != "03" {
					continue
				}
				e.qualified = min(gross, e.remaining)
				gross = quotedCents(gross - e.qualified)
				e.remaining = quotedCents(e.remaining - e.qualified)
				if e.code == "09" {
					homeUsed = quotedCents(homeUsed + e.qualified)
				}
			}
		}
	}
	d.regular = min(gross, p.remaining)
	d.remaining = quotedCents(p.remaining - d.regular)
	left := quotedCents(gross - d.regular)
	recapture := 0.
	for _, layer := range p.layers {
		draw := rothLayerDraw{rothLayer: layer}
		draw.fromTaxable = min(left, layer.taxable)
		left = quotedCents(left - draw.fromTaxable)
		draw.fromNontaxable = min(left, layer.nontaxable)
		left = quotedCents(left - draw.fromNontaxable)
		draw.taxable = quotedCents(layer.taxable - draw.fromTaxable)
		draw.nontaxable = quotedCents(layer.nontaxable - draw.fromNontaxable)
		if early && year < layer.year+5 {
			draw.recapture = draw.fromTaxable
			recapture += draw.recapture
		}
		d.layers = append(d.layers, draw)
	}
	if early || year < p.firstYear+5 {
		d.taxable = left
		if early {
			prior := p.penaltyBaseCents
			if year != p.penaltyYear {
				prior = 0
			}
			base := quotedCents(d.taxable + recapture)
			for i := range d.exceptions {
				e := &d.exceptions[i]
				e.exempt = min(base, e.remaining)
				base = quotedCents(base - e.exempt)
				e.remaining = quotedCents(e.remaining - e.exempt)
				if e.code == "09" {
					homeUsed = quotedCents(homeUsed + e.exempt)
				}
			}
			d.penaltyBaseCents = prior + int64(math.Round(base*100))
			// The additional tax is ten percent of the annual base. Half cents
			// round up, including a 35-cent annual base producing four tax cents.
			d.additional = float64((d.penaltyBaseCents+5)/10-(prior+5)/10) / 100
		}
	}
	if p.trackHome {
		d.homeUsed = &homeUsed
	}
	return d
}

// The named withdrawal election supports fully pretax modeled traditional IRAs.
func (p *rothPool) creditConversion(year int, amount float64) {
	p.beginExceptionYear(year)
	last := len(p.layers) - 1
	if last < 0 || p.layers[last].year != year {
		p.layers = append(p.layers, rothLayer{year: year})
		last++
	}
	p.layers[last].taxable = quotedCents(p.layers[last].taxable + amount)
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
