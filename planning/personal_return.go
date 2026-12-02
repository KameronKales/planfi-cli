package planning

import (
	"cmp"
	"math"
	"slices"
)

// An investor outlay is positive here. A withdrawal or terminal liquidation
// is negative. Dates are UTC days; a common origin cancels from the equation.
type datedCapital struct {
	day   int64
	cents float64
}

func personalReturn(from, through string, opening, closing USD, external map[string]USD) (*float64, string) {
	start, _ := performanceDate(from)
	end, _ := performanceDate(through)
	terms := make([]datedCapital, 0, len(external)+2)
	if opening.cents != 0 {
		terms = append(terms, datedCapital{start.Unix() / 86400, float64(opening.cents)})
	}
	for day, flow := range external {
		if day == through || flow.cents == 0 {
			continue
		}
		t, _ := performanceDate(day)
		terms = append(terms, datedCapital{t.Unix() / 86400, float64(flow.cents)})
	}
	// Net identical dates before counting sign changes. Preserve cent precision
	// when subtracting large, nearly equal contributions and final values.
	finalFlow := external[through].cents
	final := float64(finalFlow) - float64(closing.cents)
	if finalFlow >= 0 {
		final = float64(finalFlow - closing.cents)
	}
	if final != 0 {
		terms = append(terms, datedCapital{end.Unix() / 86400, final})
	}
	slices.SortFunc(terms, func(a, b datedCapital) int { return cmp.Compare(a.day, b.day) })
	if len(terms) == 0 {
		return nil, "no net invested capital across distinct dates"
	}
	if capitalSignChanges(terms) == 0 {
		// Total loss is the limiting -100% return when capital was invested
		// before the close, no net proceeds were paid, and the terminal
		// value after removing the net close-day contribution is zero.
		if final == 0 && terms[0].cents > 0 && terms[0].day < end.Unix()/86400 {
			rate := -1.0
			return &rate, ""
		}
		return nil, "dated cash flows do not determine a rate with both capital invested and proceeds received"
	}
	// Discount variable x = -log(1+r)/365. With one sign change the root is
	// unique. For alternating deposits and withdrawals, isolate all roots first.
	roots, certified := discountRoots(terms, 0)
	if !certified {
		return nil, "cannot certify a unique personal return for this cash-flow series"
	}
	if len(roots) == 0 {
		return nil, "dated cash flows have no money-weighted return above -100%"
	}
	if len(roots) > 1 {
		return nil, "dated cash flows have multiple money-weighted returns"
	}
	rate := math.Expm1(-365 * roots[0])
	if math.IsInf(rate, 0) || rate <= -1 {
		return nil, "annualized personal return exceeds the representable range"
	}
	if math.Abs(rate) < 1e7 {
		rounded := math.Round(rate*1e8) / 1e8
		if rounded > -1 {
			rate = rounded
		}
	}
	return &rate, ""
}

func capitalSignChanges(terms []datedCapital) int {
	changes := 0
	for i := 1; i < len(terms); i++ {
		if math.Signbit(terms[i-1].cents) != math.Signbit(terms[i].cents) {
			changes++
		}
	}
	return changes
}

// Evaluate the discounted series after dividing by its largest exponential.
// The divisor is always positive, keeping signs while avoiding overflow.
func discountedBalance(terms []datedCapital, x float64) (float64, float64) {
	origin := terms[0].day
	if x > 0 {
		origin = terms[len(terms)-1].day
	}
	var sum, scale float64
	for _, t := range terms {
		v := t.cents * math.Exp(float64(t.day-origin)*x)
		sum += v
		scale += math.Abs(v)
	}
	return sum, scale
}

func discountRoots(terms []datedCapital, depth int) ([]float64, bool) {
	var total float64
	for _, t := range terms {
		total += math.Abs(t.cents)
	}
	first, last := terms[0], terms[len(terms)-1]
	// At either bound the extreme term exceeds every other term combined, as
	// dates differ by at least one day. All finite roots lie inside.
	lo := math.Log(math.Abs(first.cents)) - math.Log(total) - 1
	hi := math.Log(total) - math.Log(math.Abs(last.cents)) + 1
	cuts := []float64{lo}
	if capitalSignChanges(terms) > 1 {
		// Divide by exp(pivot*x) and differentiate. Choosing the first change
		// of sign removes one sign change from the derivative. Its roots split
		// the original into monotone intervals (Rolle's theorem).
		if depth >= 64 {
			return nil, false
		}
		pivot := 1
		for math.Signbit(terms[pivot].cents) == math.Signbit(first.cents) {
			pivot++
		}
		derivative := make([]datedCapital, 0, len(terms)-1)
		for _, t := range terms {
			if t.day != terms[pivot].day {
				coefficient := t.cents / total * float64(t.day-terms[pivot].day)
				if coefficient == 0 {
					return nil, false
				}
				derivative = append(derivative, datedCapital{t.day, coefficient})
			}
		}
		critical, ok := discountRoots(derivative, depth+1)
		if !ok {
			return nil, false
		}
		for _, x := range critical {
			if x > lo && x < hi {
				cuts = append(cuts, x)
			}
		}
	}
	cuts = append(cuts, hi)
	var roots []float64
	for i := 1; i < len(cuts); i++ {
		left, right := cuts[i-1], cuts[i]
		a, _ := discountedBalance(terms, left)
		b, scale := discountedBalance(terms, right)
		// A near-tangent can hide two very close roots or one repeated root.
		// A single quoted percentage would imply precision we cannot establish.
		if i < len(cuts)-1 && math.Abs(b) <= scale*2e-14 {
			return nil, false
		}
		if math.Signbit(a) == math.Signbit(b) {
			continue
		}
		for range 160 {
			mid := left + (right-left)/2
			if mid == right || mid == left {
				break
			}
			z, _ := discountedBalance(terms, mid)
			if z == 0 {
				left = mid
				right = mid
				break
			}
			if math.Signbit(z) == math.Signbit(a) {
				left = mid
			} else {
				right = mid
			}
		}
		roots = append(roots, left+(right-left)/2)
	}
	return roots, true
}
