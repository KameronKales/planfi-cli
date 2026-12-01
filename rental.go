package engine

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/KameronKales/planfi-cli/internal/rental"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// RentalMarket is one observed US short-term rental market.
type RentalMarket = rental.Record

// CalculateRental applies a matched short-term rental market to the same
// str-calculator used for manual assumptions and returns the inputs it used.
func (h History) CalculateRental(location string, raw json.RawMessage) (any, error) {
	market := h.SpecialistMarket()
	v, err := specialist.Routine("str-market-data.lookupSTRMarket", []any{location}, market)
	if err != nil {
		return nil, err
	}
	match := v.(map[string]any)
	if match["found"] != true {
		return nil, fmt.Errorf("rental market %q: %s; use a covered city and state or supply property assumptions without -rental-location", location, match["reason"])
	}
	v, err = specialist.Routine("str-market-data.marketToStrInputs", []any{match["record"], match["matchType"]}, market)
	if err != nil {
		return nil, err
	}
	inputs := v.(map[string]any)
	var property map[string]json.RawMessage
	if err = json.Unmarshal(raw, &property); err != nil {
		return nil, err
	}
	if property == nil {
		return nil, errors.New("expected a rental property object")
	}
	for _, k := range []string{"nightlyRate", "occupancyRate", "propertyType"} {
		if value, ok := inputs[k]; ok {
			property[k], err = json.Marshal(value)
			if err != nil {
				return nil, err
			}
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
