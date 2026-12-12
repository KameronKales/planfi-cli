---
"planfi-cli": minor
---

Extend household store verification (`VerifyStore`, `data verify`, and SQLite `Verify`) with cross-collection referential integrity checks (`scenario_assumption`/`scenario_account`/`household_review`/`account_transfer`/`brokerage_statement` -> `scenario`, `household_review.history_digest` -> `review_dataset`, and `investment_valuation.account_id` -> `investment_account`) plus outer and embedded JSON payload validation, and expose the read-only typed `(*Household).Verify` Go API and `ops verify-household` CLI operation across `memory`, `sqlite`, and `postgres`.

Calculation impact: None. This adds read-only integrity verification and does not alter any financial formula, projection, or stored record format.
