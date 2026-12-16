---
"planfi-cli": minor
---

Add post-import bank transfer and credit-card payment pairing operations (`ops preview-bank-transfer-matches` / `Household.PreviewBankTransferMatches` and `ops pair-bank-transfers` / `Household.PairBankTransfers`) in domain `bank` with Draft 2020-12 JSON Schemas, deterministic exact-cent candidate detection (`unmatched-pair` and `pending-completion`), ambiguity reporting, merchant-rule auto-attribution clearing, optimistic revision concurrency, atomic batch writes, and idempotent retry handling.

Calculation impact: Purely additive typed API and CLI surface reusing PlanFi's canonical `BankPosting` transfer fields and `SaveBankPostingRevision` persistence path. Existing statement imports, cash balances, reconciliations, envelopes, and forecasts are unchanged.
