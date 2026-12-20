---
"planfi-cli": minor
---

Implement the C7 `MonthlyClose` readiness state machine (`(*Household).MonthlyCloseStatus`), immutable whole-household close (`(*Household).CloseMonth`), and post-close drift detection (`#923`, slice of `#778`).

- Extract behavior-preserving `monthEndSweepReviewTx` in `planning/sweep_review.go` so `MonthEndSweepReview` runs inside the same snapshot transaction as `MonthlyCloseStatus` and `CloseMonth`.
- Implement deterministic 4-state readiness evaluation (`closed > open > needs_reconciliation > ready`) and the fixed 6-gate canonical checklist (`budget_close`, `bank_reconciliation`, `card_statements`, `quote_freshness`, `sweep_review`, `mandate_compliance`), attaching exact-cent `balanceSheet` (`householdBalanceSheetAsOfTx`), optional `sweepSummary`/`mandateSummary`/`reviewSummary`, descending `recentClosedMonths`, and live 21-domain post-close drift detection (`currentSnapshotDigest`, `changedSinceClose`, `changedDomainsSinceClose`).
- Implement atomic `CloseMonth` inside `h.db.Update` with C0 provenance validation (`actorEntityId`, `sourceDocId`), fail-closed `ErrAlreadyExists`/`ErrInvalidInput` checks, and dual-table revision-1 writes to `v1/monthlyclose` and `v1/monthlycloserev`.

Calculation impact: None for existing operations (0-cent replay delta on Budget, MonthEndSweepReview, EvaluateMandate, Review, and Invest forecasts). Adds additive `MonthlyCloseStatus` and `CloseMonth` Go APIs verified against C7 Worked Case 1 across memory and SQLite stores.
