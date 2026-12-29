package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// BrokerageLotTransferRequest moves a specific tracked lot without selling it.
// Price is the shared transfer-date mark. Shares supports six decimal places.
type BrokerageLotTransferRequest struct {
	ID           string        `json:"id"`
	Date         string        `json:"date"`
	FromAccount  string        `json:"fromAccount"`
	ToAccount    string        `json:"toAccount"`
	FromRevision Revision      `json:"fromRevision"`
	ToRevision   Revision      `json:"toRevision"`
	LotID        string        `json:"lotId"`
	Shares       ShareQuantity `json:"shares"`
	Price        USD           `json:"price"`
}

// BrokerageLotMovement is carried in both valuation histories. The receiving
// lot gets the transfer ID and retains the original symbol and acquisition date.
type BrokerageLotMovement struct {
	Transfer           BrokerageLotTransferRequest `json:"transfer"`
	DestinationLotID   string                      `json:"destinationLotId"`
	Symbol             string                      `json:"symbol"`
	Acquired           string                      `json:"acquired"`
	HoldingPeriodStart string                      `json:"holdingPeriodStart,omitempty"`
	AcquisitionType    BrokerageAcquisitionType    `json:"acquisitionType,omitempty"`
	TransferValue      USD                         `json:"transferValue"`
	AllocatedBasis     USD                         `json:"allocatedBasis"`
}

// BrokerageLotTransferResult records the two revisions committed together.
type BrokerageLotTransferResult struct {
	FromAccount InvestmentAccountDetail `json:"fromAccount"`
	ToAccount   InvestmentAccountDetail `json:"toAccount"`
	Movement    BrokerageLotMovement    `json:"movement"`
}

func (q BrokerageLotTransferRequest) validate() error {
	for _, field := range []struct{ key, value string }{{"id", q.ID}, {"lotId", q.LotID}, {"fromAccount", q.FromAccount}, {"toAccount", q.ToAccount}} {
		if !inventoryLabel(field.value) {
			return contractjson.At(field.key, errors.New("supply a stable identifier"))
		}
	}
	if q.FromAccount == q.ToAccount {
		return contractjson.At("toAccount", errors.New("select a different receiving account"))
	}
	if _, err := performanceDate(q.Date); err != nil {
		return contractjson.At("date", err)
	}
	if err := validateRequiredCounterRevision("fromRevision", q.FromRevision); err != nil {
		return err
	}
	if err := validateRequiredCounterRevision("toRevision", q.ToRevision); err != nil {
		return err
	}
	if q.Shares.cmp(ShareQuantity{}) <= 0 {
		return contractjson.At("shares", errors.New("supply a positive share quantity"))
	}
	if q.Price.cents <= 0 {
		return contractjson.At("price", errors.New("supply a positive documented transfer-date price"))
	}
	return nil
}

func transferOwnersMatch(from, to []string) bool {
	if len(from) != len(to) {
		return false
	}
	for _, owner := range from {
		if !slices.ContainsFunc(to, func(s string) bool { return strings.EqualFold(s, owner) }) {
			return false
		}
	}
	return true
}

func priorLotTransfer(history []InvestmentAccountDetail, q BrokerageLotTransferRequest) (*InvestmentAccountDetail, error) {
	for _, d := range history {
		if d.Transfer != nil && d.Transfer.Transfer.ID == q.ID {
			original := d.Transfer.Transfer
			original.FromRevision = q.FromRevision
			original.ToRevision = q.ToRevision
			if original != q {
				return nil, contractjson.At("id", errors.New("transfer ID already has different terms"))
			}
			return &d, nil
		}
		if (d.Execution != nil && d.Execution.Trade.ID == q.ID) || (d.Dividend != nil && d.Dividend.Dividend.ID == q.ID) || (d.Interest != nil && d.Interest.Interest.ID == q.ID) || (d.Split != nil && d.Split.Split.ID == q.ID) {
			return nil, contractjson.At("id", errors.New("transfer ID is already used by a brokerage posting"))
		}
	}
	return nil, nil
}

