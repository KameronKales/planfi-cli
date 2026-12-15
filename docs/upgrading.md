# Upgrade a PlanFi integration

## Pre-v1.0.0 API consistency: unified string revisions and ForecastReceipt v6/v7

Before freezing the `v1.0.0` wire contract, PlanFi unified all optimistic-concurrency and provenance revision fields across every domain onto a single opaque string type (`planning.Revision`), bumped `ForecastReceipt` versions to v6/v7, and normalized read-operation names. Zero financial calculation formulas or numerical outputs changed.

### Breaking: revision wire unification (`int64` -> opaque string `planning.Revision`)

- **Wire serialization (JSON):** Every `revision`, `scenarioRevision`, `fromRevision`, `toRevision`, `expectedRevisions.<id>`, and `accountSources[].revision` field across `scenarios`, `budget`, `bank`, `envelopes`, `brokerage`, `loans`, and `currency` now serializes as a canonical JSON **string** (for example `"1"`, `"2"`, or a content-derived token). Update JSON consumers that previously decoded counter-backed revisions as integers (such as `create-scenario`, `edit-scenario`, `use-budget-cash`, `save-investment-account`, `save-equity-grant`, `save-hsa-receipt`, `save-real-estate-property`, `save-reimbursement-claim`, and `household-state`).
- **Pre-`v1.0.0` backward-compatible integer request decoding:** During the pre-`v1.0.0` transition, `planning.Revision` request decoders also accept legacy non-negative JSON integer literals (`0` -> `""`, `1..9223372036854775807` -> base-10 string). Negative numbers, fractional or scientific numbers, out-of-range integers, booleans, arrays, and objects are rejected with `invalid_input`. Treat revisions as opaque strings in new code so your integration is ready for `v1.0.0`.
- **Go `Household` and `planning` API changes:** Public struct fields and `Household` method parameters that previously used `int64` revisions now use `planning.Revision` (including `ScenarioInfo.Revision`, `ScenarioRecord.Revision`, `BudgetCashRequest.Revision`, `BudgetCashSelection.Revision`, `HouseholdState` revision maps, `InvestmentAccountDetail.Revision`, `EquityGrantRecord.Revision`, `HSAReceiptRecord.Revision`, `RealEstatePropertyRecord.Revision`, `SavedReimbursementClaim.Revision`, `ForecastReceipt.ScenarioRevision`, `InventoryForecastSource.Revision`, and `Household` methods such as `EditScenario`, `ArchiveScenario`, `ForkScenario`, `ArchiveInvestmentAccount`, `ArchiveEquityGrant`, `ArchiveHSAReceipt`, and `ArchiveRealEstateProperty`). Pass the `Revision` returned by the preceding read or write, or use `planning.RevisionFromInt64(n)` when adapting an internal counter.
- **Zero storage migration required:** Existing SQLite and PostgreSQL household databases reopen without schema changes (including legacy integer `@reimbursement/<id>` rows).

### Breaking: `ForecastReceipt` v4/v5 -> v6/v7 (`incompatible_version`)

- Standard scenario receipts advance from `receiptVersion: 4` to `receiptVersion: 6`, and inventory-linked receipts (with `accountSources`) advance from `receiptVersion: 5` to `receiptVersion: 7`, because `scenarioRevision` and `accountSources[].revision` are now canonical JSON strings inside the SHA-256 `integrityDigest`.
- Submitting a legacy v4 or v5 receipt to `ops replay-forecast` or `planning.ReplayForecast` fails with `error.code: "incompatible_version"` (`planning.ErrIncompatibleReceipt`). Supplying an empty or `"0"` `scenarioRevision` on replay is also rejected with `invalid_input`.
- **Upgrade action:** Re-capture archived forecast receipts from the saved household using `ops saved-forecast-receipt` (or `h.ForecastWithReceipt` / `h.ForecastWithAccountsReceipt`) after upgrading. Replayed monthly balances are numerically identical.

## Migrate deprecated read-operation aliases before v1.0.0

To align all read operations with the `get-<singular>` / `list-<plural>` taxonomy before `v1.0.0`, seven collection and register operations now have canonical names. The legacy names remain registered as aliases with `"deprecatedFor": "<canonical>"` in `planfi --json ops catalog` (and optional `deprecatedFor?: string` on `OperationInfo` in `sdk/typescript/client.ts`), share identical Draft 2020-12 request/result schemas, and return byte-identical runtime JSON until the `v1.0.0` cutoff.

