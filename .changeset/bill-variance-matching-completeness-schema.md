---
"planfi-cli": minor
---

Fix `bill-variance` cross-month clearing and split-payment matching, add bank-evidence completeness reporting (`evidenceStatus`, `bankPostingCount`, `latestPostingDate`) and `matchedFitIds[]`, and enforce a strict Draft 2020-12 contract schema (`cli/ops_bill_variance_schema.go`).

Calculation impact: Bills clearing across a month boundary (within `±dateWindowDays`, default 5) and multi-part split payments linked to the same `(entryId, scheduledDate)` now match and aggregate cleanly instead of being dropped or double-counted; candidate postings are sorted deterministically by `(Date, FITID, Destination, Key)`.
