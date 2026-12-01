---
"planfi-cli": minor
---

**Breaking**. Specialist calculators reject unrecognized fields and unsupported year inputs. Applications can inspect the input error path and the applicable rules metadata. Saved scenarios support per-scenario revision checks, forks, single-field edits, comparison and archiving. Go and JSON expose monthly retirement funding, decision comparisons and optional yearly stock returns and coverage premiums.

Calculation impact: With $100 invested, zero returns and $100 of monthly retirement spending, the first month is funded and the following eleven leave $1,100 unpaid. A $200 monthly target instead leaves $2,300 unpaid. Equal ending balances previously obscured that difference. Spending above the partial-retirement withdrawal cap now counts as unmet. A one-year stock override of -0.20 turns $25,000 into $20,000 before applying the ongoing rate in subsequent years. Recheck partially retired plans and correct any rejected calculator fields before upgrading.
