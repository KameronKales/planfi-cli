package marketdata

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func FuzzShillerCSV(f *testing.F) {
	for _, seed := range []string{
		"Date,SP500,Dividend,Consumer Price Index,Long Interest Rate\n2024-01-01,100,12,100,6\n2024-02-01,110,12,102,5\n",
		"\ufeffConsumer Price Index,Date,Dividend,SP500,Long Interest Rate\n100,2024-01-01,12,100,6\n102,2024-02-01,,110,5\n103,2024-03-01,,115,6\n",
		"Date,SP500,Dividend,Consumer Price Index,Long Interest Rate\n2024-01-01,100,12,100,6\n2024-02-01,110,,102,5\n2024-03-01,115,12,103,6\n",
		"Date,SP500,Dividend,Consumer Price Index,Long Interest Rate\n2024-01-01,100,12,100,6\n",
		"Date,SP500,Volume,Consumer Price Index,Long Interest Rate\n2024-01-01,100,12,100,6\n2024-02-01,110,12,102,5\n",
		"Date,SP500,Dividend,Consumer Price Index,Long Interest Rate\n\"unclosed,100,12,100,6\n",
		"",
	} {
		f.Add([]byte(seed))
	}

	f.Fuzz(func(t *testing.T, raw []byte) {
		out, err := ShillerCSV(bytes.NewReader(raw))
		if err != nil {
			return
		}
		var doc struct {
			PriceBasis string `json:"priceBasis"`
			Data       []struct {
				Date      string `json:"Date"`
				P         string `json:"P"`
				D         string `json:"D"`
				CPI       string `json:"CPI"`
				Rate_GS10 string `json:"Rate_GS10"`
			} `json:"data"`
		}
		if err := json.Unmarshal(out, &doc); err != nil {
			t.Fatalf("ShillerCSV produced invalid JSON: %v", err)
		}
		if doc.PriceBasis != "nominal" {
			t.Fatalf("unexpected priceBasis %q", doc.PriceBasis)
		}
		if len(doc.Data) < 2 {
			t.Fatalf("expected at least 2 rows, got %d", len(doc.Data))
		}
		if doc.Data[0].D == "" {
			t.Fatalf("expected non-empty opening dividend in %+v", doc.Data)
		}
	})
}

func FuzzLoadQuotes(f *testing.F) {
	for _, seed := range []string{
		normalized,
		legacy,
		`{"quotes":[`,
		`{"quotes":[{"symbol":"SYNA","price":NaN,"asOf":"2024-04-15T14:30:00Z","source":"fuzz"}]}`,
		`{"quotes":[{"symbol":"SYNA","price":-12.5,"asOf":"2024-04-15T14:30:00Z","source":"fuzz"}]}`,
		`{"quotes":[{"symbol":"SYNA","price":0,"asOf":"2024-04-15T14:30:00Z","source":"fuzz"}]}`,
		`{"quotes":[{"symbol":"SYNA","price":10,"asOf":"2024-04-15T14:30:00Z","source":"fuzz"},{"symbol":"syna","price":11,"asOf":"2024-04-15T14:30:00Z","source":"fuzz"}]}`,
		`{"currency":"EUR","quotes":[{"symbol":"SYNA","price":10,"asOf":"2024-04-15T14:30:00Z","source":"fuzz"}]}`,
		`{"quotes":[{"symbol":"SYNA","price":10,"asOf":"2024-04-15T14:30:00Z","source":"fuzz"}],"stocks":{"SYNA":{"price":10,"tradeTime":"2024-04-15T14:30:00Z"}}}`,
		`{"quotes":[]}`,
		``,
	} {
		f.Add([]byte(seed))
	}

	f.Fuzz(func(t *testing.T, raw []byte) {
		got, err := LoadQuotes(bytes.NewReader(raw), nil)
		if err != nil {
			return
		}
		if len(got) == 0 {
			t.Fatal("LoadQuotes returned no quotes without an error")
		}
		seen := make(map[string]bool, len(got))
		for i, q := range got {
			if q.Symbol == "" || seen[q.Symbol] {
				t.Fatalf("invalid or duplicate symbol %q", q.Symbol)
			}
			seen[q.Symbol] = true
			if i > 0 && got[i-1].Symbol >= q.Symbol {
				t.Fatalf("quotes not strictly sorted: %q >= %q", got[i-1].Symbol, q.Symbol)
			}
			if math.IsNaN(q.Price) || math.IsInf(q.Price, 0) || q.Price <= 0 {
				t.Fatalf("invalid quote price %v for %s", q.Price, q.Symbol)
			}
			if q.AsOf.IsZero() || q.AsOf.Location() != time.UTC {
				t.Fatalf("invalid quote timestamp %v for %s", q.AsOf, q.Symbol)
			}
			if q.Source == "" {
				t.Fatalf("empty quote source for %s", q.Symbol)
			}
		}
	})
}

