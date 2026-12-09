package planning

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const sharesPerUnit = 1_000_000

// ShareQuantity represents an exact number of brokerage shares, with
// the full int64 whole-share range and up to six fractional digits.
type ShareQuantity struct {
	whole  int64
	micros int32
}

// WholeShares constructs a whole-number quantity. Use ParseShareQuantity for
// decimal broker quantities. A negative quantity is invalid in a posting.
func WholeShares(n int64) ShareQuantity { return ShareQuantity{whole: n} }

var shareNumber = regexp.MustCompile(`^(0|[1-9][0-9]*)(?:\.([0-9]+))?(?:[eE]([+-]?[0-9]+))?$`)

// ParseShareQuantity accepts a JSON decimal number, including exact scientific
// notation. It rejects quantities finer than one millionth of a share.
func ParseShareQuantity(s string) (ShareQuantity, error) {
	parts := shareNumber.FindStringSubmatch(s)
	if parts == nil {
		return ShareQuantity{}, errors.New("supply a nonnegative share quantity as a JSON number")
	}
	digits := strings.TrimLeft(parts[1]+parts[2], "0")
	if len(digits) == 0 {
		return ShareQuantity{}, nil
	}
	var exponent int64
	var err error
	if parts[3] != "" {
		exponent, err = strconv.ParseInt(parts[3], 10, 32)
		if err != nil {
			return ShareQuantity{}, errors.New("share quantity exponent is outside the supported range")
		}
	}
	significant := strings.TrimRight(digits, "0")
	power := exponent - int64(len(parts[2])) + int64(len(digits)-len(significant))
	if power < -6 {
		return ShareQuantity{}, errors.New("use at most six fractional share digits (one millionth of a share)")
	}
	if int64(len(significant))+power > 19 {
		return ShareQuantity{}, errors.New("whole share quantity exceeds signed 64-bit range")
	}
	// Having bounded precision and magnitude, only 25 digits can remain.
	scaled := significant + strings.Repeat("0", int(power+6))
	if len(scaled) < 7 {
		scaled = strings.Repeat("0", 7-len(scaled)) + scaled
	}
	point := len(scaled) - 6
	whole, err := strconv.ParseInt(scaled[:point], 10, 64)
	if err != nil {
		return ShareQuantity{}, errors.New("whole share quantity exceeds signed 64-bit range")
	}
	micros, _ := strconv.ParseInt(scaled[point:], 10, 32)
	return ShareQuantity{whole: whole, micros: int32(micros)}, nil
}

func (q ShareQuantity) String() string {
	s := strconv.FormatInt(q.whole, 10)
	if q.micros != 0 {
		s += "." + strings.TrimRight(fmt.Sprintf("%06d", q.micros), "0")
	}
	return s
}

func (q ShareQuantity) MarshalJSON() ([]byte, error) { return []byte(q.String()), nil }
func (q *ShareQuantity) UnmarshalJSON(raw []byte) error {
	v, err := ParseShareQuantity(string(raw))
	if err == nil {
		*q = v
	}
	return err
}

func (q ShareQuantity) cmp(other ShareQuantity) int {
	if n := cmp.Compare(q.whole, other.whole); n != 0 {
		return n
	}
	return cmp.Compare(q.micros, other.micros)
}

// remaining requires sold <= held; the borrow retains exact millionths.
func (held ShareQuantity) remaining(sold ShareQuantity) ShareQuantity {
	v := ShareQuantity{held.whole - sold.whole, held.micros - sold.micros}
	if v.micros < 0 {
		v.whole--
		v.micros += sharesPerUnit
	}
	return v
}
func (q ShareQuantity) units() *big.Int {
	whole := new(big.Int).Mul(big.NewInt(q.whole), big.NewInt(sharesPerUnit))
	return whole.Add(whole, big.NewInt(int64(q.micros)))
}

// roundRatio rounds nonnegative amounts to cents with exact half cents rounded up.
func roundRatio(n, d *big.Int) *big.Int {
	half := new(big.Int).Rsh(new(big.Int).Set(d), 1)
	return n.Add(n, half).Quo(n, d)
}

func shareValue(q ShareQuantity, price USD) (USD, error) {
	cents := new(big.Int).Mul(q.units(), big.NewInt(price.cents))
	cents = roundRatio(cents, big.NewInt(sharesPerUnit))
	if !cents.IsInt64() {
		return USD{}, errors.New("share value exceeds supported USD range")
	}
	return USDFromCents(cents.Int64()), nil
}

func soldBasis(basis USD, sold, held ShareQuantity) USD {
	n := new(big.Int).Mul(big.NewInt(basis.cents), sold.units())
	return USDFromCents(roundRatio(n, held.units()).Int64())
}

// Quantity returns all shares, including the fractional component.
func (l BrokerageLot) Quantity() ShareQuantity { return ShareQuantity{l.Shares, l.shareMicros} }

