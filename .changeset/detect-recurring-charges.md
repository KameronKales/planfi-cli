---
"planfi-cli": minor
---

Add the read-only `detect-recurring-charges` Budget operation (`(*planning.Household).DetectRecurringCharges` and `planfi --json ops detect-recurring-charges`) to deterministically detect unscheduled recurring charges (`biweekly`, `monthly`, `quarterly`, `annual`) and subscription price creep in exact USD cents and integer basis points (`priceDeltaBps`) from imported bank and card postings while suppressing variable everyday merchants, transfers, card payments, credits, and already-scheduled Budget bills.

Calculation impact: Purely additive read-only operation. Reuses canonical `budget.Records`, `budget.ProjectCalendarWindow`, and `normalizeBillMerchant` with zero changes to existing `bill-variance` or Budget schedule behavior.
