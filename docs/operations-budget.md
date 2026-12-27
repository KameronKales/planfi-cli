# PlanFi Operations: Household Cash, Budget, Bank Statements and Envelopes

Back to [Use PlanFi in your app](operations.md) (`planfi guide operations`).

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

## Reload a Budget edit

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

## Manage card schedules and statements

Use `ops save-card` (`Household.SaveCard`) and `ops save-card-statement` (`Household.SaveCardStatement`) to create or revise native Budget card schedules and booked statement totals with typed USD amounts and optimistic revision checks. Both operations are write-gated under `planfi mcp`: read-only MCP rejects them with `write_not_permitted`, and `planfi mcp --allow-writes` dispatches them. Legacy `planfi budget save-card` and `planfi budget save-card-statement` remain compatible and share the same underlying card records and revisions.

```sh
db="$(mktemp -d)/household.sqlite"
echo '{"date":"2030-12-01","amount":{"currency":"USD","amount":"1000.00"}}' |
  planfi --db "$db" --json ops set-opening-cash
echo '{"id":"everyday","name":"Everyday Card","closingDay":26,"paymentDay":20}' |
  planfi --db "$db" --json ops save-card
echo '{"cardId":"everyday","paymentMonth":"2031-01","amount":{"currency":"USD","amount":"10.07"}}' |
  planfi --db "$db" --json ops save-card-statement
echo '{"paymentMonth":"2031-01"}' |
  planfi --db "$db" --json ops upcoming-card-statements
```

Booking the January 2031 statement records `statementCloseDate: "2030-12-26"`, `paymentDate: "2031-01-20"`, and a write `revision`. Cash stays `$1,000.00` on December 26 (statement close creates no cash debit) and drops once by `$10.07` to `$989.93` on January 20, replacing any payment-month estimate. Booking `{"currency":"USD","amount":"0.00"}` marks the statement entered (`statementEntered: true`) with a zero debit. Supply the returned `revision` to update a saved card or booked statement; stale revisions fail with `revision_conflict` and commit no write, and statement edits preserve the originally booked close, payment, and optional purchase dates even if the card schedule changes later.

## Refresh a bank register

Use `bank-register-changes` on the development CLI to read a snapshot or refresh a cached destination from its previous cursor. The [register changes guide](bank-register-changes.md) explains how to apply upserts and removals.

## Import a local bank statement

Use a development CLI with `ops preview-bank-statement REQUEST.json`, then `ops import-bank-statement REQUEST.json` on the same household. Go callers use `Household.PreviewBankStatement` and `Household.ImportBankStatement`. Both take `BankStatementRequest`. The executable sample is [bank-statement.json](../examples/bank-statement.json).

Set `bankId` and `accountId` to the identifiers in the file, choose a stable household `destination`, and put the local statement text in `statement`. One bank/account pair maps to one destination. The input subset is a single USD checking or savings statement in UTF-8 or ASCII, OFX 1.x SGML or OFX 2.x XML, including QFX files with that structure. The importer accepts posted positive CREDIT and negative DEBIT rows with FITID, payee, bank-local date and whole cents. Posted XFER rows require an explicit owned-account transfer selection. For a credit-card statement, follow the [card register guide](card-register.md). Review unposted transactions separately and confirm bank-supplied corrections before applying them.

Preview shows each signed amount, FITID, and status. A single household schedule occurrence with the same payee (case-insensitive), local date, direction and cents matches automatically. With multiple candidates, supply a `matches` object keyed by FITID and choose a schedule ID or `"separate"`. Saved schedules are household-wide. Inspect proposed matches when multiple accounts pay the same vendor. Matched observations replace that occurrence in Budget and linked Invest cash. An import with any unresolved conflict commits zero changes. An unchanged FITID on the same bank account is a duplicate, including in overlapping statements. Changed details require review.

The invented statement reports January 31 bank cash of $1,124.50. Set January 1 opening cash to $1,000, import once, then read `ops budget-month` for January 2024. With no other cash flows it closes at $1,124.50. A statement close belongs to its bank account. It appears in the preview as evidence and never overwrites aggregate household cash.

### Map a bank CSV to posted transactions

