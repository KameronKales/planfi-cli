package planwire

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/validation"
)

var decimal = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// money checks the round trip through the engine's binary64 representation.
// Subcent precision belongs to unit prices. Account amounts have cent precision.
func money(v any, path, unit string, toEngine bool) (any, error) {
	var text string
	if toEngine {
		m, ok := v.(map[string]any)
		if !ok || len(m) != 2 || m["currency"] != "USD" {
			return nil, &validation.Error{Path: path, Message: "requires a USD currency and decimal amount object"}
		}
		text, ok = m["amount"].(string)
		if !ok || !decimal.MatchString(text) {
			return nil, &validation.Error{Path: join(path, "amount"), Message: "must be a decimal string"}
		}
		if _, fraction, _ := strings.Cut(text, "."); unit == "usd" && len(fraction) > 2 {
			return nil, &validation.Error{Path: join(path, "amount"), Message: "must use at most two fractional digits"}
		}
	} else {
		n, ok := v.(json.Number)
		if !ok {
			return nil, fmt.Errorf("%s requires numeric dollars in the engine document", path)
		}
		text = n.String()
	}
	n, err := ExactNumber(text)
	if err != nil {
		return nil, &validation.Error{Path: path, Message: err.Error()}
	}
	output := strconv.FormatFloat(n, 'f', -1, 64)
	if unit == "usd" {
		if math.Abs(n) >= 1<<46 {
			return nil, &validation.Error{Path: path, Message: "is outside the engine's cent precision range"}
		}
		output = strconv.FormatFloat(n, 'f', 2, 64)
		if !equalDecimal(text, output) {
			return nil, fmt.Errorf("%s cannot be represented in whole cents", path)
		}
	}
	if toEngine {
		return json.Number(output), nil
	}
	return map[string]any{"currency": "USD", "amount": output}, nil
}

// ExactNumber rejects literals that would silently acquire a different decimal
// value when read and written by the engine's binary64 calculations.
func ExactNumber(text string) (float64, error) {
	if len(text) > 512 {
		return 0, fmt.Errorf("number exceeds supported precision")
	}
	if _, exp, ok := strings.Cut(strings.ToLower(text), "e"); ok {
		e, err := strconv.Atoi(exp)
		if err != nil || e < -500 || e > 500 {
			return 0, fmt.Errorf("exponent outside supported range")
		}
	}
	n, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsInf(n, 0) || math.IsNaN(n) || !equalDecimal(text, strconv.FormatFloat(n, 'g', -1, 64)) {
		return 0, fmt.Errorf("number cannot round-trip at engine precision")
	}
	return n, nil
}

func equalDecimal(left, right string) bool {
	a, ok := new(big.Rat).SetString(left)
	b, valid := new(big.Rat).SetString(right)
	return ok && valid && a.Cmp(b) == 0
}
