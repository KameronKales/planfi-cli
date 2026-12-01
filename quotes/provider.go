// Package quotes defines PlanFi's vendor-independent stock valuation contract.
package quotes

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Quote records one USD price at its market observation time. Source names
// the feed or other supplier of the observation.
type Quote struct {
	Symbol string    `json:"symbol"`
	Price  float64   `json:"price"`
	AsOf   time.Time `json:"asOf"`
	Source string    `json:"source"`
}

// Provider looks up dated USD prices for tickers. Implementations return
// every requested symbol or an error before anything is written to storage.
type Provider interface {
	Quotes(ctx context.Context, symbols []string) ([]Quote, error)
}

var ticker = regexp.MustCompile(`^[A-Za-z0-9]+([.-][A-Za-z0-9]+)*$`)

func NormalizeSymbol(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if len(s) > 10 || !ticker.MatchString(s) {
		return "", errors.New("expected a ticker of 1–10 letters or digits, optionally separated by . or -")
	}
	return strings.ToUpper(s), nil
}

func Validate(q Quote) (Quote, error) {
	var err error
	q.Symbol, err = NormalizeSymbol(q.Symbol)
	if err != nil {
		return Quote{}, err
	}
	if math.IsNaN(q.Price) || math.IsInf(q.Price, 0) || q.Price <= 0 {
		return Quote{}, fmt.Errorf("invalid USD price for %s", q.Symbol)
	}
	if q.AsOf.IsZero() {
		return Quote{}, fmt.Errorf("missing market timestamp for %s", q.Symbol)
	}
	q.AsOf = q.AsOf.UTC()
	q.Source = strings.TrimSpace(q.Source)
	if q.Source == "" || len(q.Source) > 128 || strings.IndexFunc(q.Source, unicode.IsControl) >= 0 {
		return Quote{}, fmt.Errorf("invalid quote source for %s", q.Symbol)
	}
	return q, nil
}

// Resolver constructs the adapter selected by a CLI caller. Location is the
// path or URL for adapters that accept one. Construction does not fetch data.
type Resolver func(name, location string) (Provider, error)

// Lookup validates any provider's results before storage, including custom Go
// adapters. An empty symbol list requests the full contents of a local snapshot.
func Lookup(ctx context.Context, provider Provider, symbols []string) ([]Quote, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	wanted := make(map[string]bool, len(symbols))
	var normalized []string
	for _, s := range symbols {
		symbol, err := NormalizeSymbol(s)
		if err != nil {
			return nil, err
		}
		if !wanted[symbol] {
			normalized = append(normalized, symbol)
			wanted[symbol] = true
		}
	}
	rows, err := provider.Quotes(ctx, normalized)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("quote provider returned no observations")
	}
	seen := make(map[string]bool, len(rows))
	result := make([]Quote, 0, len(rows))
	for _, q := range rows {
		q, err = Validate(q)
		if err != nil {
			return nil, err
		}
		if seen[q.Symbol] || (len(wanted) > 0 && !wanted[q.Symbol]) {
			return nil, fmt.Errorf("unexpected or duplicate quote for %s", q.Symbol)
		}
		seen[q.Symbol] = true
		result = append(result, q)
	}
	for _, s := range normalized {
		if !seen[s] {
			return nil, fmt.Errorf("provider returned no quote for %s", s)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
