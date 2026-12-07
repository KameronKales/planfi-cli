# Upgrade a PlanFi integration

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
