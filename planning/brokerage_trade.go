package planning

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BrokerageLot identifies the remaining whole shares of a specific purchase.
type BrokerageLot struct {
	ID       string `json:"id"`
	Acquired string `json:"acquired"`
	Shares   int64  `json:"shares"`
}

// BrokerageTrade describes a settled USD US-equity fill. Dates are trade dates;
// settled cash and shares are recorded together on that date. Buy IDs become lot IDs.
type BrokerageTrade struct {
	ID         string `json:"id"`
	Date       string `json:"date"`
	Side       string `json:"side"`
	Symbol     string `json:"symbol"`
	LotID      string `json:"lotId,omitempty"`
	Shares     int64  `json:"shares"`
	Price      USD    `json:"price"`
	Commission USD    `json:"commission"`
}

func (t *BrokerageTrade) UnmarshalJSON(raw []byte) error {
	type wire BrokerageTrade
	return contractjson.Object(raw, (*wire)(t))
}

func (l *BrokerageLot) UnmarshalJSON(raw []byte) error {
	type wire BrokerageLot
	return contractjson.Object(raw, (*wire)(l))
}

// PostBrokerageTradeRequest pins the account revision read before posting.
type PostBrokerageTradeRequest struct {
	Account  string         `json:"account"`
	Revision int64          `json:"revision"`
	Trade    BrokerageTrade `json:"trade"`
}

// BrokerageExecution retains the fill, its signed settled cash change, and the
// basis and gain recognized on a sale, before taxes or wash-sale adjustments.
type BrokerageExecution struct {
	Trade          BrokerageTrade `json:"trade"`
	CashChange     USD            `json:"cashChange"`
	AllocatedBasis USD            `json:"allocatedBasis"`
	RealizedGain   USD            `json:"realizedGain"`
}

// Brokerage activity snapshots share the existing account/valuation transaction and backup
// format. Ordinary observations retain their original account JSON document.
type storedBrokerageSnapshot struct {
	Account   *InvestmentAccount        `json:"account"`
	Execution *BrokerageExecution       `json:"execution,omitempty"`
	Dividend  *BrokerageDividendReceipt `json:"dividend,omitempty"`
}

func validateBrokerageLot(a InvestmentAccount, h InvestmentHolding) error {
	if h.Lot == nil {
		return nil
	}
	if a.Kind != "brokerage" || h.AssetClass != "us_equity" || !inventoryLabel(h.Symbol) || h.Symbol != strings.ToUpper(h.Symbol) || h.CostBasis == nil {
		return errors.New("a tracked lot requires a brokerage US equity, symbol and cost basis")
	}
	if !inventoryLabel(h.Lot.ID) || h.Lot.Shares <= 0 {
		return errors.New("a tracked lot requires a stable ID and positive whole shares")
	}
	if _, err := performanceDate(h.Lot.Acquired); err != nil || h.Lot.Acquired > a.AsOf {
		return errors.New("supply a lot acquisition date on or before the snapshot date")
	}
	return nil
}

func lastBrokerageActivity(history []InvestmentAccountDetail) *InvestmentAccountDetail {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].isBrokerageActivity() {
			return &history[i]
		}
	}
	return nil
}

type trackedPositions struct {
	cash int
	lots map[string]int
}

func brokeragePositions(a InvestmentAccount) (trackedPositions, error) {
	pos := trackedPositions{cash: -1, lots: map[string]int{}}
	for i, h := range a.Holdings {
		switch {
		case h.AssetClass == "cash" && h.Lot == nil:
			if pos.cash >= 0 {
				return pos, errors.New("itemize one settled USD cash line")
			}
			pos.cash = i
		case h.Lot != nil:
			if _, exists := pos.lots[h.Lot.ID]; exists {
				return pos, fmt.Errorf("duplicate lot %q", h.Lot.ID)
			}
			pos.lots[h.Lot.ID] = i
		default:
			return pos, errors.New("itemize settled cash and each US equity purchase lot; statement-only holdings cannot be traded")
		}
	}
	if pos.cash < 0 {
		return pos, errors.New("itemize one settled USD cash line, including a zero balance")
	}
	return pos, nil
}

func matchTradePositions(current, prior InvestmentAccount, matchCash bool) error {
	if current.Kind != "brokerage" {
		return errors.New("select a taxable brokerage")
	}
	a, err := brokeragePositions(current)
	if err != nil {
		return err
	}
	b, err := brokeragePositions(prior)
	if err != nil {
		return err
	}
	if matchCash && current.Holdings[a.cash].Value != prior.Holdings[b.cash].Value {
		return errors.New("statement cash differs from the executed balance")
	}
	if len(a.lots) != len(b.lots) {
		return errors.New("statement lots differ from the executed positions")
	}
	for id, i := range a.lots {
		j, ok := b.lots[id]
		if !ok {
			return fmt.Errorf("statement lot %q has no matching execution", id)
		}
		x, y := current.Holdings[i], prior.Holdings[j]
		if *x.Lot != *y.Lot || x.Symbol != y.Symbol || *x.CostBasis != *y.CostBasis {
			return fmt.Errorf("statement shares, security, acquisition date or basis differ for lot %q", id)
		}
	}
	return nil
}

