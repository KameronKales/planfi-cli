package planning

import (
	"encoding/json"
	"math"
	"testing"
)

func TestShareQuantityExactJSON(t *testing.T) {
	for literal, canonical := range map[string]string{
		"1": "1", "0.2500000": "0.25", "3.75e-1": "0.375", "1e-6": "0.000001", "1000e-9": "0.000001", "123e2": "12300",
		"0": "0", "1.0e0": "1", "9223372036854775807.999999": "9223372036854775807.999999",
	} {
		var q ShareQuantity
		if err := json.Unmarshal([]byte(literal), &q); err != nil {
			t.Fatal(literal, err)
		}
		if raw, err := json.Marshal(q); err != nil || string(raw) != canonical {
			t.Fatalf("%s = %s (%v)", literal, raw, err)
		}
	}
	for _, invalid := range []string{"-1", "0.0000001", "1e-7", "1e99999", "9223372036854775808", "null", `"0.25"`, "01", "1.", "NaN"} {
		if _, err := ParseShareQuantity(invalid); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
}

func TestFractionalValuationAndResidualBoundaries(t *testing.T) {
	q := func(raw string) ShareQuantity {
		t.Helper()
		n, err := ParseShareQuantity(raw)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, c := range []struct {
		raw         string
		price, want int64
	}{{"0.499999", 1, 0}, {"0.500000", 1, 1}, {"0.500001", 1, 1}, {"0.375", 1335, 501}, {"9223372036854775807", 1, math.MaxInt64}} {
		got, err := shareValue(q(c.raw), USDFromCents(c.price))
		if err != nil || got.Cents() != c.want {
			t.Fatal(c, got, err)
		}
	}
	if _, err := shareValue(q("9223372036854775807.5"), USDFromCents(1)); err == nil {
		t.Fatal("overflow after rounding")
	}
	held, sold := q("0.25"), q("0.0625")
	if v := soldBasis(USDFromCents(1250), sold, held); v.Cents() != 313 {
		t.Fatal(v)
	}
	if v := held.remaining(sold); v.String() != "0.1875" {
		t.Fatal(v)
	}
	if v := q("10000000000.000001").remaining(q("0.999999")); v.String() != "9999999999.000002" {
		t.Fatal(v)
	}
	for _, field := range []interface {
		SetQuantity(ShareQuantity)
		Quantity() ShareQuantity
	}{&BrokerageLot{}, &BrokerageTrade{}, &BrokerageReinvestment{}} {
		field.SetQuantity(q("1.5"))
		if field.Quantity().String() != "1.5" {
			t.Fatal(field)
		}
		field.SetQuantity(WholeShares(2))
		if field.Quantity().String() != "2" {
			t.Fatal(field)
		}
	}
}
