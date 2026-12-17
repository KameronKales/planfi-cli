---
"planfi-cli": minor
---

Add deterministic `(*planning.Household).AuditHouseholdOwnership(ctx, OwnershipAuditRequest)` trust-funding, beneficiary-designation, retirement/HSA account titling, and probate-screening engine in `planning/ownership_audit.go` (slice 5 of capability `#772`, `#793`). Evaluates current `investment_account`, `real_estate_property`, `equity_grant`, `household_entity`, `estate_instrument`, and `ownership_edge` projections in a single read-only store snapshot, emitting canonically ordered `(ref, code, path)` findings without mutating household state or valuations, and failing closed with record locations on corrupt persisted shares, unsupported schema versions, or dangling entity references.

Calculation impact: None. Adds pure household ownership audit evaluation with zero changes to investment forecast, tax, withdrawal, or budget calculation formulas; all existing decision conformance cases, negative controls, and peer benchmarks remain unchanged.
