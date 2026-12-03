package specialist

import (
	"math"
	"sort"
	"time"

	"github.com/KameronKales/planfi-cli/internal/validation"
)

func validateDatedLotSale(input value, day string) {
	if err := validation.CheckTaxLotSale(plain(input).(map[string]any), "", day); err != nil {
		panic(err)
	}
}

// HoldingTerm classifies an ordinary purchased security using validated ISO
// purchase and disposition trade dates under the federal calendar-year rule.
func HoldingTerm(acquired, sold string) string {
	if longTermLot(acquired, sold) {
		return "long"
	}
	return "short"
}

func longTermLot(acquired, sold string) bool {
	purchase, _ := time.Parse(time.DateOnly, acquired) // validated before lot selection
	anniversary := purchase.AddDate(1, 0, 0)
	// A Feb 29 holding crosses one year on March 1 of the following year.
	if anniversary.Month() != purchase.Month() {
		anniversary = anniversary.AddDate(0, 0, -1)
	}
	return sold > anniversary.Format(time.DateOnly)
}

func lotHoldingStart(lot value) string {
	if start := get(lot, "holdingPeriodStart"); !nullish(start) {
		return text(start)
	}
	return text(get(lot, "acquireDate"))
}

// Preserve the original holding time across a gap between trades. Overlapping
// holding dates count once. The replacement's actual acquisition date stays intact.
func replacementStart(start, sold, bought string) string {
	if bought <= sold {
		return min(start, bought)
	}
	first, _ := time.Parse(time.DateOnly, start)
	sale, _ := time.Parse(time.DateOnly, sold)
	purchase, _ := time.Parse(time.DateOnly, bought)
	return first.AddDate(0, 0, int((purchase.Unix()-sale.Unix())/86400)).Format(time.DateOnly)
}

type washShareMatch struct {
	start          string
	quantity, loss float64
}

type washReplacement struct {
	matches                         []washShareMatch
	index                           int
	date, account                   string
	quantity, remaining, adjustment float64
	basis                           value // undefined when the buyer did not supply the replacement cost
}

func (ctx *evaluation) tax_lots_applyWashSale(args ...value) value {
	consumed, purchases, saleDate, applies := argument(args, 0), argument(args, 1), argument(args, 2), argument(args, 3)
	replacements := []washReplacement{}
	if truth(applies) && !isUndefined(purchases) {
		for i, p := range elements(purchases) {
			if math.Abs(number(call(ctx.tax_lots_dayDiff, get(p, "date"), saleDate))) <= 30 {
				q := number(get(p, "quantity"))
				replacements = append(replacements, washReplacement{index: i, date: text(get(p, "date")), account: text(get(p, "account")), quantity: q, remaining: q, basis: get(p, "costBasis")})
			}
		}
		sort.SliceStable(replacements, func(i, j int) bool { return replacements[i].date < replacements[j].date })
	}
	// Match the earliest purchases first. Costs belong to the replacement
	// position; the basis of the disposed lot determines only its loss.
	output := arrayOf()
	total := 0.0
	next := 0
	round := func(n float64) value { return call(ctx.tax_lots_round, n) }
	for _, lot := range elements(consumed) {
		q, gain := number(get(lot, "quantity")), number(get(lot, "gainLoss"))
		remaining, disallowed := q, 0.0
		for gain < 0 && remaining > 0 && next < len(replacements) {
			p := &replacements[next]
			matched := math.Min(remaining, p.remaining)
			loss := -gain * matched / q
			disallowed += loss
			p.adjustment += loss
			if p.account == "taxable" && !nullish(p.basis) {
				p.matches = append(p.matches, washShareMatch{replacementStart(lotHoldingStart(lot), text(saleDate), p.date), matched, loss})
			}
			p.remaining -= matched
			remaining -= matched
			if p.remaining == 0 {
				next++
			}
		}
		prior := number(round(total))
		total += disallowed
		allocated := round(number(round(total)) - prior)
		output.items = append(output.items, objectOf(spread{lot}, entry{"costBasis", round(number(get(lot, "costBasis")))}, entry{"proceeds", round(number(get(lot, "proceeds")))}, entry{"gainLoss", round(gain)}, entry{"washSaleDisallowed", allocated}))
	}
	adjustments := arrayOf()
	allocatedTotal := 0.0
	var taxableBasis float64
	for _, p := range replacements {
		if p.remaining == p.quantity {
			continue
		}
		prior := number(round(allocatedTotal))
		allocatedTotal += p.adjustment
		allocated := round(number(round(allocatedTotal)) - prior)
		row := objectOf(entry{"purchaseIndex", float64(p.index)}, entry{"date", p.date}, entry{"account", p.account}, entry{"matchedQuantity", p.quantity - p.remaining}, entry{"basisAdjustment", float64(0)}, entry{"permanentlyDisallowedLoss", float64(0)})
		if p.account == "traditional_ira" || p.account == "roth_ira" {
			set(row, "permanentlyDisallowedLoss", allocated)
		} else {
			taxableBasis += number(allocated)
			set(row, "basisAdjustment", allocated)
			if !isUndefined(p.basis) {
				adjusted := number(round(number(p.basis) + number(allocated)))
				set(row, "adjustedReplacementBasis", adjusted)
				set(row, "replacementLots", p.saleLots(adjusted))
			}
		}
		adjustments.items = append(adjustments.items, row)
	}
	return objectOf(entry{"disallowedLoss", round(total)}, entry{"basisAdjustment", round(taxableBasis)}, entry{"permanentlyDisallowedLoss", round(number(round(total)) - taxableBasis)}, entry{"lots", output}, entry{"replacementAdjustments", adjustments})
}

// Allocate purchase cost and disallowed losses in cents across the matched
// portions. The final portion receives the residual so the lots reconcile.
func (p washReplacement) saleLots(adjusted float64) *array {
	segments := p.matches
	if p.remaining > 0 {
		segments = append(segments, washShareMatch{p.date, p.remaining, 0})
	}
	lots := arrayOf()
	cumulative, posted := 0., 0.
	for i, m := range segments {
		cumulative += number(p.basis)*m.quantity/p.quantity + m.loss
		through := min(adjusted, quotedCents(cumulative))
		if i == len(segments)-1 {
			through = adjusted
		}
		lot := objectOf(entry{"acquireDate", p.date}, entry{"quantity", m.quantity}, entry{"costBasis", quotedCents(through - posted)})
		if m.start != p.date {
			set(lot, "holdingPeriodStart", m.start)
		}
		lots.items = append(lots.items, lot)
		posted = through
	}
	return lots
}
