---
"planfi-cli": minor
---

Discover the stdin operations with `ops catalog`, inspect their Draft 2020-12 request and result schemas with `ops schema NAME`, and check a forecast request with `ops validate-forecast`. Field-specific modeling notes explain assumptions such as care episode probabilities, account distributions and future property funding. The offline scenario guide maps common decisions to a runnable calculation.

Calculation impact: Uninsured care incurred before retirement now uses available household resources. A $12,000 episode reduces $20,000 cash to $8,000 in a working household with zero growth and other flows. Monthly `workingCareSpending` is separate from `retirementSpending`. Unpaid consumer installments carry outstanding interest and principal, and `debtService` reports the paid, extra, interest, balance and overdue amounts. In the new `care-and-debt` example, $335 in liquid assets pays $215 of care, $100 on a mortgage and $20 of a consumer loan minimum. The first month closes with $80 past due on that consumer loan.

Recalculate saved projections containing care or consumer debts. Capture new receipts with format 4 and the new engine. Older receipts replay with the release that generated them.
