package projection

import (
	"math"

	"github.com/KameronKales/planfi-cli/internal/jsmath"
)

type CashPhase struct {
	StartAge float64
	Monthly  float64
}

// CashDeposits values a series of month-end deposits. The amount changes in the first
// interval that starts at or after each scheduled age. A deposit starts earning
// interest in the month following its posting.
func CashDeposits(rate, years, age, monthly float64, schedule []CashPhase) float64 {
	elapsed := years * 12
	if nearest := math.Round(elapsed); math.Abs(elapsed-nearest) < 1e-9 {
		elapsed = nearest
	}
	months := int(math.Floor(elapsed))
	if months <= 0 {
		return 0
	}
	logGrowth := jsmath.Log1p(rate) / 12
	monthlyRate := jsmath.Expm1(logGrowth)
	factor := func(n int) float64 {
		if n == 1 || monthlyRate == 0 {
			return float64(n)
		}
		return jsmath.Expm1(float64(n)*logGrowth) / monthlyRate
	}
	var balance float64
	start := 0
	postThrough := func(end int) {
		if end <= start {
			return
		}
		n := end - start
		balance = jsmath.Mul(balance, jsmath.Pow(1+rate, float64(n)/12)) + jsmath.Mul(monthly, factor(n))
		start = end
	}
	for _, phase := range schedule {
		change := int(math.Ceil((phase.StartAge-age)*12 - 1e-9))
		if change >= months {
			break
		}
		postThrough(change)
		monthly = phase.Monthly
	}
	postThrough(months)
	return jsmath.Mul(balance, jsmath.Pow(1+rate, (elapsed-float64(months))/12))
}
