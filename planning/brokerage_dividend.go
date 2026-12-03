package planning

import (
	"context"
	"errors"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BrokerageDividend is one broker-reported cash distribution on the payment
// date. TaxCharacter is unknown unless confirmed by the caller.
type BrokerageDividend struct {
	ID           string                 `json:"id"`
	Date         string                 `json:"date"`
	Symbol       string                 `json:"symbol"`
	Amount       USD                    `json:"amount"`
	TaxCharacter string                 `json:"taxCharacter,omitempty"`
	Reinvestment *BrokerageReinvestment `json:"reinvestment,omitempty"`
}

// BrokerageReinvestment is a same-day purchase of the paying symbol out of
// this distribution. Commission increases the new lot's cost basis.
type BrokerageReinvestment struct {
	Shares     int64 `json:"shares"`
	Price      USD   `json:"price"`
	Commission USD   `json:"commission,omitempty"`
}

func (d *BrokerageDividend) UnmarshalJSON(raw []byte) error {
	type wire BrokerageDividend
	value := wire{TaxCharacter: "unknown"}
	if err := contractjson.Object(raw, &value); err != nil {
		return err
	}
	if value.TaxCharacter == "" {
		return contractjson.At("taxCharacter", errors.New("use unknown for an unclassified payment"))
	}
	*d = BrokerageDividend(value)
	return nil
}

func (r *BrokerageReinvestment) UnmarshalJSON(raw []byte) error {
	type wire BrokerageReinvestment
	return contractjson.Object(raw, (*wire)(r))
}

// PostBrokerageDividendRequest records one payment in a specific account.
type PostBrokerageDividendRequest struct {
	Account  string            `json:"account"`
	Revision int64             `json:"revision"`
	Dividend BrokerageDividend `json:"dividend"`
}

// BrokerageDividendReceipt retains the income, the net cash retained and the
// acquisition cost of the new lot (zero for a cash-only payment).
type BrokerageDividendReceipt struct {
	Dividend        BrokerageDividend `json:"dividend"`
	CashChange      USD               `json:"cashChange"`
	ReinvestedBasis USD               `json:"reinvestedBasis"`
}

func (d BrokerageDividend) purchase() BrokerageTrade {
	r := d.Reinvestment
	return BrokerageTrade{ID: d.ID, Date: d.Date, Side: "buy", Symbol: d.Symbol, Shares: r.Shares, Price: r.Price, Commission: r.Commission}
}

func (d BrokerageDividend) validate() error {
	if !inventoryLabel(d.ID) {
		return contractjson.At("id", errors.New("supply a stable payment ID"))
	}
	if _, err := performanceDate(d.Date); err != nil {
		return contractjson.At("date", err)
	}
	if !inventoryLabel(d.Symbol) || d.Symbol != strings.ToUpper(d.Symbol) {
		return contractjson.At("symbol", errors.New("supply the uppercase paying security symbol"))
	}
	if d.Amount.cents <= 0 {
		return contractjson.At("amount", errors.New("supply positive USD dividend income received"))
	}
	switch d.TaxCharacter {
	case "unknown", "ordinary", "qualified":
	case "return_of_capital":
		return contractjson.At("taxCharacter", errors.New("return of capital requires a separate basis adjustment and cannot be posted as dividend income"))
	default:
		return contractjson.At("taxCharacter", errors.New("use unknown, ordinary (nonqualified) or qualified"))
	}
	if d.Reinvestment != nil {
		if err := d.purchase().validate(); err != nil {
			return contractjson.At("reinvestment", err)
		}
	}
	return nil
}

// PostBrokerageDividend records income and an optional linked purchase in one
// revision. An identical broker payment ID returns the original receipt.
func (h *Household) PostBrokerageDividend(ctx context.Context, q PostBrokerageDividendRequest) (InvestmentAccountDetail, error) {
	if q.Dividend.TaxCharacter == "" {
		q.Dividend.TaxCharacter = "unknown"
	}
	if err := q.Dividend.validate(); err != nil {
		return InvestmentAccountDetail{}, contractjson.At("dividend", err)
	}
	return h.postBrokerageActivity(ctx, q.Account, q.Revision, nil, &q.Dividend)
}

func applyBrokerageDividend(current InvestmentAccountDetail, d BrokerageDividend) (InvestmentAccountDetail, error) {
	a := current.Account
	pos, err := brokeragePositions(a)
	if err != nil {
		return current, err
	}
	if a.Kind != "brokerage" || current.HoldingsStatus != "reconciled" {
		return current, errors.New("select a fully itemized taxable brokerage with a known balance")
	}
	if d.Date < a.AsOf {
		return current, errors.New("payment date precedes the latest account snapshot")
	}
	receipt := BrokerageDividendReceipt{Dividend: d, CashChange: d.Amount}
	cash, err := addMoney(a.Holdings[pos.cash].Value, d.Amount)
	if err != nil {
		return current, err
	}
	a.Holdings[pos.cash].Value = cash
	if d.Reinvestment != nil {
		current.Account = a
		current, err = applyBrokerageTrade(current, d.purchase())
		if err != nil {
			return current, err
		}
		receipt.ReinvestedBasis = USDFromCents(-current.Execution.CashChange.cents)
		if receipt.ReinvestedBasis.cents > d.Amount.cents {
			return current, contractjson.At("reinvestment", errors.New("purchase and commission exceed dividend proceeds"))
		}
		receipt.CashChange = USDFromCents(d.Amount.cents - receipt.ReinvestedBasis.cents)
		current.Execution = nil
	} else {
		balance, _ := a.Balance.Value()
		balance, err = addMoney(balance, d.Amount)
		if err != nil {
			return current, err
		}
		a.AsOf = d.Date
		updateLotTerms(a.Holdings, d.Date)
		a.Balance = KnownBalance(balance)
		current, err = investmentDetail(a, current.Revision+1)
		if err != nil {
			return current, err
		}
	}
	current.Dividend = &receipt
	return current, nil
}
