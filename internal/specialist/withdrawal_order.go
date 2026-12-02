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

func (r *iraMonth) drawOrdered(need float64, order []orderedSource, accounts []iraAccount, tax func(float64) float64, distributed, cumulativeTax *float64, baseTax float64, month int) {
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
		price := func(cents int) (gross, taxDue, net float64) {
			gross = float64(cents) / 100
			if source.kind == "traditional" {
				taxDue = quotedCents(quotedCents(tax(*distributed+gross)-baseTax) - *cumulativeTax)
			}
			return gross, taxDue, quotedCents(gross - taxDue)
		}
		cents := sort.Search(available, func(cents int) bool {
			_, _, net := price(cents)
			return net >= need
		})
		draw.gross, draw.tax, draw.net = price(cents)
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
		for _, month := range period {
			gross += month.ordered[i].gross
			due += month.ordered[i].tax
			net += month.ordered[i].net
		}
		details.items = append(details.items, objectOf(entry{"accountId", source.id}, entry{"ownerId", source.owner}, entry{"kind", source.kind}, entry{"gross", quotedCents(gross)}, entry{"federalTax", quotedCents(due)}, entry{"net", quotedCents(net)}))
	}
	set(row, "rmdOrderedDraws", details)
}
