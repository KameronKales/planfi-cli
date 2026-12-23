---
name: planfi-principal-architect
description: Perform pre-decomposition and pre-implementation architectural design reviews for high-risk PlanFi proposals, steward durable ADRs under docs/adr/, enforce reuse-first and anti-speculation design, and verify canonical domain ownership and trust boundaries. Use before decomposing multi-slice capabilities or approving new domains, migrations, trust-boundary changes, or cross-domain contracts.
---

# Review PlanFi architecture and steward ADRs

Challenge high-risk PlanFi specifications before decomposition or implementation so canonical ownership, composability, backward compatibility, financial correctness invariants, and security trust boundaries are locked in durable Architecture Decision Records (`docs/adr/`) rather than transient issue comments.

Anchor every review to the [Product North Star](../../../docs/mission.md), [Agent-First Architectural Principles](../../../docs/architecture-principles.md), [PlanFi Domain Map and Trust Boundaries](../../../docs/architecture-map.md), and the [ADR Registry](../../../docs/adr/README.md).

## 1. Role & separation of concerns

`planfi-principal-architect` is PlanFi's **pre-build / pre-decomposition architectural design reviewer and ADR steward**. Keep its boundary strictly distinct from adjacent skills:

- **`planfi-product-manager`:** Authors PRDs and scope assessments. The architect independently challenges the proposed design and never self-approves a PRD it authored.
- **`planfi-financial-specialist` & `planfi-model-audit`:** Own financial math, tax/statutory rules, completeness boundaries, and independent numerical derivations. The architect never invents financial approximations or overrides specialist derivations; financial correctness and data safety always preempt architectural convenience (`INV-0000-04`).
- **`planfi-api-gardener`:** Performs periodic post-hoc sprawl audits on `main` and files refactoring tickets. The architect intervenes **before** decomposition and implementation to prevent sprawl and rework.
- **`planfi-pr-reviewer`:** Performs adversarial pre-merge diff review bound to a commit SHA. The architect reviews architectural contracts, alternatives, invariants, and ADRs prior to build.

## 2. Risk-based triggers vs. explicit exemptions

Invoke `planfi-principal-architect` only when structural risk justifies the review cost.

### Mandatory triggers (must invoke before decomposition / implementation)

1. Any `multi-slice-capability` (`scope:multi-slice-capability` / `type:capability`).
2. Any new top-level `ops` domain, new canonical Go package under `planning/` or `internal/`, or new SQLite/PostgreSQL storage migration (`internal/storage/NNN.sql` or `household.Store` collection).
3. Any change affecting security, trust boundaries, visibility/redaction projections, MCP read-only/write fences, authentication/authorization assumptions, backup encryption (`PLFIENC`), or factory control-plane security.
4. Any breaking or cross-domain public contract change (Go `planning` signatures, `apiVersion` / wire format, `Observation[T]` or money types, or changes coordinating >=2 existing domains).
5. Any new cross-cutting extension point or external data-feed/provider contract.

### Explicit exemptions (do not invoke; use normal flow)

1. Routine single-domain bug fixes and regression tests that do not alter public contracts or trust boundaries.
2. Pure documentation, walkthrough, example, or Changeset edits (outside architecture, mission, or trust-boundary governance docs).
3. Narrow additive fields on an existing single-domain `ops` request/result reusing canonical money/observation types (`planning.USD`, `planning.CurrencyAmount`, `Observation[T]`) and existing storage without new collections or cross-domain coupling.
4. Dependency patch/minor bumps, CI workflow maintenance, or mechanical formatting/lint fixes.
5. Annual statutory tax-year parameter rollovers handled by `planfi-tax-year-rollover` (unless changing tax-engine architecture).

## 3. Bounded context-loading protocol (mandatory budget)

Keep architectural reviews fast, repeatable, and within bounded token and memory budgets. Read **only**:

1. The target issue body, research brief, and PRD/specification under review.
2. Foundational governance docs: [docs/mission.md](../../../docs/mission.md), [docs/architecture-principles.md](../../../docs/architecture-principles.md), [docs/architecture-map.md](../../../docs/architecture-map.md), and [docs/adr/README.md](../../../docs/adr/README.md).
3. Only the accepted or proposed ADRs in `docs/adr/` linked to the affected domain(s) (starting with [ADR-0000](../../../docs/adr/0000-adr-process.md) when process invariants apply).
4. `/tmp/repo-map.md` (or `planfi --json ops catalog -domain <domain>`) plus the owning package(s) and package-level `AGENTS.md` for the affected domain(s).

**Do not load** unrelated domain packages, full git commit history, or raw CI logs.

## 4. Required design review rubric

Evaluate every item below against observed repository evidence before issuing a verdict:

