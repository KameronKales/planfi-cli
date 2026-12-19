---
"planfi-cli": minor
---

Implement the read-only single-snapshot exact-cent `(*Household).VerifyDecisionExecution` engine across `bank_posting`, `brokerage_flow`, `brokerage_trade`, and `paycheck_actuals` verification rules (`#898`, slice of `#777`).

Calculation impact: None. `VerifyDecisionExecution` is an additive read-only operation over a single `h.db.View` snapshot and causes 0-cent replay delta on existing Budget, Review, and Forecast calculations.
