package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/rental"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// RentalMarket is one observed US short-term rental market.
type RentalMarket = rental.Record

// CalculateRental applies a matched short-term rental market to the same
// str-calculator used for manual assumptions and returns the inputs it used.
func (h History) CalculateRental(location string, raw json.RawMessage) (any, error) {
	market := h.SpecialistMarket()
	v, err := specialist.Routine("str-market-data.lookupSTRMarket", []any{location}, market, false)
	if err != nil {
		return nil, err
	}
	match := v.(map[string]any)
	if match["found"] != true {
		return nil, fmt.Errorf("rental market %q: %s; use a covered city and state or supply property assumptions without -rental-location", location, match["reason"])
	}
	v, err = specialist.Routine("str-market-data.marketToStrInputs", []any{match["record"], match["matchType"]}, market, false)
	if err != nil {
		return nil, err
	}
	inputs := v.(map[string]any)
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	record, err := contractjson.ReadValue(d)
	if err != nil {
		return nil, err
	}
	property, ok := record.(map[string]any)
	if !ok {
		return nil, contractjson.Invalid(errors.New("expected a rental property object"))
	}
	for _, k := range []string{"nightlyRate", "occupancyRate", "propertyType"} {
		if value, ok := inputs[k]; ok {
			property[k] = value
		}
	}
	raw, err = json.Marshal(property)
	if err != nil {
		return nil, err
	}
	metrics, err := h.Calculate("str-calculator", raw)
	if err != nil {
		return nil, err
	}
	return map[string]any{"marketInputs": inputs, "metrics": metrics}, nil
}
