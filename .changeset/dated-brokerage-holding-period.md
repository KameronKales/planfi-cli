---
"planfi-cli": patch
---

Correct the federal holding period in saved ordinary brokerage lots and retain the acquisition date and holding term on new sale receipts.

Calculation impact: a $200 gain on a lot held one year plus one day could previously yield a $44 estimate instead of $30 when an older statement carried a short-term label. Rerun the account-backed rebalance to derive the holding term from the trade date. For a single filer with $100,000 of other 2026 taxable income the same $200 sold on the anniversary still yields $44. Older sale receipts retain their original fields.
