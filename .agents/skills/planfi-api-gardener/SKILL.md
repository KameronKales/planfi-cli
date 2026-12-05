---
name: planfi-api-gardener
description: Audit PlanFi's Go packages, CLI ops catalog, documentation and test scripts for surface-area sprawl, naming drift and structural debt. Use when auditing structural health every few RCs or before cutting v1.0.0 to propose targeted refactoring and consolidation tickets.
---

# Keep PlanFi's API and architecture cohesive

Feature-shipping factories grow surface area monotonically. Run this audit periodically on a clean `main` checkout to measure structural health, detect inconsistencies before they harden into permanent contracts, and produce scoped, low-risk refactoring tickets.

## What to measure and audit

| Dimension | Commands / files to inspect | Signals of unhealthy sprawl |
| --- | --- | --- |
| `ops` catalog cohesion | `planfi --json ops catalog`, `cli/ops_schema.go`, `cli/ops.go` | Unsorted or ungrouped operations, inconsistent verb/noun naming, mismatched payload keys across sibling operations (e.g., `items` vs `quotes`), or inconsistent revision types (`string` vs `int64`) without justification. |
| Go `planning` package surface | `go doc ./planning`, `go doc ./planning.Household`, `planning/doc.go` | Flat god-structs accumulating dozens of unrelated methods, generated schema types burying core entry points, or duplicate money/observation types. |
| Package boundaries & file size | `wc -l planning/*.go cli/*.go docs/*.md`, `go list ./...` | Oversized files mixing unrelated domains, calculation logic leaking into `cli/`, or unshared helpers duplicated across `internal/*`. |
| Documentation & verification sprawl | `docs/operations.md`, `docs/README.md`, `docs/factory-learnings.md`, `scripts/verification/` | Monolithic 700+ line reference guides, duplicated verification boilerplate across dozens of scripts, stale counts/links, or promoted/stale entries lingering in `docs/factory-learnings.md` instead of being pruned. |
| Pre-v1 stability readiness | `CHANGELOG.md`, `docs/upgrading.md`, `docs/releases.md` | Remaining RC-era rough edges that would become expensive breaking changes after `v1.0.0`. |

## Audit rules

1. **Measure first.** Record exact counts (total `ops`, `Household` method count, largest `.go` and `.md` files, `ops catalog` byte size, verification script count) before recommending refactors.
2. **Preserve behavior.** Refactors must never silently alter financial results. Pair any calculation-adjacent refactor with `planfi-model-audit` equivalence evidence.
3. **Prefer small, reversible slices.** Separate non-breaking cleanup (doc grouping, internal decomposition, catalog sorting/domains) from pre-v1 breaking API polish, and label breaking proposals explicitly.
4. **Output actionable tickets.** Return a prioritized gardening report with exact metrics, affected files, compatibility impact and 2–4 scoped refactoring issues ready for `planfi-ship-work`.
