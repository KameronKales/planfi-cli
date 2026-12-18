---
"planfi-cli": minor
---

Add SQLite migration `016.sql` (`storage.Version = 16`) provisioning additive `STRICT` dual-table C3 `OtherAsset` collections (`other_asset` / `other_asset_revision`, logical collections `v1/otherasset` / `v1/otherassetrev`) with full parity across SQLite, PostgreSQL, Memory, `storage.Copy`, `HouseholdSnapshot/v1` (preserving pre-v16 legacy snapshot import compatibility), `VerifyReader` / `verify-household` (catching corrupt envelopes, bad revision keys, missing active current rows, and malformed `OtherAsset/v1` payloads while accepting valid tombstones), `planning.HouseholdState` / `planning.HouseholdChanges` (additive `otherAssets` current-state-only domain digest without scanning `otherassetrev`, plus legacy pre-C3 token resync), and `planning.AuditLog` (`other-asset` domain registration in `coveredDomains` emitting strictly metadata-only entries) (slice of capability `#774`, `#808`).

Calculation impact: None. Migration `016.sql` is strictly additive with zero existing table alterations, zero historical row rewrites, and exact 0-cent replay delta across all frozen upgrade-corpus databases; all existing decision conformance cases, negative controls, and peer benchmarks remain unchanged (only the deterministic `audit-log` `coveredDomains` registry list adds `other-asset`).
