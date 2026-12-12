---
"planfi-cli": minor
---

Add optional `allocations` (`[]CurrencyPostingAllocation`, mutually exclusive with `category`) to `CurrencyPosting` in `save-currency-budget-records` so non-USD households (`EUR`, `GBP`, `JPY`, etc.) can split native expenses and refunds across multiple spending categories in exact ISO minor units, expand split allocations in `household-currency-report`, and tighten the Draft 2020-12 schema for `save-currency-budget-records`.

Calculation impact: Existing single-`category` `CurrencyPosting` records produce identical account balances, spending lines, category totals, and net worth across memory, SQLite, and PostgreSQL. For a split native `expense` or `refund`, the source account balance is debited or credited once by `amount` (for example, a `140.00 EUR` expense split into `90.00` `groceries` + `50.00` `household` deducts `140.00 EUR` once, and a `1500 JPY` expense split into `1000` + `500` deducts `1500 JPY` once), while `household-currency-report` expands each allocation into its own posting-date-converted `postings` line and category total (negated for refunds). Invalid splits (both `category` and `allocations`, mismatched currency, duplicate/invalid category, non-positive minor units including mixed-sign splits, or off-by-1-minor-unit sum) fail with `invalid_input` and an RFC 6901 `error.pointer` with zero mutation.
