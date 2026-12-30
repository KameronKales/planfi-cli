---
"planfi-cli": minor
---

Implement pure effect-driven action DAG integrity, single-dollar generic resource ledger (`household-cash` with `CashCalendar`/`HouseholdDeadlines` trough and `HouseholdMandate` floor/target, `monthly-savings-capacity`, `loan-principal:*`, caller time-bounded `resourceLimits`, and injected cash-tax debits), exact integer cross-multiplied portfolio mandate checks (`MaxSingleStockBps` and `AllocationTargets` severity modes), and C10 goal priority contention reusing `planning/goal_compounding.go` (`#1202`, slice of `#943`).

Calculation impact: None (0-cent delta on all existing calculators and forecasts; strictly additive read-only constraint evaluator helpers in `planning/` with exact integer cents, `math/big` cross-multiplication, zero `float64`, zero `action.Kind` branching, and zero storage migrations).
