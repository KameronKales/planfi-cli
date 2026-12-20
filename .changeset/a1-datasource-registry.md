---
"planfi-cli": minor
---

Implement A1 `DataSource` & `AccountSourceBinding` C0 CRUD (`SaveDataSource`, `GetDataSource` with optional bi-temporal `asOf`, `ListDataSources` with `targetRef`/`domain`/`kind`/`includeArchived` filtering, and `ArchiveDataSource` C0 tombstones) in `planning/data_source.go` with atomic 8-kind target referential integrity (`bank:`, `card:`, `account:`, `loan:`, `property:`, `other:`, `grant:`, `entity:`), `bankAccountKind` consistency against existing `BankPostings.CreditCard` and active bank bindings, C1/C2 `ActorEntityID`/`SourceDocID` validation, strict total-order per-domain authority precedence (`1..1000`), optimistic concurrency, credential/secret hygiene, and reusable package-internal transaction helpers (`loadActiveDataSourceTx`, `listActiveDataSourcesTx`, `resolveBindingAuthorityTx`) (`#952`, Wave 2 slice of `#928`).

Calculation impact: None. This slice adds additive C0 `DataSource` registry persistence and validation in package `planning` without altering any existing financial formula, tax/RMD rule, storage schema, or CLI operation.
