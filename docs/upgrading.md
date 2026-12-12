# Upgrade a PlanFi integration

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
