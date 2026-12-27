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
| `post_spec_redesigns` | `complete` | `4` (affected=`3` / denom=`7`) | `0.4286` | none |
| `superseded_slices` | `complete` | slices=`1`, prs=`1` (denom=`4`) | `0.2500` | none |
| `public_contract_churn` | `complete` | additive=`3`, mod_ops=`1`, dep_ops=`1`, mig_rework=`1` | `0.5000` | none |
| `duplicate_primitives` | `complete` | dep_aliases=`8`, banned=`0`, dup_ops=`0`, coh=`4` | `n/a` | none |
| `arch_corrective_work` | `complete` | slices=`1`, markers=`1`, total=`2` (corr_slices=`2`) | `0.5000` | none |
| `gate_latency_and_overhead` | `complete` | triggered=`3`, exemptions=`1`, low_risk=`1` (denom=`4`) | `0.7500` | none |

## Outcome Details

### Post-Spec Redesign Signals

| Signal | Count |
| --- | --- |
| `arch_review_revise` | `1` |
| `stage_return_to_spec` | `1` |
| `escalation_replan_spec` | `1` |
| `post_lock_digest_churn` | `1` |

### Public Contract Churn & Shipped Anchor

- **Shipped Anchor:** source=`latest_release_tag_before_since`, ref=`v0.1.0-rc.28`, sha=`1111111111111111111111111111111111111111`
- **Commits:** analyzed=`7`, truncated=`false`, rename_only_ops_moves=`1`, adr_revisions=`1`

### Gate Latency Quantiles (Seconds)

| Stage | Evidence | Samples | In Progress | Invalid Intervals | Median (s) | P95 (s) | Max (s) | Missing Evidence |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `arch-review` | `complete` | `3` | `0` | `0` | `120.0000` | `282.0000` | `300.0000` | none |
| `verify` | `complete` | `2` | `0` | `0` | `120.0000` | `174.0000` | `180.0000` | none |
| `controller_queue_wait` | `complete` | `3` | `0` | `0` | `60.0000` | `87.0000` | `90.0000` | none |

## ADR-0000 Trigger #3 Status

- **Status:** `triggered` — Mandatory architecture gate fired on low-risk routine change(s); review ADR-0000 Reconsideration Trigger #3.
- **Gate Decisions:** triggered=`3`, exemptions=`1`, evaluated_denominator=`4`, trigger_rate=`0.7500`
- **Low-Risk Routine Triggers:** count=`1`, rate=`0.3333`

## Anti-Gaming & Missing-Evidence Disclosures

| Disclosure Metric | Value | Purpose |
| --- | --- | --- |
| `marker_only_arch_corrective_share` | `0.5000` | Share of architecture corrective items relying solely on standalone remediation markers (ADR-0003 Trigger #2 threshold: 0.50) |
| `adr_invariant_gap_count` | `1` | Verified ADR invariant gaps across parent completeness reports and corrective slices |
| `excluded_routine_bug_fixes_count` | `2` | Routine bug/CI/non-architecture fixes excluded from architecture corrective counts |
| `excluded_transient_prs_count` | `1` | Transient infra/quota PR closures excluded from superseded slice counts |
| `ignored_untrusted_events` | `0` | Untrusted actor comments/events and fork/cross-repo PRs ignored |

### Missing-Evidence Disclosures

- None (all outcomes and latency stages have complete evidence).
