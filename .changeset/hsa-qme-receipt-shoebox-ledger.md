---
"planfi-cli": minor
---

Add saved household HSA qualified medical expense (QME) receipt shoebox ledger (`save-hsa-receipt`, `list-hsa-receipts`, `archive-hsa-receipt`) with SQLite v12 migration (`hsa_receipt` `STRICT` table, `storage.Version` 11 → 12), IRC §223(d)(2) establishment-date validation (`serviceDate >= account.openedOn`), and automatic unreimbursed receipt summation in `(*Household).CompareHSAStrategy` when `hsaAccountId` is supplied and `existingUnreimbursedReceipts` is omitted (preserving explicit `$0.00` override precedence) across memory, SQLite, and PostgreSQL (#513, slice of #508).

Calculation impact: Purely additive storage migration (`internal/storage/012.sql`, collection `v1/hsareceipt`), HSA receipt CRUD operations (`planning/hsa_receipts.go`), and optional shoebox ledger summation for saved-account `compare-hsa-strategy` requests that omit `existingUnreimbursedReceipts`. All existing inline, saved-scenario, and explicit `existingUnreimbursedReceipts` `compare-hsa-strategy` calculations remain bit-for-bit identical; legacy v1, v5, v10, and v11 SQLite files upgrade transparently to v12 without mutating prior records.
