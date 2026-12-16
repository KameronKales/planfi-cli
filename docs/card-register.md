# Reconcile a credit card and its payment account

Use a development build with credit-card statement imports. Budget accepts one USD credit-card statement per request in OFX, QFX or mapped CSV. For OFX and QFX, use the issuer identifiers described below. Choose a stable issuer ID for `bankId`, copy the issuer’s `CCACCTFROM/ACCTID` to `accountId` and name the card in `destination`. The issuer ID distinguishes institutions that use the same account identifier. The card statement carries signed ledger balances, so a $20 amount owed is a −$20 statement close.

The [worked example](../examples/card-register.json) starts with $1,000 in checking and a zero opening card balance. Its $120 grocery purchase and $20 merchant refund create $100 of spending. An $80 payment reduces checking to $920 and leaves $20 owed, giving $900 in net assets. The [smaller payment](../examples/card-register-60.json) leaves $940 cash and $40 owed.

For an issuer CSV, use a built-in preset (`csvPreset: "amex-card"`, `"chase-card"`, `"capital-one-card"`, or `"auto"` for unambiguous headers—see [institution CSV presets](operations-budget.md#use-a-built-in-institution-csv-preset) and the [synthetic preset example](../examples/bank-csv-presets.json)) or choose `csvMapping.accountType: "credit-card"`. Omitted or `"deposit"` selects checking or savings. Name the issuer and account consistently across exports. The [manual issuer CSV example](../examples/card-register-csv.json) uses negative charges, positive credits, signed USD cents and stable references matching the issuer’s OFX identifiers. If charges appear positive on a custom CSV (such as American Express), select `csvPreset: "amex-card"` (or `"auto"` on 5-column/extended Amex headers), or set `csvMapping.invertAmountSign: true` (with `amountFormat: "currency"` when amounts include `$`, `,`, or accounting parentheses) on a signed `amountColumn`, or map separate nonnegative debit and credit columns. Omit `csvRunningBalanceOpening` for credit cards. For rows missing a reference, use the [reviewed CSV workflow](operations-budget.md#import-an-original-csv-without-transaction-ids) on the original export. Confirm a positive row as either a merchant refund with an allocation or a payment from checking. Enter the issuer’s signed statement balance as `bankClose` on reconciliation.

If an earlier import treated card rows as deposits, PlanFi reports an account-type conflict and preserves the household. To recover, use a fresh working copy of the backup taken immediately before that import:

```sh
planfi data verify before-import.sqlite
planfi --db before-import.sqlite data copy recovered.sqlite
```

On `recovered.sqlite`, apply the issuer CSV with the credit-card mapping, replay subsequent household changes, and reconcile both balances before selecting the recovered database. Keep the original household for comparison. Without a pre-import copy, reconstruct a separate household from the original records and reconcile it. Renaming the card and importing it into the old household would double count the original postings.

1. Record opening cash in Budget. Use `ops preview-bank-statement` and `ops import-bank-statement` on the example’s `card` and `checking` requests, in either order.
2. Use `allocations` by FITID for purchases and merchant refunds. Identify the payment on **both** statements in `transfers` with the same stable ID, the opposing destination and `cardPayment: true`. The checking debit reduces deposit cash on its own posting date. The issuer credit reduces debt. A purchase or merchant refund changes card spending without changing checking cash. Read `ops category-spending` for purchases and refunds and `ops bank-transfers` for the original payment identifiers and pending or paired status.
3. Send both `reconciliation` requests to `ops finish-bank-reconciliation`. Supply the prior signed card balance for the first reconciliation. Future reconciliations use the preceding receipt. Inspect ambiguous matches and unresolved differences with the preview operations. Reimporting an unchanged statement preserves the original postings.
4. In a saved scenario, name a modeled debt after the card destination and enter its rate and payment assumptions. Select the corresponding Budget month using `ops use-budget-cash`. Call `ops forecast-with-accounts` with `{"scenario":"home","months":1,"accountIds":[],"cardLiabilities":[{"destination":"visa","date":"2024-01-31"}]}`. The reconciled amount replaces the scenario’s opening debt for this projection. Inspect opening `cash`, `debtBalance` and `netWorth`. Use the same request with `ops saved-forecast-receipt` to freeze and replay the result. Go clients use `Household.ImportBankStatement`, `FinishBankReconciliation`, `ForecastWithAccounts` and `ForecastWithAccountsReceipt`.

The household projection requires matching statement dates, completed reconciliations and both recorded sides of payments through that date. A card with a positive issuer credit balance needs separate asset treatment. A change to one account’s statement never silently edits another account. Credit-card issuer correction records need manual review.

**Scheduled payments.** Budget’s existing card schedule books an expected statement payment against future cash. The posted register records the actual debit when it appears on checking. Use one method for a given payment month and remove an overlapping estimate before linking cash. Register imports do not calculate a payment due date, APR or minimum payment from the issuer statement. Cash-flow reports show the payment as a transfer. Category spending shows the purchase and refund on their actual dates. Category envelopes deduct assigned purchases on their posting date and restore a merchant refund to its assigned category, including refunds in later months. `cardPaymentReserve` holds cash for known unpaid charges until the checking debit posts. A surplus on one card does not release a reserve owed on another. Record the first card opening through reconciliation to include pre-existing debt. Before that opening is known, the reserve covers imported activity only. With $200 assigned to groceries, the $80 payment leaves $100 available for groceries, $20 reserved for the card and $800 unassigned, totaling $920 of checking cash. Unfunded spending can leave its category negative. Available-to-assign cash still covers the card reserve and every positive category balance.

The examples were independently checked with GnuCash 5.10’s accounting engine and libofx. [GnuCash credit-card accounting](https://www.gnucash.org/docs/v5/C/gnucash-guide/chapter_cc.html)

## Reconcile posted card interest and fees

Use the issuer's original OFX or QFX statement with the development build. Negative `INT`, `FEE` and `SRVCHG` identify interest charged, fees and service charges on a credit-card account. Each increases the amount owed on its bank posting date. Keep the issuer's stable transaction IDs across imports. Assign these debits to your expense categories through `allocations` or merchant rules. A payment still needs an explicit link to its checking debit.

The [posted charges example](../examples/card-finance-charges.json) adds $12.34 interest, a $4.50 fee and a $1.25 service charge to the $120 purchase and $20 grocery refund. At January 31, $18.09 is in `card-charges`, $100.00 is in groceries and paying $80 leaves $920.00 checking and $38.09 owed. Positive interest or fee reversals require separate review. Future interest assumptions belong in the scenario's debt model.

## Pair transfers and credit-card payments after import

When checking, savings, and credit-card statements are imported in separate sessions without pre-coordinated `transfers`, use `ops preview-bank-transfer-matches` to discover opposite-sign candidate pairs within a posting-date window (default `maxDayDelta: 5`, range `0..30`) and `ops pair-bank-transfers` to link them atomically without re-importing raw statement files.

- **Deposit-to-deposit transfers (`unmatched-pair`)**: pairs an unclassified checking/savings debit with an exact opposite-sign credit on another deposit account, clearing any merchant-rule auto-attribution and eliminating double-counted expense/income in `budget-month` and `category-spending`.
- **Pending credit-card payments (`pending-completion`)**: pairs an unclassified checking/savings debit with an already-imported pending credit-card payment leg, adopting the pending leg's `transferId` so completed reconciliations stay balanced and re-importing original statements remains duplicate-safe.

```sh
# 1. Seed two opposite-sign postings in separate accounts
printf '{"id":"chk-xfer-1","destination":"checking","date":"2026-01-10","payee":"Transfer to Savings","amount":{"currency":"USD","amount":"-312.45"}}\n' \
  | planfi --db pair-demo.sqlite --json ops save-manual-posting
printf '{"id":"sav-xfer-1","destination":"savings","date":"2026-01-12","payee":"Transfer from Checking","amount":{"currency":"USD","amount":"312.45"}}\n' \
  | planfi --db pair-demo.sqlite --json ops save-manual-posting

# 2. Preview candidate pairs (read-only)
printf '{}\n' | planfi --db pair-demo.sqlite --json ops preview-bank-transfer-matches

# 3. Pair using the suggestedTransferId and posting revisions from the preview
# (set "cardPayment": true when the credit leg is a credit-card account)
printf '{"pairs":[{"transferId":"<suggestedTransferId>","debit":{"destination":"checking","fitId":"chk-xfer-1","revision":"<debitRevision>"},"credit":{"destination":"savings","fitId":"sav-xfer-1","revision":"<creditRevision>"}}]}\n' \
  | planfi --db pair-demo.sqlite --json ops pair-bank-transfers

# 4. Verify the paired transfer
printf '{}\n' | planfi --db pair-demo.sqlite --json ops list-bank-transfers
```

Go clients call `Household.PreviewBankTransferMatches` and `Household.PairBankTransfers` against the same household.

