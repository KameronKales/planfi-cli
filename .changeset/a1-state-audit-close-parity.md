---
"planfi-cli": minor
---

Wire A1 data-source collections (`dataSources` from `v1/datasource`, `syncCoverages` from `v1/synccoverage`, and `sourceRecords` from `v1/sourcerecord`—current rows only, never scanning `v1/*rev`) into `planning.HouseholdState` and `planning.HouseholdChanges` (preserving backward compatibility for authentic pre-A1 C7 state tokens via `preA1OverallDigest` with zero false diffs when A1 domains are empty while failing safe on tampered digests), expand `planning.AuditLog` from 18 to 21 canonically sorted `coveredDomains` (`data-source`, `source-record`, `sync-coverage`, each with `keyPartNames: ["id"]`, `targetVersion: 1`, metadata-only and fail-closed on future `schemaVersion > 1`), and verify C7 `MonthlyClose` drift isolation (Financial Case 5) so A1 metadata writes never flip `changedSinceClose` on already-closed months while backdated bank postings still trigger drift (slice of capability `#928`, `#954`).

Calculation impact: None. All financial formulas, balance sheet computations, net worth bridge attributions, monthly close drift domains (21 canonical financial domains), projections, tax calculations, and historical replays are unchanged; only `HouseholdState` adds the three A1 current-state digests (with pre-A1 token compatibility in `HouseholdChanges`) and `audit-log` expands `coveredDomains` from 18 to 21 sorted domains.
