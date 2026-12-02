---
"planfi-cli": minor
---

Identify an unreachable debt payoff.

Calculation impact: When every supplied payoff option is unreachable, the recommendation has option `none` and a null total cost. A $12 payment on $1,200 at 12% APR covers the monthly interest. After one interest-free payment on a transfer, 24% APR charges $23.76 on the remaining $1,188.

**Breaking**. A consumer that always indexed a recommended lender should handle option "none" and total cost null before displaying a payoff.
