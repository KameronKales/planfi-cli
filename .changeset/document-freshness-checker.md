---
"planfi-cli": minor
---

Add deterministic `(*planning.Household).CheckDocuments(ctx, CheckDocumentsRequest)` document freshness, expiry, verification, and target-scoping engine in `planning/check_documents.go` (slice 5 of capability `#773`, `#801`). Evaluates 1..100 unique core-document checklist requirements (`trust`, `will`, `poa`, `deed`, `policy_dec`, `1040`) in input order inside a single read-only snapshot using C0 `ScanAsOf` effective-date selection as of `req.AsOf` (tombstoned winners absent, future payload `effectiveDate` ineligible), reuses C1/C2 active native-target lookup (`unknown_target` for unresolved or archived native targets while accepting declared `policy:`/`other:` refs), applies strict `current` > `unverified` > `expired` > `missing` precedence with inclusive `expiresOn` and end-of-UTC-day `verifiedAt` attestation, omits all local URIs and advisor contact details, and performs zero filesystem or network I/O.

Calculation impact: None. Adds pure read-only document freshness evaluation with zero changes to investment forecast, tax, withdrawal, or budget calculation formulas; all existing decision conformance cases, negative controls, and peer benchmarks remain unchanged.
