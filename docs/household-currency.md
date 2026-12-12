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
- `netWorth` is complete for the recorded accounts when all their values are known. `knownNetWorth` shows the signed subtotal of valued records. A missing opening or rate makes the affected amount unknown and `missingAccountCount` identifies incomplete net worth. A missing spending conversion also makes the category’s affected total unknown. An empty household has an unknown net worth and a zero known subtotal. An observed zero balance stays known.
- Existing USD bank statements, reconciliations, posted categories, monthly targets, lender principal, restricted escrow and dated investment inventory supply values directly. Each owned investment is counted once, including any itemized holdings. A saved household USD opening plus posted deposit activity remains the combined cash balance. Later individual register closes appear as components of that balance. Without a household opening, individual registers supply the cash balances. Treat this opening as USD cash separate from native registers. Scenario projections, scheduled bills and unrecorded assets do not enter observed net worth. Use distinct IDs for native registers and imported USD bank destinations.
- A rate means units of the quote currency per one base-currency unit. PlanFi compares an exact pair in either direction with a two-leg EUR conversion from one source on one date. It chooses the freshest evidence on or before the valuation date. The exact pair wins a same-date tie. Sources on the same date are ordered by name. The returned original quotes expose their age and source. Conversion uses exact rational arithmetic and rounds once per amount, ties away from zero in destination minor units.

Use `planfi ops schema save-currency-budget-records` for the account, posting and target shapes. Opening balances are immediately before that date’s postings. Use positive amounts for expenses, refunds and both sides of a transfer. A foreign-currency liability can open negative. Replaying an identical record is safe. Supply the earlier `previous` amount to change a native monthly target. To switch the report itself, save another reporting currency and rerun it against the same evidence. [Example records](../examples/household-fx-budget.json) · [Rate book](../examples/household-fx-rates.json)

## Split a native expense or refund across categories

For a native `expense` or `refund` posting spanning multiple spending categories (such as a EUR 140.00 purchase split into EUR 90.00 `groceries` and EUR 50.00 `household`, or a JPY 1500 purchase split into JPY 1000 and JPY 500), omit `category` and supply `allocations` as an array of `{category, amount}` entries. Each allocation must use a distinct lowercase category ID, match the posting's currency, have a positive minor-unit amount (mixed-sign splits are unsupported), and sum exactly to `amount` in the currency's ISO minor units. Supplying both `category` and `allocations`, reusing a category, using another currency, passing a non-positive amount, or differing by even one minor unit fails with `invalid_input` and an RFC 6901 `error.pointer` with zero mutation.

```sh
scratch=$(mktemp -d)
planfi --db "$scratch/split.sqlite" ops set-reporting-currency <<'JSON'
{"currency":"EUR"}
JSON
planfi --db "$scratch/split.sqlite" ops save-currency-budget-records <<'JSON'
{
  "accounts": [{"id": "euro-cash", "date": "2026-01-01", "opening": {"currency": "EUR", "amount": "200.00"}}],
  "postings": [{
    "id": "eur-split",
    "date": "2026-01-10",
    "account": "euro-cash",
    "kind": "expense",
    "amount": {"currency": "EUR", "amount": "140.00"},
    "allocations": [
      {"category": "groceries", "amount": {"currency": "EUR", "amount": "90.00"}},
      {"category": "household", "amount": {"currency": "EUR", "amount": "50.00"}}
    ]
  }]
}
JSON
planfi --db "$scratch/split.sqlite" --json ops household-currency-report <<'JSON'
{"asOf":"2026-01-31"}
JSON
```

`household-currency-report` deducts (or credits, for a refund) the source account once (leaving EUR 60.00 in `euro-cash`) and expands each allocation into its own `postings` line and `categories` total (EUR 90.00 `groceries`, EUR 50.00 `household`). Existing single-`category` postings remain unchanged.


## Link a transfer to a USD bank statement

For an actual transfer between an imported USD account and a native register, identify the original bank posting by its destination, original FITID, and posting date. Enter the settled positive amount on each side. The engine checks the actual USD debit or credit and links the existing bank row. Both the normal category report and the household currency report then exclude that movement from spending. The USD cash leg is counted once. Separate settlement dates produce an in-transit balance until both accounts have posted.

The example links an existing USD 120 debit from checking to EUR 100 settled in euro savings. Import the supplied synthetic bank statement and open the native account first. The example uses a separate temporary database.

```sh
scratch=$(mktemp -d)
planfi --db "$scratch/transfer.sqlite" ops import-bank-statement examples/household-fx-bank.json
planfi --db "$scratch/transfer.sqlite" ops save-currency-budget-records examples/household-fx-linked.json
planfi --db "$scratch/transfer.sqlite" --json ops household-currency-report examples/household-fx-report.json
```

The imported bank account also needs a dated opening or closing observation for complete net worth. A posted transfer is still identifiable without that balance. If the bank later corrects the original posting, remove the link using `unlinkBankTransfers`, correct the original evidence and link the settled amounts again. Removing a link preserves the original USD posting and its earlier category evidence. [Imported bank input](../examples/household-fx-bank.json) · [Linked transfer input](../examples/household-fx-linked.json)
