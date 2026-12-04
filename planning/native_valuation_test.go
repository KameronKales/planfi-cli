package planning_test

import (
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestNativeStatementPrecision(t *testing.T) {
	for _, tc := range []struct{ code, amount, rate, want string }{
		{"EUR", "100.00", "1.10", "110.00"},
		{"EUR", "1.00", "1.004999999999", "1.00"},
		{"EUR", "1.00", "1.005", "1.01"},
		{"EUR", "1.00", "1.005000000001", "1.01"},
		{"JPY", "1001", "0.0065", "6.51"},
		{"KWD", "1.005", "1", "1.01"},
		{"CLF", "0.0001", "50", "0.01"},
		{"GBP", "92233720368547758.07", "1", "92233720368547758.07"},
		{"GBP", "10000000000000000000", "0.000000000001", "10000000.00"},
	} {
		t.Run(tc.code+tc.rate, func(t *testing.T) {
			n := planning.NativeStatementBalance{Currency: tc.code, Amount: tc.amount, Quote: &planning.StatementQuote{BaseCurrency: tc.code, QuoteCurrency: "USD", Rate: tc.rate, Date: "2026-01-30", Source: "Synthetic custodian"}}
			v, err := n.ValueUSD("2026-01-31")
			got, ok := v.Value()
			if err != nil || !ok || got.String() != tc.want {
				t.Fatalf("value %v, known %t, error %v; want %s", got, ok, err, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		amount    string
		wantKnown bool
	}{{"0.00", true}, {"0.01", false}} {
		n := planning.NativeStatementBalance{Currency: "EUR", Amount: tc.amount}
		v, err := n.ValueUSD("2026-01-31")
		got, known := v.Value()
		if err != nil || known != tc.wantKnown || got.Cents() != 0 {
			t.Fatal(v, err)
		}
	}
}

func TestInverseStatementPrecision(t *testing.T) {
	for _, tc := range []struct{ amount, rate, want string }{
		{"100.00", "0.80", "125.00"},
		{"100.00", "0.90", "111.11"},
		{"1.01", "2.000000000001", "0.50"},
		{"1.01", "2", "0.51"},
		{"1.01", "1.999999999999", "0.51"},
		{"0.00", "0.000000000001", "0.00"},
	} {
		stmt := planning.NativeStatementBalance{Currency: "EUR", Amount: tc.amount, Quote: &planning.StatementQuote{
			BaseCurrency: "USD", QuoteCurrency: "EUR", Rate: tc.rate, Date: "2026-01-30", Source: "Statement",
		}}
		value, err := stmt.ValueUSD("2026-01-31")
		got, known := value.Value()
		if err != nil || !known || got.String() != tc.want || stmt.Quote.Rate != tc.rate {
			t.Fatalf("%s EUR at %s EUR/USD: got %v, known %t, err %v; want %s", tc.amount, tc.rate, got, known, err, tc.want)
		}
	}
}

func TestNativeStatementRequiresExplicitEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		edit       func(*planning.NativeStatementBalance)
	}{
		{"unsupported", "/currency", func(n *planning.NativeStatementBalance) { n.Currency = "XAU" }},
		{"unknown-code", "/currency", func(n *planning.NativeStatementBalance) { n.Currency = "ZZZ" }},
		{"usd", "/currency", func(n *planning.NativeStatementBalance) { n.Currency = "USD" }},
		{"minor-units", "/amount", func(n *planning.NativeStatementBalance) { n.Amount = "12.001" }},
		{"yen-minor-units", "/amount", func(n *planning.NativeStatementBalance) { n.Currency = "JPY"; n.Amount = "1.0" }},
		{"negative", "/amount", func(n *planning.NativeStatementBalance) { n.Amount = "-1" }},
		{"overflow", "/amount", func(n *planning.NativeStatementBalance) { n.Amount = "92233720368547758.08"; n.Quote.Rate = "1" }},
		{"inverse-overflow", "/amount", func(n *planning.NativeStatementBalance) {
			n.Amount = "1000000000.00"
			n.Quote.BaseCurrency, n.Quote.QuoteCurrency, n.Quote.Rate = "USD", "EUR", "0.000000000001"
		}},
		{"inverse-zero", "/quote/rate", func(n *planning.NativeStatementBalance) {
			n.Quote.BaseCurrency, n.Quote.QuoteCurrency, n.Quote.Rate = "USD", "EUR", "0"
		}},
		{"future", "/quote/date", func(n *planning.NativeStatementBalance) { n.Quote.Date = "2026-02-01" }},
		{"invalid-date", "/quote/date", func(n *planning.NativeStatementBalance) { n.Quote.Date = "2026-01-32" }},
		{"other-base", "/quote/baseCurrency", func(n *planning.NativeStatementBalance) { n.Quote.BaseCurrency = "GBP" }},
		{"same-currency", "/quote/quoteCurrency", func(n *planning.NativeStatementBalance) { n.Quote.BaseCurrency = "USD" }},
		{"unrelated-inverse", "/quote/quoteCurrency", func(n *planning.NativeStatementBalance) { n.Quote.BaseCurrency, n.Quote.QuoteCurrency = "USD", "GBP" }},
		{"other-target", "/quote/quoteCurrency", func(n *planning.NativeStatementBalance) { n.Quote.QuoteCurrency = "GBP" }},
		{"missing-source", "/quote/source", func(n *planning.NativeStatementBalance) { n.Quote.Source = "" }},
		{"zero-rate", "/quote/rate", func(n *planning.NativeStatementBalance) { n.Amount = "0"; n.Quote.Rate = "0" }},
		{"negative-rate", "/quote/rate", func(n *planning.NativeStatementBalance) { n.Quote.Rate = "-1" }},
		{"excess-rate-precision", "/quote/rate", func(n *planning.NativeStatementBalance) { n.Quote.Rate = "1.0000000000001" }},
		{"scientific", "/quote/rate", func(n *planning.NativeStatementBalance) { n.Quote.Rate = "1e2" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := planning.NativeStatementBalance{Currency: "EUR", Amount: "100", Quote: &planning.StatementQuote{BaseCurrency: "EUR", QuoteCurrency: "USD", Rate: "1.10", Date: "2026-01-31", Source: "Synthetic"}}
			tc.edit(&n)
			_, err := n.ValueUSD("2026-01-31")
			if p, ok := planning.InputPointer(err); !ok || p != tc.path {
				t.Fatalf("error %v at %s; want %s", err, p, tc.path)
			}
		})
	}
}
