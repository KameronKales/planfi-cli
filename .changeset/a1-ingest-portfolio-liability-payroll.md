---
"planfi-cli": minor
---

Extend `(*Household).IngestNormalizedBatch` in `planning/ingest_portfolio.go` and `planning/ingest_normalized.go` with the remaining five provider-independent normalized item writers and atomic `coverageUpdate` composition (`#956`, Wave 4 slice of `#928`):
- `brokerageActivities` (`transactions`/`tax_lots` on `account:*`) composing existing brokerage buy/sell/dividend/interest/split writers with pending-to-posted promotion (`replacesPendingExternalId`), strict pending segregation from `InvestmentAccount.Balance` and `BrokerageLot`, multi-lot `lotSelections` / `lotId` relief, DRIP reinvestment, and deep-cloned valuation snapshot history.
- `accountValuations` (`balances`/`holdings`/`tax_lots` on `account:*` and `other:*`) preserving explicit `$0.00`, enforcing out-of-order protection (`effectiveDate < current.AsOf` -> `ignored_stale_observation`), multi-source authority conflict/corroboration/superseding, and same-date holdings enrichment.
- `quotes` (global `prices` domain) composing `invest.SaveDatedQuote` with timestamp monotonicity (`ignored_stale_observation`) and `globalAuthorityRank` conflict/corroboration/superseding.
- `liabilityBalances` (`liabilities` on `loan:*`) validating remaining principal and escrow balances against the canonical `LenderLoan` register and surfacing `reconciliation_mismatch` on divergence.
- `payrollObservations` (`payroll` on `entity:*`) enforcing exact-cent arithmetic conservation (`grossPay - sum(deductions) == netPay` when itemized) and rejecting discrepancies with `arithmetic_contradiction`.
- Atomic `coverageUpdate` hook calling `prepareSyncCoverageTx` in dry-run/validation and `recordSyncCoverageAtTx` inside the same `h.db.Update` transaction so watermarks commit atomically on `ready=true` and roll back completely on any item conflict, dry-run, or validation failure.

Calculation impact: None. This slice composes existing brokerage, investment inventory, other-asset, dated quote, lender loan, and sync coverage primitives in package `planning` without altering existing financial formulas, tax/RMD rules, storage schema, or CLI operations.
