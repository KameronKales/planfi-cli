# Reconcile a deposit account

Import readiness tells you whether a file can post to Budget. Reconciliation checks a specific owned account against its bank's closing balance. Use the same destination label you assigned during import. Bank openings and completed receipts are separate from the aggregate household opening cash used by Invest.

Start in a clean directory with the [initial statement](../examples/bank-reconciliation-statement.json), [reconciliation request](../examples/bank-reconciliation.json) and [subsequent deposit](../examples/bank-reconciliation-deposit.json).

```sh
planfi --db trial.sqlite --json ops import-bank-statement bank-reconciliation-statement.json
planfi --db trial.sqlite --json ops preview-bank-reconciliation bank-reconciliation.json
planfi --db trial.sqlite --json ops import-bank-statement bank-reconciliation-deposit.json
planfi --db trial.sqlite --json ops finish-bank-reconciliation bank-reconciliation.json
echo '{"destination":"checking"}' | planfi --db trial.sqlite --json ops bank-reconciliations
```

An opening of $1,000 plus $200 income less $75.50 gives $1,124.50. The imported ledger close of $1,134.50 exceeds that total by $10. The review lists the actual FITIDs and dates. Only importing the independently confirmed $10 deposit changes cash. Completion at zero difference stores an immutable receipt. A repeated finish returns that receipt. [GnuCash 5 account reconciliation](https://gnucash.org/docs/v5/C/gnucash-manual/acct-reconcile.html)

Supply the balance before postings on the first opening date. Later statements use the previous completed close. By default, the request selects eligible bank postings through the end date. Supply `clearedFitIds` to choose the bank items explicitly. An empty selection clears none. Unselected eligible postings appear under `outstanding` and can clear on a later statement, even when their original dates precede that later period. A transfer contributes its signed leg to this account's register. Future postings, scheduled activity and other accounts stay outside the calculation.

A missing opening or closing balance is reported as unknown. Importing older files again retains their ledger close. For a manually observed close or a legacy file without saved ledger evidence, supply `bankClose` as a USD amount. Multiple imported closes on the same date require selecting a reported value. Finishing requires a known zero difference and creates no cash flow or Invest adjustment.

In Go, call `Household.PreviewBankReconciliation`, `Household.FinishBankReconciliation` and `Household.BankReconciliations`. The JSON and Go interfaces share the same transaction and monetary calculations.

When a bank reverses or replaces an ordinary posting, preview its effect on cash and on completed statements. [Review a bank correction](bank-corrections.md)

## Check each CSV running balance

When the bank supplies a balance after every posted transaction, map its column with `csvMapping.runningBalance.column` and enter the USD balance immediately before the earliest row in `opening`. The default order is `oldest_first`. Choose `newest_first` when the bank reverses its posting sequence, including same-day rows. Use the bank's original order. This check applies to USD deposit accounts.

For an existing household, preview the mapped request against its database before you import. To try a new household, download the [correct statement](../examples/bank-csv-checked.json) and [statement with a one-cent discrepancy](../examples/bank-csv-mismatch.json), then run the following in the download directory with the matching development CLI.

```sh
trial=$(mktemp -d)
planfi --db "$trial/household.sqlite" --json ops preview-bank-statement bank-csv-mismatch.json
planfi --db "$trial/household.sqlite" --json ops preview-bank-statement bank-csv-checked.json
planfi --db "$trial/household.sqlite" --json ops import-bank-statement bank-csv-checked.json
```

The first command reports CSV line 3. Opening cash of $100 less $5.05 and $3.01 gives $91.94, while the statement shows $91.95. The final balance of $92.95 still agrees. The corrected file records a $3.00 toll and $1.00 refund. Every line balances and all three rows can now post. A discrepancy stops the entire import.

## Export a checking register as a plain-text journal

For a saved deposit account, put its destination, dated opening balance, inclusive end date and independently observed end balance in a [journal request](../examples/bank-journal-export.json). Run the development CLI with your existing database to write an hledger-compatible journal.

```sh
planfi --db household.sqlite ops export-bank-journal --text bank-journal-export.json > checking.journal
```

For a clean trial, download the [posted market purchase and refund](../examples/bank-journal-statement.json) and the journal request, then run:

```sh
trial=$(mktemp -d)
planfi --db "$trial/household.sqlite" --json ops import-bank-statement bank-journal-statement.json
planfi --db "$trial/household.sqlite" ops export-bank-journal --text bank-journal-export.json > "$trial/checking.journal"
planfi --db "$trial/household.sqlite" --json ops export-bank-journal bank-journal-export.json
```

Opening cash of $1,000 less the $81.27 purchase plus the $5.13 refund leaves $923.86. Groceries total $50.31 and household supplies $25.83. Both ends of the journal carry balancing entries. The last posting asserts the observed closing cash. A mismatch returns an error before emitting journal text; shell redirection still creates or truncates the destination file, so use a new filename.

This extract uses the current effective register and today's saved category assignments. A corrected posting retains its original and correction IDs. Linked loan payments, owned transfers, and cross-account investment transfers (`CrossAccountLink`) use named clearing accounts (`Equity:Clearing:Transfers`) for this single-account view, splitting any corroborated wire/transfer fee (`feeCents > 0`) into `Expenses:Fees` balanced to the exact cent. Account components and bank IDs use percent escapes for punctuation and whitespace. An optional downstream check is `hledger -f checking.journal check assertions`. Use the household database backup for a restorable copy of all PlanFi records.

## Whole-household cross-account reconciliation

Single-account reconciliation proves a deposit or card register matches its bank statement. To tie checking/savings, credit cards, brokerage, retirement, HSA, payroll, loans, and Budget together into one evidence-backed pass without double-counting cash movements, use the three `close`-domain reconciliation operations (`assess-financial-completeness`, `preview-household-reconciliation`, and `reconcile-household`):

- **Cross-account links (`CrossAccountLink`) without double-counting:** Unambiguous bank-to-brokerage/retirement/HSA transfers (`investment_contribution` / `investment_withdrawal`) and net payroll deposits (`payroll_net_deposit`) persist an additive `CrossAccountLink` on `budget.BankPosting` (zero storage migration). Budget counts principal in `transfers` and corroborated wire fees in `expenses`, `NetWorthBridge` attributes wire fees to `taxesAndFees` with `$0.00` `unexplainedResidual`, and `ExportBankJournal` splits principal to `Equity:Clearing:Transfers` and fees to `Expenses:Fees`. By default `maxTransferFee` is `$0.00` (exact matches only); raising `maxTransferFee` requires institution or account-name token corroboration on the bank payee or counterparty so unrelated bills never auto-link. Any competing transfer legs or conflicting merchant rules fail closed as `ambiguous` with zero mutation.
- **10-state completeness, C6 auto-resolving exceptions, and C7 close gating:** `assess-financial-completeness` classifies every active target across 10 canonical states (`complete_reconciled`, `complete_with_authorized_exceptions`, `awaiting_settlement`, `awaiting_sync`, `missing_coverage`, `stale`, `unreconciled`, `ambiguous`, `unsupported`, `policy_excluded`), never treating missing or stale A1 `SyncCoverage` or pending transactions as reconciled. `reconcile-household` protects already-closed C7 `MonthlyClose` months (`closedMonthsProtected`), upserts structured `FinancialExceptionDetail` findings (`recon:*`) into C6 `ExceptionState`, preserves human `acknowledged` and non-expired `snoozed` (`asOf < snoozedUntil`) decisions, and automatically resolves managed exceptions once authoritative evidence reaches `complete_reconciled` without touching manual C6 exceptions or fabricating balancing postings. Pass `requireFinancialCompleteness: true` to `monthly-close-status` and `close-month` to enforce the opt-in 7th `financial_completeness` gate. Run `planfi guide example household-reconciliation` or read the [whole-household reconciliation walkthrough](walkthroughs/household-reconciliation.md) and [close operations reference](operations.md#close).
