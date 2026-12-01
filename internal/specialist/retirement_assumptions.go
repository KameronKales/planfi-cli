package specialist

import "github.com/KameronKales/planfi-cli/internal/projection"

func stockReturns(input value) projection.StockReturns {
	stocks := get(input, "stocks")
	overrides, _ := get(stocks, "annualReturns").(*array)
	rates := projection.StockReturns{Ongoing: number(get(stocks, "annualAppreciationRate"))}
	if overrides != nil {
		rates.Annual = overrides.items
	}
	return rates
}

func specialistBridgePremium(earners, intervalYear value) float64 {
	members, ok := earners.(*array)
	if !ok {
		return 0
	}
	total := 0.0
	for _, earner := range members.items {
		bridge := get(earner, "healthCoverageBridge")
		if !isUndefined(bridge) {
			total += projection.BridgePremium(number(get(earner, "age"))+number(intervalYear), number(get(earner, "retirementAge")), number(get(bridge, "endAgeExclusive")), number(get(bridge, "monthlyPremium")))
		}
	}
	return total
}
