---
"planfi-cli": minor
---

Integrate additive `GoalAlignment` (`*MandateGoalAlignmentSummary`) into `EvaluateMandate` and append canonical 13th section `sections[12] = "goal_feasibility"` into `OpportunityBrief`, with Draft 2020-12 JSON schemas, HTML review digest parity, and MCP tool metadata updates (slice of capability `#936`, `#979`).

Calculation impact: Additive only. All 5 existing `EvaluateMandate` compliance rules (`cash_reserve`, `monthly_invest_target`, `allocation_targets`, `max_single_stock`, `umbrella_coverage`) and `OpportunityBrief` `sections[0..11]` are preserved identically with zero numerical drift; `goalAlignment` is omitted when 0 active `HouseholdGoal` records exist as of `asOf`, and `sections[12]` (`goal_feasibility`) reports `status="insufficient_input"` with `not_configured` when unconfigured or composes `evaluateGoalFeasibilityTx` with exact-cent parity when configured. All 978 passing decision conformance cases (0 failed, 23 unsupported, 40 insufficient input), negative control checks, and peer benchmarks pass unchanged (with `/sections/12` -> `/sections/13` absent-index update in `governance-proposals-decisions.json`).
