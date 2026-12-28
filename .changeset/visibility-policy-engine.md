---
"planfi-cli": minor
---

Add the `VisibilityPolicy/v1` engine, monotonic lattice operations (`IsSubsetOf`, `IntersectVisibilityPolicies`, `EnforceVisibilityCeiling`, `ErrScopeWideningDenied`), additive `ScopeProjectionMeta/v1` (`ViewScopeCustom` and `omitempty` `policyDigest`), and `*WithPolicy` secondary-surface redaction/error-sanitization helpers in `planning/` (#1191, Wave 1 of #1030).

Calculation impact: None (0-cent replay impact on all existing Budget, Review, Forecast, Brokerage, Graph, AuditLog, and Packet calculations). All 6 shipped C8 `ViewScope` presets (`full`, `spouse`, `cpa`, `estate_attorney`, `insurance_broker`, `executor`) compile onto `CompiledVisibilityPolicy` with 100% bit-for-bit identical `ScopeProjectionMeta`, `GraphDigest`, `PacketDigest`, `RedactDocumentRef`, `RedactAdvisorContact`, `RedactForecastReceipt`, and `SanitizeErrorForScope` outputs.
