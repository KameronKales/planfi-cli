# Factory Learnings Ledger

Curated, size-capped ledger of recurring PlanFi engineering traps discovered by incidents and independent PR reviews.

## Rules
- **Hard cap:** Keep active entries ≤ 30 items and total file length ≤ 150 lines.
- **Required fields:** `Date` (`YYYY-MM-DD`), `Area` (`cli`, `planning`, `storage`, `invest`, `ci`, `packaging`), `Trigger / Symptom` (1 line), `Rule / Fix` (1 line), and `Promotion Status` (`active` or `promoted:<test-or-lint-path>`).
- **Promotion & pruning:** Once a learning is enforced by a Go test, linter, or automated PR-gate check, update its status to `promoted:<path>` and prune it during `planfi-api-gardener` passes so active context stays minimal.

## Active Entries

| Date | Area | Trigger / Symptom | Rule / Fix | Promotion Status |
| --- | --- | --- | --- | --- |
| 2026-12-05 | ci | Windows CI fails on hardcoded `/` path separators or UTF-8 BOM/CRLF mismatches | Use `filepath.Join` in Go, UTF-8 without BOM, and avoid POSIX-only shell assumptions in cross-platform checks | active |
| 2026-12-05 | invest | Conformance case fails after a refactor and an agent edits expected numbers to make CI green | Never mutate conformance expected numbers without an independent `planfi-model-audit` derivation | active |
| 2026-12-11 | planning | Saved loan `originalTermMonths` or `pmi.months` used directly as remaining term after `asOf` balance reduction | Always subtract elapsed months between loan origination date and `asOf` when deriving remaining loan/PMI term from saved defaults | active |
| 2026-12-23 | ci | Architecture audit ticket closed while flagged downstream `stage:ready` tickets still target occupied migrations or superseded patterns (`#1011`/`#984` `022.sql`, `#1012` `preC11OverallDigest`) | Never close an architecture audit ticket until every flagged downstream ticket has been mechanically updated or quarantined out of `stage:ready` (e.g., returned to `stage:spec` or `needs-human`) | active |
| 2026-12-23 | ci | Malformed `.changeset/*.md` frontmatter (`bump: minor` instead of `"planfi-cli": minor` in `b027c94`) passed PR CI and broke `main` `Changesets` workflow (`#1080`/`#1081`) | Validate every `.changeset/*.md` YAML frontmatter against `package.json` workspace package name and `major`, `minor`, or `patch` bump in PR CI and `check-pr-review-gate.py` | promoted:scripts/check-calculation-note.py |
| 2026-12-26 | ci | Reconciled missing-summary hard exits (`k8s-reconcile`, exit 1) broke `no_progress` streak accounting and allowed 16+ consecutive unproductive retries (`#1131`/`#1016`) | Map reconciled missing-summary failures to `implementation_defect`/`hard_exit_missing_summary` under stable `(repository, target_key, stage)` identity so they consume unproductive retry budget and never reset streaks | active |
| 2026-12-26 | ci | Budget-exempt failures (`infra_transient`, `quota_429`) or exempt/consuming interleaves can loop indefinitely when only budget-consuming attempts are capped (`#1131`) | Enforce validated `max_consecutive_exempt_attempts` and `max_total_exempt_attempts_per_epoch` (resetting per-epoch totals only on success or epoch advance) with capped exponential backoff and default `hold_until_signal` | active |
| 2026-12-26 | ci | Execution failure incidents initialized blocker `status: "resolved"` while the underlying work item stayed actively failing or looping (`#1131`/`#1016`) | Derive `WorkItemBlockerStatus` from current work-item state and never emit `status: "resolved"` while an item is `failing_retrying`, `held_exempt_exhausted`, `escalated_needs_human`, or `quarantined` | active |
| 2026-12-26 | ci | Byte-sliced UTF-8 tails or sanitizer faults dropped telemetry or risked exposing raw worker secrets in stored diagnostic logs and alerts (`#1131`) | Sanitize diagnostics via UTF-8-safe exact-value `KnownSecrets` (raw/URL/base64) + regex redaction and fail closed (`content: ""`, `missing_reasons: ["sanitizer_failed_closed"]`) on any error or panic | active |
