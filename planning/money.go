package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
)

// USD is an exact signed amount in US dollars, stored in whole cents.
// Its zero value is a known $0.00. JSON carries a currency and a decimal string.
type USD struct{ cents int64 }

// USDFromCents constructs an amount from signed integer cents.
func USDFromCents(cents int64) USD { return USD{cents} }

// Cents returns the exact signed number of cents.
func (m USD) Cents() int64 { return m.cents }

var decimalUSD = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]{1,2})?$`)

// ParseUSD reads a dollar amount such as "1100.07". Extra precision is rejected.
func ParseUSD(s string) (USD, error) {
	if !decimalUSD.MatchString(s) {
		return USD{}, contractjson.Invalid(errors.New("USD amount must be a decimal with at most two fractional digits"))
	}
	whole, frac, _ := strings.Cut(s, ".")
	cents, err := strconv.ParseInt(whole+(frac + "00")[:2], 10, 64)
	if err != nil {
		return USD{}, contractjson.Invalid(errors.New("USD amount outside signed 64-bit cents"))
	}
	return USDFromCents(cents), nil
}

func (m USD) String() string {
	if m.cents < 0 {
		return fmt.Sprintf("-%d.%02d", -(m.cents / 100), -(m.cents % 100))
	}
	return fmt.Sprintf("%d.%02d", m.cents/100, m.cents%100)
}

type wireUSD struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
}

func (m USD) MarshalJSON() ([]byte, error) { return json.Marshal(wireUSD{"USD", m.String()}) }
func (m *USD) UnmarshalJSON(b []byte) error {
	var w wireUSD
	if err := contractjson.Object(b, &w); err != nil {
		return err
	}
	if w.Currency != "USD" {
		return contractjson.At("currency", fmt.Errorf("expected currency USD, got %q", w.Currency))
	}
	v, err := ParseUSD(w.Amount)
	if err == nil {
		*m = v
	}
	return contractjson.At("amount", err)
}

// projectedUSD quantizes the engine's shortest round-trip decimal once, at the
// output boundary. At 2^46 dollars binary64 spacing exceeds one cent.
func projectedUSD(n float64) (USD, error) {
	cents, err := planwire.ProjectedCents(n)
	return USDFromCents(cents), err
}

// Observation distinguishes a missing record from a known value, including zero.
// Its zero value is unknown. Value returns the evidence and whether it exists.
type Observation[T any] struct {
	value T
	known bool
}

func (o Observation[T]) Value() (T, bool) { return o.value, o.known }

type wireObservation[T any] struct {
	Status string `json:"status"`
	Value  *T     `json:"value,omitempty"`
}

func (o Observation[T]) MarshalJSON() ([]byte, error) {
	if !o.known {
		return json.Marshal(wireObservation[T]{Status: "unknown"})
	}
	return json.Marshal(wireObservation[T]{Status: "known", Value: &o.value})
}

func (o *Observation[T]) UnmarshalJSON(raw []byte) error {
	var w wireObservation[T]
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	switch {
	case w.Status == "unknown" && w.Value == nil:
		*o = Observation[T]{}
	case w.Status == "known" && w.Value != nil:
		*o = Observation[T]{*w.Value, true}
	default:
		return contractjson.Invalid(errors.New("observation must be unknown without a value, or known with a value"))
	}
	return nil
}

// Balance represents a known USD amount or unavailable evidence.
type Balance = Observation[USD]

func observed(cents *int64) Balance {
	if cents == nil {
		return Balance{}
	}
	return Balance{USDFromCents(*cents), true}
}

// InputPointer locates a field-specific input error using RFC 6901 JSON Pointer.
// The boolean is false for errors without a specific request field.
func InputPointer(err error) (string, bool) { return contractjson.Pointer(err) }
