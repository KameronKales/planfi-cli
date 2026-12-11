---
"planfi-cli": minor
---

Expand `(*Household).StateSummary` (`ops household-state`) with fine-grained domain isolation (`budget`, `bank`, `envelopes`, `loans`, `scenarios`, `accounts` including `v1/valuation`, `quotes`, `currency`, `reference`, and `reviews`) plus `budgetCursor`, `reportingCurrency`, and optional `latestQuoteAsOf` metadata.

Calculation impact: None (`household-state` is a read-only revision, metadata, and digest summary; no financial calculations or stored balances change).
