---
"planfi-cli": minor
---

Add SQLite migration `014.sql` (`storage.Version = 14`) provisioning six additive `STRICT` dual-table ownership collections (`household_entity` / `household_entity_revision`, `estate_instrument` / `estate_instrument_revision`, `ownership_edge` / `ownership_edge_revision`) with full parity across SQLite, PostgreSQL, Memory, `storage.Copy`, `HouseholdSnapshot/v1` (preserving pre-v14 legacy snapshot import compatibility), `VerifyReader` (envelope JSON validation, strict current/history divergence detection, cross-collection active entity reference verification, and fail-closed corrupt basis-point share detection), and `planning.HouseholdState` (`householdEntities`, `estateInstruments`, `ownershipEdges` counts/digests) (slice 2 of capability `#772`, `#790`).

Calculation impact: None. Migration `014.sql` is strictly additive with zero existing table alterations, zero historical row rewrites, and zero-cent replay delta across the entire upgrade corpus; all existing decision conformance cases, negative controls, and peer benchmarks remain unchanged.