// SetQuantity replaces the entire quantity, including its whole-share component.
func (l *BrokerageLot) SetQuantity(q ShareQuantity) { l.Shares, l.shareMicros = q.whole, q.micros }

// Quantity returns the full executed share quantity.
func (t BrokerageTrade) Quantity() ShareQuantity { return ShareQuantity{t.Shares, t.shareMicros} }

// SetQuantity sets the exact number of shares executed.
func (t *BrokerageTrade) SetQuantity(q ShareQuantity) { t.Shares, t.shareMicros = q.whole, q.micros }

// Quantity returns the full reinvested share quantity.
func (r BrokerageReinvestment) Quantity() ShareQuantity {
	return ShareQuantity{r.Shares, r.shareMicros}
}

// SetQuantity sets the exact number of shares purchased with a dividend.
func (r *BrokerageReinvestment) SetQuantity(q ShareQuantity) {
	r.Shares, r.shareMicros = q.whole, q.micros
}

// JSON has one numeric shares field. The Go structs retain their existing
// integer field so applications can still construct whole-share postings.
type wireBrokerageLot struct {
	AcquisitionType         BrokerageAcquisitionType `json:"acquisitionType,omitempty"`
	ID                      string                   `json:"id"`
	Acquired                string                   `json:"acquired"`
	HoldingPeriodStart      string                   `json:"holdingPeriodStart,omitempty"`
	WashSaleBasisAdjustment *USD                     `json:"washSaleBasisAdjustment,omitempty"`
	Shares                  ShareQuantity            `json:"shares"`
}

func (l BrokerageLot) MarshalJSON() ([]byte, error) {
	return json.Marshal(wireBrokerageLot{
		ID:                      l.ID,
		Acquired:                l.Acquired,
		HoldingPeriodStart:      l.HoldingPeriodStart,
		WashSaleBasisAdjustment: l.WashSaleBasisAdjustment,
		Shares:                  l.Quantity(),
		AcquisitionType:         l.AcquisitionType,
	})
}
func (l *BrokerageLot) UnmarshalJSON(raw []byte) error {
	var w struct {
		AcquisitionType         BrokerageAcquisitionType `json:"acquisitionType,omitempty"`
		ID                      string                   `json:"id"`
		Acquired                string                   `json:"acquired"`
		HoldingPeriodStart      *string                  `json:"holdingPeriodStart,omitempty"`
		WashSaleBasisAdjustment *USD                     `json:"washSaleBasisAdjustment,omitempty"`
		Shares                  ShareQuantity            `json:"shares"`
	}
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	holdingStart := ""
	if w.HoldingPeriodStart != nil {
		if *w.HoldingPeriodStart == "" {
			return contractjson.At("holdingPeriodStart", errors.New("date must use YYYY-MM-DD format"))
		}
		holdingStart = *w.HoldingPeriodStart
	}
	*l = BrokerageLot{
		ID:                      w.ID,
		Acquired:                w.Acquired,
		HoldingPeriodStart:      holdingStart,
		AcquisitionType:         w.AcquisitionType,
		WashSaleBasisAdjustment: w.WashSaleBasisAdjustment,
	}
	l.SetQuantity(w.Shares)
	return nil
}

type wireBrokerageTrade struct {
	ID         string        `json:"id"`
	Date       string        `json:"date"`
	Side       string        `json:"side"`
	Symbol     string        `json:"symbol"`
	LotID      string        `json:"lotId,omitempty"`
	Shares     ShareQuantity `json:"shares"`
	Price      USD           `json:"price"`
	Commission USD           `json:"commission"`
}

func (t BrokerageTrade) MarshalJSON() ([]byte, error) {
	return json.Marshal(wireBrokerageTrade{t.ID, t.Date, t.Side, t.Symbol, t.LotID, t.Quantity(), t.Price, t.Commission})
}
func (t *BrokerageTrade) UnmarshalJSON(raw []byte) error {
	var w wireBrokerageTrade
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	*t = BrokerageTrade{ID: w.ID, Date: w.Date, Side: w.Side, Symbol: w.Symbol, LotID: w.LotID, Price: w.Price, Commission: w.Commission}
	t.SetQuantity(w.Shares)
	return nil
}

type wireBrokerageReinvestment struct {
	Shares     ShareQuantity `json:"shares"`
	Price      USD           `json:"price"`
	Commission USD           `json:"commission,omitempty"`
}

func (r BrokerageReinvestment) MarshalJSON() ([]byte, error) {
	return json.Marshal(wireBrokerageReinvestment{r.Quantity(), r.Price, r.Commission})
}
func (r *BrokerageReinvestment) UnmarshalJSON(raw []byte) error {
	var w wireBrokerageReinvestment
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	*r = BrokerageReinvestment{Price: w.Price, Commission: w.Commission}
	r.SetQuantity(w.Shares)
	return nil
}
