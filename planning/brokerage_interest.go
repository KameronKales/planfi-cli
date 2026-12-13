package planning

import (
	"context"
	"errors"
	"slices"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BrokerageInterest is ordinary USD interest already credited to brokerage cash.
// Date is the broker's credit date. Amount excludes deposits and fund dividends.
type BrokerageInterest struct {
	ID     string `json:"id"`
	Date   string `json:"date"`
	Amount USD    `json:"amount"`
}

func (p *BrokerageInterest) UnmarshalJSON(raw []byte) error {
	type wire BrokerageInterest
	return contractjson.Object(raw, (*wire)(p))
}

// PostBrokerageInterestRequest pins the account revision being updated.
type PostBrokerageInterestRequest struct {
	Account  string            `json:"account"`
	Revision Revision          `json:"revision"`
	Interest BrokerageInterest `json:"interest"`
}

// BrokerageInterestReceipt records the broker payment and resulting cash change.
type BrokerageInterestReceipt struct {
	Interest   BrokerageInterest `json:"interest"`
	CashChange USD               `json:"cashChange"`
}

// PostBrokerageInterest credits settled cash and records interest in one revision.
// An identical retry returns the original receipt even after another activity.
func (h *Household) PostBrokerageInterest(ctx context.Context, q PostBrokerageInterestRequest) (InvestmentAccountDetail, error) {
	p := q.Interest
	if !inventoryLabel(p.ID) {
		return InvestmentAccountDetail{}, contractjson.At("interest", contractjson.At("id", errors.New("supply a stable credit ID")))
	}
	if _, err := performanceDate(p.Date); err != nil {
		return InvestmentAccountDetail{}, contractjson.At("interest", contractjson.At("date", err))
	}
	if p.Amount.cents <= 0 {
		return InvestmentAccountDetail{}, contractjson.At("interest", contractjson.At("amount", errors.New("supply positive USD interest actually credited")))
	}
	return h.postBrokerageActivity(ctx, q.Account, q.Revision, brokeragePosting{interest: &p})
}

func applyBrokerageInterest(current InvestmentAccountDetail, p BrokerageInterest) (InvestmentAccountDetail, error) {
	a := current.Account
	if a.Kind != "brokerage" || current.HoldingsStatus != "reconciled" {
		return current, errors.New("select a taxable brokerage whose itemized holdings match its statement balance")
	}
	if p.Date < a.AsOf {
		return current, contractjson.At("date", errors.New("interest credit predates the latest account snapshot"))
	}
	pos, err := brokeragePositions(a, true)
	if err != nil {
		return current, err
	}
	balance, _ := a.Balance.Value()
	balance, err = addMoney(balance, p.Amount)
	if err != nil {
		return current, contractjson.At("amount", err)
	}
	cash, err := addMoney(a.Holdings[pos.cash].Value, p.Amount)
	if err != nil {
		return current, contractjson.At("amount", err)
	}
	a.Holdings = slices.Clone(a.Holdings)
	a.Holdings[pos.cash].setCashValue(cash)
	a.Balance = KnownBalance(balance)
	a.AsOf = p.Date
	next, err := investmentDetail(a, nextCounterRevision(current.Revision))
	next.Interest = &BrokerageInterestReceipt{Interest: p, CashChange: p.Amount}
	return next, err
}
