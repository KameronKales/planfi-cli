---
"planfi-cli": patch
---

Extend PlanFi's repo-local capability completion verification (`internal/factorycontrol`, `cmd/factory-control validate-completeness`, and `planfi-capability-verifier`) to verify approved ADR invariants, cross-domain composition, extension use cases, and trust boundaries alongside original parent acceptance criteria:

- Add ADR metadata and ADR-scoped `INV-NNNN-XX` invariant parsing (`ParseADRMetadata`), strict `OWNER|MEMBER|COLLABORATOR` trusted `planfi-arch-review` and embedded `planfi-adr-draft` resolution, superseded/deprecated/rejected ADR rejection, and canonical `planfi-adr-digest/v1` binding reusing `ComputeADRDigest`, `EmptyADRDigestSHA256`, and `ResolveArchReviews`.
- Extend `CompletenessReport`, `BlockingGap`, `CompletenessValidationResult`, `CapabilityMeta`, `SliceMeta`, and `CapabilityStatus` with backward-compatible `omitempty` architectural evidence fields (`adr_ids`, `adr_digest_sha256`, `architectural_checks`, `optional_improvements`) and fail-closed `ValidateCompletenessReportWithOptions` checks (anti-downgrade guard `blocking_violation_misclassified`, SHA and ADR digest freshness, duplicate-ID rejection, and legacy zero-ADR compatibility).
- Extend `PlanRemediationSlices`, `BuildCapabilityStatuses`, and `Evaluate` with deterministic sanitized architectural corrective slice keys (`cap-<N>:fix-inv-...`, `cap-<N>:fix-arch-...`) sharing existing remediation caps, non-blocking `optional_improvements` routing, and immediate `needs-human` escalation on `remediation_action: "adr_amendment"` (`INV-0000-02`).
- Add optional `--adr-dir`, `--adr-ids`, `--expected-adr-digest`, and `--require-arch-checks` flags to `cmd/factory-control validate-completeness` and update `.agents/skills/planfi-capability-verifier/SKILL.md`.

Calculation impact: None. Zero files under `planning/`, `cli/`, `internal/invest/`, `internal/budget/`, `internal/retirement/`, `internal/specialist/`, `internal/storage/`, or `cmd/planfi/` are modified, and `cmd/planfi` has zero runtime dependencies on `internal/factorycontrol`.
