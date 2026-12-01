// Package contractjson validates request objects at the typed operations boundary.
package contractjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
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
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		fields[name] = opts != "omitempty"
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
			return fmt.Errorf("unknown or repeated field %q", key)
		}
		delete(fields, key)
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return err
		}
		if string(raw) == "null" {
			return fmt.Errorf("%s cannot be null", key)
		}
	}
	for i := 0; i < t.NumField(); i++ {
		key, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if fields[key] {
			return fmt.Errorf("missing required field %q", key)
		}
	}
	return json.Unmarshal(data, dst)
}
