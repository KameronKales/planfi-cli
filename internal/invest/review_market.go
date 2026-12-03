package invest

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"sort"
	"strings"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// Only holdings can affect share valuations. Nested scenarios may specify the
// symbol as either ticker or symbol.
func heldSymbols(plan []byte) ([]string, error) {
	var root any
	if err := json.Unmarshal(plan, &root); err != nil {
		return nil, err
	}
	set := map[string]bool{}
	var visit func(any)
	visit = func(v any) {
		switch obj := v.(type) {
		case []any:
			for _, item := range obj {
				visit(item)
			}
		case map[string]any:
			if shares, ok := obj["shares"].(float64); ok && shares != 0 {
				for _, key := range []string{"ticker", "symbol"} {
					if s, ok := obj[key].(string); ok && s != "" {
						set[strings.ToUpper(strings.TrimSpace(s))] = true
						break
					}
				}
			}
			for k, item := range obj {
				if k != "statement" {
					visit(item)
				}
			} // a statement retains its own historical prices
		}
	}
	visit(root)
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out, nil
}

func captureReviewMarket(tx storage.Reader, r *review, date time.Time, maxAge int) (engine.History, []byte, error) {
	var h engine.History
	symbols, err := heldSymbols(r.Input)
	if err != nil {
		return h, nil, err
	}
	for _, sym := range symbols {
		q := quoteObservation{Symbol: sym}
		saved, e := storage.Get[storage.Quote](tx, storage.K("quote", sym))
		err = e
		q.Price, q.AsOf, q.Source = saved.Price, saved.AsOf, saved.Source
		if errors.Is(err, storage.ErrNotFound) {
			return h, nil, fmt.Errorf("missing quote for %s; record a dated price with planfi invest quote -as-of DATE %s PRICE", sym, sym)
		}
		if err != nil {
			return h, nil, err
		}
		if q.AsOf == nil {
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s valuation uses an undated %s price.", sym, q.Source))
		} else {
			stamp, err := time.Parse(time.RFC3339Nano, *q.AsOf)
			if err != nil {
				return h, nil, err
			}
			observed := stamp.UTC().Truncate(24 * time.Hour)
			days := int(date.Sub(observed).Hours() / 24)
			if observed.After(date) {
				return h, nil, fmt.Errorf("%s quote dated %s follows review date %s; use -show for an existing snapshot", sym, observed.Format(time.DateOnly), r.AsOf)
			}
			if days > maxAge {
				r.Warnings = append(r.Warnings, fmt.Sprintf("%s valuation uses a %d-day-old %s quote from %s.", sym, days, q.Source, observed.Format(time.DateOnly)))
			}
		}
		r.Quotes = append(r.Quotes, q)
	}
	ref, err := storage.Get[storage.Reference](tx, storage.K("reference", "history"))
	raw := ref.Payload
	r.HistorySource = ref.Provider
	if errors.Is(err, storage.ErrNotFound) {
		raw = bundledMarket
		r.HistorySource = "bundled"
	} else if err != nil {
		return h, nil, err
	}
	h, err = engine.DecodeHistory(raw)
	if err != nil {
		return h, nil, err
	}
	var opening time.Time
	for _, layout := range []string{time.DateOnly, "2006-01", "2006"} {
		opening, err = time.Parse(layout, h.YearlyDates[0])
		if err == nil {
			break
		}
	}
	if err != nil {
		return h, nil, err
	}
	lastComplete := date
	if date.AddDate(0, 0, 1).Month() == date.Month() {
		lastComplete = time.Date(date.Year(), date.Month(), 0, 0, 0, 0, 0, time.UTC)
	}
	months := min(len(h.MonthlyReturns), (lastComplete.Year()-opening.Year())*12+int(lastComplete.Month()-opening.Month()))
	if months <= 0 {
		return h, nil, errors.New("no completed market history intervals through the review date")
	}
	h.MonthlyReturns = h.MonthlyReturns[:months]
	if h.BondReturns != nil {
		h.BondReturns = h.BondReturns[:months]
	}
	h.YearlyDates = h.YearlyDates[:(months+11)/12]
	h.Prices = nil
	r.HistoryThrough = opening.AddDate(0, months, 0).Format("2006-01")
	raw, err = json.Marshal(h)
	if err != nil {
		return h, nil, err
	}
	r.HistoryDigest = digest(raw)
	h.AsOf = date
	h.Prices = map[string]float64{}
	for _, q := range r.Quotes {
		h.Prices[q.Symbol] = q.Price
	}
	return h, raw, nil
}

func decodeReviewMarket(raw []byte, qs []quoteObservation, asOf string) (engine.History, error) {
	h, err := engine.DecodeHistory(raw)
	if err != nil {
		return h, err
	}
	h.Prices = map[string]float64{}
	for _, q := range qs {
		h.Prices[q.Symbol] = q.Price
	}
	h.AsOf, err = time.Parse(time.DateOnly, asOf)
	if err != nil {
		return h, err
	}
	return h, engine.ValidatePrices(h.Prices)
}

func reviewResults(raw json.RawMessage, h engine.History) (map[string]float64, DecisionReport, error) {
	var d DecisionReport
	v, err := engine.Project(planwire.Projection{Numeric: raw, Reported: raw}, true, 0, false, h)
	if err != nil {
		return nil, d, err
	}
	buf, err := json.Marshal(v)
	if err != nil {
		return nil, d, err
	}
	var result struct {
		Data struct {
			Summary []struct {
				Numeric map[string]*float64 `json:"_num"`
			}
		}
	}
	if err = json.Unmarshal(buf, &result); err != nil {
		return nil, d, err
	}
	if len(result.Data.Summary) == 0 {
		return nil, d, errors.New("opening forecast row unavailable")
	}
	balances := map[string]float64{}
	row := result.Data.Summary[0].Numeric
	for _, k := range []string{"totalNetWorth", "liquidNetWorth", "cashValue", "stockValue", "realEstateEquity", "debtBalance", "debtAssetValue", "educationBalance", "lifestyleGoalValue", "speculativeValue"} {
		if row[k] == nil {
			// The engine omits educationBalance when education is included in other assets.
			if k == "educationBalance" {
				balances[k] = 0
				continue
			}
			return nil, d, fmt.Errorf("missing opening balance %s", k)
		}
		balances[k] = *row[k]
	}
	if reserve := row["restrictedEscrow"]; reserve != nil {
		balances["restrictedEscrow"] = *reserve
	}
	d, err = AnalyzeDecision(raw, h)
	return balances, d, err
}
