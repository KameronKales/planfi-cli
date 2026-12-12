---
"planfi-cli": patch
---

Unify `EvaluateTaxLossHarvesting`, `RothConversionEvaluator` (`CompareRothConversions`), and `householdIRAs` (`annualOrdinaryTaxModel`) onto the canonical cent-exact `TaxRulesYear` engine in `internal/specialist/retirement_tax_rules.go`, and replace duplicate tax loops in `internal/specialist/tlh_tax.go` with thin delegation to `TaxRulesYear` until Slice 3 (#643) removes `tlh_tax.go`.

Calculation impact: No existing user calculation, wire contract, or forecast receipt replay output changes. `rulesVersion` remains `"2026.7"` with identical frozen receipt replay (`TestReplay`, `TestHouseholdRMD`), all 723 supported planning conformance cases pass with zero numerical delta, and `EvaluateTaxLossHarvesting`, `RothConversionEvaluator`, `annualOrdinaryTaxModel`, and the transitional `tlh_tax.go` wrapper produce cent-identical federal ordinary, stacked LTCG, and NIIT liabilities matching `TaxRulesYear` across all four canonical filing statuses (`single`, `married_joint`, `married_separate`, `head_of_household`) on parent #637 Case Groups A–C (including the MFS `$400,000.03` ordinary `+$313.00` divergence and 3-band 0%/15%/20% LTCG stacking).
