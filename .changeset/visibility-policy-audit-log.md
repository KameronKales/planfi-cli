---
"planfi-cli": minor
---

Wire `VisibilityPolicy/v1` into `AuditLog` and `ops audit-log` with `PolicyDigest`-bound cursor enforcement (#1193, Wave 2 of #1030).

- Adds optional `visibilityPolicy` (mutually exclusive with `viewScope`, failing closed at `/visibilityPolicy`) to `planning.AuditLogRequest` and optional `scopeMeta` (omitted for pure 6-preset responses, populated with `viewScope: "custom"` and 64-hex `policyDigest` for custom policies) to `planning.AuditLogResult` and `sdk/go/ops_gen.go`.
- Threads `*CompiledVisibilityPolicy` through `planning/audit_log.go` query planning, domain filtering, entry projection, and `SanitizeErrorForPolicy`, enforcing `effectiveRange` narrowing on `[recordedFrom, recordedUntil)`, `taxYears` filtering on tax-scoped domains, `allowAssetRefs`/`denyAssetRefs` filtering across asset-mapped domains, `audit_proposal_id` gating, and explicit `evidence-ref` allowlist opt-in (denied by default under restricted policies).
- Binds custom-policy pagination cursor `filterHash` to `PolicyDigest` (`INV-1030-08`), rejecting cross-policy cursor replay at `/after` while preserving exact preset cursor compatibility and bit-for-bit 6-preset parity (`INV-1030-01`, `INV-1030-04`).

Calculation impact: None (0-cent replay impact on all existing Budget, Review, Forecast, Brokerage, Graph, AuditLog, and Packet calculations). All 6 shipped C8 `ViewScope` presets (`full`, `spouse`, `cpa`, `estate_attorney`, `insurance_broker`, `executor`) remain 100% bit-for-bit identical.
