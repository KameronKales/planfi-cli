# Architectural Rework, Contract Churn & Gate Latency Metrics Guide

Run `planfi guide factory-arch-metrics` (or `planfi --json guide factory-arch-metrics`) to read this guide offline from any installed binary. This deployment-agnostic guide documents PlanFi's strictly read-only architectural governance telemetry (`ADR-0003`, `factory-arch-metrics/v1`, `factory-git-contract-window/v1`, `factory-structural-duplicate-scan/v1`, `planfi_factory_arch_prometheus/v1`, and `cmd/factory-control arch-metrics`), its anti-gaming and completeness guarantees, the reproducible `<10%` attribution-ambiguity dry-run audit, the `ADR-0000` Reconsideration Trigger #3 evaluation procedure, and the cross-repo coordination contract.

## 1. Control-Plane Ownership & Runtime Isolation Boundary

- **`planfi-cli` (`internal/factorycontrol`, `cmd/factory-control`, `docs/`):** Owns the pure, offline-replayable evaluator (`EvaluateArchMetrics`), bounded local-Git contract-churn collector (`CollectGitContractWindow`), count-only Go AST duplicate-primitive scanner (`CollectStructuralDuplicateScan`), bounded-cardinality Prometheus and redacted Markdown renderers (`FormatArchMetricsPrometheus`, `FormatArchMetricsMarkdown`), thin CLI (`cmd/factory-control arch-metrics`), portable golden corpus fixtures (`internal/factorycontrol/testdata/arch_metrics/v1/`), and this embedded guide.
- **External orchestrator (`KameronKales/home-assistant-k3s/factory`):** Owns live controller scheduling, optional `ControllerObservationExport.StageTimings` (`controller-observation-export/v1`) emission, and live Prometheus scraping in a separate repository.
- **Strict runtime & household isolation (`INV-0003-01`, `INV-0003-06`):**
  - `arch-metrics` is strictly read-only (`"dry_run": true`), performs zero GitHub or Git mutations, and never authorizes merge, waives independent review, or bypasses `validate-arch-approval` or `validate-completeness`.
  - Zero `internal/factorycontrol` imports enter `cmd/planfi`'s runtime dependency graph (`go list -deps ./cmd/planfi`).
  - Zero household databases (`PLANFI_DB`) are opened, zero household financial calculations (`planning/`, `internal/budget/`, `internal/invest/`, `internal/specialist/`, `internal/storage/`) are touched, and zero raw comment bodies, commit diffs, author emails, or credentials appear in outputs.

## 2. Offline Replay & Live Read-Only CLI (`cmd/factory-control arch-metrics`)

Run offline against any saved snapshot or golden fixture without network or Git access:

```sh
go run ./cmd/factory-control arch-metrics \
  --fixture internal/factorycontrol/testdata/arch_metrics/v1/complete-replay.input.json \
  --format json
```

Run live read-only evaluation against GitHub and a local Git checkout (ensuring sufficient Git history such as `fetch-depth: 0` so release tags and window commits resolve):

```sh
go run ./cmd/factory-control arch-metrics \
  --repo KameronKales/planfi-cli \
  --git-root . \
  --window-days 30 \
  --max-commits 500 \
  --format json \
  --output /tmp/factory-arch-metrics.json
```

### Supported Flags (14 AC-Backed Flags)

