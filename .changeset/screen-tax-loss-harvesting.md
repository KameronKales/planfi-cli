---
"planfi-cli": minor
---

Add read-only `ops screen-tax-loss-harvesting` and `Household.ScreenTaxLossHarvesting` to screen active taxable brokerage lots for gross unrealized losses at same-day saved quotes and flag saved 30-day lookback same-symbol purchases across household accounts.

Calculation impact: additive read-only brokerage operation. Each open tracked US-equity lot multiplies exact 6-decimal shares by the full decimal `UnitPrice` of a same-UTC-day saved quote, rounds once per lot to the nearest cent (half cents up), and subtracts recorded cost basis in cents. For ten shares bought at $1,000.00 and one $85.00 DRIP share quoted at $80.00 on December 1 with reconciled statements, the screen reports -$200.00 long-term and -$5.00 short-term candidates, flags same-owner IRA (`ira_permanent_disallowance`) and DRIP (`taxable_deferral`) acquisitions within `[asOf - 30d, asOf]`, and totals $205.00 gross loss. Existing operations and calculations are unchanged.
