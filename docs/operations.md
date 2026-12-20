# Use PlanFi in your app

A Go app can call the `planning` package in process. Any app that can launch a binary can send the same inputs and receive the same result types with `planfi --json ops`. Both run on the local machine. A standalone forecast needs only a plan. A saved forecast, monthly budget or dated review uses your selected household store. Choose SQLite or PostgreSQL with `planning.Open`, or inject a custom implementation with `planning.WithStore`. [Store selection and adapter contract](storage.md)

Find an operation by domain in the [operation reference](#operation-reference).

[Forecasts](#forecasts) · [Scenarios and Reviews](#scenarios-and-reviews) · [Budget and Cash Calendar](#budget-and-cash-calendar) · [Bank Statements and Reconciliation](#bank-statements-and-reconciliation) · [Category Envelopes](#category-envelopes) · [Brokerage and Portfolio](#brokerage-and-portfolio) · [Quotes](#quotes) · [Loans and Reimbursements](#loans-and-reimbursements) · [Multi-Currency](#multi-currency) · [Ownership and Estate](#ownership-and-estate) · [Documents, Advisors, and Audit Log](#documents-advisors-and-audit-log) · [Insurance and Risk Management](#insurance-and-risk-management) · [Household Mandate](#household-mandate)

## Domain guides

Detailed operation contracts and runnable CLI/Go workflows are grouped into focused offline guides (also available via `planfi guide <topic>`):

| Guide (`planfi guide <topic>`) | Covers |
| --- | --- |
| [Forecasts, receipts, retirement and tax](operations-forecasts.md) (`operations-forecasts`) | Validation pointers, forecast receipts, tax/RMD/Social Security/Roth/529 ledgers, investment target, retirement spending and scenario comparisons |
| [Household cash, Budget, bank statements and envelopes](operations-budget.md) (`operations-budget`) | Household reads/writes, revisions, bank CSV imports and transfers, splits/refunds, envelopes, investable surplus, reconciliation and quotes |
| [Brokerage accounts, portfolio, loans and currency](operations-brokerage.md) (`operations-brokerage`) | Investment account inventory, trades, dividends, splits, interest, tax-loss harvesting, benchmarks, lender loans, mortgage refinance and currency |

## Discover the application operations

Filter by domain with `planfi --json ops catalog -domain quotes`, by household access mode with `planfi --json ops catalog -access read` (`none`, `read`, `write`, `action-dependent`), or search names, descriptions and domains with `planfi ops catalog -search reconcile`. Add `-exclude-deprecated` to omit legacy aliases whose `deprecatedFor` field is set (for example `planfi --json ops catalog -access read -exclude-deprecated`). Combine any of these flags to narrow the result. The catalog is sorted by `domain`, then `name`. Domains are `bank`, `brokerage`, `budget`, `currency`, `documents`, `envelopes`, `forecast`, `loans`, `mandate`, `ownership`, `quotes`, `risk`, `scenarios`.


Run `planfi --json ops list` (also available as `planfi --json ops catalog` on older builds) to list the operations that read JSON from stdin. Each entry includes a `name`, `domain`, `description`, `householdAccess` value, and an optional `deprecatedFor` field when a legacy alias points to a canonical operation. `none` runs without storage, `read` reads a selected household, and `write` can commit a change. `use-budget-cash` reports `action-dependent` because inspection reads and link, copy or unlink can write. `planfi help ops` is generated dynamically by domain from the same operation registry so CLI help, `ops catalog`, and `ops schema` never drift.

Canonical read operations follow a `get-<singular>` / `list-<plural>` naming taxonomy: single-record lookups use `get-<singular>` (for example `get-scenario`, `get-investment-account`, `get-loan-register`, `get-equity-grant`, `get-real-estate-property`) and collection reads use `list-<plural>` (for example `list-scenarios`, `list-budget-records`, `list-merchant-rules`, `list-bank-reconciliations`, `list-bank-transfers`, `list-investment-accounts`, `list-investment-valuations`, `list-lender-loans`, `list-reimbursement-claims`, `list-quotes`). The seven pre-`v1.0.0` collection and register aliases remain registered with `deprecatedFor` set to their canonical name and return identical results; see the [pre-v1.0.0 read-operation deprecation table](upgrading.md#migrate-deprecated-read-operation-aliases-before-v100).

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

In a new directory, initialize your application and add the latest available PlanFi module.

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

See [Locate an invalid field](operations-forecasts.md#locate-an-invalid-field) for RFC 6901 error pointers and [Keep a forecast receipt](operations-forecasts.md#keep-a-forecast-receipt) for reproducible forecast receipts.

### Unified string revisions and forecast receipts

All optimistic-concurrency and provenance revision fields across every domain (`scenarios`, `budget`, `bank`, `envelopes`, `brokerage`, `loans`, `currency`, `ownership`, `documents`, `risk`, and `mandate`) use `planning.Revision` and always serialize as canonical opaque JSON **strings** on the wire (never JSON integers). During the pre-`v1.0.0` transition, request decoders also accept legacy non-negative JSON integer literals (`0` decodes to `""`, `1..9223372036854775807` decodes to its base-10 string) while rejecting negative integers, fractional or scientific numbers, out-of-range integers, booleans, arrays, and objects with `invalid_input`. Treat revisions as opaque strings and pass the exact value returned by the previous read or write back on the next mutation.

`ForecastReceipt` uses `receiptVersion: 6` for standard scenario receipts and `receiptVersion: 7` for inventory-linked receipts with `accountSources`. Both formats record canonical string `scenarioRevision` and `accountSources[].revision` tokens inside the SHA-256 `integrityDigest`. Passing a legacy v4 or v5 receipt to `ops replay-forecast` (or `planning.ReplayForecast`) fails with `incompatible_version`; re-capture receipts with `ops saved-forecast-receipt` after upgrading. [Pre-v1.0.0 API consistency upgrade notes](upgrading.md#pre-v100-api-consistency-unified-string-revisions-and-forecastreceipt-v6v7)

## Generate TypeScript operation declarations

Run `planfi ops typescript NAME` to export one operation's request, result and JSON response types, or `planfi ops typescript -all` / `planfi ops typescript -domain DOMAIN` to emit a bundled `OperationMap` module from the development CLI. See the [operation declarations guide](operation-typescript.md) for a direct CLI walkthrough.

## Generate Python operation declarations

Run `planfi ops python NAME` to emit dependency-free Python 3.11+ `TypedDict` declarations for `Request`, `Result`, and `Response` directly from the installed CLI without opening a household database, or run `planfi ops python -all` / `planfi ops python -domain DOMAIN` to emit a bundled module with an `OperationMap` covering all operations or one domain:

```sh
planfi ops python set-opening-cash > set_opening_cash.py
planfi ops python -domain quotes > planfi_quotes.py
planfi ops python -all > planfi_ops.py
```

The emitted `USD` and `CurrencyAmount` types match the bundled thin client in [sdk/python/planfi_client.py](../sdk/python/planfi_client.py). Use `planfi --json ops python NAME` (or `-all` / `-domain DOMAIN`) to wrap the generated source text in the standard `apiVersion: 1` envelope.

## Compare multi-year retirement drawdown strategies

Run `planfi ops sample compare-retirement-strategy | planfi --json ops compare-retirement-strategy` (inline, no `--db` required) or pass `{"scenario":"…","strategies":[…]}` with `--db FILE` to compare 1–8 multi-year withdrawal orders (`taxable_first`, `pretax_first`, `pro_rata`), Roth conversion ladders, RMDs, IRC §86 Social Security taxation, 2-year Medicare IRMAA lookback, and ACA 400% FPL cliffs. Unlike monthly `ops forecast`, `compare-retirement-strategy` uses a deterministic 7-step annual calendar-year ledger with explicit `statutoryTaxYears` / `projectedTaxYears` lists and per-year `taxRuleBasis` tags (`statutory` vs. `projected_indexed`, `statutory_active` vs. 2029 `statutory_sunset` for the OBBBA senior deduction, `statutory_unindexed` for IRC §86 Social Security thresholds, and `CMS_2026`/`CMS_2027`/`projected_indexed`/`frozen_CMS_2027` for IRMAA). [Annual ledger rules, saved-scenario linkage and worked Case 3 results](invest-retirement-tax.md#compare-multi-year-retirement-drawdown-strategies)

## Operation reference

Each row gives the top-level JSON fields and the corresponding Go call. Result type names refer to the `planning` package. Use `ops schema NAME` for nested fields and constraints. The table lists the operations in this build. Check `ops catalog` on the binary your app runs.

### Forecasts

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `assess-spending-paths` | `startingBalance`, `withdrawals`, `paths` (optional `annualFee`, `cashAnnualRealReturn`, `cashFraction`, `equityAllocation`, `spendingPolicy`) | `planning.AssessSpendingPaths(ctx, planning.PathSeverityRequest{…})` | `PathSeverityResult` including `months`, `pathCount`, `distinctReturnSequences`, percentiles, and dynamic per-path spending metrics when `spendingPolicy` is set |
| `backtest` | `retirementBalance` plus constant (`annualSpending`, `currentAge`, optional `lifeExpectancy`, `includeMaxSafeSpending`, `safeSpendingFundingShare`) or dated `withdrawals` (optional `equityAllocation`, `cashFraction`, `cashAnnualRealReturn`, `annualFee`, `history`, `includeWindows`) | `planning.Backtest(ctx, req)` | `BacktestSummary` with `survivalRate`, `failureRate`, `confidence95Years`, `confidence99Years`, `cohortPercentiles`, `history` provenance, `hardestWindow`, and optional `maximumSafeAnnualSpending` and `windows` in typed USD |
| `calculate` | `calculator`, `input` | `planning.Calculate(ctx, req)` | `CalculateResult` with validated specialist `calculator` name and JSON `output` |
| `check-paycheck-pace` | `filingStatus` (`single`, `married_joint`, `married_separate`, `head_of_household`), `earners` (1–2 earners with `id`, `age`, `remainingPayPeriods`, `grossPerPaycheck`, `ytdGross`, `ytdFederalWithholding`, `currentFederalWithholdingPerPaycheck`, optional supplemental/Section 125, `k401`, `hsa`, `priorEmployer`), and optional `taxYear` (2026), `spouseAge`, `primarySpouseHsaFamilyShare`, other income/deductions/credits/estimated payments, `priorYear`, `requiredTaxTreatments`, `alertMaterialityUsd`, `taxPriorityOrder` | `planning.CheckPaycheckPace(ctx, req)` or `h.CheckPaycheckPace(ctx, req)` | `PaycheckPaceResult` with `status` (`complete` or `unsupported`), `federalTax`, IRC §6654 `safeHarbor`, per-earner W-4/401(k)/HSA pace in `earners`, optional `householdHsa`, optional `mandateGuidance` (`withholdingDriftMaterial`, `prioritizedPayrollBuckets`), optional `mandateApplied`, `warnings`, `exclusions`, `assumptions`, and `unsupportedElections` |
| `compare-529-funding` | Inline (`asOf`, `openingBalance`) or saved `accountId` (optional `asOf` and inline overrides), plus `years` (optional `k12ExpenseAtAsOfPrices`, `studentLoanRepayment`, `priorLifetimeStudentLoanRepayments`, `openingBasis`, `annualReturnBps`, `tuitionInflationBps`, `ordinaryFederalRateBps`, `liquidationPenaltyWaiverAmount`, `hybridLiquidation`, `rollover` with optional `scheduleYears`, `requiredTreatments`) | `planning.Compare529Funding(ctx, req)` or `h.Compare529Funding(ctx, req)` | `Education529ComparisonResult` with optional `account` provenance, annual `rows`, optional `capSummary`, leftover basis/earnings, `rollover` (with optional multi-year `schedule`), `liquidation`, optional `hybridLiquidation`, `issues`, and `exclusions` |
| `compare-charitable-giving` | `firstCalendarYear` (>= 2026), `years` (1–10), `annualGiving`, `ordinaryIncome`, and `filingStatus` or saved `scenarioId` (optional `bunchYears`, `taxpayerBirthDates`, `longTermCapitalGains`, `otherNetInvestmentIncome`, `socialSecurityBenefits`, `stateAndLocalTaxesPaid`, `otherItemizedDeductions`, `priorCashCarryforward`, `priorLtcgLotCarryforward`, inflation/IRMAA fields, inline `appreciatedLots` or household `asOf` + `includeHouseholdBrokerageLots` / `brokerageAccountIds`, inline `traditionalIras` / `iraAccountIds`, `requiredTaxTreatments`) | `planning.CompareCharitableGiving(ctx, req)` or `h.CompareCharitableGiving(ctx, req)` | `CharitableGivingComparisonResult` with `status`, `rulesBasis`, `baseline`, `recommendedStrategy`, ranked `strategies` (`annual_cash`, `appreciated_lots`, `cash_daf_bunching`, `appreciated_lots_daf_bunching`, `qcd`), optional `householdValuation`, and `unsupportedElections` |
| `compare-healthcare-bridge` | Inline bridge inputs (`coverageStartMonth`, `medicareStartMonth`, `state`, `householdSize`, `filingStatus`, `ordinaryIncome`, `marketplace`) or saved `scenario` (optional `additionalMagi`, `annualIncome`, `cobra`, `cashFlow`, `sensitivityYear`, `magiDeltas`, `futureRulesPolicy`, `requiredTreatments`) | `planning.CompareHealthcareBridge(ctx, req)` or `h.CompareHealthcareBridge(ctx, req)` | `HealthcareBridgeResult` with `status`, `strategies` (`aca_immediate`, optional `cobra_first`), `comparison`, `magiSensitivity` (7-tier `fplThresholds`, `cliff400Fpl`, `points`), `warnings`, `issues`, and `exclusions` |
| `compare-hsa-strategy` | Inline HSA inputs (optional `spouse` for Form 8889 joint family split, `lastMonthRule`, and `medicarePartAEffectiveMonth`), saved `hsaAccountId` (auto-sums unarchived unreimbursed HSA receipts when `existingUnreimbursedReceipts` is omitted; explicit `$0.00` overrides), or saved `scenario`, plus `horizonYears`, alternative return/yield/tax rates, and `terminalWithdrawalKind` | `planning.CompareHSAStrategy(ctx, req)` or `h.CompareHSAStrategy(ctx, req)` | `HSAStrategyComparisonResult` with `status`, `contributions`, `spendNow`, `investAndDefer`, `netAdvantage`, `breakEvenYear`, `years`, `issues`, and `exclusions` |
| `compare-inherited-ira` | Inline (`accountType`, `priorDecemberBalance`) or saved `accountId`, plus `ownerBirthDate`, `ownerDeathDate`, `beneficiaryClass` (optional `beneficiaryBirthDate`, `annualReturnBps`, `firstCalendarYear`, `years`, `specialCircumstances`) | `planning.CompareInheritedIRA(ctx, req)` or `h.CompareInheritedIRA(ctx, req)` | `InheritedIRAResult` with `status`, `ruleSummary`, three `schedules` (`minimum_only`, `level_10_year`, `lump_sum_year_10`), and `unsupportedElections` |
| `compare-pension-elections` | `commencementYear` (2026–2100), `primary` (`birthDate`, `deathAge`), `options` (1–8 annuity tiers with `id`, `monthlyBenefit`, optional `label`, `survivorPctBps`, `colaBps`), and optional `spouse`, `lumpSum`, `includeTaxableCashOut`, `separatedAtOrAfterAge55`, `benchmarkOptionId`, `longevityPairs` (1–25), `annualReturnBps`, `discountRateBps`, `inflationBps`, `terminalPretaxTaxRateBps`, `otherOrdinaryIncome`, `survivorOtherOrdinaryIncome`, `otherOrdinaryIncomeIndexed`, `includeYearlySchedule`, `specialCircumstances` | `planning.ComparePensionElections(ctx, req)` | `PensionElectionResult` with `status` (`complete` or `unsupported`), `ruleSummary`, IRS Table 4 `actuarialSummary`, `baseline`, `longevityMatrix`, `forecastInputs`, `assumptions`, `exclusions`, and `unsupportedElections` |
| `compare-plans` | `baseline`, `alternative` (optional `options`) | `planning.ComparePlansWithOptions(ctx, baseline, alternative, options)` | `DecisionComparison` with `baseline`, `alternative`, `alternativeMinusBaseline` |
| `compare-retirement-strategy` | Inline `household` (`firstCalendarYear`, `years`) or saved `scenario`, plus `strategies` (1–8) and optional `taxableBasis`, `inflationBps`, `healthcareInflationBps`, `irmaaIndexing`, `priorMagi`, `medicare`, `aca`, `terminalTaxRates`, `requiredTaxTreatments` | `planning.CompareRetirementStrategy(ctx, req)` or `h.CompareRetirementStrategy(ctx, req)` | `RetirementStrategyResult` with `status`, `statutoryTaxYears`, `projectedTaxYears`, `terminalTaxRates`, `strategies` (summaries, `deltaVsBaseline`, annual `years` with `taxRuleBasis`), `issues`, and `exclusions` |
| `compare-rmd-schedule` | `firstCalendarYear`, `years`, plus `scenarioId`, `accountIds` (with `ownerBirthDate`), and/or inline `accounts` (optional `ownerId`, `qcdElections`, `includeSavedQcds`, `specialCircumstances`) | `planning.CompareRMDSchedule(ctx, req)` or `h.CompareRMDSchedule(ctx, req)` | `RMDScheduleResult` with `status`, `rows`, `totals` (`baseline`, `withQcd`), and `unsupportedElections` |
| `compare-roth-conversions` | `plan` or saved `scenario` (with optional `accountIds` and `expectedRevisions`), `sourceId`, `destinationId`, `month` (optional `amounts`, `preferentialIncome`, `netInvestmentIncome`, `requiredTaxTreatments`) | `planning.CompareRothConversions(ctx, req)` or `h.CompareRothConversions(ctx, req)` | `RothConversionComparisonResult` with `status`, `thresholds`, `candidates` (including optional `preferentialTax`/`deltaPreferentialTax` and `niitMagi`/`niitTax`/`deltaNiitTax`), `issues`, and `exclusions` |
| `compare-social-security-claiming` | `spouses` (2 insured workers) or saved `scenario`, optional `claimPairs`, `annualRealDiscountRate`, `specialCircumstances` | `planning.CompareSocialSecurityClaiming(ctx, req)` or `h.CompareSocialSecurityClaiming(ctx, req)` | `SocialSecurityClaimingResult` with `valuationMonth`, `pairs`, `bestPair`, and `forecastInputs` |
| `forecast` | Bare Plan (12 months), or `plan` and `months` | `planning.Forecast(ctx, plan, months)` | Monthly rows with `month`, `netWorth`, `liquidNetWorth`, `cash` |
| `forecast-summary` | Bare Plan (12 months), or `plan` and `months` | `planning.Forecast(ctx, plan, months)` then `planning.SummarizeForecast(rows)` | `ForecastSummary` with funding, liquidity and cash shortfalls |
| `investment-target` | `initialBalance`, `targetBalance`, `months`, `annualReturn` (optional `annualFee`, `annualInflation`, `scheduledDeposits`) | `planning.InvestmentTarget(ctx, planning.InvestmentTargetRequest{…})` | `InvestmentTargetResult` with `targetAtHorizon`, `monthlyContribution`, `projectedBalance` |
| `plan-529-superfunding` | `taxYear`, `contributionPerBeneficiary` (optional `giftSplitting`, `beneficiaryCount`, `otherAnnualGiftsPerBeneficiary`, `requiredTreatments`) | `planning.Plan529Superfunding(ctx, req)` | `Education529SuperfundingResult` with Form 709 5-year election amounts, years 1–5 `annualSchedule`, IRC §529(c)(4)(C) `estateInclusionSchedule`, `issues`, and `exclusions` |
| `replay-forecast` | The complete `ForecastReceipt` object | `planning.ReplayForecast(ctx, receipt)` | Verified monthly rows, recalculated offline |
| `simulate-spending-paths` | `startingBalance`, `withdrawals`, `seed`, `pathCount` (optional `annualFee`, `blockMonths`, `cashAnnualRealReturn`, `cashFraction`, `equityAllocation`, `history`, `spendingPolicy`) | `planning.SimulateSpendingPaths(ctx, planning.SeededSpendingRequest{…})` | `SeededSpendingResult` including `algorithm`, `seed`, `blockMonths`, and `assessment` |
| `validate-forecast` | Bare Plan (12 months), or `plan` and `months` | `json.Unmarshal(rawPlan, &plan)` then `planning.ForecastNotes(plan)` | `valid`, `months`, and an array of modeling `notes` |

### Scenarios and Reviews

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `archive-scenario` | `scenario`, `revision` | `h.ArchiveScenario(ctx, id, revision)` | `ScenarioInfo` with `scenario`, `name`, `revision`, `archived` |
| `compare-scenarios` | `baseline`, `alternative`, `months` | `h.CompareScenarios(ctx, baseline, alternative, months)` | `ForecastComparison` with `baseline`, `alternative`, `alternativeMinusBaseline` |
| `create-scenario` | `scenario`, `plan` | `info, err := h.CreateScenario(ctx, id, plan)` | `{"scenario":"…","revision":"1"}` on creation |
| `edit-scenario` | `scenario`, `revision`, `path`, `value` | `h.EditScenario(ctx, id, revision, path, value)` | `ScenarioInfo` with `scenario`, `name`, `revision`, `archived` |
| `extract-scenario` | `scenario` | `h.ExtractScenario(ctx, id)` | `Plan` |
| `fork-scenario` | `source`, `target`, `revision` | `h.ForkScenario(ctx, source, target, revision)` | `ScenarioInfo` with `scenario`, `name`, `revision`, `archived` |
| `get-scenario` | `scenario` | `h.GetScenario(ctx, id)` | `ScenarioRecord` with the saved plan, revision and selected cash source |
| `household-changes` | Optional `since` (`HouseholdState`) | `h.StateChanges(ctx, planning.HouseholdChangesRequest{…})` | `HouseholdChangesResult` with `state`, `fullResyncRequired`, `changedDomains`, and exact changed/removed scenario IDs, account IDs, and budget keys |
| `household-opportunity-brief` | `asOf` (optional `scenario`, `alertMaterialityUsd`, `quietMode`, `includeSuppressed`, `cashCalendar`, `rothConversion`, `debtPayoff`, `mortgageRefinance`, `rmd`, `socialSecurity`, `education529`, `hsaStrategy`, `healthcareBridge`, `householdRisk`) | `h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{…})` | `OpportunityBriefResult` with `snapshotDigest`, 12 canonical `sections` with explicit completeness status (including `household_risk` at index 11), urgency-ranked `opportunities` (with optional `belowMateriality` flag, never summing heterogeneous dollar units across domains), optional `mandateApplied`, and optional `quietSummary` / `suppressedOpportunities`. [Worked example](operations-forecasts.md#read-a-unified-household-opportunity-brief) |
| `household-state` | `{}` | `h.StateSummary(ctx)` | Deterministic per-domain counts and digests across `budget`, `bank`, `envelopes`, `loans`, `scenarios`, `accounts` (including `v1/valuation`), `quotes`, `currency`, `reference`, `reviews`, `householdEntities`, `estateInstruments`, `ownershipEdges`, `documents` (current state only), `advisors` (current state only), `otherAssets` (current state only), `insurancePolicies` (current state only), `householdMandate` (current state only), `changeProposals` (current state only), `decisionRecords` (current state only), `exceptionStates` (current state only), and `monthlyCloses` (current state only), plus `budgetCursor`, `reportingCurrency`, optional `latestQuoteAsOf`, and scenario/account revision maps. [Multi-domain sync guide](household-sync.md) |
| `list-scenarios` | Optional `includeArchived` | `h.ListScenarios(ctx, includeArchived)` | Array of `ScenarioInfo` values with `scenario`, `name`, `revision`, `archived` |
| `review` | `scenario`, `asOf` | `h.Review(ctx, scenario, asOf)` | `scenario`, `asOf`, `engineVersion`, `cashSource`, `netWorth`, `liquidNetWorth`, `cash`, `stocks`, `warnings` |
| `saved-backtest` | `scenario`, `months`, optional `accountIds`, `expectedRevisions`, `expectedSourceVersion`, `withdrawalMode` (`constant` or `scenario_net`), `annualSpending`, `equityAllocation`, `cashFraction`, `cashAnnualRealReturn`, `annualFee` | `h.Backtest(ctx, req)` | `SavedBacktestResult` with resolved opening liquid net worth, cash/history/quote provenance, and rolling historical `BacktestSummary` |
| `saved-forecast` | `scenario`, `months` | `h.Forecast(ctx, id, months)` | Monthly `MonthBalance` rows using saved quotes, history and any linked Budget cash |
| `saved-forecast-receipt` | `scenario`, `months` (optional `accountIds`, `brokerageAllocation`, `cardLiabilities`, `expectedRevisions`, `expectedSourceVersion`, `loanLiabilities`, `reimbursementClaims`) | `h.ForecastWithReceipt(ctx, id, months)` or `h.ForecastWithAccountsReceipt(ctx, planning.InventoryForecastRequest{…})` | `ForecastReceipt` with monthly rows, resolved inputs and source versions |
| `saved-forecast-summary` | `scenario`, `months` | `h.Forecast(ctx, id, months)` then `planning.SummarizeForecast(rows)` | `ForecastSummary` with funding, liquidity and cash shortfalls |
| `saved-spending-paths` | `scenario`, `months`, `seed`, `pathCount`, optional `accountIds`, `expectedRevisions`, `expectedSourceVersion`, `withdrawalMode`, `monthlyWithdrawal`, `blockMonths`, `equityAllocation`, `cashFraction`, `cashAnnualRealReturn`, `annualFee`, `spendingPolicy` | `h.SimulateSpendingPaths(ctx, req)` | `SavedSpendingPathsResult` with resolved opening liquid net worth, provenance and seeded `SeededSpendingResult` |
| `use-budget-cash` | `scenario`, `action`, current `revision` for changes, optional `month` for cash selection | `h.UseBudgetCash(ctx, planning.BudgetCashRequest{…})` | Committed scenario revision, link state and dated Budget cash evidence in typed USD |
| `verify-household` | `{}` | `h.Verify(ctx)` | Read-only `HouseholdVerification` with `valid`, `schemaVersion`, logical collection `records` counts, and deterministic `issues` (`invalid_json`, `invalid_key`, `orphan_reference`, `tombstone_current_mismatch`) across all collections without mutating state |

#### Unified Household Opportunity Brief (`household-opportunity-brief`)

`household-opportunity-brief` evaluates all 12 canonical planning domains inside one read-only snapshot transaction (`snapshotDigest`) and ranks actionable items by urgency tier without ever summing heterogeneous dollar units across domains:

- **Optional top-level `scenario` selector**: Supply `scenario` to bind scenario-backed domains (`roth_conversion`, `rmd_qcd`, `social_security`, `hsa_strategy`, `healthcare_bridge`) to one active scenario; an unknown or archived explicit ID fails with `not_found` at `/scenario`. When `scenario` is omitted, PlanFi selects active `"default"` if present, otherwise the sole active scenario. If two or more non-default active scenarios exist, scenario-backed domains report `insufficient_input` with diagnostic `ambiguous_scenario` while non-scenario domains still evaluate normally.
- **12-domain DB auto-hydration**: Passing only `{"asOf":"YYYY-MM-DD"}` automatically hydrates every configured domain from saved household records:
  - `cash_calendar` and `bill_variance` from Budget opening cash, schedules, and imported bank postings;
  - `tax_loss_harvesting` from taxable brokerage lots and saved market quotes;
  - `debt_payoff` and `mortgage_refinance` from active `LenderLoan` records (subtracting elapsed months between origination `date` and `asOf` when deriving remaining term and PMI months from saved defaults);
  - `education_529` from active saved `529` accounts (checking statutory 15-year `openedOn` seasoning and basis evidence);
  - `hsa_strategy` from saved `hsa` accounts, unreimbursed HSA receipts, and scenario `hsaRetirement` / `householdBenefits` assumptions;
  - `roth_conversion`, `rmd_qcd`, `social_security`, and `healthcare_bridge` from the resolved saved scenario (`householdRmd`, `socialSecurity`, `lifeEvents`, `marketplaceCoverage`) and eligible retirement inventory;
  - `household_risk` (12th canonical section, `sections[11]`, `detailOp: "assess-household-risk"`) activates DB-natively whenever at least one active unexpired `InsurancePolicy` exists as of `asOf` or `householdRisk` is supplied, ranking emergency runway shortfalls at Priority Rank 1 (`liquidity_risk`, after cash overdrafts/breaches) and term-life expiry, life coverage gap, umbrella liability gap, and equity concentration breaches at Priority Rank 6 (`risk_protection`). When zero active policies exist and `householdRisk` is omitted, `sections[11]` emits `status: "insufficient_input"`, `opportunityCount: 0`, and diagnostic `not_configured` with zero disruption to sections `0..10` or prior opportunity items.
- **Inline override precedence**: Supplying any per-domain request object (`cashCalendar`, `rothConversion`, `debtPayoff`, `mortgageRefinance`, `rmd`, `socialSecurity`, `education529`, `hsaStrategy`, `healthcareBridge`, `householdRisk`) overrides DB auto-hydration for that domain only; omitted domains continue to auto-hydrate from the same read-only snapshot. For example, passing a `mortgageRefinance` offer with `loanId` pairs the inline offer terms with the saved loan's elapsed-month adjusted remaining term and PMI months.
- **Completeness statuses and missing-data diagnostics**: Each section reports an explicit `status` and deterministic `diagnostics` codes rather than silently omitting gaps or treating missing data as zero:
  - `ready`: domain evaluated completely from saved or inline inputs.
  - `incomplete`: partial data prevented a complete household-wide total (for example, `partial_loan_terms` when some active loans lack `defaultApr`/`defaultMinPayment`; headline value is omitted as unknown).
  - `insufficient_input`: required configuration or evidence is missing (including diagnostic code `not_configured` when neither saved records nor inline input exist, `missing_refinance_offer`, `ambiguous_scenario`, or `missing_hsa_strategy_assumptions`).
  - `not_applicable`: domain is configured but produces no applicable action as of `asOf` (for example, `no_outstanding_debt`, `zero_529_balance`, or `account_under_15_years`).
  - `unsupported`: inputs cross a modeled statutory or engine boundary (for example, `unsupported_tax_year` or `scenario_rmd_during_bridge`).

### Budget and Cash Calendar

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `bill-variance` | `month` (optional `throughMonth`, `asOf`, `dateWindowDays`) | `h.BillVariance(ctx, planning.BillVarianceRequest{…})` | `BillVarianceReport` with `evidenceStatus`, `bankPostingCount`, `latestPostingDate`, totals, `items` (including `matchedFitIds`), `unmatchedRecurring`, and `priceDrift`. [Worked example](operations-budget.md#compare-scheduled-bills-against-bank-postings) |
| `budget-calendar` | `month`, `reserveFloor` (optional `throughMonth`) | `h.CashCalendar(ctx, planning.CashCalendarPeriod{…})` | Daily cash calendar including saved cards, transfers, overrides and reconciliations |
| `budget-month` | `month` | `h.MonthlyBudget(ctx, month)` | Calendar flows, opening, closing, closing source, covered interval and optional reconciliation |
| `budget-records` | `{}` | `h.BudgetRecords(ctx)` | Opening cash and schedules with their current write revisions (deprecated alias for `list-budget-records`) |
| `compare-retirement-spending` | `scenario`, `months`, `cashFloor`, `annualSpending` (optional `observedBaseline`) | `h.CompareRetirementSpending(ctx, planning.SpendingChoicesRequest{…})` | `SpendingChoicesResult` including `retirementSpendingMonths`, `scenario`, `revision` |
| `delete-entry` | `id`, `revision` | `h.DeleteEntry(ctx, id, revision)` | Deleted entry’s `id` |
| `detect-recurring-charges` | optional `asOf`, `lookbackMonths`, `destination`, `includeScheduled` | `h.DetectRecurringCharges(ctx, planning.DetectRecurringChargesRequest{…})` | `DetectRecurringChargesReport` with `evidenceStatus`, `scannedPostingCount`, `suppressedScheduled`, `candidates` (cadence, price creep in exact cents and bps, annualized run-rate, next expected date), and annualized totals. [Worked example](operations-budget.md#detect-unscheduled-recurring-charges) |
| `investable-surplus` | `date`, `throughDate`, `accountId`, `reserveFloor`, `shareBps` (optional `fundingSource`) | `h.InvestableSurplus(ctx, planning.InvestableSurplusRequest{…})` | Transfer quote with `readiness`, `cashObservation`, `cashCoverage`, and `cardInputs`. [Worked example](operations-budget.md#quote-a-one-time-transfer-to-a-brokerage) |
| `list-budget-records` | `{}` | `h.BudgetRecords(ctx)` | Opening cash and schedules with their current write revisions |
| `list-cards` | `{}` | `h.ListCards(ctx)` | Array of `SavedCard` values ordered by ascending `id` including optional autopay and holder metadata |
| `month-end-sweep-review` | `month`, `throughDate`, `shareBps` (optional `reserveFloor` when hydrated from an active `HouseholdMandate`, `quoteDate`, `accountId`, `fundingSource`) | `h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{…})` | Read-only month-end close, automatic next-open-month quote date, outstanding statements, missing inputs, reserve breakdown, optional `InvestableSurplusResult`, and optional `mandateApplied`. [Worked example](operations-budget.md#review-a-month-end-brokerage-sweep) |
| `project-account-cash` | `month`, `accounts` (optional `throughMonth`, `transfers`) | `planning.ProjectAccountCash(ctx, planning.AccountCashRequest{…})` | Daily balances and reserve breaches by account plus combined cash. [Worked example](cash-calendar.md#will-the-account-paying-rent-have-enough-cash) |
| `project-cash-calendar` | `month`, `reserveFloor`, `entries` (optional `openingCash`, `throughMonth`) | `planning.ProjectCashCalendar(ctx, planning.CashCalendarRequest{…})` | Daily cash postings, balance evidence and reserve breaches without storage |
| `reconcile-month` | `month`, `actual` (optional `revision`) | `h.ReconcileMonth(ctx, month, actual, revision)` | `BudgetMonth` with the confirmed balance and reconciliation revision |
| `retirement-spending-baseline` | `firstMonth`, `lastMonth`, `destinations`, `categories` | `h.RetirementSpendingBaseline(ctx, planning.RetirementSpendingBaselineRequest{…})` | `RetirementSpendingBaselineResult` with `status`, `categories`, `months`, `observedNet` |
| `save-card` | `id`, `name`, `closingDay`, `paymentDay` (optional `autopayAccountId`, `primaryHolderEntityRef`, `authorizedUserEntityRefs`, `revision`) | `h.SaveCard(ctx, planning.SaveCardRequest{…})` | `SavedCard` with schedule fields, optional holder/autopay metadata, and write revision. [Worked example](operations-budget.md#manage-card-schedules-and-statements) |
| `save-card-statement` | `cardId`, `paymentMonth`, `amount` (optional `purchaseDate`, `purchaseAmount`, `extraordinaryAmount`, `revision`) | `h.SaveCardStatement(ctx, planning.SaveCardStatementRequest{…})` | `SavedCardStatement` with preserved `statementCloseDate`, `paymentDate`, typed USD amounts, and write revision. [Worked example](operations-budget.md#manage-card-schedules-and-statements) |
| `save-entry` | `entry` (optional `entry.obligationMeta`, `revision`) | `h.SaveEntry(ctx, entry, revision)` | Write revision |
| `set-bill-override` | `id`, `month`, `revision`, and either `amount` or `clear: true` | `h.SetBillOverride(ctx, planning.BillOverrideRequest{…})` | Write revision |
| `set-opening-cash` | `date`, `amount` (optional `revision`) | `h.SetOpeningCash(ctx, date, amount, revision)` | Write revision |
| `sinking-fund-targets` | `date` (optional `horizonMonths`) | `h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{…})` | Read-only steady-state and catch-up monthly sinking-fund accruals, shared-category reserve allocation, and cash-flow shock alerts for quarterly/annual bills. [Worked example](operations-budget.md#track-non-monthly-bill-sinking-fund-targets) |
| `upcoming-card-statements` | `paymentMonth` | `h.UpcomingCardStatements(ctx, paymentMonth)` | Statement close date, payment date and booking status for each saved card. [Worked example](budget.md#check-when-card-statements-close) |

### Bank Statements and Reconciliation

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `apply-merchant-rules` | optional `destination`, `fromDate`, `throughDate`, `ruleIds`, `scope`, `ruleSetRevision`, `snapshotRevision` | `h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{…})` | `MerchantRuleApplyResult` with `scope`, `ruleSetRevision`, `snapshotRevision`, counts, `applied`, `rows` |
| `attribute-bank-posting` | `destination`, `fitId`, `revision`, `allocations` | `h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{…})` | `AttributedBankPosting` including `destination`, `fitId`, `revision` |
| `bank-correction-history` | `destination`, `fitId` | `h.BankCorrectionHistory(ctx, planning.BankCorrectionHistoryRequest{…})` | Array of `BankCorrectionEvidence` values including `id`, `originalFitId`, `targetFitId` |
| `bank-reconciliations` | `destination` | `h.BankReconciliations(ctx, destination)` | Array of `BankReconciliation` values including `destination`, `date`, `bankClose` (deprecated alias for `list-bank-reconciliations`) |
| `bank-register-changes` | `destination` (optional `cursor`) | `h.BankRegisterChanges(ctx, planning.BankRegisterChangesRequest{…})` | `BankRegisterChangesResult` with `cursor`, `upserts`, `removed` |
| `bank-transfers` | `{}` | `h.BankTransfers(ctx)` | Array of `BankTransfer` values with `id`, `status`, `from`, `to` (deprecated alias for `list-bank-transfers`) |
| `export-bank-journal` | `destination`, `opening`, `through`, `bankClose` | `h.ExportBankJournal(ctx, planning.BankJournalRequest{…})` | `BankJournal` with `journal`, `closing`, `postingCount` |
| `finish-bank-reconciliation` | `destination`, `date` (optional `bankClose`, `clearedFitIds`, `opening`) | `h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{…})` | `BankReconciliation` including `destination`, `date`, `bankClose` |
| `import-bank-statement` | `bankId`, `accountId`, `destination`, `statement` (optional `allocations`, `confirmCorrections`, `csvMapping`, `csvReferences`, `csvSourceId`, `loanCorrections`, `matches`, `ruleSetRevision`, `transfers`) | `h.ImportBankStatement(ctx, planning.BankStatementRequest{…})` | `BankStatementResult` with `ruleSetRevision`, `destination`, `rows`, `ready` |
| `list-bank-reconciliations` | `destination` | `h.BankReconciliations(ctx, destination)` | Array of `BankReconciliation` values including `destination`, `date`, `bankClose` |
| `list-bank-transfers` | `{}` | `h.BankTransfers(ctx)` | Array of `BankTransfer` values with `id`, `status`, `from`, `to` |
| `list-merchant-rules` | `{}` | `h.MerchantRules(ctx)` | Array of `MerchantRule` values with `id`, `payeeContains`, `category` |
| `merchant-rules` | `{}` | `h.MerchantRules(ctx)` | Array of `MerchantRule` values with `id`, `payeeContains`, `category` (deprecated alias for `list-merchant-rules`) |
| `pair-bank-transfers` | `pairs` (array of `transferId`, optional `cardPayment`, `debit`, `credit` leg refs with `destination`, `fitId`, `revision`) | `h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{…})` | `PairBankTransfersResult` with `pairedCount` and `transfers` (revisions, `alreadyPaired`, and `BankTransfer`) |
| `preview-bank-reconciliation` | `destination`, `date` (optional `bankClose`, `clearedFitIds`, `opening`) | `h.PreviewBankReconciliation(ctx, planning.BankReconciliationRequest{…})` | `BankReconciliation` including `destination`, `date`, `bankClose` |
| `preview-bank-statement` | `bankId`, `accountId`, `destination`, `statement` (optional `allocations`, `confirmCorrections`, `csvMapping`, `csvReferences`, `csvSourceId`, `loanCorrections`, `matches`, `ruleSetRevision`, `transfers`) | `h.PreviewBankStatement(ctx, planning.BankStatementRequest{…})` | `BankStatementResult` with `ruleSetRevision`, `destination`, `rows`, `ready` |
| `preview-bank-transfer-matches` | optional `maxDayDelta`, `destinations`, `startDate`, `endDate` | `h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{…})` | `BankTransferMatchPreviewResult` with `maxDayDelta`, `unambiguousCount`, `ambiguousCount`, and `candidates` |
| `preview-merchant-rules` | optional `destination`, `fromDate`, `throughDate`, `ruleIds`, `scope`, `ruleSetRevision`, `snapshotRevision` | `h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{…})` | `MerchantRuleApplyResult` with `scope`, `ruleSetRevision`, `snapshotRevision`, counts, `ready`, `rows` |
| `delete-merchant-rule` | `id`, `revision` | `h.DeleteMerchantRule(ctx, id, revision)` | `DeletedRecord` with the removed rule `id` |
| `save-manual-posting` | `id`, `destination`, `date`, `payee`, `amount` (optional `category`, `allocations`, `revision`) | `h.SaveManualPosting(ctx, planning.ManualPostingRequest{…})` | `AttributedBankPosting` with `revision` and `allocations` |
| `void-manual-posting` | `id`, `destination`, `revision` | `h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{…})` | `DeletedRecord` with the voided posting `id` |
| `save-merchant-rule` | `id`, `payeeContains`, `category` (optional `destination`, `disabled`, `revision`) | `h.SaveMerchantRule(ctx, planning.MerchantRule{…})` | `MerchantRule` with `id`, `payeeContains`, `category` |

### Category Envelopes

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `apply-envelope-funding` | `date` (optional `batchId`, `priorities`, `shortfallPolicy`, `expectedRevisions`) | `h.ApplyEnvelopeFunding(ctx, planning.ApplyEnvelopeFundingRequest{…})` | `ApplyEnvelopeFundingResult` with `batchId`, `totalApplied`, persisted `moves`, and post-apply `envelopes`. [Worked example](walkthroughs/monthly-envelope-funding.md) |
| `category-envelopes` | `date` | `h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{…})` | `EnvelopeReport` including `cardPaymentReserve`, `date`, `cash` |
| `category-spending` | `month` | `h.CategorySpending(ctx, planning.CategorySpendingRequest{…})` | `CategorySpendingReport` including `month`, `categories`, `postings` |
| `category-spending-plan` | `month`, `category` | `h.CategorySpendingPlan(ctx, planning.CategorySpendingPlanRequest{…})` | `CategorySpendingPlanReport` including `month`, `category`, `target` |
| `move-category-funds` | `id`, `date`, `amount` (optional `from`, `to`) | `h.MoveCategoryFunds(ctx, planning.CategoryMove{…})` | `EnvelopeReport` including `cardPaymentReserve`, `date`, `cash` |
| `preview-envelope-funding` | `date` (optional `priorities`, `shortfallPolicy`, `expectedRevisions`) | `h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{…})` | Read-only `EnvelopeFundingResult` with `availableBefore`, `availableAfter`, `cardPaymentReserve`, `targetRevisions`, prioritized `items`, and totals. [Worked example](walkthroughs/monthly-envelope-funding.md) |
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
| `import-brokerage-statement` | `account`, `revision`, `statement` (optional `csvPreset`, `csvMapping`, `securityAliases`, `lotReliefPolicy`, `lotSelections`, `rowReferences`) | `h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{…})` | `BrokerageStatementResult` with `account`, `revision`, optional `csvPreset`, `ready`, `rows`, optional `positionReconciliation`, `appliedCount`, `duplicateCount` |
| `investment-valuations` | `account` | `h.InvestmentValuations(ctx, account)` | Array of `InvestmentAccountDetail` values including `account`, `revision`, `itemizedValue` (deprecated alias for `list-investment-valuations`) |
| `list-investment-accounts` | Optional `asOf`, `institution`, `kind`, `owner`, `search` | `h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{…})` | `InvestmentInventory` with `accounts`, `byInstitution`, `knownBalanceTotal`, `unknownBalanceCount` |
| `list-investment-valuations` | `account` | `h.InvestmentValuations(ctx, account)` | Array of `InvestmentAccountDetail` values including `account`, `revision`, `itemizedValue` |
| `portfolio-performance` | `accountIds`, `from`, `through` (optional `benchmark`, `securityAttribution`) | `h.PortfolioPerformance(ctx, planning.PortfolioPerformanceRequest{…})` | `PortfolioPerformanceResult` including `from`, `through`, `timing` |
| `post-brokerage-dividend` | `account`, `revision`, `dividend` | `h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{…})` | `InvestmentAccountDetail` including `account`, `revision`, `itemizedValue` |
| `post-brokerage-interest` | `account`, `revision`, `interest` | `h.PostBrokerageInterest(ctx, planning.PostBrokerageInterestRequest{…})` | `InvestmentAccountDetail` including `account`, `revision`, `itemizedValue` |
| `post-brokerage-split` | `account`, `revision`, `split` | `h.PostBrokerageSplit(ctx, planning.PostBrokerageSplitRequest{…})` | `InvestmentAccountDetail` including `account`, `revision`, `itemizedValue` |
| `post-brokerage-trade` | `account`, `revision`, `trade` | `h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{…})` | `InvestmentAccountDetail` including `account`, `revision`, `itemizedValue` |
| `preview-brokerage-statement` | `account`, `revision`, `statement` (optional `csvPreset`, `csvMapping`, `securityAliases`, `lotReliefPolicy`, `lotSelections`, `rowReferences`) | `h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{…})` | `BrokerageStatementResult` with `account`, `revision`, optional `csvPreset`, `ready`, `rows`, optional `positionReconciliation`, `appliedCount`, `duplicateCount` |
| `rebalance-with-accounts` | `accountIds`, `filingStatus`, `ordinaryTaxableIncome` (optional `targets` when hydrated from an active `HouseholdMandate`, `expectedRevisions`, `magi`, `rebalanceBandPct`, `taxYear`) | `h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{…})` | `InventoryRebalanceResult` with `sources`, `proposal`, and optional `mandateApplied` |
| `archive-equity-grant` | `id`, `revision` | `h.ArchiveEquityGrant(ctx, id, revision)` | `EquityGrantRecord` with `archived: true` and updated `revision` |
| `archive-hsa-receipt` | `id`, `revision` | `h.ArchiveHSAReceipt(ctx, id, revision)` | `HSAReceiptRecord` with `archived: true`, `unreimbursedAmount`, and updated `revision` |
| `archive-investment-account` | `id`, `revision` | `h.ArchiveInvestmentAccount(ctx, id, revision)` | `InvestmentAccountDetail` with `archived: true` and updated `revision` |
| `archive-other-asset` | `id`, `effectiveAt`, `expectedRevision` (optional `actorEntityId`, `sourceDocId`, `proposalId`) | `h.ArchiveOtherAsset(ctx, planning.ArchiveOtherAssetRequest{…})` | Tombstoned `VersionedEnvelope[OtherAsset]` with incremented `revision` |
| `get-equity-grant` | `id` | `h.GetEquityGrant(ctx, id)` | `EquityGrantRecord` including `grant` and `revision` |
| `get-other-asset` | `id` | `h.GetOtherAsset(ctx, id)` | Active `VersionedEnvelope[OtherAsset]` |
| `list-equity-grants` | Optional `owner`, `symbol`, `kind`, `includeArchived` | `h.ListEquityGrants(ctx, planning.EquityGrantFilter{…})` | Array of `EquityGrantRecord` sorted by ascending `grant.id` |
| `list-hsa-receipts` | Optional `hsaAccountId`, `unreimbursedOnly`, `includeArchived` | `h.ListHSAReceipts(ctx, planning.HSAReceiptFilter{…})` | Array of `HSAReceiptRecord` sorted by ascending `receipt.id` with derived `unreimbursedAmount` |
| `list-other-assets` | Optional `kind` | `h.ListOtherAssets(ctx, planning.ListOtherAssetsRequest{…})` | Array of active `VersionedEnvelope[OtherAsset]` ordered by ascending `id` |
| `project-equity-comp` | `grantId` or inline `grant`, `taxContext`, `event` (optional `requiredTaxTreatments`) | `planning.ProjectEquityComp(ctx, q)` or `h.ProjectEquityComp(ctx, q)` | `EquityCompProjectionResult` with `status`, `rulesVersion`, `issues`, `exclusions`, and kind-specific `rsuVest`, `isoExerciseHold`, `isoQualifyingSale`, or `esppSale` |
| `save-equity-grant` | `grant` (optional `revision`) | `h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{…})` | `EquityGrantRecord` including normalized `grant` and `revision` |
| `save-hsa-receipt` | `receipt` (optional `revision`) | `h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{…})` | `HSAReceiptRecord` including normalized `receipt`, `revision`, and `unreimbursedAmount` (enforces `serviceDate >= account.openedOn`) |
| `save-investment-account` | `account` (optional `nativeStatement`, `reconcileTrades`, `revision`) | `h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{…})` | `InvestmentAccountDetail` including `account`, `revision`, `itemizedValue` |
| `save-investment-flow` | `id`, `date`, `amount` (optional `fromAccount`, `kind`, `toAccount`) | `h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{…})` | `InvestmentFlow` with `id`, `date`, `amount` |
| `save-other-asset` | `payload`, `effectiveAt` (optional `expectedRevision`, `actorEntityId`, `sourceDocId`, `proposalId`) | `h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{…})` | Active `VersionedEnvelope[OtherAsset]` |
| `screen-tax-loss-harvesting` | `asOf` | `h.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{…})` | `ScreenTaxLossHarvestingResult` with `valuationStatus`, `grossLoss`, `purchaseCoverage`, `candidates`, `issues` |
| `evaluate-tax-loss-harvesting` | `taxYear`, `filingStatus`, `ordinaryIncome`, inline `lots` or saved `asOf` (optional gains, carryforwards, `otherNetInvestmentIncome`, `requiredTaxTreatments`) | `planning.EvaluateTaxLossHarvesting(ctx, q)` or `h.EvaluateTaxLossHarvesting(ctx, q)` | `EvaluateTaxLossHarvestingResult` with `baseline`, `withHarvest`, `taxSavings`, `ordinaryLossDeductionCap`, `lots`, `exclusions`, `issues` |
| `security-report` | `accountIds`, `from`, `through`, `completeRecords` (optional `view`) | `h.SecurityReport(ctx, planning.SecurityReportRequest{…})` | `SecurityReportResult` including `from`, `through`, `view` |
| `transfer-brokerage-lot` | `id`, `date`, `fromAccount`, `toAccount`, `fromRevision`, `toRevision`, `lotId`, `shares`, `price` | `h.TransferBrokerageLot(ctx, planning.BrokerageLotTransferRequest{…})` | `BrokerageLotTransferResult` with `fromAccount`, `toAccount`, `movement` |

#### Alternative assets, secret-rejection boundary, and net worth inclusion

Run `./planfi guide example other-assets-property-plumbing` (or read the [worked offline walkthrough](walkthroughs/other-assets-property-plumbing.md)) for a complete temporary-household workflow recording `OtherAsset` balances, testing BIP-39 secret rejection, linking per-house payment plumbing, and auditing two homes with `property-summary`.

- **Exact-cent valuations, observable `$0.00`, and unvalued completeness:** `OtherAsset` (`private_business`, `vehicle`, `boat`, `collectible`, `crypto_custody`, `note`) persists in C0 dual-table envelopes (`save-other-asset`, `get-other-asset`, `list-other-assets`, `archive-other-asset`) with optimistic `expectedRevision` locking and bi-temporal `asOf` replay. Supply `valuationUsd` and `valuedAsOf` together (`$0.00` is observable as known zero; optional `costBasisUsd` never enters net worth), or omit both so `household-currency-report` emits `missing-valuation` and withholds `netWorth` as `unknown` (`incomplete-inputs`) rather than coercing to `$0.00`. Valuations convert to reporting currency via `roundHalfAwayFromZero` and remain disjoint from `RealEstateProperty`, `InvestmentAccount`, and `EquityGrant` (zero replay delta when no `OtherAsset` exists). Active `OtherAsset` IDs resolve natively as C1 `other:<id>` targets in `audit-ownership`.
- **Offline secret-rejection boundary:** `save-other-asset` validates `custodyNote` and `name` offline before any write transaction and fails closed with `invalid_input`, an RFC 6901 pointer, a sanitized error message (never echoing secret tokens), and zero rows persisted on 12–24 word English BIP-39 phrases, 256-bit hex keys (`0x` or bare 64-hex), HD `xprv`/WIF/Nostr/age keys, PEM/PGP private key blocks, explicit seed/mnemonic/private-key labels, or unknown JSON fields such as `seedPhrase`. See [C3 storage schema v16 compatibility](storage.md#c3-alternative-and-private-assets-schema-v16).

### Quotes

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `list-quotes` | Optional `symbols` | `h.Quotes(ctx, symbols)` | Array of dated `QuoteObservation` values |
| `save-quotes` | `items` | `h.SaveQuotes(ctx, items)` | Normalized committed `QuoteObservation` items |

### Loans and Reimbursements

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `archive-lender-loan` | `id`, `revision` | `h.ArchiveLenderLoan(ctx, id, revision)` | `LenderLoan` with `archived: true` and updated `revision` |
| `archive-real-estate-property` | `id`, `revision` | `h.ArchiveRealEstateProperty(ctx, id, revision)` | `RealEstatePropertyRecord` with `archived: true` and updated `revision` |
| `compare-debt-payoff` | `asOf`, `extraMonthlyPayment`, `savedLoans` and/or `inlineLoans` | `h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{…})` / `planning.CompareDebtPayoff(ctx, q)` | `CompareDebtPayoffReport` comparing `baseline`, `avalanche` and `snowball` |
| `compare-debt-vs-invest` | `asOf`, `extraMonthlyPayment`, `expectedAnnualReturnBps`, `capitalGainsTaxRateBps`, `savedLoans` and/or `inlineLoans` (optional per-loan `marginalTaxDeductionRateBps`) | `h.CompareDebtVsInvest(ctx, planning.CompareDebtVsInvestRequest{…})` / `planning.CompareDebtVsInvest(ctx, q)` | `CompareDebtVsInvestReport` comparing `payDebtFirst` vs `investExtra` after-tax net worth, `netWorthDelta`, `winner`, and explicit `exclusions` |
| `compare-mortgage-refinance` | `asOf`, `loanId` or `currentBalance`, `currentAnnualRate`, `currentRemainingMonths`, `newAnnualRate`, `newTermMonths`, `closingCostMode`, `closingCosts`, `horizonMonths` (optional `currentMonthlyPI`, `discountPoints`, `cashOutAmount`, `appraisedValue`, `pmiDropRule`, `currentPMI`, `newPMI`, `annualOpportunityRate`, `federalTax`, `specialCircumstances`) | `planning.CompareMortgageRefinance(ctx, req)` or `h.CompareMortgageRefinance(ctx, req)` | `MortgageRefinanceResult` with `status`, `recordedPrincipal`, optional `netCashProceeds` / `newLtvBps` / `derivedNewPmiMonths`, `keep`, `refinance`, break-even/reversal months (including optional NPV and federal after-tax crossings/savings), and `atHorizon` / `atOldPayoff` / `atFullPayoff` |
| `get-loan-register` | `loanId`, `date` | `h.LoanRegister(ctx, planning.LoanRegisterRequest{…})` | `LoanRegisterReport` including `loan`, `date`, `payments` |
| `get-real-estate-property` | `id` | `h.GetRealEstateProperty(ctx, id)` | `RealEstatePropertyRecord` including `property` and `revision` |
| `list-lender-loans` | Optional `includeArchived` | `h.ListLenderLoans(ctx, planning.ListLenderLoansRequest{…})` | Array of `LenderLoan` sorted by ascending `id` |
| `list-real-estate-properties` | Optional `owner`, `kind`, `includeArchived` | `h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{…})` | Array of `RealEstatePropertyRecord` sorted by ascending `property.id` |
| `list-reimbursement-claims` | `date` (optional `claimIds`, `payer`) | `h.ReimbursementClaims(ctx, planning.ReimbursementClaimsRequest{…})` | `ReimbursementClaimsReport` with `date`, `claims`, `reviewedOutstanding` |
| `loan-register` | `loanId`, `date` | `h.LoanRegister(ctx, planning.LoanRegisterRequest{…})` | `LoanRegisterReport` including `loan`, `date`, `payments` (deprecated alias for `get-loan-register`) |
| `project-real-estate` | `propertyId` or inline `property`, `taxContext`, `sale` (optional `loanPayoffBalance`, `requiredTaxTreatments`) | `planning.ProjectRealEstate(ctx, q)` or `h.ProjectRealEstate(ctx, q)` | `RealEstateProjectionResult` with `status`, `rulesVersion`, `issues`, `exclusions`, and `projection` (basis, MACRS depreciation, §121 exclusion, §1250 recapture, LTCG, NIIT, loan payoff, and net proceeds) |
| `property-summary` | `asOf` (optional `propertyId`, `includeArchived`) | `h.PropertySummary(ctx, planning.PropertySummaryRequest{…})` | `PropertySummaryResult` with per-property §121 cost basis, redacted C2 documents, C1 titling, deduplicated mortgages/escrow/PMI, recurring bill run-rates, payment plumbing, and completeness gaps |
| `record-escrow-disbursement` | `loanId`, `id`, `date`, `category`, `amount` (optional `revision`) | `h.RecordEscrowDisbursement(ctx, planning.EscrowDisbursement{…})` | `EscrowDisbursement` including `loanId`, `id`, `date` |
| `record-loan-payment` | `loanId`, `principal`, `interest`, `destination`, `fitId`, `revision` (optional `escrow`) | `h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{…})` | `AttributedBankPosting` including `destination`, `fitId`, `revision` |
| `reimbursement-claims` | `date` (optional `claimIds`, `payer`) | `h.ReimbursementClaims(ctx, planning.ReimbursementClaimsRequest{…})` | `ReimbursementClaimsReport` with `date`, `claims`, `reviewedOutstanding` (deprecated alias for `list-reimbursement-claims`) |
| `save-lender-loan` | `id`, `date`, `principal` (optional `openingEscrow`, `propertyId`, `autopayAccountId`, `revision`) | `h.SaveLenderLoan(ctx, planning.LenderLoan{…})` | `LenderLoan` with `id`, `date`, `principal` and optional property/autopay links |
| `save-real-estate-property` | `property` (optional `property.costBasisAdjustmentUsd`, `revision`) | `h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{…})` | `RealEstatePropertyRecord` including normalized `property` and `revision` |
| `save-reimbursement-claim` | `claim`, `revision` (optional `void`) | `h.SaveReimbursementClaim(ctx, planning.SaveReimbursementClaimRequest{…})` | `SavedReimbursementClaim` with `claim`, `revision` |

#### Per-house payment plumbing and `property-summary` continuity audit

Run `./planfi guide example other-assets-property-plumbing` (or read the [worked offline walkthrough](walkthroughs/other-assets-property-plumbing.md)) to exercise per-house bill, card, and mortgage plumbing alongside `property-summary`.

- **Strictly optional zero-delta metadata:** Recurring expense Budget entries accept optional `obligationMeta` (`linkedPropertyId`, `provider`, strict 4-digit `accountNumberLast4`, `autopay`, `paymentMethodRef` matching `account:<id>` or `card:<id>`, `https://` `portalUrl` without embedded credentials, and secret-checked `notes`); saved cards accept optional `autopayAccountId`, `primaryHolderEntityRef`, and `authorizedUserEntityRefs` (inspected via `list-cards`); lender loans accept optional `propertyId` (bidirectionally validated against `RealEstateProperty.lenderLoanId`) and `autopayAccountId`; and `RealEstateProperty` accepts optional signed exact-cent `costBasisAdjustmentUsd` (requiring nonnegative adjusted basis). All operational fields are non-monetary and preserve an exact `$0.00` (0-cent) replay delta across existing budgets, calendars, card statements, loan registers, forecasts, and reviews.
- **Single-snapshot `property-summary` rollup:** Evaluates one read-only snapshot as of `asOf` (per `propertyId` or all active properties sorted by ID) uniting: §121/§1016 `adjustedBasisUsd` (`purchasePrice + closingCosts + capitalImprovements + coalesce(costBasisAdjustmentUsd, 0)`) and redacted `capital_improvement`/`deed` C2 documents (omitting raw `file:///` URIs), C1 `OwnershipEdge` titling, deduplicated mortgages with elapsed-month PMI drop (`activeMonthlyPMIUsd = $0.00` once elapsed months `>= pmi.months`), active recurring bills annualized with `weekly = 52x`, `monthly = 12x`, `quarterly = 4x`, `annual = 1x` and summed before a single `roundHalfAwayFromZero(..., 12)` monthly-equivalent division, transitive payment plumbing (`card:<id>` -> `autopayAccountId`), and per-property sorted `completeness.gaps`.
- **Offline and non-execution scope:** PlanFi never scrapes Zillow/KBB for valuations, never executes automated bill payments, and never stores portal credentials or cryptocurrency private keys/seed phrases.

### Multi-Currency

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `household-currency-report` | `asOf` | `h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{…})` | `HouseholdCurrencyReport` including `asOf`, `currency`, `accounts` |
| `save-currency-budget-records` | Optional `accounts`, `postings` (single `category` or mutually exclusive multi-category `allocations` on `expense`/`refund`), `targets`, `unlinkBankTransfers` | `h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{…})` | `SaveCurrencyBudgetRecordsResult` with `saved`, `unchanged` |
| `save-exchange-rates` | `rates` | `h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{…})` | `SaveExchangeRatesResult` with `saved`, `unchanged` |
| `set-reporting-currency` | `currency` (optional `expectedCurrency`) | `h.SetReportingCurrency(ctx, planning.ReportingCurrency{…})` | `ReportingCurrency` with `currency` |

### Ownership and Estate

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `archive-estate-instrument` | `id`, `effectiveAt`, `expectedRevision` (optional `actorEntityId`, `sourceDocId`, `proposalId`) | `h.ArchiveEstateInstrument(ctx, planning.ArchiveEstateInstrumentRequest{…})` | Tombstoned `VersionedEnvelope[EstateInstrument]` with incremented `revision` |
| `archive-household-entity` | `id`, `effectiveAt`, `expectedRevision` (optional `actorEntityId`, `sourceDocId`, `proposalId`) | `h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{…})` | Tombstoned `VersionedEnvelope[HouseholdEntity]` with incremented `revision` |
| `archive-ownership-edge` | `assetRef`, `effectiveAt`, `expectedRevision` (optional `actorEntityId`, `sourceDocId`, `proposalId`) | `h.ArchiveOwnershipEdge(ctx, planning.ArchiveOwnershipEdgeRequest{…})` | Tombstoned `VersionedEnvelope[OwnershipEdge]` with incremented `revision` |
| `audit-ownership` | `{}` | `h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})` | `OwnershipAuditResult` with `complete`, `assetsReviewed`, and deterministically ordered `findings` |
| `get-estate-instrument` | `id` | `h.GetEstateInstrument(ctx, id)` | Active `VersionedEnvelope[EstateInstrument]` |
| `get-household-entity` | `id` | `h.GetHouseholdEntity(ctx, id)` | Active `VersionedEnvelope[HouseholdEntity]` |
| `get-ownership-edge` | `assetRef` | `h.GetOwnershipEdge(ctx, assetRef)` | Active `VersionedEnvelope[OwnershipEdge]` |
| `list-estate-instruments` | `{}` | `h.ListEstateInstruments(ctx)` | Array of active `VersionedEnvelope[EstateInstrument]` ordered by ascending `id` |
| `list-household-entities` | `{}` | `h.ListHouseholdEntities(ctx)` | Array of active `VersionedEnvelope[HouseholdEntity]` ordered by ascending `id` |
| `list-ownership-edges` | `{}` | `h.ListOwnershipEdges(ctx)` | Array of active `VersionedEnvelope[OwnershipEdge]` ordered by ascending canonical `assetRef` |
| `save-estate-instrument` | `payload`, `effectiveAt` (optional `expectedRevision`, `actorEntityId`, `sourceDocId`, `proposalId`) | `h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{…})` | Active `VersionedEnvelope[EstateInstrument]` |
| `save-household-entity` | `payload`, `effectiveAt` (optional `expectedRevision`, `actorEntityId`, `sourceDocId`, `proposalId`) | `h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{…})` | Active `VersionedEnvelope[HouseholdEntity]` |
| `save-ownership-edge` | `payload`, `effectiveAt` (optional `expectedRevision`, `actorEntityId`, `sourceDocId`, `proposalId`) | `h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{…})` | Active `VersionedEnvelope[OwnershipEdge]` |

#### Ownership audit semantics, evidence gaps, and non-legal limits

Run `./planfi guide example household-ownership` (or read the [worked offline walkthrough](walkthroughs/household-ownership.md)) for a complete temporary-household workflow recording entities, a joint revocable trust, a minor-child guardianship will, and ownership edges with before/after `audit-ownership` output.

- **Canonical `AssetRef` grammar and exact basis points:** Every entity, instrument subject/appointment, and asset reference uses lossless `<kind>:<encoded-id>` grammar (`account`, `property`, `policy`, `grant`, `other`, `entity`, `doc`). `owners` and each populated `beneficiaries.primary` / `beneficiaries.contingent` tier must contain unique entity references with positive integer basis points (`1..10000`) summing strictly to `10000` bps (`9999` or `10001` fails closed with `invalid_input` and an RFC 6901 error pointer, leaving stored state untouched).
- **Evidence gaps vs. complete audits:** `audit-ownership` inspects every active native asset (`account`, `property`, `grant`, `other`, `policy`)—including retirement/HSA accounts with known `$0.00` or `unknown` balances—plus declared external `policy:` edges in one read-only snapshot. An empty household (`assetsReviewed: 0`) or any missing/unverified evidence (`missing_ownership_edge`, `unresolved_asset`, `unverified_title`, `designation_unverified`, `missing_primary`, `missing_contingent`, `transfer_evidence_unknown`) sets `complete: false` rather than assuming coverage.
- **Trust funding, retirement/HSA titling, and probate screening:** Non-retirement assets with `fundingStatus: "pending"` emit `pending_trust_retitling` until retitled to `funded`. Retirement and HSA accounts (`401k`, `traditional-ira`, `roth-ira`, `hsa`) emit `review_account_titling` if titled to or targeting a trust (suppressing `pending_trust_retitling`), and emit `individual_designation_recorded` when verified individual with designated primary and contingent beneficiaries. Non-trust assets lacking a non-estate primary beneficiary emit `potential_probate_review` when `transferEvidence` is `"none"` and clear when `"survivorship"` or `"pod_tod"` is recorded.
- **Non-legal audit limits:** PlanFi stores household-supplied ownership facts and runs deterministic evidence screening only. It does not draft or validate legal instruments, store binary PDFs in SQLite, or render state-specific probate advice; consult licensed estate counsel for legal determinations. See [C1 storage schema v14 compatibility](storage.md#c1-ownership-schema-v14-compatibility-evidence-gaps-and-non-legal-limits) for persistence and backup guarantees.

### Documents, Advisors, and Audit Log

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `archive-advisor-contact` | `id`, `effectiveAt`, `expectedRevision` (optional `actorEntityId`, `sourceDocId`, `proposalId`) | `h.ArchiveAdvisorContact(ctx, planning.ArchiveAdvisorContactRequest{…})` | Tombstoned `VersionedEnvelope[AdvisorContact]` with incremented `revision` |
| `archive-document-ref` | `id`, `effectiveAt`, `expectedRevision` (optional `actorEntityId`, `sourceDocId`, `proposalId`) | `h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{…})` | Tombstoned `VersionedEnvelope[DocumentRef]` with incremented `revision` |
| `audit-log` | Optional `targetRef`, `actorEntityId`, `sourceDocId`, `proposalId`, `recordedFrom`, `recordedUntil`, `limit`, `after` | `h.AuditLog(ctx, planning.AuditLogRequest{…})` | `AuditLogResult` with metadata-only `entries`, 18 sorted `coveredDomains`, and optional `nextCursor` |
| `check-documents` | `asOf`, `requirements` | `h.CheckDocuments(ctx, planning.CheckDocumentsRequest{…})` | `CheckDocumentsResult` with `asOf`, `complete`, and ordered `checks` |
| `get-advisor-contact` | `id` | `h.GetAdvisorContact(ctx, planning.GetAdvisorContactRequest{…})` | Active `VersionedEnvelope[AdvisorContact]` |
| `get-document-ref` | `id` | `h.GetDocumentRef(ctx, planning.GetDocumentRefRequest{…})` | Active `VersionedEnvelope[DocumentRef]` |
| `list-advisor-contacts` | Optional `role`, `linkedRef` | `h.ListAdvisorContacts(ctx, planning.ListAdvisorContactsRequest{…})` | Array of active `VersionedEnvelope[AdvisorContact]` ordered by ascending `id` |
| `list-document-refs` | Optional `linkedRef` | `h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{…})` | Array of active `VersionedEnvelope[DocumentRef]` ordered by ascending `id` |
| `save-advisor-contact` | `payload`, `effectiveAt` (optional `expectedRevision`, `actorEntityId`, `sourceDocId`, `proposalId`) | `h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{…})` | Active `VersionedEnvelope[AdvisorContact]` |
| `save-document-ref` | `payload`, `effectiveAt` (optional `expectedRevision`, `actorEntityId`, `sourceDocId`, `proposalId`) | `h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{…})` | Active `VersionedEnvelope[DocumentRef]` |

#### Document provenance, freshness semantics, local URI boundary, and non-legal limits

Run `./planfi guide example document-provenance` (or read the [worked offline walkthrough](walkthroughs/document-provenance.md)) for a complete temporary-household workflow saving document references and a linked advisor contact, crossing an inclusive expiry boundary (`2026-06-30` current -> `2026-07-01` expired -> verified renewal), verifying remote URI rejection, and tracing `audit-log` `sourceDocId` provenance back to `get-document-ref`.

- **Local URI and SHA-256 metadata boundary:** `save-document-ref` stores validated metadata only—never binary PDF bytes in SQLite or PostgreSQL. `uri` must be a portable absolute `file:///` URI with an empty authority, no traversal segments (`.` or `..`), no backslashes, and no query/fragment; `sha256` must be exactly 64 lowercase hexadecimal characters. Remote schemes (`https://`), UNC paths, and invalid digests fail closed with `invalid_input` and an RFC 6901 error pointer without appending a revision.
- **Deterministic freshness and evidence gaps (`check-documents`):** Evaluates 1–100 core-document requirements (`trust`, `will`, `poa` with `financial`/`medical` `poaType`, `deed`, `policy_dec`, `1040` with 4-digit `taxYear`) inside one read-only snapshot with zero filesystem or network I/O. Status precedence is `current` (unexpired and `verifiedAt <= end of asOf UTC day`) > `unverified` (unexpired without attestation) > `expired` (`expiresOn < asOf`; `expiresOn` is inclusive) > `missing`, while absent or archived native targets report `unknown_target` with `documentIds: []`. `complete` is `true` only when every row is `current`. Household-wide documents (`linkedRefs: []`) never satisfy a scoped requirement.
- **Metadata-only cross-domain `audit-log`:** Reads immutable C0 revision envelopes across all 18 covered domains (`advisor-contact`, `change-proposal`, `decision-record`, `document-ref`, `equity-grant`, `estate-instrument`, `exception-state`, `household-currency-record`, `household-entity`, `household-mandate`, `hsa-receipt`, `insurance-policy`, `monthly-close`, `other-asset`, `ownership-edge`, `quote`, `real-estate-property`, `scenario`) in ascending `(recordedAt, domain, keyParts, numeric revision)` order with conjunctive filters (`targetRef`, `actorEntityId`, `sourceDocId`, `proposalId`, half-open `[recordedFrom, recordedUntil)` evaluated strictly on `recordedAt` rather than `effectiveAt`) and filter-bound exclusive cursor pagination (`limit` 1–200, default 50). Tombstoned revisions remain queryable, failed writes append zero entries, non-envelope collections (such as Budget) are never fabricated, and payload bodies, local URIs, and advisor contact PII are always omitted.
- **Non-legal and non-tax-deadline limits:** PlanFi checks recorded household metadata only. It does not hash or read files from disk, certify legal validity or notarization of trusts/wills/POAs/deeds, or calculate statutory IRS/state Form 1040 filing deadlines or extensions. See [C2 storage schema v15 compatibility](storage.md#c2-document-references-and-advisor-contacts-schema-v15) for persistence, snapshot, and verification guarantees.

### Insurance and Risk Management

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `archive-insurance-policy` | `id`, `effectiveAt`, `expectedRevision` (optional `actorEntityId`, `sourceDocId`, `proposalId`) | `h.ArchiveInsurancePolicy(ctx, planning.ArchiveInsurancePolicyRequest{…})` | Tombstoned `VersionedEnvelope[InsurancePolicy]` with incremented `revision` |
| `assess-household-risk` | `asOf` (optional `realEstateMarketValues`, `netWorthOverrideUsd`, `umbrellaMinCoverageUsd`, `umbrellaStepUsd`, `minUmbrellaCoverageRatioBps`, `annualHouseholdIncomeUsd`, `insuredAnnualIncomes`, `incomeReplacementMultiple`, `targetLifeCoverageUsd`, `termExpiryWarningMonths`, `symbolPrices`, `employerSymbols`, `excludeDiversifiedSymbols`, `singleStockThresholdBps`, `employerEquityThresholdBps`, `liquidCashOverrideUsd`, `baselineMonthlySpendUsd`, `reducedMonthlySpendUsd`, `discretionaryCategories`, `discretionaryCutBps`, `discretionaryReductionBps`, `targetRunwayMonths`) | `h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{…})` | `AssessHouseholdRiskResult` with `asOf`, `complete`, `policySummary`, `umbrella`, `lifeAndExpiry`, `concentration`, `jobLossRunway`, sorted `diagnostics`, and optional `mandateApplied` |
| `get-insurance-policy` | `id` | `h.GetInsurancePolicy(ctx, id)` | Active `VersionedEnvelope[InsurancePolicy]` |
| `list-insurance-policies` | Optional `kind`, `insuredEntityId`, `ownerEntityId`, `employerSponsored` | `h.ListInsurancePolicies(ctx, planning.ListInsurancePoliciesRequest{…})` | Array of active `VersionedEnvelope[InsurancePolicy]` ordered by ascending `id` |
| `save-insurance-policy` | `payload`, `effectiveAt` (optional `expectedRevision`, `actorEntityId`, `sourceDocId`, `proposalId`) | `h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{…})` | Active `VersionedEnvelope[InsurancePolicy]` |

#### Insurance policy registry, deterministic household risk assessment, and non-underwriting limits

Run `./planfi guide example household-risk` (or read the [worked offline walkthrough](walkthroughs/household-risk.md)) for a complete temporary-household workflow recording portable and employer-sponsored policies, exercising beneficiary bps and BIP-39 secret guards, auditing all four risk domains with `assess-household-risk`, and verifying DB-native `household_risk` activation in `household-opportunity-brief`.

- **Versioned `InsurancePolicy/v1` registry and zero-delta cash boundary:** `save-insurance-policy`, `get-insurance-policy`, `list-insurance-policies`, and `archive-insurance-policy` persist `term_life`, `perm_life`, `disability`, `umbrella`, `home`, `auto`, and `ltc` policies in C0 dual-table envelopes (`insurancepolicy` / `insurancepolicyrev`) with explicit `employerSponsored` boolean portability, atomic C1 entity (`insuredEntityId`, `ownerEntityId`, exact-`10000`-bps `beneficiaries`), `linkedAssetRef`, `linkedExpenseId`, and C2 `documentRefIds` validation, plus offline secret-material rejection on `policyNumber`. `annualPremium` is audit metadata only and never posts to Budget, CashCalendar, Review, or Invest forecasts (`$0.00` exact replay delta). Active policies resolve natively as `policy:<id>` in C1 `audit-ownership`, expose current-state sync digests via `household-state.insurancePolicies`, and emit metadata-only history under the 13th `insurance-policy` domain in `audit-log`.
- **Single-snapshot `assess-household-risk` exact-cent and exact-bps diagnostics:** Evaluates four deterministic checks in one read-only snapshot as of `asOf`:
  - **Umbrella liability gap (`umbrella`):** Compares active unexpired umbrella coverage against observed USD net worth (`HouseholdCurrencyReport(asOf)` + `realEstateMarketValues`, or `netWorthOverrideUsd`), reporting both exact `rawNetWorthGapUsd` and rounded-step `recommendedGapUsd` plus `big.Int` `roundHalfAwayFromZero` `coverageRatioBps`. Unvalued active `RealEstateProperty` records withhold `netWorthUsd` as `unknown` (`status: "incomplete"`, `missing_real_estate_valuation`) rather than substituting `purchasePrice`.
  - **Term-life expiry and `employerSponsored` portability (`lifeAndExpiry`):** Excludes expired term policies (`termEndDate < asOf`), flags inclusive civil month-end clamped expiry windows (`<= 24` months by default; `2024-02-29 + 24m = 2026-02-28`) with `term_life_expiring_soon`, and separates `portableLifeCoverageGapUsd` from `totalLifeCoverageGapUsd` (`employer_dependent_life_coverage`) and employer-only disability coverage (`employer_dependent_disability_coverage`). Missing household income reports `status: "insufficient_input"` (`missing_household_income`).
  - **Single-stock and employer-equity concentration (`concentration`):** Unites itemized brokerage holdings with unsettled unvested RSU tranches (`vestDate > asOf`) and unexercised unexpired ISO intrinsic spreads (`max(0, price - strikePrice)`, with underwater ISOs at observable `$0.00`) while excluding already-vested RSU/ESPP shares (`settledGrantSharesExcluded`) so settled brokerage shares are never double-counted. Enforces strict `>` integer basis-point boundaries (`singleStockThresholdBps` default `1000`, `employerEquityThresholdBps` default `1500`), respects `excludeDiversifiedSymbols`, and marks missing quotes as `status: "incomplete"` (`missing_equity_grant_quote`) rather than `$0.00`.
  - **Job-loss emergency runway (`jobLossRunway`):** Measures strictly liquid deposit cash (never volatile brokerage or retirement accounts) against baseline and reduced-discretionary recurring monthly burn via sum-then-divide (`weekly*52`, `monthly*12`, `quarterly*4`, `annual*1` divided once by `12`, never double-counting linked `InsurancePolicy.annualPremium`). Target satisfaction (`meetsBaselineTarget`, `meetsReducedTarget`) is decided strictly in exact integer cents (a `$0.01` shortfall fails even when rounded hundredths equal the target), explicit `$0.00` cash stays distinct from omitted cash (`missing_liquid_cash`), and active `employerSponsored: true` policies are listed under `lapsedEmployerSponsoredPolicies`.
- **Offline and non-underwriting limits:** PlanFi evaluates household-entered policy metadata and deterministic planning benchmarks offline only. It does not call carrier quoting or underwriting APIs, estimate actuarial life-table mortality/health-class rates, bind policies, or initiate automated premium payments. See [C4 storage schema v17 compatibility](storage.md#c4-insurance-policies-schema-v17) for persistence, backup/snapshot, and verification guarantees.

### Household Mandate

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `archive-household-mandate` | `effectiveAt`, `expectedRevision` (optional `actorEntityId`, `sourceDocId`, `proposalId`) | `h.ArchiveHouseholdMandate(ctx, planning.ArchiveHouseholdMandateRequest{…})` | Tombstoned `VersionedEnvelope[HouseholdMandate]` with incremented `revision` |
| `evaluate-mandate` | `asOf` (optional `month`, `accountIds`, `realEstateMarketValues`, `netWorthOverrideUsd`, `symbolPrices`, `employerSymbols`, `excludeDiversifiedSymbols`, `liquidCashOverrideUsd`) | `h.EvaluateMandate(ctx, planning.EvaluateMandateRequest{…})` | `EvaluateMandateResult` with `asOf`, `month`, `snapshotDigest`, `mandateRevision`, `mandateEffectiveAt`, `overallStatus`, `complete`, `summary`, and fixed 5-rule `rules` |
| `get-household-mandate` | Optional `asOf` | `h.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{…})` | Active `VersionedEnvelope[HouseholdMandate]` (current or bi-temporally resolved as of `asOf`) |
| `save-household-mandate` | `payload`, `effectiveAt` (optional `expectedRevision`, `actorEntityId`, `sourceDocId`, `proposalId`) | `h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{…})` | Active `VersionedEnvelope[HouseholdMandate]` |

#### Household mandate registry, deterministic compliance engine, advisor default hydration, and offline limits

Run `./planfi guide example household-mandate` (or read the [worked offline walkthrough](walkthroughs/household-mandate.md)) for a complete temporary-household workflow persisting a versioned singleton `HouseholdMandate/v1`, exercising fail-closed `10000`-bps, reserve-ordering, and BIP-39 secret guards, auditing all five compliance rules with `evaluate-mandate`, demonstrating advisor default hydration and explicit-override precedence, and verifying `household-state.householdMandate` and the 14th `household-mandate` domain in `audit-log`.

- **Versioned singleton `HouseholdMandate/v1` registry:** `save-household-mandate`, `get-household-mandate`, and `archive-household-mandate` persist one canonical Financial Constitution under singleton key `"default"` in C0 dual-table envelopes (`householdmandate` / `householdmandaterev`, SQLite schema `v18`). Every write enforces `cashReserveTarget >= cashReserveFloor`, exact `sum(allocationTargets.targetBps) == 10000` (sorted ascending by `assetClass` for deterministic digests), `maxSingleStockBps` in `1..10000`, `minUmbrellaCoverageRatioBps` in `0..100000` (`0` disables the rule), unique canonical `taxPriorityOrder` tokens (`emergency_cash`, `high_interest_debt`, `401k_match`, `hsa`, `roth_ira`, `401k_max`, `529`, `taxable_brokerage` in caller priority order), and offline secret/BIP-39 scanning on `familyPriorities`. Matching `expectedRevision` with identical canonical payload and metadata is a guarded idempotent no-op (zero new revisions); re-adopting after archive continues monotonic revisions while preserving all historical tombstones for bi-temporal `asOf` reads. Current-state sync exposes `household-state.householdMandate` (scanning current-only state), and immutable history is queryable under the 14th `household-mandate` domain in `audit-log`.
- **Single-snapshot `evaluate-mandate` 5-rule exact-cent and exact-bps compliance engine:** Resolves the active mandate bi-temporally as of `asOf` inside one read-only `h.db.View` snapshot (returning `not_found` if no active mandate existed as of `asOf`), computes `snapshotDigest`, and emits five rules in fixed canonical order (`overallStatus` precedence `breach > warn > incomplete > pass`; `complete: true` iff `incompleteCount == 0`; `material: true` when non-passing variance meets or exceeds `alertMaterialityUsd`):
  - **`cash_reserve`:** Compares observed liquid deposit cash (strictly checking/savings/Budget cash or `liquidCashOverrideUsd`) against `cashReserveFloor` (`breach`, reporting `secondaryVarianceUsd` vs `cashReserveTarget`) and `cashReserveTarget` (`warn` vs `pass`), marking missing cash `incomplete` (`missing_liquid_cash`).
  - **`monthly_invest_target`:** Sums net external `InvestmentFlow` cash contributions in `month` (defaulting to `asOf[:7]`) through `asOf`, excluding internal account-to-account cash transfers and `transfer-brokerage-lot` `in-kind` transfers (`$0.00` anti-double-count). Shortfalls report `warn` before civil month end and `breach` on or after month end (`not_applicable` when target is `$0.00`).
  - **`allocation_targets`:** Aggregates itemized active investment accounts (optionally filtered by `accountIds`) as of `asOf` and tests drift via exact `math/big` integer cross-multiplication (`|observed*10000 - total*targetBps|` vs `total*bandBps`) so a 1-cent breach is never masked by rounded basis points, warning at `>= 80%` of band (`5*D >= 4*B`), breaching unmandated asset classes (`targetBps = 0, bandBps = 0`), and reporting `incomplete` on unknown balances, unitemized accounts, or missing `assetClass` tags.
  - **`max_single_stock`:** Delegates to C4 concentration (uniting brokerage holdings with unsettled unvested RSUs and in-the-money ISO spreads while excluding already-vested settled RSU shares), breaching strictly above `maxSingleStockBps` and warning at `>= 80%` of cap.
  - **`umbrella_coverage`:** Delegates to C4 umbrella net-worth evaluation (`not_applicable` when `minUmbrellaCoverageRatioBps == 0` or net worth `<= $0.00`), breaching when total umbrella falls below `scaleByBps(netWorth, minUmbrellaCoverageRatioBps)`, warning with `employer_sponsored_umbrella_dependency` when only total (not portable) coverage satisfies the ratio, and reporting `incomplete` (`missing_real_estate_valuation`) when active properties omit `realEstateMarketValues`.
- **Advisor default hydration and 100% explicit-override precedence:** When an active `HouseholdMandate` exists and optional policy fields are omitted, all five advisor operations hydrate defaults and attach non-breaking `mandateApplied` (`revision`, `effectiveAt`, sorted `hydratedFields`). Explicit request values (including explicit `$0.00` or `0`) always take 100% precedence, and households with no saved mandate reproduce pre-C5 outputs with `mandateApplied` omitted:

| Domain | Advisor operation | Mandate resolution | Omitted request fields hydrated | Explicit override precedence | No-mandate behavior |
| --- | --- | --- | --- | --- | --- |
| Budget | `month-end-sweep-review` | Active current mandate | `reserveFloor` (`cashReserveFloor`) | Explicit `reserveFloor` (including `$0.00`) overrides 100%; `mandateApplied` omitted | Omitting `reserveFloor` fails closed with `invalid_input` at `/reserveFloor` |
| Brokerage | `rebalance-with-accounts` | Active current mandate | `targets` (`allocationTargets`), `rebalanceBandPct` (`min(bandBps)/10000`, adding an assumption note when bands are heterogeneous) | Explicit `targets` and/or `rebalanceBandPct` (including `0.0`) override 100% | Omitting `targets` fails closed at `/targets`; omitted band keeps specialist `5%` default |
| Risk | `assess-household-risk` | Bi-temporal `asOf` mandate | `singleStockThresholdBps` (`maxSingleStockBps`), `minUmbrellaCoverageRatioBps` (`minUmbrellaCoverageRatioBps`) | Explicit `singleStockThresholdBps` and/or `minUmbrellaCoverageRatioBps` (including `0`) override 100% | Preserves C4 defaults (`1000` bps single-stock, `10000` bps / `1.00x` umbrella); `mandateApplied` omitted |
| Scenarios | `household-opportunity-brief` | Bi-temporal `asOf` mandate | `cashCalendar.reserveFloor`, `alertMaterialityUsd` (tags sub-materiality items with `belowMateriality: true`), `householdRisk.singleStockThresholdBps`, `householdRisk.minUmbrellaCoverageRatioBps` | Explicit per-field overrides (including `$0.00` / `0`) override 100%; preserves all 12 canonical sections | Preserves all 12 canonical sections and `$0.00` reserve floor; `mandateApplied` and `belowMateriality` omitted |
| Forecast | `check-paycheck-pace` | Active mandate on existing DB (CLI never auto-creates a DB) | `alertMaterialityUsd`, `taxPriorityOrder` -> populates `mandateGuidance` (`withholdingDriftMaterial`, `prioritizedPayrollBuckets`) without altering IRS §6654/§402(g)/§223 math | Explicit `alertMaterialityUsd` (including `$0.00`) and/or `taxPriorityOrder` override 100%; `mandateApplied` omitted when all provided explicitly | Stateless and no-mandate calls omit both `mandateGuidance` and `mandateApplied` with zero IRS math delta |

- **Offline and non-execution limits:** PlanFi stores and evaluates `HouseholdMandate/v1` 100% offline. It never submits brokerage orders, never initiates ACH bank transfers, never parses natural-language or LLM policy prose inside Go, and never mutates stored household state during compliance or advisor reads. See [C5 storage schema v18 compatibility](storage.md#c5-household-mandate-schema-v18) for persistence, backup/snapshot, and verification guarantees.

### Governance

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `archive-decision-record` | `id`, `effectiveAt`, `expectedRevision` (optional `actorEntityId`, `sourceDocId`, `proposalId`) | `h.ArchiveDecisionRecord(ctx, planning.ArchiveDecisionRecordRequest{…})` | Tombstoned `VersionedEnvelope[DecisionRecord]` with incremented `revision` |
| `archive-exception-state` | `fingerprint`, `effectiveAt`, `expectedRevision` (optional `actorEntityId`, `sourceDocId`, `proposalId`) | `h.ArchiveExceptionState(ctx, planning.ArchiveExceptionStateRequest{…})` | Tombstoned `VersionedEnvelope[ExceptionState]` with incremented `revision` |
| `commit-change-proposal` | `id`, `expectedRevision`, `approvedBy` (optional `actorEntityId`, `effectiveAt`) | `h.CommitChangeProposal(ctx, planning.CommitChangeProposalRequest{…})` | `CommitChangeProposalResult` with committed `proposal` envelope and per-operation `committedRevisions` |
| `get-change-proposal` | `id` (optional `asOf`) | `h.GetChangeProposal(ctx, planning.GetChangeProposalRequest{…})` | Active `VersionedEnvelope[ChangeProposal]` (current or bi-temporally resolved as of `asOf`) |
| `get-decision-record` | `id` (optional `asOf`) | `h.GetDecisionRecord(ctx, planning.GetDecisionRecordRequest{…})` | Active `VersionedEnvelope[DecisionRecord]` (current or bi-temporally resolved as of `asOf`) |
| `get-exception-state` | `fingerprint` (optional `asOf`) | `h.GetExceptionState(ctx, planning.GetExceptionStateRequest{…})` | Active `VersionedEnvelope[ExceptionState]` (current or bi-temporally resolved as of `asOf`) |
| `list-change-proposals` | Optional `status`, `sourceDocumentRefId`, `asOf` | `h.ListChangeProposals(ctx, planning.ListChangeProposalsRequest{…})` | Array of active `VersionedEnvelope[ChangeProposal]` ordered by ascending `id` |
| `list-decision-records` | Optional `status`, `category`, `asOf` | `h.ListDecisionRecords(ctx, planning.ListDecisionRecordsRequest{…})` | Array of active `VersionedEnvelope[DecisionRecord]` ordered by ascending `id` |
| `list-exception-states` | Optional `status`, `prefix`, `asOf` | `h.ListExceptionStates(ctx, planning.ListExceptionStatesRequest{…})` | Array of active `VersionedEnvelope[ExceptionState]` ordered by ascending `fingerprint` |
| `preview-change-proposal` | Mutually exclusive `proposalId` or inline `draft` | `h.PreviewChangeProposal(ctx, planning.PreviewChangeProposalRequest{…})` | `ChangeProposalDiffPreview` with `valid`, `operationCount`, deterministic RFC 6901 `operations`, and `validationErrors` |
| `reject-change-proposal` | `id`, `expectedRevision`, `rejectedBy` (optional `rejectionReason`, `effectiveAt`, `actorEntityId`) | `h.RejectChangeProposal(ctx, planning.RejectChangeProposalRequest{…})` | Active `VersionedEnvelope[ChangeProposal]` transitioned to `status: "rejected"` |
| `save-decision-record` | `payload`, `effectiveAt` (optional `expectedRevision`, `actorEntityId`, `sourceDocId`, `proposalId`) | `h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{…})` | Active `VersionedEnvelope[DecisionRecord]` |
| `save-exception-state` | `payload`, `effectiveAt` (optional `expectedRevision`, `actorEntityId`, `sourceDocId`, `proposalId`) | `h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{…})` | Active `VersionedEnvelope[ExceptionState]` |
| `stage-change-proposal` | `id`, `title`, `proposedBy`, `effectiveAt`, `operations` (optional `summary`, `sourceDocumentRefId`, `actorEntityId`) | `h.StageChangeProposal(ctx, planning.StageChangeProposalRequest{…})` | `StageChangeProposalResult` with pending `proposal` envelope and valid `diffPreview` |
| `verify-decision-execution` | `asOf` (optional `decisionId`, `statuses`, `paycheckObservations`) | `h.VerifyDecisionExecution(ctx, planning.VerifyDecisionExecutionRequest{…})` | `VerifyDecisionExecutionResult` with `asOf`, `snapshotDigest`, exact-cent `items`, and reconciled `summary` |

#### Staged change proposals, decision ledger, execution verification, and quiet-mode filtering

Run `./planfi guide example governance-proposals-decisions` (or read the [worked offline walkthrough](walkthroughs/governance-proposals-decisions.md)) for a complete temporary-household workflow staging a multi-record `ChangeProposal`, inspecting deterministic RFC 6901 `diffPreview` changes, committing atomically with 17-domain `audit-log` provenance, verifying `bank_posting` and `paycheck_actuals` decisions in exact cents, filtering `household-opportunity-brief` with `quietMode` and `ExceptionState`, and exercising the 2-layer MCP safe proposal-staging fence.

- **Staged diff-before-commit `ChangeProposal/v1` engine:** `stage-change-proposal`, `preview-change-proposal`, `get-change-proposal`, `list-change-proposals`, `commit-change-proposal`, and `reject-change-proposal` persist multi-record batches (`1..50` operations) across the 16 authoritative C1–C5 C0 `save-*`/`archive-*` verbs (`household-entity`, `estate-instrument`, `ownership-edge`, `document-ref`, `advisor-contact`, `other-asset`, `insurance-policy`, `household-mandate`). Every operation runs through an in-memory read-only overlay against the live store to validate schemas, exact integer cents, basis points, and referential integrity and emit sorted ascending RFC 6901 leaf `fieldChanges` without mutating canonical tables. `commit-change-proposal` re-validates optimistic `expectedRevision` locks and executes the entire batch plus the proposal's transition to `committed` inside one atomic storage transaction, stamping `proposalId`, `sourceDocId` (from `sourceDocumentRefId`), and `actorEntityId` onto every resulting C0 revision envelope (queryable via `audit-log` with `proposalId`). Any validation failure or stale revision rolls back the entire commit with zero partial mutations; `reject-change-proposal` marks the proposal `rejected` with zero canonical mutations.
- **Versioned `DecisionRecord/v1` and `ExceptionState/v1` registries:** `save-decision-record`, `get-decision-record`, `list-decision-records`, and `archive-decision-record` record household decisions (`proposed`, `approved`, `deferred`, `rejected`, `executed`, `verified`) with `snapshotDigest`, rationale, considered alternatives, `approvedBy` entity validation, optional `verificationRule`, and bi-temporal `asOf` resolution. `save-exception-state`, `get-exception-state`, `list-exception-states`, and `archive-exception-state` track alert handling (`open`, `acknowledged`, `snoozed` with required `snoozedUntil`, or `resolved`) keyed by canonical alert fingerprint. Both domains enforce offline secret/BIP-39 scanning, expose current-state digests in `household-state`, and emit immutable history in `audit-log`.
- **Exact-cent read-only `verify-decision-execution`:** Evaluates active `approved`/`executed` decisions (or caller-selected `statuses` / `decisionId`) inside one read-only snapshot over the closed civil window `[windowStart, min(windowEnd, asOf)]` across four tagged rule kinds (`bank_posting`, `brokerage_flow`, `brokerage_trade`, `paycheck_actuals`) in `single` (default) or `aggregate` mode. Lower bound `L = expectedAmount - tolerance` and upper bound `U = expectedAmount + tolerance` are enforced in exact integer cents: amounts in `[L, U]` return `verified`, amounts `< L` return `partial` during the window and `overdue` once `asOf > windowEnd`, and amounts `> U` return `variance_exceeded` unless `allowExceed: true` (preventing oversized executions from silently passing). Missing `paycheckObservations` or absent target investment accounts return `insufficient_input` (`missing_paycheck_observation` / `missing_investment_account`) with `unknown` `observedAmount` rather than fabricating `$0.00` or false `overdue`. Read-only verification never mutates storage; callers transition a decision to `verified` explicitly via `save-decision-record`.
- **Quiet-mode `household-opportunity-brief` filtering and cash-overdraft safety:** Omitting `quietMode` or passing `quietMode: false` preserves C5 output byte-identically (`quietSummary` and `suppressedOpportunities` omitted). Passing `quietMode: true` (optionally with `includeSuppressed: true`) applies deterministic `ExceptionState` precedence (`resolved` -> `exception_resolved`, `acknowledged` -> `exception_acknowledged`, `snoozed` on strict half-open `asOf < snoozedUntil` -> `exception_snoozed`, waking up on `asOf >= snoozedUntil`, and `open` -> never suppressed) followed by `below_materiality` using `alertMaterialityUsd` (hydrated from an active `HouseholdMandate` or overridden explicitly). Projected cash overdrafts (`lowestCash < $0.00`) are **never** suppressed by `alertMaterialityUsd`—only by an explicit `ExceptionState`—and all 12 canonical `sections` remain present with `sum(section.opportunityCount) == len(opportunities)`.
- **2-layer MCP safe proposal staging and offline limits:** Default read-only `planfi mcp` permits strictly `stage-change-proposal` through Layer 1 MCP policy and Layer 2 `storage.ProposalStagingStore` (writing only `v1/changeproposal` and `v1/changeproposalrev`, refusing to auto-create missing SQLite files, and blocking `commit-change-proposal`, `reject-change-proposal`, and all canonical writes with `write_not_permitted` unless `--allow-writes` is passed). PlanFi executes all governance operations 100% offline with zero embedded LLM calls, zero background notification daemons, and zero automated trade or bank transfer execution. See [MCP integration](integration.md#connect-an-ai-assistant-over-mcp-planfi-mcp) and [C6 storage schema v19 compatibility](storage.md#c6-staged-change-proposals-decision-ledger-and-exception-states-schema-v19).

### Close

| Operation | Request fields | Go call | Result |
| --- | --- | --- | --- |
| `close-month` | `month`, `asOf` (optional `quoteMaxAgeDays`, `scenario`, `realEstateMarketValues`, `sweep*`, `symbolPrices`, `employerSymbols`, `excludeDiversifiedSymbols`, `notes`, `actorEntityId`, `sourceDocId`, `proposalId`) | `h.CloseMonth(ctx, planning.CloseMonthRequest{…})` | Immutable revision-1 `VersionedEnvelope[MonthlyClose]` |
| `household-deadlines` | `from`, `through` (optional `asOf`, `categories`, `scenario`, `owners`, `includeStatutoryDefaults`, `estateReviewIntervalYears`) | `h.HouseholdDeadlines(ctx, planning.HouseholdDeadlinesRequest{…})` | `HouseholdDeadlinesResult` with sorted 10-category deadlines, counts, and explicit `missingInputs` |
| `monthly-close-status` | `month`, `asOf` (optional `quoteMaxAgeDays`, `scenario`, `realEstateMarketValues`, `sweep*`, `symbolPrices`, `employerSymbols`, `excludeDiversifiedSymbols`) | `h.MonthlyCloseStatus(ctx, planning.MonthlyCloseStatusRequest{…})` | `MonthlyCloseStatusResult` with 4-state readiness, 6-gate checklist, exact-cent `balanceSheet`, summaries, and post-close drift |
| `net-worth-bridge` | Mutually exclusive `fromDate`/`toDate` (optional `fromRealEstateMarketValues`, `toRealEstateMarketValues`) or `fromCloseMonth`/`toCloseMonth` (optional `extraTaxAndFeeCategories`) | `h.NetWorthBridge(ctx, planning.NetWorthBridgeRequest{…})` | `NetWorthBridgeResult` with exact-cent 7-term waterfall attribution, sleeve deltas, and `residualBreakdown` |

Use `planning.Open(ctx, path)` to obtain `h` and call `h.Close()` when finished. Forecast horizons are 1–1440 months. Dates use YYYY-MM-DD, budget months use YYYY-MM, and review dates run through today. A review previews the scenario and identifies the source of its opening cash. Frozen reviews have separate save, show and replay commands. Invest uses its own cash assumption until the user chooses to copy or link Budget cash. [Review and replay](review.md)

For applications upgrading from an earlier release candidate, see the [upgrade guide](upgrading.md).
