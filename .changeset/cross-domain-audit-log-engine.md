---
"planfi-cli": minor
---

Add deterministic cross-domain `(*planning.Household).AuditLog(ctx, AuditLogRequest)` revision query engine in `planning/audit_log.go` (slice 4 of capability `#773`, `#800`). Enumerates all 11 registered C0/C1/C2 immutable revision collections (`advisor-contact`, `document-ref`, `equity-grant`, `estate-instrument`, `household-currency-record` with composite `[kind, id]` keys, `household-entity`, `hsa-receipt`, `ownership-edge`, `quote`, `real-estate-property`, `scenario`) in a single read-only snapshot transaction with conjunctive filtering (`targetRef`, `actorEntityId`, `sourceDocId`, half-open `[recordedFrom, recordedUntil)`), deterministic `(recordedAt, domain, keyParts, numeric revision)` sorting, lossless filter-bound exclusive cursor pagination (default limit 50, range 1..200), strict metadata-only redaction, and fail-closed verification via `DecodeVersioned`.

Calculation impact: None. Adds pure read-only revision-envelope querying with zero changes to investment forecast, tax, withdrawal, or budget calculation formulas; all existing decision conformance cases, negative controls, and peer benchmarks remain unchanged.
