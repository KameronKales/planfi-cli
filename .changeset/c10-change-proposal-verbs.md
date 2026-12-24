---
"planfi-cli": minor
---

Extend C6 `ChangeProposal` governance from 16 to 22 canonical C0 target verbs by adding `save-household-goal`, `archive-household-goal`, `save-life-event`, `archive-life-event`, `save-baseline-plan`, and `archive-baseline-plan` across `planning`, `internal/storage` integrity verification, Draft 2020-12 governance JSON Schemas, and TypeScript/Python SDK codegen (`#978`).

Calculation impact: None for existing forecasts, budget projections, or C1–C5 `ChangeProposal` batches. `StageChangeProposal`, `PreviewChangeProposal`, `CommitChangeProposal`, and `RejectChangeProposal` now support dry-run overlay diffing, strict payload and target-ref validation, atomic commit with `proposalId`/`sourceDocId`/`actorEntityId` provenance, and full rollback on stale `expectedRevision` or `HouseholdGoal` dependency-cycle violations across `household-goal`, `household-life-event`, and `baseline-plan`.
