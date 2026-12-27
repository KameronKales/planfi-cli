# Architectural Metrics Evaluation (`factory-arch-metrics/v1`)

- **Repository:** `KameronKales/planfi-cli`
- **Window:** `2026-11-24T00:00:00Z` to `2026-12-24T00:00:00Z` (`30` days)
- **Dry Run:** `true`
- **Overall Evidence Status:** `indeterminate`
- **Ignored Untrusted Events:** `0`
- **Overall Missing Evidence:** `git_history:commits_truncated`, `issues_incomplete`, `issues_truncated`, `pull_requests_incomplete`, `pull_requests_truncated`, `structural_duplicate_scan:not_provided`

## Outcome Summary

| Outcome | Evidence | Primary Count | Rate / Ratio | Missing Evidence |
| --- | --- | --- | --- | --- |
| `post_spec_redesigns` | `indeterminate` | `null` (affected=`null` / denom=`null`) | `null` | `issues_incomplete`, `issues_truncated` |
| `superseded_slices` | `indeterminate` | slices=`null`, prs=`null` (denom=`null`) | `null` | `issues_incomplete`, `issues_truncated`, `pull_requests_incomplete`, `pull_requests_truncated` |
| `public_contract_churn` | `indeterminate` | additive=`null`, mod_ops=`null`, dep_ops=`null`, mig_rework=`null` | `null` | `git_history:commits_truncated` |
| `duplicate_primitives` | `indeterminate` | dep_aliases=`null`, banned=`null`, dup_ops=`null`, coh=`null` | `n/a` | `structural_duplicate_scan:not_provided` |
| `arch_corrective_work` | `indeterminate` | slices=`null`, markers=`null`, total=`null` (corr_slices=`null`) | `null` | `issues_incomplete`, `issues_truncated` |
| `gate_latency_and_overhead` | `indeterminate` | triggered=`null`, exemptions=`null`, low_risk=`null` (denom=`null`) | `null` | `issues_incomplete`, `issues_truncated` |

## Outcome Details

### Post-Spec Redesign Signals

| Signal | Count |
| --- | --- |
| `arch_review_revise` | `null` |
| `stage_return_to_spec` | `null` |
| `escalation_replan_spec` | `null` |
| `post_lock_digest_churn` | `null` |

### Public Contract Churn & Shipped Anchor

- **Shipped Anchor:** source=`latest_release_tag_before_since`, ref=`v0.1.0-rc.28`, sha=`2222222222222222222222222222222222222222`
- **Commits:** analyzed=`2`, truncated=`true`, rename_only_ops_moves=`null`, adr_revisions=`null`

### Gate Latency Quantiles (Seconds)

| Stage | Evidence | Samples | In Progress | Invalid Intervals | Median (s) | P95 (s) | Max (s) | Missing Evidence |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `arch-review` | `indeterminate` | `null` | `null` | `0` | `null` | `null` | `null` | `issues_incomplete`, `issues_truncated` |
| `verify` | `indeterminate` | `null` | `null` | `0` | `null` | `null` | `null` | `issues_incomplete`, `issues_truncated` |
| `controller_queue_wait` | `indeterminate` | `null` | `null` | `0` | `null` | `null` | `null` | `controller_export:stage_timings_missing` |

## ADR-0000 Trigger #3 Status

- **Status:** `indeterminate` — Insufficient complete evidence to evaluate mandatory architecture triggers on low-risk routine changes.
- **Gate Decisions:** triggered=`null`, exemptions=`null`, evaluated_denominator=`null`, trigger_rate=`null`
- **Low-Risk Routine Triggers:** count=`null`, rate=`null`

## Anti-Gaming & Missing-Evidence Disclosures

| Disclosure Metric | Value | Purpose |
| --- | --- | --- |
| `marker_only_arch_corrective_share` | `null` | Share of architecture corrective items relying solely on standalone remediation markers (ADR-0003 Trigger #2 threshold: 0.50) |
| `adr_invariant_gap_count` | `null` | Verified ADR invariant gaps across parent completeness reports and corrective slices |
| `excluded_routine_bug_fixes_count` | `null` | Routine bug/CI/non-architecture fixes excluded from architecture corrective counts |
| `excluded_transient_prs_count` | `null` | Transient infra/quota PR closures excluded from superseded slice counts |
| `ignored_untrusted_events` | `0` | Untrusted actor comments/events and fork/cross-repo PRs ignored |

### Missing-Evidence Disclosures

- `overall`: `git_history:commits_truncated`, `issues_incomplete`, `issues_truncated`, `pull_requests_incomplete`, `pull_requests_truncated`, `structural_duplicate_scan:not_provided`
- `post_spec_redesigns`: `issues_incomplete`, `issues_truncated`
- `superseded_slices`: `issues_incomplete`, `issues_truncated`, `pull_requests_incomplete`, `pull_requests_truncated`
- `public_contract_churn`: `git_history:commits_truncated`
- `duplicate_primitives`: `structural_duplicate_scan:not_provided`
- `arch_corrective_work`: `issues_incomplete`, `issues_truncated`
- `gate_latency_and_overhead`: `issues_incomplete`, `issues_truncated`
- `gate_latency.arch-review`: `issues_incomplete`, `issues_truncated`
- `gate_latency.verify`: `issues_incomplete`, `issues_truncated`
- `gate_latency.controller_queue_wait`: `controller_export:stage_timings_missing`