Go callers supply either `BankStatementRequest.CSVPreset` or `BankStatementRequest.CSVMapping` (a `*planning.BankCSVMapping`) and the UTF-8 CSV text in `Statement`. CLI callers supply `csvPreset` or `csvMapping` (mutually exclusive) and `statement` in the same JSON request. Use `ops schema preview-bank-statement` for the field names and supported preset enums. Omit both for OFX/QFX. Map one USD deposit account or credit card per file. Use the same `bankId`, `accountId` and `destination` across all exports for that account.

#### Use a built-in institution CSV preset

Set `csvPreset` to `"chase-checking"`, `"chase-card"`, `"amex-card"`, `"capital-one-card"`, or `"auto"` for unambiguous header detection. Go callers can also inspect `planning.BankCSVPresets()` and call `planning.DetectBankCSVPreset(statement)`.

- `chase-checking`: deposit account (`Posting Date` `MM/DD/YYYY`, `Description`, signed `Amount`, optional `Balance` verified in `newest_first` order when `csvRunningBalanceOpening` is supplied). Trims Chase Checking's single trailing empty comma column and whitespace-only blank lines while preserving 1-based physical `csvLine` numbers.
- `chase-card`: credit card (`Post Date` `MM/DD/YYYY`, `Description`, signed `Amount` where charges are negative and credits/payments are positive).
- `amex-card`: credit card (`Date` `MM/DD/YYYY`, `Description`, signed `Amount` with automatic sign inversion so positive Amex charges become PlanFi negative debits and negative/parenthesized credits become PlanFi positive credits). Extended exports with a `Reference` column automatically map `Reference` (stripping symmetric `'...'` Excel wrappers) and fall back to `review_missing` only on blank reference cells.
- `capital-one-card`: credit card (`Posted Date` `YYYY-MM-DD`, `Description`, split nonnegative `Debit` and `Credit` columns).
- `"auto"`: matches only unambiguous institution header signatures and fails closed with `invalid_input` at `/csvPreset` on generic 3-column `Date,Description,Amount` files (select explicit `"amex-card"` or manual `csvMapping` instead). When `csvPreset` is supplied, `BankStatementResult.csvPreset` reports the resolved built-in preset ID.

Presets parse amounts with strict US currency formatting (`$`, valid 3-digit US comma grouping, and accounting parentheses `(12.34)` on signed columns) in exact integer cents, rejecting European decimal commas (such as `10,07`) and sub-cent precision. All CSV imports enforce a 4 MiB payload cap, 64-column header cap, and 100,000-row cap, and reject pending rows with blank posting dates. ID-less presets default to `referencePolicy: "review_missing"` and hash the resolved mapping so `"auto"` previews produce the same `rowToken` as explicit preset imports. Run the synthetic [institution CSV preset example](../examples/bank-csv-presets.json) (`amex` + `chaseChecking` with `csvRunningBalanceOpening: $1,000.05`) on a disposable household.

#### Custom `csvMapping`

Supply `currency: USD`, an explicit `dateFormat` (`YYYY-MM-DD`, `MM/DD/YYYY` or `DD/MM/YYYY`), and the exact `dateColumn` and `payeeColumn` names. Map the bank’s transaction ID with `referenceColumn` when available. Supply `amountColumn` for signed dollars, or both `debitColumn` and `creditColumn` with a positive amount on exactly one side and blank or zero on the other. Custom mappings default `amountFormat` to `"plain"` (strict decimal USD without symbols or commas) and `invertAmountSign` to `false`; opt in to `amountFormat: "currency"` for `$`/`,`/parentheses parsing and `invertAmountSign: true` on signed `amountColumn` exports that report charges as positive numbers. Use comma-delimited headers and records with standard CSV quoting. Dollar values support up to two decimal places. Header names must be unique, and each mapping must refer to a different header. Errors identify the source line for malformed records; the whole file must pass before any postings are committed.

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

