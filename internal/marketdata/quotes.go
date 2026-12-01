// Package marketdata reads dated USD market observations from user-selected sources.
package marketdata

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/KameronKales/planfi-cli/quotes"
)

func requestedSymbols(raw []string) ([]string, error) {
	seen := make(map[string]bool, len(raw))
	var symbols []string
	for _, v := range raw {
		s, err := quotes.NormalizeSymbol(v)
		if err != nil {
			return nil, err
		}
		if !seen[s] {
			seen[s] = true
			symbols = append(symbols, s)
		}
	}
	return symbols, nil
}

// LoadQuotes accepts a normalized quote envelope or the original PlanFi stocks
// and ETFs export. An empty selection imports all available trades.
func LoadQuotes(r io.Reader, symbols []string) ([]quotes.Quote, error) {
	raw, err := boundedRead(r)
	if err != nil {
		return nil, err
	}
	selected, err := requestedSymbols(symbols)
	if err != nil {
		return nil, err
	}
	return decodeQuotes(raw, selected, true)
}

func decodeQuotes(raw []byte, selected []string, allowLegacy bool) ([]quotes.Quote, error) {
	var envelope struct {
		Quotes   json.RawMessage `json:"quotes"`
		Stocks   json.RawMessage `json:"stocks"`
		ETFs     json.RawMessage `json:"etfs"`
		Currency string          `json:"currency"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("invalid quote JSON: %w", err)
	}
	if err := checkCurrency(envelope.Currency); err != nil {
		return nil, err
	}
	available := map[string]quotes.Quote{}
	add := func(q quotes.Quote) error {
		q, err := quotes.Validate(q)
		if err != nil {
			return err
		}
		if _, ok := available[q.Symbol]; ok {
			return fmt.Errorf("duplicate quote for %s", q.Symbol)
		}
		available[q.Symbol] = q
		return nil
	}
	switch {
	case envelope.Quotes != nil:
		if envelope.Stocks != nil || envelope.ETFs != nil {
			return nil, errors.New("ambiguous quote document")
		}
		var rows []struct {
			quotes.Quote
			Currency string `json:"currency"`
		}
		if err := json.Unmarshal(envelope.Quotes, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if err := checkCurrency(r.Currency); err != nil {
				return nil, err
			}
			if err := add(r.Quote); err != nil {
				return nil, err
			}
		}
	case allowLegacy && (envelope.Stocks != nil || envelope.ETFs != nil):
		for _, section := range []json.RawMessage{envelope.Stocks, envelope.ETFs} {
			if section == nil {
				continue
			}
			var trades map[string]struct {
				Price     *float64  `json:"price"`
				TradeTime time.Time `json:"tradeTime"`
			}
			if err := json.Unmarshal(section, &trades); err != nil {
				return nil, err
			}
			for symbol, t := range trades {
				// Rows without a last trade can still contain bid/ask data.
				// PlanFi's original portfolio excludes those rows.
				if t.Price == nil {
					continue
				}
				if err := add(quotes.Quote{Symbol: symbol, Price: *t.Price, AsOf: t.TradeTime, Source: "planfi-stocks-json"}); err != nil {
					return nil, err
				}
			}
		}
	default:
		return nil, errors.New("expected a quotes array in the quote document")
	}
	if len(selected) == 0 {
		selected = make([]string, 0, len(available))
		for symbol := range available {
			selected = append(selected, symbol)
		}
		slices.Sort(selected)
	}
	if len(selected) == 0 {
		return nil, errors.New("quote document contains no dated trades")
	}
	out := make([]quotes.Quote, 0, len(selected))
	for _, symbol := range selected {
		q, ok := available[symbol]
		if !ok {
			return nil, fmt.Errorf("no dated USD trade for requested symbol %s", symbol)
		}
		out = append(out, q)
	}
	return out, nil
}

func checkCurrency(currency string) error {
	if currency != "" && currency != "USD" {
		return errors.New("PlanFi quotes require USD prices")
	}
	return nil
}

const maxFeedBytes = 16 << 20

func boundedRead(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxFeedBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFeedBytes {
		return nil, errors.New("market data exceeds the 16 MiB limit")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("market data is empty")
	}
	return data, nil
}
