---
"planfi-cli": minor
---

Add read-only `ops bill-variance` and `Household.BillVariance` comparing scheduled Budget expense occurrences against matched actual bank postings for a calendar month.

Calculation impact: `bill-variance` is purely read-only. For a $65.00 scheduled bill matched to an $80.00 actual bank debit, it reports `status: "amount_changed"` and variance `+$15.00` without altering Budget schedules or cash balances.
