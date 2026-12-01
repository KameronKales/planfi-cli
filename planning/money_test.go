package planning

import (
	"encoding/json"
	"math"
	"testing"
)

func TestExactUSD(t *testing.T) {
	for _, tc := range []struct {
		text  string
		cents int64
	}{
		{"0.00", 0}, {"0.01", 1}, {"-0.01", -1}, {"1100.07", 110007},
		{"90071992547409.93", 9007199254740993}, {"92233720368547758.07", math.MaxInt64}, {"-92233720368547758.08", math.MinInt64},
	} {
		m, err := ParseUSD(tc.text)
		if err != nil || m.Cents() != tc.cents || m.String() != tc.text {
			t.Fatalf("%s: %v, %v", tc.text, m, err)
		}
		b, err := json.Marshal(m)
		if err != nil || string(b) != `{"currency":"USD","amount":"`+tc.text+`"}` {
			t.Fatalf("wire %s: %s", m, b)
		}
		var decoded USD
		if err := json.Unmarshal(b, &decoded); err != nil || decoded != m {
			t.Fatalf("round trip %s: %v", m, err)
		}
	}
	for _, s := range []string{"", " 1", "1.234", "1e2", "00.01", "NaN", "92233720368547758.08", "-92233720368547758.09"} {
		if _, err := ParseUSD(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	for _, s := range []string{`null`, `0`, `"0.00"`, `{}`, `{"currency":"EUR","amount":"1.00"}`, `{"currency":"USD","amount":1}`, `{"currency":"USD","amount":null}`, `{"currency":"USD","amount":"0.00","amount":"99.00"}`} {
		var m USD
		if err := json.Unmarshal([]byte(s), &m); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
	if _, err := (Plan{Years: 1, DesiredAnnualSpend: new(USDFromCents(math.MaxInt64))}).engineDocument(); err == nil {
		t.Fatal("lost input cents")
	}
}
func TestProjectionRounding(t *testing.T) {
	for _, tc := range []struct {
		usd   float64
		cents int64
	}{{1.005, 101}, {-1.005, -101}, {0.0049, 0}, {-0.005, -1}, {99.999, 10000}, {0.1 + 0.2, 30}} {
		m, err := projectedUSD(tc.usd)
		if err != nil || m.Cents() != tc.cents {
			t.Fatalf("%v => %s %v", tc.usd, m, err)
		}
	}
	for _, n := range []float64{math.NaN(), math.Inf(1), 1 << 46, -1 << 46} {
		if _, err := projectedUSD(n); err == nil {
			t.Errorf("accepted %v", n)
		}
	}
	for _, row := range []map[string]*float64{nil, {"cashValue": nil}} {
		if _, err := rowMoney(row, "cashValue"); err == nil {
			t.Fatal("missing cash became zero")
		}
	}
}
func TestBalanceStates(t *testing.T) {
	zero := int64(0)
	for _, tc := range []struct {
		b    Balance
		wire string
	}{{Balance{}, `{"status":"unknown"}`}, {observed(&zero), `{"status":"known","value":{"currency":"USD","amount":"0.00"}}`}} {
		raw, err := json.Marshal(tc.b)
		var roundTrip Balance
		if err != nil || string(raw) != tc.wire || json.Unmarshal(raw, &roundTrip) != nil || roundTrip != tc.b {
			t.Fatalf("balance: %s", raw)
		}
	}
	for _, s := range []string{`null`, `{}`, `{"status":"known"}`, `{"status":"unknown","value":null}`, `{"status":"unknown","value":{"currency":"USD","amount":"0.00"}}`} {
		var b Balance
		if err := json.Unmarshal([]byte(s), &b); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}
