# ADR-0003: Measure Architectural Rework, Public Contract Churn, and Gate Latency in `factorycontrol`

- **ADR-ID:** `ADR-0003`
- **Status:** `Proposed`
- **Date:** `2026-12-24`
- **Related Issues:** `#1037, #1032, #1033, #1035, #1036, #1038, #1053`
- **Affected Domains:** `factorycontrol, ci, docs`
- **Supersedes:** `None`
- **Superseded By:** `None`
- **Invariants:** `INV-0003-01, INV-0003-02, INV-0003-03, INV-0003-04, INV-0003-05, INV-0003-06, INV-0003-07`

## 1. Context & Decision

Following PlanFi's C8 architectural governance rollout (`#1031`–`#1036`, `#1038`, `ADR-0000`, `ADR-0001`), the factory control plane (`internal/factorycontrol` at `b545c33`) enforces digest-bound pre-decomposition architecture review (`validate-arch-approval`), capability-completion ADR invariant checks (`validate-completeness`), and static CI architecture tests (`planning/architecture_test.go`, `internal/storage/architecture_test.go`). However, existing `Metrics` and `FormatPrometheus` expose zero telemetry for architectural rework, superseded slices, public contract churn, duplicate primitives, architecture-attributed corrective work, or review-gate latency—leaving `ADR-0000` Reconsideration Trigger #3 (mandatory triggers firing on low-risk routine changes) unmeasurable.

**Decision:** Extend `internal/factorycontrol` and `cmd/factory-control` with a strictly read-only, offline-replayable architectural outcome evaluator (`factory-arch-metrics/v1`), bounded local-Git contract-churn and Go AST duplicate-primitive collectors with configurable repository paths (PlanFi defaults), a bounded-cardinality Prometheus exposition format (`planfi_factory_arch_*`, `<= 39` series, static enum labels only), a strictly standalone trusted `planfi-arch-remediation` control envelope with zero double-counting and explicit marker-only evidence share disclosure, and an additive optional `stage_timings` field on `controller-observation-export/v1` (`ADR-0001`) shared via portable golden corpus fixtures with `KameronKales/home-assistant-k3s/factory`. Keep `cmd/planfi`'s runtime dependency graph and household financial packages completely untouched.

## 2. Alternatives Considered (Including No Change)

| Option | Summary | Pros | Cons / Risks | Verdict |
| --- | --- | --- | --- | --- |
| **Option A: No Change** | Keep existing `Metrics` + `FormatPrometheus` (`internal/factorycontrol/evaluate.go`) and inspect rework manually via ad-hoc `gh` / `git log` queries. | Zero new code, zero schema additions, zero maintenance overhead. | Leaves all 6 architectural outcomes and `ADR-0000` Reconsideration Trigger #3 unmeasurable; cannot detect silent gate over-triggering, contract churn, or migration rework across releases. | Reject |
| **Option B: Extend Existing Primitive (`internal/factorycontrol` + `cmd/factory-control` + Additive `controller-observation-export/v1`)** | Add pure `EvaluateArchMetrics`, bounded local-Git/AST collectors with configurable paths, `cmd/factory-control arch-metrics`, bounded `planfi_factory_arch_*` Prometheus exposition, standalone `planfi-arch-remediation` envelope, and additive `ControllerObservationExport.StageTimings`. | 100% offline-replayable and golden-testable in `planfi-cli`; reuses `Snapshot`, `FetchEscalationSnapshot`, `ResolvePROwnership`, `ResolveArchReviews`, `IsStandaloneControlEnvelopeComment`, and `completeness_arch.go`; preserves single-repo boundary and zero `cmd/planfi` runtime coupling. | Adds ~1,350 non-test LOC across 4 vertical slices and requires pinning golden corpus fixtures in `home-assistant-k3s/factory` when live scraping is wired later. | Accept |
| **Option C: Live K3s Controller-Only Exporter (`ARCH-MET-02`)** | Collect and expose architectural metrics solely inside `KameronKales/home-assistant-k3s/factory` without an evaluator or golden corpus in `planfi-cli`. | Direct access to live controller queue timings and Prometheus scrape endpoints. | Violates local-first offline replayability and PlanFi's single-repo boundary; cannot golden-test anti-gaming attribution rules, AST op-signature diffing, or `ComputeSpecDigest` exclusion alongside `internal/factorycontrol` in `planfi-cli`. | Reject |

