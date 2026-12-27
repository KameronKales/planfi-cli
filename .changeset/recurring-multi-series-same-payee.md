---
"planfi-cli": patch
---

Fix `detect-recurring-charges` to detect both same-day multi-policy bills and different-day multi-subscriptions billed under the same `(destination, normalizedMerchant)` without false positives on irregular or weekly retail merchants.

Calculation impact: Single-stream merchants and existing same-day multi-policy results are unchanged. Merchant groups that previously returned 0 candidates because they combined multiple recurring subscriptions on different days of the month (such as stacked app-store subscriptions) are now partitioned into independent exact-cent recurring candidates, increasing `candidates`, `totalAnnualizedCost`, and `totalAnnualizedCreep` for those households while keeping irregular and weekly retail merchants suppressed.
