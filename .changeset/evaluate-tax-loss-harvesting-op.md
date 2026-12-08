---
"planfi-cli": minor
---

Add typed cent-exact `evaluate-tax-loss-harvesting` operation (`planning.EvaluateTaxLossHarvesting` and `(*Household).EvaluateTaxLossHarvesting`) implementing 2026 federal IRC §1222 4-step ST/LT netting, IRC §1211(b) ordinary-income loss cap (`$3,000.00` single/MFJ/HOH, `$1,500.00` `married_separate`), IRC §1212(b) ST-before-LT carryforward consumption, IRC §1411 3.8% NIIT savings, and share-level IRC §1091 wash-sale treatment (`taxable_deferral` vs `ira_permanent_disallowance`).

Calculation impact: Additive new operation; fixes the legacy calculator's MFS `$3,000` ordinary-loss cap bug by enforcing `$1,500.00` for `married_separate` from `tax-rules-2026.json` (`2026.7`) in exact integer cents.
