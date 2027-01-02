# PlanFi Architecture Decision Records (ADR) Registry

`docs/adr/` is PlanFi's local-first, Git-tracked architectural memory. Each Architecture Decision Record captures a high-impact design decision, evaluated alternatives (always including **No Change** and extending an existing primitive), canonical domain ownership, downstream consumer impact, compatibility and trust-boundary analysis, testable invariants (`INV-NNNN-XX`), and explicit reconsideration triggers.

## Offline Distribution Policy (Intentionally Non-Embedded)

`docs/guides.go` embeds only top-level `docs/*.md` and `docs/walkthroughs/*.md` via `//go:embed *.md walkthroughs/*.md`. Files under `docs/adr/` are **intentionally not embedded** into the `planfi` binary so accumulating historical ADRs never bloat `planfi guide` output or binary size. Instead, every file in `docs/adr/` is registered in `release-files.txt` and distributed in official source and binary release archives by `scripts/package-release.py`.

For the concise, binary-embedded domain ownership and trust-boundary reference, see [PlanFi Domain Map and Trust Boundaries](../architecture-map.md) (`planfi guide architecture-map`).

## Naming, Numbering & Lifecycle

- **Filename format:** `NNNN-kebab-case-slug.md` (zero-padded 4-digit sequential number matching `ADR-NNNN`, e.g., `0000-adr-process.md`).
- **Template:** Copy [TEMPLATE.md](TEMPLATE.md) verbatim. Every ADR must include all 8 canonical metadata keys in order and all 9 numbered sections.
- **Lifecycle statuses:**
  - `Proposed` — Drafted during specification or architectural review; not yet approved for implementation.
  - `Accepted` — Approved architectural decision actively governing affected domains and invariants.
  - `Rejected` — Evaluated and declined; preserved in Git so future proposals do not repeat rejected dead ends.
  - `Superseded by ADR-NNNN` — Replaced by a newer accepted ADR.
  - `Deprecated` — Retired because the underlying subsystem or assumption no longer applies.
- **Immutability rule:** Accepted ADRs are **never** silently rewritten to change architectural intent or remove invariants. Material changes must be recorded in a new ADR that populates `Supersedes: ADR-XXXX`, updates the prior ADR's `Status` to `Superseded by ADR-YYYY` and `Superseded By: ADR-YYYY`, and updates the Registry Index below.

## Registry Index

| ADR-ID | Title | Status | Affected Domains | Supersedes | File |
| --- | --- | --- | --- | --- | --- |
| `ADR-0000` | Adopt Durable Architecture Decision Records and Principal Architect Review | `Accepted` | `docs`, `agent-skills`, `governance` | `None` | [0000-adr-process.md](0000-adr-process.md) |
| `ADR-0002` | Generated Zero-Dependency Typed Go SDK Client (`sdk/go`) and HTTP Operations Gateway Contract | `Proposed` | `cli`, `sdk`, `docs` | `None` | [0002-go-sdk-wire-client.md](0002-go-sdk-wire-client.md) |
| `ADR-0006` | Capture and recover one household state in a family continuity bundle | `Proposed` | `packets`, `documents`, `household storage`, `cli` | `None` | [0006-family-continuity-bundle.md](0006-family-continuity-bundle.md) |
| `ADR-0007` | Standing Authorization Cooperative Write Fence, Autonomous Close Policy, and Immutable Close Restatements | `Proposed` | `governance`, `close`, `storage`, `mcp`, `cli`, `sdk`, `docs` | `None` | [0007-standing-authorization-and-autonomous-close.md](0007-standing-authorization-and-autonomous-close.md) |
| `ADR-0008` | Composable Household Visibility Policies and Trusted Data Projections | `Proposed` | `packets`, `documents`, `mcp`, `planning (view_scope)` | `None` | [0008-composable-household-visibility-policies.md](0008-composable-household-visibility-policies.md) |
| `ADR-0009` | Read-Only Generic Effect-Driven Cross-Domain Strategy Composition | `Proposed` | `scenarios`, `goals`, `mandate`, `tax`, `budget`, `brokerage`, `loans`, `forecast` | `None` | [0009-cross-domain-strategy-composition.md](0009-cross-domain-strategy-composition.md) |
| `ADR-0010` | Versioned U.S. State Income Tax Engine (`internal/statetax`) and Opt-In Roth Conversion Integration | `Accepted` | `forecast`, `planning`, `cli`, `sdk`, `docs` | `None` | [0010-versioned-state-income-tax-engine.md](0010-versioned-state-income-tax-engine.md) |
| `ADR-0011` | External Financial Action Coordination, Scoped Drift Invalidation, and Verified Execution Lifecycle | `Proposed` | `governance`, `storage`, `mcp`, `cli`, `sdk`, `docs` | `None` | [0011-external-financial-action-coordination.md](0011-external-financial-action-coordination.md) |

## Cross-References

- **Templates & Seed Decision:** [ADR Template](TEMPLATE.md) · [ADR-0000: ADR Process](0000-adr-process.md)
- **Foundational Guides:** [PlanFi Domain Map and Trust Boundaries](../architecture-map.md) · [Agent-First Architectural Principles](../architecture-principles.md) · [Product North Star](../mission.md)