| Flag | Role & Validation |
| --- | --- |
| `--fixture FILE` / `--repo OWNER/REPO` | Mutually exclusive; exactly one is required (`exit 2` otherwise). `--repo` uses read-only `FetchEscalationSnapshot` (`IncludeClosedIssues: true`). |
| `--api-url URL` | Optional GitHub REST API base URL override. |
| `--controller-export FILE` | Optional `controller-observation-export/v1` JSON file supplying `stage_timings` for `controller_queue_wait_seconds`. |
| `--git-root DIR` / `--git-history FILE` | Mutually exclusive; `--git-root` runs bounded read-only local-Git and AST collection, while `--git-history` loads pre-collected `factory-git-contract-window/v1` JSON. |
| `--shipped-anchor REF` | Optional explicit Git ref/SHA shipped baseline anchor (valid only with `--git-root`). |
| `--structural-scan FILE` | Optional pre-collected `factory-structural-duplicate-scan/v1` JSON file. |
| `--since RFC3339` / `--until RFC3339` / `--window-days N` | Inclusive UTC window bounds (`1..365`, default `30`; `since < until` required). |
| `--max-commits N` | Upper bound on first-parent non-merge commits inspected by `--git-root` (`1..5000`, default `500`). |
| `--format json\|markdown\|prometheus` | Output format (`md` and `prom` aliases accepted; default `json`). |
| `--output FILE` | Optional output file path written alongside stdout. |

### Exit Codes

| Exit Code | Meaning |
| --- | --- |
| `0` | Valid `factory-arch-metrics/v1` report rendered (including `"evidence_status": "indeterminate"` reports). |
| `1` | Unreadable/missing input file, output write error, local Git or structural-scan execution error, or total GitHub fetch failure. |
| `2` | Invalid CLI flags, mutually exclusive flag combination, invalid schema version, or malformed JSON input. |

## 3. All Six Architectural Outcomes (`factory-arch-metrics/v1`)

| # | Outcome Field | Measured Signals & Canonical Inputs | Primary Rate / Ratio |
| --- | --- | --- | --- |
| 1 | `post_spec_redesigns` | Deduplicated per-issue post-spec-lock redesign signals: `arch_review_revise`, `stage_return_to_spec`, `escalation_replan_spec`, `post_lock_digest_churn`. Excludes pre-lock `stage:spec` drafting edits and untrusted actors. | `redesign_rate = affected_issues_count / spec_locked_issues_denominator` |
| 2 | `superseded_slices` | Reuses `ResolvePROwnership` to count `superseded_prs_count` and `superseded_slices_count` closed without merge, excluding fork/cross-repo PRs and `infra_or_quota_transient` closures (audited in `excluded_transient_prs_count`). | `superseded_rate = superseded_slices_count / completed_slices_denominator` |
| 3 | `public_contract_churn` | Separates `additive_ops_count` from `modified_shipped_ops_count`, `deprecated_ops_added_count`, and `migration_rework_commits_count` relative to `shipped_anchor_sha`; audits file moves in `rename_only_ops_moves_count` and ADR edits in `adr_revisions_count`. | `contract_churn_ratio = (modified + deprecated + migration_rework) / (additive + modified + deprecated + migration_rework)` |
| 4 | `duplicate_primitives` | Count-only Go AST telemetry (`CollectStructuralDuplicateScan`, zero `cli/` or `planning/` imports): `deprecated_op_aliases_count`, `banned_pattern_declarations_count`, `duplicate_op_names_count`, and `tracked_cohesion_remediations_count` (`COH-*`). `planning/architecture_test.go` remains the binary CI gate. | Longitudinal count-only gauges (zero fuzzy-name false positives on distinct financial ops) |
| 5 | `arch_corrective_work` | Reuses `completeness.go`/`completeness_arch.go` categories (`ArchCheckCategoryADRInvariant`, `ArchCheckCategoryCrossDomainComposition`, `ArchCheckCategoryExtensionUseCase`, `ArchCheckCategoryTrustBoundary`, `RemediationADRAmendment`, `strictInvIDRe`) for `arch_corrective_slices_count`, plus strictly disjoint non-slice `arch_remediation_issues_count`. Excludes routine bugs, CI flakes, and non-arch AC slices in `excluded_routine_bug_fixes_count`. | `arch_corrective_share` and anti-gaming `marker_only_arch_corrective_share` |
| 6 | `gate_latency_and_overhead` | Deterministic R-7 quantiles (`median_seconds`, `p95_seconds`, `max_seconds`) for `arch_review_dwell_seconds`, `verify_dwell_seconds`, and additive `controller-observation-export/v1` `stage_timings` (`controller_queue_wait_seconds`), plus `ADR-0000` Trigger #3 decision counts (`arch_gate_triggered_count`, `arch_gate_exemption_count`, `low_risk_routine_trigger_count`). | `arch_gate_trigger_rate` and `low_risk_routine_trigger_rate` |

