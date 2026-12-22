---
"planfi-cli": minor
---

Add C8 `ViewScope/v1` deterministic fail-closed least-privilege redaction engine (`planning/view_scope.go`), secondary-surface allowlist redactors (`RedactDocumentRef`, `RedactAdvisorContact`, `RedactForecastReceipt`, `SanitizeErrorForScope` in `planning/view_scope_redact.go`), and backward-compatible optional `AuditLogRequest.ViewScope` scoping (`planning/audit_log_types.go`, `planning/audit_log.go`) (`#960`, slice of `#779`).

Calculation impact: None for existing operations (0-cent replay delta on Budget, Review, CurrencyReport, and Invest forecasts; omitted `AuditLogRequest.ViewScope` defaults to `ViewScopeFull` with 100% backward-compatible results and cursors). Restricted scopes enforce the 6-Scope Least-Privilege Policy Matrix, zero-existence-oracle byte-identity, replay-rejection safety on redacted `ForecastReceipt` outputs, and cross-scope pagination cursor rejection.
