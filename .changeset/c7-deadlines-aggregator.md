---
"planfi-cli": minor
---

Add the read-only single-snapshot `(*Household).HouseholdDeadlines` aggregator across all 10 canonical `HouseholdDeadlines/v1` categories (`budget_bill`, `estimated_tax`, `rmd`, `equity_vesting`, `open_enrollment`, `insurance_renewal`, `property_tax`, `llc_filing`, `document_expiration`, and `estate_review`) with deterministic sorting, strict `budget_bill` deduplication, explicit `missingInputs` non-fabrication for missing owner birth dates and unscheduled property-tax/LLC schedules, and zero local `DocumentRef.URI` or advisor-contact leakage (`#921`, slice of `#778`).

Calculation impact: None for existing operations (0-cent replay delta on Budget, Review, RMD schedules, and Invest forecasts). Adds additive read-only deadline aggregation reusing C0–C5 primitives and `HouseholdDeadlines/v1` statutory helpers verified against C7 Worked Case 3 end-to-end.
