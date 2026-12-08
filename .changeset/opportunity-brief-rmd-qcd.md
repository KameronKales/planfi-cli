---
"planfi-cli": minor
---

Wire the `rmd_qcd` section into `Household.OpportunityBrief` (`ops opportunity-brief`) with optional `rmd` inputs evaluated inside the same read-only snapshot, emitting `priorityRank: 2` (`statutory_deadline`) items matching `CompareRMDSchedule` to the exact cent.

Calculation impact: Existing `opportunity-brief` sections and rankings are unchanged; omitting `rmd` now reports `rmd_qcd` as `insufficient_input` (`not_configured`) instead of `not_connected`, and supplying `rmd` surfaces current-year RMD/QCD obligations at `priorityRank: 2` (after `liquidity_risk` and ahead of `cash_flow_variance` and `tax_optimization`).
