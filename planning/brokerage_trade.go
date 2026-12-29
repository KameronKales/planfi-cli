package planning

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// BrokerageAcquisitionType identifies the applicable holding-period rule. An
// omitted type retains the legacy purchase-by-date treatment.
type BrokerageAcquisitionType string

const (
	BrokeragePurchase BrokerageAcquisitionType = "purchase"
	// BrokerageInherited is for inherited capital assets whose supplied basis
	// is determined under IRC section 1014 (section 1223(9)).
	BrokerageInherited BrokerageAcquisitionType = "inherited"
)

// BrokerageLot identifies a dated specific lot with caller-supplied basis.
// HoldingPeriodStart records an optional IRC section 1223(3) tacked start date
// (YYYY-MM-DD, on or before Acquired) for wash-sale replacement shares.
// WashSaleBasisAdjustment records the optional nonnegative IRC section 1091(d)
// disallowed wash-sale loss basis adjustment (which may exceed current
// CostBasis after subsequent basis reductions such as nondividend distributions).
type BrokerageLot struct {
	ID                      string                   `json:"id"`
	Acquired                string                   `json:"acquired"`
	HoldingPeriodStart      string                   `json:"holdingPeriodStart,omitempty"`
	AcquisitionType         BrokerageAcquisitionType `json:"acquisitionType,omitempty"`
	WashSaleBasisAdjustment *USD                     `json:"washSaleBasisAdjustment,omitempty"`
	Shares                  int64                    `json:"shares"` // Whole-share component; Quantity includes fractions.
	shareMicros             int32
}

// BrokerageTrade describes a settled USD US-equity fill. Dates are trade dates;
// settled cash and shares are recorded together on that date. Buy IDs become lot IDs.
type BrokerageTrade struct {
	ID          string `json:"id"`
	Date        string `json:"date"`
	Side        string `json:"side"`
	Symbol      string `json:"symbol"`
	LotID       string `json:"lotId,omitempty"`
	Shares      int64  `json:"shares"` // Whole-share component; Quantity includes fractions.
	shareMicros int32
	Price       USD `json:"price"`
	Commission  USD `json:"commission"`
}

// PostBrokerageTradeRequest pins the account revision read before posting.
type PostBrokerageTradeRequest struct {
	Account  string         `json:"account"`
	Revision Revision       `json:"revision"`
	Trade    BrokerageTrade `json:"trade"`
}

// BrokerageExecution retains the fill, its signed settled cash change, and the
// basis and gain recognized on a sale, before taxes or wash-sale adjustments.
type BrokerageExecution struct {
	Trade          BrokerageTrade `json:"trade"`
	CashChange     USD            `json:"cashChange"`
	AllocatedBasis USD            `json:"allocatedBasis"`
	RealizedGain   USD            `json:"realizedGain"`
	// Acquired, HoldingPeriodStart, Term and any declared acquisition type describe a newly recorded specific-lot sale.
	// Purchases and historical receipts predating these fields omit them.
	Acquired           string                   `json:"acquired,omitempty"`
	HoldingPeriodStart string                   `json:"holdingPeriodStart,omitempty"`
	Term               string                   `json:"term,omitempty"`
	AcquisitionType    BrokerageAcquisitionType `json:"acquisitionType,omitempty"`
}

// Brokerage activity snapshots share the existing account/valuation transaction and backup
// format. Ordinary observations retain their original account JSON document.
type storedBrokerageSnapshot struct {
	NativeStatement *NativeStatementBalance   `json:"nativeStatement,omitempty"`
	Transfer        *BrokerageLotMovement     `json:"transfer,omitempty"`
	Account         *InvestmentAccount        `json:"account"`
	Execution       *BrokerageExecution       `json:"execution,omitempty"`
	Dividend        *BrokerageDividendReceipt `json:"dividend,omitempty"`
	Interest        *BrokerageInterestReceipt `json:"interest,omitempty"`
	Split           *BrokerageSplitReceipt    `json:"split,omitempty"`
}

func (l BrokerageLot) holdingTerm(date string) string {
	if l.AcquisitionType == BrokerageInherited {
		return "long"
	}
	start := l.Acquired
	if l.HoldingPeriodStart != "" {
		start = l.HoldingPeriodStart
	}
	return specialist.HoldingTerm(start, date)
}

