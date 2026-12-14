---
"planfi-cli": minor
---

Add the read-only `upcoming-card-statements` operation and `Household.UpcomingCardStatements` Go method. For a selected payment month, see when each saved card statement closes, when the payment posts, and whether a total has been entered.

Calculation impact: Existing payment dates, cash and reserve calculations stay the same. A $10.07 card payment due January 20 still debits cash once on January 20, and the December 26 statement close is available for planning.
