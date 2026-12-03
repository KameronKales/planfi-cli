---
"planfi-cli": minor
---

Preview and import explicitly mapped USD bank CSV exports through the same checking and savings ledger as OFX. Each preview identifies the CSV source line and stable bank reference. Ambiguous mappings and invalid rows reject the whole statement.

Calculation impact: starting at $1,000, a $200 deposit and $75.50 purchase close at $1,124.50. An overlapping export containing the purchase and a $10 refund closes at $1,134.50. Replaying it or importing the equivalent OFX posting preserves cash and the bank reconciliation.
