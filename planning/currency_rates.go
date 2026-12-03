package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// CurrencyAmount represents signed major units in the currency's ISO minor-unit precision.
type CurrencyAmount struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
}

func (m CurrencyAmount) minor() (int64, error) {
	precision, ok := nativeCurrencyPrecision(m.Currency)
	if !ok {
		return 0, errors.New("supply a supported ISO currency with defined minor units")
	}
	raw := strings.TrimPrefix(m.Amount, "-")
	if !statementDecimal.MatchString(raw) {
		return 0, errors.New("supply a signed decimal amount")
	}
	whole, frac, _ := strings.Cut(raw, ".")
	if len(frac) > precision {
		return 0, fmt.Errorf("%s uses at most %d fractional digits", m.Currency, precision)
	}
	digits := whole + frac + strings.Repeat("0", precision-len(frac))
	if strings.HasPrefix(m.Amount, "-") {
		digits = "-" + digits
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, errors.New("amount exceeds signed 64-bit minor units")
	}
	return n, nil
}
func currencyAmount(currency string, minor int64) CurrencyAmount {
	precision, _ := nativeCurrencyPrecision(currency)
	n := big.NewInt(minor)
	negative := n.Sign() < 0
	s := n.Abs(n).String()
	if precision > 0 {
		if len(s) <= precision {
			s = strings.Repeat("0", precision+1-len(s)) + s
		}
		pos := len(s) - precision
		s = s[:pos] + "." + s[pos:]
	}
	if negative {
		s = "-" + s
	}
	return CurrencyAmount{currency, s}
}

type ReportingCurrency struct {
	Currency string `json:"currency"`
}
type SaveExchangeRatesRequest struct {
	Rates []StatementQuote `json:"rates"`
}
type SaveExchangeRatesResult struct {
	Saved     int `json:"saved"`
	Unchanged int `json:"unchanged"`
}

const currencyCollection = "v1/currency"

func currencyKey(kind, id string) household.Key {
	return household.Key{Collection: currencyCollection, Parts: []string{kind, id}}
}

type currencyRecord struct {
	Document string `json:"document"`
}