func sameOptionalUSD(a, b *USD) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func cloneUSD(u *USD) *USD {
	if u == nil {
		return nil
	}
	c := *u
	return &c
}

func (l BrokerageLot) equal(other BrokerageLot) bool {
	return l.ID == other.ID &&
		l.Acquired == other.Acquired &&
		l.HoldingPeriodStart == other.HoldingPeriodStart &&
		l.AcquisitionType == other.AcquisitionType &&
		l.Quantity() == other.Quantity() &&
		sameOptionalUSD(l.WashSaleBasisAdjustment, other.WashSaleBasisAdjustment)
}

// reconcilesWithPrior reports whether l matches an earlier executed lot while
// allowing a later statement to supply previously absent wash-sale metadata
// (HoldingPeriodStart and WashSaleBasisAdjustment). Once established in prior,
// those fields cannot be changed or dropped.
func (l BrokerageLot) reconcilesWithPrior(prior BrokerageLot) bool {
	if l.ID != prior.ID ||
		l.Acquired != prior.Acquired ||
		l.AcquisitionType != prior.AcquisitionType ||
		l.Quantity() != prior.Quantity() {
		return false
	}
	if prior.HoldingPeriodStart != "" && l.HoldingPeriodStart != prior.HoldingPeriodStart {
		return false
	}
	if prior.WashSaleBasisAdjustment != nil && !sameOptionalUSD(l.WashSaleBasisAdjustment, prior.WashSaleBasisAdjustment) {
		return false
	}
	return true
}

func (l BrokerageLot) normalizedPurchase() BrokerageLot {
	if l.AcquisitionType == "" {
		l.AcquisitionType = BrokeragePurchase
	}
	return l
}

func validateBrokerageLot(a InvestmentAccount, h InvestmentHolding) error {
	if h.Lot == nil {
		return nil
	}
	if a.Kind != "brokerage" || h.AssetClass != "us_equity" || !inventoryLabel(h.Symbol) || h.Symbol != strings.ToUpper(h.Symbol) || h.CostBasis == nil {
		return errors.New("a tracked lot requires a brokerage US equity, symbol and cost basis")
	}
	switch h.Lot.AcquisitionType {
	case "", BrokeragePurchase, BrokerageInherited:
	default:
		return contractjson.At("lot", contractjson.At("acquisitionType", errors.New("use purchase or inherited; inherited requires documented section 1014 basis")))
	}
	if !inventoryLabel(h.Lot.ID) || h.Lot.Quantity().cmp(ShareQuantity{}) <= 0 {
		return errors.New("a tracked lot requires a stable ID and positive shares")
	}
	if _, err := performanceDate(h.Lot.Acquired); err != nil || h.Lot.Acquired > a.AsOf {
		return errors.New("supply a lot acquisition date on or before the snapshot date")
	}
	if h.Lot.HoldingPeriodStart != "" {
		if _, err := parseStrictISODate(h.Lot.HoldingPeriodStart); err != nil {
			return contractjson.At("lot", contractjson.At("holdingPeriodStart", err))
		}
		if h.Lot.HoldingPeriodStart > h.Lot.Acquired {
			return contractjson.At("lot", contractjson.At("holdingPeriodStart", errors.New("holding period start must be on or before the lot acquisition date")))
		}
	}
	if h.Lot.WashSaleBasisAdjustment != nil {
		if h.Lot.WashSaleBasisAdjustment.cents < 0 {
			return contractjson.At("lot", contractjson.At("washSaleBasisAdjustment", errors.New("supply a nonnegative wash-sale basis adjustment")))
		}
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

// brokeragePositionBaseline returns the latest brokerage activity snapshot
// enriched with any wash-sale lot metadata (HoldingPeriodStart and
// WashSaleBasisAdjustment) established by subsequent reconciling statements in
// history. When stopBeforeRevision is non-empty, snapshots at or after that
// revision are excluded so the current snapshot being validated is compared
// against all prior snapshots since the last brokerage activity.
func brokeragePositionBaseline(history []InvestmentAccountDetail, stopBeforeRevision Revision) *InvestmentAccountDetail {
	lastIdx := -1
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].isBrokerageActivity() {
			lastIdx = i
			break
		}
	}
	if lastIdx < 0 {
		return nil
	}
	stopRev := int64(0)
	if stopBeforeRevision != "" {
		stopRev = parseCanonicalCounterRevision(stopBeforeRevision)
	}
	baseline := cloneInvestmentAccountDetail(history[lastIdx])
	baselineLots := map[string]int{}
	for i, h := range baseline.Account.Holdings {
		if h.Lot != nil {
			baselineLots[h.Lot.ID] = i
		}
	}
	for i := lastIdx + 1; i < len(history); i++ {
		snap := history[i]
		if stopRev > 0 && parseCanonicalCounterRevision(snap.Revision) >= stopRev {
			break
		}
		if snap.Account.AsOf < baseline.Account.AsOf {
			continue
		}
		if err := matchTradePositions(snap.Account, baseline, false); err != nil {
			continue
		}
		for _, h := range snap.Account.Holdings {
			if h.Lot == nil {
				continue
			}
			idx, ok := baselineLots[h.Lot.ID]
			if !ok {
				continue
			}
			baseLot := baseline.Account.Holdings[idx].Lot
			if baseLot.HoldingPeriodStart == "" && h.Lot.HoldingPeriodStart != "" {
				baseLot.HoldingPeriodStart = h.Lot.HoldingPeriodStart
			}
			if baseLot.WashSaleBasisAdjustment == nil && h.Lot.WashSaleBasisAdjustment != nil {
				baseLot.WashSaleBasisAdjustment = cloneUSD(h.Lot.WashSaleBasisAdjustment)
			}
		}
	}
	return &baseline
}

