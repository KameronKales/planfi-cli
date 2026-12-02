package specialist

import "math"

// propertyIRR solves a conventional annual investment cash flow. With a single
// sign change from outflows to inflows there is exactly one positive growth factor.
func propertyIRR(stream value) value {
	var flows []float64
	positive := false
	for _, item := range elements(stream) {
		cash := number(item)
		if cash < 0 && positive {
			return nil
		}
		if cash > 0 {
			positive = true
		}
		flows = append(flows, cash)
	}
	if len(flows) < 2 || flows[0] >= 0 || !positive {
		return nil
	}
	// Evaluate on the side of 1 where multiplication cannot amplify a term.
	// Both expressions have the sign of NPV for any positive growth factor.
	residual := func(g float64) float64 {
		n := 0.0
		if g <= 1 {
			for _, cf := range flows {
				n = n*g + cf
			}
		} else {
			for i := len(flows) - 1; i >= 0; i-- {
				n = n/g + flows[i]
			}
		}
		return n
	}
	lo, hi := 0., 1.
	for residual(hi) > 0 {
		lo = hi
		if hi > math.MaxFloat64/2 {
			hi = math.MaxFloat64
			if residual(hi) > 0 {
				return nil
			}
			break
		}
		hi *= 2
	}
	for range 200 {
		mid := lo + (hi-lo)/2
		if mid == lo || mid == hi {
			break
		}
		n := residual(mid)
		if n == 0 {
			return mid - 1
		}
		if n > 0 {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo + (hi-lo)/2 - 1
}