func TestMarketDataAdversarialBounds(t *testing.T) {
	const (
		keySentinel    = "fixture-key-sentinel-3a2b1c"
		secretSentinel = "fixture-secret-sentinel-9f8e7d"
	)

	writeOversizedChunked := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("response writer does not implement http.Flusher")
			return
		}
		flusher.Flush()
		chunk := bytes.Repeat([]byte("a"), 32*1024)
		for written := 0; written <= maxFeedBytes+len(chunk); written += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
			flusher.Flush()
		}
	}

	t.Run("chunked_stream_over_16MiB_without_content_length", func(t *testing.T) {
		s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeOversizedChunked(w)
		}))
		defer s.Close()

		var sawUnknownLength bool
		base := clientFor(t, s)
		baseTransport := base.Transport
		base.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			resp, err := baseTransport.RoundTrip(req)
			if err == nil && resp.ContentLength == -1 && resp.Header.Get("Content-Length") == "" {
				sawUnknownLength = true
			}
			return resp, err
		})

		body, err := fetch(context.Background(), base, s.URL+"/stream", http.Header{
			"APCA-API-KEY-ID":     {keySentinel},
			"APCA-API-SECRET-KEY": {secretSentinel},
		})
		if err == nil || body != nil {
			t.Fatalf("expected oversized chunked stream to fail, got body=%d err=%v", len(body), err)
		}
		if !sawUnknownLength {
			t.Fatal("expected chunked HTTP response without Content-Length header")
		}
		if !strings.Contains(err.Error(), "16 MiB limit") {
			t.Fatalf("expected 16 MiB limit error, got %q", err.Error())
		}
		if strings.Contains(err.Error(), secretSentinel) || strings.Contains(err.Error(), keySentinel) {
			t.Fatalf("error leaked Alpaca credentials: %q", err.Error())
		}
	})

	t.Run("alpaca_malformed_and_invalid_trades_no_secret_leak", func(t *testing.T) {
		cases := []struct {
			name          string
			status        int
			body          string
			streamOverCap bool
			wantErrSubstr string
		}{
			{
				name:          "malformed_json",
				status:        http.StatusOK,
				body:          `{"trades":{"SYNA":{"p":`,
				wantErrSubstr: "invalid Alpaca trade response",
			},
			{
				name:          "non_numeric_price",
				status:        http.StatusOK,
				body:          `{"trades":{"SYNA":{"p":"nan","t":"2024-04-15T14:30:00Z"}}}`,
				wantErrSubstr: "invalid Alpaca trade response",
			},
			{
				name:          "zero_price",
				status:        http.StatusOK,
				body:          `{"trades":{"SYNA":{"p":0,"t":"2024-04-15T14:30:00Z"}}}`,
				wantErrSubstr: "invalid USD price",
			},
			{
				name:          "negative_price",
				status:        http.StatusOK,
				body:          `{"trades":{"SYNA":{"p":-12.5,"t":"2024-04-15T14:30:00Z"}}}`,
				wantErrSubstr: "invalid USD price",
			},
			{
				name:          "missing_timestamp",
				status:        http.StatusOK,
				body:          `{"trades":{"SYNA":{"p":12.5}}}`,
				wantErrSubstr: "missing market timestamp",
			},
			{
				name:          "zero_timestamp",
				status:        http.StatusOK,
				body:          `{"trades":{"SYNA":{"p":12.5,"t":"0001-01-01T00:00:00Z"}}}`,
				wantErrSubstr: "missing market timestamp",
			},
			{
				name:          "http_error_echoing_secret",
				status:        http.StatusForbidden,
				body:          `{"message":"denied for ` + secretSentinel + `"}`,
				wantErrSubstr: "HTTP 403",
			},
			{
				name:          "chunked_stream_over_16MiB",
				streamOverCap: true,
				wantErrSubstr: "16 MiB limit",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("APCA-API-KEY-ID") != keySentinel || r.Header.Get("APCA-API-SECRET-KEY") != secretSentinel {
						t.Errorf("missing expected Alpaca auth headers")
					}
					if tc.streamOverCap {
						writeOversizedChunked(w)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				}))
				defer s.Close()

				p, err := NewAlpaca(keySentinel, secretSentinel)
				if err != nil {
					t.Fatalf("NewAlpaca: %v", err)
				}
				provider := p.(*alpaca)
				provider.endpoint = s.URL + "/v2/stocks/trades/latest"
				provider.client = clientFor(t, s)

				got, err := p.Quotes(context.Background(), []string{"SYNA"})
				if err == nil || got != nil {
					t.Fatalf("expected error for %s, got quotes=%v err=%v", tc.name, got, err)
				}
				if !strings.Contains(err.Error(), tc.wantErrSubstr) {
					t.Fatalf("expected error containing %q, got %q", tc.wantErrSubstr, err.Error())
				}
				if strings.Contains(err.Error(), secretSentinel) || strings.Contains(err.Error(), keySentinel) {
					t.Fatalf("error leaked Alpaca credentials: %q", err.Error())
				}
			})
		}
	})
}
