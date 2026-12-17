---
"planfi-cli": minor
---

Add transactional versioned CRUD (`SaveHouseholdEntity`, `GetHouseholdEntity`, `ListHouseholdEntities`, `ArchiveHouseholdEntity`, `SaveEstateInstrument`, `GetEstateInstrument`, `ListEstateInstruments`, `ArchiveEstateInstrument`) and request contracts (`SaveHouseholdEntityRequest`, `ArchiveHouseholdEntityRequest`, `SaveEstateInstrumentRequest`, `ArchiveEstateInstrumentRequest`) on `(*planning.Household)` backed by C0 `VersionedEnvelope[T]` dual-write and tombstone helpers over `v1/householdentity` / `v1/householdentityrev` and `v1/estateinstrument` / `v1/estateinstrumentrev`, enforcing active entity resolution, required entity kinds, reserved archived IDs, active-instrument archive protection, single-winner optimistic revision concurrency, and fail-closed future schema versions (slice 3 of capability `#772`, `#791`).

Calculation impact: None. Adds pure household ownership entity and estate instrument CRUD persistence methods with zero changes to investment forecast, tax, withdrawal, or budget calculation formulas; all existing decision conformance cases, negative controls, and peer benchmarks remain unchanged.
