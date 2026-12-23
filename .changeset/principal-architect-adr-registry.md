---
"planfi-cli": patch
---

Add the offline-embedded `docs/architecture-map.md` guide (`planfi guide architecture-map` / `planfi --json guide architecture-map`) consolidating PlanFi's package layering, 16-domain canonical ownership map, and five code-verified trust boundaries; add the Git-tracked `docs/adr/` registry (`README.md`, `TEMPLATE.md`, and accepted seed `0000-adr-process.md` / `ADR-0000` with `INV-0000-01`..`INV-0000-04`, intentionally non-embedded in the CLI binary and distributed in release archives); and add the `planfi-principal-architect` skill with risk-based triggers, explicit exemptions, bounded context-loading rules, and deterministic `planfi-arch-review` output schema. Zero breaking public contract, storage, or financial calculation changes.
