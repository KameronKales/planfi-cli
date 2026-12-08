---
"planfi-cli": minor
---

Propagate household-wide 30-day wash-sale purchase evidence (same-account DRIPs, cross-lot buys, and Traditional/Roth IRA purchases, with IRC §1091(a) self-lot exclusion) into `rebalance-with-accounts`, and add additive `washSaleTreatment` (`taxable_deferral`, `ira_permanent_disallowance`, or `review_required`) on deferred-loss `InventoryTrade` results.

Calculation impact: Proposed taxable loss sales in `rebalance-with-accounts` now set `washSaleDeferred: true` (and `washSaleTreatment`) when another household lot, DRIP, or IRA acquired the same symbol within 30 days, and no longer falsely flag a single tracked lot bought within 30 days when no other household purchase exists. Gain sales and tax-advantaged accounts are unchanged.
