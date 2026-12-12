---
"planfi-cli": minor
---

Add incremental multi-domain delta polling via `(*Household).StateChanges` and `ops household-changes`, plus additive `budgetCursor` tracking on `HouseholdState`. Callers omitting `since` receive `fullResyncRequired: true` and the current `HouseholdState`; callers passing a prior `HouseholdState` receive exact changed/removed scenario IDs, account IDs, budget keys, and `changedDomains` inside a single read snapshot.

Calculation impact: None. This adds a read-only synchronization operation and an additive `budgetCursor` audit-sequence field on `HouseholdState` without modifying any financial calculation, projection, or existing domain digest formula.
