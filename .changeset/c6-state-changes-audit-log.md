---
"planfi-cli": minor
---

Wire C6 governance domains (`changeProposals`, `decisionRecords`, `exceptionStates`) into `planning.HouseholdState` (hashing current collections `changeproposal`, `decisionrecord`, and `exceptionstate` exclusively without scanning `*_rev`) and `planning.HouseholdChanges` (preserving authentic pre-C6 state-token backward compatibility with zero false diffs when C6 collections are empty), expand `planning.AuditLog` to 17 sorted `coveredDomains` (`change-proposal` `[id]`, `decision-record` `[id]`, `exception-state` `[fingerprint]`, metadata-only and fail-closed on unsupported future `schemaVersion`), and add an optional conjunctive `proposalId` filter to `AuditLogRequest` and the Draft 2020-12 `audit-log` schema while keeping empty-filter pagination cursors backward-compatible (slice of capability `#777`, `#902`).

Calculation impact: None. All financial formulas, projections, tax calculations, and historical replays are unchanged; only the deterministic `HouseholdState` digest adds the three C6 current-state domain digests (with pre-C6 token compatibility in `HouseholdChanges`) and the static `audit-log` `coveredDomains` registry expands from 14 to 17 sorted domains.