## 4. Complete vs. Indeterminate & Zero vs. `null` Semantics (`INV-0003-02`)

Every outcome reports its own `evidence_status` (`"complete"` or `"indeterminate"`) and sorted `missing_evidence[]`, aggregated into the top-level report:

- **Complete empty window:** When observation evidence is complete and zero matching events occurred, counts emit `0`, zero-denominator rates/ratios emit JSON `null`, and zero-sample latency quantiles emit `sample_count: 0` with `null` quantiles.
- **Indeterminate / incomplete evidence (fail closed):** When GitHub pagination or secondary hydration fails/truncates (`SnapshotObservationCompleteness`, `TargetObservationCompleteness`), local Git hits `MaxCommits` (`commits_truncated: true` -> `git_history:commits_truncated`), or an optional input (`GitContractWindow`, `StructuralDuplicateScan`, `ControllerObservationExport` / `stage_timings`) is absent or incomplete, affected outcomes emit `evidence_status: "indeterminate"`, explicit `missing_evidence[]`, and JSON `null` for affected counts, rates, and quantiles—**never fabricating `0`**.
- **Clock-skew & in-progress intervals:** In-progress gate intervals are excluded from completed quantiles and reported in `in_progress_count`. Any interval with `end < start` is rejected, increments `ignored_invalid_intervals`, and appends `<stage>:clock_skew_interval` to `missing_evidence`.
- **Rounding & quantiles:** All rates, ratios, and latencies round deterministically with `round4` (4 decimal places). Quantiles use R-7 linear interpolation on sorted completed durations (`idx = p * (n - 1)` for `p = 0.50` and `p = 0.95`).

## 5. Deterministic `shipped_anchor_sha` & Rename-Immune `OpContractSignature` Rules (`INV-0003-07`)

`CollectGitContractWindow` anchors `"shipped"` public contracts deterministically across four ordered modes without mutating the working tree or Git index:

1. **`explicit_ref`:** If `--shipped-anchor REF` (`ShippedAnchorRef`) is provided, resolves `git rev-parse --verify <ref>^{commit}` (failing closed if invalid).
2. **`latest_release_tag_before_since`:** Otherwise selects the latest reachable release tag matching `^v[0-9]` whose commit timestamp is `<= Since`.
3. **`window_start_parent`:** Otherwise selects the first-parent commit immediately preceding `Since`.
4. **`empty_repo`:** If no commit precedes `Since`, baseline `shipped_ops`, `shipped_migrations`, and `shipped_adrs` are empty.

