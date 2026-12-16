---
"planfi-cli": minor
---

Add read-only `ops sinking-fund-targets` and `Household.SinkingFundTargets` to compute steady-state and partial-year catch-up monthly sinking-fund accruals, shared-category reserve allocation, and cash-flow shock alerts (`imminent_shortfall`, `catch_up_spike`, `unassigned_shortfall`, `uncategorized_bill`) for upcoming quarterly and annual Budget expense schedules.

Calculation impact: `sinking-fund-targets` is purely additive and read-only. For a $1,200.00 annual bill due in 3 months with $200.00 reserved, it reports `steadyStateMonthly: $100.00`, `requiredThisMonth: $333.34`, `catchUpDelta: $233.34`, and a `catch_up_spike` warning without modifying Budget schedules or envelope balances.
