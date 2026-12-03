package planning

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// CurrencySecurityReportRequest uses the stored household reporting currency when Currency is empty.
type CurrencySecurityReportRequest struct {
	AccountIDs      []string           `json:"accountIds"`
	From            string             `json:"from"`
	Through         string             `json:"through"`
	CompleteRecords bool               `json:"completeRecords"`
	View            SecurityReportView `json:"view,omitempty"`
	Currency        string             `json:"currency,omitempty"`
}

// CurrencySecurityContribution expresses the amounts used to derive one security's gain and return.
type CurrencySecurityContribution struct {
	Symbol                        string         `json:"symbol"`
	Opening                       CurrencyAmount `json:"opening"`
	Closing                       CurrencyAmount `json:"closing"`
	TradingAndDividendCash        CurrencyAmount `json:"tradingAndDividendCash"`
	NetInKindReceived             CurrencyAmount `json:"netInKindReceived"`
	Gain                          CurrencyAmount `json:"gain"`
	OpeningPortfolioPoints        *float64       `json:"openingPortfolioPoints,omitempty"`
	AnnualizedMoneyWeightedReturn *float64       `json:"annualizedMoneyWeightedReturn,omitempty"`
	MoneyWeightedUnavailable      string         `json:"moneyWeightedUnavailable,omitempty"`
}

// SecurityRateEvidence records the actual quote path used on a statement or settlement date.
type SecurityRateEvidence struct {
	Date  string           `json:"date"`
	Rates []StatementQuote `json:"rates"`
}

type CurrencySecurityReportResult struct {
	From          string                         `json:"from"`
	Through       string                         `json:"through"`
	Currency      string                         `json:"currency"`
	View          SecurityReportView             `json:"view"`
	SecurityCount int                            `json:"securityCount"`
	Rows          []CurrencySecurityContribution `json:"rows"`
	FilteredGain  CurrencyValue                  `json:"filteredGain"`
	HouseholdGain CurrencyValue                  `json:"householdGain"`
	RemainingGain CurrencyValue                  `json:"remainingGain"`
	RateEvidence  []SecurityRateEvidence         `json:"rateEvidence"`
	Unavailable   string                         `json:"unavailable,omitempty"`
}

type securityExchange struct {
	currency string
	rates    currencyRates
	paths    map[string][]StatementQuote
}

type missingSecurityRate struct{ currency, date string }

func (e missingSecurityRate) Error() string {
	return fmt.Sprintf("missing USD to %s exchange rate on or before %s", e.currency, e.date)
}

// The shared attribution and IRR routines operate on integer amounts in a uniform
// unit. For a translated report that internal unit is the chosen currency's minor
// unit. Only CurrencyAmount values leave the public currency-report method.
func (fx *securityExchange) translate(v USD, date string) (USD, error) {
	if fx == nil || fx.currency == "USD" || v.Cents() == 0 {
		return v, nil
	}
	money, path, known, err := convertCurrency(currencyAmount("USD", v.Cents()), fx.currency, date, fx.rates)
	if err != nil {
		return USD{}, err
	}
	if !known {
		return USD{}, missingSecurityRate{fx.currency, date}
	}
	fx.paths[date] = path
	n, err := money.minor()
	return USDFromCents(n), err
}

func (fx *securityExchange) period(tx household.Reader, q PortfolioPerformanceRequest) (PortfolioPerformanceResult, error) {
	var r PortfolioPerformanceResult
	seen := map[string]bool{}
	var histories [][]InvestmentAccountDetail
	var opening, closing USD
	for i, id := range q.AccountIDs {
		seen[id] = true
		hist, err := readValuations(tx, id)
		if err != nil {
			return r, atItem("accountIds", i, err)
		}
		histories = append(histories, hist)
		first, last := Balance{}, Balance{}
		for _, d := range hist {
			if d.isBrokerageActivity() {
				continue
			}
			switch d.Account.AsOf {
			case q.From:
				first = d.Account.Balance
			case q.Through:
				last = d.Account.Balance
			}
		}
		for _, point := range []struct {
			balance Balance
			date    string
			sum     *USD
		}{{first, q.From, &opening}, {last, q.Through, &closing}} {
			v, known := point.balance.Value()
			if !known {
				r.SecurityAttribution = &SecurityAttributionReport{Unavailable: "supply a known statement balance for " + id + " on " + point.date}
				return r, nil
			}
			v, err = fx.translate(v, point.date)
			if err != nil {
				return r, err
			}
			*point.sum, err = addMoney(*point.sum, v)
			if err != nil {
				return r, err
			}
		}
	}
	flows, err := selectedInvestmentFlows(tx, q)
	if err != nil {
		return r, err
	}
	r.Flows = flows
	gain := new(big.Int).Sub(big.NewInt(closing.Cents()), big.NewInt(opening.Cents()))
	for _, flow := range flows {
		from, to := seen[flow.FromAccount], seen[flow.ToAccount]
		if from == to {
			continue
		}
		amount, err := fx.translate(flow.Amount, flow.Date)
		if err != nil {
			return r, err
		}
		if to {
			gain.Sub(gain, big.NewInt(amount.Cents()))
		} else {
			gain.Add(gain, big.NewInt(amount.Cents()))
		}
	}
	if !gain.IsInt64() {
		return r, errors.New("household gain exceeds signed 64-bit minor units")
	}
	r.Household.Opening = KnownBalance(opening)
	r.Household.InvestmentGain = KnownBalance(USDFromCents(gain.Int64()))
	r.SecurityAttribution, err = securityAttribution(q, histories, r, fx)
	return r, err
}

