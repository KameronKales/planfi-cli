---
"planfi-cli": minor
---

Add optional `quietMode` and `includeSuppressed` filtering to `OpportunityBrief` (`household-opportunity-brief`) honoring persisted `ExceptionState` records and `HouseholdMandate.alertMaterialityUsd` with cash-overdraft non-suppression safety (`#899`, slice of `#777`).

Calculation impact: None. Default `OpportunityBrief` output (`quietMode` omitted or `false`) is 100% byte-identical with 0-cent replay delta across existing Budget, Review, and Forecast calculations.
