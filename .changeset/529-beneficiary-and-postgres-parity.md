---
"planfi-cli": minor
---

Add optional `beneficiary` metadata (`--beneficiary NAME`) on saved `kind: "529"` investment accounts, surface shared-beneficiary sibling 529 provenance and `$35,000` lifetime Roth rollover cap warnings in `compare-529-funding`, and verify `Compare529Funding` across memory, SQLite, and PostgreSQL in `TestHouseholdBackends`.

Calculation impact: None for existing inline or saved `compare-529-funding` requests and existing investment accounts. When a saved `kind: "529"` account carries `beneficiary` and another active `kind: "529"` account in the same household shares that beneficiary (case-insensitive), `result.account` reports `beneficiary`, sorted `siblingBeneficiaryAccountIds`, and `sharedBeneficiaryWarning` reminding callers to include sibling-account rollovers under the single `$35,000.00` IRC §529(c)(3)(E) per-beneficiary lifetime cap without altering numeric rollover or liquidation formulas.
