---
"planfi-cli": minor
---

Add canonical `CandidateFinancialAction/v1`, `CompositeStrategy/v1`, plain-data limit contracts, shared Wave 2 constraint/evaluation DTOs, and single-snapshot read-only `(*Household).ExtractCandidateActions` adapters reusing `OpportunityBrief` and `EvaluateGoalFeasibility` (`#1201`, slice of `#943`).

Calculation impact: None (0-cent delta on all existing calculators and forecasts; strictly additive strategy contracts and read-only adapters with zero parallel math and zero storage migrations).