func transferAccountState(tx household.Reader, id, date string, revision Revision, history []InvestmentAccountDetail) (InvestmentAccountDetail, error) {
	current, err := readInvestmentAccount(tx, id)
	if err != nil {
		return current, err
	}
	if current.Revision != revision {
		return current, fmt.Errorf("%w: account %q is at revision %s", ErrRevisionConflict, id, current.Revision)
	}
	if current.Account.Kind != "brokerage" {
		return current, errors.New("select a taxable brokerage account")
	}
	balance, known := current.Account.Balance.Value()
	if !known || balance != current.ItemizedValue {
		return current, errors.New("fully itemize the known brokerage statement before transferring a lot")
	}
	if _, err := inspectBrokeragePositions(current.Account, true, false); err != nil {
		return current, err
	}
	if current.Account.AsOf > date {
		return current, errors.New("transfer date precedes the latest account observation")
	}
	if prior := brokeragePositionBaseline(history, current.Revision); prior != nil {
		if err := matchTradePositions(current.Account, *prior, false); err != nil {
			return current, err
		}
	}
	return current, nil
}

// TransferBrokerageLot writes the two account snapshots and paired performance
// flow in a single household transaction, without a trade or cash settlement.
func (h *Household) TransferBrokerageLot(ctx context.Context, q BrokerageLotTransferRequest) (BrokerageLotTransferResult, error) {
	var empty BrokerageLotTransferResult
	if err := q.validate(); err != nil {
		return empty, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (BrokerageLotTransferResult, error) {
		fromHist, err := readValuations(tx, q.FromAccount)
		if err != nil {
			return empty, contractjson.At("fromAccount", err)
		}
		toHist, err := readValuations(tx, q.ToAccount)
		if err != nil {
			return empty, contractjson.At("toAccount", err)
		}
		fromPrior, err := priorLotTransfer(fromHist, q)
		if err != nil {
			return empty, err
		}
		toPrior, err := priorLotTransfer(toHist, q)
		if err != nil {
			return empty, err
		}
		if fromPrior != nil || toPrior != nil {
			if fromPrior == nil || toPrior == nil || *fromPrior.Transfer != *toPrior.Transfer {
				return empty, errors.New("incomplete paired transfer history")
			}
			return BrokerageLotTransferResult{*fromPrior, *toPrior, *fromPrior.Transfer}, nil
		}
		from, err := transferAccountState(tx, q.FromAccount, q.Date, q.FromRevision, fromHist)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return empty, err
			}
			return empty, contractjson.At("fromAccount", err)
		}
		to, err := transferAccountState(tx, q.ToAccount, q.Date, q.ToRevision, toHist)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return empty, err
			}
			return empty, contractjson.At("toAccount", err)
		}
		if from.Account.Archived {
			return empty, contractjson.At("fromAccount", fmt.Errorf("investment account %q is archived and cannot transfer lots", q.FromAccount))
		}
		if to.Account.Archived {
			return empty, contractjson.At("toAccount", fmt.Errorf("investment account %q is archived and cannot receive lots", q.ToAccount))
		}
		if !transferOwnersMatch(from.Account.Owners, to.Account.Owners) {
			return empty, contractjson.At("toAccount", errors.New("both taxable brokerages must have the same beneficial owners"))
		}
		for _, d := range toHist {
			for _, holding := range d.Account.Holdings {
				if holding.Lot != nil && holding.Lot.ID == q.ID {
					return empty, contractjson.At("id", errors.New("choose a transfer ID unused by lots at the receiving custodian"))
				}
			}
		}
		result, err := moveBrokerageLot(q, from, to, fromHist)
		if err != nil {
			return empty, err
		}
		if result.FromAccount, err = writeInvestmentSnapshot(tx, result.FromAccount, q.FromRevision); err != nil {
			return empty, err
		}
		if result.ToAccount, err = writeInvestmentSnapshot(tx, result.ToAccount, q.ToRevision); err != nil {
			return empty, err
		}
		key := storage.K("investflow", q.ID)
		used, err := storage.Exists(tx, key)
		if err != nil {
			return empty, err
		}
		if used {
			return empty, contractjson.At("id", errors.New("this ID is already used by a portfolio flow"))
		}
		flow := InvestmentFlow{ID: q.ID, Kind: "in-kind", Date: q.Date, FromAccount: q.FromAccount, ToAccount: q.ToAccount, Amount: result.Movement.TransferValue}
		if err := writeInvestmentFlow(tx, flow); err != nil {
			return empty, err
		}
		return result, nil
	})
}

