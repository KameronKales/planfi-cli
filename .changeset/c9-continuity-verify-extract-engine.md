---
"planfi-cli": minor
---

Add `planning/continuity.Verify` and `planning/continuity.Extract` for offline `FamilyContinuityBundle/v1` authentication, bounded restricted USTAR and manifest validation, disposable-store portable restore verification, SQLite-vs-snapshot logical parity checking (including privately upgraded legacy SQLite copies), private atomic no-replace directory publication, and full 2x2 SQLite/`planfi_nosqlite` build-tag matrix and Financial Specialist exact-cent parity tests (`#1187`, slice of `#804`).

Calculation impact: None (0-cent replay delta; verifies and recovers committed household snapshots and C8 packets without modifying financial formulas or source databases).
