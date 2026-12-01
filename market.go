package engine

import "github.com/KameronKales/planfi-cli/quotes"

// HoldingsValue prices every held share against the supplied quote snapshot.
func (h History) HoldingsValue(stocks forecastObject) (float64, error) {
	total := 0.0
	for _, holding := range stocks.arr("individualHoldings") {
		shares := holding.f("shares")
		price, err := quotes.Price(h.Prices, holding.s("ticker"), shares)
		if err != nil {
			return 0, err
		}
		total += multiply(price, shares)
	}
	return total, nil
}

// Summary keeps the aggregate historical results displayed in forecast rows.
// The full forecast and the dedicated backtest retain every sampled window.
func (h History) Summary() History { h.summaryOnly = true; return h }
