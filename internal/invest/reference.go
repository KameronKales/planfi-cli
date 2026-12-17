package invest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/marketdata"
	"github.com/KameronKales/planfi-cli/internal/rental"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

const sourcesHelp = `Equity and bond history: built-in Shiller-derived real monthly returns, Jan 1871–Oct 2026 observations.
  planfi data history                         Show active coverage and source
  planfi data history -provider shiller       Refresh the Shiller CSV edition
  planfi data history -file market.json       Use supplied history offline
  planfi data history -reset                  Restore bundled history
Stock and ETF trades: enter USD prices locally or explicitly refresh a vendor.
  planfi data quotes -file stocks.json        Load a PlanFi or normalized quote snapshot
  planfi data quotes -provider alpaca -symbols AAPL,MSFT -watch 15m
  planfi data quotes -provider json -url URL -symbols AAPL,MSFT
  planfi data quotes -symbols AAPL            Show saved prices, sources and observation times
Rental markets: one fictional Sample Harbor example. Import your own observations for real locations.
  planfi data rentals -file rentals.json
  planfi data rentals -provider json -url URL -watch 24h
Tax calculations: reviewed rules built into this release.
  planfi data tax                            Show supported calculation years and figures
  planfi data tax standard_deduction 2026 single
ECB euro reference rates: one-shot refresh or original XML import; explicit dated observations.
  planfi --db household.sqlite data exchange-rates -currencies USD,GBP
Use -watch with a supported source to refresh while this command runs. Ctrl-C stops it.
See docs/data-sources.md and docs/market-data.md for formats, attribution and examples.
`

type referenceOptions struct {
	kind, file, provider, url, symbols string
	watch                              time.Duration
	reset                              bool
}

func (a app) referenceCommand(ctx context.Context, kind string, args []string, out io.Writer, resolve quotes.Resolver) error {
	o := referenceOptions{kind: kind}
	f := flag.NewFlagSet(kind, flag.ContinueOnError)
	if a.mode == cli.JSON {
		f.SetOutput(out)
	}
	f.StringVar(&o.file, "file", "", "Import a local data file")
	f.StringVar(&o.provider, "provider", "", "Source adapter (see planfi data sources)")
	f.StringVar(&o.url, "url", "", "HTTPS URL for a replacement JSON feed")
	f.DurationVar(&o.watch, "watch", 0, "Refresh in the foreground at this interval (e.g. 15m)")
	if kind == "quotes" {
		f.StringVar(&o.symbols, "symbols", "", "Comma-separated tickers")
	} else {
		f.BoolVar(&o.reset, "reset", false, "Remove the local override and use bundled data")
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("usage: planfi data %s [options]", kind)
	}
	if o.file != "" && (o.provider != "" || o.url != "") || (o.url != "" && o.provider == "") || (o.provider == "json" && o.url == "") {
		return errors.New("choose -file FILE, a named provider, or -provider json -url HTTPS_URL")
	}
	if o.watch < 0 || o.watch > 0 && o.watch < time.Second {
		return errors.New("-watch requires an interval of at least 1s")
	}
	if a.mode == cli.JSON && o.watch != 0 {
		return errors.New("--json returns a single result; use --non-interactive to stream -watch updates")
	}
	hasSource := o.file != "" || o.provider != ""
	if o.reset {
		if hasSource || o.watch != 0 {
			return errors.New("-reset cannot be combined with a source or -watch")
		}
		err := a.transaction(func(tx storage.Writer) error { return tx.Delete(storage.K("reference", kind)) })
		if err != nil {
			return err
		}
	}
	if !hasSource {
		if o.watch != 0 {
			return errors.New("-watch requires a source")
		}
		return a.referenceStatus(ctx, o, out)
	}
	update, err := a.updater(o, resolve)
	if err != nil {
		return err
	}
	if o.watch == 0 {
		return update(ctx, out)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	for ctx.Err() == nil {
		if err := update(ctx, out); err != nil && ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "planfi: refresh failed: %v; retrying in %s\n", err, o.watch)
		}
		timer := time.NewTimer(o.watch)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
	return nil
}

func splitSymbols(s string) ([]string, error) {
	if s == "" {
		return nil, nil
	}
	var out []string
	seen := map[string]bool{}
	for _, v := range strings.Split(s, ",") {
		sym, err := quotes.NormalizeSymbol(v)
		if err != nil {
			return nil, err
		}
		if !seen[sym] {
			out = append(out, sym)
			seen[sym] = true
		}
	}
	return out, nil
}

