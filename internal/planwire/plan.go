// Package planwire translates the public Invest plan at application boundaries.
// The calculation engine and stored household records use numeric dollar amounts.
package planwire

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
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
	if err := json.Unmarshal(raw, &keys); err != nil || keys == nil {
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
		return nil, nil, contractjson.Invalid(errors.New("months must be between 1 and 1440"))
	}
	return request.Plan, &request.Months, nil
}

// ToEngine validates public input and unwraps its monetary values without applying defaults.
func ToEngine(raw []byte) (json.RawMessage, error) { return convert(raw, true) }

// FromEngine exports an engine document without materializing defaults or rounding inputs.
func FromEngine(raw []byte) (json.RawMessage, error) { return convert(raw, false) }

func convert(raw []byte, toEngine bool) (json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	obj, err := readValue(d, 0)
	if err != nil {
		return nil, contractjson.Invalid(err)
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, contractjson.Invalid(errors.New("expected one JSON plan"))
	}
	if _, ok := obj.(map[string]any); !ok {
		return nil, contractjson.Invalid(errors.New("expected a plan object"))
	}
	validate := func(engine []byte) error {
		normalized, err := validation.Parse(schema, engine)
		if err != nil {
			return err
		}
		return checkKeys(obj, normalized, "")
	}
	if !toEngine {
		if err := validate(raw); err != nil {
			return nil, contractjson.Invalid(err)
		}
	}
	result, err := transform(obj, "", toEngine)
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

// readValue rejects duplicate names (encoding/json otherwise keeps the last value).
func readValue(d *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, errors.New("plan exceeds 128 levels of nesting")
	}
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch t {
	case json.Delim('{'):
		m := map[string]any{}
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return nil, err
			}
			key, ok := k.(string)
			if !ok {
				return nil, errors.New("invalid object key")
			}
			if _, found := m[key]; found {
				return nil, fmt.Errorf("duplicate field %q", key)
			}
			m[key], err = readValue(d, depth+1)
			if err != nil {
				return nil, err
			}
		}
		_, err = d.Token()
		return m, err
	case json.Delim('['):
		a := make([]any, 0)
		for d.More() {
			v, err := readValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		_, err = d.Token()
		return a, err
	default:
		return t, nil
	}
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func transform(v any, path string, toEngine bool) (any, error) {
	if unit := units[path]; unit == "usd" || unit == "price" {
		return money(v, path, unit, toEngine)
	}
	switch value := v.(type) {
	case map[string]any:
		for name, child := range value {
			if strings.ContainsAny(name, ".[]") {
				return nil, fmt.Errorf("invalid plan field name %q", name)
			}
			out, err := transform(child, join(path, name), toEngine)
			if err != nil {
				return nil, err
			}
			value[name] = out
		}
	case []any:
		for i, child := range value {
			out, err := transform(child, path+"[]", toEngine)
			if err != nil {
				return nil, fmt.Errorf("item %d: %w", i, err)
			}
			value[i] = out
		}
	case json.Number:
		if units[path] == "number" {
			if _, err := ExactNumber(value.String()); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
		}
	case nil:
		return nil, fmt.Errorf("%s cannot be null; omit optional fields", path)
	}
	return v, nil
}

// The engine tolerates unrecognized keys in some objects. At the public boundary
// every supplied assumption must be recognized by the selected schema variant.
func checkKeys(value, normalized any, path string) error {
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
				return fmt.Errorf("unknown plan field %s", child)
			}
			if err := checkKeys(v, other, child); err != nil {
				return err
			}
		}
	case []any:
		items, _ := normalized.([]any)
		for i, v := range actual {
			if i < len(items) {
				if err := checkKeys(v, items[i], path+"[]"); err != nil {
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
	original, err := readValue(d, 0)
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
