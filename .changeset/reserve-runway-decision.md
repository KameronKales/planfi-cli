---
"planfi-cli": minor
---

Distinguish zero spending from a finite emergency runway.

Calculation impact: Current runway months are null when the corresponding monthly spending is zero. Use runwayStatusCrisis and runwayStatusNormal to distinguish no_spending from finite. Positive spending with no liquid savings has zero months of coverage. With $12,000 saved, zero essential expenses and $1,000 in discretionary monthly spending, crisis runway has no spending denominator and normal runway is 12 months. A household with $999 and $1 of monthly spending has exactly 999 finite months.

**Breaking**. Replace a comparison against 999 with a check for runwayStatusCrisis or runwayStatusNormal equal to "no_spending" before formatting months.