func (a app) updater(o referenceOptions, resolve quotes.Resolver) (func(context.Context, io.Writer) error, error) {
	if o.kind == "quotes" {
		symbols, err := splitSymbols(o.symbols)
		if err != nil {
			return nil, err
		}
		name, location := o.provider, o.url
		if o.file != "" {
			name, location = "file", o.file
		} else if len(symbols) == 0 {
			return nil, errors.New("choose tickers with -symbols AAPL,MSFT")
		}
		provider, err := resolve(name, location)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, out io.Writer) error {
			observations, err := quotes.Lookup(ctx, provider, symbols)
			if err != nil {
				return err
			}
			saved, err := a.saveQuotes(ctx, observations)
			if err != nil {
				return err
			}
			return json.NewEncoder(out).Encode(map[string]int{"updated": saved, "unchanged_or_older": len(observations) - saved})
		}, nil
	}
	var source marketdata.DatasetProvider
	label := o.provider
	switch {
	case o.file != "":
		source = marketdata.FileDataset(o.file)
		label = "file"
	case o.provider == "json":
		source = marketdata.JSONDataset(o.url)
	case o.kind == "history" && o.provider == "shiller":
		if o.url != "" {
			return nil, errors.New("the shiller adapter uses the published CSV endpoint; omit -url")
		}
		source = marketdata.ShillerDataset{}
	default:
		return nil, fmt.Errorf("unknown %s provider %q; see planfi data sources", o.kind, o.provider)
	}
	return func(ctx context.Context, out io.Writer) error {
		raw, err := source.Load(ctx)
		if err != nil {
			return err
		}
		switch o.kind {
		case "history":
			if o.file != "" && strings.HasSuffix(strings.ToLower(o.file), ".csv") {
				raw, err = marketdata.ShillerCSV(bytes.NewReader(raw))
				if err != nil {
					return err
				}
			}
			h, err := engine.DecodeHistory(raw)
			if err != nil {
				return err
			}
			if len(h.Prices) != 0 {
				return errors.New("import ticker prices with data quotes separately from historical returns")
			}
			raw, err = json.Marshal(h)
			if err != nil {
				return err
			}
		case "rentals":
			if _, err = rental.Decode(raw); err != nil {
				return err
			}
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		err = a.transaction(func(tx storage.Writer) error {
			err := storage.Put(tx, storage.K("reference", o.kind), storage.Reference{Provider: label, Loaded: time.Now().UTC().Format(time.RFC3339Nano), Payload: raw})
			return err
		})
		if err != nil {
			return err
		}
		return a.referenceStatus(ctx, o, out)
	}, nil
}

func (a app) saveQuotes(ctx context.Context, rows []quotes.Quote) (int, error) {
	count := 0
	err := a.transaction(func(tx storage.Writer) error {
		for _, q := range rows {
			asOf := q.AsOf.UTC().Format("2006-01-02T15:04:05.000000000Z")
			changed, err := putQuote(tx, q.Symbol, storage.Quote{Price: q.Price, AsOf: &asOf, Source: q.Source}, false)
			if err != nil {
				return err
			}
			if changed {
				count++
			}
		}
		return nil
	})
	return count, err
}