func moveBrokerageLot(q BrokerageLotTransferRequest, from, to InvestmentAccountDetail, history []InvestmentAccountDetail) (BrokerageLotTransferResult, error) {
	var empty BrokerageLotTransferResult
	a, b := from.Account, to.Account
	i := slices.IndexFunc(a.Holdings, func(h InvestmentHolding) bool { return h.Lot != nil && h.Lot.ID == q.LotID })
	if i < 0 {
		return empty, contractjson.At("lotId", errors.New("select an open tracked lot at the source custodian"))
	}
	holding := a.Holdings[i]
	full := holding.Lot.Quantity()
	if q.Shares.cmp(full) > 0 {
		return empty, contractjson.At("shares", errors.New("transfer exceeds the remaining lot quantity"))
	}
	value, err := shareValue(q.Shares, q.Price)
	if err != nil {
		return empty, err
	}
	fullValue, err := shareValue(full, q.Price)
	if err != nil {
		return empty, err
	}
	// The source keeps the rounding residual. If another custodian movement
	// kept the same unit price, the already allocated cent cannot be rounded
	// into existence again when transferring this lot's remaining fraction.
	if retainsTransferMark(history, holding, q) {
		fullValue = holding.Value
		value.cents = min(value.cents, fullValue.cents)
		if q.Shares == full {
			value = fullValue
		}
	}
	basis := soldBasis(*holding.CostBasis, q.Shares, full)
	movement := BrokerageLotMovement{Transfer: q, DestinationLotID: q.ID, Symbol: holding.Symbol, Acquired: holding.Lot.Acquired, HoldingPeriodStart: holding.Lot.HoldingPeriodStart, AcquisitionType: holding.Lot.AcquisitionType, TransferValue: value, AllocatedBasis: basis}
	destination := holding
	delivered := *holding.Lot
	delivered.ID = q.ID
	delivered.SetQuantity(q.Shares)
	if holding.Lot.WashSaleBasisAdjustment != nil {
		movedAdj := soldBasis(*holding.Lot.WashSaleBasisAdjustment, q.Shares, full)
		delivered.WashSaleBasisAdjustment = &movedAdj
	}
	destination.Lot = &delivered
	destination.CostBasis = &basis
	destination.Value = value
	b.Holdings = slices.Clone(b.Holdings)
	if len(b.Holdings) == 0 {
		// A known empty receiving account starts with exactly zero settlement cash.
		b.Holdings = append(b.Holdings, InvestmentHolding{Name: "Settled USD cash", AssetClass: "cash"})
	}
	b.Holdings = append(b.Holdings, destination)
	a.Holdings = slices.Clone(a.Holdings)
	if q.Shares == full {
		a.Holdings = slices.Delete(a.Holdings, i, i+1)
	} else {
		h := &a.Holdings[i]
		remainder := *holding.Lot
		remainder.SetQuantity(full.remaining(q.Shares))
		if holding.Lot.WashSaleBasisAdjustment != nil {
			remAdj := USDFromCents(holding.Lot.WashSaleBasisAdjustment.cents - delivered.WashSaleBasisAdjustment.cents)
			remainder.WashSaleBasisAdjustment = &remAdj
		}
		h.Lot = &remainder
		h.CostBasis = new(USDFromCents(holding.CostBasis.cents - basis.cents))
		h.Value = USDFromCents(fullValue.cents - value.cents)
	}
	from, err = transferredSnapshot(a, nextCounterRevision(from.Revision), &movement)
	if err != nil {
		return empty, err
	}
	to, err = transferredSnapshot(b, nextCounterRevision(to.Revision), &movement)
	if err != nil {
		return empty, err
	}
	return BrokerageLotTransferResult{from, to, movement}, nil
}

func retainsTransferMark(history []InvestmentAccountDetail, holding InvestmentHolding, q BrokerageLotTransferRequest) bool {
	for i := len(history) - 1; i >= 0; i-- {
		d := history[i]
		m := d.Transfer
		if m == nil || !((m.Transfer.FromAccount == q.FromAccount && m.Transfer.LotID == q.LotID) || (m.Transfer.ToAccount == q.FromAccount && m.DestinationLotID == q.LotID)) {
			continue
		}
		if m.Transfer.Price != q.Price {
			return false
		}
		return slices.ContainsFunc(d.Account.Holdings, func(prior InvestmentHolding) bool {
			return prior.Lot != nil && holding.Lot.normalizedPurchase().reconcilesWithPrior(prior.Lot.normalizedPurchase()) && prior.Value == holding.Value && prior.Symbol == holding.Symbol
		})
	}
	return false
}

func transferredSnapshot(a InvestmentAccount, revision int64, m *BrokerageLotMovement) (InvestmentAccountDetail, error) {
	var balance USD
	for _, holding := range a.Holdings {
		var err error
		balance, err = addMoney(balance, holding.Value)
		if err != nil {
			return InvestmentAccountDetail{}, err
		}
	}
	a.AsOf = m.Transfer.Date
	a.Balance = KnownBalance(balance)
	d, err := investmentDetail(a, revision)
	d.Transfer = m
	return d, err
}
