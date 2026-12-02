---
"planfi-cli": patch
---

Calculate fixed annuitization using IRS mortality rates.

Calculation impact: The default single-life annuity uses Table 4 mortality for the attained whole age and discounts end-of-year payments at the chosen rate. A supplied annuity factor overrides that table. The factor is displayed to four decimals and the payment uses the unrounded factor. The IRS age-50 example at 4% gives factor 18.1568 and an annual payment of $22,030 to the nearest dollar on $400,000.
