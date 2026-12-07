// Package planwire translates the public Invest plan at application boundaries.
// The calculation engine and stored household records use numeric dollar amounts.
package planwire

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

// Projection carries private numeric input and the document echoed in a detailed
// report. Only packages within the module can construct projections directly.
type Projection struct {
	Numeric  json.RawMessage
	Reported json.RawMessage
}

const schema = "NetWorthInputSchema"

//go:embed units.tsv
var inventory string

var units = func() map[string]string {
	fields := strings.Fields(inventory)
	m := make(map[string]string, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		m[fields[i]] = fields[i+1]
	}
	m["stocks.statement.positions[].price"] = "price"
	m["stocks.individualHoldings[].price"] = "price"
	m["cash.manualObservation.amountUSD"] = "usd"
	m["stocks.statement.positions[].shares"] = "number"
	m["gainHarvesting.targetMaxLtcgRate"] = "number"
	return m
}()

// Unwrap accepts a bare plan or the request returned by ops example.
func Unwrap(raw []byte) (json.RawMessage, *int, error) {
	var keys map[string]json.RawMessage
	err := json.Unmarshal(raw, &keys)
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return nil, nil, contractjson.Invalid(syntax)
	}
	if err != nil || keys == nil {
		return nil, nil, contractjson.Invalid(errors.New("expected a plan object or a forecast request"))
	}
	if _, found := keys["plan"]; !found {
		return raw, nil, nil
	}
	var request struct {
		Plan   json.RawMessage `json:"plan"`
		Months int             `json:"months"`
	}
	if err := contractjson.Object(raw, &request); err != nil {
		return nil, nil, err
	}
	if request.Months < 1 || request.Months > 1440 {
		return nil, nil, &validation.Error{Path: "months", Message: "must be between 1 and 1440"}
	}
	return request.Plan, &request.Months, nil
}

// ToEngine validates public input and unwraps its monetary values without applying defaults.
func ToEngine(raw []byte) (json.RawMessage, error) { return convert(raw, true, false) }

// ToEngineStructure validates public input structure and units while deferring
// optional financial-election omissions to callers that report insufficient_input.
func ToEngineStructure(raw []byte) (json.RawMessage, error) { return convert(raw, true, true) }

// FromEngine exports an engine document without materializing defaults or rounding inputs.
func FromEngine(raw []byte) (json.RawMessage, error) { return convert(raw, false, false) }

func convert(raw []byte, toEngine, allowFinancialOmission bool) (json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	obj, err := contractjson.ReadValue(d)
	if err != nil {
		return nil, contractjson.Invalid(err)
	}
	if _, ok := obj.(map[string]any); !ok {
		return nil, contractjson.Invalid(errors.New("expected a plan object"))
	}
	validate := func(engine []byte) error {
		var years []int
		if toEngine {
			years = specialist.SupportedTaxYears()
		}
		var normalized any
		var err error
		if allowFinancialOmission {
			normalized, err = validation.ParseStructure(schema, engine, years...)
		} else {
			normalized, err = validation.Parse(schema, engine, years...)
		}
		if err != nil {
			return err
		}
		return checkKeys(obj, normalized, "", "")
	}
	if !toEngine {
		if err := validate(raw); err != nil {
			return nil, contractjson.Invalid(err)
		}
	}
	result, err := transform(obj, "", "", toEngine)
	if err != nil {
		return nil, contractjson.Invalid(err)
	}
	output, err := json.Marshal(result)
	if err != nil {
		return nil, contractjson.Invalid(err)
	}
	if toEngine {
		if err := validate(output); err != nil {
			return nil, contractjson.Invalid(err)
		}
	}
	return output, nil
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func transform(v any, path, fieldPath string, toEngine bool) (any, error) {
	if unit := units[path]; unit == "usd" || unit == "price" {
		if fields, ok := v.(map[string]any); toEngine && ok {
			for key := range fields {
				if key != "currency" && key != "amount" {
					return nil, &validation.Error{Path: join(fieldPath, key), Message: "unknown monetary field"}
				}
			}
		}
		return money(v, fieldPath, unit, toEngine)
	}
	switch value := v.(type) {
	case map[string]any:
		for name, child := range value {
			if strings.ContainsAny(name, ".[]") {
				return nil, fmt.Errorf("invalid plan field name %q", name)
			}
			out, err := transform(child, join(path, name), join(fieldPath, name), toEngine)
			if err != nil {
				return nil, err
			}
			value[name] = out
		}
	case []any:
		for i, child := range value {
			out, err := transform(child, path+"[]", fmt.Sprintf("%s[%d]", fieldPath, i), toEngine)
			if err != nil {
				return nil, fmt.Errorf("item %d: %w", i, err)
			}
			value[i] = out
		}
	case json.Number:
		if units[path] == "number" {
			if _, err := ExactNumber(value.String()); err != nil {
				return nil, &validation.Error{Path: fieldPath, Message: err.Error()}
			}
		}
	case nil:
		return nil, &validation.Error{Path: fieldPath, Message: "cannot be null; omit optional fields"}
	}
	return v, nil
}

// The engine tolerates unrecognized keys in some objects. At the public boundary
// every supplied assumption must be recognized by the selected schema variant.
func checkKeys(value, normalized any, path, fieldPath string) error {
	if _, scalar := units[path]; scalar {
		return nil
	}
	switch actual := value.(type) {
	case map[string]any:
		expected, _ := normalized.(map[string]any)
		for key, v := range actual {
			child := join(path, key)
			other, ok := expected[key]
			if !ok {
				if rule, found := extraFields[child]; found {
					if err := rule(v, child); err != nil {
						return err
					}
					continue
				}
				return &validation.Error{Path: join(fieldPath, key), Message: "unknown plan field"}
			}
			if err := checkKeys(v, other, child, join(fieldPath, key)); err != nil {
				return err
			}
		}
	case []any:
		items, _ := normalized.([]any)
		for i, v := range actual {
			if i < len(items) {
				if err := checkKeys(v, items[i], path+"[]", fmt.Sprintf("%s[%d]", fieldPath, i)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// ImportLegacy converts a historical engine document into the supported plan.
// The migration caller archives the original bytes separately. Only unknown
// extension keys are removed; the caller's supplied values and omissions survive.
func ImportLegacy(raw []byte) (json.RawMessage, error) {
	normalized, err := validation.Parse(schema, raw)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	original, err := contractjson.ReadValue(d)
	if err != nil {
		return nil, contractjson.Invalid(err)
	}
	var prune func(any, any, string)
	prune = func(v, normal any, path string) {
		switch actual := v.(type) {
		case map[string]any:
			known, _ := normal.(map[string]any)
			for k, child := range actual {
				p := join(path, k)
				if n, ok := known[k]; ok {
					prune(child, n, p)
				} else if _, extra := extraFields[p]; !extra {
					delete(actual, k)
				}
			}
		case []any:
			a, _ := normal.([]any)
			for i, c := range actual {
				if i < len(a) {
					prune(c, a[i], path+"[]")
				}
			}
		}
	}
	prune(original, normalized, "")
	clean, err := json.Marshal(original)
	if err != nil {
		return nil, err
	}
	if _, err := FromEngine(clean); err != nil {
		return nil, err
	}
	return clean, nil
}
