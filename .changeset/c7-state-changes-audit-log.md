---
"planfi-cli": minor
---

Wire C7 `MonthlyCloses` (`v1/monthlyclose` current rows only, never scanning `v1/monthlycloserev`) into `planning.HouseholdState` and `planning.HouseholdChanges` (preserving backward compatibility for pre-C7/C6 state tokens via `preC7OverallDigest` with zero false diffs when `MonthlyCloses` is empty and emitting `changedDomains: ["monthlyCloses"]` once closed), and expand `planning.AuditLog` to 18 canonically sorted `coveredDomains` by registering `monthly-close` (`keyPartNames: ["month"]`, metadata-only, fail-closed on unsupported future `schemaVersion`) (slice of capability `#778`, `#925`).

Calculation impact: None. All financial formulas, balance sheet computations, net worth bridge attributions, projections, tax calculations, and historical replays are unchanged; only the deterministic `HouseholdState` digest adds `monthlyCloses` (with pre-C7 token compatibility in `HouseholdChanges`) and the static `audit-log` `coveredDomains` registry expands from 17 to 18 sorted domains.
