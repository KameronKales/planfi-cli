# Review a bank correction

Banks can send an OFX replacement or deletion for a transaction previously posted to the same account. Preview the change and confirm the exact evidence. A replacement changes the existing cash flow. A deletion removes its effective amount and retains both bank IDs in the recorded evidence.

## Replace a debit

From the repository root, use a temporary household to run the examples.

```sh
planfi --db demo.sqlite --json ops import-bank-statement <examples/bank-statement.json
planfi --db demo.sqlite --json ops finish-bank-reconciliation <examples/bank-reconciliation.json
planfi --db demo.sqlite --json ops preview-bank-statement <examples/bank-correction-replace.json >preview.json
jq '.result.rows[0].correction' preview.json
```

The bank issued correction `JUN-R1` for debit `JUN-02`. Its original amount was −$75.50 and its replacement is −$70.50, a $5.00 increase in cash. After reviewing the original FITID, payee, dates and amounts, submit the token from that preview.

```sh
jq --arg token "$(jq -r '.result.rows[0].correction.confirmationToken' preview.json)" \
  '.confirmCorrections={"JUN-R1":$token}' examples/bank-correction-replace.json |
  planfi --db demo.sqlite --json ops import-bank-statement
planfi --db demo.sqlite --json ops preview-bank-reconciliation <examples/bank-reconciliation.json
printf '%s\n' '{"destination":"checking"}' | planfi --db demo.sqlite --json ops bank-reconciliations
```

The effective household and linked scenario gain $5.00, closing at $1,129.50. The January receipt still records $1,124.50. Previewing that closed date returns `changed-after-reconciliation`, the original figures, the current calculation and the latest correction ID. Clearing the $5.00 adjustment on the next statement carries it forward once.

## Delete a posting

Preview `examples/bank-correction-delete.json` after the replacement. The bank's new `JUN-D1` targets `JUN-R1` and identifies the original `JUN-02`. The evidence shows a $70.50 increase, bringing effective cash to $1,200.00. After review, supply the new preview token under `confirmCorrections.JUN-D1`. To retrieve the confirmed chain in order, run `echo '{"destination":"checking","fitId":"JUN-02"}' | planfi --db demo.sqlite --json ops bank-correction-history`. An original, replacement or deletion ID resolves the same history. Replaying an accepted correction returns its original evidence and a duplicate status.

When a corrected spending amount has an existing split, supply replacement amounts under `allocations` using the new correction FITID. Each amount is positive and their total must equal the magnitude of the replacement. The preview token covers that split as well as the bank correction. A deleted purchase or refund disappears from the current category report.

A stale token, missing target, different account or conflicting correction prevents the entire statement from importing. Preview again if the underlying posting changed. This path handles ordinary posted USD bank transactions. Use the existing owned-transfer review for an account-to-account transfer.

Go callers use `Household.PreviewBankStatement` and `Household.ImportBankStatement` with `BankStatementRequest.ConfirmCorrections`. Read `BankStatementRow.Correction` before choosing a change. Retrieve signed receipts with `Household.BankReconciliations`, and current comparisons with `Household.PreviewBankReconciliation`.

## Reference

OFX Banking 2.2 §11.4 defines the correction FITID, target FITID and REPLACE / DELETE actions. The example exposes a human confirmation step for household changes. [Financial Data Exchange, OFX 2.2](https://financialdataexchange.org/common/Uploaded%20files/OFX%20files/OFX%202.2.pdf#page=225)

Actual Budget 26.12.0 independently produced $1,124.50, $1,129.50 and $1,200.00 using its transaction-edit and delete APIs. That comparison covers posted cash. The public CLI checks separately exercise OFX confirmation and closed-receipt evidence. [Reproduce the Actual comparison](../examples/benchmarks/actual/bank-corrections.cjs) · [Actual transaction API](https://actualbudget.org/docs/api/reference/#updatetransaction)
