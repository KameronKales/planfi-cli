package projection

import (
	"math"

	"github.com/KameronKales/planfi-cli/internal/jsmath"
)

// StockReturns applies each override for one projection year. The first entry
// covers months 1 through 12. Later years use the plan's ongoing rate.
type StockReturns struct {
	Ongoing   float64
	AnnualFee float64 // effective annual fraction deducted from invested assets
	Annual    []any   // numeric entries from the validated projection document
}

// Growth returns the factor for an interval starting at elapsed projection years.
func (r StockReturns) Growth(start, years float64) float64 {
	growth := r.grossGrowth(start, years)
	if r.AnnualFee == 0 {
		return growth
	}
	return jsmath.Mul(growth, jsmath.Pow(1-r.AnnualFee, years))
}

func (r StockReturns) grossGrowth(start, years float64) float64 {
	if len(r.Annual) == 0 {
		return jsmath.Pow(1+r.Ongoing, years)
	}
	end := start + years
	// A month-end expressed as two binary fractions can straddle a year
	// boundary by one ulp. Even a sliver of a -100% year would erase assets.
	if whole := math.Round(end); math.Abs(end-whole) < 1e-12 {
		end = whole
	}
	factor := 1.0
	for start < end && int(start) < len(r.Annual) {
		index := int(start)
		next := math.Min(end, float64(index+1))
		rate := r.Annual[index].(float64)
		factor = jsmath.Mul(factor, jsmath.Pow(1+rate, next-start))
		start = next
	}
	if end > start {
		factor = jsmath.Mul(factor, jsmath.Pow(1+r.Ongoing, end-start))
	}
	return factor
}

// BridgePremium is a household-supplied monthly price for coverage during
// retirement. Family employment and coverage use the same interval-start age.
func BridgePremium(age, retirementAge, endAge, premium float64) float64 {
	if age >= retirementAge && age < endAge {
		return premium
	}
	return 0
}

// BrokerageCash tracks the settled-cash portion of a taxable portfolio. Its
// balance is included in the portfolio total, independently of household cash.
type BrokerageCash struct {
	Balance      float64
	AnnualReturn float64
}

// Settle applies a period's net portfolio outflow to cash first. Net additions
// are invested. Updating the existing balance preserves allocation drift.
func (c *BrokerageCash) Settle(before, after float64) {
	c.Balance = min(max(0, after), max(0, c.Balance-max(0, before-after)))
}

// Grow applies the portfolio return only to invested assets. The supplied cash
// rate is net of fees and uses the same effective annual convention.
func (c *BrokerageCash) Grow(total, factor, years float64) float64 {
	invested := jsmath.Mul(total-c.Balance, factor)
	c.Balance = jsmath.Mul(c.Balance, jsmath.Pow(1+c.AnnualReturn, years))
	return invested + c.Balance
}
