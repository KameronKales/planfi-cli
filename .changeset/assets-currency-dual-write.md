---
"planfi-cli": patch
---

Wire atomic dual-write `VersionedEnvelope` revision logging for equity grants (`v1/equitygrant_rev`), real estate properties (`v1/realestate_rev`), HSA receipts (`v1/hsareceipt_rev`), and household currency records (`v1/currency_rev`) across `planning/equity_grant.go`, `planning/real_estate.go`, `planning/hsa_receipts.go`, `planning/currency_rates.go`, `planning/currency_budget.go`, and `planning/currency_bank_link.go`, including lazy pre-v13 seeding via `SeedPrior`, idempotent currency replay noise suppression, and tombstone revisions on linked bank transfer unlinks (slice 4 of capability `#771`, `#783`).

Calculation impact: Internal storage dual-write revision logging only; no financial calculation formula, forecast projection, equity/real estate/HSA/currency valuation rule, or saved receipt output changes. Decision conformance (`761 PASS`, `0 FAIL`, `3 UNSUPPORTED`, `16 INSUFFICIENT_INPUT`), negative control, and peer benchmarks pass with zero numerical delta.
