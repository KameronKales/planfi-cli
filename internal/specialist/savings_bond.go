package specialist

import "math"

// Treasury rounds the composite rate to the nearest hundredth of a percent.
func iBondRate(fixed, semiInflation float64) float64 {
	return max(0, math.Round((fixed+(2+fixed)*semiInflation)*10000)/10000)
}

// Under 31 CFR 359.39 and 359.55, carry the $100 denomination's value in
// cents at each half-year boundary, then prorate to the electronic purchase.
func iBondAccrued(purchase, rate float64, months int) float64 {
	months = min(months, 360)
	basisPoints := int64(math.Round(rate * 10000))
	cents := int64(10000)
	for range months / 6 {
		cents = (cents*(20000+basisPoints) + 10000) / 20000
	}
	if partial := months % 6; partial != 0 {
		cents = int64(math.Round(float64(cents) * math.Pow(1+rate/2, float64(partial)/6)))
	}
	return math.Round(purchase*float64(cents)/100) / 100
}

func iBondRedemption(purchase, rate float64, months int) float64 {
	if months < 12 {
		return 0
	}
	if months < 60 {
		months -= 3
	}
	return iBondAccrued(purchase, rate, months)
}
