---
"planfi-cli": minor
---

Add SQLite migration `015.sql` (`storage.Version = 15`) provisioning four additive `STRICT` dual-table C2 provenance collections (`document_ref` / `document_ref_revision` and `advisor_contact` / `advisor_contact_revision`) with full parity across SQLite, PostgreSQL, Memory, `storage.Copy`, `HouseholdSnapshot/v1` (preserving pre-v15 legacy snapshot import compatibility), `VerifyReader` / `verify-household` (corrupt revision key/envelope and missing active current row detection while accepting valid tombstones and historical links referencing archived targets), and `planning.HouseholdState` / `planning.HouseholdChanges` (`documents` and `advisors` current-state-only domain digests without scanning revision history on current-state reads, plus deterministic legacy pre-C2 token handling) (slice 2 of capability `#773`, `#798`).

Calculation impact: None. Migration `015.sql` is strictly additive with zero existing table alterations, zero historical row rewrites, and zero-cent replay delta across the entire frozen upgrade corpus; all existing decision conformance cases, negative controls, and peer benchmarks remain unchanged.