If statements were imported separately without pre-assigned `transfers`, call `preview-bank-transfer-matches` to discover opposite-sign candidate pairs (including pending credit-card payment completions) and `pair-bank-transfers` to link them atomically by posting `revision` without re-importing the original files. See [Pair transfers and credit-card payments after import](card-register.md#pair-transfers-and-credit-card-payments-after-import).

## Split a bank purchase or record a refund

In a development build, download [the invented split/refund request](../examples/split-refund.json). On a fresh household with $1,000 of opening cash on January 1, 2024, it imports $200 of wages, one $75.50 purchase and a $10 food refund. The statement closes at $1,134.50. Grouping the purchase by purpose leaves $40 net food and $25.50 household spending.

```sh
planfi --db family.sqlite ops preview-bank-statement split-refund.json
planfi --db family.sqlite ops import-bank-statement split-refund.json
printf '%s\n' '{"month":"2024-01"}' | planfi --db family.sqlite ops category-spending
```

In a statement request, `allocations` maps a bank FITID to an array of positive USD amounts and distinct lowercase category IDs. The amounts must sum to the absolute bank amount. Allocating a credit designates a refund. Ordinary unallocated credits continue to represent income. Owned-account transfers cannot carry spending splits. A debit matched to a scheduled bill inherits its category until you explicitly split it.

[Reusable merchant rules](merchant-rules.md) can allocate new purchases during statement preview and import, and retroactively categorize existing eligible purchases with `preview-merchant-rules` and `apply-merchant-rules`. Use `save-merchant-rule` to create, edit or disable and `list-merchant-rules` to inspect the rule revisions.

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

## Quote a one-time transfer to a brokerage

Use `ops investable-surplus` or Go's `Household.InvestableSurplus` to review what your household could invest after a chosen day's postings. Select a saved taxable brokerage ID, a deposit date, an inclusive horizon, a nonnegative unassigned cash floor, and a share in integer basis points (5,000 means 50%). The floor is cash to protect **in addition to** positive category balances and the reserve for unpaid card charges. This is one transfer over a defined period; the quote creates no trade, deposit, or ledger entry.

The quote follows each relevant date's projected household operating cash, scheduled payments and category moves. It subtracts positive funded envelope balances and outstanding card-payment reserves. An earmarked bill consumes that category as it comes due. The first date with the lowest unreserved cash determines the quote. A negative envelope cannot fund a new transfer. Only cash above the additional floor is eligible, and the elected share rounds down to a cent. Inspect `limitingDate`, `householdCash`, `categoryReserve`, `cardPaymentReserve`, signed `unreservedCash`, `surplus` and `proposedTransfer`. A real zero or negative cash balance yields a zero quote; a missing opening balance requires an observation first. Choose a transfer date after closed Budget months.

With $2,500 cash, $1,100 rent due January 5 and a $1,000 independent floor, a 50% share proposes $200. A funded $200 roof reserve reduces that to $100. Funding the very same rent in advance leaves the $100 proposal unchanged. A future $350 school earmark instead lowers the proposal to $25 for a January 31 horizon. Run `./planfi guide example investable-surplus` to compare the horizons, cents and account balances. The quote uses combined household operating cash. Review the originating bank account and timing before authorizing any actual payment. [Runnable household inputs](../examples/investable-surplus.json)

Check `readiness` before using the quote. An estimated or missing card payment, or an uncovered day, makes it `provisional`. The amount then reflects the available evidence and covered days. `cashObservation` gives the opening balance or reconciled month-end that anchors the calculation. `cashCoverage` shows the checked interval and the first uncovered day, even when that day has no postings. `cardInputs` lists payments due in the requested interval with an `entered`, `entered_zero`, `estimated`, or `missing` status. Only `missing` has an unknown amount. [Worked card statement example](walkthroughs/sweep-quote-readiness.md)

### Investable surplus funding source

On `investable-surplus`, keep the top-level `accountId` for the receiving brokerage. To quote from checking or savings, add `fundingSource.accountId` for the paying account, the `accounts` and optional `transfers` from the `project-account-cash` operation, and an optional positive USD `targetTransfer`. Give each operating account its own dated opening cash, floor and direct entries. Include all operating accounts needed to reconcile their projected household total with Budget every day in the requested period. Enter internal movements once as a two-sided transfer. The quote tests the named funding account’s floor. The individual calendars from `project-account-cash` show reserve breaches in other accounts. An unknown balance or unreconciled cash timeline needs a corrected input before quoting.

The top-level `proposedTransfer` is the amount available for the requested day. `reserveBasis` is `unassigned_cash`. The separate `operatingCashLimit` gives the lowest covered operating close and its headroom against the same floor before earmarks. Read `categoryReserve`, `cardPaymentReserve`, `unreservedCash`, and `surplus` at `limitingDate` to see the household limit after earmarks. The operating and unassigned limits can have different dates.

`fundingAccountStatus` is `unavailable` for a household-only quote and `checked` when the source account timeline is supplied. `fundingSource.householdShare` is the elected share of household surplus. `fundingSource.available` and `fundingSource.limitingDate` give the paying account's capacity above its own floor and the date it is lowest. The top-level `limitingConstraint` identifies `household`, `source`, or `both`. If a target was requested, inspect `fundingSource.target.status` and `earliestDate`. A feasible target also reports that day’s `capacity`, `sourceLimitingDate`, `householdLimitingDate` and `limitingConstraint` for the remaining period. A `not_feasible` result has no date in the selected period. [Worked sweep limits example](walkthroughs/sweep-quote-limits.md)

### Review a month-end brokerage sweep

Use `ops month-end-sweep-review` or Go's `Household.MonthEndSweepReview` to combine month-end closing cash, automatic quote-date advancement after confirmation, outstanding card statements, reserve breakdown (`reserveBasis: "unassigned_cash"`), and missing-input diagnostics in one read-only snapshot.

Before `month` is confirmed via `reconcile-month`, `close.closingSource` is `"projected"` and `quoteDate` defaults to the last calendar day of `month` (`quoteDateReason: "month_end"`). Once `month` (or a later month) is confirmed, `close.closingSource` becomes `"reconciled"` and `quoteDate` automatically advances to the first day of the next open month (`quoteDateReason: "next_open_month"`), avoiding the closed-month rejection on `investable-surplus`. Supply an optional `quoteDate` override to inspect a specific later day in an open month (`quoteDateReason: "explicit"`).

Omitting `accountId` or `fundingSource` does not error: `missingInputs` flags `"destination_account"` and/or `"funding_source"` (and `"opening_cash"` or `"cash_coverage"` when cash coverage is absent), while `breakdown` still reports `limitingDate`, `operatingCashLimit`, earmark reserves, `surplus`, and `proposedTransfer` whenever covered cash exists. When both covered cash and a taxable brokerage `accountId` are present, `quote` matches `InvestableSurplus` bit-for-bit. `outstandingStatements` lists `missing` and `estimated` card cycles sorted by `(statementCloseDate, paymentDate, cardId)` and drops settled current-month cycles once `month` is reconciled.

The review writes nothing. Once you decide to execute a sweep, record the actual paired Budget debit and brokerage credit with `planfi invest transfer -from budget -to brokerage` using a stable `-id` so retries are idempotent (`already_posted: true`). Run `./planfi guide example month-end-sweep-review` for the complete offline walkthrough. [Month-end sweep review walkthrough](walkthroughs/month-end-sweep-review.md)

## Compare monthly spending with a category target

Use a development build and a synthetic `--db FILE`. Run the [monthly grocery example](../examples/monthly-category-plan.json) in order. Each item names an `ops` operation and its input. From Go, call `Household.SaveCategorySpendingTarget` and `Household.CategorySpendingPlan`.

```sh
db="$(mktemp -d)/household.sqlite"
jq -c '.[]' examples/monthly-category-plan.json | while IFS= read -r step; do
  printf '%s' "$step" | jq '.input' | planfi --db "$db" --json ops "$(printf '%s' "$step" | jq -r .operation)"
done
```

For January, $410 in groceries less a $20 refund leaves $390 net posted. The $400 target leaves $10 to spend within that plan. An envelope with $75 carried forward and $250 assigned shows a $65 deficit. These figures answer different household questions. Changing the target changes the variance. Moving cash changes the envelope balance.

`basis: posted_to_date` means the variance uses the currently recorded bank, card, loan-expense and escrow activity included in `category-spending`. An empty history shows zero posted transactions and does not establish that all accounts have been reconciled. `fundedAtMonthEnd` uses the dated Budget envelope policy, including assignments and scheduled activity through the end of the month. It is unknown when the month end falls outside the opening cash observation’s ten-year projection window or no opening observation exists. Use the [reconciled spending baseline](operations-forecasts.md#estimate-retirement-spending-from-completed-statements) for a retirement assumption based on complete statements.

Send the latest returned `revision` to replace the amount. To clear a target, send `"clear": true` with that revision and omit `target`. A known $0.00 limit gives a numeric variance. An unset limit makes both the target and variance unknown. Targets apply to the selected calendar month only.

## Split available cash across dated targets

On a current source build, use `ops quote-envelope-priorities` or `Household.QuoteEnvelopePriorities`. Supply the review date and an ordered `targets` array. Each target contains a distinct category, its desired balance and an exclusive due date. Put the category you want to fund first at the start of the array.

The [example input](../examples/prioritized-envelope-targets.json) leaves $175 unassigned after setting money aside for rent and roof repairs. The household needs $120 for insurance now and a $266.67 roof installment. Insurance first proposes $120 for insurance and $55 for the roof. Roof first proposes $175 for the roof. Run both orders against a disposable household:

```sh
./planfi guide example prioritized-envelope-targets
```

Read each item's `requiredNow`, `proposed` and `shortfall` as this review's installment, affordable assignment and unfunded installment. `funded` is today's category balance. `committedNet` counts existing future assignments into and out of that category strictly before the deadline. The quote respects other existing assignments and the cash reserved for credit card payments. An overdue target reports `deadline_reached` if it still needs funding. Its installment is zero because the funding window has closed.

The quote leaves the Budget ledger untouched. To accept it, post each positive proposal in the returned order using `move-category-funds` with an individual retry-safe move ID. Recheck the ledger if another transaction or assignment intervenes. A new quote uses the balances and commitments recorded at that time.

## Fund monthly envelopes from saved category targets

To fund multiple envelopes in one atomic step from saved monthly USD category spending targets (`save-category-spending-target`), use `ops preview-envelope-funding` (read-only) and `ops apply-envelope-funding` (write), or `Household.PreviewEnvelopeFunding` and `Household.ApplyEnvelopeFunding` in Go.

Each target category's monthly funding requirement is `max(0, target - (currentBalance + monthNetOutflows))`, where `monthNetOutflows` counts bank expenses/refunds, unlinked scheduled expenses, and non-transfer credit-card charges/refunds from the start of the month (or opening cash date) through `date`. Re-running on a second paycheck within the month tops up remaining underfunded categories without double-funding categories that were already funded and partially spent. Supply optional `priorities` (remaining targets follow alphabetically), `shortfallPolicy` (`"priority"` default or fail-closed `"fail"`), `batchId` (default `"fund-" + date`), and `expectedRevisions` (the `targetRevisions` map from preview). See the [monthly envelope funding walkthrough](walkthroughs/monthly-envelope-funding.md).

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

## Compare scheduled bills against bank postings

Use `ops bill-variance` (or `Household.BillVariance` in Go) to compare scheduled USD Budget expenses against posted bank or card debits without mutating the household. Supply `month` (`YYYY-MM`) for a single calendar month, or add `throughMonth` to inspect a contiguous range of up to 12 months. Optional `asOf` (`YYYY-MM-DD`, defaulting to the end of `throughMonth`) separates past-due bills from upcoming ones, and optional `dateWindowDays` (`0`–`14`, default `5`) controls how many days before or after a scheduled date an actual posting can match across month boundaries.

Run a self-contained offline example against a disposable household:

```sh
db="$(mktemp -d)/household.sqlite"
echo '{"date":"2026-01-01","amount":{"currency":"USD","amount":"6000.00"}}' | planfi --db "$db" --json ops set-opening-cash
echo '{"entry":{"id":"fiber","name":"Fiber Internet","kind":"expense","frequency":"monthly","startDate":"2026-01-05","category":"utilities","amount":{"currency":"USD","amount":"65.00"}}}' | planfi --db "$db" --json ops save-entry
echo '{"entry":{"id":"rent","name":"Oak Rent","kind":"expense","frequency":"monthly","startDate":"2026-01-31","category":"housing","amount":{"currency":"USD","amount":"1800.00"}}}' | planfi --db "$db" --json ops save-entry
echo '{"id":"fit-fiber-jan","destination":"checking","date":"2026-01-05","payee":"Fiber Internet Autopay","amount":{"currency":"USD","amount":"-65.00"}}' | planfi --db "$db" --json ops save-manual-posting
echo '{"id":"fit-fiber-feb","destination":"checking","date":"2026-02-05","payee":"Fiber Internet Autopay","amount":{"currency":"USD","amount":"-72.50"}}' | planfi --db "$db" --json ops save-manual-posting
echo '{"id":"fit-rent-feb2","destination":"checking","date":"2026-02-02","payee":"Oak Rent LLC","amount":{"currency":"USD","amount":"-1800.00"}}' | planfi --db "$db" --json ops save-manual-posting
echo '{"id":"fit-sub-jan","destination":"checking","date":"2026-01-14","payee":"StreamBox #1001","amount":{"currency":"USD","amount":"-14.99"}}' | planfi --db "$db" --json ops save-manual-posting
echo '{"id":"fit-sub-feb","destination":"checking","date":"2026-02-14","payee":"StreamBox #2002","amount":{"currency":"USD","amount":"-14.99"}}' | planfi --db "$db" --json ops save-manual-posting
echo '{"month":"2026-01"}' | planfi --db "$db" --json ops bill-variance
echo '{"month":"2026-01","throughMonth":"2026-02"}' | planfi --db "$db" --json ops bill-variance
```

In the January report, `Oak Rent` scheduled for `2026-01-31` matches the `2026-02-02` clearing within the default ±5-day window (`status: "matched"`, `matchedDate: "2026-02-02"`). In the two-month report (`2026-01` through `2026-02`), `priceDrift` flags `Fiber Internet` rising from `$65.00` to `$72.50` (`monthlyDelta: "$7.50"`, `annualizedImpact: "$90.00"`), and `unmatchedRecurring` surfaces `StreamBox` across two distinct months (`estimatedAnnualCost: "$179.88"`).

Each item in `items` reports `matched`, `amount_changed`, `missing_past_due`, or `upcoming`, preserving matching even when a bank debit is split across multiple category allocations. Check `evidenceStatus` before acting on missing bills: `no_bank_postings` means zero bank postings were recorded for the requested window, `partial_month` means a `missing_past_due` bill falls after `latestPostingDate`, and `complete` means imported postings cover all due bills. Transfers and credit-card payments are excluded from `unmatchedRecurring`.

**Currency scope:** `bill-variance` operates strictly on USD Budget schedules and USD bank/card postings. Non-USD currency bill variance is out of scope.

## Detect unscheduled recurring charges

Use `ops detect-recurring-charges` (or `Household.DetectRecurringCharges` in Go) to deterministically scan imported USD bank or card postings for unscheduled recurring charges (`biweekly`, `monthly`, `quarterly`, `annual`) and subscription price creep without mutating the household. Optional `asOf` (`YYYY-MM-DD`, defaulting to the latest non-deleted posting date) and `lookbackMonths` (`2`–`36`, default `15`) define the scan window. Optional `destination` restricts the scan to one account, and `includeScheduled: true` opts into returning charges already matched to scheduled Budget bills alongside their `scheduledEntryId`.

Run a self-contained offline example against a disposable household:

```sh
db="$(mktemp -d)/household.sqlite"
echo '{"id":"sb-1","destination":"checking","date":"2026-01-15","payee":"StreamBox #101","amount":{"currency":"USD","amount":"-14.99"}}' | planfi --db "$db" --json ops save-manual-posting
echo '{"id":"sb-2","destination":"checking","date":"2026-02-15","payee":"StreamBox #102","amount":{"currency":"USD","amount":"-14.99"}}' | planfi --db "$db" --json ops save-manual-posting
echo '{"id":"sb-3","destination":"checking","date":"2026-03-15","payee":"StreamBox #103","amount":{"currency":"USD","amount":"-17.99"}}' | planfi --db "$db" --json ops save-manual-posting
echo '{"id":"tj-1","destination":"checking","date":"2026-01-04","payee":"Trader Joe'\''s","amount":{"currency":"USD","amount":"-112.40"}}' | planfi --db "$db" --json ops save-manual-posting
echo '{"id":"tj-2","destination":"checking","date":"2026-01-18","payee":"Trader Joe'\''s","amount":{"currency":"USD","amount":"-64.15"}}' | planfi --db "$db" --json ops save-manual-posting
echo '{"id":"tj-3","destination":"checking","date":"2026-02-02","payee":"Trader Joe'\''s","amount":{"currency":"USD","amount":"-88.90"}}' | planfi --db "$db" --json ops save-manual-posting
echo '{"id":"tj-4","destination":"checking","date":"2026-02-20","payee":"Trader Joe'\''s","amount":{"currency":"USD","amount":"-145.30"}}' | planfi --db "$db" --json ops save-manual-posting
echo '{"asOf":"2026-03-31","lookbackMonths":15}' | planfi --db "$db" --json ops detect-recurring-charges
```

In this example, `StreamBox` is detected as a `monthly` recurring charge (`activityStatus: "active"`, `priceStatus: "increased"`, `priceDelta: "$3.00"`, `priceDeltaBps: 2001`, `estimatedAnnualCost: "$215.88"`, `annualizedPriceDelta: "$36.00"`, `nextExpectedDate: "2026-04-15"`), while variable `Trader Joe's` grocery purchases are suppressed by the interval-regularity and amount-consistency gates. Check `evidenceStatus` before acting on an empty list (`no_bank_postings`, `insufficient_history`, or `complete`).

- **Active vs. stale/canceled classification (`activityStatus`):** Each candidate is classified relative to `asOf` using cadence-based staleness thresholds (`biweekly` >35 days, `monthly` >65 days, `quarterly` >130 days, `annual` >400 days since `latestDate`). Candidates within threshold are `"active"`; older streams are `"stale_or_canceled"`.
- **Active-only run-rate totals & ordering:** `totalAnnualizedCost` and `totalAnnualizedCreep` aggregate only `"active"` candidates so historical or canceled subscriptions do not inflate current run-rates. Candidates are sorted deterministically with `"active"` before `"stale_or_canceled"`, then by `estimatedAnnualCost` descending, `abs(annualizedPriceDelta)` descending, `merchant` ascending, and `destination` ascending.
- **Merchant separator normalization:** Separator punctuation (`*`, `#`, `-`, `/`) is normalized during candidate grouping so statement variants such as `CLASSPASS* MONTHLY` and `CLASSPASS MONTHLY` merge into a single recurring stream while preserving non-ASCII characters and other punctuation.
- **Multi-series same-payee streams:** When a merchant bills multiple recurring policies or subscriptions under the same `(destination, normalizedMerchant)` — either on the same day / within `< 7` days (for example, two separate insurance policies charged each month) or on different days of the month (for example, stacked app-store subscriptions billed on the 3rd and 18th) — `detect-recurring-charges` runs single-stream detection first and, if that does not match, deterministically partitions postings into cadence-and-amount-clustered sub-streams gated by partition-level coherence checks (`>= 2` valid sub-streams, `>= 75%` group posting coverage, and pairwise disjoint amount bands with `> 10%` separation when both streams vary, or same-day/close pairing with a `>= 12`-day cycle gap). Frequent irregular retail visits and weekly purchases remain suppressed. Known fail-safe boundaries: two identical-amount monthly subscriptions billed strictly 14–15 days apart pass single-stream detection as one `biweekly` stream; identical-amount streams on other non-paired dates, or two different-day streams whose amount bands overlap after a mid-series price hike, are conservatively not split.

## Track non-monthly bill sinking-fund targets

Use `ops sinking-fund-targets` (or `Household.SinkingFundTargets` in Go) to compute steady-state and partial-year catch-up monthly accruals for upcoming `quarterly` (3-month cycle) and `annual` (12-month cycle) expense schedules against dated category envelope reserves without mutating the household. Supply `date` (`YYYY-MM-DD`, 1900–2199) and optional `horizonMonths` (`1`–`36`, default `12`).

- **Steady-state monthly accrual:** `ceil(usualAmount / cycleMonths)` in integer cents so `cycleMonths * steadyStateMonthly >= usualAmount`.
- **Catch-up monthly accrual:** Counts funding opportunities strictly before `nextDueDate` (matching `quote-envelope-target`) and divides `remaining` with front-loaded exact-cent remainders.
- **Shared-category reserve conservation:** Multiple non-monthly bills sharing a category are sorted by `(nextDueDate, billId)` and consume the category's dated envelope balance earliest-due-first without double-counting.
- **Cash-flow shock alerts:** Surfaces `imminent_shortfall` (`high`, 1 opportunity left), `unassigned_shortfall` (`high`, `totalRequiredThisMonth > availableToAssign`), `catch_up_spike` (`warning`, `requiredThisMonth > steadyStateMonthly`), and `uncategorized_bill` (`info`).
- **Missing cash:** When opening cash is missing or does not cover `date`, the result degrades gracefully to `completeness: "partial"` with `missingInputs: ["opening_cash"]` or `["cash_coverage"]`, known schedule fields and `totalSteadyStateMonthly`, and `status: "unknown"` for reserve and catch-up balances.

Run `./planfi guide example sinking-fund-targets` or see the [sinking-fund targets walkthrough](walkthroughs/sinking-fund-targets.md) for a complete offline example.

**Currency scope:** `sinking-fund-targets` operates strictly on USD Budget schedules and USD category envelopes. Native non-USD recurring schedules are out of scope.
