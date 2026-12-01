package quotes

import (
	"fmt"
	"math"
	"strings"
)

// MarketDataError signals a missing or unusable observation. Nested calculations must
// report it to the caller even if they could otherwise return a partial result.
type MarketDataError struct{ Message string }

func (e *MarketDataError) Error() string { return e.Message }

// Price requires a usable observation for every nonzero position.
func Price(prices map[string]float64, ticker string, shares float64) (float64, error) {
	if shares == 0 {
		return 0, nil
	}
	symbol := strings.ToUpper(strings.TrimSpace(ticker))
	price, ok := prices[symbol]
	if !ok || price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return 0, &MarketDataError{Message: fmt.Sprintf("missing or invalid price for %q; use planfi invest quote SYMBOL PRICE or supply a market price", symbol)}
	}
	return price, nil
}
