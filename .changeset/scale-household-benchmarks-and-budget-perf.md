---
"planfi-cli": patch
---

Bank postings, statement references, corrections, bank balances, and reconciliation closes no longer count toward the 1,000-record Budget limit. Households with years of imported statements can now add Budget records up to the ordinary limit and continue importing bank rows after reaching it.

Speed up statement imports, multi-month cash forecasts and bill variance lookups. Add six benchmarks and a scale regression test against a temporary SQLite household with 10 years of history.

Calculation impact: For previously accepted households, forecast amounts and card commitments are unchanged. The expanded limit allows calculations over larger bank histories.
