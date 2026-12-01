---
"planfi-cli": minor
---

Model negative annual stock returns in the shared plan and try the bundled one-year-stock-loss example. Both forecast commands report invalid_input for out-of-range plan values. Monthly forecasts now expose total household debt and each financed purchase’s balance in USD.

Calculation impact: A 20% loss on $25,000 in stocks with no contributions now returns $20,000 at month twelve. Earlier releases rejected that input. Accepted nonnegative return assumptions and existing balances keep their results. The new debt total includes property mortgages.

Breaking for Go code comparing MonthBalance with == or using it as a map key: the new PurchaseLoans slice makes the row non-comparable. Use row.Equal(other) for value comparisons and a month index for a map key.