## 3. Reuse & Canonical Ownership Analysis

Per `docs/architecture-map.md`:
- **Canonical owner:** `internal/factorycontrol` owns evaluation logic, collectors, renderers, and golden corpus fixtures; `cmd/factory-control` owns thin CLI argument parsing and exit-code mapping; `KameronKales/home-assistant-k3s/factory` (separate repository, coordinated follow-up) owns live controller `StageTimings` emission and Prometheus HTTP scraping.
- **Reused primitives (zero re-declaration):**
  - `internal/factorycontrol/completeness.go` & `completeness_arch.go`: `ArchCheckCategoryADRInvariant`, `ArchCheckCategoryCrossDomainComposition`, `ArchCheckCategoryExtensionUseCase`, `ArchCheckCategoryTrustBoundary`, `RemediationADRAmendment`, `effectiveGapCategory`, `strictInvIDRe`.
  - `internal/factorycontrol/arch_approval.go`: `ResolveArchReviews`, `ResolveArchExemption`, `ClassifyArchitectureGate`, `ComputeSpecDigest`, `IsStandaloneControlEnvelopeComment`, `IsDesignatedControlEnvelopeActor`, `extractSingleHTMLCommentBody`, `isExplicitlyTrustedAssociation`.
  - `internal/factorycontrol/escalation_evidence.go` & `github_escalation.go`: `ResolvePROwnership`, `FetchEscalationSnapshot`, `SnapshotObservationCompleteness`, `TargetObservationCompleteness`.
  - `internal/factorycontrol/capability.go`, `escalation_types.go`, `evaluate.go`: `ResolveSliceMeta`, `ControllerObservationExport`, `SanitizeActionableFindings`, `round4`.
- **CI gate vs. count-only scanner boundary:** `planning/architecture_test.go` and `internal/storage/architecture_test.go` remain the authoritative binary pass/fail CI gates. `CollectStructuralDuplicateScan` is strictly count-only longitudinal telemetry using `go/parser` + `go/ast` with zero imports of `cli/` or `planning/`, keeping `cmd/planfi` completely isolated from `internal/factorycontrol`.

## 4. Downstream Use Cases

