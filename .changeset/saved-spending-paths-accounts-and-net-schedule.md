---
"planfi-cli": minor
---

Add `accountIds`, `expectedRevisions`, `expectedSourceVersion`, `withdrawalMode` (`"constant"` | `"scenario_net"`), fail-closed unset/zero spending validation, and `sources`/`sourceVersion`/`historySource`/`quoteCount` provenance to `saved-spending-paths`, verified across `memory`, `sqlite`, and `postgres` backends and an independent conformance group.

Calculation impact: Fixes a silent `$0.00` withdrawal bug when `monthlyWithdrawal` and `desiredAnnualSpend` are both unset/zero (now fails closed with `invalid_input`). Requests with positive `monthlyWithdrawal` or `desiredAnnualSpend` preserve existing results and seeded replay.
