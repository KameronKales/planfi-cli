# Architectural Metrics Evaluation (`factory-arch-metrics/v1`)

- **Repository:** `KameronKales/planfi-cli`
- **Window:** `2026-11-24T00:00:00Z` to `2026-12-24T00:00:00Z` (`30` days)
- **Dry Run:** `true`
- **Overall Evidence Status:** `complete`
- **Ignored Untrusted Events:** `0`
- **Overall Missing Evidence:** none

## Outcome Summary

| Outcome | Evidence | Primary Count | Rate / Ratio | Missing Evidence |
| --- | --- | --- | --- | --- |
| `post_spec_redesigns` | `complete` | `0` (affected=`0` / denom=`0`) | `null` | none |
| `superseded_slices` | `complete` | slices=`0`, prs=`0` (denom=`0`) | `null` | none |
| `public_contract_churn` | `complete` | additive=`0`, mod_ops=`0`, dep_ops=`0`, mig_rework=`0` | `null` | none |
| `duplicate_primitives` | `complete` | dep_aliases=`0`, banned=`0`, dup_ops=`0`, coh=`0` | `n/a` | none |
| `arch_corrective_work` | `complete` | slices=`0`, markers=`0`, total=`0` (corr_slices=`0`) | `null` | none |
| `gate_latency_and_overhead` | `complete` | triggered=`0`, exemptions=`0`, low_risk=`0` (denom=`0`) | `null` | none |

## Outcome Details

### Post-Spec Redesign Signals

| Signal | Count |
| --- | --- |
| `arch_review_revise` | `0` |
| `stage_return_to_spec` | `0` |
| `escalation_replan_spec` | `0` |
| `post_lock_digest_churn` | `0` |

### Public Contract Churn & Shipped Anchor

- **Shipped Anchor:** source=`empty_repo`, ref=`none`, sha=`none`
- **Commits:** analyzed=`0`, truncated=`false`, rename_only_ops_moves=`0`, adr_revisions=`0`

### Gate Latency Quantiles (Seconds)

| Stage | Evidence | Samples | In Progress | Invalid Intervals | Median (s) | P95 (s) | Max (s) | Missing Evidence |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `arch-review` | `complete` | `0` | `0` | `0` | `null` | `null` | `null` | none |
| `verify` | `complete` | `0` | `0` | `0` | `null` | `null` | `null` | none |
| `controller_queue_wait` | `complete` | `0` | `0` | `0` | `null` | `null` | `null` | none |

## ADR-0000 Trigger #3 Status

- **Status:** `ok` — Zero mandatory architecture gate triggers observed on low-risk routine changes in this window.
- **Gate Decisions:** triggered=`0`, exemptions=`0`, evaluated_denominator=`0`, trigger_rate=`null`
- **Low-Risk Routine Triggers:** count=`0`, rate=`null`

## Anti-Gaming & Missing-Evidence Disclosures

| Disclosure Metric | Value | Purpose |
| --- | --- | --- |
| `marker_only_arch_corrective_share` | `null` | Share of architecture corrective items relying solely on standalone remediation markers (ADR-0003 Trigger #2 threshold: 0.50) |
| `adr_invariant_gap_count` | `0` | Verified ADR invariant gaps across parent completeness reports and corrective slices |
| `excluded_routine_bug_fixes_count` | `0` | Routine bug/CI/non-architecture fixes excluded from architecture corrective counts |
| `excluded_transient_prs_count` | `0` | Transient infra/quota PR closures excluded from superseded slice counts |
| `ignored_untrusted_events` | `0` | Untrusted actor comments/events and fork/cross-repo PRs ignored |

### Missing-Evidence Disclosures

- None (all outcomes and latency stages have complete evidence).
