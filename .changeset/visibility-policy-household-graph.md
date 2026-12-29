---
"planfi-cli": minor
---

Wire `VisibilityPolicy/v1` into `HouseholdGraph`, `ops household-graph`, and `RenderHouseholdGraphSVG` (#1192, Wave 2 of #1030).

- Adds optional `visibilityPolicy` (mutually exclusive with `viewScope`, failing closed at `/visibilityPolicy`) to `planning.HouseholdGraphRequest` and `sdk/go/ops_gen.go`.
- Replaces all inline `ViewScope` checks in `planning/household_graph.go` with `CompiledVisibilityPolicy` evaluation, enforcing `allowAssetRefs`/`denyAssetRefs`, `taxYears`, `effectiveRange`, strict referential graph closure (`INV-1030-05`), Case F-3 qualitative `umbrella_coverage_gap` anti-inference, `PolicyDigest`-bound `GraphDigest`, zero-existence-oracle `ScopeProjectionMeta` (`INV-1030-04`), and `SanitizeErrorForPolicy`.
- Extends `RenderHouseholdGraphSVG` to render `ScopeMeta.ViewScope == "custom"` with a custom scope badge and truncated `PolicyDigest`.

Calculation impact: None (0-cent replay impact on all existing Budget, Review, Forecast, Brokerage, Graph, AuditLog, and Packet calculations). All 6 shipped C8 `ViewScope` presets (`full`, `spouse`, `cpa`, `estate_attorney`, `insurance_broker`, `executor`) remain 100% bit-for-bit identical in JSON, `GraphDigest`, and SVG output (`INV-1030-01`).
