---
"planfi-cli": minor
---

Implement the read-only, single-snapshot `EvaluateGoalFeasibility` engine (`planning/goal_feasibility_types.go`, `planning/goal_feasibility.go`, and additive JSON wire metadata on `GoalSourceProjection`/`GoalRecurringLedgerEntry` in `planning/goal_compounding.go`) computing exact-cent goal progress, projected funding, minimal incremental monthly contributions, priority-ordered 10,000-bps shared funding-source caps, monthly savings capacity contention and crowding, prerequisite dependency shortfalls, what-if life-event shock diffs, and what-if assumption sensitivity diffs without fabricating missing inputs (slice of capability `#936`, `#977`).

Calculation impact: Additive only. No existing forecast, balance sheet, tax, budget, or historical replay formulas are modified; all existing conformance cases and benchmarks are unchanged. `EvaluateGoalFeasibility` composes `evaluateBaselinePlanTx`, `composeLifeEventsTx`, and `planning/goal_compounding.go` exact rational (`math/big.Rat`) per-source monthly compounding (`r_bps / 120,000`, round-half-to-even to integer cents per month), priority-ordered 10,000-bps funding-source caps, priority-ordered monthly capacity crowding and spare-capacity allocation, and integer-cent binary search for minimal incremental contributions—matching C10 Worked Cases 1, 1A, 2, 2B, 3A, 3B, 3C, and 4 to $0.00 error.
