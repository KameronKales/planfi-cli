# PlanFi

One offline executable includes two financial planning apps. **Invest** models investment growth, compares scenarios and tests retirement spending against historical returns. **Budget** schedules income and bills, reconciles credit cards and forecasts cash.

## Run

Download the ZIP for your operating system and processor from [GitHub Releases](https://github.com/KameronKales/planfi-cli/releases) and extract it. Open a terminal in that folder and run `./planfi` for the welcome menu. On Windows, run `.\planfi.exe`. To go directly to either app, use the commands below.

```sh
./planfi invest
./planfi budget
```

On Windows, run `.\planfi.exe invest` or `.\planfi.exe budget` in PowerShell. If the executable is on your PATH, use `planfi invest` and `planfi budget` from any folder.

For scripts, use `--non-interactive`. For an app integration, use `./planfi --json --db household.sqlite COMMAND` to get a versioned JSON result or error. [Integration guide and working Python example](docs/integration.md)

Run `./planfi version` to check which release you have. Both commands start guided sessions. Invest and Budget share one versioned SQLite database. Each works on its own. Invest includes historical market returns and can optionally use Budget’s monthly cash balance. Use `planfi invest help` or `planfi budget help` to see the available operations.

Use a brokerage statement to enter an all-in balance with its tracked shares. Post a dated transfer to move money between cash and brokerage. [Accounts and transfers](docs/accounts.md)

After creating an Invest scenario, run `planfi review` for household balances, progress and goal coverage. Save a dated review with `planfi review -save` and reopen it offline. [Monthly review guide](docs/review.md)

To bring over a previous installation, run `planfi data migrate`. To import a plan or a browser backup from another location, run `planfi data migrate path/to/plan.json`. Run `planfi data list` to see the database path and saved scenarios. The [storage guide](docs/storage.md) covers migration, backups and schema versions.

Run `planfi data sources` for the bundled datasets and optional updates. To value individual holdings, enter a price with `planfi invest quote SYMBOL USD_PRICE`, import a supplied snapshot, or select a quote provider. [Market data and updates](docs/market-data.md) · [Tax and rental sources](docs/data-sources.md)

See the [Invest guide](docs/invest.md) and [Budget guide](docs/budget.md) for calculator examples, cash forecasts and storage details.

## Build

Use Go 1.26.5 or later from the source directory.

```sh
go test ./...
go build -trimpath -buildvcs=false -o planfi ./cmd/planfi
```

For formula changes, see the [contributor guide](CONTRIBUTING.md). The [release guide](docs/releases.md) covers building, verifying and smoke-testing the six platform archives.

PlanFi code is MIT-licensed. See LICENSE and THIRD-PARTY-NOTICES for terms and data attribution.
