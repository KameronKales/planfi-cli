package planning

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BrokerageSplit is a noncash, same-security split effective on Date.
// Each OldShares units become NewShares units in every open lot of Symbol.
type BrokerageSplit struct {
	ID        string `json:"id"`
	Date      string `json:"date"`
	Symbol    string `json:"symbol"`
	NewShares int64  `json:"newShares"`
	OldShares int64  `json:"oldShares"`
}

func (s *BrokerageSplit) UnmarshalJSON(raw []byte) error {
	type wire BrokerageSplit
	return contractjson.Object(raw, (*wire)(s))
}

// PostBrokerageSplitRequest pins the current account revision.
type PostBrokerageSplitRequest struct {
	Account  string         `json:"account"`
	Revision Revision       `json:"revision"`
	Split    BrokerageSplit `json:"split"`
}

// BrokerageSplitLot records the exact quantities before and after a split.
type BrokerageSplitLot struct {
	LotID  string        `json:"lotId"`
	Before ShareQuantity `json:"before"`
	After  ShareQuantity `json:"after"`
}

// BrokerageSplitReceipt retains the effective ratio and the affected lots.
type BrokerageSplitReceipt struct {
	Split BrokerageSplit      `json:"split"`
	Lots  []BrokerageSplitLot `json:"lots"`
}

func (s *BrokerageSplit) normalize() error {
	if !inventoryLabel(s.ID) {
		return contractjson.At("id", errors.New("supply a stable broker activity ID"))
	}
	if _, err := performanceDate(s.Date); err != nil {
		return contractjson.At("date", err)
	}
	if !inventoryLabel(s.Symbol) || s.Symbol != strings.ToUpper(s.Symbol) {
		return contractjson.At("symbol", errors.New("supply the uppercase equity symbol"))
	}
	if s.NewShares < 1 {
		return contractjson.At("newShares", errors.New("supply a positive whole-number ratio term"))
	}
	if s.OldShares < 1 {
		return contractjson.At("oldShares", errors.New("supply a positive whole-number ratio term"))
	}
	if s.NewShares == s.OldShares {
		return contractjson.At("newShares", errors.New("the split ratio must change shares"))
	}
	a, b := s.NewShares, s.OldShares
	for b != 0 {
		a, b = b, a%b
	}
	s.NewShares /= a
	s.OldShares /= a
	return nil
}

// PostBrokerageSplit transforms all open lots of one security in one revision.
// It preserves total lot basis, last marked values and cash. Equivalent ratios
// and a repeated activity ID return the original receipt.
func (h *Household) PostBrokerageSplit(ctx context.Context, q PostBrokerageSplitRequest) (InvestmentAccountDetail, error) {
	if err := q.Split.normalize(); err != nil {
		return InvestmentAccountDetail{}, contractjson.At("split", err)
	}
	return h.postBrokerageActivity(ctx, q.Account, q.Revision, brokeragePosting{split: &q.Split})
}

func (s BrokerageSplit) quantity(q ShareQuantity) (ShareQuantity, error) {
	scaled := new(big.Int).Mul(q.units(), big.NewInt(s.NewShares))
	rem := new(big.Int)
	scaled.QuoRem(scaled, big.NewInt(s.OldShares), rem)
	if rem.Sign() != 0 {
		return ShareQuantity{}, errors.New("split produces a fraction finer than one millionth of a share; cash-in-lieu is outside this operation")
	}
	n := new(big.Int)
	n.QuoRem(scaled, big.NewInt(sharesPerUnit), rem)
	if !n.IsInt64() {
		return ShareQuantity{}, errors.New("split exceeds the supported whole-share range")
	}
	return ShareQuantity{whole: n.Int64(), micros: int32(rem.Int64())}, nil
}

func applyBrokerageSplit(current InvestmentAccountDetail, s BrokerageSplit) (InvestmentAccountDetail, error) {
	a := current.Account
	if a.Kind != "brokerage" || current.HoldingsStatus != "reconciled" {
		return current, errors.New("select a fully itemized taxable brokerage with a known balance")
	}
	if _, err := brokeragePositions(a, false); err != nil {
		return current, err
	}
	if s.Date < a.AsOf {
		return current, contractjson.At("date", errors.New("split date precedes the latest account snapshot"))
	}
	receipt := BrokerageSplitReceipt{Split: s}
	a.Holdings = slices.Clone(a.Holdings)
	for i := range a.Holdings {
		h := &a.Holdings[i]
		if h.Lot == nil || h.Symbol != s.Symbol {
			continue
		}
		before := h.Lot.Quantity()
		after, err := s.quantity(before)
		if err != nil {
			return current, contractjson.At("newShares", fmt.Errorf("lot %q: %w", h.Lot.ID, err))
		}
		lot := *h.Lot
		lot.WashSaleBasisAdjustment = cloneUSD(h.Lot.WashSaleBasisAdjustment)
		lot.SetQuantity(after)
		h.Lot = &lot
		receipt.Lots = append(receipt.Lots, BrokerageSplitLot{LotID: lot.ID, Before: before, After: after})
	}
	if len(receipt.Lots) == 0 {
		return current, contractjson.At("symbol", errors.New("no open lots of this security in the account"))
	}
	a.AsOf = s.Date
	result, err := investmentDetail(a, nextCounterRevision(current.Revision))
	result.Split = &receipt
	return result, err
}
