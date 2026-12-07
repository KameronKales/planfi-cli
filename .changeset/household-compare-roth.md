---
"planfi-cli": minor
---

Connect `compare-roth-conversions` to saved `Household` scenarios via `Household.CompareRothConversions` and optional `"scenario"` in `ops compare-roth-conversions` (`householdAccess: read`). Inline `"plan"` requests continue to run offline without opening a household database, and saved scenarios automatically resolve effective linked Budget cash.

Calculation impact: None; saved-scenario evaluations produce identical results to equivalent inline plans.