func (a app) referenceStatus(ctx context.Context, o referenceOptions, out io.Writer) error {
	symbols, err := splitSymbols(o.symbols)
	if err != nil {
		return err
	}
	filter := map[string]bool{}
	for _, s := range symbols {
		filter[s] = true
	}
	type quoteInfo struct {
		Symbol string  `json:"symbol"`
		Price  float64 `json:"price"`
		AsOf   *string `json:"asOf"`
		Source string  `json:"source"`
	}
	prices := []quoteInfo{}
	var raw []byte
	provider := "bundled"
	var loadedAt *string
	path, err := storage.Path(a.dbPath)
	if err != nil {
		return err
	}
	if err = storage.Available(path); err == nil {
		err = storage.InspectRecords(ctx, path, func(tx storage.Reader, version int) error {
			if o.kind != "quotes" {
				if version < 3 {
					return nil
				}
				ref, err := storage.Get[storage.Reference](tx, storage.K("reference", o.kind))
				if err == nil {
					provider, loadedAt, raw = ref.Provider, &ref.Loaded, ref.Payload
				}
				if errors.Is(err, storage.ErrNotFound) {
					return nil
				}
				return err
			}
			if version == 0 {
				return nil
			}
			rows, err := storage.Scan(tx, "quote")
			if err != nil {
				return err
			}
			for _, row := range rows {
				var item storage.Quote
				if err = json.Unmarshal(row.Value, &item); err != nil {
					return err
				}
				q := quoteInfo{row.Parts[0], item.Price, item.AsOf, item.Source}
				if len(filter) == 0 || filter[q.Symbol] {
					prices = append(prices, q)
				}
			}
			return nil
		})
	}
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	if o.kind == "quotes" {
		for _, q := range prices {
			delete(filter, q.Symbol)
		}
		for _, symbol := range symbols {
			if filter[symbol] {
				return fmt.Errorf("no saved quote for %s; use planfi invest quote or planfi data quotes with a source", symbol)
			}
		}
		return enc.Encode(prices)
	}
	info := map[string]any{"dataset": o.kind, "provider": provider, "loadedAt": loadedAt}
	if o.kind == "history" {
		if raw == nil {
			raw = bundledMarket
		}
		h, err := engine.DecodeHistory(raw)
		if err != nil {
			return err
		}
		info["equity_months"], info["bond_months"] = len(h.MonthlyReturns), len(h.BondReturns)
		if len(h.YearlyDates) > 0 {
			label := h.YearlyDates[0]
			for _, layout := range []string{time.DateOnly, "2006-01", "2006"} {
				if first, err := time.Parse(layout, label); err == nil {
					info["opening_month"] = first.Format("2006-01")
					info["through_month"] = first.AddDate(0, len(h.MonthlyReturns), 0).Format("2006-01")
					break
				}
			}
		}
	} else {
		count := 0
		if raw != nil {
			rows, err := rental.Decode(raw)
			if err != nil {
				return err
			}
			count = len(rows)
		}
		info["override_markets"] = count
		info["bundled_markets"] = 1
		info["bundled_source"] = "PlanFi synthetic example"
	}
	return enc.Encode(info)
}

func putQuote(tx storage.Writer, symbol string, q storage.Quote, statement bool) (bool, error) {
	changed, err := writeDatedQuote(tx, symbol, q, statement)
	if errors.Is(err, errOlderQuote) {
		return false, nil
	}
	return changed, err
}

var errOlderQuote = errors.New("a newer quote is already saved")

// SaveDatedQuote rejects an older observation so the caller can roll back its entire batch.
func SaveDatedQuote(tx storage.Writer, q quotes.Quote) error {
	stamp := q.AsOf.UTC().Format("2006-01-02T15:04:05.000000000Z")
	_, err := writeDatedQuote(tx, q.Symbol, storage.Quote{Price: q.Price, AsOf: &stamp, Source: q.Source}, false)
	if errors.Is(err, errOlderQuote) {
		return contractjson.At("asOf", err)
	}
	return err
}

func writeDatedQuote(tx storage.Writer, symbol string, q storage.Quote, statement bool) (bool, error) {
	key := storage.K("quote", symbol)
	old, err := storage.Get[storage.Quote](tx, key)
	hadOld := err == nil
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return false, err
	}
	if hadOld && old.AsOf != nil && *old.AsOf > *q.AsOf {
		return false, errOlderQuote
	}
	if hadOld && old.AsOf != nil && *old.AsOf == *q.AsOf && ((statement && old.Source != "brokerage-statement") || (old.Source == q.Source && old.Price == q.Price)) {
		return false, nil
	}
	latest, err := storage.LatestRevision(tx, "v1/quote_obs", []string{symbol})
	if err != nil {
		return false, err
	}
	nextRev := latest + 1
	var seedPrior func(tx storage.Writer) error
	if hadOld && latest == 0 {
		prior := old
		nextRev = 2
		seedPrior = func(tx storage.Writer) error {
			return storage.SeedPriorQuote(tx, symbol, prior)
		}
	}
	currentBytes, err := json.Marshal(q)
	if err != nil {
		return false, err
	}
	now := time.Now().UTC()
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  "v1/quote",
		RevisionCollection: "v1/quote_obs",
		EntityParts:        []string{symbol},
		CurrentValue:       currentBytes,
		SchemaVersion:      1,
		Revision:           nextRev,
		EffectiveAt:        storage.QuoteEffectiveAt(q.AsOf),
		RecordedAt:         now,
		Payload:            currentBytes,
		SeedPrior:          seedPrior,
	}); err != nil {
		return false, err
	}
	return true, nil
}
