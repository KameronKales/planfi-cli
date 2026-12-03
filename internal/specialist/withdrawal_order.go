// Household retirement spending from explicitly selected, qualified accounts.
package specialist

import (
	"maps"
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

// Roth ordering is annual and owner-specific; account cash and taxable
// conversion income remain dated. Every sizing pass observes amounts that
// actually left a traditional IRA after intervening withdrawals and RMDs.
type rothOwnerYear struct {
	owner string
	year  int
}

type orderedProjection struct {
	insufficientTaxMonth int // First conversion whose elected cash payment was unfunded.
	needs                []float64
	annual               map[rothOwnerYear]int64 // Confirmed conversion principal in cents.
	posted               map[rothOwnerYear]int64 // Measured in the current sizing pass.
}

func rothOrderingHorizon(cfg value, months int) int {
	if months == 0 || months%12 == 0 {
		return months
	}
	firstYear := int(number(get(cfg, "firstCalendarYear")))
	lastYear := firstYear + (months-1)/12
	owners := rothPools(cfg)
	horizon := months
	for _, event := range elements(get(cfg, "conversions")) {
		if int(number(get(event, "year"))) != lastYear {
			continue
		}
		for _, account := range elements(get(cfg, "rothAccounts")) {
			pool := owners[text(get(account, "ownerId"))]
			if pool != nil && pool.layered && get(account, "id") == get(event, "destinationId") {
				horizon = max(horizon, (lastYear-firstYear)*12+int(number(get(event, "month"))))
			}
		}
	}
	return horizon
}

// Reconcile actual source balances, annual conversion character, and the
// household's cash needs together. Look through the last relevant conversion
// of a partial tax year, then return exactly the horizon the caller requested.
func (ctx *evaluation) shared_model_NetWorthCalculator_calculateNetWorth(args ...value) value {
	plan := argument(args, 0)
	cfg := get(plan, "householdRmd")
	if nullish(get(cfg, "withdrawalOrder")) {
		return ctx.projectNetWorth(nil, nil, false, args...)
	}
	months := int(number(get(plan, "years"))) * 12
	sizingArgs := args
	if truth(argument(args, 1)) {
		months = 360
		if n := argument(args, 2); !isUndefined(n) {
			months = int(number(n))
		}
		if horizon := rothOrderingHorizon(cfg, months); horizon != months {
			months = horizon
			sizingArgs = slices.Clone(args)
			sizingArgs[2] = float64(months)
		}
	}
	order := &orderedProjection{needs: make([]float64, months+1)}
	observed := make([]float64, len(order.needs))
	// A changed tax classification can change gross withdrawals and leave
	// more money for a scheduled conversion. Allow additional cent-level
	// convergence beyond the existing chronological cash-funding passes.
	for pass := 0; pass <= months+64; pass++ {
		ctx.checkContext()
		order.posted = make(map[rothOwnerYear]int64)
		order.insufficientTaxMonth = 0
		out := ctx.projectNetWorth(order, observed, true, sizingArgs...)
		if !truth(get(out, "success")) {
			return out
		}
		if slices.Equal(order.needs, observed) && maps.Equal(order.annual, order.posted) {
			if order.insufficientTaxMonth > 0 {
				// Return the real cash-funding diagnosis even when the requested
				// display horizon ends before the conversion.
				return ctx.projectNetWorth(order, nil, false, sizingArgs...)
			}
			order.posted = nil
			return ctx.projectNetWorth(order, nil, false, args...)
		}
		copy(order.needs, observed)
		order.annual = order.posted
	}
	panic(failure{"householdRmd.withdrawalOrder: cash funding, source balances and annual Roth conversion ordering did not reconcile"})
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
			// The tax ordering for this year includes later funded conversions,
			// but their principal is not an available balance on this date.
			if n := len(details.layers); n > 0 && details.layers[n-1].year == r.calendarYear && pool.unposted > 0 {
				l := &details.layers[n-1]
				l.taxable = max(0, quotedCents(l.taxable-pool.unposted))
				if l.fromTaxable == 0 && l.taxable == 0 && !pool.hasPosted {
					details.layers = details.layers[:n-1]
				}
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
