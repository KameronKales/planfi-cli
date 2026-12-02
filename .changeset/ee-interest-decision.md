---
"planfi-cli": minor
---

Estimate EE bond accrual and early redemption separately.

Calculation impact: For an electronic fixed-rate Series EE bond issued since May 2005, enter its issue rate. Interest compounds semiannually. Redemption before five years forfeits the last three months. Treasury guarantees doubling at 20 years and interest stops at 30. An optional extension rate can model a change after original maturity. At a 2% issue rate, the $12.50 base unit reaches $12.76 after one year and $12.69 after the redemption penalty. A $1,000 purchase therefore accrues to $1,020.80 and can be redeemed for $1,015.20.

**Breaking**. Before this change a one-year $1,000 purchase reported $1,035.26 even without a rate. Supply eeFixedRate or display minimumAtHold when valueAtHold is null.
