package planning

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// NativeStatementBalance preserves the quantity of a custodian's statement
// in its original currency. The enclosing account supplies the statement date.
type NativeStatementBalance struct {
	Currency string          `json:"currency"`
	Amount   string          `json:"amount"`
	Quote    *StatementQuote `json:"quote,omitempty"`
}

func (n *NativeStatementBalance) UnmarshalJSON(raw []byte) error {
	type wire NativeStatementBalance
	return contractjson.Object(raw, (*wire)(n))
}

// StatementQuote states how many quote-currency units buy one base-currency
// unit on Date. The pair consists of the native statement currency and USD.
type StatementQuote struct {
	BaseCurrency  string `json:"baseCurrency"`
	QuoteCurrency string `json:"quoteCurrency"`
	Rate          string `json:"rate"`
	Date          string `json:"date"`
	Source        string `json:"source"`
}

func (q *StatementQuote) UnmarshalJSON(raw []byte) error {
	type wire StatementQuote
	return contractjson.Object(raw, (*wire)(q))
}

var statementDecimal = regexp.MustCompile(`^(0|[1-9][0-9]{0,19})(\.[0-9]{1,12})?$`)

// ValueUSD values this native quantity at the supplied statement date without
// opening a store. A nonzero unquoted amount remains unknown.
func (n NativeStatementBalance) ValueUSD(asOf string) (Balance, error) {
	if _, err := performanceDate(asOf); err != nil {
		return Balance{}, contractjson.At("asOf", err)
	}
	precision, supported := nativeCurrencyPrecision(n.Currency)
	if !supported || n.Currency == "USD" {
		return Balance{}, contractjson.At("currency", errors.New("use a supported non-USD ISO 4217 currency with defined minor units"))
	}
	_, frac, _ := strings.Cut(n.Amount, ".")
	if !statementDecimal.MatchString(n.Amount) || len(frac) > precision {
		return Balance{}, contractjson.At("amount", fmt.Errorf("use a nonnegative decimal quantity with at most %d fractional digits for %s", precision, n.Currency))
	}
	quantity, _ := new(big.Rat).SetString(n.Amount)
	if n.Quote == nil {
		if quantity.Sign() == 0 {
			return KnownBalance(USD{}), nil
		}
		return Balance{}, nil
	}
	rate, err := n.Quote.usdPerUnit(n.Currency, asOf)
	if err != nil {
		return Balance{}, contractjson.At("quote", err)
	}
	// Round the exact translated value to cents once. Inputs are nonnegative;
	// at exactly half a cent the reported value is rounded up.
	cents := new(big.Rat).Mul(quantity, rate)
	cents.Mul(cents, big.NewRat(100, 1))
	rounded, remainder := new(big.Int), new(big.Int)
	rounded.QuoRem(cents.Num(), cents.Denom(), remainder)
	if remainder.Lsh(remainder, 1).Cmp(cents.Denom()) >= 0 {
		rounded.Add(rounded, big.NewInt(1))
	}
	if !rounded.IsInt64() {
		return Balance{}, contractjson.At("amount", errors.New("translated USD value is outside signed 64-bit cents"))
	}
	return KnownBalance(USDFromCents(rounded.Int64())), nil
}

func (q StatementQuote) usdPerUnit(currency, asOf string) (*big.Rat, error) {
	counterCurrency := "USD"
	if q.BaseCurrency == "USD" {
		counterCurrency = currency
	} else if q.BaseCurrency != currency {
		return nil, contractjson.At("baseCurrency", errors.New("base currency must be USD or the original statement currency"))
	}
	if q.QuoteCurrency != counterCurrency {
		return nil, contractjson.At("quoteCurrency", fmt.Errorf("expected %s per unit of %s", counterCurrency, q.BaseCurrency))
	}
	if _, err := performanceDate(q.Date); err != nil || q.Date > asOf {
		return nil, contractjson.At("date", errors.New("supply the observed rate date on or before the statement close"))
	}
	if !inventoryLabel(q.Source) {
		return nil, contractjson.At("source", errors.New("identify the source of the observed exchange rate"))
	}
	if !statementDecimal.MatchString(q.Rate) {
		return nil, contractjson.At("rate", errors.New("use a positive decimal string with at most 20 integer and 12 fractional digits"))
	}
	rate, _ := new(big.Rat).SetString(q.Rate)
	if rate.Sign() == 0 {
		return nil, contractjson.At("rate", errors.New("exchange rate must be positive"))
	}
	if q.BaseCurrency == "USD" {
		rate.Inv(rate)
	}
	return rate, nil
}

// A correction can arrive after a later-dated statement. Choose the newest
// eligible date, breaking a same-date tie by the later observation revision.
func valuationAsOf(history []InvestmentAccountDetail, date string) (InvestmentAccountDetail, bool) {
	var latest InvestmentAccountDetail
	var latestRev int64
	for _, d := range history {
		at := d.Account.AsOf
		if at == "" || at > date || at < latest.Account.AsOf {
			continue
		}
		dRev := parseCanonicalCounterRevision(d.Revision)
		if at != latest.Account.AsOf || dRev > latestRev {
			latest = d
			latestRev = dRev
		}
	}
	return latest, latest.Revision != ""
}

// Active ISO 4217 codes with numeric minor units, SIX List One, 2026-09-17.
// Source and update procedure are recorded in docs/data-sources.md.
func nativeCurrencyPrecision(currency string) (int, bool) {
	switch currency {
	case "BIF", "CLP", "DJF", "GNF", "ISK", "JPY", "KMF", "KRW", "PYG", "RWF", "UGX", "UYI",
		"VND", "VUV", "XAF", "XOF", "XPF":
		return 0, true
	case "AED", "AFN", "ALL", "AMD", "AOA", "ARS", "AUD", "AWG", "AZN", "BAM", "BBD", "BDT",
		"BMD", "BND", "BOB", "BOV", "BRL", "BSD", "BTN", "BWP", "BYN", "BZD", "CAD", "CDF",
		"CHE", "CHF", "CHW", "CNY", "COP", "COU", "CRC", "CUP", "CVE", "CZK", "DKK", "DOP",
		"DZD", "EGP", "ERN", "ETB", "EUR", "FJD", "FKP", "GBP", "GEL", "GHS", "GIP", "GMD",
		"GTQ", "GYD", "HKD", "HNL", "HTG", "HUF", "IDR", "ILS", "INR", "IRR", "JMD", "KES",
		"KGS", "KHR", "KPW", "KYD", "KZT", "LAK", "LBP", "LKR", "LRD", "LSL", "MAD", "MDL",
		"MGA", "MKD", "MMK", "MNT", "MOP", "MRU", "MUR", "MVR", "MWK", "MXN", "MXV", "MYR",
		"MZN", "NAD", "NGN", "NIO", "NOK", "NPR", "NZD", "PAB", "PEN", "PGK", "PHP", "PKR",
		"PLN", "QAR", "RON", "RSD", "RUB", "SAR", "SBD", "SCR", "SDG", "SEK", "SGD", "SHP",
		"SLE", "SOS", "SRD", "SSP", "STN", "SVC", "SYP", "SZL", "THB", "TJS", "TMT", "TOP",
		"TRY", "TTD", "TWD", "TZS", "UAH", "USD", "USN", "UYU", "UZS", "VED", "VES", "WST",
		"XAD", "XCD", "XCG", "YER", "ZAR", "ZMW", "ZWG":
		return 2, true
	case "BHD", "IQD", "JOD", "KWD", "LYD", "OMR", "TND":
		return 3, true
	case "CLF", "UYW":
		return 4, true
	}
	return 0, false
}
