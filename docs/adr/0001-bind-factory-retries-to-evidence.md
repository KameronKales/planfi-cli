# ADR-0001: Bind factory retries to verified evidence

- **ADR-ID:** `ADR-0001`
- **Status:** `Proposed`
- **Date:** `2026-12-23`
- **Related Issues:** `#1053, #1033, #1035, #1038`
- **Affected Domains:** `factorycontrol, factory controller`
- **Supersedes:** `None`
- **Superseded By:** `None`
- **Invariants:** `INV-0001-01, INV-0001-02, INV-0001-03, INV-0001-04, INV-0001-05, INV-0001-06`

## 1. Context & Decision

On December 23 four issues received the same two-bounce escalation. Two PRs listed all the siblings in their descriptions. The research reconstructed one rejected head on each of two PRs. The operator needs to distinguish a verified rejection, an observed absence and incomplete evidence. Use a pure, versioned decision function shared by contract fixtures between the offline dashboard and live controller. Give each decision an issue, PR, head, epoch, evidence set and explicit retry policy. [Incident and research](https://github.com/KameronKales/planfi-cli/issues/1053#issuecomment-7988783423)

## 2. Alternatives Considered (Including No Change)

| Option | Benefit | Cost | Decision |
| --- | --- | --- | --- |
| Option A: No Change | Existing operator workflow | Old rejections can page the operator again immediately after a retry | Reject |
| Option B: Extend Existing Primitive | Extend factory snapshots, failure briefs and capability diagnostics with typed evidence and a pure evaluator | Both repositories must pin and replay the same fixtures | Propose |
| Option C: Controller-only threshold adjustment | Small deployment change | Cannot reproduce attribution offline or distinguish missing evidence from an empty history | Reject |

## 3. Reuse & Canonical Ownership Analysis

At `b2326eb9`, `internal/factorycontrol` owns snapshot evaluation. `cmd/factory-control` owns offline CLI and read-only GitHub access. Reuse the existing issue linkage, failure-brief redaction and capability dependency primitives where they satisfy the evidence contract. The companion `KameronKales/home-assistant-k3s/factory` owns authenticated event collection, reviewer assignments, durable attempt and decision records, dispatch and idempotent reconciliation. Publish shared input/expected-output fixtures from planfi-cli and pin their revision in the controller. [Domain map](../architecture-map.md)

## 4. Downstream Use Cases

A maintainer can replay the same incident before and after a controller restart. An independent adjudicator can identify which evidence and head a decision concerns. A dashboard can distinguish a P0 queue with no eligible work from a GitHub-only view missing in-flight job data. All three consume the same decision contract.

## 5. Compatibility & Migration Impact

Keep existing `plan` and `brief` fixture inputs, including explicit `linked_issues`. The new evaluator treats missing draft, identity, pagination, epoch or controller facts as unknown where relevant. A fallback key cannot substitute for an upstream review ID. Ship portable JSON and compare parsed records across Linux, macOS and Windows. The companion appends versioned events and preserves old history. Fence dispatch on rollback if the previous reader cannot enforce the recorded watermarks. Household ops v1, Go planning signatures, receipts and store formats are outside this developer tool.

## 6. Security & Trust Boundaries

GitHub supplies authenticated actor, repository, review and check identities. The controller supplies authorized human identities, request assignments, evidence and execution receipts. An authenticated, affirmative retry scoped to one target can advance its epoch once. An assigned independent reviewer can adjudicate only that assignment and head. Redacted provenance is display data. Existing merge, CI, conformance, architecture and human gates continue to apply. This tool requires no household store, MCP write grant, provider credentials or private cluster configuration. [Trust boundaries](../architecture-map.md)

## 7. Explicit Invariants

These are proposed obligations for independent review. The test names identify required builder evidence.

| ID | Statement | Enforcement today | Proposed verification |
| --- | --- | --- | --- |
| INV-0001-01 | A review route requires verified PR ownership, source ID, trusted actor, full commit and complete relevant observations. Missing data cannot prove zero. | review | `TestEscalationEvidence` |
| INV-0001-02 | Replaying one authenticated decision advances only its addressed epoch once. An adjudication matches the registry assignment, head, epoch and evidence. | review | `TestEscalationAuthority` |
| INV-0001-03 | One failed CI attempt consumes one budget unit across ticks and restarts. Review bounces count distinct rejected heads. CI and review evidence for one remediation attempt consume at most one retry. | review | `TestEscalationBudget` |
| INV-0001-04 | Confirmed P0 deadlock requires complete dependency, eligibility and controller job observations for the evaluated snapshot. | review | `TestEscalationP0` |
| INV-0001-05 | A genuine standalone control record preserves the spec digest. A change to a requirement in a PRD containing marker examples changes it. | review | `TestEscalationSpecDigest` |
| INV-0001-06 | Both consumers reproduce the pinned fixture outputs, including custom budgets and uncertainty. An escalation decision never authorizes merge. | review | `TestEscalationContractV1` in each repository |

## 8. Rejected Alternatives

The incident records show renewed holds within seconds of the operator's decision. Counting references in PR prose and tuning thresholds leave the same historical evidence available on every reconciliation. A separate controller-only policy also prevents the operator from comparing a replay with a dispatch on identical inputs.

## 9. Reconsideration Triggers

Reopen review on a fixture mismatch between repositories, a duplicate dispatch for a consumed attempt, a gate decision from incomplete observations, a change in GitHub identity or controller assignment semantics, or a schema version the installed reader cannot interpret. The planfi-cli owner maintains evaluator compatibility. The companion owner pauses affected live dispatch, preserves evidence and provides the replay.
