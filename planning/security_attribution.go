package planning

import (
	"errors"
	"math"
	"math/big"
	"slices"
	"strings"
)

// SecurityContribution explains one symbol's gain from its endpoint marks and net
// settled activity. NetInKindReceived is positive for transfers into the selection.
type SecurityContribution struct {
	Symbol                        string   `json:"symbol"`
	Opening                       USD      `json:"opening"`
	Closing                       USD      `json:"closing"`
	TradingAndDividendCash        USD      `json:"tradingAndDividendCash"`
	NetInKindReceived             USD      `json:"netInKindReceived"`
	Gain                          USD      `json:"gain"`
	OpeningPortfolioPoints        *float64 `json:"openingPortfolioPoints,omitempty"`
	AnnualizedMoneyWeightedReturn *float64 `json:"annualizedMoneyWeightedReturn,omitempty"`
	MoneyWeightedUnavailable      string   `json:"moneyWeightedUnavailable,omitempty"`
}

// SecurityAttributionReport reconciles the securities to the observed household gain.
// RemainingGain includes interest and any other balance change outside named securities.
type SecurityAttributionReport struct {
	Securities    []SecurityContribution `json:"securities"`
	RemainingGain Balance                `json:"remainingGain"`
	Unavailable   string                 `json:"unavailable,omitempty"`
}

func securityAttribution(q PortfolioPerformanceRequest, histories [][]InvestmentAccountDetail, performance PortfolioPerformanceResult, fx *securityExchange) (*SecurityAttributionReport, error) {
	report := &SecurityAttributionReport{Securities: []SecurityContribution{}}
	gain, known := performance.Household.InvestmentGain.Value()
	if !known {
		report.Unavailable = "supply known balances and security marks on both requested statement dates"
		return report, nil
	}
	rows := map[string]*SecurityContribution{}
	capitalFlows := map[string]map[string]USD{}
	row := func(symbol string) *SecurityContribution {
		if rows[symbol] == nil {
			rows[symbol] = &SecurityContribution{Symbol: symbol}
		}
		return rows[symbol]
	}
	for _, history := range histories {
		var first, last InvestmentAccountDetail
		for _, d := range history {
			date := d.Account.AsOf
			if !d.isBrokerageActivity() {
				switch date {
				case q.From:
					first = d
				case q.Through:
					last = d
				}
				continue
			}
			if date <= q.From || date > q.Through {
				continue
			}
			var dst *USD
			var amount USD
			var symbol string
			switch {
			case d.Execution != nil:
				symbol = d.Execution.Trade.Symbol
				dst = &row(symbol).TradingAndDividendCash
				amount = d.Execution.CashChange
			case d.Dividend != nil:
				symbol = d.Dividend.Dividend.Symbol
				dst = &row(symbol).TradingAndDividendCash
				amount = d.Dividend.CashChange
			case d.Transfer != nil:
				symbol = d.Transfer.Symbol
				dst = &row(symbol).NetInKindReceived
				amount = d.Transfer.TransferValue
				if d.Account.ID == d.Transfer.Transfer.FromAccount {
					amount = USDFromCents(-amount.cents)
				}
			default:
				continue // Cash interest and stock splits contribute no security cash settlement.
			}
			amount, err := fx.translate(amount, date)
			if err != nil {
				return nil, err
			}
			*dst, err = addMoney(*dst, amount)
			if err != nil {
				return nil, err
			}
			// Investor outlays are positive for the personal-return solver. In-kind
			// arrivals supply capital; cash from dividends and sells returns it.
			capital := amount
			if d.Transfer == nil {
				if amount.cents == math.MinInt64 {
					return nil, errors.New("security capital flow exceeds the supported minor-unit range")
				}
				capital = USDFromCents(-amount.cents)
			}
			if capitalFlows[symbol] == nil {
				capitalFlows[symbol] = map[string]USD{}
			}
			dated := capitalFlows[symbol]
			dated[date], err = addMoney(dated[date], capital)
			if err != nil {
				return nil, err
			}
		}
		for index, d := range []InvestmentAccountDetail{first, last} {
			if d.HoldingsStatus == "over-itemized" {
				report.Unavailable = "security marks exceed the balance for " + d.Account.ID + " on " + d.Account.AsOf
				return report, nil
			}
			for _, h := range d.Account.Holdings {
				if h.AssetClass == "cash" {
					continue
				}
				if h.Symbol == "" {
					report.Unavailable = "identify each security by symbol for " + d.Account.ID + " on " + d.Account.AsOf
					return report, nil
				}
				current := row(h.Symbol)
				dst := &current.Opening
				if index == 1 {
					dst = &current.Closing
				}
				value, err := fx.translate(h.Value, d.Account.AsOf)
				if err != nil {
					return nil, err
				}
				*dst, err = addMoney(*dst, value)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	opening, _ := performance.Household.Opening.Value()
	points := opening.cents > 0
	for _, f := range performance.Flows {
		if slices.Contains(q.AccountIDs, f.FromAccount) != slices.Contains(q.AccountIDs, f.ToAccount) {
			points = false
			break
		}
	}
	remainder := big.NewInt(gain.cents)
	for _, r := range rows {
		v := new(big.Int).Sub(big.NewInt(r.Closing.cents), big.NewInt(r.Opening.cents))
		v.Add(v, big.NewInt(r.TradingAndDividendCash.cents))
		v.Sub(v, big.NewInt(r.NetInKindReceived.cents))
		if !v.IsInt64() {
			return nil, errors.New("security gain exceeds the supported USD range")
		}
		r.Gain = USDFromCents(v.Int64())
		r.AnnualizedMoneyWeightedReturn, r.MoneyWeightedUnavailable = personalReturn(q.From, q.Through, r.Opening, r.Closing, capitalFlows[r.Symbol])
		if points {
			n := 100 * float64(r.Gain.cents) / float64(opening.cents)
			r.OpeningPortfolioPoints = &n
		}
		remainder.Sub(remainder, v)
		report.Securities = append(report.Securities, *r)
	}
	if !remainder.IsInt64() {
		return nil, errors.New("remaining portfolio gain exceeds the supported USD range")
	}
	report.RemainingGain = KnownBalance(USDFromCents(remainder.Int64()))
	slices.SortFunc(report.Securities, func(a, b SecurityContribution) int { return strings.Compare(a.Symbol, b.Symbol) })
	return report, nil
}
