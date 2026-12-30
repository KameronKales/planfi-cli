---
"planfi-cli": minor
---

Implement pure effect-driven 2026 statutory bucket caps (`elective_deferral_401k` including age 60–63 super catch-up and SECURE 2.0 §603 prior-year FICA wages check, `defined_contribution_annual_additions`, `ira_contribution_limit` with mandatory subtype fail-closed checks, `hsa_contribution_limit` with employee+employer YTD, `annual_gift_exclusion`, and `qcd_annual_limit` age 70.5+), caller time-bounded `bucketLimits`, observed `InvestmentFlow`/payroll YTD hydration, and non-additive federal ordinary tax stacking delegating strictly to `internal/specialist` (`tax-rules-2026.json` `rulesVersion: "2026.7"`, `TaxRulesYear.OrdinaryTaxCents` half-away-from-zero) with exact cash-tax resource debits and fail-closed `missingInputs`/`unsupportedElections`/`excludedTaxRegimes` tokens (`#1203`, slice of `#943`).

Calculation impact: None (0-cent delta on all existing calculators and forecasts; strictly additive read-only constraint evaluator helpers in `planning/` delegating all statutory caps and progressive ordinary tax brackets to `internal/specialist`, with exact integer-cent arithmetic, zero `float64`, zero `action.Kind` branching, and zero storage migrations).
