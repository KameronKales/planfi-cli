---
"planfi-cli": patch
---

Enforce deterministic, digest-bound, independent pre-decomposition and pre-build architecture approval in PlanFi's repo-local factory control plane (`internal/factorycontrol` and `cmd/factory-control`):

- Add canonical `planfi-spec-digest/v1` and `planfi-adr-digest/v1` SHA-256 hashing (`ComputeSpecDigest`, `ComputeADRDigest`, `EmptyADRDigestSHA256`, `ResolveADRDocuments`) with CRLF/whitespace normalization, exclusion of control-plane and untrusted comments, and `docs/adr/` + embedded `planfi-adr-draft` resolution and conflict detection.
- Add deterministic 6-trigger / 5-exemption gate classification (`ClassifyArchitectureGate`) covering multi-slice capabilities, explicit `arch-review:required` labels, storage migrations, security/trust boundaries, significant public contracts, and cross-domain architecture while keeping incident hotfixes, grandfathered in-flight work, child slices, annual tax-year rollovers, and routine single-domain fixes exempt.
- Enforce fail-closed trusted-actor (`OWNER|MEMBER|COLLABORATOR`), independent model-family (`NormalizeIndependenceGroup`), controller-asserted `ExpectedReviewerGroup` anti-spoofing, stale-digest invalidation, and bounded `REVISE` retry escalation (`ValidateArchApproval`) inside `ValidateDecomposition*`, `PlanChildMaterialization*`, `Evaluate`, and new `cmd/factory-control validate-arch-approval` / `spec-digest` subcommands.
- Update `planfi-factory-orchestrator` and `planfi-capability-decomposer` skills with the new CLI validator commands and the explicit single-repo boundary separating repo-local enforcement from the companion `KameronKales/home-assistant-k3s/factory` live controller ticket.

Calculation impact: None. Zero files under `planning/`, `internal/invest/`, `internal/budget/`, `internal/specialist/`, `internal/storage/`, or `cli/` are modified, and `cmd/planfi` has zero runtime dependencies on `internal/factorycontrol`.