func (t BrokerageTrade) validate() error {
	if !inventoryLabel(t.ID) {
		return contractjson.At("id", errors.New("supply a stable trade ID"))
	}
	if _, err := performanceDate(t.Date); err != nil {
		return contractjson.At("date", err)
	}
	if t.Side != "buy" && t.Side != "sell" {
		return contractjson.At("side", errors.New("use buy or sell"))
	}
	if !inventoryLabel(t.Symbol) || t.Symbol != strings.ToUpper(t.Symbol) {
		return contractjson.At("symbol", errors.New("supply the uppercase equity symbol"))
	}
	if t.Side == "buy" && t.LotID != "" || t.Side == "sell" && !inventoryLabel(t.LotID) {
		return contractjson.At("lotId", errors.New("a buy creates its own lot; a sale requires the source buy ID"))
	}
	if t.Shares <= 0 {
		return contractjson.At("shares", errors.New("supply positive whole shares"))
	}
	if t.Price.cents <= 0 {
		return contractjson.At("price", errors.New("supply a positive USD execution price"))
	}
	if t.Commission.cents < 0 {
		return contractjson.At("commission", errors.New("supply a nonnegative commission"))
	}
	return nil
}

func shareValue(shares int64, price USD) (USD, error) {
	if shares > math.MaxInt64/price.cents {
		return USD{}, errors.New("share value exceeds supported USD range")
	}
	return USDFromCents(shares * price.cents), nil
}

// Allocate remaining basis by shares sold. Round half a cent upward and leave
// the residual in the lot, so all dispositions sum to the original basis.
func soldBasis(basis USD, sold, held int64) USD {
	n := new(big.Int).Mul(big.NewInt(basis.cents), big.NewInt(sold))
	n.Add(n, big.NewInt(held/2))
	return USDFromCents(n.Quo(n, big.NewInt(held)).Int64())
}

func applyBrokerageTrade(current InvestmentAccountDetail, t BrokerageTrade) (InvestmentAccountDetail, error) {
	a := current.Account
	pos, err := brokeragePositions(a)
	if err != nil {
		return current, err
	}
	if a.Kind != "brokerage" || current.HoldingsStatus != "reconciled" {
		return current, errors.New("select a fully itemized taxable brokerage with a known balance")
	}
	if t.Date < a.AsOf {
		return current, errors.New("trade date precedes the latest account snapshot; submit trades in date order")
	}
	gross, err := shareValue(t.Shares, t.Price)
	if err != nil {
		return current, err
	}
	e := BrokerageExecution{Trade: t}
	if t.Side == "buy" {
		cost, err := addMoney(gross, t.Commission)
		if err != nil {
			return current, err
		}
		e.CashChange = USDFromCents(-cost.cents)
		a.Holdings = append(a.Holdings, InvestmentHolding{Name: t.Symbol, Symbol: t.Symbol, AssetClass: "us_equity", CostBasis: &cost, Lot: &BrokerageLot{t.ID, t.Date, t.Shares}, RecentPurchaseDates: []string{t.Date}})
	} else {
		i, ok := pos.lots[t.LotID]
		if !ok {
			return current, contractjson.At("lotId", errors.New("no open lot with that purchase ID"))
		}
		h := &a.Holdings[i]
		if h.Symbol != t.Symbol || h.Lot.Shares < t.Shares {
			return current, errors.New("sale must match the lot symbol and cannot exceed its remaining shares")
		}
		e.CashChange = USDFromCents(gross.cents - t.Commission.cents)
		if e.CashChange.cents < 0 {
			return current, errors.New("commission exceeds gross sale proceeds")
		}
		e.AllocatedBasis = soldBasis(*h.CostBasis, t.Shares, h.Lot.Shares)
		e.RealizedGain = USDFromCents(e.CashChange.cents - e.AllocatedBasis.cents)
		h.CostBasis = &USD{h.CostBasis.cents - e.AllocatedBasis.cents}
		h.Lot = &BrokerageLot{h.Lot.ID, h.Lot.Acquired, h.Lot.Shares - t.Shares}
	}
	cash, err := addMoney(a.Holdings[pos.cash].Value, e.CashChange)
	if err != nil {
		return current, err
	}
	if cash.cents < 0 {
		return current, errors.New("insufficient settled cash for purchase and commission")
	}
	a.Holdings[pos.cash].Value = cash
	a.Holdings = slices.DeleteFunc(a.Holdings, func(h InvestmentHolding) bool { return h.Lot != nil && h.Lot.Shares == 0 })
	var total USD
	updateLotTerms(a.Holdings, t.Date)
	for i := range a.Holdings {
		h := &a.Holdings[i]
		if h.Lot != nil && h.Symbol == t.Symbol {
			h.Value, err = shareValue(h.Lot.Shares, t.Price)
			if err != nil {
				return current, err
			}
		}
		total, err = addMoney(total, h.Value)
		if err != nil {
			return current, err
		}
	}
	a.AsOf = t.Date
	a.Balance = KnownBalance(total)
	d, err := investmentDetail(a, current.Revision+1)
	d.Execution = &e
	return d, err
}

