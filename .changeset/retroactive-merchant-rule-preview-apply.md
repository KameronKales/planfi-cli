---
"planfi-cli": minor
---

Add retroactive merchant-rule preview and atomic bulk apply operations (`ops preview-merchant-rules` / `Household.PreviewMerchantRules` and `ops apply-merchant-rules` / `Household.ApplyMerchantRules`) in domain `bank` with Draft 2020-12 JSON Schemas, scope modes (`uncategorized`, `rule_attributed`, `all`), optimistic `ruleSetRevision`/`snapshotRevision` concurrency pins, and atomic conflict rejection.

Calculation impact: Purely additive typed API and CLI surface reusing PlanFi's canonical `MerchantRule.Matches` matcher and `SavePostingAllocations` persistence path. Existing statement imports, cash balances, reconciliations, and forecasts are unchanged.
