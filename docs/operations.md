# Use PlanFi in your app

A Go app can call the `planning` package in process. Any app that can launch a binary can send the same inputs and receive the same result types with `planfi --json ops`. Both run on the local machine. A standalone forecast needs only a plan. A saved forecast, monthly budget or dated review uses your selected household store. Choose SQLite or PostgreSQL with `planning.Open`, or inject a custom implementation with `planning.WithStore`. [Store selection and adapter contract](storage.md)

Find an operation by domain in the [operation reference](#operation-reference).

[Forecasts](#forecasts) · [Scenarios and Reviews](#scenarios-and-reviews) · [Budget and Cash Calendar](#budget-and-cash-calendar) · [Bank Statements and Reconciliation](#bank-statements-and-reconciliation) · [Category Envelopes](#category-envelopes) · [Brokerage and Portfolio](#brokerage-and-portfolio) · [Quotes](#quotes) · [Loans and Reimbursements](#loans-and-reimbursements) · [Multi-Currency](#multi-currency)

## Discover the application operations

Filter by domain with `planfi --json ops catalog -domain quotes` or search names, descriptions and domains with `planfi ops catalog -search reconcile`. Combine both filters to narrow the result. The catalog is sorted by `domain`, then `name`. Domains are `bank`, `brokerage`, `budget`, `currency`, `envelopes`, `forecast`, `loans`, `quotes`, `scenarios`.


Run `planfi --json ops list` (also available as `planfi --json ops catalog` on older builds) to list the operations that read JSON from stdin. Each entry includes a name, description and `householdAccess` value. `none` runs without storage, `read` reads a selected household, and `write` can commit a change. `use-budget-cash` reports `action-dependent` because inspection reads and link, copy or unlink can write.

Run `planfi --json ops schema NAME` for a self-contained JSON Schema Draft 2020-12 request and result contract. Pass `result.requestSchema` to your input validator and `result.resultSchema` to your successful response validator. Validate the value inside the success envelope’s `result`. The schemas include the canonical plan wherever an operation accepts one. Runtime checks additionally enforce household revisions, cross-field financial rules and numeric precision.

For an overview on development builds, run `planfi --json ops schema -compact forecast`. The request and result keep the same JSON Schema rules through references. Inspect a particular plan field with `planfi invest fields -search stocks`.

```sh
planfi --json ops schema -compact forecast
planfi --json ops schema plan | jq '.result' > plan.schema.json
```

For offline validation, register the standalone schema as `urn:planfi:schema:plan` in your validator. Compact requests and results can reference nested records in `urn:planfi:schema:NAME:result`. Fetch that URI with `planfi --json ops schema -result NAME` and register the schema in the envelope’s `result` under its `$id`. Resolve the fragment after `#` as a JSON Pointer inside that document. For example, `urn:planfi:schema:forecast:result#/items/properties/benefits` refers to the benefits field in `planfi --json ops schema -result forecast`. The compact `replay-forecast` request uses `urn:planfi:schema:replay-forecast:result#/items` for each receipt row. Load `planfi --json ops schema -result replay-forecast` and use its `result.items` as the row definition. A result can refer to the shared Plan, which you can load separately with `planfi --json ops schema plan`. Cache these schemas with the exact binary build. The default command supplies a self-contained contract.

```sh
planfi --json ops list
planfi --json ops schema forecast | jq '.result.requestSchema' > forecast.schema.json
planfi ops example monthly-saving > request.json
planfi --json ops validate-forecast < request.json
planfi --json ops forecast < request.json
```

`validate-forecast` accepts a bare plan for a twelve-month horizon or `{"plan": ..., "months": 24}`. It checks the input using the engine’s plan rules before any projection or household read. Its result includes `valid`, `months` and a `notes` array of method limits for the selected inputs. Each note provides a stable `code`, a plan-relative `field`, a `message` and an optional `calculator`. The monthly-saving example has an empty notes array. A successful validation still leaves funding, account balances, missing observations and other projection outcomes to the forecast itself.

Try the complete discovery, schema and forecast path with `./planfi guide example discover-operations`. It checks the missing-operation error and reports the bundled forecast’s month 0 and month 12 balances.

Discover a request in the installed CLI and try it against a temporary household. Every operation includes a synthetic sample. For commands that use existing records, substitute IDs and current revisions from your own scratch household.

```sh
planfi --json ops catalog -domain quotes
planfi --json ops schema -compact -example save-quotes
book="$(mktemp -d)/household.sqlite"
planfi ops sample save-quotes | planfi --db "$book" --json ops save-quotes
```

## Call a calculator from Go

Use Go 1.26.5 or later. The household example uses Go 1.26’s `new(value)` syntax to initialize optional fields, for example `new(40.0)` for a supplied age. Run `go doc ./planning` in a checkout for the core API, or `go run ./examples/go-household` for a complete forecast and receipt replay.

In a new directory, initialize your application and add the latest available PlanFi module. During the private preview, authenticate Git and set `GOPRIVATE=github.com/KameronKales/planfi-cli` in your environment before running these commands.

```sh
go mod init example.org/myplanner
go get github.com/KameronKales/planfi-cli/planning@latest
go list -m github.com/KameronKales/planfi-cli
```

Go records the selected version in `go.mod`. Repeat the `go get` command to upgrade. To reproduce this particular guide edition, select the matching release explicitly.

```sh
go get github.com/KameronKales/planfi-cli/planning@v0.1.0-rc.28
```

To try an unpublished checkout, use its local path in your application's `go.mod`. From your application directory, run `go mod edit -require=github.com/KameronKales/planfi-cli@v0.0.0 -replace=github.com/KameronKales/planfi-cli=/absolute/path/to/planfi-cli`. After adding your import, run `go mod tidy`. An offline build needs the checkout’s dependencies in your Go module cache.

Save this program as `main.go` and run `go run .`.

```go
package main

import (
    "fmt"
    engine "github.com/KameronKales/planfi-cli"
)

func main() {
    result := engine.MortgagePrepay(engine.MortgageInput{
        Principal: 120000, Rate: 0.05, Months: 240, Extra: 100,
    })
    fmt.Printf("%d months sooner, $%.2f less interest\n", result.MonthsSaved, result.InterestSaved)
}
```

The result is `42 months sooner, $13461.77 less interest`. The mortgage calculator takes dollar amounts and a fractional annual rate. The `planning` package below uses explicit USD amounts and handles saved households.

## Run a forecast

```sh
planfi ops example | planfi --json ops forecast
```

`ops example` wraps the sample plan in a forecast request with `months` set to 12. Both `ops forecast` and `invest forecast` accept this request or the plan itself. For a bare plan, `ops forecast` projects 12 months. Use `invest forecast -monthly -months 12` to get a detailed report for that same period. The investment demo projects the same plan over 120 months. Row 0 holds the opening balance and row 12 holds the balance after twelve months. [Sample plan](../examples/plan.json)

A worker’s FRA recomputation is available in `ops forecast`, saved forecasts and receipts. Run `planfi --json ops forecast examples/social-security-fra-adjustment.json` to compare a partial work deduction with a full one. July’s `rmd.incomeTax.socialSecurity.reductionFactorAdjustment` records the two credits and $1,480 monthly rate. [Inputs and rounding](invest.md#recompute-the-monthly-award-at-full-retirement-age)

Run `planfi --json ops forecast examples/social-security-grace-year.json` for the 2026 initial grace-year decision. Read `rmd.incomeTax.socialSecurity.earningsTest.graceYear.status` and `benefitsPaid` in each completed month. The same ledger is captured by saved forecast receipts. [Worker inputs and limits](invest.md#retiring-during-the-initial-social-security-grace-year)

With `--json ops forecast`, read `result[12].netWorth` for the typed USD amount. With `--json invest forecast -monthly -months 12`, read `result.data.summary[12]._num.totalNetWorth` for the detailed report’s numeric dollars. The typed sample returns this value at month 12.

```json
{"currency":"USD","amount":"36187.26"}
```

Run `planfi ops examples` to list bundled scenarios and `planfi ops example NAME` to print a ready-to-run request. The retire-and-buy example includes the first month after the purchase. [Edit an input and compare forecasts](integration.md#compare-two-retirement-plans-from-the-binary)

From a checkout, run `go run ./examples/go-household` for a complete in-memory household. It imports `github.com/KameronKales/planfi-cli/household/memory` and opens the household with `planning.WithStore(memory.New())`. [Go program](../examples/go-household/main.go) · [CLI walkthrough](walkthroughs/forecast.md)

```text
Month 12 net worth: $36187.26
January closing cash: $1250.00
Review on 2024-01-31: $5000.00 cash (scenario assumption)
Captured January Budget cash: $1250.00
After editing Budget: $1550.00 live, $1250.00 in the 13 replayed rows
```

## Money and missing balances

Dollar balances, contributions and spending use `{"currency":"USD","amount":"1100.07"}`. The amount is a dollar decimal **string** with an optional minus sign and up to two fractional digits. Reported balances always have two fractional digits. Unit prices use the same currency and decimal-string fields and can carry subcent precision, for example `{"currency":"USD","amount":"42.125"}` per share. Use `planning.ParseUnitPrice("42.125")` to construct that value in Go. Share quantities, ages and rates are JSON numbers. Run `planfi invest fields -search stocks` to inspect a field and its units. Go can use `planning.ParseUSD("1100.07")` or explicitly construct the same amount with `planning.USDFromCents(110007)`. Use `m.String()` for decimal dollars and `m.Cents()` for exact integer arithmetic. Other languages can parse the amount with their decimal type or retain the string for display.

Budget posts exact whole cents. The investment engine compounds with its existing floating-point precision and rounds each reported balance once, to the nearest cent, with half-cent ties away from zero. The displayed monthly balances are never fed back into subsequent projections. Results at or beyond 2⁴⁶ dollars in magnitude return an error because the engine loses cent resolution there. Annual account growth is a fraction, so 5% is `0.05`. Follow each field’s documented convention for other percentages.

Use `entries[].nextWeekday` in a supplied calendar or `nextWeekday` on a saved schedule to move weekend occurrences to Monday. [Worked example and supported frequencies](cash-calendar.md#settle-a-weekend-bill-on-monday)

A new Budget household has known zero scheduled income and expenses. Its opening and closing balances need a cash observation. Income, expenses, transfers and net change describe the whole calendar month. Opening is known only if the first day is covered. Closing is known only if the final day is covered or reconciled. The optional `coverage` object gives the exact dates, balances and scheduled flows for the covered interval, including a partial first or last month. `closingSource` is `unknown`, `projected` or `reconciled`. A confirmed month also includes `reconciliation.originalProjection`, `actual` and `variance`. Net change describes scheduled flows, so a reconciliation can cause the change in observed cash to differ from net change.

| Situation | JSON balance |
| --- | --- |
| No balance available | `{"status":"unknown"}` |
| Known zero | `{"status":"known","value":{"currency":"USD","amount":"0.00"}}` |
| Known overdraft | `{"status":"known","value":{"currency":"USD","amount":"-200.07"}}` |

In Go, read `amount, known := month.Closing.Value()` and check `known` before displaying cash. A required forecast or review balance missing from the engine produces an error.

## Validation, errors and compatibility

On success the CLI exits 0 and writes one `{"apiVersion":1,"ok":true,"result":...}` object to stdout. Failures exit 1 and carry `error.code` and `error.message`. The operation envelope defines its required fields. The plan schema defines required and optional fields for Invest. Omit an optional value when it is unavailable. Unknown plan fields produce an error. Use `planfi invest fields -schema` to inspect it. Go returns errors and supports `errors.Is` for revision conflicts, missing scenarios and canceled contexts. Forecasts check the context while projecting monthly results and comparing historical windows. Cancellation discards partial results. For `ops` responses, `invalid_input` identifies a rejected request, `revision_conflict` an outdated Budget or scenario write, `already_exists` a duplicate scenario, `not_found` a missing scenario, `incompatible_version` an unsupported forecast receipt and `canceled` a canceled operation. Other failures use `command_failed`.

The CLI and Go planning API share the Invest plan fields for rental property, holdings, contribution schedules and family goals. Inspect the full field list with `planfi ops schema plan`. Unmarshal a plan document into `planning.Plan` for `planning.Forecast` and `h.CreateScenario`, or pass the document bytes to `planning.ForecastDocument` and `h.CreateScenarioDocument`. Monthly balances from `ops forecast` use typed USD. Detailed reports such as `invest forecast`, `budget monthly-overview` and `review` provide additional fields in their documented units. [Integration guide](integration.md)

## Locate an invalid field

For a field-specific failure, read the optional `error.pointer` as an RFC 6901 JSON Pointer into the submitted request. For example, submitting `{"date":"2026-01-01","amount":{"currency":"USD","amount":"10.007"}}` to `set-opening-cash` returns `invalid_input` with `pointer: "/amount/amount"`. An invalid second entry can point to `/entries/1/amount/amount`. Bare and wrapped forecast inputs use their respective roots. Preserve the error message for display and handle errors without a pointer at the form level. Existing schema errors may also carry the original display-oriented `path`.

### Locate a typo in a forecast request

Use the CLI to save a valid sample, validate it and inspect the forecast.

```sh
planfi ops example > forecast.json
planfi --json ops validate-forecast forecast.json
planfi --json ops forecast forecast.json
```

If an edit leaves malformed JSON, the error identifies the original file and position. For example, changing the opening stock amount from `"25000.00"` to `x25000.00` in the generated sample reports `source: "forecast.json"`, `line: 15`, and `column: 17` inside `error`. Restore `"25000.00"` and rerun the forecast. Net worth opens at $30,000.00 and closes at $36,187.26 after 12 months. Changing only `months` to `1` gives $30,506.00.

The same coordinates appear for `forecast-summary` and `validate-forecast`. With `planfi --json ops forecast - < forecast.json`, the source is `stdin`. Lines and columns start at one. Each Unicode code point and each tab counts as one column. The declaration from `planfi ops typescript forecast` exposes the source, line and column as optional fields on an error response. An unfinished document points to the position where input ended. Once the JSON parses, field errors use the existing `error.pointer` contract.


In Go use `pointer, ok := planning.InputPointer(err)`. The accessor supports wrapped errors. Use `errors.Is(err, planning.ErrInvalidInput)` to classify rejected inputs.

The optional `MonthBalance.RMD` (JSON `rmd`) carries exact USD fields when a household elects traditional account distributions. Read `rmd.gross` for the month’s required distribution before tax, `rmd.grossToday` for its first-projection-year purchasing power, and `rmd.accounts` for individual balances and draws in an account lifecycle forecast. [Distribution and tax ledger](invest.md#fund-retirement-spending-with-required-distributions) · [Contributions and voluntary withdrawals](invest.md#project-contributions-withdrawals-and-each-owners-first-rmd)

For a savings goal with a known bonus, add `"scheduledDeposits":[{"month":2,"amount":{"currency":"USD","amount":"300.00"}}]` to the investment-target example. At zero return, a $1,000 opening balance and $2,000 three-month target then require $233.34 per month. Months start at 1. Deposits occur after that month's growth, and amounts scheduled together are added. The monthly contribution in the result is additional to these one-time deposits.

For a purchasing-power goal, enter the cost in today's dollars in `targetBalance`, a nominal investment return in `annualReturn`, and the expected annual price change in `annualInflation`. The result's `targetAtHorizon` is the needed nominal balance, rounded to cents. For example, a $1,000 bill in two years at 10% annual inflation requires $1,210. The regular and scheduled deposits remain nominal. If using real returns and real contributions throughout, leave inflation at zero to keep the calculation in today's dollars.

Use `planfi ops NAME --help` or `planfi help ops NAME` to see what an operation does, its household access, and its schema command. Try `planfi help ops investment-target` for a runnable savings example.

All typed operations accept one request filename or `-` after the operation name. Omitting it reads piped stdin. For example, `planfi --json ops forecast plan.json` runs the forecast directly from a downloaded plan. `ops schema`, `ops example`, `ops examples` and `ops catalog` retain their own command-line arguments.

## Recording the version of a result

The module tag identifies the official engine release. In Go, import the module root as `engine "github.com/KameronKales/planfi-cli"` and record `engine.Version()` alongside an ordinary forecast you persist. For a CLI integration, obtain the same release with `planfi version`. For standalone forecasts, keep the request you supplied along with the version and any external inputs your application supplied. For a household forecast, the returned monthly rows contain balances only. A later read of the household can see different quotes or a different scenario. When you need a reproducible dated household review, use `planfi review -save -as-of YYYY-MM-DD` and its `-replay` command. That snapshot captures the review’s effective inputs and reference data. Keep the matching release and tax rules for replay. To verify the rows of a saved-scenario forecast, capture a forecast receipt in the calculation that returns those rows. See [review and replay](review.md) and [calculation compatibility](releases.md#calculation-compatibility).

A funded ordinary-income stream appears in `rows[m].RMD.IncomeTax` in Go and `result[m].rmd.incomeTax` in CLI JSON. The December row recognizes baseline federal liability. A saved receipt freezes the elected income basis, withholding, cash source and resulting tax ledger. [Funding example](invest.md#pay-federal-tax-on-the-households-other-income)

The optional `RMD.IncomeTax.SocialSecurity` / `rmd.incomeTax.socialSecurity` ledger splits gross benefit cash and withholding from the annual taxability estimate. A receipt freezes the claim schedule and both amounts. [Social Security tax example](invest.md#include-taxable-social-security-in-the-household-forecast)

## Keep a forecast receipt

For a Budget cash link, copy or unlink, supply the revision returned by `create-scenario`, `get-scenario` or a previous `use-budget-cash`. A competing write returns `revision_conflict`. Inspect the latest selection before retrying. The `status` action takes only the scenario and action.

Use `saved-forecast-receipt` when the app needs to reproduce the precise rows it stored. Receipt format 4 stores the effective plan under `effectivePlan` in the same format as the input to either forecast command, with linked Budget cash resolved for this projection. The receipt also contains the scenario revision, frozen UTC calculation time, engine and tax rules versions, normalized return history, held-share prices and sources, and imported rental observations. It contains private household data. Saving is the caller's choice.

For a saved scenario that should refresh from January Budget cash, select the month before capturing the receipt. Use the same household for both commands. In this example the scenario is named `default` and Budget already has an opening balance.

```sh
echo '{"scenario":"default"}' | planfi --json --db household.sqlite ops get-scenario |
  jq -e '.result | {scenario, revision, action:"link", month:"2024-01"}' |
  planfi --json --db household.sqlite ops use-budget-cash
```

In Go, both scenario constructors return the saved `ScenarioInfo`. When creating a new scenario, pass its revision directly to the first edit or Budget selection.

```go
created, err := h.CreateScenario(ctx, "january", plan)
if err != nil { return err }
selection, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
    Scenario: created.Scenario, Revision: created.Revision, Action: planning.LinkBudgetCash, Month: "2024-01",
})
if err != nil { return err }
if observation, known := selection.Observation.Value(); known {
    fmt.Println(observation.Kind, observation.AsOf, observation.Amount)
}
receipt, err := h.ForecastWithReceipt(ctx, created.Scenario, 12)
```

Choose `copy` for a one-time snapshot. A `link` refreshes on each forecast and preserves the stored independent assumption. Use `unlink` to resume the stored assumption or `status` to inspect the selection. Omit `month` for those two actions. For link or copy, a month can also be `opening`, `current` or `latest` (latest reconciled month, the default). A known observation supplies the selector, kind, as-of date and USD amount. An independent scenario without Budget evidence returns `{"status":"unknown"}`. Inspecting or unlinking an independent scenario works without setting up Budget.

**With `--json`, save the capture response’s `result` object.** It contains both the original rows and the inputs that replay needs. Replay reads that object on stdin and returns the verified rows in its own `result` array.

This shell example uses jq and the saved `default` scenario from above. Run it in a private working directory using a fresh receipt filename.

```sh
echo '{"scenario":"default","months":12}' |
  planfi --json --db household.sqlite ops saved-forecast-receipt |
  jq -e 'if .ok then .result else error(.error.message) end' > forecast-receipt.json

planfi --json ops replay-forecast < forecast-receipt.json |
  jq -e --slurpfile saved forecast-receipt.json 'if .ok then .result == $saved[0].rows else error(.error.message) end'
```

A successful comparison prints `true` for all 13 rows together. To capture without jq, omit `--json` from the capture command and redirect its stdout straight to the receipt file. Both capture forms yield the same receipt structure. [CLI capture and replay](integration.md#capture-and-replay-a-receipt)

Replay uses the captured inputs even after a quote, Budget balance or scenario changes. It checks the engine and rules versions and compares every monthly balance. The CLI accepts receipts up to 64 MiB. An application can also use `h.ForecastWithReceipt(ctx, id, months)`, serialize the returned `planning.ForecastReceipt`, and later call `planning.ReplayForecast(ctx, receipt)` without opening a store. The `integrityDigest` field binds the scenario label, revision, time, effective plan, market evidence and monthly rows using SHA-256. Replay checks this digest before recalculating. Whitespace and JSON object order may change.

For a trusted audit trail, record the digest separately at capture time in an access-controlled audit store. On replay, compare the receipt’s `integrityDigest` against that retained value, then call replay. In Go, compare `receipt.IntegrityDigest` with the saved string. From the CLI, read it with `jq -er .integrityDigest forecast-receipt.json`. A party able to replace the receipt can also recompute its digest. Applications that require proof of authorship must authenticate their retained digest or sign receipts with their own keys. Format 2 receipts require their original engine.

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

## Operation reference

Each row gives the top-level JSON fields and the corresponding Go call. Result type names refer to the `planning` package. Use `ops schema NAME` for nested fields and constraints. The table lists the operations in this build. Check `ops catalog` on the binary your app runs.

### Forecasts

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `assess-spending-paths` | `startingBalance`, `withdrawals`, `paths` (optional `annualFee`, `cashAnnualRealReturn`, `cashFraction`, `equityAllocation`) | `planning.AssessSpendingPaths(ctx, planning.PathSeverityRequest{…})` | `PathSeverityResult` including `months`, `pathCount`, `distinctReturnSequences` |
| `backtest` | `retirementBalance`, `annualSpending`, `currentAge` (optional `lifeExpectancy`, `equityAllocation`, `cashFraction`, `cashAnnualRealReturn`, `annualFee`, `history`) | `planning.Backtest(ctx, req)` | `BacktestSummary` with funded windows, failure rate and `hardestWindow` in typed USD |
| `calculate` | `calculator`, `input` | `planning.Calculate(ctx, req)` | `CalculateResult` with validated specialist `calculator` name and JSON `output` |
| `compare-529-funding` | `asOf`, `openingBalance`, `years` (optional `openingBasis`, `annualReturnBps`, `tuitionInflationBps`, `ordinaryFederalRateBps`, `rollover`, `requiredTreatments`) | `planning.Compare529Funding(ctx, req)` | `Education529ComparisonResult` with annual `rows`, leftover basis/earnings, `rollover`, `liquidation`, `issues`, and `exclusions` |
| `compare-plans` | `baseline`, `alternative` (optional `options`) | `planning.ComparePlansWithOptions(ctx, baseline, alternative, options)` | `DecisionComparison` with `baseline`, `alternative`, `alternativeMinusBaseline` |
| `compare-rmd-schedule` | `ownerBirthDate`, `firstCalendarYear`, `years`, `accounts` (optional `qcdElections`, `specialCircumstances`) | `planning.CompareRMDSchedule(ctx, req)` | `RMDScheduleResult` with `status`, `rows`, `totals` (`baseline`, `withQcd`), and `unsupportedElections` |
| `compare-roth-conversions` | `plan` or saved `scenario`, `sourceId`, `destinationId`, `month` (optional `amounts`, `requiredTaxTreatments`) | `planning.CompareRothConversions(ctx, req)` or `h.CompareRothConversions(ctx, req)` | `RothConversionComparisonResult` with `status`, `thresholds`, `candidates`, `issues`, and `exclusions` |
| `compare-social-security-claiming` | `spouses` (2 insured workers), optional `claimPairs`, `annualRealDiscountRate`, `specialCircumstances` | `planning.CompareSocialSecurityClaiming(ctx, req)` | `SocialSecurityClaimingResult` with `valuationMonth`, `pairs`, `bestPair`, and `forecastInputs` |
| `forecast` | Bare Plan (12 months), or `plan` and `months` | `planning.Forecast(ctx, plan, months)` | Monthly rows with `month`, `netWorth`, `liquidNetWorth`, `cash` |
| `forecast-summary` | Bare Plan (12 months), or `plan` and `months` | `planning.Forecast(ctx, plan, months)` then `planning.SummarizeForecast(rows)` | `ForecastSummary` with funding, liquidity and cash shortfalls |
| `investment-target` | `initialBalance`, `targetBalance`, `months`, `annualReturn` (optional `annualFee`, `annualInflation`, `scheduledDeposits`) | `planning.InvestmentTarget(ctx, planning.InvestmentTargetRequest{…})` | `InvestmentTargetResult` with `targetAtHorizon`, `monthlyContribution`, `projectedBalance` |
| `replay-forecast` | The complete `ForecastReceipt` object | `planning.ReplayForecast(ctx, receipt)` | Verified monthly rows, recalculated offline |
| `simulate-spending-paths` | `startingBalance`, `withdrawals`, `seed`, `pathCount` (optional `annualFee`, `blockMonths`, `cashAnnualRealReturn`, `cashFraction`, `equityAllocation`, `history`) | `planning.SimulateSpendingPaths(ctx, planning.SeededSpendingRequest{…})` | `SeededSpendingResult` including `algorithm`, `seed`, `blockMonths` |
| `validate-forecast` | Bare Plan (12 months), or `plan` and `months` | `json.Unmarshal(rawPlan, &plan)` then `planning.ForecastNotes(plan)` | `valid`, `months`, and an array of modeling `notes` |

### Scenarios and Reviews

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `archive-scenario` | `scenario`, `revision` | `h.ArchiveScenario(ctx, id, revision)` | `ScenarioInfo` with `scenario`, `name`, `revision`, `archived` |
| `compare-scenarios` | `baseline`, `alternative`, `months` | `h.CompareScenarios(ctx, baseline, alternative, months)` | `ForecastComparison` with `baseline`, `alternative`, `alternativeMinusBaseline` |
| `create-scenario` | `scenario`, `plan` | `info, err := h.CreateScenario(ctx, id, plan)` | `{"scenario":"…","revision":1}` on creation |
| `edit-scenario` | `scenario`, `revision`, `path`, `value` | `h.EditScenario(ctx, id, revision, path, value)` | `ScenarioInfo` with `scenario`, `name`, `revision`, `archived` |
| `extract-scenario` | `scenario` | `h.ExtractScenario(ctx, id)` | `Plan` |
| `fork-scenario` | `source`, `target`, `revision` | `h.ForkScenario(ctx, source, target, revision)` | `ScenarioInfo` with `scenario`, `name`, `revision`, `archived` |
| `get-scenario` | `scenario` | `h.GetScenario(ctx, id)` | `ScenarioRecord` with the saved plan, revision and selected cash source |
| `household-state` | `{}` | `h.StateSummary(ctx)` | Deterministic per-domain counts, content digests, and scenario/account revision maps |
| `list-scenarios` | Optional `includeArchived` | `h.ListScenarios(ctx, includeArchived)` | Array of `ScenarioInfo` values with `scenario`, `name`, `revision`, `archived` |
| `review` | `scenario`, `asOf` | `h.Review(ctx, scenario, asOf)` | `scenario`, `asOf`, `engineVersion`, `cashSource`, `netWorth`, `liquidNetWorth`, `cash`, `stocks`, `warnings` |
| `saved-forecast` | `scenario`, `months` | `h.Forecast(ctx, id, months)` | Monthly `MonthBalance` rows using saved quotes, history and any linked Budget cash |
| `saved-forecast-receipt` | `scenario`, `months` (optional `accountIds`, `brokerageAllocation`, `cardLiabilities`, `expectedRevisions`, `expectedSourceVersion`, `loanLiabilities`, `reimbursementClaims`) | `h.ForecastWithReceipt(ctx, id, months)` or `h.ForecastWithAccountsReceipt(ctx, planning.InventoryForecastRequest{…})` | `ForecastReceipt` with monthly rows, resolved inputs and source versions |
| `saved-forecast-summary` | `scenario`, `months` | `h.Forecast(ctx, id, months)` then `planning.SummarizeForecast(rows)` | `ForecastSummary` with funding, liquidity and cash shortfalls |
| `saved-spending-paths` | `scenario`, `months`, `seed`, `pathCount`, optional `monthlyWithdrawal`, `blockMonths`, `equityAllocation`, `cashFraction`, `cashAnnualRealReturn`, `annualFee` | `h.SimulateSpendingPaths(ctx, req)` | `SavedSpendingPathsResult` with resolved opening liquid net worth, cash source and seeded `SeededSpendingResult` |
| `use-budget-cash` | `scenario`, `action`, current `revision` for changes, optional `month` for cash selection | `h.UseBudgetCash(ctx, planning.BudgetCashRequest{…})` | Committed scenario revision, link state and dated Budget cash evidence in typed USD |

### Budget and Cash Calendar

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `bill-variance` | `month` (optional `asOf`) | `h.BillVariance(ctx, planning.BillVarianceRequest{…})` | `BillVarianceReport` comparing scheduled bills against matched bank postings |
| `budget-calendar` | `month`, `reserveFloor` (optional `throughMonth`) | `h.CashCalendar(ctx, planning.CashCalendarPeriod{…})` | Daily cash calendar including saved cards, transfers, overrides and reconciliations |
| `budget-month` | `month` | `h.MonthlyBudget(ctx, month)` | Calendar flows, opening, closing, closing source, covered interval and optional reconciliation |
| `budget-records` | `{}` | `h.BudgetRecords(ctx)` | Opening cash and schedules with their current write revisions |
| `compare-retirement-spending` | `scenario`, `months`, `cashFloor`, `annualSpending` (optional `observedBaseline`) | `h.CompareRetirementSpending(ctx, planning.SpendingChoicesRequest{…})` | `SpendingChoicesResult` including `retirementSpendingMonths`, `scenario`, `revision` |
| `delete-entry` | `id`, `revision` | `h.DeleteEntry(ctx, id, revision)` | Deleted entry’s `id` |
| `investable-surplus` | `date`, `throughDate`, `accountId`, `reserveFloor`, `shareBps` (optional `fundingSource`) | `h.InvestableSurplus(ctx, planning.InvestableSurplusRequest{…})` | `InvestableSurplusResult` including `status`, `date`, `throughDate` |
| `project-account-cash` | `month`, `accounts` (optional `throughMonth`, `transfers`) | `planning.ProjectAccountCash(ctx, planning.AccountCashRequest{…})` | Daily balances and reserve breaches by account plus combined cash. [Worked example](cash-calendar.md#will-the-account-paying-rent-have-enough-cash) |
| `project-cash-calendar` | `month`, `reserveFloor`, `entries` (optional `openingCash`, `throughMonth`) | `planning.ProjectCashCalendar(ctx, planning.CashCalendarRequest{…})` | Daily cash postings, balance evidence and reserve breaches without storage |
| `reconcile-month` | `month`, `actual` (optional `revision`) | `h.ReconcileMonth(ctx, month, actual, revision)` | `BudgetMonth` with the confirmed balance and reconciliation revision |
| `retirement-spending-baseline` | `firstMonth`, `lastMonth`, `destinations`, `categories` | `h.RetirementSpendingBaseline(ctx, planning.RetirementSpendingBaselineRequest{…})` | `RetirementSpendingBaselineResult` with `status`, `categories`, `months`, `observedNet` |
| `save-entry` | `entry` (optional `revision`) | `h.SaveEntry(ctx, entry, revision)` | Write revision |
| `set-bill-override` | `id`, `month`, `revision`, and either `amount` or `clear: true` | `h.SetBillOverride(ctx, planning.BillOverrideRequest{…})` | Write revision |
| `set-opening-cash` | `date`, `amount` (optional `revision`) | `h.SetOpeningCash(ctx, date, amount, revision)` | Write revision |

### Bank Statements and Reconciliation

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `attribute-bank-posting` | `destination`, `fitId`, `revision`, `allocations` | `h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{…})` | `AttributedBankPosting` including `destination`, `fitId`, `revision` |
| `bank-correction-history` | `destination`, `fitId` | `h.BankCorrectionHistory(ctx, planning.BankCorrectionHistoryRequest{…})` | Array of `BankCorrectionEvidence` values including `id`, `originalFitId`, `targetFitId` |
| `bank-reconciliations` | `destination` | `h.BankReconciliations(ctx, destination)` | Array of `BankReconciliation` values including `destination`, `date`, `bankClose` |
| `bank-register-changes` | `destination` (optional `cursor`) | `h.BankRegisterChanges(ctx, planning.BankRegisterChangesRequest{…})` | `BankRegisterChangesResult` with `cursor`, `upserts`, `removed` |
| `bank-transfers` | `{}` | `h.BankTransfers(ctx)` | Array of `BankTransfer` values with `id`, `status`, `from`, `to` |
| `export-bank-journal` | `destination`, `opening`, `through`, `bankClose` | `h.ExportBankJournal(ctx, planning.BankJournalRequest{…})` | `BankJournal` with `journal`, `closing`, `postingCount` |
| `finish-bank-reconciliation` | `destination`, `date` (optional `bankClose`, `clearedFitIds`, `opening`) | `h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{…})` | `BankReconciliation` including `destination`, `date`, `bankClose` |
| `import-bank-statement` | `bankId`, `accountId`, `destination`, `statement` (optional `allocations`, `confirmCorrections`, `csvMapping`, `csvReferences`, `csvSourceId`, `loanCorrections`, `matches`, `ruleSetRevision`, `transfers`) | `h.ImportBankStatement(ctx, planning.BankStatementRequest{…})` | `BankStatementResult` with `ruleSetRevision`, `destination`, `rows`, `ready` |
| `merchant-rules` | `{}` | `h.MerchantRules(ctx)` | Array of `MerchantRule` values with `id`, `payeeContains`, `category` |
| `preview-bank-reconciliation` | `destination`, `date` (optional `bankClose`, `clearedFitIds`, `opening`) | `h.PreviewBankReconciliation(ctx, planning.BankReconciliationRequest{…})` | `BankReconciliation` including `destination`, `date`, `bankClose` |
| `preview-bank-statement` | `bankId`, `accountId`, `destination`, `statement` (optional `allocations`, `confirmCorrections`, `csvMapping`, `csvReferences`, `csvSourceId`, `loanCorrections`, `matches`, `ruleSetRevision`, `transfers`) | `h.PreviewBankStatement(ctx, planning.BankStatementRequest{…})` | `BankStatementResult` with `ruleSetRevision`, `destination`, `rows`, `ready` |
| `delete-merchant-rule` | `id`, `revision` | `h.DeleteMerchantRule(ctx, id, revision)` | `DeletedRecord` with the removed rule `id` |
| `save-manual-posting` | `id`, `destination`, `date`, `payee`, `amount` (optional `category`, `allocations`, `revision`) | `h.SaveManualPosting(ctx, planning.ManualPostingRequest{…})` | `AttributedBankPosting` with `revision` and `allocations` |
| `void-manual-posting` | `id`, `destination`, `revision` | `h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{…})` | `DeletedRecord` with the voided posting `id` |
| `save-merchant-rule` | `id`, `payeeContains`, `category` (optional `destination`, `disabled`, `revision`) | `h.SaveMerchantRule(ctx, planning.MerchantRule{…})` | `MerchantRule` with `id`, `payeeContains`, `category` |

### Category Envelopes

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `category-envelopes` | `date` | `h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{…})` | `EnvelopeReport` including `cardPaymentReserve`, `date`, `cash` |
| `category-spending` | `month` | `h.CategorySpending(ctx, planning.CategorySpendingRequest{…})` | `CategorySpendingReport` including `month`, `categories`, `postings` |
| `category-spending-plan` | `month`, `category` | `h.CategorySpendingPlan(ctx, planning.CategorySpendingPlanRequest{…})` | `CategorySpendingPlanReport` including `month`, `category`, `target` |
| `move-category-funds` | `id`, `date`, `amount` (optional `from`, `to`) | `h.MoveCategoryFunds(ctx, planning.CategoryMove{…})` | `EnvelopeReport` including `cardPaymentReserve`, `date`, `cash` |
| `quote-envelope-priorities` | `date`, `targets` | `h.QuoteEnvelopePriorities(ctx, planning.EnvelopePrioritiesRequest{…})` | `EnvelopePrioritiesResult` including `date`, `items`, `totalRequired` |
| `quote-envelope-target` | `date`, `category`, `target`, `dueDate` | `h.QuoteEnvelopeTarget(ctx, planning.EnvelopeTargetRequest{…})` | `EnvelopeTargetQuote` including `date`, `category`, `target` |
| `delete-category-spending-target` | `month`, `category`, `revision` | `h.DeleteCategorySpendingTarget(ctx, planning.DeleteCategorySpendingTargetRequest{…})` | `CategorySpendingPlanReport` with the cleared target |
| `save-category-spending-target` | `month`, `category` (optional `clear`, `revision`, `target`) | `h.SaveCategorySpendingTarget(ctx, planning.SaveCategorySpendingTargetRequest{…})` | `CategorySpendingPlanReport` including `month`, `category`, `target` |

### Brokerage and Portfolio

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `currency-security-report` | `accountIds`, `from`, `through`, `completeRecords` (optional `currency`, `view`) | `h.CurrencySecurityReport(ctx, planning.CurrencySecurityReportRequest{…})` | `CurrencySecurityReportResult` including `from`, `through`, `currency` |
| `forecast-with-accounts` | `scenario`, `months` (optional `accountIds`, `brokerageAllocation`, `cardLiabilities`, `expectedRevisions`, `expectedSourceVersion`, `loanLiabilities`, `reimbursementClaims`) | `h.ForecastWithAccounts(ctx, planning.InventoryForecastRequest{…})` | `InventoryForecastResult` including `sourceVersion`, `scenario`, `scenarioRevision` |
| `get-investment-account` | `account` | `h.InvestmentAccount(ctx, account)` | `InvestmentAccountDetail` including `account`, `revision`, `itemizedValue` |
| `investment-valuations` | `account` | `h.InvestmentValuations(ctx, account)` | Array of `InvestmentAccountDetail` values including `account`, `revision`, `itemizedValue` |
| `list-investment-accounts` | Optional `asOf`, `institution`, `kind`, `owner`, `search` | `h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{…})` | `InvestmentInventory` with `accounts`, `byInstitution`, `knownBalanceTotal`, `unknownBalanceCount` |
| `portfolio-performance` | `accountIds`, `from`, `through` (optional `benchmark`, `securityAttribution`) | `h.PortfolioPerformance(ctx, planning.PortfolioPerformanceRequest{…})` | `PortfolioPerformanceResult` including `from`, `through`, `timing` |
| `post-brokerage-dividend` | `account`, `revision`, `dividend` | `h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{…})` | `InvestmentAccountDetail` including `account`, `revision`, `itemizedValue` |
| `post-brokerage-interest` | `account`, `revision`, `interest` | `h.PostBrokerageInterest(ctx, planning.PostBrokerageInterestRequest{…})` | `InvestmentAccountDetail` including `account`, `revision`, `itemizedValue` |
| `post-brokerage-split` | `account`, `revision`, `split` | `h.PostBrokerageSplit(ctx, planning.PostBrokerageSplitRequest{…})` | `InvestmentAccountDetail` including `account`, `revision`, `itemizedValue` |
| `post-brokerage-trade` | `account`, `revision`, `trade` | `h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{…})` | `InvestmentAccountDetail` including `account`, `revision`, `itemizedValue` |
| `rebalance-with-accounts` | `accountIds`, `targets`, `filingStatus`, `ordinaryTaxableIncome` (optional `expectedRevisions`, `magi`, `rebalanceBandPct`, `taxYear`) | `h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{…})` | `InventoryRebalanceResult` with `sources` |
| `archive-investment-account` | `id`, `revision` | `h.ArchiveInvestmentAccount(ctx, id, revision)` | `InvestmentAccountDetail` with `archived: true` and updated `revision` |
| `save-investment-account` | `account` (optional `nativeStatement`, `reconcileTrades`, `revision`) | `h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{…})` | `InvestmentAccountDetail` including `account`, `revision`, `itemizedValue` |
| `save-investment-flow` | `id`, `date`, `amount` (optional `fromAccount`, `kind`, `toAccount`) | `h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{…})` | `InvestmentFlow` with `id`, `date`, `amount` |
| `screen-tax-loss-harvesting` | `asOf` | `h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{…})` | `ScreenTaxLossHarvestingResult` with `valuationStatus`, `grossLoss`, `purchaseCoverage`, `candidates`, `issues` |
| `security-report` | `accountIds`, `from`, `through`, `completeRecords` (optional `view`) | `h.SecurityReport(ctx, planning.SecurityReportRequest{…})` | `SecurityReportResult` including `from`, `through`, `view` |
| `transfer-brokerage-lot` | `id`, `date`, `fromAccount`, `toAccount`, `fromRevision`, `toRevision`, `lotId`, `shares`, `price` | `h.TransferBrokerageLot(ctx, planning.BrokerageLotTransferRequest{…})` | `BrokerageLotTransferResult` with `fromAccount`, `toAccount`, `movement` |

### Quotes

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `list-quotes` | Optional `symbols` | `h.Quotes(ctx, symbols)` | Array of dated `QuoteObservation` values |
| `save-quotes` | `items` | `h.SaveQuotes(ctx, items)` | Normalized committed `QuoteObservation` items |

### Loans and Reimbursements

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `archive-lender-loan` | `id`, `revision` | `h.ArchiveLenderLoan(ctx, id, revision)` | `LenderLoan` with `archived: true` and updated `revision` |
| `compare-debt-payoff` | `asOf`, `extraMonthlyPayment`, `savedLoans` and/or `inlineLoans` | `h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{…})` / `planning.CompareDebtPayoff(ctx, q)` | `CompareDebtPayoffReport` comparing `baseline`, `avalanche` and `snowball` |
| `compare-mortgage-refinance` | `asOf`, `loanId` or `currentBalance`, `currentAnnualRate`, `currentRemainingMonths`, `newAnnualRate`, `newTermMonths`, `closingCostMode`, `closingCosts`, `horizonMonths` (optional `currentMonthlyPI`, `discountPoints`, `currentPMI`, `newPMI`, `specialCircumstances`) | `planning.CompareMortgageRefinance(ctx, req)` or `h.CompareMortgageRefinance(ctx, req)` | `MortgageRefinanceResult` with `status`, `recordedPrincipal`, `keep`, `refinance`, break-even/reversal months, and `atHorizon` / `atOldPayoff` / `atFullPayoff` |
| `loan-register` | `loanId`, `date` | `h.LoanRegister(ctx, planning.LoanRegisterRequest{…})` | `LoanRegisterReport` including `loan`, `date`, `payments` |
| `record-escrow-disbursement` | `loanId`, `id`, `date`, `category`, `amount` (optional `revision`) | `h.RecordEscrowDisbursement(ctx, planning.EscrowDisbursement{…})` | `EscrowDisbursement` including `loanId`, `id`, `date` |
| `record-loan-payment` | `loanId`, `principal`, `interest`, `destination`, `fitId`, `revision` (optional `escrow`) | `h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{…})` | `AttributedBankPosting` including `destination`, `fitId`, `revision` |
| `reimbursement-claims` | `date` (optional `claimIds`, `payer`) | `h.ReimbursementClaims(ctx, planning.ReimbursementClaimsRequest{…})` | `ReimbursementClaimsReport` with `date`, `claims`, `reviewedOutstanding` |
| `save-lender-loan` | `id`, `date`, `principal` (optional `openingEscrow`, `revision`) | `h.SaveLenderLoan(ctx, planning.LenderLoan{…})` | `LenderLoan` with `id`, `date`, `principal` |
| `save-reimbursement-claim` | `claim`, `revision` (optional `void`) | `h.SaveReimbursementClaim(ctx, planning.SaveReimbursementClaimRequest{…})` | `SavedReimbursementClaim` with `claim`, `revision` |

### Multi-Currency

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `household-currency-report` | `asOf` | `h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{…})` | `HouseholdCurrencyReport` including `asOf`, `currency`, `accounts` |
| `save-currency-budget-records` | Optional `accounts`, `postings`, `targets`, `unlinkBankTransfers` | `h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{…})` | `SaveCurrencyBudgetRecordsResult` with `saved`, `unchanged` |
| `save-exchange-rates` | `rates` | `h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{…})` | `SaveExchangeRatesResult` with `saved`, `unchanged` |
| `set-reporting-currency` | `currency` | `h.SetReportingCurrency(ctx, planning.ReportingCurrency{…})` | `ReportingCurrency` with `currency` |

Use `planning.Open(ctx, path)` to obtain `h` and call `h.Close()` when finished. Forecast horizons are 1–1440 months. Dates use YYYY-MM-DD, budget months use YYYY-MM, and review dates run through today. A review previews the scenario and identifies the source of its opening cash. Frozen reviews have separate save, show and replay commands. Invest uses its own cash assumption until the user chooses to copy or link Budget cash. [Review and replay](review.md)

### Reload a Budget edit

```sh
echo '{}' | planfi --json --db household.sqlite ops budget-records
```

The list covers scheduled income and expenses. Booked card statements use the separate Budget statement commands. Each item in `result.entries` contains `entry` and `revision` and can be edited and sent directly to `save-entry`. An empty household returns `"openingCash":{"status":"unknown"}`. Once recorded, the shape is `{"status":"known","value":{"date":"2024-02-01","amount":{"currency":"USD","amount":"0.00"},"revision":"…"}}`. In Go, `record, known := records.OpeningCash.Value()` distinguishes a missing observation from a recorded zero.

In a Go editor, use the revision from the user's original read. On conflict, reload the record, show the current values and let the user resolve their edits before saving again.

```go
func saveEdit(ctx context.Context, h *planning.Household, edited planning.EntryRecord) (string, *planning.BudgetRecords, error) {
    revision, err := h.SaveEntry(ctx, edited.Entry, edited.Revision)
    if !errors.Is(err, planning.ErrRevisionConflict) {
        return revision, nil, err
    }
    current, reloadErr := h.BudgetRecords(ctx)
    if reloadErr != nil {
        return "", nil, reloadErr
    }
    return "", &current, err
}
```

On success, retain the new revision for the next edit. On conflict, the caller receives both the error and the current records. Other storage failures reach the caller directly.

## Simulate retirement spending

Use `planfi --json ops simulate-spending-paths examples/retirement-sampling-months.json` to sample joint stock/bond observations and see the unpaid spending for each path. The [sampling guide](retirement-sampling.md) covers monthly draws, moving blocks, data provenance and the Go entry point.

## Generate TypeScript operation declarations

Run `planfi ops typescript NAME` to export the request, result and JSON response types from the development CLI. See the [operation declarations guide](operation-typescript.md) for a direct CLI walkthrough.

## Generate Python operation declarations

Run `planfi ops python NAME` to emit dependency-free Python 3.11+ `TypedDict` declarations for `Request`, `Result`, and `Response` directly from the installed CLI without opening a household database:

```sh
planfi ops python set-opening-cash > set_opening_cash.py
```

The emitted `USD` and `CurrencyAmount` types match the bundled thin client in [sdk/python/planfi_client.py](../sdk/python/planfi_client.py). Use `planfi --json ops python NAME` to wrap the generated source text in the standard `apiVersion: 1` envelope.

## Investment target

Use `planning.InvestmentTarget(ctx, planning.InvestmentTargetRequest{...})` or `planfi --json ops investment-target` to solve for a constant monthly investment. Both return `monthlyContribution` and `projectedBalance` in USD. The operation runs offline and requires no household. Inspect its contract with `planfi --json ops schema investment-target`.

| Input | Meaning |
| --- | --- |
| `initialBalance`, `targetBalance` | Nonnegative USD amounts in the same dollar basis. |
| `months` | Number of month-end deposits, from 1 through 1,440. |
| `annualReturn` | Constant effective gross return from −1 to 1. Enter 0.05 for 5%. |
| `annualFee` | Optional effective annual fraction of assets charged, from 0 to 1. Defaults to zero. |

Each month the account compounds by the monthly equivalents of the gross return and fee retention, then receives the contribution. The solver finds the smallest whole-cent deposit that reaches the target when the final balance rounds to cents. An opening balance that reaches the target on its own requires $0.00 per month. The calculation assumes steady returns and excludes taxes, withdrawals and contribution limits. [Runnable three-month example](invest.md#how-much-should-i-invest-each-month)

## Household reporting currency

Value cash, recorded liabilities and investments at closing rates, and compare native category budgets with spending converted on the posting date. [Household currency guide](household-currency.md)

For translated security gains, inspect `planfi ops schema currency-security-report`. The [dated security report](security-report-currency.md) works through the Go library, JSON CLI and private offline HTML.

## Model a losing stock year

```sh
planfi ops example one-year-stock-loss | planfi --json ops forecast
```

The shared plan accepts an effective annual stock return from −100% to +100% inclusive. Set `stocks.annualAppreciationRate` to `-0.20` in JSON or `plan.Stocks.AnnualAppreciationRate = -0.20` in Go. With no deposits, $25,000 in stocks ends twelve months at $20,000. The sample has another $5,000 in cash, so closing net worth is $25,000. The rate applies to every projected year. Both forecast commands return `invalid_input` with the field path and accepted range when a return is out of bounds.

## Read outstanding debt

`result[month].debtBalance` (Go `MonthBalance.DebtBalance`) is total modeled debt, including outstanding property mortgages and unpaid move tax. The detailed report’s `_num.debtBalance` excludes the mortgages already reflected in property equity. Adding the typed total to the property mortgage balances would count mortgages twice.

Use `purchaseLoans` (Go `MonthBalance.PurchaseLoans`) to follow a financed purchase by its plan goal ID. A car appears when the purchase closes. It remains with a zero balance after payoff. Before closing, or if there are no financed purchases, the list is empty. Each entry contains `goalId`, `name`, and a typed USD `balance`.

```go
for _, loan := range rows[13].PurchaseLoans {
    if loan.GoalID == "car" {
        fmt.Println(loan.Balance.String()) // 7866.67 in retire-and-buy
    }
}
```

## Refresh a bank register

Use `bank-register-changes` on the development CLI to read a snapshot or refresh a cached destination from its previous cursor. The [register changes guide](bank-register-changes.md) explains how to apply upserts and removals.

## Translate a native-currency statement

Use `ops save-investment-account` with the top-level `nativeStatement` described in the [investment guide](invest.md#show-a-foreign-statement-in-usd). Its original amount, currency and quote are returned alongside `account.balance` by the save, account lookup and valuation history operations. `ops list-investment-accounts` accepts an optional inclusive `asOf` date. Go callers can use `NativeStatementBalance.ValueUSD(asOf)` directly, or supply the same evidence to `Household.SaveInvestmentAccount` and read as-of totals with `Household.InvestmentAccounts`. For an unquoted nonzero amount, check the boolean returned by `Balance.Value()` before using its USD value. [Runnable JSON input](../examples/native-currency-statement.json)

## Add a pension, debt or home to a typed forecast

A pension under `guaranteedIncome` supplies a monthly benefit, starting age and annual cost-of-living adjustment. Each item in `debts` supplies a balance, rate and monthly minimum payment. Each home under `realEstate` has its own value and mortgage. The same file works for both forecast reports. [Complete pension, debt and mortgage example](../examples/advanced-plan.json)

```sh
planfi ops example mortgage-and-pension > home.json
planfi --json ops forecast < home.json
planfi invest forecast home.json
```

For a pension or annuity paid to one household member, set `guaranteedIncome.earnerIndex` to that member’s zero-based position in `earners`. Payments start at the recipient’s specified start age and COLAs accrue on payment anniversaries. For example, a 64-year-old with a $500.25 monthly pension starting at 65 first receives it in month 13, even if the other member is already 70. Omitting the index uses the household age.

For a joint-and-survivor pension already in payment, set `guaranteedIncome.survivorEarnerIndex` to the beneficiary and `survivorPct` to the elected fraction (0 to 1). A $500 monthly pension with a 50% election pays $250 per month after the owner’s death while the beneficiary lives. COLAs continue on the original schedule. A linked single-life payment stops at the owner’s death. Model pre-commencement death benefits and annuity guarantees separately according to the contract.

For existing debts and an owner-occupied mortgage, include the scheduled payments in retirement spending and use contributions after required payments during working years. In the example, $1,000 monthly spending includes $100 principal on each of two zero-interest loans. A $500.25 pension reduces the brokerage draw to $499.75. Debt drops by $200, so net worth moves from $201,800.00 to $201,500.25. The financed vehicle in the [worked cases](financial-cases.md) uses a separate purchase schedule and charges its installment to cash.

For a future purchase under `realEstate`, PlanFi pays the difference between the purchase price and the new mortgage from household cash in the closing month. A $200,000 purchase with a $150,000 mortgage uses $50,000 of cash and leaves net worth unchanged at closing. An existing home enters at its opening equity. Supply any outside funds as a dated cash inflow. When a closing lacks cash, the forecast returns `invalid_input` with the property index, month, required equity and cash available. Unfunded net rental expenses and underwater sale proceeds also require household cash.

Within retirement spending, PlanFi allocates funded dollars to owner-occupied mortgage installments in property order. The working share of an installment is paid from earnings before contributions. Remaining cash can cover an installment or catch up on past-due payments. Payments cover outstanding interest first. Unpaid principal continues to accrue interest at the loan rate. The amount past due appears in `mortgageArrears` and is included in `debtBalance`. For a $12,000 zero-interest mortgage with $100 due monthly, a year with no payment leaves $12,000 owed, including $1,200 past due. This model excludes lender fees, foreclosure and loan modifications.

## Manage saved alternatives

Use `ops list-scenarios` to discover scenario IDs and revisions. Fetch a plan, fork an alternative, edit one assumption, compare the results and archive the alternative using either Go or JSON. The offline walkthrough is available with `planfi guide scenario-workflow`. [Saved scenario workflow](scenario-workflow.md)

## Retirement decisions and scenario editing

`ops compare-plans` accepts `options.householdHistory: true` to add `householdHistorical` to each retirement decision and `householdHistoricalFundingPercentagePoints` to the difference for comparable horizons. Omit `options.market` for the bundled series, or supply consecutive real monthly equity returns, optional matching bond returns, and the first month of each twelve-month block in `yearlyDates`. The Go entry point is `planning.ComparePlansWithOptions(ctx, baseline, alternative, options)`. See the [worked Social Security bridge](invest.md#replay-dated-retirement-withdrawals).

The `loanArrears` object in `forecast-summary` and each `compare-plans` scenario reports the first past-due month, peak past-due USD balance and closing past-due USD balance. A later cure preserves the first month and peak. See [how loan arrears relate to spending coverage](spending-funding.md#read-loan-arrears-alongside-spending-coverage).

Read `retirementSpending` and `workingCareSpending` on each forecast row or request `ops forecast-summary` for totals and the first missed month in each category. Use `ops compare-plans` for a full decision report on two supplied plans. Use `ops compare-scenarios` to compare saved assumptions and current household data over the same horizon. [Monthly spending and decision contracts](spending-funding.md) · [Saved scenario lifecycle](scenario-workflow.md) · [Staggered retirement after a 20% loss](staggered-retirement.md)

## Import a local bank statement

Use a development CLI with `ops preview-bank-statement REQUEST.json`, then `ops import-bank-statement REQUEST.json` on the same household. Go callers use `Household.PreviewBankStatement` and `Household.ImportBankStatement`. Both take `BankStatementRequest`. The executable sample is [bank-statement.json](../examples/bank-statement.json).

Set `bankId` and `accountId` to the identifiers in the file, choose a stable household `destination`, and put the local statement text in `statement`. One bank/account pair maps to one destination. The input subset is a single USD checking or savings statement in UTF-8 or ASCII, OFX 1.x SGML or OFX 2.x XML, including QFX files with that structure. The importer accepts posted positive CREDIT and negative DEBIT rows with FITID, payee, bank-local date and whole cents. Posted XFER rows require an explicit owned-account transfer selection. For a credit-card statement, follow the [card register guide](card-register.md). Review unposted transactions separately and confirm bank-supplied corrections before applying them.

Preview shows each signed amount, FITID, and status. A single household schedule occurrence with the same payee (case-insensitive), local date, direction and cents matches automatically. With multiple candidates, supply a `matches` object keyed by FITID and choose a schedule ID or `"separate"`. Saved schedules are household-wide. Inspect proposed matches when multiple accounts pay the same vendor. Matched observations replace that occurrence in Budget and linked Invest cash. An import with any unresolved conflict commits zero changes. An unchanged FITID on the same bank account is a duplicate, including in overlapping statements. Changed details require review.

The invented statement reports January 31 bank cash of $1,124.50. Set January 1 opening cash to $1,000, import once, then read `ops budget-month` for January 2024. With no other cash flows it closes at $1,124.50. A statement close belongs to its bank account. It appears in the preview as evidence and never overwrites aggregate household cash.

### Map a bank CSV to posted transactions

Go callers supply `BankStatementRequest.CSVMapping` (a `*planning.BankCSVMapping`) and the UTF-8 CSV text in `Statement`. CLI callers supply `csvMapping` and `statement` in the same JSON request. Use `ops schema preview-bank-statement` for the field names. Omit the mapping for OFX/QFX. Map one USD deposit account or credit card per file. Use the same `bankId`, `accountId` and `destination` across all exports for that account.

Supply `currency: USD`, an explicit `dateFormat` (`YYYY-MM-DD`, `MM/DD/YYYY` or `DD/MM/YYYY`), and the exact `dateColumn` and `payeeColumn` names. Map the bank’s transaction ID with `referenceColumn` when available. Supply `amountColumn` for signed dollars, or both `debitColumn` and `creditColumn` with a positive amount on exactly one side and blank or zero on the other. Use comma-delimited headers and records with standard CSV quoting. Dollar values support up to two decimal places. Header names must be unique, and each mapping must refer to a different header. Errors identify the source line for malformed records; the whole file must pass before any postings are committed.

To load a real export from disk without retyping its contents, copy the example request to `my-mapping.json` and edit the account and column names. With `jq` installed, build one request for both preview and apply. The CSV stays on your machine.

```sh
jq --rawfile rows ./checking.csv '.statement = $rows' my-mapping.json > mapped-statement.json
planfi --db family.sqlite --json ops preview-bank-statement mapped-statement.json
```

On an issuer export set `csvMapping.accountType` to `"credit-card"`. Omitted or `"deposit"` selects a deposit account. Charges are negative and card refunds or payments are positive. Read the [credit-card CSV example and reconciliation steps](card-register.md) before importing a card into a new destination.

Each source transaction needs a stable reference. A CSV reference equal to a bank FITID for the same account and matching transaction details identifies the same posting in either format. Two purchases with identical dates, names and amounts can be different transactions. If the bank supplies no IDs, preview the original export using the explicit review workflow below. Changed details with a saved ID appear as a conflict, and duplicate references within one CSV need review. CSV files carry posted transactions only. For a bank correction use the correction workflow. Supply the bank’s observed end balance in `bankClose` when reconciling.

#### Import an original CSV without transaction IDs

Set `csvMapping.referencePolicy` to `"review_missing"`. Omit `referenceColumn` when the entire export lacks IDs, or map it when only some rows lack them. Preview the exact file through `ops preview-bank-statement` or Go’s `Household.PreviewBankStatement`. An unresolved row returns `status: "needs-reference"`. Its `referenceReview.candidateFitIds` lists active same-account postings with the exact local date, payee and signed amount. Two identical purchases can be real. Check receipts or the statement to decide what each row represents. An unresolved row keeps the entire import in preview.

Send the original request to `ops import-bank-statement` / `Household.ImportBankStatement` with one entry in `csvReferences` per unresolved row. Use its returned `rowToken` as the map key. Supply `{"action":"match","fitId":"SELECTED-ID","candidateVersion":"FROM-PREVIEW"}` to link an exact candidate, or `{"action":"new","fitId":"MY-RECEIPT-ID","candidateVersion":"FROM-PREVIEW"}` for a separate purchase. Attach any required transfer or allocation selections using that row's FITID. Keep uncertain rows unresolved. PlanFi applies all decisions in one transaction. A stale candidate list, changed mapping, or edited/reordered file requires a new preview. Repeating a previously approved file reuses its saved references. If two distinct deliveries have byte-identical contents, set a different `csvSourceId` for each and keep that value across retries.

If a later OFX/QFX or CSV supplies a previously unseen issuer ID matching a user-named transaction, preview lists the eligible local IDs. Use `match` and the recognized local ID, or `new` with the **issuer ID** to confirm a separate posting. When the issuer ID itself already names a local posting, preview sets `requiresNewFitId: true`. Select an exact candidate to corroborate it, or choose `new` with an unused household FITID to record a separate purchase. The issuer ID then points to the chosen posting in later imports and corrections. Each linked posting has one issuer identity. If a bank correction arrives before the target has a confirmed issuer identity, preview and resolve the bank’s original identified transaction first. A linked bank correction retains the ordinary confirmation and audit workflow; inspect the canonical local FITID in its evidence. A transfer tagged XFER can replay a debit/credit CSV transfer only with its confirmed transfer ID, counterparty and card-payment role.

Run this offline example using original downloads and a development binary:

```sh
./planfi guide example reviewed-csv
```

All four households record the first two $10 purchases and one $4 refund on $1,000 cash. A linked later issuer ID leaves three entries and $984. A confirmed third purchase leaves four entries and $974.


Start with a fresh database and set January 1, 2026 opening cash to $1,000. Preview and apply the [first export](../examples/bank-csv-first.json), then apply the [overlapping export](../examples/bank-csv-next.json) twice. The first export contains a $200 deposit and a quoted $75.50 purchase at “Market, Inc.”. The second repeats that purchase and adds a $10 refund. January closes at $1,124.50, then $1,134.50, then $1,134.50. The preview of a valid CSV includes the first physical line of each transaction in `rows[].csvLine`.

```sh
planfi --db csv-example.sqlite --json ops preview-bank-statement examples/bank-csv-first.json
planfi --db csv-example.sqlite --json ops import-bank-statement examples/bank-csv-first.json
planfi --db csv-example.sqlite --json ops import-bank-statement examples/bank-csv-next.json
```

### Match a transfer between two owned accounts

For each bank FITID, set `transfers[FITID]` to an object with the same household transfer `id` on both statements and the other account's `counterparty` destination. Use this for XFER rows and for posted CREDIT/DEBIT rows you have confirmed are owned-account transfers. Preview both files. An unmapped XFER, a second leg with a different amount, or contradictory accounts requires a decision. An unclassified debit or credit matching a pending transfer lists candidate IDs. Select the transfer or explicitly mark an unrelated cash flow with `matches[FITID]="separate"`. If an ordinary bank row posted before the household identified its transfer, resubmit the identical unmatched row with the confirmed transfer selection. The importer revises the existing record and retains its audit history. A failed import commits no changes. When several transfers have the same amount, give each actual transfer its own ID.

Use a fresh household with February 1 opening cash of $1,250 across checking and savings. Download the [checking request](../examples/owned-transfer-checking.json) and the [savings request](../examples/owned-transfer-savings.json). Run each through `ops preview-bank-statement` and `ops import-bank-statement` in either order. Read the evidence any time:

```sh
printf '{}' | planfi --db example.sqlite --json ops bank-transfers
```

The first posted leg is pending until its reciprocal bank observation arrives. The paired report shows checking down $300 to its observed $700 close and savings up $300 to $550. Each optional statement close is dated and comes from the file that supplied that leg. The calendar shows the signed account changes on February 6 and 8. The household owns the funds in transit, so its aggregate cash and linked Invest opening cash stay $1,250 and consumption is zero. This household total does not establish either bank's available-to-spend balance while funds are in transit.

## Investment account inventory

Open a household with `planning.Open` or `planning.WithStore`. Use the same request data and USD amounts with the typed CLI operations. The [account walkthrough](invest.md#where-are-our-investment-accounts-held) includes a balance-only entry, optional holdings, a revision-checked edit, and an explicit forecast selection.

| Operation | Go method on Household | Input |
| --- | --- | --- |
| `save-investment-account` | `SaveInvestmentAccount(ctx, q)` | `SaveInvestmentAccountRequest{Account: account, Revision: revision}`; omit revision to create. |
| `list-investment-accounts` | `InvestmentAccounts(ctx, filter)` | `{}` or `owner`, `institution`, `kind`, `search`. |
| `get-investment-account` | `InvestmentAccount(ctx, idOrName)` | `{"account":"finch-former"}`. |
| `forecast-with-accounts` | `ForecastWithAccounts(ctx, q)` | `{"scenario":"baseline","accountIds":["joint-main","second"],"months":1}`. |

Get the packaged [account request](../examples/investment-account.json) using `planfi invest accounts example`. In Go, `planning.KnownBalance(planning.USDFromCents(0))` records an observed zero. A zero-value `planning.Balance` records an unknown amount. In a list result, `knownBalanceTotal` sums recorded balances and `unknownBalanceCount` reports missing amounts. Each itemized account has `itemizedValue` and `unitemizedBalance`; an unknown balance yields an unknown difference.

The development `forecast-with-accounts` operation accepts an optional `expectedRevisions` map from selected inventory ID to required revision. It can supply known prior-December balances for distinct modeled workplace plans and HSAs. The public Go call is `Household.ForecastWithAccounts`. The [account guide](invest.md#project-workplace-accounts-and-medical-savings) includes a complete plan, mapping and expected results.

`Household.RebalanceWithAccounts(ctx, request)` and `ops rebalance-with-accounts` preview trades from the same snapshot of selected inventory accounts. Read `sources`, followed by `proposal.allocation` and `proposal.trades`. An incomplete position breakdown returns `missing` and omits the proposal. [Runnable example and account fields](accounts.md#rebalance-the-accounts-on-your-statements).


### Capture selected accounts and Budget cash together

Call `ops forecast-with-accounts` with `scenario`, `months`, and `accountIds`. With a linked or copied Budget observation, `budgetCashSource` identifies the selector, kind, date, USD amount and revision. Its revision fingerprints the observed date, selector, kind and amount. The fingerprint changes when the observation changes. The per-account `sources` array records statement dates, amounts and saved inventory revisions. An independent cash assumption has no Budget source. A known zero retains its amount and source.

A projected or reconciled cash close must share the statement closing date. An opening observation precedes that day's transactions and aligns with the previous day's closing statement. An incompatible pair returns `invalid_input` pointing to the selected account, with both dates in the message.

For a portable result, pass the same request to `ops saved-forecast-receipt`. Its format-5 receipt includes `accountSources` and, when applicable, `budgetCashSource`, alongside the effective opening plan and monthly rows. Save the result object. Pass it to `ops replay-forecast` to reproduce each row offline. Receipts without a selection continue to use format 4. Go applications use `Household.ForecastWithAccountsReceipt(ctx, q)` with the same `planning.InventoryForecastRequest` as `ForecastWithAccounts`.

Run `./planfi guide example dated-household` with a development build whose `ops schema saved-forecast-receipt` includes `accountIds`. The February check counts a $500 transfer once. After a revised $800 brokerage valuation, the example captures $1,300, edits both cash and brokerage and verifies all 13 original rows. [CLI walkthrough](walkthroughs/dated-household.md)

Call `Household.InvestmentValuations(ctx, id)` or `ops investment-valuations` for every retained statement revision. `Household.SaveInvestmentFlow` / `ops save-investment-flow` takes a stable ID, date, positive USD amount and source and/or destination account ID. For example, record `{"id":"feb-deposit","date":"2026-02-01","toAccount":"birch","amount":{"currency":"USD","amount":"500.00"}}`. `Household.PortfolioPerformance` / `ops portfolio-performance` takes `accountIds`, `from` and `through`. Its account and household reports include USD gain, cumulative `timeWeightedReturn` and annualized ACT/365 `annualizedMoneyWeightedReturn`. Each rate has a separate reason field when unavailable (`unavailable` and `moneyWeightedUnavailable`, respectively). See the [worked example and flow conventions](invest.md#how-much-of-my-balance-growth-came-from-investing).

The named IRA example uses `planfi ops forecast < examples/withdrawal-order.json`. Inspect each month’s `rmd.orderedDraws` and `retirementSpending.unmet`; saved household forecasts and offline receipts preserve the same account order and posted cash.

## Split a bank purchase or record a refund

In a development build, download [the invented split/refund request](../examples/split-refund.json). On a fresh household with $1,000 of opening cash on January 1, 2024, it imports $200 of wages, one $75.50 purchase and a $10 food refund. The statement closes at $1,134.50. Grouping the purchase by purpose leaves $40 net food and $25.50 household spending.

```sh
planfi --db family.sqlite ops preview-bank-statement split-refund.json
planfi --db family.sqlite ops import-bank-statement split-refund.json
printf '%s\n' '{"month":"2024-01"}' | planfi --db family.sqlite ops category-spending
```

In a statement request, `allocations` maps a bank FITID to an array of positive USD amounts and distinct lowercase category IDs. The amounts must sum to the absolute bank amount. Allocating a credit designates a refund. Ordinary unallocated credits continue to represent income. Owned-account transfers cannot carry spending splits. A debit matched to a scheduled bill inherits its category until you explicitly split it.

[Reusable merchant rules](merchant-rules.md) can allocate new purchases during statement preview and import. Use `save-merchant-rule` to create, edit or disable and `merchant-rules` to inspect the rule revisions.

`category-spending` shows gross purchases, gross refunds, net spending and the underlying signed bank observations. Purchases without a category appear in the empty-category bucket. A later-month refund reduces spending in its posting month, including to a negative net. Use `attribute-bank-posting` with `destination`, `fitId`, the current posting `revision` and a new `allocations` array to replace a split. An empty array clears the explicit allocation. Reading the original unannotated statement again retains saved edits. One bank observation remains one cash movement throughout.

Go applications call `Household.PreviewBankStatement`, `ImportBankStatement`, `CategorySpending` and `AttributeBankPosting` against the same household.

## Give existing cash a purpose

Use a development build and a household with an opening Budget balance. `ops move-category-funds` changes what existing cash is reserved for. Use a unique move ID and a date. Omit `from` to assign unassigned cash, omit `to` to release funds, or name both endpoints to move money between categories. Read the result at any date with `ops category-envelopes`. Go applications use `Household.MoveCategoryFunds` and `Household.CategoryEnvelopes`.

```sh
echo '{"date":"2024-01-01","amount":{"currency":"USD","amount":"1000.00"}}' | planfi --db purposes.sqlite ops set-opening-cash
echo '{"id":"repairs","date":"2024-01-01","to":"car","amount":{"currency":"USD","amount":"300.00"}}' | planfi --db purposes.sqlite ops move-category-funds
echo '{"id":"food","date":"2024-01-01","to":"groceries","amount":{"currency":"USD","amount":"200.00"}}' | planfi --db purposes.sqlite ops move-category-funds
echo '{"date":"2024-01-31"}' | planfi --db purposes.sqlite ops category-envelopes
```

The [full example](../examples/category-envelopes.json) also imports a $150 grocery debit. January closes at $850, with $300 for car repairs, $50 for groceries and $500 unassigned. On February 1 a $25 move from car to groceries leaves $275, $75 and $500. Repeating the same move ID and details has no further effect.

Envelope reports use closing cash from the household Budget calendar, starting at its opening observation and including that day's postings before assignments. Income becomes available on its posting date. Explicit bank allocations, matched bill categories and categorized scheduled expenses affect the named purpose. Uncategorized purchases reduce unassigned cash. Owned-account transfers preserve the household total. Positive balances and deficits both carry forward. A later refund replenishes its category on its posting date. A category can show a deficit after overspending. `availableToAssign` protects cash already promised to positive categories, so new assignments cannot spend the missing money again. You can move unassigned money to cover the deficit. Calendar closes and linked Invest forecasts use the original household cash.

### Credit-card statement register

The development build accepts an owned USD card in the existing statement and reconciliation operations, including native posted OFX interest (INT), fees (FEE) and service charges (SRVCHG) with negative amounts. Use explicit `cardPayment` transfer selections on both sides. With dated Budget cash, `forecast-with-accounts` and `saved-forecast-receipt` accept `cardLiabilities` alongside investment account IDs. Each selection supplies the card destination and reconciled statement date. [Inputs and worked examples](card-register.md)

## Accept a combined forecast after reviewing its sources

The development `forecast-with-accounts` operation returns `sourceVersion`. To capture what a customer just reviewed, pass that object unchanged as `expectedSourceVersion` on the same `forecast-with-accounts` or `saved-forecast-receipt` request. The engine checks the scenario, effective Budget cash and selected statement revisions and contents in one household read transaction. Go callers use `InventoryForecastRequest.ExpectedSourceVersion = &preview.SourceVersion`. A stale preview returns `revision_conflict` (`planning.ErrRevisionConflict` in Go). Recalculate without the precondition, display the new result, and ask the customer to accept it before trying again.

A projected monthly cash close is identified by the effective observation, including its selector, date, source kind and amount. Edits that leave that observation unchanged and changes to unselected statements keep the version usable. Changing a selected card’s reconciled entries, amount or date also invalidates the reviewed sources. A newly discovered posting can make a prior card close ineligible for a fresh capture. A new revision of the selected scenario or a selected investment statement requires a fresh review, even when the amount stays the same. Reordering the selected investment accounts preserves the version. Keep the customer's horizon and other request options with the preview. The version covers these household sources. To reproduce all original inputs, market observations and monthly rows return the saved receipt to `replay-forecast`.

Run `./planfi guide example accept-forecast` from the source checkout or full archive. The example opens with $1,349.50 in cash and $651 in two brokerage accounts. A $40 expense increase requires the app to refresh before accepting $1,960.50. The original $2,000.50 projection still replays. [Runnable consumer](walkthroughs/accept-forecast.md)

### Carry recurring Budget bills into retirement

With a development build, run `./planfi guide example linked-budget-expenses`. The sample setup creates a temporary household with $12,000 at the January close. Three monthly $100 bills leave $11,700 in April. Changing the bill to $150 lowers the April close to $11,550. The earlier receipt still replays the $11,700 result.

Set `budgetExpenseLinks` on an Invest plan when creating or editing the saved scenario. In Go, set `planning.Plan.BudgetExpenseLinks` and call `Household.Forecast` or `Household.ForecastWithAccounts`. Forecast month one is the named calendar month. A linked Budget close or selected brokerage statement must end immediately before it. A Budget opening must fall on its first day. For calendar-year retirement tax models, use January of their first modeled year.

```json
{"firstMonth":"2026-02","entries":[{"entryId":"dues","fromDate":"2026-02-01","throughDate":"2026-04-30"}]}
```

Choose existing recurring expenses by ID and inclusive posting dates. Selected amounts add to `desiredAnnualSpend` in their actual months. Enter only other spending in that manual amount. The forecast uses its usual retired spending share, portfolio draw policy and available recurring income. Working household members continue to use contributions after expenses. The annual spending indicator includes bills in the next twelve months from each row. Amounts follow the Budget schedule and any monthly overrides, including a zero-dollar override. Card-funded bills use the charge date for retirement spending. A matched bank debit replaces its scheduled occurrence. Card settlements, unmatched transactions and transfers do not add another bill. Overlapping selections for one ID are rejected.

Run `ops forecast-with-accounts` with `{"scenario":"with-dues","months":3}` to see each contributing bill, source revision, dates and amounts in `budgetExpenseSchedule`. With live bills selected, account IDs are optional. Submit the returned `sourceVersion` as `expectedSourceVersion` on `saved-forecast-receipt` to detect changes before accepting the forecast. Missing or deleted sources require fixing the link. Receipts, extracted plans and forks freeze the resolved schedule. Use a saved household to calculate live links.

`Household.PostBrokerageTrade` and `ops post-brokerage-trade` accept a `PostBrokerageTradeRequest` with account ID, observed revision, and a dated settled fill. The resulting `InvestmentAccountDetail` includes updated cash and holdings and an `execution` with the original terms, signed cash change, allocated sale basis and realized gain. Trade IDs are scoped to an account. Retried identical trades return their original detail. Pass `reconcileTrades: true` to `SaveInvestmentAccount` to compare an observed statement with the executed positions. See the [worked brokerage trade example](invest.md#record-an-executed-trade).

### Lender payments and outstanding principal

Use `save-lender-loan`, `record-loan-payment` and `loan-register` to track principal and interest against an imported bank payment. Select `loanLiabilities` when forecasting a modeled debt from a dated Budget close. [Loan register and worked example](lender-loans.md)

Mortgage payments can include restricted escrow. Use `record-escrow-disbursement` when the servicer pays a bill from that balance. [Dated escrow and linked net worth](lender-loans.md#when-the-servicer-collects-escrow)

Use `compare-debt-payoff` to compare minimums-only baseline, avalanche, and snowball payoff schedules across saved lender loans at `asOf` and/or inline loans, with deterministic tie-breakers, per-loan payoff milestones, and explicit `insufficient_payment` / `horizon_exceeded` states. Inline-only calls work without `--db`. [Debt payoff strategy comparison](lender-loans.md#compare-payoff-strategies-across-loans)

### Compare a mortgage refinance

Run `planfi ops sample compare-mortgage-refinance | planfi --json ops compare-mortgage-refinance` for a standalone inline comparison (without opening a household store), or replace `currentBalance` with `loanId` and pass `--db` to read a saved active lender loan's remaining principal through `asOf` in one `View` transaction. In Go, call `planning.CompareMortgageRefinance(ctx, req)` for inline requests or `(*planning.Household).CompareMortgageRefinance(ctx, req)` for either source.

Supply fixed nominal annual note rates in `[0, 1]` on the `0.000001` grid, integer terms `1`–`600`, `horizonMonths` `0`–`600`, `closingCostMode` (`upfront_cash` or `rolled_in`), exact USD `closingCosts`, optional `discountPoints`, optional `currentMonthlyPI`, and explicit PMI quotes (`currentPMI`, `newPMI`). Results always include `asOf`, `closingCostMode`, `status`, and `recordedPrincipal` (`known` for a saved loan, `unknown` for an inline balance). Non-complete statuses (`no_outstanding_balance`, `unsupported` with sorted `reasons[]`, and `insufficient_input` with `missing[]` for omitted PMI quotes) exit `0` with `ok: true` and withhold comparative savings. Complete results report `keep` and `refinance` totals, nullable `cashFlowBreakEvenMonth`, `netWorthBreakEvenMonth`, and `netWorthReversalMonth` (scanning months 1 through full payoff independently of `horizonMonths`), and `atHorizon`, `atOldPayoff`, and `atFullPayoff` snapshots. See [Compare a mortgage refinance](lender-loans.md#compare-a-mortgage-refinance) for the worked horizon-reversal and PMI-recovery examples.

### Brokerage dividends

`post-brokerage-dividend` accepts an account ID, observed revision and a dividend with stable ID, payment date, paying equity symbol and positive USD amount. Optional `reinvestment` holds same-day shares, price and commission. The receipt records income, cash retained and new lot basis in one revision. Call `ops schema post-brokerage-dividend` for the request and result shapes. See the cash and reinvestment examples in [the Invest guide](invest.md#cash-dividends-and-reinvestments).

For `post-brokerage-trade`, `post-brokerage-dividend` reinvestments, and itemized brokerage lots, supply `shares` as a JSON number with up to six fractional digits of value. For example, `0.25`, `0.250000` and `25e-2` denote the same quarter share. Brokerage fill and reinvestment prices use USD cents. The forecast and quote interfaces that use `UnitPrice` also support subcent prices. Retain the original decimal representation when integrating with a language whose default numeric decoder rounds large numbers. See [fractional brokerage lots](invest.md#fractional-brokerage-lots) for cash rounding, Go migration and the runnable statement example.

Run `planfi --json ops forecast examples/roth-conversion-recapture.json` to inspect conversion-year principal and early-distribution tax in the named Roth IRA spending ledger. Saved forecast receipts replay the same per-year amounts.

Run `planfi --json ops forecast examples/roth-annual-order.json` for a January withdrawal before a December conversion. The conversion year in `orderedDraws[].rothTaxation.conversionLayers` identifies the principal used. The receiving account's `credited` field identifies when money actually moved. Use `./planfi guide example roth-annual-order` to compare $100, $40 and $0 actually converted and verify the one-month forecast against the 12-month result. Named conversions require sufficient cash on the conversion date for their federal income tax.

### Same-security stock splits

Submit `{"account":"juniper","revision":3,"split":{"id":"issuer-split","date":"2026-01-15","symbol":"DEMO","newShares":2,"oldShares":1}}` to `post-brokerage-split`. The result contains one account revision and a `split.lots` array of original lot IDs and exact before/after quantities. The receipt records the ratio in lowest terms. Split, trade and dividend IDs share the same account-scoped namespace. See the two [worked stock-split statements](invest.md#stock-splits-in-a-brokerage-account).

### Holding periods in saved taxable brokerages

`save-investment-account` and `rebalance-with-accounts` derive a tracked ordinary purchase lot's `term` from `lot.acquired` and the dated statement. In `post-brokerage-trade`, a new sale returns the original purchase trade date as `execution.acquired` and the sale-date holding period as `execution.term` (`short` or `long`). Read both fields from `BrokerageExecution` in Go. Buys and historical sale receipts recorded by earlier clients omit the two fields. Retrying an old trade preserves its original receipt. Statement-only securities use the supplied holding term. Plain settled USD needs only its value and asset class. Run `./planfi guide example brokerage-holding-period` for the dated sale and estimated-tax responses.

### Post an actual brokerage interest credit

`Household.PostBrokerageInterest`, `ops post-brokerage-interest` and `invest accounts interest` accept a `PostBrokerageInterestRequest` with the account ID, observed revision and an `interest` object. Supply stable `id`, credit `date` (YYYY-MM-DD) and positive USD `amount`. The returned `InvestmentAccountDetail.interest` contains the credit and its `cashChange`. The ID namespace includes dividends, trades and splits. An exact retry returns the first receipt; conflicting terms fail before a revision is written. Read `recordedInterestIncome` alongside `recordedDividendIncome` and `netExternalFlow` in `portfolio-performance`. In Go use keyed struct literals when constructing `InvestmentAccountDetail` or `InvestmentPerformance`. Run `./planfi guide example brokerage-interest`.

For named early Roth IRA spending, public Go and `ops forecast` accept an owner's dated `exceptions` alongside `penaltyException: "documented"`. Compare a partially eligible [education withdrawal](../examples/roth-exception-education.json) with [qualified first-home spending](../examples/roth-exception-home-seasoned.json). The public draw shows each qualified distribution, penalty-exempt amount and funded spending. [Inputs, codes and evidence](invest.md#document-a-partial-early-roth-ira-distribution-exception)

For taxable statements, `forecast-with-accounts` and `saved-forecast-receipt` accept `brokerageAllocation.cashAnnualReturn`. The source records settled cash and the remainder invested at the scenario’s portfolio return. `rows[].brokerageCash` is included in net worth at its custodian. `rows[].cash` remains separate. [Worked example](invest.md#forecast-brokerage-cash-at-its-own-return)

### Estimate retirement spending from completed statements

Run `ops retirement-spending-baseline` or call `Household.RetirementSpendingBaseline` with inclusive `firstMonth`, `lastMonth`, exact mapped bank destinations and spending category IDs. The operation reads your current household in a single snapshot. Review each month's signed net and the statement coverage shown for each selected destination. The result is a nominal USD estimate for your chosen categories. Separately account for cash purchases outside the register, escrow disbursements, uncategorized debits, other accounts and costs expected to change in retirement.

A complete period includes all calendar days between the opening and closing statement evidence and requires its posted activity to have cleared. A signed bank correction or late posting can make an earlier month incomplete until a later reconciliation confirms it. Bank debits count attributable purchases and recorded lender interest. Refunds reduce spending. Bank-to-bank transfers, paired card settlements, lender principal, ordinary income and future scheduled bills contribute no spending. A known empty month counts; a partial or uncovered month suppresses the annual estimate. Net refunds across the selection yield `status: net-refunds` and no annual spending figure.

`desiredAnnualSpend` equals observed net spending times twelve divided by the number of selected months, rounded once to the nearest cent, half up. With January groceries of $600 and February groceries of $500 less a $50 refund, the estimate is $6,300 per year. An empty reconciled March changes it to $4,200. The operation assumes prices from the observation period are representative, with no adjustment for inflation or seasonality. Review the selected window and prices before using a long or unusual history.

Only a `complete` result supplies an amount to copy into the Invest plan's `desiredAnnualSpend`. Review overlapping linked bills, health care and other scheduled costs first. For an existing reconciled household, use its database path and choose the months, destinations and categories in the request.

```sh
./planfi --db household.sqlite --json ops retirement-spending-baseline < examples/retirement-spending/groceries.json
```

For a fresh sample household, follow the [complete spending walkthrough](walkthroughs/retirement-spending-baseline.md) or run `./planfi guide example retirement-spending-baseline`.

Run `planfi --json ops forecast examples/spousal-hsa.json` to see each spouse’s 2026 HSA limit and remaining contribution room in `benefits.hsaContributionRoom`. Dated employee deposits spend household cash and employer deposits add outside funds. The annual ceiling uses both spouses’ first-day coverage and owner-specific catch-ups. The same rows are available in saved forecasts, replay and the public Go API.

## Plan monthly funding before an envelope deadline

Use a development build. Give `ops quote-envelope-target` an envelope, its intended balance and the date by which the cash must already be there. Go callers use `Household.QuoteEnvelopeTarget`. Run the [dated roof example](../examples/dated-envelope-target.json) on an empty synthetic household:

```sh
db="$(mktemp -d)/household.sqlite"
jq -c '.[]' examples/dated-envelope-target.json | while IFS= read -r step; do
  printf '%s' "$step" | jq '.input' | planfi --db "$db" --json ops "$(printf '%s' "$step" | jq -r .operation)"
done
```

The April 1 example starts with $1,000 cash, $625 reserved for rent and $200 for the roof. The roof needs another $800 before July 1. The proposed dates are April 1, May 1 and June 1. Their installments are $266.67, $266.67 and $266.66. Earlier installments receive the extra cents. Only $175 is available immediately, leaving $91.67 of the April installment uncovered. The example then records the $175 assignment. On May 1 the remaining $625 divides into two $312.50 installments.

A quote reads the ledger as of the requested date. It counts today once and each following month start strictly before the deadline. Recompute after a balance changes. A quote for one envelope assumes that envelope has first claim on the available cash for this decision. Multiple quotes can draw on the same dollars. Use a reviewed `move-category-funds` operation to record a real assignment.

`funded` is the current signed balance. `committedNet` counts already recorded, future-dated assignments into and out of the category strictly before the deadline. `remaining` is the additional amount the household must assign. The quote protects other funded categories, card reserves and existing dated moves. It assumes no new category spending or income before the deadline. Future spending or a change in available cash calls for a fresh quote. An unmet deadline returns `deadline_reached` with the unpaid balance and an empty schedule. An unknown cash balance requires an opening observation.

`ops transfer-brokerage-lot` moves one specified lot between same-owner taxable brokerage accounts in a single transaction. Both snapshots carry the original basis and acquisition date. The performance report shows the paired dollar value under `kind: "in-kind"`. [Account transfer example](invest.md#move-shares-between-your-taxable-brokerages)

`ops screen-tax-loss-harvesting` and `Household.ScreenTaxLossHarvesting` inspect all active taxable brokerages in a single read transaction as of `asOf` (`YYYY-MM-DD`). Open tracked US-equity lots are priced solely from saved dated quotes whose UTC date equals `asOf` (preserving decimal unit prices and rounding once per lot half-cent up), omitting gain and break-even lots. Check `valuationStatus` before displaying `grossLoss`: any valuation diagnostic (`undated_account`, `older_statement`, `unitemized_balance`, `untracked_holding`, `missing_basis`, `missing_quote`, `stale_quote`, `future_quote`) sets `valuationStatus` to `"incomplete"` and `grossLoss` to `{"status":"unknown"}` while keeping individually evaluable rows. Each candidate flags saved same-symbol purchases across the household in `[lookbackFrom, asOf]` (`buy`, `drip`, `lot`, `reported_date`), distinguishes `taxable_deferral`, `ira_permanent_disallowance` and `review_required`, and reports `lookbackClearsOn` (`latestFlaggedDate + 31 days`) alongside `forwardWindowThrough` (`asOf + 30 days`). `purchaseCoverage` is `"saved_same_symbol_only"` — missing date lists, outside accounts, options, other substantially identical securities and future activity are never certified. [Tax-loss harvesting guide](invest.md#screen-saved-taxable-lots-for-unrealized-losses-and-recent-purchases) · [Runnable walkthrough](walkthroughs/tax-loss-harvesting-screen.md)

### Quote a one-time transfer to a brokerage

Use `ops investable-surplus` or Go's `Household.InvestableSurplus` to review what your household could invest after a chosen day's postings. Select a saved taxable brokerage ID, a deposit date, an inclusive horizon, a nonnegative unassigned cash floor, and a share in integer basis points (5,000 means 50%). The floor is cash to protect **in addition to** positive category balances and the reserve for unpaid card charges. This is one transfer over a defined period; the quote creates no trade, deposit, or ledger entry.

The quote follows each relevant date's projected household operating cash, scheduled payments and category moves. It subtracts positive funded envelope balances and outstanding card-payment reserves. An earmarked bill consumes that category as it comes due. The first date with the lowest unreserved cash determines the quote. A negative envelope cannot fund a new transfer. Only cash above the additional floor is eligible, and the elected share rounds down to a cent. Inspect `limitingDate`, `householdCash`, `categoryReserve`, `cardPaymentReserve`, signed `unreservedCash`, `surplus` and `proposedTransfer`. A real zero or negative cash balance yields a zero quote; a missing opening balance requires an observation first. Choose a transfer date after closed Budget months.

With $2,500 cash, $1,100 rent due January 5 and a $1,000 independent floor, a 50% share proposes $200. A funded $200 roof reserve reduces that to $100. Funding the very same rent in advance leaves the $100 proposal unchanged. A future $350 school earmark instead lowers the proposal to $25 for a January 31 horizon. Run `./planfi guide example investable-surplus` to compare the horizons, cents and account balances. The quote uses combined household operating cash. Review the originating bank account and timing before authorizing any actual payment. [Runnable household inputs](../examples/investable-surplus.json)

### Investable surplus funding source

On `investable-surplus`, keep the top-level `accountId` for the receiving brokerage. To quote from checking or savings, add `fundingSource.accountId` for the paying account, the `accounts` and optional `transfers` from the `project-account-cash` operation, and an optional positive USD `targetTransfer`. Give each operating account its own dated opening cash, floor and direct entries. Include all operating accounts needed to reconcile their projected household total with Budget every day in the requested period. Enter internal movements once as a two-sided transfer. The quote tests the named funding account’s floor. The individual calendars from `project-account-cash` show reserve breaches in other accounts. An unknown balance or unreconciled cash timeline needs a corrected input before quoting.

The top-level `proposedTransfer` is the amount available for the requested day. `fundingSource.householdShare` is the share of unassigned household cash left after dated reserves. `fundingSource.available` is the paying account's capacity above its own floor. The lower amount limits today's proposal. The result identifies the constraint and dates for both timelines. If a target was requested, inspect `fundingSource.target.status` and `earliestDate`. A feasible target also reports that day’s `capacity`, `sourceLimitingDate`, `householdLimitingDate` and `limitingConstraint` for the remaining period. A `not_feasible` result has no date in the selected period. Run the [worked checking and savings example](budget.md#when-can-i-move-money-from-checking-to-my-brokerage).

An eligible inherited taxable US-equity lot accepts `lot.acquisitionType: "inherited"` in `save-investment-account`. Preserve the actual `acquired` date and supply its documented `costBasis`. The statement, account-backed rebalance and posted sale recognize long-term character immediately. New sale receipts retain the declared provenance. Run `./planfi guide example inherited-stock`. [Taxable brokerage guide](invest.md#sell-a-taxable-stock-lot-received-by-inheritance)

`save-reimbursement-claim` and `reimbursement-claims` record and review a payer's share of an observed purchase. A dated `reimbursementClaims` election on `forecast-with-accounts` and `saved-forecast-receipt` values any remaining claim as a noncash asset. [Budget example](budget.md#track-an-expense-someone-else-owes-you) · [Invest selection](invest.md#include-outstanding-reimbursement-claims)

Within `ops forecast`, `householdBenefits.accounts[].designatedRoth` splits one workplace 401(k) into its pre-tax and Roth portions. For `forecast-with-accounts`, the dated 401(k) inventory supplies `designatedRothBalance` as part of its published total. For a participant or beneficiary cash payout with documented basis, use a dated `rothCashPayout` election and inspect `benefits.accounts[].designatedRoth.payout` in the monthly response. [Workplace statement example](invest.md#split-a-workplace-401k-statement-into-pre-tax-and-designated-roth-money) · [Designated Roth cash payouts](invest.md#forecast-a-designated-roth-cash-payout) · [Inherited workplace account elections](inherited-workplace-roth.md)

## Compare monthly spending with a category target

Use a development build and a synthetic `--db FILE`. Run the [monthly grocery example](../examples/monthly-category-plan.json) in order. Each item names an `ops` operation and its input. From Go, call `Household.SaveCategorySpendingTarget` and `Household.CategorySpendingPlan`.

```sh
db="$(mktemp -d)/household.sqlite"
jq -c '.[]' examples/monthly-category-plan.json | while IFS= read -r step; do
  printf '%s' "$step" | jq '.input' | planfi --db "$db" --json ops "$(printf '%s' "$step" | jq -r .operation)"
done
```

For January, $410 in groceries less a $20 refund leaves $390 net posted. The $400 target leaves $10 to spend within that plan. An envelope with $75 carried forward and $250 assigned shows a $65 deficit. These figures answer different household questions. Changing the target changes the variance. Moving cash changes the envelope balance.

`basis: posted_to_date` means the variance uses the currently recorded bank, card, loan-expense and escrow activity included in `category-spending`. An empty history shows zero posted transactions and does not establish that all accounts have been reconciled. `fundedAtMonthEnd` uses the dated Budget envelope policy, including assignments and scheduled activity through the end of the month. It is unknown when the month end falls outside the opening cash observation’s ten-year projection window or no opening observation exists. Use the [reconciled spending baseline](operations.md#estimate-retirement-spending-from-completed-statements) for a retirement assumption based on complete statements.

Send the latest returned `revision` to replace the amount. To clear a target, send `"clear": true` with that revision and omit `target`. A known $0.00 limit gives a numeric variance. An unset limit makes both the target and variance unknown. Targets apply to the selected calendar month only.

### Compare retirement spending

Run `ops compare-retirement-spending` or call `Household.CompareRetirementSpending` with a saved scenario, a horizon in months, a cash floor and up to 32 explicit annual amounts. Add `observedBaseline` with the calendar months, reconciled bank destinations and categories you expect to carry into retirement. Exclude expenses already modeled separately. A missing statement or a net refund can leave the annual estimate unavailable. The response identifies that condition and withholds a winner.

For a saved scenario named `retired`, save the following as `choices.json` and run `planfi --db household.sqlite --json ops compare-retirement-spending choices.json` against its household database. Omit `observedBaseline` to compare only the amounts you provide.

```json
{
  "scenario": "retired",
  "months": 24,
  "cashFloor": {"currency": "USD", "amount": "4000.00"},
  "annualSpending": [
    {"currency": "USD", "amount": "5700.00"},
    {"currency": "USD", "amount": "6000.00"}
  ],
  "observedBaseline": {
    "firstMonth": "2026-01", "lastMonth": "2026-02",
    "destinations": ["checking"], "categories": ["groceries"]
  }
}
```

The comparison checks opening cash at month zero and each monthly closing balance. The highest feasible choice must fund required spending and care while keeping cash at or above your floor. Each row shows the earliest month with the lowest cash, the first breach when present, unmet spending and terminal balances. Loan arrears, unpaid federal income or move tax, and unpaid Medicare or Marketplace premiums can also disqualify an amount, even if a later payment cures the liability. For a plan with a dynamic spending strategy, the operation substitutes the fixed annual amount on each temporary projection and returns the saved settings in `overriddenSpendingStrategy`. The saved plan keeps its strategy. Choose a horizon that includes at least one month with a positive retired spending share. The result reports the number of those months in `retirementSpendingMonths`. An amount between the tested choices may also work. These are deterministic monthly results under your saved assumptions. Intramonth balances and probabilities of success require separate analysis.

In the two-year example, the household starts with $16,000, earns zero and wants $4,000 available throughout. Reconciled groceries imply $6,300 per year. Spending $6,000 instead keeps exactly $4,000 when everything starts in cash. Putting $1,000 in a qualified Roth account that pays in month 24 leaves exactly the same ending cash but just $3,500 in month 23. Of the tested choices, $5,700 protects the reserve in that scenario. Run `./planfi guide example retirement-spending-choices` with a build that lists this operation. [CLI walkthrough](walkthroughs/retirement-spending-choices.md) · [Synthetic statement and assumptions](../examples/retirement-spending-baseline.json)

### Split available cash across dated targets

On a current source build, use `ops quote-envelope-priorities` or `Household.QuoteEnvelopePriorities`. Supply the review date and an ordered `targets` array. Each target contains a distinct category, its desired balance and an exclusive due date. Put the category you want to fund first at the start of the array.

The [example input](../examples/prioritized-envelope-targets.json) leaves $175 unassigned after setting money aside for rent and roof repairs. The household needs $120 for insurance now and a $266.67 roof installment. Insurance first proposes $120 for insurance and $55 for the roof. Roof first proposes $175 for the roof. Run both orders against a disposable household:

```sh
./planfi guide example prioritized-envelope-targets
```

Read each item's `requiredNow`, `proposed` and `shortfall` as this review's installment, affordable assignment and unfunded installment. `funded` is today's category balance. `committedNet` counts existing future assignments into and out of that category strictly before the deadline. The quote respects other existing assignments and the cash reserved for credit card payments. An overdue target reports `deadline_reached` if it still needs funding. Its installment is zero because the funding window has closed.

The quote leaves the Budget ledger untouched. To accept it, post each positive proposal in the returned order using `move-category-funds` with an individual retry-safe move ID. Recheck the ledger if another transaction or assignment intervenes. A new quote uses the balances and commitments recorded at that time.

For `ops forecast`, [the mortgage insurance example](../examples/mortgage-insurance.json) models a lender-quoted monthly premium within the property mortgage. Inspect each month's `privateMortgageInsurance` entries for effective billing, separate principal amounts and past-due premiums. The [Invest guide](invest.md#include-private-mortgage-insurance-in-a-home-payment) lists supported loans and cancellation criteria.

### Portfolio benchmark

Pass an optional `benchmark` to `ops portfolio-performance` or `Household.PortfolioPerformance`. For a saved account named `brokerage`, with closing statements on both dates, send this document on stdin or as a JSON filename.

```json
{
  "accountIds":["brokerage"], "from":"2025-12-31", "through":"2026-12-31",
  "benchmark":{
    "name":"Household policy index", "source":"Synthetic reinvested-income index",
    "currency":"USD", "basis":"total_return",
    "observations":[{"date":"2025-12-31","level":100},{"date":"2026-12-31","level":99}]
  }
}
```

Each calendar date must be unique and each level positive and finite. Only observations on the two named closes enter the cumulative index return. Pass an empty observation array to report missing dates. A missing endpoint appears in `benchmark.missingDates`; an independently known household return remains available. Missing household capital or statements can leave the benchmark return available with a `householdUnavailable` explanation. In either case a difference requires both returns.

The response echoes source, currency, basis and the two observations used. `benchmark.return` and `household.timeWeightedReturn` are decimal fractions. For `total_return` the difference in **percentage points** is `activeReturnPoints = 100 × (household return − benchmark return)`. Select `price` for levels that exclude distributions; this returns the separately labeled `differenceToPriceIndexPoints`. Benchmark comparisons use household time-weighted return regardless of deposit timing. Annualized personal return remains a separate field. [Runnable example](walkthroughs/portfolio-benchmark.md)

### Assess spending paths

Run `planfi --json ops assess-spending-paths examples/spending-return-paths.json` or call `planning.AssessSpendingPaths(ctx, request)`. The operation reads the request alone and needs no household or market database. Provide a USD starting balance, one nonnegative real USD withdrawal per month, and a nonempty array of named paths. Each path needs an `id` and one `equityReturns` observation per month. Supply matching `bondReturns` if any invested money is allocated to bonds. Returns are decimal real total returns, so −0.20 means a 20% loss. The first withdrawal occurs after the first month's return.

The optional portfolio inputs are `cashFraction` (default zero), `equityAllocation` (share of the invested portion, default one), `annualFee` (annual asset fee on the invested portion, default zero), and `cashAnnualRealReturn` (default zero). The historical backtest’s monthly allocation, fee retention and withdrawal timing apply to each path. Provide the desired withdrawals net of outside income. The request contains no tax account elections or random sampler.

Each supplied path counts once, including identical returns under distinct names. `distinctReturnSequences` counts distinct equity/bond inputs. `fundedShare` divides `fundedCount` by `pathCount` and uses 0–1. `meanUnpaidAll` uses every path and `meanUnpaidFailed` uses only `failedCount`; the latter is omitted if all paths fund spending. Monetary means use underlying losses before rounding to cents. `worstPathIds` includes failing paths tied at the largest reported unpaid amount; it is empty if none fail. A fully paid last withdrawal can leave zero. `firstUnfundedMonth` uses one-based month numbers. These shares describe the chosen stresses. Assigning a real-world probability requires additional assumptions about how returns occur.

Run `./planfi guide example spending-paths` to check two sets with the same 50% funding share. Worst unpaid spending is $2.50 for the two-path set and $34.00 for the four-path set, with failed-only averages of $2.50 and $18.25. [Synthetic paths](../examples/spending-return-paths.json)

### Compare married Social Security claiming dates

Run `planfi ops sample compare-social-security-claiming | planfi --json ops compare-social-security-claiming` or call `planning.CompareSocialSecurityClaiming(ctx, req)`. The operation runs offline without opening a household store. Supply exactly two insured spouses in caller order A/B (`birthDate` in `YYYY-MM-DD`, constant-dollar `monthlyPia` in nonnegative whole dimes as USD, and `deathMonth` in `YYYY-MM` after birth and by age 120). Omit `claimPairs` to evaluate the 81 whole-year combinations from age 62 through 70, or pass 1–81 unique pairs in integer months `744`–`840`. Pass optional `annualRealDiscountRate` in `[0, 1]` (default `0`) to rank by present value from `valuationMonth` (the earlier of the two first legally eligible retirement months).

Each complete pair returns `aClaimMonth`, `bClaimMonth`, `lifetimeBenefits`, `presentValue` and chronological constant-payment `periods[]` (inclusive `startMonth`, exclusive `endMonth`, split at each payment change and death). Each period lists `own`, `spousalExcess`, `survivorExcess` and `total` monthly payable USD for both recipients. When every requested pair is supported, the response reports `bestPair` (highest `presentValue` in cents, breaking ties by ascending A then B age) and `forecastInputs` (`status: "available"` with `originMonth`, `earners`, `socialSecurity` and `lifeEvents` including `ssSurvivorElection`, or `status: "unavailable", reason: "schedule_not_representable"` when the schedule exceeds Plan bounds such as a living-spouse step past age 75).

Unsupported elections — including `pre_deemed_filing_cohort` (birth before January 2, 1954), `no_own_record` (explicit `$0.00` PIA), `death_before_both_claims`, `survivor_below_fra`, or any declared `specialCircumstances` (`restricted_application`, `divorced_or_remarried`, `disability`, `child_in_care_or_family_maximum`, `earnings_test`, `historical_wep_gpo`, `survivor_switching`) — exit `0` with `ok: true`, `status: "unsupported"` and named `reasons[]`, withholding `bestPair` and `forecastInputs` while preserving valid sibling rows. Malformed requests (missing or null PIA, non-dime precision, duplicate pairs, fractional ages, unknown keys) exit `1` with `invalid_input` and an input pointer.

On the bundled sample (both born January 2, 1964, PIAs $3,000 and $1,000, deaths January 2044 and January 2055), claiming 70/62 pays $1,148,640.00 lifetime ($700/mo, then $4,920/mo joint, then $3,720/mo survivor). Omitting `claimPairs` selects 70/66 at $1,154,052.00 ($3,719/mo survivor after per-component dollar rounding). Merge `forecastInputs` into the synthetic base plan and replay every month directly through `ops validate-forecast` and `ops forecast`:

```sh
planfi ops sample compare-social-security-claiming | planfi --json ops compare-social-security-claiming > comparison.json
jq --slurpfile c comparison.json '{plan: (. + ($c[0].result.forecastInputs | {earners, socialSecurity, lifeEvents})), months: 349}' examples/social-security-claiming/base-plan.json > replay.json
planfi --json ops validate-forecast replay.json
planfi --json ops forecast replay.json | jq '[.result[0,1,96,97,216,217,348,349].retirementSpending.funded.amount]'
```

[Base plan](../examples/social-security-claiming/base-plan.json) · [Statutory rules and legacy routine scope](invest.md#compare-married-social-security-claiming-dates)

### Compare annual RMDs with and without charitable distributions

Run `planfi ops sample compare-rmd-schedule | planfi --json ops compare-rmd-schedule` or call `planning.CompareRMDSchedule(ctx, req)`. The operation runs offline without opening a household store. Supply one living original owner (`ownerBirthDate` in `YYYY-MM-DD`, `firstCalendarYear >= 2026`, whole-year horizon `years` from `1` through `50` with attained owner ages `0`–`120` throughout) and one or more named, fully pretax accounts (`id`, `type` of `traditional_ira` or `workplace_pretax`, required nonnegative `priorDecemberBalance` in `USD`, optional `annualReturnBps` integer from `-10000` through `10000` defaulting to `0`, and optional `soleSpouseBirthDate` in `YYYY-MM-DD` with spouse attained ages `0`–`120` throughout).

Supply optional `qcdElections[]` (or omit / pass `[]` for no charitable gifts). Each election names a `traditional_ira` `accountId`, a Gregorian `date` within the projection horizon on or after the owner's age 70½ date (using month-end clamping), a positive `USD` `amount`, and `qualification: "direct_eligible_charity_no_offset"`. The bundled QCD edition covers tax year `2026` with a `$111,000.00` aggregate per-owner cap across all IRAs. A valid in-horizon gift in a later calendar year returns `status: "unsupported"` with `code: "qcd_year_unsupported"` at its date pointer, while later years with no charitable election remain projectable under the bundled lifetime tables.

Each complete response returns `status: "complete"`, `rows[]` ordered by ascending `calendarYear` then request account order, `totals` (`baseline` and `withQcd`), and `unsupportedElections: []`. Each row includes `calendarYear`, `ownerAge`, `accountId`, `table` (`"II"` or `"III"`) and `divisor` when at or above the owner's RMD start age (both omitted before RMD age), and both `baseline` and `withQcd` records (`priorDecemberBalance`, `grossRmd`, `paidToCharity`, `appliedQcd`, `excessQcd`, `taxableRmd`, `endingBalance`). Each account funds its own RMD in the distribution year: dated gifts process in date order (input order for ties), `appliedQcd = min(paidToCharity, grossRmd)`, `excessQcd = paidToCharity - appliedQcd`, `taxableRmd = grossRmd - appliedQcd`, and annual growth applies once to the residual balance `priorDecemberBalance - paidToCharity - taxableRmd` rounded to nearest cent, half away from zero. Each path's `totals` sum the five distribution fields across all rows and sum only the final year's `endingBalance` across accounts.

Declared `specialCircumstances[]` (`inherited_account`, `still_working_deferral`, `first_year_april_deferral`, `mixed_ira_basis`, `post_70_5_deduction_offset`, `split_interest_qcd`, `ongoing_sep_simple`, `cross_account_rmd_funding`, `beneficiary_change`) or an uncovered post-2026 gift year exit `0` with `ok: true`, `status: "unsupported"`, `rows: []`, omitted `totals`, and `unsupportedElections[]` in request order (circumstances first, gifts second). Structural errors, unknown circumstance codes, pre-70½ or workplace-account gifts, 2026 cap breaches, insufficient source funds, or signed 64-bit cent overflow exit `1` with `invalid_input` and a request-relative `error.pointer`.

```sh
planfi ops sample compare-rmd-schedule | planfi --json ops compare-rmd-schedule
planfi --json ops schema -example compare-rmd-schedule
planfi ops typescript compare-rmd-schedule
```

On the bundled sample (owner born `1953-01-02`, `$265,000.00` traditional IRA, `0` bps return, `$4,000.00` QCD on `2026-01-01`), 2026 uses Table `III` divisor `26.5` (`$10,000.00` gross RMD, `$4,000.00` applied QCD, `$6,000.00` taxable RMD, `$255,000.00` closing balance) and 2027 uses divisor `25.5` (`$10,000.00` gross RMD, `$245,000.00` closing balance), totaling `$20,000.00` baseline taxable RMD versus `$16,000.00` with the QCD. [Statutory rules and timing assumptions](invest.md#compare-annual-rmds-with-and-without-charitable-distributions)

### Compare Roth conversion headroom and cliff-capped candidates

Run `planfi ops sample compare-roth-conversions | planfi --json ops compare-roth-conversions` or call `planning.CompareRothConversions(ctx, req)` for an inline `plan` without opening a household store, or pass `"scenario": "baseline"` with `--db FILE` / `h.CompareRothConversions(ctx, req)` to evaluate a saved household scenario (including linked Budget cash). Supply either a conversion-free 2026 `plan` or a saved `scenario` ID (not both), same-owner traditional `sourceId` and Roth `destinationId`, conversion `month` (`1`–`12`), optional `amounts` (0–16 nonnegative USD values), and optional `requiredTaxTreatments` (`state_tax`, `preferential_gains`, `niit`, `itemized_deductions`, `irmaa_appeal`).

The operation evaluates 12 months, or 36 months when `householdRmd.medicareSurcharges` is configured so December of the 2028 two-year lookback premium year is included. `thresholds[]` reports `ordinary_bracket`, `marketplace_400_fpl`, and `medicare_irmaa` in fixed order with exact cent-accurate headroom (`at_threshold`, `source_limited`, `cash_limited`, `rmd_blocked`, `already_above`, `no_next_threshold`, or `not_applicable`). `candidates[]` deduplicates and sorts `$0.00`, each defined threshold maximum, the combined minimum (`all_caps`), and caller amounts, replaying every executable row through the standard forecast engine.

Missing required financial elections — opening nondeductible IRA basis per owner (including `$0.00`), decision-year `incomeTaxFunding` or `seniorDeductions`, `socialSecurityTax` when Social Security is modeled, or Medicare lookback `historicalIncome` / `futureTable` — return `ok: true` with `status: "insufficient_input"`, structured `issues[]`, and empty `thresholds` and `candidates`. Nonempty `requiredTaxTreatments`, modeled exclusions, unsupported schedules (such as `withdrawalOrder`, overlapping voluntary IRA withdrawals or QCDs, or nonzero basis with growth or contributions), or tax years outside 2026 return `ok: true` with `status: "unsupported"`. Every result lists `exclusions[]`. Existing 2026 conversion events, cross-owner IDs, invalid months, negative or excessive amounts, and malformed plans exit `1` with `invalid_input` and an RFC 6901 pointer.

```sh
planfi --json ops schema -compact compare-roth-conversions
planfi ops sample compare-roth-conversions | planfi --json ops compare-roth-conversions
```

On the bundled sample (single age 65, `$55,000` ordinary income, `$24,150` total deduction, `$30,850` baseline taxable income), exact 12% bracket headroom is `$19,550.00` (annual federal tax rises from `$3,454.00` to `$5,800.00`; month-12 cash `$4,200.00`). One more cent (`$19,550.01`) crosses into the 22% bracket while reported tax rounds to `$5,800.00`; `$19,551.00` raises tax to `$5,800.22`. [Roth conversion headroom rules and boundaries](invest.md#compare-roth-conversion-headroom-for-tax-year-2026)

### Compare 529 college funding, SECURE 2.0 Roth rollover, and liquidation

Run `planfi --json ops compare-529-funding examples/compare-529-funding.json` (or pipe `planfi ops sample compare-529-funding`) or call `planning.Compare529Funding(ctx, req)`. The operation runs offline without opening a household database (`householdAccess: "none"`). Supply an ISO `asOf` date, nonnegative `openingBalance`, ordered `years` (`0`–`50`, each with nominal `contribution` and `qualifiedExpenseAtAsOfPrices`), optional `openingBasis`, `annualReturnBps` and `tuitionInflationBps` (`-10000` to `10000`, required when `years` is nonempty), optional `ordinaryFederalRateBps` (`0`–`10000`), optional `rollover` evidence (including provider-confirmed remaining `seasonedBalance` rather than inferred seasoning), and optional `requiredTreatments` (`state_tax_recapture`, `state_penalty`, `niit`, `additional_tax_exception`, `beneficiary_change`).

Each completed year ends on the anniversary of `asOf` (February 29 normalizes to March 1 in non-leap years), posting growth, nominal contribution, and inflated expense `(1 + tuitionInflationBps/10000)^n` rounded once half away from zero. Partial draws reduce basis pro rata using positive pre-draw earnings; full draws close the ledger and clear remaining basis. Both disposition branches start from the same `leftoverBalance`: `rollover` reports direct trustee-to-trustee 2026 transfer capacity under the 15-year gate, `$35,000` lifetime cap, `$7,500`/`$8,600` IRA limit, earned-income floor, and `seasonedBalance`, while `liquidation` reports full non-qualified ordinary federal tax, 10% additional federal tax, and `netCash`.

Missing evidence returns `ok: true` with `status: "insufficient_input"`, RFC 6901 `issues[]`, unknown dependent `Balance` fields, and retained independently determined values (including proved binding zeros such as explicit `$0.00` compensation). Decision years outside `2026` preserve the economic funding ledger while declining federal disposition estimates (`unsupported_year`). Requesting `state_tax_recapture` or `state_penalty` marks both branches `unsupported`, retains federal transfer capacity, and withholds `liquidation.netCash`. Negative money inputs, invalid dates, opening after `asOf`, `seasonedBalance` above `leftoverBalance`, contradictory rollover history, unknown fields/treatments, or arithmetic overflow exit `1` with `invalid_input` and an RFC 6901 pointer.

```sh
planfi --json ops schema -compact compare-529-funding
planfi --json ops compare-529-funding examples/compare-529-funding.json
```

On [compare-529-funding.json](../examples/compare-529-funding.json) (`$10,000.00` opening, `$8,000.00` basis, 10% return, 5% tuition inflation, `$1,000.00` contribution, `$4,000.00` opening-price expense), July 1, 2026 funds the `$4,200.00` expense from `$12,000.00` available, leaving `$7,800.00` (`$5,850.00` basis, `$1,950.00` earnings). Full liquidation at 22% yields `$429.00` ordinary tax, `$195.00` additional tax, and `$7,176.00` net cash; the 15-year rollover transfers `$6,000.00` seasoned funds and retains `$1,800.00` in the 529. [529 rollover and funding walkthrough](walkthroughs/529-rollover-window.md) · [Statutory rules and exclusions](invest.md#can-i-move-unused-529-funds-to-the-beneficiarys-roth-ira-today)

## Delete an entry, reconcile a month and maintain dated quotes

Use `delete-entry` with the entry ID and revision from `budget-records`. Call `reconcile-month` with a completed month and an actual USD balance. The returned Budget month includes the revision for corrections. Both writes reject stale revisions. A missing entry returns `not_found`.

Use `save-quotes` with a batch of positive USD unit prices and their market timestamps. An invalid or older observation rejects the whole batch. `list-quotes` returns dated observations in symbol order. A requested symbol without a dated quote returns `not_found`. [Run all four CLI operations](walkthroughs/budget-edits-and-quotes.md)

With an open Go household, a scheduled entry and its current revision, the corresponding calls are:

```go
if err := h.DeleteEntry(ctx, entry.ID, revision); err != nil { return err }
month, err := h.ReconcileMonth(ctx, "2024-02", planning.USDFromCents(1007), "")
if err != nil { return err }
fmt.Println(month.Reconciliation.Revision)
price, err := planning.ParseUnitPrice("42.125")
if err != nil { return err }
stamp := time.Date(2024, 2, 29, 20, 0, 0, 0, time.UTC)
_, err = h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "DEMO", Price: price, AsOf: stamp, Source: "synthetic"}})
if err != nil { return err }
observations, err := h.Quotes(ctx, []string{"DEMO"})
if err != nil { return err }
fmt.Println(observations[0].Price)
```

For applications upgrading from an earlier release candidate, see the [upgrade guide](upgrading.md).