func currencyDocument[T any](v T) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.Marshal(currencyRecord{string(b)})
}
func decodeCurrencyRecord[T any](b []byte, v *T) error {
	var rec currencyRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return err
	}
	return json.Unmarshal([]byte(rec.Document), v)
}
func currencyRecords[T any](r household.Reader, kind string) ([]T, error) {
	rows, err := r.Scan(currencyCollection, household.ScanOptions{Prefix: []string{kind}})
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(rows))
	for _, row := range rows {
		var v T
		if err := decodeCurrencyRecord(row.Value, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}
func saveCurrencyRecord[T any](w household.Writer, kind, id string, value T) (bool, error) {
	key := currencyKey(kind, id)
	raw, err := currencyDocument(value)
	if err != nil {
		return false, err
	}
	existing, err := w.Get(key)
	if err == nil {
		var doc currencyRecord
		if err = json.Unmarshal(existing, &doc); err != nil {
			return false, err
		}
		var next currencyRecord
		if err = json.Unmarshal(raw, &next); err != nil {
			return false, err
		}
		if doc == next {
			return false, nil
		}
		return false, fmt.Errorf("different %s already saved for %q: %w", kind, id, ErrRevisionConflict)
	}
	if !errors.Is(err, household.ErrNotFound) {
		return false, err
	}
	return true, w.Put(key, raw)
}
func (h *Household) SetReportingCurrency(ctx context.Context, q ReportingCurrency) (ReportingCurrency, error) {
	if _, ok := nativeCurrencyPrecision(q.Currency); !ok {
		return q, contractjson.At("currency", errors.New("supply a supported ISO currency"))
	}
	raw, err := currencyDocument(q)
	if err != nil {
		return q, err
	}
	return q, h.db.Update(ctx, func(w household.Writer) error { return w.Put(currencyKey("settings", "reporting"), raw) })
}
func reportingCurrency(r household.Reader) (string, error) {
	b, err := r.Get(currencyKey("settings", "reporting"))
	if errors.Is(err, household.ErrNotFound) {
		return "USD", nil
	}
	if err != nil {
		return "", err
	}
	var q ReportingCurrency
	err = decodeCurrencyRecord(b, &q)
	return q.Currency, err
}
func validateExchangeRate(q StatementQuote) error {
	for key, value := range map[string]string{"baseCurrency": q.BaseCurrency, "quoteCurrency": q.QuoteCurrency} {
		if _, ok := nativeCurrencyPrecision(value); !ok {
			return contractjson.At(key, errors.New("use a supported ISO currency"))
		}
	}
	if q.BaseCurrency == q.QuoteCurrency {
		return contractjson.At("quoteCurrency", errors.New("use two different currencies"))
	}
	if !validBankDate(q.Date) {
		return contractjson.At("date", errors.New("supply a civil observation date"))
	}
	if !inventoryLabel(q.Source) {
		return contractjson.At("source", errors.New("identify the rate provider or statement"))
	}
	rate, ok := new(big.Rat).SetString(q.Rate)
	if !statementDecimal.MatchString(q.Rate) || !ok || rate.Sign() <= 0 {
		return contractjson.At("rate", errors.New("supply a positive decimal rate with at most 12 fractional digits"))
	}
	return nil
}
func (h *Household) SaveExchangeRates(ctx context.Context, q SaveExchangeRatesRequest) (SaveExchangeRatesResult, error) {
	if len(q.Rates) > 50000 {
		return SaveExchangeRatesResult{}, contractjson.At("rates", errors.New("at most 50000 observations per atomic batch"))
	}
	if len(q.Rates) == 0 {
		return SaveExchangeRatesResult{}, contractjson.At("rates", errors.New("supply at least one observation"))
	}
	return transaction(ctx, h.db.Update, func(w household.Writer) (SaveExchangeRatesResult, error) {
		var out SaveExchangeRatesResult
		for i, v := range q.Rates {
			if err := validateExchangeRate(v); err != nil {
				return out, atItem("rates", i, err)
			}
			a, b := v.BaseCurrency, v.QuoteCurrency
			if a > b {
				a, b = b, a
			}
			key := strings.Join([]string{v.Date, a, b, v.Source}, "/")
			changed, err := saveCurrencyRecord(w, "rate", key, v)
			if err != nil {
				return out, atItem("rates", i, err)
			}
			if changed {
				out.Saved++
			} else {
				out.Unchanged++
			}
		}
		return out, nil
	})
}

type currencyRates []StatementQuote

func (rates currencyRates) sorted() currencyRates {
	slices.SortFunc(rates, func(a, b StatementQuote) int {
		if a.Date != b.Date {
			return strings.Compare(b.Date, a.Date)
		}
		return strings.Compare(a.Source, b.Source)
	})
	return rates
}
func paired(q StatementQuote, from, to string) bool {
	return q.BaseCurrency == from && q.QuoteCurrency == to || q.QuoteCurrency == from && q.BaseCurrency == to
}
func rateFactor(q StatementQuote, from string) *big.Rat {
	rate, _ := new(big.Rat).SetString(q.Rate)
	if from != q.BaseCurrency {
		return rate.Inv(rate)
	}
	return rate
}

// Prefer a direct observation, then two original EUR legs from one provider on one date.
func (rates currencyRates) path(from, to, date string) ([]StatementQuote, bool) {
	if from == to {
		return nil, true
	}
	for _, q := range rates {
		if q.Date <= date && paired(q, from, to) {
			return []StatementQuote{q}, true
		}
	}
	if from == "EUR" || to == "EUR" {
		return nil, false
	}
	var first, second *StatementQuote
	var prevDate, prevSource string
	for i := range rates {
		q := &rates[i]
		if q.Date > date {
			continue
		}
		if q.Date != prevDate || q.Source != prevSource {
			first = nil
			second = nil
			prevDate, prevSource = q.Date, q.Source
		}
		if paired(*q, from, "EUR") {
			first = q
		}
		if paired(*q, "EUR", to) {
			second = q
		}
		if first != nil && second != nil {
			return []StatementQuote{*first, *second}, true
		}
	}
	return nil, false
}
func currencyFactorPower(c string) *big.Int {
	n, _ := nativeCurrencyPrecision(c)
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}
func convertCurrency(v CurrencyAmount, to, date string, rates currencyRates) (CurrencyAmount, []StatementQuote, bool, error) {
	n, err := v.minor()
	if err != nil {
		return CurrencyAmount{}, nil, false, err
	}
	path, ok := rates.path(v.Currency, to, date)
	if !ok && n != 0 {
		return CurrencyAmount{}, nil, false, nil
	}
	exact := new(big.Rat).SetFrac(big.NewInt(n), currencyFactorPower(v.Currency))
	from := v.Currency
	for _, q := range path {
		exact.Mul(exact, rateFactor(q, from))
		if from == q.BaseCurrency {
			from = q.QuoteCurrency
		} else {
			from = q.BaseCurrency
		}
	}
	exact.Mul(exact, new(big.Rat).SetInt(currencyFactorPower(to)))
	// Round once in the destination currency, ties away from zero.
	negative := exact.Sign() < 0
	exact.Abs(exact)
	whole, rem := new(big.Int), new(big.Int)
	whole.QuoRem(exact.Num(), exact.Denom(), rem)
	if rem.Lsh(rem, 1).Cmp(exact.Denom()) >= 0 {
		whole.Add(whole, big.NewInt(1))
	}
	if negative {
		whole.Neg(whole)
	}
	if !whole.IsInt64() {
		return CurrencyAmount{}, path, false, errors.New("conversion exceeds signed 64-bit minor units")
	}
	return currencyAmount(to, whole.Int64()), path, true, nil
}