// Keep an explicitly reported par basis on domestic cash at par through later
// activity. An absent or ambiguous statement basis retains its original meaning.
func (h *InvestmentHolding) setCashValue(value USD) {
	if h.CostBasis != nil && settledUSD(*h) {
		h.CostBasis = &value
	}
	h.Value = value
}

type trackedPositions struct {
	cash int
	lots map[string]int
}

func brokeragePositions(a InvestmentAccount, allowStatementLines bool) (trackedPositions, error) {
	return inspectBrokeragePositions(a, allowStatementLines, true)
}

func inspectBrokeragePositions(a InvestmentAccount, allowStatementLines, requireCash bool) (trackedPositions, error) {
	pos := trackedPositions{cash: -1, lots: map[string]int{}}
	for i, h := range a.Holdings {
		switch {
		case h.AssetClass == "cash" && h.Lot == nil && (!allowStatementLines || settledUSD(h)):
			if pos.cash >= 0 {
				return pos, errors.New("itemize one settled USD cash line")
			}
			pos.cash = i
		case h.Lot != nil:
			if _, exists := pos.lots[h.Lot.ID]; exists {
				return pos, fmt.Errorf("duplicate lot %q", h.Lot.ID)
			}
			pos.lots[h.Lot.ID] = i
		case allowStatementLines:
			continue
		default:
			return pos, errors.New("itemize settled cash and each US equity purchase lot; statement-only holdings cannot be traded")
		}
	}
	if pos.cash < 0 && requireCash {
		if allowStatementLines {
			return pos, errors.New("identify a settled USD cash line without a symbol; omit its basis or use its observed cash value")
		}
		return pos, errors.New("itemize one settled USD cash line, including a zero balance")
	}
	return pos, nil
}

