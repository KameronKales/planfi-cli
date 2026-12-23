---
"planfi-cli": minor
---

Detect multiple same-day recurring streams from the same merchant (e.g. multi-policy insurance billed on the same day each month) in `ops detect-recurring-charges` (`Household.DetectRecurringCharges`) via deterministic amount-clustered sub-stream partitioning.

Calculation impact: Single-stream merchants with no close (`< 7`-day) multi-charges produce identical `candidates`, `totalAnnualizedCost`, and `totalAnnualizedCreep` results as before. Households with two or more recurring policies or subscriptions billed under the same merchant name and destination on the same day (or within `< 7` days) now emit one `RecurringChargeCandidate` per qualifying amount-clustered sub-stream instead of suppressing the entire merchant group, increasing `totalAnnualizedCost` and `totalAnnualizedCreep` to include those newly detected recurring streams.