1. **Offline maintainer / autonomous governance operator (no network or `git` required):** Replays saved `Snapshot`, `GitContractWindow`, `StructuralDuplicateScan`, and optional `ControllerObservationExport` JSON fixtures via `cmd/factory-control arch-metrics --fixture ... --git-history ... --structural-scan ...` across Linux, macOS, and Windows to audit `ADR-0000` Trigger #3 and architectural rework trends deterministically.
2. **Live K3s factory controller (`KameronKales/home-assistant-k3s/factory`):** Emits optional `ControllerObservationExport.StageTimings` (`controller-observation-export/v1`), invokes `cmd/factory-control arch-metrics --format prometheus`, and verifies exact fixture parity against pinned `testdata/arch_metrics/v1/SHA256SUMS`; absent `stage_timings` safely yields `indeterminate` / `null` rather than `0s`.
3. **Third-party fork or downstream Go repository (different paths, different ADR numbering, no K3s controller):** Overrides `OpsDir`, `OpsFilePattern`, `MigrationsDir`, `MigrationFileRe`, `ADRDir`, `PlanningDir`, and `BannedDeclPattern` on `GitContractWindowOptions` and `StructuralDuplicateScanOptions` (defaulting to PlanFi's layout when omitted) and omits `ControllerObservationExport` without errors or fabricated zeros.

## 5. Compatibility & Migration Impact

- **Zero runtime or household impact:** Zero modifications to `planning/`, `cli/ops*.go`, `apiVersion: 1`, Draft 2020-12 `ops schema`, SQLite/PostgreSQL storage migrations (`001.sql`–`023.sql`), replayable household receipts, or `cmd/planfi`'s dependency graph.
- **Backward-compatible control-plane contracts:** Existing `FormatPrometheus(Metrics)`, `cmd/factory-control status --prometheus`, `evaluate-escalation`, and all existing `controller-observation-export/v1` and `escalation-golden-corpus/v1` JSON fixtures remain 100% valid (`stage_timings` is optional with `omitempty`).
- **Offline docs & cross-platform:** `docs/adr/0003-architectural-rework-and-contract-churn-metrics.md` is intentionally non-embedded and distributed via `release-files.txt`; `docs/factory-arch-metrics.md` is embedded via `docs/guides.go`; all files use UTF-8 without BOM, LF line endings, and `filepath.Join` for Linux/macOS/Windows parity.
- **Rollback:** Removing the read-only CI artifact step or reverting `arch-metrics` has zero migration or household-data rollback cost.

## 6. Security & Trust Boundaries

Mapped against the five trust boundaries in `docs/architecture-map.md`:
- **Read-only & non-authorizing telemetry (`INV-0003-01`):** `arch-metrics` is strictly read-only (`dry_run: true`), performs zero GitHub or Git writes, and never authorizes merge, waives independent review, or bypasses `validate-arch-approval` or `validate-completeness`.
- **Public-repo untrusted actor & fork-PR isolation (`INV-0003-05`):** Reuses `isExplicitlyTrustedAssociation` (`OWNER|MEMBER|COLLABORATOR`) and `ResolvePROwnership` (`Fork`/`CrossRepo` exclusion) so untrusted external commenters and fork PRs cannot inflate redesigns, spoof exemptions, forge remediation markers, or inject Prometheus labels.
- **Anti-Goodhart standalone remediation envelope (`INV-0003-05`):** `planfi-arch-remediation` is accepted ONLY as a strictly standalone single-HTML-comment envelope in a trusted comment with `issue == iss.Number`, excluded from `ComputeSpecDigest` via `IsStandaloneControlEnvelopeComment` (preserving `INV-0001-05`), deduplicated to max 1 per issue regardless of edits, kept strictly disjoint from `IsCorrective` slices, and audited via `marker_only_arch_corrective_share`.
- **Bounded cardinality & privacy hygiene (`INV-0003-03`, `INV-0003-06`):** Zero household database (`PLANFI_DB`) access; zero raw comment bodies, issue prose, commit diffs, author emails, or tokens in any output; Prometheus labels restricted to static enums with a hard mathematical ceiling of 39 series (`<= 40`).

## 7. Explicit Invariants

> **Enforcement Honesty Note (`INV-0000-03`):** While `ADR-0003` is in `Proposed` status prior to slice merges, current enforcement for all invariants below is `review`. Each row records its target automated enforcement class (`test` / `schema`) and required verification command that becomes active as Slices 1–4 merge.

| ID | Statement | Enforcement | Verification |
| --- | --- | --- | --- |
| `INV-0003-01` | Architectural metrics collection, evaluation, CLI runs, and CI artifact steps are strictly read-only (`dry_run: true`), perform zero mutations, and never authorize merge, waive review, or bypass `validate-arch-approval` or `validate-completeness`. | `test` (target; `review` until Slice 1–3 merge) | `go test ./internal/factorycontrol ./cmd/factory-control -run 'TestArchMetricsReadOnly\|TestArchMetricsCLI' -count=1` |
| `INV-0003-02` | Truncated GitHub observations, commit-cap truncation (`commits_truncated: true`), clock-skewed intervals, or absent/incomplete optional inputs emit `evidence_status: "indeterminate"`, explicit `missing_evidence[]`, and JSON `null` (never fabricating `0`); complete empty windows emit `evidence_status: "complete"` with count `0` and `null` for zero-denominator rates or zero-sample quantiles. | `test` (target; `review` until Slice 1–2 merge) | `go test ./internal/factorycontrol -run '^TestArchMetricsCompleteness' -count=1` |
| `INV-0003-03` | `FormatArchMetricsPrometheus` emits `planfi_factory_arch_*` series exclusively with static enum labels (`<= 39` series, strictly `<= 40`), omits indeterminate numeric series while always emitting `planfi_factory_arch_evidence_complete{outcome="..."}`, and never emits issue/PR numbers, SHAs, branch names, file paths, ADR IDs, author logins, error strings, or titles as labels. | `test` (target; `review` until Slice 3 merge) | `go test ./internal/factorycontrol -run '^TestArchMetricsRenderAndPrivacy' -count=1` |
| `INV-0003-04` | Extending `ControllerObservationExport` (`controller-observation-export/v1`) with optional `stage_timings` is strictly additive and 100% backward compatible with all existing `controller-observation-export/v1` and `escalation-golden-corpus/v1` fixtures; absent or incomplete `stage_timings` produces `controller_queue_wait_seconds.evidence_status = "indeterminate"` and `null` quantiles. | `schema` (target; `review` until Slice 1 merge) | `go test ./internal/factorycontrol -run '^TestEscalationContractV1\|^TestArchMetricsGateLatency' -count=1` |
| `INV-0003-05` | Untrusted actors (`NONE`/`CONTRIBUTOR`/`""`) and fork/cross-repo PRs can never influence any architectural metric counter, rate, or latency sample (tracked in `ignored_untrusted_events`). Only strictly standalone trusted `planfi-arch-remediation` envelopes (`issue == iss.Number`) are excluded from `ComputeSpecDigest` (preserving `INV-0001-05`), deduplicated to max 1 per issue regardless of edits, kept strictly disjoint from `IsCorrective` slices, and disclosed via `marker_only_arch_corrective_share`. | `test` (target; `review` until Slice 1 merge) | `go test ./internal/factorycontrol -run '^TestArchMetricsPostSpecRedesigns\|^TestArchMetricsSupersededSlices\|^TestArchMetricsCorrectiveWork\|^TestArchRemediationSpecDigest' -count=1` |
| `INV-0003-06` | Architectural metrics never open household databases (`PLANFI_DB`), never emit raw comment text, commit diffs, author emails, or credentials in outputs, and introduce zero `internal/factorycontrol` imports into `cmd/planfi`'s runtime graph and zero household financial calculation or conformance regressions. | `test` (target; `review` until Slice 3–4 merge) | `go test ./internal/factorycontrol -run '^TestArchMetricsRenderAndPrivacy' -count=1`, `planfi ops example \| planfi --json ops forecast`, plus the release manifest check (`scripts/package-release.py --check-sources`) and decision conformance suite (`examples/financial-cases/check_conformance.py`). |
| `INV-0003-07` | `public_contract_churn` anchors `"shipped"` ops, migrations, and ADRs deterministically at `shipped_anchor_sha` (`--shipped-anchor` -> latest reachable `v[0-9]*` tag `<= since` -> window-start parent -> empty repo), evaluates repo-wide Go AST `OpContractSignature` so `cli/ops*.go` file moves/renames produce zero false churn, excludes edits to unshipped in-window migrations, supports configurable collector paths with PlanFi defaults, and keeps `CollectStructuralDuplicateScan` count-only while `planning/architecture_test.go` stays the binary CI gate. | `test` (target; `review` until Slice 2 merge) | `go test ./internal/factorycontrol -run '^TestArchMetricsGitContractChurn\|^TestArchMetricsDuplicatePrimitives' -count=1` |

## 8. Rejected Alternatives

- **Option A (No Change):** Rejected because existing `internal/factorycontrol` metrics lump all corrective slices together and emit zero visibility into post-spec redesigns, superseded slices, public contract churn, duplicate primitives, or review-gate dwell time—directly blocking evaluation of `ADR-0000` Reconsideration Trigger #3.
- **Option C (Live K3s Controller-Only Exporter, `ARCH-MET-02`):** Rejected because implementing attribution and churn rules solely in `KameronKales/home-assistant-k3s/factory` breaks local-first offline replayability, prevents golden-testing AST op-signature diffs and `ComputeSpecDigest` exclusion alongside `internal/factorycontrol`, and violates PlanFi's single-repo boundary.

## 9. Reconsideration Triggers

Revisit and supersede `ADR-0003` if any of the following observable conditions occur:
1. The Slice 4 attribution dry-run audit shows `>= 10%` attribution ambiguity on real repository history, requiring an explicit machine-readable attribution field in `CompletenessReport` or PR metadata before publishing automated CI counters.
2. `marker_only_arch_corrective_share` exceeds `0.50` across two consecutive 30-day windows without corresponding verified `CompletenessReport` gaps, indicating Goodhart gaming or missing structured verification coverage.
3. Downstream consumers require breaking schema changes to `factory-arch-metrics/v1`, `factory-git-contract-window/v1`, or `controller-observation-export/v1`, or Prometheus series cardinality approaches the 40-series cap.
4. `cmd/planfi` or `cli/ops*.go` changes its operation registration pattern such that AST parsing of `registerOperation(operation[...]/deprecatedOperation[...])` no longer captures public operations deterministically.