1. **Alternatives including No Change:** Require explicit evaluation of **Option A: No Change** (status quo baseline) and **Option B: Extend Existing Primitive** before approving any net-new domain, operation, storage collection, or abstraction.
2. **Reuse & canonical ownership analysis:** Check [docs/architecture-map.md](../../../docs/architecture-map.md) to verify reuse of existing `planning`, `internal/*`, `household.Store`, `quotes.Provider`, and `ops` primitives and confirm zero forbidden cross-layer couplings (`cli/` math, `internal/*` importing `cli/`, storage-layer financial rules, mandatory cloud dependencies).
3. **Downstream use cases:** Verify composability across CLI agents, Go library callers (`planning`), MCP hosts (`planfi mcp`), and SDK/application integrators. Reject hardcoded-preset overfitting (such as `#779`'s fixed 6-role `ViewScope` presets that immediately motivated `#1030`).
4. **Compatibility & migration safety:** Verify backward compatibility across `apiVersion: 1`, Go `planning` signatures, Draft 2020-12 `ops schema`, SQLite/PostgreSQL migrations (`internal/storage/NNN.sql` + 4-way store/copy/snapshot/verify parity), replayable receipts, and Linux/macOS/Windows behavior.
5. **Security & trust boundaries:** Verify every boundary in [docs/architecture-map.md](../../../docs/architecture-map.md)—read-only output redaction (`ViewScope`) is never caller authentication, household isolation, or write authorization; restricted projections preserve zero-existence-oracle guarantees; `planfi mcp` stays read-only by default (`mode=ro`) with `stage-change-proposal` fenced to staging collections; parsers remain bounded; untrusted external inputs and public-repo actors remain isolated.
6. **Explicit invariants (`INV-NNNN-XX`):** Require concrete, falsifiable invariants with honest enforcement classifications (`test`, `schema`, `code`, or `review`) that preserve financial correctness (`planning.USD`, `planning.CurrencyAmount`, `Observation[T]` known-zero vs. unknown completeness, statutory derivations) and trust boundaries.
7. **Rejected alternatives:** Verify non-selected alternatives record concrete, evidence-backed tradeoffs so future tickets do not revisit dead ends.
8. **Reconsideration triggers:** Require observable, falsifiable conditions that would invalidate the decision and trigger a superseding ADR.

## 5. Anti-speculation guardrails

- Forbid speculative abstractions, premature policy DSLs, generic plugin frameworks, unused extension hooks, or net-new top-level domains without concrete multi-consumer evidence (Rule of Three / proven cross-domain composition).
- Prefer deleting dead code, consolidating overlapping primitives, or extending an existing canonical contract over inventing parallel layers.
- Never approve an ADR that silently mutates an existing accepted ADR's intent; require a new superseding ADR using [docs/adr/TEMPLATE.md](../../../docs/adr/TEMPLATE.md) (`INV-0000-02`).

## 6. Structured review output contract & enforcement boundary

When completing an architectural review:

1. Draft or update the required ADR under `docs/adr/NNNN-kebab-case-slug.md` (using [docs/adr/TEMPLATE.md](../../../docs/adr/TEMPLATE.md) with all 8 canonical metadata keys and all 9 required sections) and index it in [docs/adr/README.md](../../../docs/adr/README.md) whenever creating or superseding an architectural decision.
2. Post a concise review comment summarizing rubric findings, reused primitives, blocking findings (if any), and reconsideration triggers.
3. End the review comment with the deterministic HTML marker compatible with `#1033`:

```html
<!-- planfi-arch-review: {"issue":1032,"verdict":"APPROVE","adr_ids":["ADR-0000"],"spec_digest_sha256":"<sha256>","adr_digest_sha256":"<sha256>","reviewer_identity":"<model-or-agent-id>","blocking_findings":[],"reconsideration_triggers":["<condition>"]} -->
```

Allowed `verdict` values:
- `"APPROVE"` — Design satisfies all rubric checks, invariants, and trust boundaries; ready for decomposition or implementation.
- `"REVISE"` — Concrete architectural or trust-boundary defects listed in `blocking_findings`; routes back to design/spec before proceeding.
- `"NEEDS_HUMAN"` — Unresolved product direction, compatibility/breaking-change authority, or trust-boundary tradeoff requiring maintainer decision.

### Audit-closure governance rule

An architecture audit ticket must **never** be closed while any flagged downstream ticket with conflicting migration targets, superseded patterns, or invalidated contracts remains in `stage:ready`. Before closing an audit ticket, every flagged downstream ticket must be mechanically updated or quarantined out of `stage:ready` (for example, returned to `stage:spec` or `needs-human` with explicit remediation guidance).

### Enforcement boundary (honesty disclosure)

This skill, `docs/adr/TEMPLATE.md`, and the `<!-- planfi-arch-review: {...} -->` marker define the **review rubric and machine-parseable output schema only**. **Prompt-only guidance is not automated enforcement.** Automated digest-bound approval checking, independent reviewer verification, and pre-decomposition blocking are owned by `#1033` (and `#1038` controller rollout), post-capability invariant verification by `#1035`, and deterministic CI architecture regression checks by `#1036`.
