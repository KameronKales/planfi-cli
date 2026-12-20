---
"planfi-cli": minor
---

Add strictly additive SQLite migration `020.sql` (`storage.Version = 20`) creating `STRICT` C0 dual-table collections for C7 MonthlyClose (`monthly_close` / `monthly_close_revision`; logical collections `v1/monthlyclose` / `v1/monthlycloserev`) with full parity across SQLite, PostgreSQL, Memory, `storage.Copy`, `HouseholdSnapshot/v1` (importing pre-v20 `<= 19` snapshots cleanly as empty while failing closed when `monthlyclose` omits its companion `monthlycloserev` collection), `VerifyReader` / `verify-household` (enforcing `schemaVersion <= 1` with `ErrUnsupportedSchemaVersion` fail-closed semantics, strict `YYYY-MM` month keys, exact key-to-payload month/date/balance-sheet/gate/digest invariants, orphan revision and zombie current-row detection, and no unknown fields), `ProposalStagingStore` write-denial on `v1/monthlyclose*`, frozen upgrade-corpus 0-cent replay delta, and `-tags planfi_nosqlite` builds (slice of capability `#778`, `#922`).

Calculation impact: None. Migration `020.sql` is strictly additive with zero existing table alterations, zero historical row rewrites, and exact 0-cent replay delta across all frozen upgrade-corpus databases; all existing planning calculations, decision conformance cases, negative controls, and peer benchmarks remain unchanged.
