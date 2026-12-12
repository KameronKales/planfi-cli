---
"planfi-cli": patch
---

Unify `ProjectEquityComp`, `ProjectRealEstate`, `CompareMortgageRefinance`, and opportunity-brief LTCG rate lookup onto the canonical cent-exact `TaxRulesYear` engine (`internal/specialist/retirement_tax_rules.go`), retire obsolete `internal/specialist/tlh_tax.go`, and add cross-domain tax invariant test suites (`internal/specialist/tax_unification_test.go`, `planning/tax_unification_test.go`) completing capability #637.

Calculation impact: No existing user calculation, public wire contract, or forecast receipt replay output changes. `rulesVersion` remains `"2026.7"` with identical frozen receipt replay (`TestReplay`, `TestHouseholdRMD`), all 725 supported planning decision conformance cases across all 35 conformance groups (plus 3 unsupported and 16 insufficient-input controls) and external benchmark anchors pass with zero numerical delta, and `TaxRulesYear`, `EvaluateTaxLossHarvesting`, `RothConversionEvaluator` / `CompareRothConversions`, `ProjectEquityComp`, `ProjectRealEstate`, and `CompareMortgageRefinance` produce cent-identical federal ordinary, stacked LTCG, NIIT, OBBBA AMT, SALT, unrecaptured §1250, IRC §121, supplemental withholding, and mortgage acquisition debt limit results across all supported filing statuses on Case Groups A–F.
