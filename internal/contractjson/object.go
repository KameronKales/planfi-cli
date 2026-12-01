// Package contractjson validates request objects at the typed operations boundary.
package contractjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
)

var ErrInvalidInput = errors.New("invalid input")

func Invalid(err error) error {
	if err == nil || errors.Is(err, ErrInvalidInput) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrInvalidInput, err)
}

// Object requires every tagged field unless marked omitempty. It accepts exact
// field names once, and rejects null even for optional fields (omit them instead).
// Nested contract types apply these same rules in their UnmarshalJSON methods.
func Object(data []byte, dst any) error {
	return Invalid(decodeObject(data, dst))
}

func decodeObject(data []byte, dst any) error {
	t := reflect.TypeOf(dst).Elem()
	fields := make(map[string]bool, t.NumField())
	index := make(map[string]int, t.NumField())
	value := reflect.New(t).Elem()
	value.Set(reflect.ValueOf(dst).Elem())
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		fields[name] = opts != "omitempty"
		index[name] = i
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return fmt.Errorf("expected a JSON object")
	}
	for d.More() {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		key, ok := tok.(string)
		if _, exists := fields[key]; !ok || !exists {
			return At(key, fmt.Errorf("unknown or repeated field %q", key))
		}
		delete(fields, key)
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return err
		}
		if string(raw) == "null" {
			return At(key, fmt.Errorf("%s cannot be null", key))
		}
		if err := decodeField(raw, value.Field(index[key])); err != nil {
			return At(key, err)
		}
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("expected one JSON document")
	}
	for i := 0; i < t.NumField(); i++ {
		key, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if fields[key] {
			return At(key, fmt.Errorf("missing required field %q", key))
		}
	}
	reflect.ValueOf(dst).Elem().Set(value)
	return nil
}

// ReadValue decodes exactly one JSON value and rejects duplicate object keys.
// A caller may use Decoder.UseNumber to preserve decimal inputs.
func ReadValue(d *json.Decoder) (any, error) {
	v, err := readValue(d, 0)
	if err != nil {
		return nil, Invalid(err)
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, Invalid(errors.New("expected one JSON document"))
	}
	return v, nil
}

// readValue rejects duplicate names (encoding/json otherwise keeps the last value).
func readValue(d *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, errors.New("input exceeds 128 levels of nesting")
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
				return nil, At(key, fmt.Errorf("duplicate field %q", key))
			}
			m[key], err = readValue(d, depth+1)
			if err != nil {
				return nil, At(key, err)
			}
		}
		_, err = d.Token()
		return m, err
	case json.Delim('['):
		a := make([]any, 0)
		for d.More() {
			v, err := readValue(d, depth+1)
			if err != nil {
				return nil, At(strconv.Itoa(len(a)), err)
			}
			a = append(a, v)
		}
		_, err = d.Token()
		return a, err
	default:
		return t, nil
	}
}
