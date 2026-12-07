---
"planfi-cli": minor
---

Add `planfi --json ops compare-debt-payoff`, `(*planning.Household).CompareDebtPayoff`, and standalone `planning.CompareDebtPayoff` to compare minimums-only baseline, debt avalanche, and debt snowball payoff schedules across active saved lender loans at `asOf` and/or inline loans, with exact monthly half-up cent rounding, deterministic tie-breaking, per-loan payoff milestones, and explicit `insufficient_payment` and `horizon_exceeded` states.

Calculation impact: This is an additive read-only operation; existing plans, forecasts, loan registers, receipts, and the legacy `debt-payoff` specialist calculator (`$1,056.25` avalanche / `$1,307.36` snowball on the two-loan reference pair) are unchanged. On a synthetic $5,000.00 saved card at 24% APR ($150.00 minimum) and $2,000.00 inline auto loan at 6% APR ($100.00 minimum) with $200.00 monthly extra as of 2026-01-31, baseline pays off in 56 months (`2030-09`, `$3,434.68` interest), avalanche pays off in 18 months (`2027-07`, `$1,056.26` interest, saving `$2,378.42` and 38 months), and snowball pays off in 19 months (`2027-08`, `$1,307.37` interest, saving `$2,127.31` and 37 months).
