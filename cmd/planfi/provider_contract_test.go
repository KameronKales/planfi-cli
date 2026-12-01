package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/KameronKales/planfi-cli/quotes"
)

// This adapter needs only the public quotes package.
type fixedQuoteProvider struct {
	rows    []quotes.Quote
	lookups int
}

func (p *fixedQuoteProvider) Quotes(ctx context.Context, symbols []string) ([]quotes.Quote, error) {
	p.lookups++
	if len(symbols) == 0 || symbols[0] != "HELD" {
		return nil, fmt.Errorf("unexpected symbols %v", symbols)
	}
	return p.rows, ctx.Err()
}

type offlineTransport struct{ t *testing.T }

func (p offlineTransport) RoundTrip(*http.Request) (*http.Response, error) {
	p.t.Error("offline forecast or local adapter attempted HTTP")
	return nil, fmt.Errorf("network disabled for contract test")
}

func sampleWithHolding(t *testing.T, ticker string, shares float64) string {
	t.Helper()
	var plan planning.Plan
	if err := json.Unmarshal([]byte(example(t)), &plan); err != nil {
		t.Fatal(err)
	}
	plan.Stocks.IndividualHoldings = []planning.Holding{{Ticker: ticker, Shares: shares}}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestInterchangeableQuoteProvidersAndOfflineForecast(t *testing.T) {
	c := isolatedCLI(t)
	previous := http.DefaultTransport
	http.DefaultTransport = offlineTransport{t}
	defer func() { http.DefaultTransport = previous }()
	plan := sampleWithHolding(t, "HELD", 3)
	c.must("", "data", "migrate", c.write("holdings.json", plan))
	stamp := time.Date(2024, 6, 7, 20, 0, 0, 0, time.UTC)
	newProvider := func(source string, price float64, date time.Time) *fixedQuoteProvider {
		return &fixedQuoteProvider{rows: []quotes.Quote{{Symbol: "HELD", Price: price, AsOf: date, Source: source}}}
	}
	adapters := map[string]*fixedQuoteProvider{
		"desk":       newProvider("desk", 12.50, stamp),
		"exchange":   newProvider("exchange", 12.50, stamp.Add(time.Hour)),
		"incomplete": newProvider("incomplete", 99, stamp.Add(2*time.Hour)),
		"undated":    newProvider("undated", 99, time.Time{}),
	}
	resolve := func(name, location string) (quotes.Provider, error) {
		if p := adapters[name]; p != nil && location == "" {
			return p, nil
		}
		return nil, fmt.Errorf("unexpected provider %q or location %q", name, location)
	}
	update := func(name, symbols string) error {
		return invest.DataContext(context.Background(), []string{"quotes", "-provider", name, "-symbols", symbols}, io.Discard, resolve)
	}
	var first string
	for i, name := range []string{"desk", "exchange"} {
		if err := update(name, "HELD"); err != nil {
			t.Fatal(err)
		}
		cached := parseReference[[]quotes.Quote](t, c.must("", "data", "quotes"))
		if len(cached) != 1 || cached[0].Source != name {
			t.Fatal(cached)
		}
		got := c.must("", "invest", "forecast", "@")
		result := parseReference[struct {
			Data struct {
				Summary []struct {
					Numeric struct{ StockValue float64 } `json:"_num"`
				}
			}
		}](t, got)
		if len(result.Data.Summary) == 0 || result.Data.Summary[0].Numeric.StockValue != 25037.50 {
			t.Fatal("three held shares were not valued at $12.50")
		}
		if i == 0 {
			first = got
		} else if got != first {
			t.Fatal("equal prices from different sources produced different forecasts")
		}
	}
	if adapters["desk"].lookups != 1 || adapters["exchange"].lookups != 1 {
		t.Fatal("forecast looked up prices again")
	}
	before := c.must("", "data", "quotes")
	for _, tc := range []struct{ name, symbols string }{{"incomplete", "HELD,OTHER"}, {"undated", "HELD"}} {
		if err := update(tc.name, tc.symbols); err == nil {
			t.Fatal("accepted invalid provider result", tc.name)
		}
		if after := c.must("", "data", "quotes"); after != before {
			t.Fatal("failed update changed cached price or provenance")
		}
	}
}