func matchTradePositions(current InvestmentAccount, prior InvestmentAccountDetail, matchCash bool) error {
	if current.Kind != "brokerage" {
		return errors.New("select a taxable brokerage")
	}
	a, err := inspectBrokeragePositions(current, prior.Interest != nil || prior.Transfer != nil, prior.Transfer == nil)
	if err != nil {
		return err
	}
	b, err := inspectBrokeragePositions(prior.Account, prior.Interest != nil || prior.Transfer != nil, prior.Transfer == nil)
	if err != nil {
		return err
	}
	cashValue := func(account InvestmentAccount, index int) USD {
		if index < 0 {
			return USD{}
		}
		return account.Holdings[index].Value
	}
	if matchCash && cashValue(current, a.cash) != cashValue(prior.Account, b.cash) {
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
		x, y := current.Holdings[i], prior.Account.Holdings[j]
		if !x.Lot.normalizedPurchase().reconcilesWithPrior(y.Lot.normalizedPurchase()) || x.Symbol != y.Symbol || *x.CostBasis != *y.CostBasis {
			return fmt.Errorf("statement shares, security, acquisition date, holding period or basis differ for lot %q", id)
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
	if t.Quantity().cmp(ShareQuantity{}) <= 0 {
		return contractjson.At("shares", errors.New("supply positive shares"))
	}
	if t.Price.cents <= 0 {
		return contractjson.At("price", errors.New("supply a positive USD execution price"))
	}
	if t.Commission.cents < 0 {
		return contractjson.At("commission", errors.New("supply a nonnegative commission"))
	}
	return nil
}

func applyBrokerageTrade(current InvestmentAccountDetail, t BrokerageTrade) (InvestmentAccountDetail, error) {
	a := current.Account
	pos, err := brokeragePositions(a, false)
	if err != nil {
		return current, err
	}
	if a.Kind != "brokerage" || current.HoldingsStatus != "reconciled" {
		return current, errors.New("select a fully itemized taxable brokerage with a known balance")
	}
	if t.Date < a.AsOf {
		return current, errors.New("trade date precedes the latest account snapshot; submit trades in date order")
	}
	gross, err := shareValue(t.Quantity(), t.Price)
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
		lot := &BrokerageLot{ID: t.ID, Acquired: t.Date}
		lot.SetQuantity(t.Quantity())
		a.Holdings = append(a.Holdings, InvestmentHolding{Name: t.Symbol, Symbol: t.Symbol, AssetClass: "us_equity", CostBasis: &cost, Lot: lot, RecentPurchaseDates: []string{t.Date}})
	} else {
		i, ok := pos.lots[t.LotID]
		if !ok {
			return current, contractjson.At("lotId", errors.New("no open lot with that purchase ID"))
		}
		h := &a.Holdings[i]
		if h.Symbol != t.Symbol {
			return current, contractjson.At("symbol", errors.New("sale must match the lot symbol"))
		}
		if h.Lot.Quantity().cmp(t.Quantity()) < 0 {
			return current, contractjson.At("shares", errors.New("sale exceeds the remaining shares in the selected lot"))
		}
		e.CashChange = USDFromCents(gross.cents - t.Commission.cents)
		if e.CashChange.cents < 0 {
			return current, errors.New("commission exceeds gross sale proceeds")
		}
		e.Acquired = h.Lot.Acquired
		e.HoldingPeriodStart = h.Lot.HoldingPeriodStart
		e.Term = h.Lot.holdingTerm(t.Date)
		e.AcquisitionType = h.Lot.AcquisitionType
		e.AllocatedBasis = soldBasis(*h.CostBasis, t.Quantity(), h.Lot.Quantity())
		e.RealizedGain = USDFromCents(e.CashChange.cents - e.AllocatedBasis.cents)
		h.CostBasis = &USD{h.CostBasis.cents - e.AllocatedBasis.cents}
		remaining := h.Lot.Quantity().remaining(t.Quantity())
		lot := *h.Lot
		if h.Lot.WashSaleBasisAdjustment != nil {
			soldAdj := soldBasis(*h.Lot.WashSaleBasisAdjustment, t.Quantity(), h.Lot.Quantity())
			remAdj := USDFromCents(h.Lot.WashSaleBasisAdjustment.cents - soldAdj.cents)
			lot.WashSaleBasisAdjustment = &remAdj
		}
		lot.SetQuantity(remaining)
		h.Lot = &lot
	}
	cash, err := addMoney(a.Holdings[pos.cash].Value, e.CashChange)
	if err != nil {
		return current, err
	}
	if cash.cents < 0 {
		return current, errors.New("insufficient settled cash for purchase and commission")
	}
	a.Holdings[pos.cash].setCashValue(cash)
	a.Holdings = slices.DeleteFunc(a.Holdings, func(h InvestmentHolding) bool { return h.Lot != nil && h.Lot.Quantity() == (ShareQuantity{}) })
	var total USD
	for i := range a.Holdings {
		h := &a.Holdings[i]
		if h.Lot != nil && h.Symbol == t.Symbol {
			h.Value, err = shareValue(h.Lot.Quantity(), t.Price)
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
	d, err := investmentDetail(a, nextCounterRevision(current.Revision))
	d.Execution = &e
	return d, err
}

func (d InvestmentAccountDetail) isBrokerageActivity() bool {
	return d.Execution != nil || d.Dividend != nil || d.Split != nil || d.Interest != nil || d.Transfer != nil
}

// PostBrokerageTrade records an executed fill atomically. Identical IDs and
// terms return the original receipt, including after later trades or statements.
func (h *Household) PostBrokerageTrade(ctx context.Context, q PostBrokerageTradeRequest) (InvestmentAccountDetail, error) {
	if err := q.Trade.validate(); err != nil {
		return InvestmentAccountDetail{}, contractjson.At("trade", err)
	}
	return h.postBrokerageActivity(ctx, q.Account, q.Revision, brokeragePosting{trade: &q.Trade})
}

type brokeragePosting struct {
	trade    *BrokerageTrade
	dividend *BrokerageDividend
	interest *BrokerageInterest
	split    *BrokerageSplit
}

func (p brokeragePosting) terms() (field, id, date string, opensLot bool) {
	switch {
	case p.trade != nil:
		return "trade", p.trade.ID, p.trade.Date, p.trade.Side == "buy"
	case p.interest != nil:
		return "interest", p.interest.ID, p.interest.Date, false
	case p.dividend != nil:
		return "dividend", p.dividend.ID, p.dividend.Date, p.dividend.Reinvestment != nil
	default:
		return "split", p.split.ID, p.split.Date, false
	}
}
func (h *Household) postBrokerageActivity(ctx context.Context, account string, revision Revision, p brokeragePosting) (InvestmentAccountDetail, error) {
	if !inventoryLabel(account) {
		return InvestmentAccountDetail{}, contractjson.At("account", errors.New("supply an account ID"))
	}
	if err := validateRequiredCounterRevision("revision", revision); err != nil {
		return InvestmentAccountDetail{}, err
	}
	field, id, date, opensLot := p.terms()
	return transaction(ctx, h.db.Update, func(tx household.Writer) (InvestmentAccountDetail, error) {
		history, err := readValuations(tx, account)
		if err != nil {
			return InvestmentAccountDetail{}, err
		}
		for _, d := range history {
			switch {
			case d.Execution != nil && d.Execution.Trade.ID == id:
				if p.trade != nil && d.Execution.Trade == *p.trade {
					return d, nil
				}
			case d.Dividend != nil && d.Dividend.Dividend.ID == id:
				if p.dividend != nil && reflect.DeepEqual(d.Dividend.Dividend, *p.dividend) {
					return d, nil
				}
			case d.Interest != nil && d.Interest.Interest.ID == id:
				if p.interest != nil && d.Interest.Interest == *p.interest {
					return d, nil
				}
			case d.Transfer != nil && d.Transfer.Transfer.ID == id:
				return d, contractjson.At(field, contractjson.At("id", errors.New("this brokerage ID identifies an in-kind lot transfer")))
			case d.Split != nil && d.Split.Split.ID == id:
				if p.split != nil && d.Split.Split == *p.split {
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
			return current, fmt.Errorf("%w: account %q is at revision %s", ErrRevisionConflict, account, current.Revision)
		}
		if current.Account.Archived {
			return current, contractjson.At("account", fmt.Errorf("investment account %q is archived and cannot accept brokerage activity", account))
		}
		if prior := brokeragePositionBaseline(history, current.Revision); prior != nil {
			if date < prior.Account.AsOf {
				return current, contractjson.At(field, errors.New("activity date precedes latest execution"))
			}
			if err := matchTradePositions(current.Account, *prior, false); err != nil {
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
		switch {
		case p.trade != nil:
			d, err = applyBrokerageTrade(current, *p.trade)
			if err != nil {
				return d, contractjson.At("trade", err)
			}
		case p.interest != nil:
			d, err = applyBrokerageInterest(current, *p.interest)
			if err != nil {
				return d, contractjson.At("interest", err)
			}
		case p.dividend != nil:
			d, err = applyBrokerageDividend(current, *p.dividend)
		default:
			d, err = applyBrokerageSplit(current, *p.split)
			if err != nil {
				return d, contractjson.At("split", err)
			}
		}
		if err != nil {
			return d, err
		}
		return writeInvestmentSnapshot(tx, d, revision)
	})
}
