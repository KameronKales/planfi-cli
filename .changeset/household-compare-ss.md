---
"planfi-cli": minor
---

Connect `compare-social-security-claiming` to saved `Household` scenarios via `Household.CompareSocialSecurityClaiming` and optional `"scenario"` in `ops compare-social-security-claiming` (`householdAccess: read`). Inline `"spouses"` requests continue to execute offline without opening a household database.

Calculation impact: None; saved-scenario evaluations produce identical results to equivalent inline spouse requests.
