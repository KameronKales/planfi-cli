package engine

import (
	"fmt"
	"math"
	"github.com/KameronKales/planfi-cli/internal/jsmath"
	"strconv"
	"strings"
)

// The forecast must echo the original input JSON, including fields added by
// different UI versions. Keep property presence distinct from its zero value.
type forecastObject map[string]any

func (o forecastObject) f(key string, def ...float64) float64 {
	if v, ok := o[key].(float64); ok {
		return v
	}
	if len(def) > 0 {
		return def[0]
	}
	return 0
}
func (o forecastObject) s(key string) string { v, _ := o[key].(string); return v }
func (o forecastObject) b(key string) bool   { v, _ := o[key].(bool); return v }
func (o forecastObject) obj(key string) forecastObject {
	v, _ := o[key].(map[string]any)
	return forecastObject(v)
}
func (o forecastObject) arr(key string) []forecastObject {
	values, _ := o[key].([]any)
	result := make([]forecastObject, 0, len(values))
	for _, elem := range values {
		if v, ok := elem.(map[string]any); ok {
			result = append(result, forecastObject(v))
		}
	}
	return result
}
func forecastMoney(n float64) string { return jsmath.USD(n) }
func forecastPercent(n float64) string {
	// JS toFixed rounds exact halfway cases away from zero.
	x := math.Abs(n)
	if x >= 1e21 {
		return strconv.FormatFloat(n, 'e', -1, 64) + "%"
	}
	s := strconv.FormatFloat(x, 'f', 1, 64)
	switch x - math.Trunc(x) {
	case .25:
		s = strconv.FormatFloat(math.Trunc(x), 'f', 0, 64) + ".3"
	case .75:
		s = strconv.FormatFloat(math.Trunc(x), 'f', 0, 64) + ".8"
	}
	if n < 0 {
		s = "-" + s
	}
	return s + "%"
}
func forecastNumber(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }
func forecastUnknown(feature string) error {
	return fmt.Errorf("unsupported Go forecast feature %q", feature)
}

// Default en-US number formatting in life-event descriptions keeps up to
// three fractional digits. Currency columns use whole dollars instead.
func forecastEventDollars(n float64) string {
	if n >= 0 && n == math.Trunc(n) {
		return forecastMoney(n)
	}
	sign := "$"
	if n < 0 {
		sign = "$-"
	}
	n = math.Abs(n)
	s := strconv.FormatFloat(n, 'f', -1, 64)
	whole, fraction, _ := strings.Cut(s, ".")
	if len(fraction) > 3 {
		digits := []byte(whole + fraction[:3])
		if fraction[3] >= '5' {
			carry := true
			for i := len(digits) - 1; i >= 0 && carry; i-- {
				if digits[i] < '9' {
					digits[i]++
					carry = false
				} else {
					digits[i] = '0'
				}
			}
			if carry {
				digits = append([]byte{'1'}, digits...)
			}
		}
		cut := len(digits) - 3
		whole, fraction = string(digits[:cut]), string(digits[cut:])
	}
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if fraction = strings.TrimRight(fraction, "0"); fraction != "" {
		whole += "." + fraction
	}
	return sign + whole
}
