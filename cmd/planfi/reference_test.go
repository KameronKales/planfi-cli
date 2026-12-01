package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

func parseReference[T any](t *testing.T, raw string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err, raw)
	}
	return v
}

func TestDatedQuoteOrderingAndAtomicImport(t *testing.T) {
	c := isolatedCLI(t)
	c.must("", "invest", "quote", "-as-of", "2024-02-29", "syna", "12.375")
	listQuotes := func() []quotes.Quote {
		return parseReference[[]quotes.Quote](t, c.must("", "data", "quotes"))
	}
	all := listQuotes()
	if len(all) != 1 || all[0].Symbol != "SYNA" || all[0].Price != 12.375 || all[0].Source != "manual" || all[0].AsOf.Format(time.RFC3339) != "2024-02-29T00:00:00Z" {
		t.Fatal(all)
	}
	newer := `{"quotes":[{"symbol":"SYNA","price":14.75,"asOf":"2024-02-29T10:15:45.123456789-05:00","source":"fixture-market"}]}`
	path := c.write("quotes.json", newer)
	type change struct {
		Updated  int `json:"updated"`
		Retained int `json:"unchanged_or_older"`
	}
	if r := parseReference[change](t, c.must("", "data", "quotes", "-file", path)); r.Updated != 1 || r.Retained != 0 {
		t.Fatal(r)
	}
	if r := parseReference[change](t, c.must("", "data", "quotes", "-file", path)); r.Updated != 0 || r.Retained != 1 {
		t.Fatal(r)
	}
	stale := strings.ReplaceAll(newer, "2024-02-29T10:15:45.123456789-05:00", "2024-02-29T15:15:45.123456788Z")
	if r := parseReference[change](t, c.must("", "data", "quotes", "-file", c.write("older.json", strings.Replace(stale, "14.75", "999", 1)))); r.Retained != 1 {
		t.Fatal(r)
	}
	c.must("", "invest", "quote", "-as-of", "2024-01-01", "SYNA", "50")
	if _, err := c.call("", "invest", "quote", "-as-of", "2024-02-30", "SYNA", "100"); err == nil {
		t.Fatal("accepted invalid manual date")
	}
	invalid := `{"quotes":[{"symbol":"SYNB","price":7,"asOf":"2024-04-01T00:00:00Z","source":"fixture-market"},{"symbol":"SYNA","price":100,"source":"fixture-market"}]}`
	if _, err := c.call("", "data", "quotes", "-file", c.write("invalid.json", invalid)); err == nil {
		t.Fatal("accepted incomplete update")
	}
	if _, err := c.call("", "data", "quotes", "-symbols", "SYNA,SYNB"); err == nil {
		t.Fatal("partly missing quote selection returned success")
	}
	// Make the second INSERT fail inside SQLite, after the first valid row
	// has executed, to exercise rollback of the complete import transaction.
	db, err := sql.Open("sqlite", os.Getenv("PLANFI_DB"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TRIGGER fixture_reject BEFORE INSERT ON quote WHEN NEW.symbol='SYNZ'
		BEGIN SELECT RAISE(ABORT,'fixture second row failure'); END`); err != nil {
		t.Fatal(err)
	}
	batch := `{"quotes":[{"symbol":"SYNA","price":20,"asOf":"2024-04-01T00:00:00Z","source":"fixture-market"},{"symbol":"SYNZ","price":1,"asOf":"2024-04-01T00:00:00Z","source":"fixture-market"}]}`
	if _, err := c.call("", "data", "quotes", "-file", c.write("valid-batch.json", batch)); err == nil || !strings.Contains(err.Error(), "fixture second row failure") {
		t.Fatal(err)
	}
	all = listQuotes()
	if len(all) != 1 || all[0].Price != 14.75 || all[0].Source != "fixture-market" || all[0].AsOf.Format(time.RFC3339Nano) != "2024-02-29T15:15:45.123456789Z" {
		t.Fatal(all)
	}
}

func TestHistoryOverrideBackupAndReset(t *testing.T) {
	c := isolatedCLI(t)
	type status struct {
		Provider string
		LoadedAt *time.Time
		Months   int `json:"equity_months"`
	}
	statusOf := func(raw string) status { return parseReference[status](t, raw) }
	base := statusOf(c.must("", "data", "history"))
	if base.Provider != "bundled" || base.LoadedAt != nil || base.Months < 1000 {
		t.Fatal(base)
	}
	history := `{"monthlyReturns":[` + strings.Repeat("0.01,", 23) + `0.01],"yearlyDates":["2000-01","2001-01"]}`
	historyPath := c.write("market.json", history)
	current := statusOf(c.must("", "data", "history", "-file", historyPath))
	if current.Provider != "file" || current.LoadedAt == nil || current.Months != 24 {
		t.Fatal(current)
	}
	if _, err := c.call("", "data", "history", "-file", c.write("invalid-history.json", `{"monthlyReturns":[null],"yearlyDates":["2000-01"]}`)); err == nil {
		t.Fatal("invalid history accepted")
	}
	body := `{"retirementBalance":10000,"annualSpending":100,"currentAge":65,"lifeExpectancy":66}`
	type result struct {
		Windows int `json:"totalScenarios"`
	}
	windows := func() int { return parseReference[result](t, c.must(body, "invest", "backtest", "-")).Windows }
	if got := windows(); got != 13 {
		t.Fatalf("expected 13 windows from imported history, got %d", got)
	}
	rentals := `{"schemaVersion":1,"markets":[{"city":"Fixture City","state":"AZ","adr":150,"occupancy":0.61,"source":"fixture rental survey","asOf":"2024-02"}]}`
	c.must("", "data", "rentals", "-file", c.write("rentals.json", rentals))
	c.must("", "invest", "quote", "-as-of", "2024-02-29", "SYNA", "100")
	quotesBefore := c.must("", "data", "quotes")
	historyBefore := c.must("", "data", "history")
	rentalsBefore := c.must("", "data", "rentals")
	copyPath := filepath.Join(c.dir, "snapshot.sqlite")
	c.must("", "data", "backup", copyPath)
	verified := parseReference[storage.Verification](t, c.must("", "data", "verify", copyPath))
	if verified.SchemaVersion < 3 || verified.Records["reference_data"] != 2 || verified.Records["quote"] != 1 {
		t.Fatal(verified)
	}
	reset := statusOf(c.must("", "data", "history", "-reset"))
	if reset != base {
		t.Fatalf("bundled status differs after reset: %+v %+v", base, reset)
	}
	if got := windows(); got != base.Months-12+1 {
		t.Fatalf("restored %d months gave %d windows", base.Months, got)
	}
	c.must("", "data", "rentals", "-reset")
	c.must("", "invest", "quote", "-as-of", "2024-04-01", "SYNA", "110")
	t.Setenv("PLANFI_DB", copyPath)
	for dataset, want := range map[string]string{"history": historyBefore, "rentals": rentalsBefore, "quotes": quotesBefore} {
		if got := c.must("", "data", dataset); got != want {
			t.Fatalf("backup lost %s provenance: %s, want %s", dataset, got, want)
		}
	}
	if got := windows(); got != 13 {
		t.Fatal("backup lost historical series", got)
	}
}

// Cancel immediately after the first successful update. A broken first HTTP
// response forces a retry before any receipt or database write can occur.
type cancelOnOutput struct {
	bytes.Buffer
	cancel context.CancelFunc
}

func (w *cancelOnOutput) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	w.cancel()
	return n, err
}

func TestForegroundQuoteWatchRetriesAndStops(t *testing.T) {
	c := isolatedCLI(t)
	var attempts atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := attempts.Add(1); n == 1 {
			http.Error(w, "fixture unavailable", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"quotes":[{"symbol":"SYNA","price":88,"asOf":"2024-03-01T12:00:00Z","source":"fixture"}]}`)
	}))
	defer s.Close()
	// Trust only this TLS fixture for the test. No package-main tests run in parallel.
	transport := http.DefaultTransport
	http.DefaultTransport = s.Client().Transport
	defer func() { http.DefaultTransport = transport }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out := &cancelOnOutput{cancel: cancel}
	if err := cli.Run(ctx, []string{"data", "quotes", "-provider", "json", "-url", s.URL, "-symbols", "SYNA", "-watch", "1s"}, nil, out); err != nil {
		t.Fatal(err)
	}
	if attempts.Load() != 2 || ctx.Err() != context.Canceled {
		t.Fatal(attempts.Load(), ctx.Err(), out.String())
	}
	count := parseReference[struct{ Updated int }](t, out.String())
	if count.Updated != 1 {
		t.Fatal(count)
	}
	prices := parseReference[[]quotes.Quote](t, c.must("", "data", "quotes"))
	if len(prices) != 1 || prices[0].Price != 88 {
		t.Fatal(prices)
	}
	if err := cli.Run(ctx, []string{"data", "quotes", "-provider", "json", "-url", s.URL, "-symbols", "SYNA", "-watch", "1s"}, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if attempts.Load() != 2 {
		t.Fatal("cancelled watcher fetched again")
	}
}
