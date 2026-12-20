---
"planfi-cli": minor
---

Implement A1 `SourceRecord` C0 persistence and pending-to-posted lifecycle state machine (`planning/source_record.go`), additive `omitempty` provenance fields on `budget.BankPosting` (`SourceID`, `ExternalRecordID`, `ObservedAt`, `ImportedAt`, `SourceDocID`), normalized multi-source coexistence in `planning/statement.go` preserving `CreditCard` and non-normalized cross-account guards, and `(*Household).IngestNormalizedBatch` atomic dry-run/commit orchestration with Cash & Card writers (`bankTransactions`, `bankBalances`, `cardStatements`), strict pending segregation from settled ledgers, multi-source authority conflict/corroboration/superseding, explicit `$0.00` card statement preservation, and C11-compatible `IngestItemConflict` and `fieldProvenance` (`#953`, Wave 3 slice of `#928`).

Calculation impact: None. Existing non-normalized `BankPosting` wire payloads and financial formulas are unchanged (0-cent replay delta); pending transactions remain strictly segregated from `budget.Plan.BankPostings`, `BudgetMonth`, `BankReconciliation`, `CategorySpending`, and `NetWorthBridge` until promoted to `posted`.
