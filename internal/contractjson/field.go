package contractjson

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
)

// fieldError preserves the underlying failure while locating it in the original request.
type fieldError struct {
	pointer string
	cause   error
}

func (e *fieldError) Error() string        { return e.cause.Error() }
func (e *fieldError) Unwrap() error        { return e.cause }
func (e *fieldError) InputPointer() string { return e.pointer }

func Pointer(err error) (string, bool) {
	var field interface{ InputPointer() string }
	if !errors.As(err, &field) {
		return "", false
	}
	p := field.InputPointer()
	return p, p != ""
}

func Escape(token string) string {
	return strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1")
}

func At(key string, err error) error {
	if err == nil {
		return nil
	}
	inner, _ := Pointer(err)
	return &fieldError{"/" + Escape(key) + inner, Invalid(err)}
}

// Standard unmarshalling drops the array index from errors. Decode individual
// elements only on failure so successful requests keep their normal fast path.
func decodeField(raw json.RawMessage, dst reflect.Value) error {
	err := json.Unmarshal(raw, dst.Addr().Interface())
	if err == nil || dst.Kind() != reflect.Slice || dst.Type().Elem().Kind() == reflect.Uint8 {
		return err
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return err
	}
	for i, item := range items {
		if nested := decodeField(item, reflect.New(dst.Type().Elem()).Elem()); nested != nil {
			return At(strconv.Itoa(i), nested)
		}
	}
	return err
}
