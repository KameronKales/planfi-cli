package planning

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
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

func TestReceiptDigestBindsExactPlanNumbers(t *testing.T) {
	base := ForecastReceipt{History: json.RawMessage(`{"monthlyReturns":[0.0000200]}`), EffectivePlan: json.RawMessage(`{"inputs":[9007199254740993,1.25],"z":0}`)}
	original, err := base.digest()
	if err != nil {
		t.Fatal(err)
	}
	base.EffectivePlan = json.RawMessage(`{ "z": -0.0, "inputs": [90071992547409930e-1, 125e-2] }`)
	alternate, err := base.digest()
	if err != nil || alternate != original {
		t.Fatal(alternate, original, err)
	}
	base.EffectivePlan = json.RawMessage(`{"inputs":[9007199254740992,1.25],"z":0}`)
	altered, err := base.digest()
	if err != nil || altered == original {
		t.Fatal(altered, original, err)
	}
}

func TestRecomputedReceiptRequiresIndependentDigestForTrust(t *testing.T) {
	requireSQLite(t)
	h, err := Open(t.Context(), t.TempDir()+"/synthetic.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.CreateScenario(t.Context(), "verified", retirementFixture(50000, 100000, 5000, false)); err != nil {
		t.Fatal(err)
	}
	receipt, err := h.ForecastWithReceipt(t.Context(), "verified", 1)
	if err != nil {
		t.Fatal(err)
	}
	trusted := receipt.IntegrityDigest
	receipt.Scenario = "relabeled"
	receipt.IntegrityDigest, err = receipt.digest()
	if err != nil || receipt.IntegrityDigest == trusted {
		t.Fatal(trusted, receipt.IntegrityDigest, err)
	}
	if _, err := ReplayForecast(t.Context(), receipt); err != nil {
		t.Fatalf("self-consistent inputs still reproduce the same rows: %v", err)
	}
}

func TestForecastReceiptV6V7ValidationAndLegacyRejection(t *testing.T) {
	requireSQLite(t)
	h, err := Open(t.Context(), t.TempDir()+"/synthetic.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.CreateScenario(t.Context(), "verified", retirementFixture(50000, 100000, 5000, false)); err != nil {
		t.Fatal(err)
	}
	receipt, err := h.ForecastWithReceipt(t.Context(), "verified", 1)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.ReceiptVersion != 6 || receipt.ScenarioRevision != "1" {
		t.Fatalf("receiptVersion=%d scenarioRevision=%q, want 6 and \"1\"", receipt.ReceiptVersion, receipt.ScenarioRevision)
	}

	// Empty, whitespace, and literal "0" scenarioRevision are rejected even with a recomputed digest.
	for _, badRev := range []Revision{"", "   ", "0"} {
		altered := receipt
		altered.ScenarioRevision = badRev
		altered.IntegrityDigest, err = altered.digest()
		if err != nil {
			t.Fatalf("digest(%q): %v", badRev, err)
		}
		if _, err := ReplayForecast(t.Context(), altered); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("ReplayForecast(scenarioRevision=%q) err = %v, want ErrInvalidInput", badRev, err)
		}
	}

	// Format-mismatch errors reference receipt format 7.
	v7WithoutSources := receipt
	v7WithoutSources.ReceiptVersion = 7
	if _, err := ReplayForecast(t.Context(), v7WithoutSources); !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "receipt format 7") {
		t.Fatalf("v7 without accountSources err = %v, want ErrInvalidInput mentioning receipt format 7", err)
	}
	v6WithBudgetCash := receipt
	v6WithBudgetCash.BudgetCashSource = &ForecastBudgetSource{Selector: "2026-01", AsOf: "2026-01-31", Kind: "projected"}
	if _, err := ReplayForecast(t.Context(), v6WithBudgetCash); !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "receipt format 7") {
		t.Fatalf("v6 with budgetCashSource err = %v, want ErrInvalidInput mentioning receipt format 7", err)
	}

	// Legacy v4 and v5 receipts fail deterministically with ErrIncompatibleReceipt.
	for _, legacyVersion := range []int{4, 5} {
		legacy := receipt
		legacy.ReceiptVersion = legacyVersion
		if _, err := ReplayForecast(t.Context(), legacy); !errors.Is(err, ErrIncompatibleReceipt) {
			t.Fatalf("ReplayForecast(v%d) err = %v, want ErrIncompatibleReceipt", legacyVersion, err)
		}
		raw, err := json.Marshal(legacy)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		doc["scenarioRevision"] = 1 // Legacy integer wire form
		legacyRaw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		var decoded ForecastReceipt
		if err := json.Unmarshal(legacyRaw, &decoded); !errors.Is(err, ErrIncompatibleReceipt) {
			t.Fatalf("UnmarshalJSON(v%d legacy int) err = %v, want ErrIncompatibleReceipt", legacyVersion, err)
		}
	}
}
