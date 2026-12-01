package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/quotes"
)

const alpacaLatestTrades = "https://data.alpaca.markets/v2/stocks/trades/latest"

// OpenQuoteProvider selects a stock lookup adapter. Only the Alpaca adapter
// reads Alpaca credentials. A file source also accepts archived PlanFi trades.
func OpenQuoteProvider(name, location string) (quotes.Provider, error) {
	switch name {
	case "file":
		if location == "" {
			return nil, errors.New("supply a quote file with -file")
		}
		return quoteFile(location), nil
	case "json":
		return NewJSONFeed(location)
	case "alpaca":
		if location != "" {
			return nil, errors.New("the alpaca adapter uses the Alpaca endpoint; omit -url")
		}
		key, secret := os.Getenv("APCA_API_KEY_ID"), os.Getenv("APCA_API_SECRET_KEY")
		if key == "" && secret == "" {
			key, secret = os.Getenv("ALPACA_API_KEY"), os.Getenv("ALPACA_API_SECRET")
		}
		return NewAlpaca(key, secret)
	default:
		return nil, fmt.Errorf("unknown quote provider %q; choose alpaca, json, or -file FILE", name)
	}
}

type quoteFile string

func (file quoteFile) Quotes(ctx context.Context, symbols []string) ([]quotes.Quote, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(string(file))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return LoadQuotes(f, symbols)
}

func validateEndpoint(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return errors.New("use an absolute HTTPS feed URL without userinfo or a fragment")
	}
	return nil
}

func httpClient() *http.Client {
	return &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Fetch downloads a bounded document from exactly the supplied HTTPS URL.
// Request errors and HTTP status messages omit URLs and response bodies, which
// can contain credentials for private feeds.
func Fetch(ctx context.Context, endpoint string) ([]byte, error) {
	return fetch(ctx, httpClient(), endpoint, nil)
}

func fetch(ctx context.Context, client *http.Client, endpoint string, headers http.Header) ([]byte, error) {
	if err := validateEndpoint(endpoint); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("invalid market data request")
	}
	req.Header.Set("Accept", "application/json")
	for key, vals := range headers {
		for _, val := range vals {
			req.Header.Add(key, val)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("market data request timed out: %w", context.DeadlineExceeded)
		}
		return nil, errors.New("market data request failed; check network connectivity and TLS")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("market data HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxFeedBytes {
		return nil, errors.New("market data exceeds the 16 MiB limit")
	}
	return boundedRead(resp.Body)
}

type jsonFeed struct {
	endpoint string
	client   *http.Client
}

func NewJSONFeed(endpoint string) (quotes.Provider, error) {
	if err := validateEndpoint(endpoint); err != nil {
		return nil, err
	}
	return &jsonFeed{endpoint, httpClient()}, nil
}

func (p *jsonFeed) Quotes(ctx context.Context, symbols []string) ([]quotes.Quote, error) {
	selected, err := requestedSymbols(symbols)
	if err != nil {
		return nil, err
	}
	if len(selected) == 0 {
		return nil, errors.New("supply at least one symbol to update")
	}
	// Fetch the complete normalized document. A static feed does not need the
	// user's holdings in its URL or access logs.
	body, err := fetch(ctx, p.client, p.endpoint, nil)
	if err != nil {
		return nil, err
	}
	return decodeQuotes(body, selected, false)
}

type alpaca struct {
	endpoint, key, secret string
	client                *http.Client
}

func NewAlpaca(key, secret string) (quotes.Provider, error) {
	if strings.TrimSpace(key) == "" || strings.TrimSpace(secret) == "" || strings.ContainsAny(key+secret, "\r\n") {
		return nil, errors.New("Alpaca requires an API key and secret")
	}
	return &alpaca{alpacaLatestTrades, key, secret, httpClient()}, nil
}

func (p *alpaca) Quotes(ctx context.Context, symbols []string) ([]quotes.Quote, error) {
	selected, err := requestedSymbols(symbols)
	if err != nil {
		return nil, err
	}
	if len(selected) == 0 {
		return nil, errors.New("supply at least one symbol to update")
	}
	out := make([]quotes.Quote, 0, len(selected))
	const batchSize = 100
	headers := http.Header{}
	headers.Set("APCA-API-KEY-ID", p.key)
	headers.Set("APCA-API-SECRET-KEY", p.secret)
	for i := 0; i < len(selected); i += batchSize {
		batch := selected[i:min(i+batchSize, len(selected))]
		query := url.Values{"feed": {"iex"}, "currency": {"USD"}, "symbols": {strings.Join(batch, ",")}}
		raw, err := fetch(ctx, p.client, p.endpoint+"?"+query.Encode(), headers)
		if err != nil {
			return nil, fmt.Errorf("Alpaca IEX latest trades: %w", err)
		}
		var result struct {
			Trades map[string]struct {
				Price float64   `json:"p"`
				Time  time.Time `json:"t"`
			} `json:"trades"`
		}
		if err = json.Unmarshal(raw, &result); err != nil {
			return nil, fmt.Errorf("invalid Alpaca trade response: %w", err)
		}
		for _, symbol := range batch {
			trade, ok := result.Trades[symbol]
			if !ok {
				return nil, fmt.Errorf("Alpaca IEX returned no trade for %s", symbol)
			}
			q, err := quotes.Validate(quotes.Quote{Symbol: symbol, Price: trade.Price, AsOf: trade.Time, Source: "alpaca-iex"})
			if err != nil {
				return nil, err
			}
			out = append(out, q)
		}
	}
	return out, nil
}
