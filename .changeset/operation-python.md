---
"planfi-cli": minor
---

Add `planfi ops python NAME` to generate deterministic, zero-dependency Python 3.11+ `TypedDict` declarations (`Request`, `Result`, `Response`, `USD`, `CurrencyAmount`) directly from the installed CLI's Draft 2020-12 operation schemas without opening a household database.

Calculation impact: Read-only Python type generation utility only. Financial results are unchanged.
