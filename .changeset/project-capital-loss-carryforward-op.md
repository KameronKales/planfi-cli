---
"planfi-cli": minor
---

Add the stateless `project-capital-loss-carryforward` typed brokerage operation (`planning.ProjectCapitalLossCarryforward`, `planfi --json ops project-capital-loss-carryforward`) projecting 1–40 year character-preserving IRC §1212(b) short-term and long-term capital-loss carryforward schedules.

Calculation impact: Additive operation only; no existing operations or stored forecasts change. For each projected year (`startTaxYear >= 2026`, `years` `1..40`), `ProjectCapitalLossCarryforward` performs exact-cent IRC §1222 same-character and cross-character netting against future realized ST/LT capital gains and new losses, then consumes remaining short-term loss before long-term loss up to the statutorily unindexed IRC §1211(b) ordinary-income cap (`$3,000.00` for `single`/`married_joint`/`head_of_household`, `$1,500.00` for `married_separate`), reconciling `opening + newLosses == gainsOffset + ordinaryOffset + ending` to `$0.00` in every row and multi-year total (for example, `$4,000.00` ST + `$5,000.00` LT opening carryforward exhausts in 2028 under `single`/`married_joint` vs. 2031 under `married_separate`). Pre-2026 start years and excluded treatments (`state_tax`, `negative_taxable_income_worksheet`, `death_carryforward_expiration`) fail closed with `status: "unsupported"`.