// CurrencySecurityReport translates each dated statement mark and settled cash flow
// before calculating gain, contribution and annualized personal return from one stored snapshot.
func (h *Household) CurrencySecurityReport(ctx context.Context, request CurrencySecurityReportRequest) (CurrencySecurityReportResult, error) {
	q := PortfolioPerformanceRequest{AccountIDs: request.AccountIDs, From: request.From, Through: request.Through, SecurityAttribution: "complete-records"}
	r := CurrencySecurityReportResult{From: q.From, Through: q.Through, View: request.View, Currency: request.Currency, Rows: []CurrencySecurityContribution{}, RateEvidence: []SecurityRateEvidence{}}
	if !request.CompleteRecords {
		return r, contractjson.At("completeRecords", errors.New("set true only for fully identified statements and complete intervening activity"))
	}
	if err := validatePerformanceSelection(q); err != nil {
		return r, err
	}
	if err := r.View.normalize(); err != nil {
		return r, err
	}
	if _, ok := nativeCurrencyPrecision(r.Currency); r.Currency != "" && !ok {
		return r, contractjson.At("currency", errors.New("supply a supported ISO currency"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (CurrencySecurityReportResult, error) {
		var err error
		if r.Currency == "" {
			r.Currency, err = reportingCurrency(tx)
			if err != nil {
				return r, err
			}
		}
		fx := securityExchange{currency: r.Currency, paths: map[string][]StatementQuote{}}
		if r.Currency != "USD" {
			quotes, err := currencyRecords[StatementQuote](tx, "rate")
			if err != nil {
				return r, err
			}
			fx.rates = indexCurrencyRates(quotes)
		}
		period, err := fx.period(tx, q)
		for date, rates := range fx.paths {
			r.RateEvidence = append(r.RateEvidence, SecurityRateEvidence{date, rates})
		}
		slices.SortFunc(r.RateEvidence, func(a, b SecurityRateEvidence) int { return strings.Compare(a.Date, b.Date) })
		report := SecurityReportResult{View: r.View}
		var missing missingSecurityRate
		if errors.As(err, &missing) {
			r.Unavailable = missing.Error()
			report.HouseholdGain = period.Household.InvestmentGain
		} else if err != nil {
			return r, err
		} else {
			report, err = filterSecurityReport(report, period)
			if err != nil {
				return r, err
			}
			r.Unavailable = report.Unavailable
		}
		r.SecurityCount = report.SecurityCount
		value := func(v USD) CurrencyAmount { return currencyAmount(r.Currency, v.Cents()) }
		balance := func(b Balance) CurrencyValue {
			if v, ok := b.Value(); ok {
				return knownCurrency(value(v))
			}
			return missingCurrency(r.Unavailable)
		}
		r.HouseholdGain = balance(report.HouseholdGain)
		r.FilteredGain = balance(report.FilteredGain)
		r.RemainingGain = balance(report.RemainingGain)
		for _, s := range report.Rows {
			r.Rows = append(r.Rows, CurrencySecurityContribution{Symbol: s.Symbol, Opening: value(s.Opening), Closing: value(s.Closing), TradingAndDividendCash: value(s.TradingAndDividendCash), NetInKindReceived: value(s.NetInKindReceived), Gain: value(s.Gain), OpeningPortfolioPoints: s.OpeningPortfolioPoints, AnnualizedMoneyWeightedReturn: s.AnnualizedMoneyWeightedReturn, MoneyWeightedUnavailable: s.MoneyWeightedUnavailable})
		}
		return r, nil
	})
}
