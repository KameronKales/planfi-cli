---
name: planfi-data-sources
description: Use when changing a PlanFi quote vendor, importing a market or rental feed, updating bundled reference data, or investigating which data a forecast used offline.
---

# Trace a PlanFi data source

Identify the consumer and whether it reads an embedded edition, a saved observation, or an override for one run. Start with `docs/data-sources.md`, `docs/market-data.md` and the CLI's `data sources`. For a reproduction, use an explicit temporary database. Record the source, observation date or covered period, units and retrieval time when available. A refresh time alone cannot establish when a security traded.

**Security quotes.** Implement a vendor in the public `quotes.Provider` interface. Register a custom resolver through `cli.Config.QuoteResolver`. Return source, original market timestamp and a positive USD unit price for each requested symbol. Preserve subcent prices. Common validation in `quotes.Lookup` checks the complete batch before persistence. A malformed or incomplete batch should leave the previous price and provenance intact. For a vendor switch, return the same price with a later observation time from the second provider. Verify the stored source changes and the holding valuation stays equal. Then try an older observation and run the saved forecast with HTTP disabled. After a rejected refresh, reopen the same temporary database in a fresh process and repeat the forecast. Compare the full result and the saved observations with their pre-failure values. For a binary rehearsal, read saved quotes with `planfi --db FILE data quotes` and project the same saved scenario with `planfi --db FILE invest forecast @ID`. The contract test below supplies the HTTP guard for checking offline behavior.

```sh
go test -count=1 ./cmd/planfi -run '^(TestInterchangeableQuoteProvidersAndOfflineForecast|TestDatedQuoteOrderingAndAtomicImport)$'
```

**Historical returns.** Check the opening month, number of complete intervals, calendar labels and real versus nominal basis. A mixed stock/bond run needs bond observations covering the same months. Exercise a one-run `invest backtest -market FILE` separately from a saved `data history -file FILE` override. On a temporary household compare the selected history before import, after reopening and after reset. The Shiller CSV conversion and override tests live in `internal/marketdata/dataset_test.go` and `cmd/planfi/reference_test.go`.

**Rental assumptions.** Use a synthetic market with a dated source. Trace nightly USD and occupancy as a fraction into the calculator's `marketInputs`. Include a genuine zero occupancy when relevant. Check the imported match and fallback to the bundled fictional market. See `TestRentalImportFeedsCalculator` in `cmd/planfi/rental_tax_test.go`.

**Statutory rules.** Follow the tax release procedure in `docs/data-sources.md`. A new figure in the registry and a calculator supporting a new tax year are separate changes. Verify the primary publication, effective year, jurisdiction and consumer metadata. Use the independent conformance fixtures before making a coverage claim.

For an embedded dataset change, check `THIRD-PARTY-NOTICES` and the redistribution basis for the proposed edition. For a refresh change, show which explicit command contacted the provider and which later calculation succeeded from local data. Use a one-shot refresh for trials. A foreground watch belongs in a test only when repeated updates are in scope.
