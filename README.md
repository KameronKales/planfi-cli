# PlanFi

PlanFi is an open-source financial planning engine you can run in a terminal or call from an app. Use it to see whether cash will cover next month’s bills, compare two retirement plans, or test withdrawals against historical market returns. One Go binary contains Invest, Budget, and the data needed for offline planning. Each household can keep its plan in a local SQLite file.

## Try a plan before entering your own numbers

```sh
brew install KameronKales/tap/planfi
planfi demo
```

If Homebrew requests trust, run `brew trust --formula kameronkales/tap/planfi` and retry. On Windows, download a release ZIP, extract it and run `.\planfi.exe demo`. Go developers can install with `go install github.com/KameronKales/planfi-cli/cmd/planfi@latest`. Private preview users need the authentication steps in the install guide. [Download binaries](https://github.com/KameronKales/planfi-cli/releases) · [Installation and upgrades](docs/install.md)

**What could another $200 a month change?** The demo starts with $25,000 in stocks and $5,000 in cash. It compares investing $300 and $500 a month, assuming 5% annual stock growth. Both scenarios add $100 a month to cash at 1% annual growth.

```text
Projected net worth in 10 years, in today's dollars:
  $300/month into stocks    $105,109
  $500/month into stocks    $135,982
  Difference               $30,873
```

Run `planfi demo -extra 100` to change the contribution. The demo computes both projections in memory. It works offline and leaves your household database alone. [Inspect the sample assumptions](examples/plan.json)

## Plan your own finances

| Question | Where to start |
| --- | --- |
| Will cash last until the next paycheck? | Run `planfi budget` to enter opening cash, schedule income and bills, and inspect cash by date. [Budget guide](docs/budget.md) |
| What changes if I save more or retire later? | Run `planfi invest` to create a baseline, then compare a second scenario or backtest withdrawals. [Invest guide](docs/invest.md) |
| How does this month compare with my plan? | Run `planfi review` after creating a scenario. Save a dated snapshot to revisit the assumptions and balances behind it. [Monthly reviews](docs/review.md) |

Invest works independently. If you also use Budget, you can copy a month’s cash balance into Invest or save a link to refresh it when projecting. [Accounts and transfers](docs/accounts.md)

## Build financial planning into an app

Call the executable as a subprocess from any language. `--json` disables prompts and returns one versioned JSON response. Use `--db FILE` to choose a database per household. This example pipes the bundled plan into the engine and returns a 12-month projection. It works from any install.

```sh
planfi invest example plan | planfi --json invest forecast -monthly -months 12 -
```

In your app, pass your own plan on stdin to `planfi --json invest forecast -`. The integration guide includes a runnable Python example, money units, error codes, and exit status. [Build with PlanFi](docs/integration.md)

## See how results are calculated

Historical equity returns and estimated bond income, cited U.S. tax tables, and dated rental-market estimates ship in the binary. Inspect them with `planfi data sources`. Live stock quotes are optional. Supply prices yourself or select a provider such as Alpaca. [Data sources and coverage](docs/data-sources.md) · [Quote providers](docs/market-data.md)

Plan files, database migrations and backups are documented. Formula contributions use synthetic inputs and independently calculated expected results. [Storage and migrations](docs/storage.md) · [Contributing](CONTRIBUTING.md) · [Release verification](docs/releases.md)

PlanFi code is available under the [MIT license](LICENSE). Bundled data and dependencies have their own [notices](THIRD-PARTY-NOTICES).
