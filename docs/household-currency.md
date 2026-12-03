# Report a household in its own currency

Choose a household reporting currency to see posted spending, category budgets and recorded net worth in the same units. This development feature uses a PlanFi CLI built from the source revision that includes `household-currency-report`. Each household defaults to USD until a reporting currency is saved.

Robin has EUR 100 in a cash account and USD 120 at a brokerage. On January 10 Robin spends EUR 20 on groceries. The report answers two different questions. At the transaction’s rate of GBP 0.80 per EUR, groceries cost GBP 16 and GBP 14 remains of the GBP 30 grocery budget. At the January 31 closing rates of GBP 0.90 and USD 1.20 per EUR, the cash is worth GBP 72 and the investment GBP 90. Recorded net worth is GBP 162.

Run the example from the source checkout or a development archive containing these files.

```sh
scratch=$(mktemp -d)
planfi --db "$scratch/household.sqlite" ops set-reporting-currency examples/household-fx-currency.json
planfi --db "$scratch/household.sqlite" ops save-exchange-rates examples/household-fx-rates.json
planfi --db "$scratch/household.sqlite" ops save-currency-budget-records examples/household-fx-budget.json
planfi --db "$scratch/household.sqlite" invest accounts save examples/household-fx-brokerage.json
planfi --db "$scratch/household.sqlite" --json ops household-currency-report examples/household-fx-report.json
```

For a changed assumption, use a fresh database and the alternate rate input in place of the first rate file. At GBP 0.75 per EUR on January 31 the balances total GBP 135. January 10 groceries still cost GBP 16. [Alternate closing rate](../examples/household-fx-alternate.json)

## Read the report

- `accounts` preserves source balance units and the selected closing quote path. A liability has a negative signed balance. Each native posting changes the register once. Internal transfers carry both actual settlement amounts and do not contribute to spending. Record transfer fees as separate expense postings.
- `postings` shows the month’s actual purchases and refunds through `asOf`, their currencies, dates and conversion evidence. A refund reduces spending. The currency of a category target can differ from the reporting currency. Actuals against that target use the posting-date rates. The unspent target is translated at the close. A EUR 25 grocery target leaves EUR 5, or GBP 4.50 on January 31. The remaining amount and reported spending can therefore use different exchange rates.
- `netWorth` is complete for the recorded accounts when all their values are known. `knownNetWorth` shows the signed subtotal of valued records. A missing opening or rate makes the affected amount unknown and `missingAccountCount` identifies incomplete net worth. A missing spending conversion also makes the category’s affected total unknown. Observed zero stays known.
- Existing USD bank statements, reconciliations, posted categories, monthly targets, lender principal, restricted escrow and dated investment inventory supply values directly. Each owned investment is counted once, including any itemized holdings. When no individual cash closes are available for all deposit accounts, a saved household USD opening plus actual deposit-account postings can provide one combined USD cash balance. Treat this opening as USD cash separate from native registers. Scenario projections, scheduled bills and unrecorded assets do not enter observed net worth. Use distinct IDs for native registers and imported USD bank destinations.
- A rate means units of the quote currency per one base-currency unit. PlanFi compares an exact pair in either direction with a two-leg EUR conversion from one source on one date. It chooses the freshest evidence on or before the valuation date. The exact pair wins a same-date tie. Sources on the same date are ordered by name. The returned original quotes expose their age and source. Conversion uses exact rational arithmetic and rounds once per amount, ties away from zero in destination minor units.

Use `planfi ops schema save-currency-budget-records` for the account, posting and target shapes. Opening balances are immediately before that date’s postings. Use positive amounts for expenses, refunds and both sides of a transfer. A foreign-currency liability can open negative. Replaying an identical record is safe. Supply the earlier `previous` amount to change a native monthly target. To switch the report itself, save another reporting currency and rerun it against the same evidence. [Example records](../examples/household-fx-budget.json) · [Rate book](../examples/household-fx-rates.json)
