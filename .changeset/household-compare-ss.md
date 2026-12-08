---
"planfi-cli": minor
---

Connect `compare-social-security-claiming` to saved `Household` scenarios via `Household.CompareSocialSecurityClaiming` and optional `"scenario"` in `ops compare-social-security-claiming` (`householdAccess: read`). Inline `"spouses"` requests continue to execute offline without opening a household database.

Calculation impact: Saved and inline inputs produce the same comparison. For two workers born January 2, 1964 with full-retirement-age monthly amounts of $3,000 and $1,000 and deaths in January 2044 and January 2055, claiming at 70 and 62 pays $1,148,640.00 over their lifetimes. Saved early or delayed payments require inline statement PIAs.
