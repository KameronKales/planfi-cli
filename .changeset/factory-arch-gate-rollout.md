---
"planfi-cli": patch
---

Add a reusable, policy-driven, strictly read-only architecture-gate rollout auditor (`internal/factorycontrol/rollout.go` and `cmd/factory-control rollout-audit`) and an embedded deployment-agnostic rollout guide (`docs/factory-rollout.md`, accessible offline via `planfi guide factory-rollout`):

- Add `DiscoverHighestStorageMigration`, `ResolveMigrationTarget` (`<!-- planfi-migration-target: {"file":"NNN.sql"} -->` with fail-closed `OWNER|MEMBER|COLLABORATOR` comment override semantics reusing `#1033`'s strict trust helper), `AuditArchitectureGateRollout` (schema `factory-rollout-audit/v1`), and `FormatRolloutAuditMarkdown` (LF-only UTF-8 with zero raw comment bodies and escaped external strings).
- Keep all rollout policy data externalized in `RolloutPolicy` (`--policy`, `--self-issue`, `--phase0-prereqs`, `--phase2-prereqs`, `--checklist-doc`, `--controller-flags-deployed`, `--shadow-soak-verified`), separating declared blocking conflicts from advisory prose heuristics and enforcing `--fail-on-conflicts` exit code `2` strictly on `BlockingConflictsCount > 0`.
- Populate additive `Issue.Author` and `Issue.AuthorAssociation` (`omitempty`) fields in `internal/factorycontrol/model.go` and `github.go` to surface unenrolled open issues safely without auto-dispatching unlabeled tickets.
- Add generic embedded guide `docs/factory-rollout.md` (indexed in `docs/README.md`, listed in `release-files.txt`, and guarded against private deployment topology leakage in `docs/guides_test.go`).

Calculation impact: None. Zero files under `planning/`, `internal/invest/`, `internal/budget/`, `internal/specialist/`, `internal/storage/`, or `cli/` are modified, and `cmd/planfi` has zero runtime dependencies on `internal/factorycontrol`.
