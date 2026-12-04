---
"planfi-cli": minor
---

Add read-only `ops household-state` and `Household.StateSummary` returning deterministic per-domain revision and content markers inside a single consistent snapshot transaction.

Calculation impact: `household-state` is a read-only revision and digest summary for incremental UI cache invalidation. No financial calculations or stored balances change.
