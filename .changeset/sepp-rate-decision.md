---
"planfi-cli": minor
---

Check a fixed SEPP election against both eligible monthly rates.

Calculation impact: Enter the published 120% federal mid-term rates for each of the two months before the first distribution. The fixed-method ceiling is the greatest of 5% and those rates. A known rate can establish eligibility even if the other is missing. An exact ceiling requires both months. RMD has no rate election. A 6% election qualifies with eligible rates of 5.5% and 6.25%. With both months at 5.5%, the same election exceeds the limit.

**Breaking**. Handle a null interestRateOk or maxInterestRate when monthly data is incomplete. Use interestRateStatus to distinguish missing data from the RMD method.
