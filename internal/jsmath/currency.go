package jsmath

import (
	"math"
	"strconv"
	"strings"
)

// USD formats an amount with the same decimal rounding and grouping as Intl.NumberFormat.
func USD(n float64) string {
	if math.IsNaN(n) {
		return "$NaN"
	}
	prefix := "$"
	if math.Signbit(n) {
		prefix = "-$"
	}
	n = math.Abs(n)
	if math.IsInf(n, 1) {
		return prefix + "∞"
	}
	dec := strconv.FormatFloat(n, 'f', -1, 64)
	integer, frac, _ := strings.Cut(dec, ".")
	if len(frac) > 0 && frac[0] >= '5' {
		integer = strconv.FormatFloat(math.Floor(n)+1, 'f', 0, 64)
	}
	for i := len(integer) - 3; i > 0; i -= 3 {
		integer = integer[:i] + "," + integer[i:]
	}
	return prefix + integer
}
