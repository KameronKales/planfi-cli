# Factory Learnings Ledger

Curated, size-capped ledger of recurring PlanFi engineering traps discovered by incidents and independent PR reviews.

## Rules
- **Hard cap:** Keep active entries ≤ 30 items and total file length ≤ 150 lines.
- **Required fields:** `Date` (`YYYY-MM-DD`), `Area` (`cli`, `planning`, `storage`, `invest`, `ci`, `packaging`), `Trigger / Symptom` (1 line), `Rule / Fix` (1 line), and `Promotion Status` (`active` or `promoted:<test-or-lint-path>`).
- **Promotion & pruning:** Once a learning is enforced by a Go test, linter, or automated PR-gate check, update its status to `promoted:<path>` and prune it during `planfi-api-gardener` passes so active context stays minimal.

## Active Entries

| Date | Area | Trigger / Symptom | Rule / Fix | Promotion Status |
| --- | --- | --- | --- | --- |
| 2026-12-05 | packaging | New distributable source, doc, skill, or fixture breaks release tarball verification | Register every new distributable file in `release-files.txt` and run the `--check-sources` gate from `docs/releases.md` | promoted:scripts/package-release.py |
| 2026-12-05 | storage | SQLite-free build pulls in `modernc.org/sqlite` transitively | Guard SQLite-only code with `!planfi_nosqlite` and verify with `go test -tags planfi_nosqlite` | promoted:cli/sqlite_disabled_test.go |
| 2026-12-05 | cli | `-compact` JSON Schema emits dangling `$ref` URNs after adding or editing an operation | Run `TestOperationContracts`, `TestCompactOperationSchema`, and `TestCompactSchemaReferenceTargets` together | promoted:cli/ops_schema_test.go |
| 2026-12-05 | ci | Windows CI fails on hardcoded `/` path separators or UTF-8 BOM/CRLF mismatches | Use `filepath.Join` in Go, UTF-8 without BOM, and avoid POSIX-only shell assumptions in cross-platform checks | active |
| 2026-12-05 | invest | Conformance case fails after a refactor and an agent edits expected numbers to make CI green | Never mutate conformance expected numbers without an independent `planfi-model-audit` derivation | active |
| 2026-12-05 | cli | Python `json.loads` float decoding rejects `0.1` against `multipleOf: 1e-6` or rounds `0.25000000000000001` to `0.25` | Parse schema/sample JSON numbers with `Decimal` and validate `multipleOf` with exact `Fraction` arithmetic | promoted:scripts/test-rc-evidence.py |
| 2026-12-11 | planning | Saved loan `originalTermMonths` or `pmi.months` used directly as remaining term after `asOf` balance reduction | Always subtract elapsed months between loan origination date and `asOf` when deriving remaining loan/PMI term from saved defaults | active |
