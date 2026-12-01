package invest

import (
	"bytes"
	"encoding/json"
	"math"
	"math/big"
	"strings"
)

// Compare the recorded wire fields. Default to exact equality for newly added
// fields so adding a metric cannot silently relax replay verification.
func reviewMatches(balances map[string]float64, decision DecisionReport, saved review) bool {
	compare := func(a, b any, money bool) bool {
		decode := func(v any) (any, bool) {
			raw, err := json.Marshal(v)
			if err != nil {
				return nil, false
			}
			d := json.NewDecoder(bytes.NewReader(raw))
			d.UseNumber()
			var result any
			err = d.Decode(&result)
			return result, err == nil
		}
		left, ok := decode(a)
		right, valid := decode(b)
		return ok && valid && equalReviewField("", left, right, money)
	}
	return compare(balances, saved.Balances, true) && compare(decision, saved.Decision, false)
}

func equalReviewField(field string, left, right any, balances bool) bool {
	switch a := left.(type) {
	case map[string]any:
		b, ok := right.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for k, v := range a {
			vb, found := b[k]
			if !found || !equalReviewField(k, v, vb, balances) {
				return false
			}
		}
		return true
	case []any:
		b, ok := right.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i, v := range a {
			if !equalReviewField(field, v, b[i], balances) {
				return false
			}
		}
		return true
	case json.Number:
		b, ok := right.(json.Number)
		if !ok {
			return false
		}
		if a == b {
			return true
		}
		if balances || strings.HasSuffix(field, "_usd") || field == "additional_liquid_usd_to_meet_withdrawal_rate_target" || field == "endingReserve" || field == "finalBalance" {
			// Use decimal half-away-from-zero rounding, as in the typed USD API.
			cents := func(n json.Number) string {
				value, _ := new(big.Rat).SetString(n.String()) // produced by json.Marshal above
				rounded := value.FloatString(2)
				if rounded == "-0.00" {
					return "0.00"
				}
				return rounded
			}
			return cents(a) == cents(b)
		}
		switch field {
		case "opening_return_fraction", "matched_constant_monthly_return", "coverage_percent", "cash_fraction", "equity_fraction_of_invested_assets", "annual_fee_fraction":
			x, _ := a.Float64()
			y, _ := b.Float64()
			return math.Abs(x-y) <= 1e-12
		}
		return false
	default:
		// Only strings, booleans and nil remain on the left.
		return left == right
	}
}