Contract-churn rules:
- **Repo-wide AST `OpContractSignature`:** Captures `{name, domain, request_type, result_type, access, deprecated, replacement}` across all non-test `OpsDir/OpsFilePattern` files (default `cli/ops*.go`) **excluding file path**. Moving or splitting operations across files (`git mv`, refactoring `cli/ops_*.go`) leaves `map[opName]OpContractSignature` identical and produces **0** additive, **0** modified, and **0** deprecated churn (audited in `rename_only_ops_moves_count`).
- **Shipped migration anchoring:** Baseline `shipped_migrations` hashes LF-normalized `MigrationsDir/MigrationFileRe` files (default `internal/storage/^\d{3}\.sql$`) at `shipped_anchor_sha`. Adding a new unshipped migration (for example `024.sql`) or editing it later inside the same window before release does **not** count as `migration_rework_commits_count`.
- **Configurable downstream paths:** Forks or downstream Go repositories may override `OpsDir`, `OpsFilePattern`, `MigrationsDir`, `MigrationFileRe`, `ADRDir`, `PlanningDir`, and `BannedDeclPattern` on `GitContractWindowOptions` and `StructuralDuplicateScanOptions` (defaulting to PlanFi's layout).

## 6. Anti-Gaming Rules & Trusted `planfi-arch-remediation` Contract (`INV-0003-05`)

- **Untrusted actor & fork-PR isolation:** Comments from untrusted `AuthorAssociation` values (`NONE`, `CONTRIBUTOR`, `FIRST_TIME_CONTRIBUTOR`, `FIRST_TIMER`, `MANNEQUIN`, `""`) and fork/cross-repo PRs (`ResolvePROwnership`) can never influence any counter, rate, or latency sample; ignored events are tracked in `ignored_untrusted_events`.
- **Standalone `planfi-arch-remediation` envelope:** For standalone closed architectural remediation issues that are **not** `IsCorrective` capability slices, a trusted actor (`OWNER`, `MEMBER`, or `COLLABORATOR`) may post a strictly standalone single-HTML-comment envelope:

```html
<!-- planfi-arch-remediation: {"issue": 1040, "reason": "Unify HouseholdState overall digest descriptors", "adr_ids": ["ADR-0000"], "cohesion_id": "COH-1"} -->
```

- **Normative anti-gaming safeguards:**
  1. **Strict standalone parsing & `ComputeSpecDigest` exclusion:** Recognized only via `IsStandaloneControlEnvelopeComment` when the entire comment body is one valid envelope with `issue == iss.Number`, non-blank `reason`, valid `ADR-NNNN` IDs, and valid `COH-N` ID (when set). Valid standalone trusted envelopes are excluded from `ComputeSpecDigest`; prose/mixed comments or PRD code-block examples are never counted and remain in the spec digest (`INV-0001-05`).
  2. **Max-1-per-issue edit-immune deduplication:** Multiple valid markers or in-place comment edits on one issue collapse to at most `1` count per issue (`iss.Number`).
  3. **Strict disjoint `IsCorrective` precedence:** `IsCorrective` capability slices are classified exclusively via verified `CompletenessReport` / `INV-NNNN-XX` evidence. Posting `planfi-arch-remediation` on an `IsCorrective` slice never increments `arch_remediation_issues_count` (zero double-counting and zero self-promotion of non-arch AC slices).
  4. **Mandatory `marker_only_arch_corrective_share` disclosure:** Every report exposes `marker_only_arch_corrective_share = arch_remediation_issues_count / total_arch_corrective_items_count` in JSON, Markdown, and Prometheus (`planfi_factory_arch_corrective_ratio{metric="marker_only_share"}`). Exceeding `0.50` across two consecutive 30-day windows without corresponding verified `CompletenessReport` gaps trips `ADR-0003` Reconsideration Trigger #2.

## 7. Bounded Prometheus Exposition (`planfi_factory_arch_prometheus/v1`, `INV-0003-03`)

`FormatArchMetricsPrometheus` enforces static enum-only labels with a **hard mathematical ceiling of 39 series (`<= 40`)**. Issue/PR numbers, commit SHAs, branch names, file paths, ADR IDs, author logins, error strings, and titles **never** appear as labels. Indeterminate numeric series and `null` ratios/quantiles are omitted rather than zero-filled.

| Metric Family | Static Enum Labels | Max Series | Omission Rule |
| --- | --- | ---: | --- |
| `planfi_factory_arch_evidence_complete` | `outcome="post_spec_redesigns\|superseded_slices\|public_contract_churn\|duplicate_primitives\|arch_corrective_work\|gate_latency_and_overhead"` | 6 | **Always emitted** (`1` = complete, `0` = indeterminate) |
| `planfi_factory_arch_post_spec_redesigns_total` | `signal="arch_review_revise\|stage_return_to_spec\|escalation_replan_spec\|post_lock_digest_churn"` | 4 | Omitted if indeterminate |
| `planfi_factory_arch_post_spec_redesign_rate` | *(none)* | 1 | Omitted if indeterminate or `null` |
| `planfi_factory_arch_superseded_total` | `entity="slice\|pr"` | 2 | Omitted if indeterminate |
| `planfi_factory_arch_superseded_slice_rate` | *(none)* | 1 | Omitted if indeterminate or `null` |
| `planfi_factory_arch_contract_events_total` | `kind="additive_ops\|modified_shipped_ops\|deprecated_ops_added\|migration_rework_commits"` | 4 | Omitted if indeterminate |
| `planfi_factory_arch_contract_churn_ratio` | *(none)* | 1 | Omitted if indeterminate or `null` |
| `planfi_factory_arch_duplicate_primitives` | `primitive_signal="deprecated_op_aliases\|banned_pattern_declarations\|duplicate_op_names\|tracked_cohesion_remediations"` | 4 | Omitted if indeterminate |
| `planfi_factory_arch_corrective_total` | `source="verified_slice\|remediation_marker\|excluded_routine_bug"` | 3 | Omitted if indeterminate |
| `planfi_factory_arch_corrective_ratio` | `metric="arch_share\|marker_only_share"` | 2 | Omitted if indeterminate or `null` |
| `planfi_factory_arch_gate_latency_seconds` | `stage="arch-review\|verify\|controller_queue_wait",quantile="0.5\|0.95"` | 6 | Omitted if stage indeterminate or `sample_count == 0` |
| `planfi_factory_arch_gate_decisions_total` | `kind="triggered\|exemption\|low_risk_routine_trigger"` | 3 | Omitted if indeterminate |
| `planfi_factory_arch_gate_rate` | `metric="trigger_rate\|low_risk_routine_trigger_rate"` | 2 | Omitted if indeterminate or `null` |
| **Total Ceiling** | **Static enum labels only** | **39** | Strictly `<= 40` (`MaxArchMetricsPrometheusSeries = 39`) |

## 8. Reproducible Dry-Run Baseline & `<10%` Attribution-Ambiguity Audit

Per `ADR-0003` Reconsideration Trigger #1, a live read-only dry-run audit over recent repository history was executed and verified at `<10%` attribution ambiguity **before** enabling automated read-only CI artifact uploads in `.github/workflows/factory-control.yml`.

### Reproduction Command & Capture Metadata

- **Repository & Revision:** `KameronKales/planfi-cli` at `eeeebeba23af43dcb4ce10ea4f2eabc0b7868714` (`main`, post-Slices 1–3)
- **Window:** `2026-12-05T00:00:00Z` to `2026-12-27T08:40:00Z` (`22` days, spanning post-`v0.1.0-rc.28` releases and the full C8 architectural governance rollout `#1031`–`#1038`, `#1053`–`#1061`, `#1089`–`#1091`)
- **Command:**
  ```sh
  go run ./cmd/factory-control arch-metrics \
    --repo KameronKales/planfi-cli \
    --git-root . \
    --since 2026-12-05T00:00:00Z \
    --until 2026-12-27T08:40:00Z \
    --max-commits 500 \
    --format json \
    --output /tmp/arch-metrics-dryrun.json
  ```

### Observed Baseline Results & `<10%` Attribution-Ambiguity Audit Table

| Outcome | Evidence Status | Observed Dry-Run Result | Sample Audited | Ambiguous Items | Ambiguity Rate | Audit Notes |
| --- | --- | --- | ---: | ---: | ---: | --- |
| `post_spec_redesigns` | `complete` | `19` signals (`5` `arch_review_revise`, `9` `stage_return_to_spec`, `0` `escalation_replan_spec`, `5` `post_lock_digest_churn`), `12` affected / `371` spec-locked (`redesign_rate = 0.0323`), `ignored_untrusted_events = 0` | 371 issues (12 affected) | 0 | `0.0%` | All 12 affected issues resolved deterministically via trusted `planfi-arch-review`, timeline transitions, and post-lock spec digests. |
| `superseded_slices` | `indeterminate` | All counts/rates `null` (`317` missing-evidence entries from GitHub secondary rate-limit during full-history closed-PR hydration starting at PR `#1048`) | 2 closed-unmerged PRs (`#1073`, `#1084`) inspected manually | 0 | `0.0%` | Live verification of `INV-0003-02` fail-closed behavior: never fabricated `0`. Manual audit of both in-window closed-unmerged PRs confirmed `#1073` (superseded `#1036` PR) and `#1084` (closed standalone CI PR). |
| `public_contract_churn` | `complete` | Anchor `v0.1.0-rc.28` (`f2ec57774d420548a9453dca00246cca27714ab1`, `latest_release_tag_before_since`), `355` commits (`truncated = false`), `161` additive ops, `7` modified shipped ops, `0` deprecated added, `0` migration rework, `1` rename-only op move, `0` ADR revisions (`contract_churn_ratio = 0.0417`) | 168 op contract changes (355 commits) | 0 | `0.0%` | Deterministic AST signature diffing against `v0.1.0-rc.28`; the 1 file move (`rename_only_ops_moves_count = 1`) produced zero false churn. |
| `duplicate_primitives` | `complete` | `7` deprecated op aliases, `0` banned `pre*OverallDigest` declarations, `0` duplicate op names, `4` tracked cohesion remediations (`COH-1`–`COH-4`) | 11 structural signals | 0 | `0.0%` | Zero false positives across distinct financial operations (`planning/architecture_test.go` remains the binary CI gate). |
| `arch_corrective_work` | `complete` | `0` arch corrective slices, `0` arch remediation issues, `3` total corrective slices (`#661`, `#662`, `#1144`), `arch_corrective_share = 0`, `marker_only_arch_corrective_share = null`, `0` ADR invariant gaps, `6` excluded routine bug/AC fixes (`#661`, `#662`, `#1144`, `#1065`, `#1080`, `#1081`) | 9 corrective/bug items | 0 | `0.0%` | All 3 corrective slices were verified non-arch AC/test/docs gaps; all 3 bugs/incidents were routine; proactive cohesion slices `#1040`–`#1043` under `#1034` are tracked under `duplicate_primitives` (`COH-1`–`COH-4`). |
| `gate_latency_and_overhead` | `complete` (`controller_queue_wait`: `indeterminate`) | `arch-review`: `n = 17` (`1` in-progress), median `206s`, p95 `1057.6s`, max `2740s`; `verify`: `n = 2`, median `1827.5s`, p95 `2598.35s`, max `2684s`; `controller_queue_wait`: `null` (`controller_export:not_provided`); gate decisions: `100` triggered / `131` spec-evaluated (`0.7634`), `0` exemptions, `0` low-risk routine triggers (`0.0`) | 131 gate evaluations + 19 dwell intervals | 0 | `0.0%` | Zero clock-skewed intervals (`ignored_invalid_intervals = 0`); `controller_queue_wait_seconds` failed closed cleanly when `--controller-export` was omitted. |
| **Overall Dry-Run Audit** | **5/6 complete, 1/6 fail-closed indeterminate** | **Attribution ambiguity verified strictly `< 10%` (`0 / 698 = 0.0%` across all attributed items; `0 / 22 = 0.0%` across rework/corrective/unmerged-PR candidates)** | **698 total (22 rework/corrective)** | **0** | **`0.0%` (`< 10%`)** | **Gate satisfied:** Read-only `.github/workflows/factory-control.yml` artifact upload (`factory-arch-metrics.json`, `factory-arch-metrics.prom`) enabled with `fetch-depth: 0` and zero added write permissions. |

## 9. `ADR-0000` Reconsideration Trigger #3 Evaluation Procedure

`ADR-0000` Reconsideration Trigger #3 requires revisiting the mandatory architecture-review trigger matrix if measured overhead shows mandatory triggers firing on low-risk routine changes. Evaluate Trigger #3 on each 30-day review cadence as follows:

1. **Collect or load the 30-day report:** Run `cmd/factory-control arch-metrics` (or inspect `factory-arch-metrics.json` from the `factory-control-decision` CI artifact) and verify `outcomes.gate_latency_and_overhead.evidence_status == "complete"`. If `"indeterminate"`, treat the Trigger #3 check as inconclusive and resolve `missing_evidence` first.
2. **Inspect low-risk routine over-triggering:** Check `low_risk_routine_trigger_count` and `low_risk_routine_trigger_rate` (`planfi_factory_arch_gate_rate{metric="low_risk_routine_trigger_rate"}`). Any sustained non-zero `low_risk_routine_trigger_count` (or rising `arch_gate_exemption_count` paired with `low_risk_routine_trigger_rate > 0`) indicates mandatory triggers are catching routine single-slice/low-risk changes.
3. **Correlate with dwell latency and rework reduction:** Compare `arch_review_dwell_seconds` (`median_seconds`, `p95_seconds`, `max_seconds`) and `controller_queue_wait_seconds` (once supplied via `--controller-export`) against `post_spec_redesigns.redesign_rate`, `public_contract_churn.contract_churn_ratio`, and `arch_corrective_work.arch_corrective_share`.
4. **Take bounded governance action:** If low-risk routine triggers recur, draft a superseding ADR narrowing the mandatory trigger matrix or adding explicit exemptions in `ClassifyArchitectureGate` rather than disabling `validate-arch-approval` ad hoc.
5. **Baseline status (`2026-12-05` – `2026-12-27`):** `low_risk_routine_trigger_count = 0`, `low_risk_routine_trigger_rate = 0`, `arch_review_dwell_seconds` median `206s` / p95 `1057.6s` — **`ADR-0000` Reconsideration Trigger #3 is NOT tripped.**

## 10. Cross-Repo Coordination Contract (`KameronKales/home-assistant-k3s/factory`) & Rollback

Live controller queue-wait emission and Prometheus scraping remain outside `planfi-cli` in `KameronKales/home-assistant-k3s/factory` (single-repo boundary):

1. **Pin & verify golden corpus `SHA256SUMS`:** Pin the exact `planfi-cli` commit SHA in `KameronKales/home-assistant-k3s/factory` and verify all 16 files in `internal/factorycontrol/testdata/arch_metrics/v1/SHA256SUMS` (covering `complete-replay`, `complete-empty-window`, `indeterminate-truncated`, and `anti-gaming-boundaries` across `.input.json`, `.expected.json`, `.expected.md`, and `.expected.prom`).
2. **Emit additive `StageTimings`:** Populate optional `ControllerObservationExport.StageTimings` (`controller-observation-export/v1`, fields `queued_at`, `dispatched_at`, `completed_at`) and pass `--controller-export FILE` when invoking `cmd/factory-control arch-metrics --format prometheus`. Absent or incomplete `stage_timings` continues to emit `controller_queue_wait_seconds.evidence_status = "indeterminate"` and JSON `null` (`INV-0003-04`).
3. **Preserve cardinality & privacy boundaries:** Scrape only the `<= 39` static-enum `planfi_factory_arch_*` series rendered by `FormatArchMetricsPrometheus`; never attach dynamic issue, PR, SHA, path, or actor labels in scrape relabel configs.
4. **Rollback:** Disabling live controller scraping or removing the read-only `Evaluate architectural metrics (read-only)` step from `.github/workflows/factory-control.yml` has zero storage migration cost, zero impact on `factory-decision.json` or `factory-metrics.prom`, and zero impact on PlanFi household planning or conformance.
