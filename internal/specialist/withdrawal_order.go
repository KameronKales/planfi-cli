// Household retirement spending from explicitly selected, qualified accounts.
package specialist

import (
	"math"
	"slices"
	"sort"
)

type orderedSource struct {
	id, owner, kind string
	index           int
}

type orderedDraw struct {
	orderedSource
	gross, tax, net float64
	rothTaxation    *rothDrawTax
}

func orderedSources(cfg value) []orderedSource {
	var order []orderedSource
	for _, source := range elements(get(cfg, "withdrawalOrder")) {
		id := text(get(source, "accountId"))
		for _, group := range []struct{ key, kind string }{{"accounts", "traditional"}, {"rothAccounts", "qualifiedRoth"}} {
			for i, account := range elements(get(cfg, group.key)) {
				if get(account, "id") == id && get(account, "ownerId") == get(source, "ownerId") {
					order = append(order, orderedSource{id, text(get(source, "ownerId")), group.kind, i})
				}
			}
		}
	}
	return order
}

// The cash projection determines the residual after scheduled distributions,
// brokerage and accessible cash. Changes to prior account balances can change
// later RMDs. Reconcile the two ledgers in chronological order until they agree.
func (ctx *evaluation) shared_model_NetWorthCalculator_calculateNetWorth(args ...value) value {
	plan := argument(args, 0)
	if nullish(get(get(plan, "householdRmd"), "withdrawalOrder")) {
		return ctx.projectNetWorth(nil, nil, false, args...)
	}
	months := int(number(get(plan, "years"))) * 12
	if truth(argument(args, 1)) {
		months = 360
		if n := argument(args, 2); !isUndefined(n) {
			months = int(number(n))
		}
	}
	needs := make([]float64, months+1)
	observed := make([]float64, len(needs))
	for pass := 0; pass <= months; pass++ {
		ctx.checkContext()
		out := ctx.projectNetWorth(needs, observed, true, args...)
		if !truth(get(out, "success")) {
			return out
		}
		if slices.Equal(needs, observed) {
			return ctx.projectNetWorth(needs, nil, false, args...)
		}
		copy(needs, observed)
	}
	panic(failure{"householdRmd.withdrawalOrder: monthly cash and account funding did not reconcile"})
}

func (r *iraMonth) drawOrdered(need float64, order []orderedSource, accounts []iraAccount, pools map[string]*rothPool, tax func(float64) float64, distributed, cumulativeTax *float64, baseTax float64, month int) {
	for _, source := range order {
		draw := orderedDraw{orderedSource: source}
		balance := 0.
		if source.kind == "traditional" {
			balance = accounts[source.index].balance
		} else {
			balance = r.roth[source.index].balance
		}
		available := int(math.Floor(balance*100 + 1e-6))
		// Tax is measured against this filing unit's already-priced income and
		// distributions, including conversions and benefits in the same month.
		pool := pools[source.owner]
		elected := source.kind != "traditional" && pool != nil
		if elected {
			pool.beginExceptionYear(r.calendarYear)
		}
		price := func(cents int) (gross, ordinary, net float64, roth rothDrawTax) {
			gross = float64(cents) / 100
			taxable := 0.
			if source.kind == "traditional" {
				taxable = gross
			}
			if elected {
				roth = pool.split(gross, r.calendarYear, month, source.id, balance)
				taxable = roth.taxable
			}
			if taxable > 0 {
				ordinary = quotedCents(quotedCents(tax(*distributed+taxable)-baseTax) - *cumulativeTax)
			}
			roth.ordinary = ordinary
			return gross, ordinary, quotedCents(gross - ordinary - roth.additional), roth
		}
		netCents := func(cents int) int {
			_, _, net, _ := price(cents)
			return int(math.Round(net * 100))
		}
		target := int(math.Round(need * 100))
		var cents int
		if elected {
			cents = grossForRothSpending(target, available, netCents)
		} else {
			cents = sort.Search(available, func(c int) bool { return netCents(c) >= target })
		}
		var details rothDrawTax
		draw.gross, draw.tax, draw.net, details = price(cents)
		if elected {
			draw.kind = "rothIRA"
			draw.rothTaxation = &details
			pool.commitExceptions(details)
			pool.remaining = details.remaining
			pool.penaltyBaseCents, pool.penaltyYear = details.penaltyBaseCents, r.calendarYear
			for i, used := range details.layers {
				pool.layers[i] = used.rothLayer
			}
			if details.taxable > 0 && pool.lastEarningsYear != r.calendarYear {
				pool.lastEarningsYear, pool.firstEarningsMonth = r.calendarYear, month
			}
			*distributed = quotedCents(*distributed + details.taxable)
			*cumulativeTax = quotedCents(*cumulativeTax + details.ordinary)
			draw.tax = quotedCents(details.ordinary + details.additional)
			r.tax = quotedCents(r.tax + draw.tax)
		}
		need = quotedCents(max(0, need-draw.net))
		r.orderedNet = quotedCents(r.orderedNet + draw.net)
		if source.kind == "traditional" {
			a := &accounts[source.index]
			row := &r.accounts[source.index]
			a.balance -= draw.gross
			r.balance = quotedCents(r.balance - row.balance + quotedCents(a.balance))
			row.balance = quotedCents(a.balance)
			row.voluntary = quotedCents(row.voluntary + draw.gross)
			r.voluntary = quotedCents(r.voluntary + draw.gross)
			r.tax = quotedCents(r.tax + draw.tax)
			*distributed = quotedCents(*distributed + draw.gross)
			*cumulativeTax = quotedCents(*cumulativeTax + draw.tax)
			a.applyRMD(draw.gross, r.calendarYear, month, false)
			for i := range a.obligations {
				row.obligations[i].applied = quotedCents(row.obligations[i].applied + a.obligations[i].applied)
				row.obligations[i].remaining = a.obligations[i].remaining
				a.obligations[i].applied = 0
			}
		} else {
			b := &r.roth[source.index]
			b.balance = quotedCents(b.balance - draw.gross)
			r.rothTotal = quotedCents(r.rothTotal - draw.gross)
		}
		r.ordered = append(r.ordered, draw)
	}
}

