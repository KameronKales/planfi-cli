---
"planfi-cli": minor
---

Add `ops saved-spending-paths` and `Household.SimulateSpendingPaths` to run repeatable sequence-of-returns stress tests directly against a saved household scenario's effective liquid net worth, linked Budget cash, saved quotes, and return history.

Calculation impact: `saved-spending-paths` resolves a saved scenario's opening liquid net worth and monthly withdrawal (`desiredAnnualSpend / 12` unless overridden) and delegates to the existing `SimulateSpendingPaths` engine. Standalone `simulate-spending-paths` and forecast calculations are unchanged.
