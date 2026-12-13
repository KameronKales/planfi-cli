---
"planfi-cli": patch
---

Extend the embedded 2026 statutory tax registry (`internal/specialist/tax-rules-2026.json`) and independent golden conformance pins (`testdata/tax-conformance.json`) with seven enacted 2026 OBBBA charitable and IRC §68 parameters (`charitable_non_itemizer_cash_limit`, `charitable_agi_floor_rate`, `charitable_cash_agi_limit`, `charitable_ltcg_property_agi_limit`, `charitable_carryforward_years`, `itemized_deduction_cap_numerator`, `itemized_deduction_cap_denominator`), add `hoh`/`mfs` qualifiers for `additional_aged_standard_deduction` and `hoh` for `senior_deduction_phaseout_start`, expose cent-exact `math/big` helpers on `TaxRulesYear` (`CharitableItemizedAllowanceCents`, `ItemizedDeductionSection68ReductionCents`, `DeductionWithSeniorAndItemizedCents`, and `QCDAnnualLimitCents`), support optional `--year` lookup on `planfi data tax`, and document the new statutory parameters in `docs/data-sources.md`.

Calculation impact: No existing user calculation, forecast, or saved receipt output changes. `rulesVersion` remains `"2026.7"` with zero existing tax figures modified, `FederalRetirementTaxRules` produces cent-identical deductions after delegating aged/OBBBA senior resolution to `TaxRulesYear`, and all existing planning conformance groups pass with zero numerical delta.
