---
"planfi-cli": minor
---

Add public Go package `planning/continuity` implementing single-commit encrypted `FamilyContinuityBundle/v1` export (`Export`), typed `BundleReceipt/v1` receipts, sanitized 9-code wire errors, deterministic `continuity.html`/`spouse.html` rendering via `internal/packethtml`, zero-open `reference_only` local PDF indexing, and symlink/reparse-safe opt-in PDF embedding (`#1186`, slice of `#804`; command-line / embeddable Go library unlock only).

Calculation impact: None (0-cent replay delta; captures one committed household state without altering financial formulas, packet calculations, or source databases).
