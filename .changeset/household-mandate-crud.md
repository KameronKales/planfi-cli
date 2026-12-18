---
"planfi-cli": minor
---

Implement transactional singleton C5 `HouseholdMandate` CRUD methods (`(*Household).SaveHouseholdMandate`, `(*Household).GetHouseholdMandate` for current active and bi-temporal `asOf` reads, and `(*Household).ArchiveHouseholdMandate`) plus package-internal `readActiveMandateTx` and `readMandateAsOfTx` helpers using C0 `WriteDual`, `TombstoneDual`, and `ReadAsOf`, with strict optimistic concurrency locking, guarded idempotent no-op, monotonic re-adopt after archive, fail-closed `schemaVersion > 1` handling, and Memory/SQLite/PostgreSQL/Copy/Snapshot parity (`#876`, slice of `#776`).

Calculation impact: None. Saving, updating, reading, or archiving a `HouseholdMandate` causes 0-cent replay delta on existing Budget, Review, and Forecast records.
