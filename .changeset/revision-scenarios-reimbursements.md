---
"planfi-cli": minor
---

Breaking (pre-`v1.0.0` API consistency): migrate Scenarios, Budget Cash, `HouseholdState.ScenarioRevisions`, `SavedBacktestRequest`/`Result`, `SavedSpendingPathsRequest`/`Result`, `saved-forecast-receipt` `expectedRevisions`, and Reimbursement Claim public `revision` fields and `Household` scenario methods (`EditScenario`, `ForkScenario`, `ArchiveScenario`) from `int64` to `planning.Revision` (canonical JSON string wire tokens with pre-`v1.0.0` non-negative integer request decoding and zero SQL migration for persisted `@reimbursement/<id>` rows).

Calculation impact: None. Zero financial calculation formulas, tax brackets, RMD tables, withdrawal rules, rounding rules, or market history series change. All migrated operations preserve identical numerical amounts, dates, and balances; only concurrency revision tokens move from JSON integers to canonical JSON strings with legacy integer request compatibility. All decision conformance cases and peer benchmarks pass unchanged.
