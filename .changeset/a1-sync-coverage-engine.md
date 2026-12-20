---
"planfi-cli": minor
---

Implement A1 `SyncCoverage` coalesced window watermark ledger (`RecordSyncCoverage` and reusable transactional helper `recordSyncCoverageTx`) and 8-state `AssessSourceCoverage` freshness, gap, multi-source rollup, and read-only unbound target engine in `planning/sync_coverage.go`, with comprehensive unit and `-race` tests in `planning/sync_coverage_test.go` covering Financial Cases 2A and 2B, monotonic failure preservation, `allowBackfill`, all 6 stored and 8 evaluated statuses, paused source overlays, pending `SourceRecord` summaries, and all 8 canonical unbound target kinds (`#955`, Wave 3 slice of `#928`).

Calculation impact: None. This slice adds additive C0 `SyncCoverage` persistence and read-only coverage/freshness evaluation in package `planning` without altering any existing financial formula, tax/RMD rule, storage schema, or CLI operation.
