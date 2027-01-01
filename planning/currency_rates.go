package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// CurrencyAmount represents signed major units in the currency's ISO minor-unit precision.
type CurrencyAmount struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
}

// MinorUnits returns the signed integer amount at the currency’s ISO minor-unit precision.
func (m CurrencyAmount) MinorUnits() (int64, error) { return m.minor() }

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
	Currency         string `json:"currency"`
	ExpectedCurrency string `json:"expectedCurrency,omitempty"`
}
type SaveExchangeRatesRequest struct {
	Rates        []StatementQuote     `json:"rates"`
	StandingAuth *StandingAuthContext `json:"standingAuth,omitempty"`
}
type SaveExchangeRatesResult struct {
	Saved     int `json:"saved"`
	Unchanged int `json:"unchanged"`
}

const (
	currencyCollection         = "v1/currency"
	currencyRevisionCollection = "v1/currency_rev"
)

func currencyKey(kind, id string) household.Key {
	return household.Key{Collection: currencyCollection, Parts: []string{kind, id}}
}

type currencyRecord struct {
	Document string `json:"document"`
}

func encodeCurrencyRecord[T any](v T) ([]byte, []byte, error) {
	docBytes, err := json.Marshal(v)
	if err != nil {
		return nil, nil, err
	}
	currentBytes, err := json.Marshal(currencyRecord{string(docBytes)})
	if err != nil {
		return nil, nil, err
	}
	return docBytes, currentBytes, nil
}
func currencyLiveEffectiveAt(kind string, docBytes []byte, now time.Time) string {
	switch kind {
	case "rate", "posting":
		var obj struct {
			Date string `json:"date"`
		}
		if json.Unmarshal(docBytes, &obj) == nil && storage.ValidateEffectiveAt(obj.Date) == nil {
			return obj.Date
		}
	case "target":
		var obj struct {
			Month string `json:"month"`
		}
		if json.Unmarshal(docBytes, &obj) == nil && len(obj.Month) == 7 {
			candidate := obj.Month + "-01"
			if storage.ValidateEffectiveAt(candidate) == nil {
				return candidate
			}
		}
	}
	return now.UTC().Format("2006-01-02")
}
func writeCurrencyRecordDual(w household.Writer, kind, id string, docBytes, currentBytes []byte, prior *currencyRecord, now time.Time) error {
	parts := []string{kind, id}
	latest, err := storage.LatestRevision(w, currencyRevisionCollection, parts)
	if err != nil {
		return err
	}
	nextRev := latest + 1
	var seedPrior func(tx household.Writer) error
	if prior != nil && latest == 0 {
		priorDoc := prior.Document
		nextRev = 2
		seedPrior = func(tx household.Writer) error {
			return storage.SeedPriorCurrencyRecord(tx, kind, id, priorDoc)
		}
	}
	return storage.WriteDual(w, storage.DualWriteRequest{
		CurrentCollection:  currencyCollection,
		RevisionCollection: currencyRevisionCollection,
		EntityParts:        parts,
		CurrentValue:       currentBytes,
		SchemaVersion:      1,
		Revision:           nextRev,
		EffectiveAt:        currencyLiveEffectiveAt(kind, docBytes, now),
		RecordedAt:         now,
		Payload:            docBytes,
		SeedPrior:          seedPrior,
	})
}
func tombstoneCurrencyRecordDual(w household.Writer, kind, id string, prior currencyRecord, effectiveAt string, now time.Time) error {
	parts := []string{kind, id}
	latest, err := storage.LatestRevision(w, currencyRevisionCollection, parts)
	if err != nil {
		return err
	}
	nextRev := latest + 1
	var seedPrior func(tx household.Writer) error
	if latest == 0 {
		priorDoc := prior.Document
		nextRev = 2
		seedPrior = func(tx household.Writer) error {
			return storage.SeedPriorCurrencyRecord(tx, kind, id, priorDoc)
		}
	}
	if storage.ValidateEffectiveAt(effectiveAt) != nil {
		effectiveAt = now.UTC().Format("2006-01-02")
	}
	return storage.TombstoneDual(w, storage.DualWriteRequest{
		CurrentCollection:  currencyCollection,
		RevisionCollection: currencyRevisionCollection,
		EntityParts:        parts,
		SchemaVersion:      1,
		Revision:           nextRev,
		EffectiveAt:        effectiveAt,
		RecordedAt:         now,
		SeedPrior:          seedPrior,
	})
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
	return saveCurrencyRecordAt(w, kind, id, value, time.Now().UTC())
}

func saveCurrencyRecordAt[T any](w household.Writer, kind, id string, value T, now time.Time) (bool, error) {
	key := currencyKey(kind, id)
	docBytes, raw, err := encodeCurrencyRecord(value)
	if err != nil {
		return false, err
	}
	existing, err := w.Get(key)
	if err == nil {
		var doc currencyRecord
		if err = json.Unmarshal(existing, &doc); err != nil {
			return false, err
		}
		next := currencyRecord{Document: string(docBytes)}
		if doc == next {
			return false, nil
		}
		return false, fmt.Errorf("different %s already saved for %q: %w", kind, id, ErrRevisionConflict)
	}
	if !errors.Is(err, household.ErrNotFound) {
		return false, err
	}
	if err := writeCurrencyRecordDual(w, kind, id, docBytes, raw, nil, now); err != nil {
		return false, err
	}
	return true, nil
}