func updateLotTerms(holdings []InvestmentHolding, date string) {
	asOf, _ := performanceDate(date)
	for i := range holdings {
		h := &holdings[i]
		if h.Lot == nil {
			continue
		}
		acquired, _ := performanceDate(h.Lot.Acquired)
		h.Term = "short"
		if acquired.Before(asOf.AddDate(-1, 0, 0)) {
			h.Term = "long"
		}
	}
}

func (d InvestmentAccountDetail) isBrokerageActivity() bool {
	return d.Execution != nil || d.Dividend != nil
}

// PostBrokerageTrade records an executed fill atomically. Identical IDs and
// terms return the original receipt, including after later trades or statements.
func (h *Household) PostBrokerageTrade(ctx context.Context, q PostBrokerageTradeRequest) (InvestmentAccountDetail, error) {
	if err := q.Trade.validate(); err != nil {
		return InvestmentAccountDetail{}, contractjson.At("trade", err)
	}
	return h.postBrokerageActivity(ctx, q.Account, q.Revision, &q.Trade, nil)
}

func (h *Household) postBrokerageActivity(ctx context.Context, account string, revision int64, trade *BrokerageTrade, dividend *BrokerageDividend) (InvestmentAccountDetail, error) {
	if !inventoryLabel(account) {
		return InvestmentAccountDetail{}, contractjson.At("account", errors.New("supply an account ID"))
	}
	if revision < 1 || revision == math.MaxInt64 {
		return InvestmentAccountDetail{}, contractjson.At("revision", errors.New("supply the observed revision"))
	}
	var field, id, date string
	var opensLot bool
	if trade != nil {
		field, id, date, opensLot = "trade", trade.ID, trade.Date, trade.Side == "buy"
	} else {
		field, id, date, opensLot = "dividend", dividend.ID, dividend.Date, dividend.Reinvestment != nil
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (InvestmentAccountDetail, error) {
		history, err := readValuations(tx, account)
		if err != nil {
			return InvestmentAccountDetail{}, err
		}
		for _, d := range history {
			switch {
			case d.Execution != nil && d.Execution.Trade.ID == id:
				if trade != nil && d.Execution.Trade == *trade {
					return d, nil
				}
			case d.Dividend != nil && d.Dividend.Dividend.ID == id:
				if dividend != nil && reflect.DeepEqual(d.Dividend.Dividend, *dividend) {
					return d, nil
				}
			default:
				continue
			}
			return d, contractjson.At(field, contractjson.At("id", errors.New("this brokerage activity ID already has different terms")))
		}
		current, err := readInvestmentAccount(tx, account)
		if err != nil {
			return current, err
		}
		if current.Revision != revision {
			return current, fmt.Errorf("%w: account %q is at revision %d", ErrRevisionConflict, account, current.Revision)
		}
		if prior := lastBrokerageActivity(history); prior != nil {
			if date < prior.Account.AsOf {
				return current, contractjson.At(field, errors.New("activity date precedes latest execution"))
			}
			if err := matchTradePositions(current.Account, prior.Account, false); err != nil {
				return current, err
			}
		}
		if opensLot {
			for _, snapshot := range history {
				for _, holding := range snapshot.Account.Holdings {
					if holding.Lot != nil && holding.Lot.ID == id {
						return current, contractjson.At(field, contractjson.At("id", errors.New("purchase ID conflicts with an existing or previously observed lot")))
					}
				}
			}
		}
		var d InvestmentAccountDetail
		if trade != nil {
			d, err = applyBrokerageTrade(current, *trade)
		} else {
			d, err = applyBrokerageDividend(current, *dividend)
		}
		if err != nil {
			return d, err
		}
		return writeInvestmentSnapshot(tx, d, revision)
	})
}
