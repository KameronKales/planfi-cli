package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/quotes"
)

const fixtureTime = "2024-04-15T14:30:00.123456789Z"
const normalized = `{"currency":"USD","quotes":[{"symbol":"SYNA","price":12.375,"asOf":"2024-04-15T14:30:00.123456789Z","source":"fixture-exchange"},{"symbol":"SYNB","price":8,"asOf":"2024-04-15T10:30:00-04:00","source":"fixture-exchange"}]}`
const legacy = `{"stocks":{"SYNA":{"price":12.375,"tradeTime":"2024-04-15T14:30:00.123456789Z","bid":10,"ask":15,"quoteTime":"2024-04-16T10:00:00Z"},"EMPTY":{"price":null,"tradeTime":null,"bid":12,"ask":13,"quoteTime":"2024-04-15T14:00:00Z"}},"etfs":{"SYNB":{"price":8,"tradeTime":"2024-04-15T10:30:00-04:00"}},"meta":{"lastUpdated":"2024-04-16T10:00:00Z"}}`

func TestImportPricesAndOriginalMarketTimes(t *testing.T) {
	for _, fixture := range []string{legacy, normalized} {
		all, err := LoadQuotes(strings.NewReader(fixture), nil)
		if err != nil || len(all) != 2 {
			t.Fatalf("%v %v", all, err)
		}
		if all[0].Symbol != "SYNA" || all[0].Price != 12.375 || all[0].AsOf.Format(time.RFC3339Nano) != fixtureTime || all[1].AsOf.Location() != time.UTC {
			t.Fatal(all)
		}
		selected, err := LoadQuotes(strings.NewReader(fixture), []string{"synb", "SYNA", "synb"})
		if err != nil || len(selected) != 2 || selected[0].Symbol != "SYNB" {
			t.Fatal(selected, err)
		}
		if partial, err := LoadQuotes(strings.NewReader(fixture), []string{"SYNA", "EMPTY"}); err == nil || partial != nil {
			t.Fatal("missing symbol accepted")
		}
	}
	for _, bad := range []string{
		strings.Replace(normalized, `"price":8`, `"price":0`, 1),
		strings.Replace(normalized, `"asOf":"2024-04-15T10:30:00-04:00",`, "", 1),
		strings.Replace(normalized, `"source":"fixture-exchange"`, `"source":""`, 1),
		strings.Replace(normalized, `"currency":"USD"`, `"currency":"EUR"`, 1),
		strings.Replace(normalized, `"symbol":"SYNB"`, `"symbol":"syna"`, 1),
		strings.Replace(legacy, `"tradeTime":"2024-04-15T14:30:00.123456789Z"`, `"tradeTime":null`, 1),
		normalized + `{}`,
	} {
		if _, err := LoadQuotes(strings.NewReader(bad), nil); err == nil {
			t.Fatal("accepted invalid quote data")
		}
	}
	for _, bad := range []string{"A B", "A,B", "SYNA\nSYNB", "../A", "A/B", "A--B", "SYMBOLTOOLONG", ""} {
		if _, err := quotes.NormalizeSymbol(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, symbol := range []string{"BRK.B", "SYN-A"} {
		if got, err := quotes.NormalizeSymbol(strings.ToLower(symbol)); err != nil || got != symbol {
			t.Fatal(got, err)
		}
	}
}

func clientFor(t *testing.T, s *httptest.Server) *http.Client {
	t.Helper()
	c := httpClient()
	c.Transport = s.Client().Transport
	return c
}

func TestJSONFeed(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("APCA-API-KEY-ID") != "" || r.URL.Query().Get("symbols") != "" {
			t.Error("unexpected feed request")
		}
		io.WriteString(w, normalized)
	}))
	defer s.Close()
	provider, err := NewJSONFeed(s.URL + "/data.json")
	if err != nil {
		t.Fatal(err)
	}
	p := provider.(*jsonFeed)
	p.client = clientFor(t, s)
	got, err := p.Quotes(context.Background(), []string{"SYNB"})
	if err != nil || len(got) != 1 || got[0].Source != "fixture-exchange" || got[0].Price != 8 {
		t.Fatal(got, err)
	}
	if _, err = p.Quotes(context.Background(), nil); err == nil {
		t.Fatal("accepted empty selection")
	}
	for _, bad := range []string{"http://example.com/data.json", "file:///tmp/data", "https://user:secret@example.com/", "https://example.com/#secret"} {
		if _, err := NewJSONFeed(bad); err == nil {
			t.Fatal("accepted unsafe feed URL")
		}
	}
}

func TestAlpacaBatchLatestTrades(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		query := r.URL.Query()
		if r.URL.Path != "/v2/stocks/trades/latest" || query.Get("feed") != "iex" || query.Get("currency") != "USD" ||
			r.Header.Get("APCA-API-KEY-ID") != "fixture-key" || r.Header.Get("APCA-API-SECRET-KEY") != "fixture-secret" {
			t.Fatal("unexpected Alpaca request")
		}
		batch := strings.Split(query.Get("symbols"), ",")
		if len(batch) > 100 {
			t.Error("oversize batch")
		}
		trades := map[string]any{}
		for _, ticker := range batch {
			if ticker != "MISSING" {
				trades[ticker] = map[string]any{"p": 18.125, "t": fixtureTime}
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"trades": trades})
	}))
	defer s.Close()
	p, err := NewAlpaca("fixture-key", "fixture-secret")
	if err != nil {
		t.Fatal(err)
	}
	provider := p.(*alpaca)
	provider.endpoint = s.URL + "/v2/stocks/trades/latest"
	provider.client = clientFor(t, s)
	var symbols []string
	for i := range 102 {
		symbols = append(symbols, "S"+strconv.Itoa(i))
	}
	res, err := p.Quotes(context.Background(), symbols)
	if err != nil || len(res) != len(symbols) || calls.Load() != 2 {
		t.Fatal(len(res), calls.Load(), err)
	}
	for i, q := range res {
		if q.Symbol != symbols[i] || q.Price != 18.125 || q.Source != "alpaca-iex" || q.AsOf.Format(time.RFC3339Nano) != fixtureTime {
			t.Fatal(q)
		}
	}
	symbols[101] = "MISSING"
	if partial, err := p.Quotes(context.Background(), symbols); err == nil || partial != nil {
		t.Fatal("returned partial Alpaca batch")
	}
	if _, err := NewAlpaca("", "secret"); err == nil {
		t.Fatal("accepted missing credentials")
	}
}

func TestRedirectTimeoutLimitsAndErrors(t *testing.T) {
	var reached atomic.Bool
	other := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Store(true) }))
	defer other.Close()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
		case "/wait":
			<-r.Context().Done()
		case "/limit":
			w.Header().Set("Content-Length", fmt.Sprint(maxFeedBytes+1))
			w.WriteHeader(http.StatusOK)
		case "/denied":
			http.Error(w, "secret-response-must-not-leak", http.StatusForbidden)
		}
	}))
	defer s.Close()
	client := clientFor(t, s)
	for _, path := range []string{"/redirect", "/limit", "/denied?key=secret-query-must-not-leak"} {
		_, err := fetch(context.Background(), client, s.URL+path, http.Header{"APCA-API-SECRET-KEY": {"fixture-secret"}})
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), s.URL) {
			t.Fatal(err)
		}
	}
	if reached.Load() {
		t.Fatal("followed cross-origin redirect")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if _, err := fetch(ctx, client, s.URL+"/wait", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := LoadQuotes(strings.NewReader(strings.Repeat(" ", maxFeedBytes+1)), nil); err == nil {
		t.Fatal("accepted oversize response")
	}
}
