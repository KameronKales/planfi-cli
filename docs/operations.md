# Embed PlanFi in an application

Use the `github.com/KameronKales/planfi-cli/planning` package for in-process Go calls. Other runtimes can invoke the standalone CLI with `--json`. Both paths run locally. Pin the same PlanFi release when comparing results across them.

## Run a complete example

From a source checkout with the Go toolchain from `go.mod`, run:

```sh
go run ./examples/go-household
```

The example forecasts a sample investment plan, creates a temporary household, schedules an expense, reads a budget overview and reviews a saved scenario. Expected output:

```text
Month 12 net worth: $36181.77
January closing cash: 125000 cents
Review on 2024-01-31: $5000.00 cash (scenario assumption)
```

In an existing Go module, add the dependency with `go get github.com/KameronKales/planfi-cli/planning@v0.1.0-rc.8`. Private preview collaborators need authenticated Git access and `GOPRIVATE=github.com/KameronKales/planfi-cli` as described in the install guide. Import the package and use the [complete Go program](../examples/go-household/main.go) as a starting point. A separate [Python example](../examples/forecast.py) calls the CLI using the standard library.

## Monthly investment forecast

**Go:** `planning.Forecast(ctx, plan, months)` takes a typed cash-and-investments plan. Rates are fractions and money is USD. Use `planning.ForecastDocument` to preserve fields such as pensions, debts or property from an existing full plan. These standalone functions use bundled reference data. For a saved scenario with linked Budget cash, local quotes or a saved market edition, use `household.Forecast(ctx, scenarioID, months)`.

**CLI:** pass the plan on stdin or select a saved scenario. A standalone forecast invoked via the CLI can also use reference data from its selected database.

```sh
planfi invest example plan | planfi --json invest forecast -monthly -months 12 -
planfi --json --db household.sqlite invest forecast -monthly -months 12 "@baseline"
```

For an explicit horizon of 1–1440 months, both interfaces return the opening row followed by one row per month. In Go, read `rows[n].Month`, `NetWorthUSD`, `LiquidNetWorthUSD` and `CashUSD`. In CLI API v1, read `result.data.summary[n]._num` and its numeric fields `totalNetWorth`, `liquidNetWorth` and `cashValue`. Monetary values may contain fractional cents. Round at presentation time. The CLI also supports an omitted horizon to use the plan duration.

## Monthly Budget overview

Open a household with `planning.Open(ctx, path)` and close it when finished. Pass an explicit path per household. Initialize it with `SetOpeningCash` and add bills or income with `SaveEntry`. Each write returns a revision. Pass that revision to replace the record. A duplicate create or stale write returns an error matching `planning.ErrRevisionConflict`.

```sh
echo '{"month":"2024-02"}' | planfi --json --db household.sqlite budget monthly-overview -
```

The corresponding Go call is `household.MonthlyBudget(ctx, "2024-02")`. Use an explicit calendar month. Monetary fields are **integer USD cents**.

| Meaning | Go field | CLI v1 field on `result` |
| --- | --- | --- |
| Opening and closing balances | `OpeningCents`, `ClosingCents` | `opening_cents`, `closing_cents` |
| Scheduled income and expenses | `IncomeCents`, `ExpenseCents` | `income_cents`, `expense_cents` |
| Net cash movement | `NetChangeCents` | `net_change_cents` |

An unavailable balance is a nil pointer in Go and JSON null on the CLI. A known zero is an actual monetary value. Positive expense amounts represent outflows. A reconciled month can close at its observed balance. For example, opening with 100005 cents and posting 30009 cents of income and 20007 cents of bills gives 110007 cents of projected closing cash.

## Dated household review

Create a baseline with `household.CreateScenario(ctx, "baseline", plan)` or use an existing CLI database. Use `CreateScenarioDocument` for a full plan document. Creating the same ID twice fails without replacing the scenario.

```sh
planfi --json --db household.sqlite review -plan baseline -as-of 2024-02-29
```

Use `household.Review(ctx, "baseline", "2024-02-29")` to preview the same review in Go. Supply a calendar date through today. The preview reads the currently saved scenario and any linked cash evidence appropriate to that date. A saved historical snapshot has separate show and replay commands. [Review and replay](review.md)

| Meaning | Go field | CLI v1 field on `result` |
| --- | --- | --- |
| Identity and date | `Scenario`, `AsOf`, `EngineVersion` | `scenario`, `asOf`, `engineVersion` |
| Source of cash | `CashSource` | `cashSource` |
| Opening balances in USD | `NetWorthUSD`, `LiquidNetWorthUSD`, `CashUSD`, `StocksUSD` | `openingBalancesUSD.totalNetWorth`, `liquidNetWorth`, `cashValue`, `stockValue` inside that balance object |
| Inputs needing attention | `Warnings` | `attention` |

An independent Invest scenario uses its own cash assumption even if Budget has a balance. A saved link uses the selected Budget balance, converting cents to dollars. Check the cash source and warnings before presenting a balance to a user.

## Errors and compatibility

Go calls return errors. Use `errors.Is` for a missing selected scenario (`planning.ErrScenarioNotFound`), a Budget revision conflict, or a canceled context. Invalid plans, invalid dates, invalid horizons and storage failures also return errors. Forecast computations check cancellation at operation boundaries. Callers needing an interruptible process can put a timeout on the CLI subprocess.

For these CLI operations, successful JSON has `apiVersion: 1`, `ok: true` and `result`, and exits 0. Failure has `ok: false`, `error.code` and `error.message`, and exits 1. Omitted required documents can return `input_required`; rejected operations such as an invalid date or missing scenario return `command_failed`. See the [subprocess guide](integration.md) for guided-only errors and stderr handling.

The fields, units, nullability and opening-row convention documented above are the supported CLI v1 contract for these operations. Additional fields may appear. Consumers should ignore unknown fields and treat error messages and formatted strings as display text. A breaking change to these promises requires a new API version. Financial rules and datasets can change between releases; pin the executable or Go module version for reproducible projections.
