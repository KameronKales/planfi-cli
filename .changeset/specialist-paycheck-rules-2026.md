---
"planfi-cli": patch
---

Fix the embedded `super_catchup_401k_60_63` statutory citation in `internal/specialist/tax-rules-2026.json` (2025 & 2026) from SECURE 2.0 §603 to SECURE 2.0 §109 (amending IRC §414(v)(2)(E)), add enacted 2026 paycheck statutory parameters (`roth_catchup_fica_wage_threshold`, `qualified_plan_compensation_limit`, `additional_medicare_tax_rate`, and `additional_medicare_tax_threshold`) with independent golden pins in `testdata/tax-conformance.json`, and export exact-cent specialist helpers (`ResolvePaycheckLimits2026`, `AdditionalMedicareTaxCents`, `EmployerAdditionalMedicareWithholdingCents`, and `EvaluateSafeHarborCents`) in `internal/specialist/paycheck_rules.go`.

Calculation impact: No existing user calculation, forecast, or saved receipt output changes. `rulesVersion` remains `"2026.7"` with zero existing numeric tax figures or legacy `calculations_gen.go` formulas modified, and all existing planning conformance groups and negative controls pass with zero numerical delta.
