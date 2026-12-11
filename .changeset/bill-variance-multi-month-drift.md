---
"planfi-cli": minor
---

Add multi-month range support (`throughMonth`, up to 12 months), unmatched recurring merchant detection (`unmatchedRecurring[]`), and per-entry subscription creep / price drift reporting (`priceDrift[]`) with exact signed monthly delta and annualized dollar impact to `ops bill-variance` and `Household.BillVariance`.

Calculation impact: Omitting `throughMonth` preserves single-month matching and totals identically. Across multi-month ranges, unmatched non-transfer debits appearing in at least two distinct calendar months surface in `unmatchedRecurring[]` with normalized merchant names, average debit, and annualized spend estimate; matched recurring bills whose observed actual amount changes across at least two distinct months surface in `priceDrift[]` with exact signed monthly delta and frequency-scaled annualized impact (e.g., monthly `$12.99 -> $15.99 = +$3.00/mo, +$36.00/yr`).
