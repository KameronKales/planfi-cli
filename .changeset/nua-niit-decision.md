---
"planfi-cli": patch
---

Separate plan appreciation from investment income.

Calculation impact: On a qualifying employer-stock sale, only appreciation after distribution enters net investment income. Enter otherSaleYearMagi before the modeled distribution and sale income; the default uses the entered ordinary income as a proxy. A zero holding period assumes both occur in the same tax year. An immediate sale of $1 million with $100,000 plan basis has $900,000 of plan appreciation and $0 NIIT. At a later sale for $1.01 million, the maximum NIIT on the extra $10,000 is $380.
