---
"planfi-cli": minor
---

Add standalone `planning.CompareCharitableGiving` core engine and locked public Go request/result contracts (`CharitableGivingComparisonRequest`, `CharitableGivingComparisonResult`, and supporting types) in `planning/charitable_giving.go` for cent-exact equal-horizon (1-10 year) comparisons across `annual_cash`, `appreciated_lots`, `cash_daf_bunching`, and `appreciated_lots_daf_bunching` under 2026+ OBBBA statutory rules, including IRC §170(p) non-itemizer cash caps, 0.5% AGI floor ordering, 60%/30%/50% AGI ceilings, IRC §170(d)(1)(C) floor rescue, 5-year FIFO carryforward expiration, Treas. Reg. §1.170A-10(a)(2) off-year standard-deduction carryforward consumption, IRC §68(a) 2/37 top-bracket reduction, OBBBA senior deduction for both itemizers and non-itemizers, and deterministic highest-gain-ratio lot selection with proportional partial-lot slicing.

Calculation impact: Strictly additive public Go API (`planning.CompareCharitableGiving`); zero existing forecast, specialist, tax-rule, or saved receipt outputs change under `rulesVersion: "2026.7"`.
