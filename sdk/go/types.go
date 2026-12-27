package planfisdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

var (
	decimalUSDRe   = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]{1,2})?$`)
	decimalPriceRe = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)
	shareNumberRe  = regexp.MustCompile(`^(0|[1-9][0-9]*)(?:\.([0-9]+))?(?:[eE]([+-]?[0-9]+))?$`)
)

// decodeStrictObject unmarshals a single JSON object into dst, rejecting
// unknown fields, non-objects, and trailing tokens.
func decodeStrictObject(raw []byte, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("expected a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

// USD is an exact signed US dollar amount transmitted as {"currency":"USD","amount":"..."}.
// Its zero value marshals as {"currency":"USD","amount":"0.00"}.
type USD struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
}

// NewUSD constructs a USD wire amount with exact decimal string representation.
func NewUSD(amount string) USD {
	return USD{Currency: "USD", Amount: amount}
}

// USDFromCents constructs a USD wire amount from signed integer cents without float64.
func USDFromCents(cents int64) USD {
	if cents < 0 {
		return USD{
			Currency: "USD",
			Amount:   fmt.Sprintf("-%d.%02d", -(cents / 100), -(cents % 100)),
		}
	}
	return USD{
		Currency: "USD",
		Amount:   fmt.Sprintf("%d.%02d", cents/100, cents%100),
	}
}

// Cents parses the USD amount into exact signed integer cents.
// Sub-cent precision (more than 2 fractional digits) is rejected.
func (u USD) Cents() (int64, error) {
	if u.Currency != "" && u.Currency != "USD" {
		return 0, fmt.Errorf("expected currency USD, got %q", u.Currency)
	}
	if u.Currency == "" && u.Amount == "" {
		return 0, nil
	}
	if !decimalUSDRe.MatchString(u.Amount) {
		return 0, errors.New("USD amount must be a decimal with at most two fractional digits")
	}
	whole, frac, _ := strings.Cut(u.Amount, ".")
	cents, err := strconv.ParseInt(whole+(frac + "00")[:2], 10, 64)
	if err != nil {
		return 0, errors.New("USD amount outside signed 64-bit cents")
	}
	return cents, nil
}

type wireUSD struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
}

// MarshalJSON serializes USD to {"currency":"USD","amount":"..."}.
// Zero-value USD{} marshals as {"currency":"USD","amount":"0.00"}.
// Non-empty Amount strings are transmitted verbatim without rounding.
func (u USD) MarshalJSON() ([]byte, error) {
	currency := u.Currency
	amount := u.Amount
	if currency == "" {
		currency = "USD"
	}
	if amount == "" {
		amount = "0.00"
	}
	return json.Marshal(wireUSD{Currency: currency, Amount: amount})
}

// UnmarshalJSON strictly decodes a USD wire object and rejects non-USD currency
// or sub-cent precision.
func (u *USD) UnmarshalJSON(raw []byte) error {
	var w wireUSD
	if err := decodeStrictObject(raw, &w); err != nil {
		return err
	}
	if w.Currency != "USD" {
		return fmt.Errorf("expected currency USD, got %q", w.Currency)
	}
	if !decimalUSDRe.MatchString(w.Amount) {
		return errors.New("USD amount must be a decimal with at most two fractional digits")
	}
	*u = USD{Currency: w.Currency, Amount: w.Amount}
	return nil
}

// CurrencyAmount represents a signed amount in a currency's ISO minor-unit precision.
type CurrencyAmount struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
}

// NewCurrencyAmount constructs a CurrencyAmount wire value.
func NewCurrencyAmount(currency, amount string) CurrencyAmount {
	return CurrencyAmount{Currency: currency, Amount: amount}
}

// UnitPrice is a decimal USD price per unit (such as a share) retaining sub-cent precision.
// Its zero value marshals as {"currency":"USD","amount":"0.00"}.
type UnitPrice struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
}

// NewUnitPrice constructs a UnitPrice wire value in USD.
func NewUnitPrice(amount string) UnitPrice {
	return UnitPrice{Currency: "USD", Amount: amount}
}

// MarshalJSON serializes UnitPrice to {"currency":"USD","amount":"..."}.
func (p UnitPrice) MarshalJSON() ([]byte, error) {
	currency := p.Currency
	amount := p.Amount
	if currency == "" {
		currency = "USD"
	}
	if amount == "" {
		amount = "0.00"
	}
	return json.Marshal(wireUSD{Currency: currency, Amount: amount})
}

// UnmarshalJSON strictly decodes a UnitPrice wire object.
func (p *UnitPrice) UnmarshalJSON(raw []byte) error {
	var w wireUSD
	if err := decodeStrictObject(raw, &w); err != nil {
		return err
	}
	if w.Currency != "USD" {
		return fmt.Errorf("unit price requires currency USD, got %q", w.Currency)
	}
	if !decimalPriceRe.MatchString(w.Amount) {
		return errors.New("unit price must be a decimal USD amount")
	}
	*p = UnitPrice{Currency: w.Currency, Amount: w.Amount}
	return nil
}

// ShareQuantity represents an exact nonnegative brokerage share quantity with
// up to six fractional digits, marshaled and unmarshaled as a raw JSON number
// without IEEE 754 float64 conversion.
type ShareQuantity string

func validateShareQuantity(s string) error {
	parts := shareNumberRe.FindStringSubmatch(s)
	if parts == nil {
		return errors.New("share quantity must be a nonnegative JSON number")
	}
	digits := strings.TrimLeft(parts[1]+parts[2], "0")
	if len(digits) == 0 {
		return nil
	}
	var exponent int64
	var err error
	if parts[3] != "" {
		exponent, err = strconv.ParseInt(parts[3], 10, 32)
		if err != nil {
			return errors.New("share quantity exponent is outside supported range")
		}
	}
	significant := strings.TrimRight(digits, "0")
	power := exponent - int64(len(parts[2])) + int64(len(digits)-len(significant))
	if power < -6 {
		return errors.New("share quantity allows at most six fractional digits")
	}
	if int64(len(significant))+power > 19 {
		return errors.New("whole share quantity exceeds signed 64-bit range")
	}
	scaled := significant + strings.Repeat("0", int(power+6))
	if len(scaled) < 7 {
		scaled = strings.Repeat("0", 7-len(scaled)) + scaled
	}
	point := len(scaled) - 6
	if _, err := strconv.ParseInt(scaled[:point], 10, 64); err != nil {
		return errors.New("whole share quantity exceeds signed 64-bit range")
	}
	return nil
}

// String returns the canonical decimal string representation of the share quantity.
func (q ShareQuantity) String() string {
	if q == "" {
		return "0"
	}
	return string(q)
}

// MarshalJSON writes ShareQuantity as a raw JSON number without float64 conversion.
func (q ShareQuantity) MarshalJSON() ([]byte, error) {
	s := q.String()
	if err := validateShareQuantity(s); err != nil {
		return nil, err
	}
	return []byte(s), nil
}

// UnmarshalJSON strictly decodes a raw JSON number into ShareQuantity without float64 conversion.
func (q *ShareQuantity) UnmarshalJSON(raw []byte) error {
	trimmed := string(bytes.TrimSpace(raw))
	if err := validateShareQuantity(trimmed); err != nil {
		return err
	}
	*q = ShareQuantity(trimmed)
	return nil
}

// Observation distinguishes missing evidence ("unknown") from an observed value
// ("known"), including an observed zero. Its zero value is unknown.
type Observation[T any] struct {
	Status string `json:"status"`
	Value  *T     `json:"value,omitempty"`
}

// Known constructs a known Observation wrapping v.
func Known[T any](v T) Observation[T] {
	return Observation[T]{Status: "known", Value: &v}
}

// Unknown constructs an unknown Observation with no value.
func Unknown[T any]() Observation[T] {
	return Observation[T]{Status: "unknown"}
}

// IsKnown reports whether the observation holds a known value.
func (o Observation[T]) IsKnown() bool {
	return o.Status == "known" && o.Value != nil
}

// Unwrap returns the observed value and true when known, or the zero value and false when unknown.
func (o Observation[T]) Unwrap() (T, bool) {
	if !o.IsKnown() {
		var zero T
		return zero, false
	}
	return *o.Value, true
}

type wireObservation[T any] struct {
	Status string `json:"status"`
	Value  *T     `json:"value,omitempty"`
}

// MarshalJSON enforces {"status":"unknown"} (no value) or {"status":"known","value":T}.
func (o Observation[T]) MarshalJSON() ([]byte, error) {
	switch {
	case (o.Status == "" || o.Status == "unknown") && o.Value == nil:
		return json.Marshal(wireObservation[T]{Status: "unknown"})
	case o.Status == "known" && o.Value != nil:
		return json.Marshal(wireObservation[T]{Status: "known", Value: o.Value})
	default:
		return nil, errors.New("observation must be unknown without a value, or known with a value")
	}
}

// UnmarshalJSON strictly decodes an Observation envelope.
func (o *Observation[T]) UnmarshalJSON(raw []byte) error {
	var w wireObservation[T]
	if err := decodeStrictObject(raw, &w); err != nil {
		return err
	}
	switch {
	case w.Status == "unknown" && w.Value == nil:
		*o = Observation[T]{Status: "unknown"}
	case w.Status == "known" && w.Value != nil:
		*o = Observation[T]{Status: "known", Value: w.Value}
	default:
		return errors.New("observation must be unknown without a value, or known with a value")
	}
	return nil
}

// Balance represents a known USD amount or unavailable evidence.
type Balance = Observation[USD]

// CurrencyValue retains the selected FX quote path and distinguishes missing
// evidence ("unknown") from an observed currency amount ("known").
type CurrencyValue struct {
	Status string           `json:"status"`
	Value  *CurrencyAmount  `json:"value,omitempty"`
	Reason string           `json:"reason,omitempty"`
	Rates  []StatementQuote `json:"rates,omitempty"`
}

// IsKnown reports whether the currency value is known.
func (c CurrencyValue) IsKnown() bool {
	return c.Status == "known" && c.Value != nil
}

// Unwrap returns the observed CurrencyAmount and true when known.
func (c CurrencyValue) Unwrap() (CurrencyAmount, bool) {
	if !c.IsKnown() {
		return CurrencyAmount{}, false
	}
	return *c.Value, true
}

// EnvelopeStatus describes whether a versioned record revision is live or tombstoned.
type EnvelopeStatus string

const (
	// EnvelopeStatusActive indicates a live record revision.
	EnvelopeStatusActive EnvelopeStatus = "active"
	// EnvelopeStatusTombstoned indicates a logical deletion revision.
	EnvelopeStatusTombstoned EnvelopeStatus = "tombstoned"
)

// Revision is an opaque optimistic-concurrency or provenance token.
// On the wire it always serializes as a canonical JSON string.
type Revision string

// String returns the raw revision token string.
func (r Revision) String() string { return string(r) }

// IsEmpty reports whether the revision token is empty.
func (r Revision) IsEmpty() bool { return r == "" }

// MarshalJSON always emits a canonical JSON string.
func (r Revision) MarshalJSON() ([]byte, error) {
	return json.Marshal(string(r))
}

// UnmarshalJSON decodes a canonical JSON string or legacy non-negative JSON integer.
func (r *Revision) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 {
		return errors.New("revision must be a JSON string or non-negative integer")
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return fmt.Errorf("invalid revision string: %w", err)
		}
		*r = Revision(s)
		return nil
	case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		if len(trimmed) > 1 && trimmed[0] == '0' {
			return errors.New("revision integer must not have leading zeros")
		}
		for _, b := range trimmed {
			if b < '0' || b > '9' {
				return errors.New("revision number must be a non-negative integer without fractional or exponent parts")
			}
		}
		n, err := strconv.ParseInt(string(trimmed), 10, 64)
		if err != nil {
			return errors.New("revision integer must be between 0 and 9223372036854775807")
		}
		if n == 0 {
			*r = ""
		} else {
			*r = Revision(strconv.FormatInt(n, 10))
		}
		return nil
	default:
		return errors.New("revision must be a JSON string or non-negative integer")
	}
}

// VersionedEnvelope wraps a domain payload with immutable revision metadata,
// bi-temporal timestamps, and optional provenance references.
// Its JSON wire format matches planning.VersionedEnvelope[T].
type VersionedEnvelope[T any] struct {
	SchemaVersion int            `json:"schemaVersion"`
	Revision      Revision       `json:"revision"`
	Status        EnvelopeStatus `json:"status"`
	EffectiveAt   string         `json:"effectiveAt"`
	RecordedAt    string         `json:"recordedAt"`
	ActorEntityID string         `json:"actorEntityId,omitempty"`
	SourceDocID   string         `json:"sourceDocId,omitempty"`
	ProposalID    string         `json:"proposalId,omitempty"`
	Payload       T              `json:"payload"`
}

// ForecastInput supports both wire forms accepted by forecast, forecast-summary,
// and validate-forecast: bare Plan (when Months == nil) or {"plan": Plan, "months": N}
// (when Months != nil).
type ForecastInput struct {
	Plan   Plan
	Months *int
}

type wrappedForecastInput struct {
	Plan   Plan `json:"plan"`
	Months *int `json:"months,omitempty"`
}

// MarshalJSON emits bare Plan when Months == nil and {"plan":Plan,"months":*Months}
// when Months != nil.
func (f ForecastInput) MarshalJSON() ([]byte, error) {
	if f.Months == nil {
		return json.Marshal(f.Plan)
	}
	return json.Marshal(wrappedForecastInput{
		Plan:   f.Plan,
		Months: f.Months,
	})
}

// UnmarshalJSON accepts either a bare Plan document or {"plan": Plan, "months": N}.
func (f *ForecastInput) UnmarshalJSON(raw []byte) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return err
	}
	if keys == nil {
		return errors.New("expected a plan object or a forecast request")
	}
	if _, found := keys["plan"]; found {
		var w wrappedForecastInput
		if err := decodeStrictObject(raw, &w); err != nil {
			return err
		}
		f.Plan = w.Plan
		f.Months = w.Months
		return nil
	}
	var p Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	f.Plan = p
	f.Months = nil
	return nil
}

// LifestyleGoal is a discriminated JSON object wrapper preserving the "type"
// discriminator and all variant fields losslessly on round-trip.
type LifestyleGoal struct {
	Type string
	Raw  json.RawMessage
}

// MarshalJSON validates and emits the discriminated lifestyle goal JSON object.
func (g LifestyleGoal) MarshalJSON() ([]byte, error) {
	if len(bytes.TrimSpace(g.Raw)) == 0 {
		return nil, errors.New("lifestyle goal requires a JSON object payload")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(g.Raw, &fields); err != nil || fields == nil {
		return nil, errors.New("lifestyle goal payload must be a JSON object")
	}
	if rawType, ok := fields["type"]; ok {
		var t string
		if err := json.Unmarshal(rawType, &t); err != nil || t == "" {
			return nil, errors.New("lifestyle goal type must be a non-empty string")
		}
		return g.Raw, nil
	}
	if g.Type == "" {
		return nil, errors.New("lifestyle goal requires a non-empty type discriminator")
	}
	encodedType, err := json.Marshal(g.Type)
	if err != nil {
		return nil, err
	}
	fields["type"] = encodedType
	return json.Marshal(fields)
}

// UnmarshalJSON decodes a discriminated lifestyle goal object while preserving
// the original JSON payload for lossless round-trips.
func (g *LifestyleGoal) UnmarshalJSON(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("lifestyle goal must be a JSON object")
	}
	var header struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(trimmed, &header); err != nil {
		return err
	}
	if header.Type == "" {
		return errors.New("lifestyle goal requires a non-empty type discriminator")
	}
	cp := make([]byte, len(trimmed))
	copy(cp, trimmed)
	g.Type = header.Type
	g.Raw = cp
	return nil
}
