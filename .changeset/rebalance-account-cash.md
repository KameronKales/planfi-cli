---
"planfi-cli": patch
---

Fund rebalancing trades from actual proceeds within each selling account.

Calculation impact: An $8,000 IRA equity position and $2,000 taxable bond position targeting equal weights now generate a $3,000 IRA bond purchase. Previously the purchase appeared in taxable despite the proceeds being in the IRA. Recalculate multi-account trades.

