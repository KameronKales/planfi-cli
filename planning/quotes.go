package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

// QuoteObservation records a USD price per share at its market observation time.
type QuoteObservation struct {
	Symbol string    `json:"symbol"`
	Price  UnitPrice `json:"price"`
	AsOf   time.Time `json:"asOf"`
	Source string    `json:"source"`
}

func (q *QuoteObservation) UnmarshalJSON(raw []byte) error {
	type fields QuoteObservation
	return contractjson.Object(raw, (*fields)(q))
}

func (q QuoteObservation) observation() (quotes.Quote, error) {
	symbol, err := quotes.NormalizeSymbol(q.Symbol)
	if err != nil {
		return quotes.Quote{}, contractjson.At("symbol", err)
	}
	price, err := planwire.ExactNumber(q.Price.String())
	if err != nil || price <= 0 {
		return quotes.Quote{}, contractjson.At("price", contractjson.At("amount", errors.New("supply a positive USD price within engine precision")))
	}
	if q.AsOf.IsZero() || q.AsOf.UTC().Year() < 1 || q.AsOf.UTC().Year() > 9999 {
		return quotes.Quote{}, contractjson.At("asOf", errors.New("supply a market observation timestamp"))
	}
	row, err := quotes.Validate(quotes.Quote{Symbol: symbol, Price: price, AsOf: q.AsOf, Source: q.Source})
	return row, contractjson.At("source", err)
}

// SaveQuotes atomically saves a batch of dated prices and returns the normalized
// committed observations. A stale observation rejects the batch.
func (h *Household) SaveQuotes(ctx context.Context, items []QuoteObservation) ([]QuoteObservation, error) {
	if len(items) == 0 {
		return nil, contractjson.At("items", errors.New("supply at least one observation"))
	}
	rows := make([]quotes.Quote, len(items))
	saved := make([]QuoteObservation, len(items))
	seen := map[string]bool{}
	for i, item := range items {
		row, err := item.observation()
		if err == nil && seen[row.Symbol] {
			err = contractjson.At("symbol", fmt.Errorf("duplicate quote for %s", row.Symbol))
		}
		if err != nil {
			return nil, contractjson.At("items", contractjson.At(strconv.Itoa(i), err))
		}
		price, err := ParseUnitPrice(strconv.FormatFloat(row.Price, 'f', -1, 64))
		if err != nil {
			return nil, contractjson.At("items", contractjson.At(strconv.Itoa(i), contractjson.At("price", contractjson.At("amount", err))))
		}
		seen[row.Symbol] = true
		rows[i] = row
		saved[i] = QuoteObservation{Symbol: row.Symbol, Price: price, AsOf: row.AsOf.UTC(), Source: row.Source}
	}
	err := h.db.Update(ctx, func(tx household.Writer) error {
		for i, row := range rows {
			if err := invest.SaveDatedQuote(tx, row); err != nil {
				if _, ok := InputPointer(err); ok {
					return contractjson.At("items", contractjson.At(strconv.Itoa(i), err))
				}
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

// Quotes reads saved dated observations in symbol order. An empty filter selects
// every dated quote. A requested symbol without a dated price returns household.ErrNotFound.
func (h *Household) Quotes(ctx context.Context, symbols []string) ([]QuoteObservation, error) {
	wanted := map[string]bool{}
	for i, raw := range symbols {
		symbol, err := quotes.NormalizeSymbol(raw)
		if err != nil {
			return nil, contractjson.At("symbols", contractjson.At(strconv.Itoa(i), err))
		}
		wanted[symbol] = true
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]QuoteObservation, error) {
		records, err := storage.Scan(tx, "quote")
		if err != nil {
			return nil, err
		}
		result := []QuoteObservation{}
		for _, record := range records {
			symbol := record.Parts[0]
			if len(symbols) > 0 && !wanted[symbol] {
				continue
			}
			var item storage.Quote
			if err := json.Unmarshal(record.Value, &item); err != nil {
				return nil, err
			}
			if item.AsOf == nil {
				continue
			}
			stamp, err := time.Parse(time.RFC3339Nano, *item.AsOf)
			if err != nil {
				return nil, err
			}
			price, err := ParseUnitPrice(strconv.FormatFloat(item.Price, 'f', -1, 64))
			if err != nil {
				return nil, err
			}
			result = append(result, QuoteObservation{Symbol: symbol, Price: price, AsOf: stamp.UTC(), Source: item.Source})
			delete(wanted, symbol)
		}
		for symbol := range wanted {
			return nil, fmt.Errorf("no dated quote for %s: %w", symbol, household.ErrNotFound)
		}
		return result, nil
	})
}