func (r iraMonth) writeOrderedForecast(row *object, period []iraMonth) {
	if len(r.ordered) == 0 {
		return
	}
	details := arrayOf()
	for i, source := range r.ordered {
		var gross, due, net float64
		var regular, taxable, ordinary, additional float64
		for _, month := range period {
			gross += month.ordered[i].gross
			due += month.ordered[i].tax
			net += month.ordered[i].net
			if roth := month.ordered[i].rothTaxation; roth != nil {
				regular += roth.regular
				taxable += roth.taxable
				ordinary += roth.ordinary
				additional += roth.additional
			}
		}
		item := objectOf(entry{"accountId", source.id}, entry{"ownerId", source.owner}, entry{"kind", source.kind}, entry{"gross", quotedCents(gross)}, entry{"federalTax", quotedCents(due)}, entry{"net", quotedCents(net)})
		if roth := source.rothTaxation; roth != nil {
			taxation := objectOf(entry{"regularContributions", quotedCents(regular)}, entry{"taxableEarnings", quotedCents(taxable)}, entry{"ordinaryTax", quotedCents(ordinary)}, entry{"additionalTax", quotedCents(additional)}, entry{"remainingOwnerBasis", roth.remaining})
			layers := arrayOf()
			for _, close := range roth.layers {
				var taxable, nontaxable, recapture float64
				for _, m := range period {
					for _, used := range m.ordered[i].rothTaxation.layers {
						if used.year == close.year {
							taxable += used.fromTaxable
							nontaxable += used.fromNontaxable
							recapture += used.recapture
						}
					}
				}
				layers.items = append(layers.items, objectOf(entry{"year", float64(close.year)}, entry{"previouslyTaxable", quotedCents(taxable)}, entry{"previouslyNontaxable", quotedCents(nontaxable)}, entry{"recapturePrincipal", quotedCents(recapture)}, entry{"remainingTaxable", close.taxable}, entry{"remainingNontaxable", close.nontaxable}))
			}
			if len(layers.items) > 0 {
				set(taxation, "conversionLayers", layers)
			}
			r.writeRothExceptions(taxation, period, i)
			set(item, "rothTaxation", taxation)
		}
		details.items = append(details.items, item)
	}
	set(row, "rmdOrderedDraws", details)
}
