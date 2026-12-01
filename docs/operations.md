# Use PlanFi in your app

A Go app can call the `planning` package in process. Any app that can launch a binary can send the same inputs and receive the same result types with `planfi --json ops`. Both run on the local machine. A standalone forecast needs only a plan. A saved forecast, monthly budget or dated review uses your selected household store. Choose SQLite or PostgreSQL with `planning.Open`, or inject a custom implementation with `planning.WithStore`. [Store selection and adapter contract](storage.md)

## Run a forecast

```sh
planfi ops example | planfi --json ops forecast
```

The first command emits an editable request containing `plan` and `months`. The response contains 13 rows under `result`. Row 0 is the opening balance. Row 12 is the projection after twelve months. Here is that row’s net worth:

```json
{"currency":"USD","amount":"36181.77"}
```

For Go, add `github.com/KameronKales/planfi-cli/planning@v0.1.0-rc.10` with `go get`. Private preview collaborators need authenticated Git access and `GOPRIVATE=github.com/KameronKales/planfi-cli`. From a checkout, run `go run ./examples/go-household` for a complete worked household. [Go program](../examples/go-household/main.go) · [Python subprocess example](../examples/forecast.py)

```text
Month 12 net worth: $36181.77
January closing cash: $1250.00
Review on 2024-01-31: $5000.00 cash (scenario assumption)
```

## Money and missing balances

Every monetary input and result in the typed operations uses `planning.USD`. On the wire its currency is always `"USD"` and its amount is a dollar decimal **string**. Results always include two fractional digits. Inputs accept an optional minus sign and zero, one or two fractional digits. Extra precision, exponents, bare numbers, null and other currencies produce errors. Go can use `planning.ParseUSD("1100.07")` or explicitly construct the same amount with `planning.USDFromCents(110007)`. Use `m.String()` for decimal dollars and `m.Cents()` for exact integer arithmetic. Other languages can parse the amount with their decimal type or retain the string for display.

Budget posts exact whole cents. The investment engine compounds with its existing floating-point precision and rounds each reported balance once, to the nearest cent, with half-cent ties away from zero. The displayed monthly balances are never fed back into subsequent projections. Results at or beyond 2⁴⁶ dollars in magnitude return an error because the engine loses cent resolution there. Rates are fractional numbers, so 5% is `0.05`.

A new Budget household has known zero scheduled income and expenses. Its opening and closing balances need a cash observation. Those two fields have an explicit availability state.

| Situation | JSON balance |
| --- | --- |
| No balance available | `{"status":"unknown"}` |
| Known zero | `{"status":"known","value":{"currency":"USD","amount":"0.00"}}` |
| Known overdraft | `{"status":"known","value":{"currency":"USD","amount":"-200.07"}}` |

In Go, read `amount, known := month.Closing.Value()` and check `known` before displaying cash. A required forecast or review balance missing from the engine produces an error.

## Read and write a household

Select a household using `--db` or `PLANFI_DB`. A path opens a SQLite file. A PostgreSQL URL connects to the selected database and household. Each CLI operation takes a single JSON object on stdin. The standalone sample and forecast work without a database.

```sh
echo '{"date":"2024-02-01","amount":{"currency":"USD","amount":"1000.05"}}' |
  planfi --json --db household.sqlite ops set-opening-cash

echo '{"entry":{"id":"pay","name":"Pay","kind":"income","frequency":"once","startDate":"2024-02-29","amount":{"currency":"USD","amount":"100.02"}}}' |
  planfi --json --db household.sqlite ops save-entry

echo '{"month":"2024-02"}' | planfi --json --db household.sqlite ops budget-month
```

The February closing balance is known at $1,100.07. Each write returns a revision. Supply it as the optional top-level `revision` field to edit that record. Duplicate creation and stale revisions fail. Use positive amounts for both income and expenses. The entry kind determines the direction.

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `forecast` | `plan`, `months` | `planning.Forecast(ctx, plan, months)` | Monthly rows with `month`, `netWorth`, `liquidNetWorth`, `cash` |
| `create-scenario` | `scenario`, `plan` | `h.CreateScenario(ctx, id, plan)` | CLI returns the new scenario ID |
| `saved-forecast` | `scenario`, `months` | `h.Forecast(ctx, id, months)` | Same monthly row type, with saved quotes, history and any linked Budget cash |
| `set-opening-cash` | `date`, `amount`, optional `revision` | `h.SetOpeningCash(ctx, date, amount, revision)` | Write revision |
| `save-entry` | `entry`, optional `revision` | `h.SaveEntry(ctx, entry, revision)` | Write revision |
| `budget-month` | `month` | `h.MonthlyBudget(ctx, month)` | `month`, `opening`, `closing`, `income`, `expenses`, `netChange` |
| `review` | `scenario`, `asOf` | `h.Review(ctx, id, date)` | `scenario`, `asOf`, `engineVersion`, `cashSource`, `netWorth`, `liquidNetWorth`, `cash`, `stocks`, `warnings` |

Use `planning.Open(ctx, path)` to obtain `h` and call `h.Close()` when finished. Forecast horizons are 1–1440 months. Dates use YYYY-MM-DD, budget months use YYYY-MM, and review dates run through today. A review previews the scenario and identifies the source of its opening cash. Frozen reviews have separate save, show and replay commands. Invest uses its own cash assumption until the user chooses to copy or link Budget cash. [Review and replay](review.md)

## Validation, errors and compatibility

On success the CLI exits 0 and writes one `{"apiVersion":1,"ok":true,"result":...}` object to stdout. Failures exit 1 and carry `error.code` and `error.message`. The typed operations require the fields shown in the example and reject explicit nulls, duplicate keys, unknown input fields and trailing documents. Go returns errors and supports `errors.Is` for revision conflicts, missing scenarios and canceled contexts. Forecasts check cancellation at operation boundaries.

Use `ops` for the typed money contract. Existing `invest forecast`, `budget monthly-overview` and `review` commands continue to emit their original detailed reports, including fractional USD values, integer `_cents` fields or nullable balances where each report specifies them. Advanced plan documents with pensions, property or debt can go into `planning.ForecastDocument` or `h.CreateScenarioDocument` in the original Invest input format. Their Go forecast results still use typed USD. [Integration guide](integration.md)

## Recording the version of a result

The module tag identifies the official engine release. In Go, import the module root as `engine "github.com/KameronKales/planfi-cli"` and record `engine.Version()` alongside an ordinary forecast you persist. For a CLI integration, obtain the same release with `planfi version`. For standalone forecasts, keep the request you supplied along with the version and any external inputs your application supplied. For a household forecast, the returned monthly rows contain balances only. A later read of the household can see different quotes or a different scenario. When you need a reproducible dated household review, use `planfi review -save -as-of YYYY-MM-DD` and its `-replay` command. That snapshot captures the review’s effective inputs and reference data. Keep the original binary and its architecture for exact replay. An ordinary forecast has no equivalent snapshot operation. See [review and replay](review.md) and [calculation compatibility](releases.md#calculation-compatibility).