| Domain | Deprecated alias | Canonical operation | Notes |
| --- | --- | --- | --- |
| `budget` | `budget-records` | `list-budget-records` | Identical request/result schema and runtime JSON; `deprecatedFor: "list-budget-records"` in `ops catalog`. |
| `bank` | `merchant-rules` | `list-merchant-rules` | Identical request/result schema and runtime JSON; `deprecatedFor: "list-merchant-rules"` in `ops catalog`. |
| `bank` | `bank-reconciliations` | `list-bank-reconciliations` | Identical request/result schema and runtime JSON; `deprecatedFor: "list-bank-reconciliations"` in `ops catalog`. |
| `bank` | `bank-transfers` | `list-bank-transfers` | Identical request/result schema and runtime JSON; `deprecatedFor: "list-bank-transfers"` in `ops catalog`. |
| `brokerage` | `investment-valuations` | `list-investment-valuations` | Identical request/result schema and runtime JSON; `deprecatedFor: "list-investment-valuations"` in `ops catalog`. |
| `loans` | `loan-register` | `get-loan-register` | Identical request/result schema and runtime JSON; `deprecatedFor: "get-loan-register"` in `ops catalog`. |
| `loans` | `reimbursement-claims` | `list-reimbursement-claims` | Identical request/result schema and runtime JSON; `deprecatedFor: "list-reimbursement-claims"` in `ops catalog`. |

Update callers and generated TypeScript/Python clients to invoke the canonical names. Automated integrations can detect deprecated operations by checking for a non-empty `deprecatedFor` field in `planfi --json ops catalog`.

## Migrate Go scenario creation after rc.26

Both `Household.CreateScenario` and `Household.CreateScenarioDocument` now return `(planning.ScenarioInfo, error)`. Change an error-only assignment to `created, err := h.CreateScenario(ctx, id, plan)`. After checking the error, pass `created.Revision` to the next scenario write. Use `_, err = h.CreateScenarioDocument(ctx, id, raw)` if you only need the error. The CLI continues to return the scenario ID and revision. [Go example](../examples/go-household/main.go)

## Upgrade an existing forecast input

For an application using the RC13 `ops` request, keep `plan` and `months` at the top level. Inside the plan, change the following field names. Keep the dollar objects, ages and rate values.

| RC13 application input | Shared Invest input |
| --- | --- |
| `annualSpending`, `withdrawalRate` | `desiredAnnualSpend`, `safeWithdrawalRate` |
| `stocks.initial`, `cash.initial` | `stocks.initialValue`, `cash.initialValue` |
| `stocks.annualGrowthRate`, `cash.annualGrowthRate` | `stocks.annualAppreciationRate`, `cash.annualAppreciationRate` |
| `pension` | `guaranteedIncome` with `mode: "pension"`, `pensionMonthly`, `pensionStartAge` and `pensionCola` |
| `debts[].apr`, `debts[].minimumPayment` | `debts[].rate`, `debts[].minPayment` |
| `properties[]` | `realEstate[]` with `initialValue`, `annualAppreciationRate`, `rentalIncome` and `mortgage` |

The advanced sample shows the complete set of keys for a debt, pension and mortgaged home. For a paid-off home previously entered without a mortgage, use a zero-principal mortgage with zero interest and a one-year term. [Complete advanced request](../examples/advanced-plan.json)

For an older Invest or browser export with raw numeric dollars, import it into a fresh SQLite file. Extracting the named scenario writes a current plan that either forecast command can read. Browser imports keep the IDs in the original backup. The original bytes, including unknown extension values, are available through `data original`. An unrepresentable subcent account amount stops the entire import. [Import and export commands](storage.md#bring-over-existing-data)

## Read opening cash after rc.10

When upgrading from rc.10, replace a nil or JSON null check on `budget-records` opening cash with an observation presence check. In JSON, inspect `result.openingCash.status` and read the record under `value` when the status is `known`. In Go, use `record, known := records.OpeningCash.Value()`. A known record can hold $0.00. The JSON envelope remains version 1. [Current Budget record contract](operations-budget.md#reload-a-budget-edit)
