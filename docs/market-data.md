# Use data with PlanFi

A fresh binary can forecast an account balance, run retirement backtests and open Budget offline. Historical returns, federal tax tables and one synthetic rental example ship inside it. A portfolio valued by share count also needs a USD price for each holding. Run `planfi data sources` to see the available sources.

## Value a stock or ETF

A price consists of a ticker, a positive USD price, an observation time and a source. Choose a lookup method and inspect what Invest will use.

```sh
planfi invest quote -as-of 2024-04-15 EXAMPLE 42.50
planfi data quotes -symbols EXAMPLE
planfi data quotes -file examples/quotes.json
planfi data quotes -file /path/to/public/data/stocks.json -symbols AAPL,MSFT
```

The example file contains synthetic observations. To import every dated trade from a browser snapshot, omit `-symbols`. The browser stock updater queried Alpaca for the active US equity catalog, latest trades and bid/ask quotes. The local importer reads its `stocks.json` and takes the last trade and its timestamp. A symbol with only bid/ask observations has no trade valuation. Old CLI price maps can still be imported with `planfi data migrate -prices prices.json`. Their observation time is unknown until you supply a dated price.

To update from Alpaca, set `APCA_API_KEY_ID` and `APCA_API_SECRET_KEY` in your shell environment. Existing installations may use the pair `ALPACA_API_KEY` and `ALPACA_API_SECRET`. The adapter requests USD trades on IEX. Trade time can predate the request, particularly when markets are closed or trading is thin. [Alpaca latest trades](https://docs.alpaca.markets/us/reference/stocklatesttrades-1)

```sh
planfi data quotes -provider alpaca -symbols AAPL,MSFT
planfi data quotes -provider alpaca -symbols AAPL,MSFT -watch 15m
planfi data quotes -symbols AAPL,MSFT
```

To use another vendor with the stock binary, serve a normalized JSON document at your own HTTPS endpoint, or export it to a file. Replace the example URL with your feed. A JSON feed receives a GET and the adapter selects the requested symbols locally. Alpaca credentials are scoped to the Alpaca adapter.

```sh
planfi data quotes -provider json -url https://market.example/quotes.json -symbols EXAMPLE
```

```json
{"currency":"USD","quotes":[{"symbol":"EXAMPLE","price":42.5,"asOf":"2024-04-15T19:59:00Z","source":"example-feed"}]}
```

Each successful refresh writes the complete requested batch to SQLite. An older observation cannot replace a newer one. Repeating an identical observation leaves it unchanged. An invalid response or missing requested symbol leaves the previous batch intact. Invest uses saved prices until you update them. Check the observation times with `data quotes` before relying on a valuation.

Applications can use `ops save-quotes` and `ops list-quotes` to write and read dated USD observations through the typed contract. [Subcent quote example](walkthroughs/budget-edits-and-quotes.md)

## Restore or replace backtest history

```sh
planfi data history
planfi data history -file /path/to/public/data/data.json
planfi data history -provider shiller
planfi data history -provider json -url https://market.example/history.json -watch 24h
planfi data history -reset
```

The default historical sample opens in January 1871 and ends in October 2026. It contains 1,869 monthly real equity returns and 1,869 estimated real bond returns. The bond series models 10-year Treasury interest income adjusted for inflation. It excludes changes in Treasury market price. The named refresh downloads the Shiller-derived CSV edition and ends at the last interval with the inputs needed to calculate a return. The bundled edition and formulas are recorded in THIRD-PARTY-NOTICES. [CSV publisher and methodology](https://github.com/datasets/s-and-p-500)

The original browser scripts fetched Robert Shiller’s spreadsheet and produced a full observation file (`data.json`) and a compact file (`data.min.json`). PlanFi recognizes both. Prefer the full file for a mixed stock/bond portfolio. Its price, dividend, CPI and interest-rate observations support both series. The compact file contains rounded equity returns and CPI. It supports equity or cash backtests. A portfolio allocated to bonds requires matching bond observations. The CLI applies the CPI adjustment to the archived nominal equity series during import.

For a different source, supply real monthly simple returns as fractions, one block label per twelve returns, and an optional bond series covering exactly the same months. The first label is the opening month. This abbreviated example covers two returns, January to February and February to March.

```json
{"yearlyDates":["2024-01"],"monthlyReturns":[0.01,-0.02],"bondMonthlyReturns":[0.002,0.001]}
```

A custom backtest needs enough complete months for its requested horizon. A local Shiller-format CSV is also accepted with `data history -file observations.csv`. A one-run `invest backtest -market FILE` leaves the stored history in place.

## Rental estimates and tax rules

```sh
planfi data rentals
planfi data rentals -file examples/rentals.json
planfi invest example str-calculator | planfi invest calculate -rental-location 'Example City, CO' str-calculator -
planfi data rentals -provider json -url https://market.example/rentals.json -watch 24h
planfi data rentals -reset
planfi data tax
```

A rental snapshot supplies average daily rate in USD, occupancy as a fraction, source and observation date per market. A successful refresh replaces the local override snapshot. Imported observations override the fictional example when their city and state match. Tax rules and formulas are reviewed and versioned with the program. The data sources guide covers their origins, supported years, and model limitations. [Tax and rental sources](data-sources.md)

## Refresh behavior

Forecasts, backtests and Budget work from local data. The explicit provider command performs a single refresh by default. Add `-watch` to repeat while that process runs. It refreshes immediately, reports errors, waits the chosen interval and retries. Ctrl-C ends the watch. Local files can also be watched. Remote feeds require HTTPS, have a 20-second request timeout and accept up to 16 MiB per response. A household backup includes saved quotes and active reference snapshots.

The historical website used RateAPI mortgage benchmarks and a Bankrate savings-rate scraper for interface suggestions. The CLI models rates using its local scenario or calculator inputs. Enter the mortgage or savings assumption appropriate to the scenario.

## Implement a stock adapter in Go

The public `github.com/KameronKales/planfi-cli/quotes` package defines `Provider`. Its single method is `Quotes(context.Context, []string) ([]quotes.Quote, error)`. Return one USD trade valuation per requested ticker with its original observation time and source. Honor context cancellation. The common lookup validates the full response before a write. Supply a resolver in a `cli.Config` when building an executable. Return `(nil, nil)` for names handled by the built-in file, JSON and Alpaca providers. An error from a recognized adapter reaches the caller. The investment engine only consumes normalized local prices. See `quotes/provider.go` in the source archive.


```go
// cli and quotes are imported from github.com/KameronKales/planfi-cli.
cfg := cli.Config{QuoteResolver: func(name, location string) (quotes.Provider, error) {
    if name == "myfeed" {
        return myfeed.New(location)
    }
    return nil, nil
}}
os.Exit(cfg.Main())
```

Then run `planfi data quotes -provider myfeed -symbols EXAMPLE` with your custom executable. Embed the same configuration using `cfg.Run(ctx, args, stdin, stdout)`.
