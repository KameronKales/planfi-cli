package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
)

//go:generate python3 ../scripts/generate-plan-model.py

// ErrInvalidInput identifies a malformed or unsupported operation request.
var ErrInvalidInput = contractjson.ErrInvalidInput

// Convert only at the boundary to the numeric-dollar calculation and storage engine.
func (p Plan) engineDocument() (json.RawMessage, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, contractjson.Invalid(err)
	}
	return planwire.ToEngine(raw)
}

func (p *Plan) UnmarshalJSON(raw []byte) error {
	// Check required fields, units, duplicates, and optional values before
	// encoding/json can erase the distinction between missing and zero.
	if _, err := planwire.ToEngine(raw); err != nil {
		return err
	}
	type fields Plan
	var decoded fields
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return contractjson.Invalid(err)
	}
	*p = Plan(decoded)
	return nil
}

// Integer is a whole number in the engine's exact integer range. A number
// written as 40, 40.0 or 4e1 has the same value in a canonical JSON plan.
type Integer int64

func (i *Integer) UnmarshalJSON(raw []byte) error {
	n, err := planwire.ExactNumber(string(raw))
	if err != nil {
		return contractjson.Invalid(err)
	}
	if math.Trunc(n) != n || math.Abs(n) > 1<<53-1 {
		return contractjson.Invalid(errors.New("expected an integer within the engine's exact range"))
	}
	*i = Integer(n)
	return nil
}

// UnitPrice is a decimal USD price per unit, such as a share. It retains
// sub-cent precision. Its zero value represents a price of zero.
type UnitPrice struct{ decimal string }

var decimalPrice = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// ParseUnitPrice accepts a decimal price without exponents or group separators.
func ParseUnitPrice(s string) (UnitPrice, error) {
	if !decimalPrice.MatchString(s) {
		return UnitPrice{}, contractjson.Invalid(errors.New("unit price must be a decimal USD amount"))
	}
	return UnitPrice{s}, nil
}

func (p UnitPrice) String() string {
	if p.decimal == "" {
		return "0.00"
	}
	return p.decimal
}

func (p UnitPrice) MarshalJSON() ([]byte, error) {
	return json.Marshal(wireUSD{"USD", p.String()})
}

func (p *UnitPrice) UnmarshalJSON(raw []byte) error {
	var wire wireUSD
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	if wire.Currency != "USD" {
		return contractjson.At("currency", errors.New("unit price requires currency USD"))
	}
	parsed, err := ParseUnitPrice(wire.Amount)
	if err != nil {
		return contractjson.At("amount", err)
	}
	*p = parsed
	return nil
}

// BrokerageStatement identifies a dated brokerage reconciliation. Statement
// totals use explicit integer cents. Price is the observed price per share.
type BrokerageStatement struct {
	AsOf            string              `json:"asOf"`
	TotalCents      int64               `json:"totalCents"`
	HoldingsCents   int64               `json:"holdingsCents"`
	UnitemizedCents int64               `json:"unitemizedCents"`
	Positions       []StatementPosition `json:"positions"`
}

type StatementPosition struct {
	Ticker    string    `json:"ticker"`
	Shares    float64   `json:"shares"`
	Price     UnitPrice `json:"price"`
	QuoteAsOf *string   `json:"quoteAsOf,omitempty"`
}

// ManualCashObservation is the dated independent balance entered in a review.
type ManualCashObservation struct {
	AsOf      string `json:"asOf"`
	AmountUSD USD    `json:"amountUSD"`
}

// PlanBudgetObservation is the Budget evidence saved with the effective cash.
type PlanBudgetObservation struct {
	Selector    string `json:"selector"`
	Kind        string `json:"kind"`
	AsOf        string `json:"asOf"`
	AmountCents int64  `json:"amountCents"`
}

type CapitalGainTargetRate float64

const (
	CapitalGainZero           CapitalGainTargetRate = 0
	CapitalGainFifteenPercent CapitalGainTargetRate = 0.15
)

// LifestylePurchase is one of the four supported kinds of lifestyle goal.
type LifestylePurchase interface{ goalType() string }

func (VacationPropertyGoal) goalType() string { return "vacation_property" }
func (BoatGoal) goalType() string             { return "boat" }
func (VehicleGoal) goalType() string          { return "vehicle" }
func (RenovationGoal) goalType() string       { return "renovation" }

// LifestyleGoal writes the type discriminator belonging to its purchase.
type LifestyleGoal struct{ Purchase LifestylePurchase }

func (g LifestyleGoal) MarshalJSON() ([]byte, error) {
	body, err := json.Marshal(g.Purchase)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, contractjson.Invalid(errors.New("lifestyle goal requires a purchase"))
	}
	fields["type"], err = json.Marshal(g.Purchase.goalType())
	if err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

func (g *LifestyleGoal) UnmarshalJSON(raw []byte) error {
	var header struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return err
	}
	var purchase LifestylePurchase
	switch header.Type {
	case "vacation_property":
		purchase = new(VacationPropertyGoal)
	case "boat":
		purchase = new(BoatGoal)
	case "vehicle":
		purchase = new(VehicleGoal)
	case "renovation":
		purchase = new(RenovationGoal)
	default:
		return contractjson.Invalid(fmt.Errorf("unknown lifestyle goal type %q", header.Type))
	}
	if err := json.Unmarshal(raw, purchase); err != nil {
		return err
	}
	g.Purchase = purchase
	return nil
}
