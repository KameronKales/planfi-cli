---
"planfi-cli": patch
---

Refactor `ScopeAllowsAuditDomain` in `planning/view_scope.go` from five duplicated per-scope domain switch blocks to a single declarative domain-keyed `auditDomainScopeDispositions` policy table, and add `TestViewScopeAuditDomainRegistryExhaustiveness` to enforce 1:1 coverage with `AuditLogCoveredDomains()`, disclosure completeness against `ScopePolicyOmittedDomains()`, zero allowed/omitted contradictions, and fail-closed handling of unknown scopes and domains (slice of capability `#1034`, `#1042`).

Calculation impact: None. Zero financial calculations, exported Go APIs, or JSON wire contracts change. Equivalence is verified bit-for-bit against the `b0387de` policy matrix across all 21 registered `AuditLogCoveredDomains()` x 6 `AllViewScopes()` for `ScopeAllowsAuditDomain`, `AuditLogCoveredDomainsForScope`, `ScopePolicyOmittedDomains`, and `NewScopeProjectionMeta` (`TestViewScopeAuditDomainRegistryExhaustiveness`), as well as across the full decision conformance suite (`FAIL=0`).
