---
"planfi-cli": minor
---

Calculate fixed annuitization using IRS mortality rates.

Calculation impact: The default single-life annuity uses Table 4 mortality for the attained whole age and discounts end-of-year payments at the chosen rate. A supplied annuity factor overrides that table. The factor is displayed to four decimals and the payment uses the unrounded factor. The IRS age-50 example at 4% gives factor 18.1568 and an annual payment of $22,030 to the nearest dollar on $400,000.

**Breaking**. Tax rules advance from 2026.3 to 2026.4. Without an explicit factor the age-50 example changes from $21,101.63 to $22,030.33. To replay an earlier estimate, use its original engine and rules edition.
