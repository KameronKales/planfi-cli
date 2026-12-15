---
"planfi-cli": minor
---

Add the read-only `month-end-sweep-review` Budget operation (`(*planning.Household).MonthEndSweepReview` and `planfi --json ops month-end-sweep-review`) to compose month-end closing cash, automatic next-open-month quote date resolution after `reconcile-month`, outstanding card statements, reserve breakdown, sweep readiness, and missing-input diagnostics in a single read-only snapshot, paired with an offline walkthrough demonstrating actual transfer recording and idempotent replay via `planfi invest transfer -from budget -to brokerage`.

Calculation impact: Purely additive read-only operation. Reuses the exact `investable-surplus` household reserve, earmark, integer-cent floor share, and funding-source capacity calculation with zero changes to existing `investable-surplus`, `budget-month`, `reconcile-month`, or `invest transfer` behavior.
