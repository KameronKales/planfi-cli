---
"planfi-cli": minor
---

Implement transactional C6 C0 CRUD and bi-temporal `asOf` reads for `DecisionRecord` (`(*Household).SaveDecisionRecord`, `GetDecisionRecord`, `ListDecisionRecords`, `ArchiveDecisionRecord`) and `ExceptionState` (`(*Household).SaveExceptionState`, `GetExceptionState`, `ListExceptionStates`, `ArchiveExceptionState`), plus reusable single-snapshot transaction read helpers `readActiveDecisionRecordsTx` and `readActiveExceptionStatesTx`, enforcing active `HouseholdEntity` validation for `approvedBy` at save time without blocking future entity archival, guarded idempotent no-op, monotonic re-adoption after archive, fail-closed `schemaVersion > 1` handling, and Memory/SQLite/PostgreSQL/Copy/Snapshot parity (`#897`, slice of `#777`).

Calculation impact: None. Saving, updating, reading, listing, or archiving `DecisionRecord` or `ExceptionState` records causes 0-cent replay delta on existing Budget, Review, and Forecast calculations.