// SetReportingCurrency changes the presentation currency without rewriting source records.
// When ExpectedCurrency is non-empty, the write fails with ErrRevisionConflict without
// mutating stored state if the current reporting currency (initially "USD") differs.
func (h *Household) SetReportingCurrency(ctx context.Context, q ReportingCurrency) (ReportingCurrency, error) {
	if _, ok := nativeCurrencyPrecision(q.Currency); !ok {
		return ReportingCurrency{}, contractjson.At("currency", errors.New("supply a supported ISO currency"))
	}
	if q.ExpectedCurrency != "" {
		if _, ok := nativeCurrencyPrecision(q.ExpectedCurrency); !ok {
			return ReportingCurrency{}, contractjson.At("expectedCurrency", errors.New("supply a supported ISO currency"))
		}
	}
	next := ReportingCurrency{Currency: q.Currency}
	docBytes, raw, err := encodeCurrencyRecord(next)
	if err != nil {
		return ReportingCurrency{}, err
	}
	err = h.db.Update(ctx, func(w household.Writer) error {
		key := currencyKey("settings", "reporting")
		existing, err := w.Get(key)
		hadOld := err == nil
		if err != nil && !errors.Is(err, household.ErrNotFound) {
			return err
		}
		var oldRec currencyRecord
		current := "USD"
		if hadOld {
			if err := json.Unmarshal(existing, &oldRec); err != nil {
				return err
			}
			var oldVal ReportingCurrency
			if err := json.Unmarshal([]byte(oldRec.Document), &oldVal); err != nil {
				return err
			}
			current = oldVal.Currency
		}
		if q.ExpectedCurrency != "" && current != q.ExpectedCurrency {
			return &locatedError{
				pointer: "/expectedCurrency",
				cause:   fmt.Errorf("%w: reporting currency is currently %q, not %q", ErrRevisionConflict, current, q.ExpectedCurrency),
			}
		}
		if hadOld && oldRec.Document == string(docBytes) {
			return nil
		}
		var prior *currencyRecord
		if hadOld {
			prior = &oldRec
		}
		return writeCurrencyRecordDual(w, "settings", "reporting", docBytes, raw, prior, time.Now().UTC())
	})
	if err != nil {
		return ReportingCurrency{}, err
	}
	return next, nil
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
	if _, ok := nativeCurrencyPrecision(q.BaseCurrency); !ok {
		return contractjson.At("baseCurrency", errors.New("use a supported ISO currency"))
	}
	if _, ok := nativeCurrencyPrecision(q.QuoteCurrency); !ok {
		return contractjson.At("quoteCurrency", errors.New("use a supported ISO currency"))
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
	if !statementDecimal.MatchString(q.Rate) {
		return contractjson.At("rate", errors.New("supply a decimal with at most 20 integer and 12 fractional digits"))
	}
	rate, _ := new(big.Rat).SetString(q.Rate)
	if rate.Sign() <= 0 {
		return contractjson.At("rate", errors.New("supply a positive decimal rate with at most 12 fractional digits"))
	}
	return nil
}

// SaveExchangeRates atomically appends dated provider observations. Replays are idempotent.
func (h *Household) SaveExchangeRates(ctx context.Context, q SaveExchangeRatesRequest) (SaveExchangeRatesResult, error) {
	usingStandingAuth, evalNow, err := prepareStandingAuthOp(h, q.StandingAuth)
	if err != nil {
		return SaveExchangeRatesResult{}, err
	}
	if len(q.Rates) > 50000 {
		return SaveExchangeRatesResult{}, contractjson.At("rates", errors.New("at most 50000 observations per atomic batch"))
	}
	if len(q.Rates) == 0 {
		return SaveExchangeRatesResult{}, contractjson.At("rates", errors.New("supply at least one observation"))
	}
	var maxRateDate string
	for i, v := range q.Rates {
		if err := validateExchangeRate(v); err != nil {
			return SaveExchangeRatesResult{}, atItem("rates", i, err)
		}
		maxRateDate = maxISOString(maxRateDate, v.Date)
	}
	return transaction(ctx, h.db.Update, func(w household.Writer) (SaveExchangeRatesResult, error) {
		var (
			out       SaveExchangeRatesResult
			clock     resolvedStandingAuthClock
			preDigest string
			bsAsOf    string
			preBS     MonthlyCloseBalanceSheet
			now       time.Time
		)
		if usingStandingAuth {
			clock, err = resolveStandingAuthClockTx(w, evalNow)
			if err != nil {
				return out, err
			}
			now = normalizeTxNow(clock.EvalNow)
			preState, stateErr := stateSummaryTx(w)
			if stateErr != nil {
				return out, stateErr
			}
			preDigest = preState.Digest
			bsAsOf = maxISOString(clock.AuthEvalDate, maxRateDate)
			preBS, err = householdBalanceSheetAsOfTx(ctx, w, bsAsOf, nil)
			if err != nil {
				return out, err
			}
		} else {
			now = time.Now().UTC()
		}

		targets := make([]string, 0, len(q.Rates))
		idemParts := make([]string, 0, len(q.Rates)*2)
		for i, v := range q.Rates {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			a, b := v.BaseCurrency, v.QuoteCurrency
			if a > b {
				a, b = b, a
			}
			key := strings.Join([]string{v.Date, a, b, v.Source}, "/")
			changed, err := saveCurrencyRecordAt(w, "rate", key, v, now)
			if err != nil {
				return out, atItem("rates", i, err)
			}
			if changed {
				out.Saved++
			} else {
				out.Unchanged++
			}
			if usingStandingAuth {
				targets = append(targets, "rate:"+key)
				idemParts = append(idemParts, key, v.Rate)
			}
		}

		if usingStandingAuth {
			postBS, bsErr := householdBalanceSheetAsOfTx(ctx, w, bsAsOf, nil)
			if bsErr != nil {
				return SaveExchangeRatesResult{}, bsErr
			}
			impact := computeGrossBalanceSheetDelta(preBS, postBS)
			accounts := balanceSheetChangedAccountRefsTx(w, preBS, postBS)
			idemKey := q.StandingAuth.IdempotencyKey
			if idemKey == "" {
				idemKey = standingAuthDefaultIdemKey("save-exchange-rates", preDigest, idemParts...)
			}
			evalRes, evalErr := evaluateStandingAuthForOpTx(w, h.standingAuthScope, &clock, standingAuthOpEvalParams{
				StandingAuth:              q.StandingAuth,
				OperationClass:            StandingAuthClassQuoteUpdate,
				OperationName:             "save-exchange-rates",
				DomainAsOf:                maxRateDate,
				Domains:                   []string{"currency"},
				Accounts:                  accounts,
				Impact:                    &impact,
				IdempotencyKey:            idemKey,
				PreMutationSnapshotDigest: preDigest,
			})
			if evalErr != nil {
				return SaveExchangeRatesResult{}, evalErr
			}
			impactVal, _ := evalRes.SingleOpImpact.Value()
			if _, useErr := recordStandingAuthUsageIdempotentTx(
				w,
				clock,
				evalRes,
				h.standingAuthScope.ActorID,
				StandingAuthClassQuoteUpdate,
				"save-exchange-rates",
				idemKey,
				impactVal,
				targets,
				"",
				"",
				"",
			); useErr != nil {
				return SaveExchangeRatesResult{}, useErr
			}
		}
		return out, nil
	})
}

type currencyPair [2]string

func currencyPairKey(a, b string) currencyPair {
	if a > b {
		a, b = b, a
	}
	return currencyPair{a, b}
}

type currencyRates map[currencyPair][]StatementQuote

func indexCurrencyRates(quotes []StatementQuote) currencyRates {
	rates := make(currencyRates)
	for _, q := range quotes {
		pair := currencyPairKey(q.BaseCurrency, q.QuoteCurrency)
		rates[pair] = append(rates[pair], q)
	}
	for _, pair := range rates {
		slices.SortFunc(pair, func(a, b StatementQuote) int {
			if a.Date != b.Date {
				return strings.Compare(b.Date, a.Date)
			}
			return strings.Compare(a.Source, b.Source)
		})
	}
	return rates
}
func rateFactor(q StatementQuote, from string) *big.Rat {
	rate, _ := new(big.Rat).SetString(q.Rate)
	if q.BaseCurrency != from {
		return rate.Inv(rate)
	}
	return rate
}
func (rates currencyRates) eligible(a, b, date string) []StatementQuote {
	pair := rates[currencyPairKey(a, b)]
	i := sort.Search(len(pair), func(i int) bool { return pair[i].Date <= date })
	return pair[i:]
}

// Choose the newest eligible observation. A direct pair wins a same-date tie.
func (rates currencyRates) path(from, to, date string) ([]StatementQuote, bool) {
	if from == to {
		return nil, true
	}
	direct := rates.eligible(from, to, date)
	if from != "EUR" && to != "EUR" {
		first, second := rates.eligible(from, "EUR", date), rates.eligible("EUR", to, date)
		for i, j := 0, 0; i < len(first) && j < len(second); {
			a, b := first[i], second[j]
			if len(direct) > 0 && (a.Date <= direct[0].Date || b.Date <= direct[0].Date) {
				break
			}
			switch {
			case a.Date > b.Date || a.Date == b.Date && a.Source < b.Source:
				i++
			case b.Date > a.Date || b.Date == a.Date && b.Source < a.Source:
				j++
			default:
				return []StatementQuote{a, b}, true
			}
		}
	}
	if len(direct) > 0 {
		return direct[:1], true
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
