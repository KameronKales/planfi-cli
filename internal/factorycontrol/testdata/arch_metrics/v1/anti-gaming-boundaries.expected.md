# Architectural Metrics Evaluation (`factory-arch-metrics/v1`)

- **Repository:** `KameronKales/planfi-cli`
- **Window:** `2026-11-24T00:00:00Z` to `2026-12-24T00:00:00Z` (`30` days)
- **Dry Run:** `true`
- **Overall Evidence Status:** `complete`
- **Ignored Untrusted Events:** `3`
- **Overall Missing Evidence:** none

## Outcome Summary

| Outcome | Evidence | Primary Count | Rate / Ratio | Missing Evidence |
| --- | --- | --- | --- | --- |
| `post_spec_redesigns` | `complete` | `3` (affected=`2` / denom=`8`) | `0.2500` | none |
| `superseded_slices` | `complete` | slices=`1`, prs=`1` (denom=`5`) | `0.2000` | none |
| `public_contract_churn` | `complete` | additive=`3`, mod_ops=`1`, dep_ops=`1`, mig_rework=`1` | `0.5000` | none |
| `duplicate_primitives` | `complete` | dep_aliases=`8`, banned=`0`, dup_ops=`0`, coh=`4` | `n/a` | none |
| `arch_corrective_work` | `complete` | slices=`1`, markers=`1`, total=`2` (corr_slices=`2`) | `0.5000` | none |
| `gate_latency_and_overhead` | `complete` | triggered=`3`, exemptions=`0`, low_risk=`0` (denom=`5`) | `0.6000` | none |

## Outcome Details

### Post-Spec Redesign Signals

| Signal | Count |
| --- | --- |
| `arch_review_revise` | `1` |
| `stage_return_to_spec` | `1` |
| `escalation_replan_spec` | `0` |
| `post_lock_digest_churn` | `1` |

### Public Contract Churn & Shipped Anchor

- **Shipped Anchor:** source=`latest_release_tag_before_since`, ref=`v0.1.0-rc.28`, sha=`0000000000000000000000000000000000000000`
- **Commits:** analyzed=`7`, truncated=`false`, rename_only_ops_moves=`1`, adr_revisions=`0`

### Gate Latency Quantiles (Seconds)

| Stage | Evidence | Samples | In Progress | Invalid Intervals | Median (s) | P95 (s) | Max (s) | Missing Evidence |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `arch-review` | `complete` | `4` | `1` | `1` | `210.0000` | `810.0000` | `900.0000` | `arch-review:clock_skew_interval` |
| `verify` | `complete` | `0` | `0` | `0` | `null` | `null` | `null` | none |
| `controller_queue_wait` | `indeterminate` | `null` | `null` | `0` | `null` | `null` | `null` | `controller_export:not_provided` |

## ADR-0000 Trigger #3 Status

- **Status:** `ok` — Zero mandatory architecture gate triggers observed on low-risk routine changes in this window.
- **Gate Decisions:** triggered=`3`, exemptions=`0`, evaluated_denominator=`5`, trigger_rate=`0.6000`
- **Low-Risk Routine Triggers:** count=`0`, rate=`0.0000`

## Anti-Gaming & Missing-Evidence Disclosures

| Disclosure Metric | Value | Purpose |
| --- | --- | --- |
| `marker_only_arch_corrective_share` | `0.5000` | Share of architecture corrective items relying solely on standalone remediation markers (ADR-0003 Trigger #2 threshold: 0.50) |
| `adr_invariant_gap_count` | `1` | Verified ADR invariant gaps across parent completeness reports and corrective slices |
| `excluded_routine_bug_fixes_count` | `4` | Routine bug/CI/non-architecture fixes excluded from architecture corrective counts |
| `excluded_transient_prs_count` | `1` | Transient infra/quota PR closures excluded from superseded slice counts |
| `ignored_untrusted_events` | `3` | Untrusted actor comments/events and fork/cross-repo PRs ignored |

### Missing-Evidence Disclosures

- `gate_latency.arch-review`: `arch-review:clock_skew_interval`
- `gate_latency.controller_queue_wait`: `controller_export:not_provided`
