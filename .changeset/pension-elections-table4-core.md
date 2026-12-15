---
"planfi-cli": minor
---

Export `internal/specialist.Table4MortalityProbability(age)` (26 CFR §1.401(a)(9)-9(e) Table 4, ages 0–120) and add the standalone `planning.ComparePensionElections` core engine and locked public Go contracts (`PensionElectionRequest`, `PensionElectionResult`, and supporting types) in `planning/pension_elections.go` for multi-tier defined-benefit pension annuity comparison across 1–25 `(primaryDeathAge, spouseDeathAge)` longevity pairs with COLA, IRC §6013(a)(3) year-of-death MFJ preservation, widow's tax transition to Single, 2026–2028 OBBBA enhanced senior deduction phase-out and 2029+ sunset, survivor income floor, pairwise J&S break-even, exact-rational IRS Table 4 actuarial EPV (`preTaxActuarialEpv`, `actuarialMoneysWorthBps`), fail-closed `specialCircumstances`, and strict RFC 6901 pointer validation.

Calculation impact: Strictly additive public Go API (`planning.ComparePensionElections`) and read-only Table 4 mortality accessor (`internal/specialist.Table4MortalityProbability`); zero changes to `internal/specialist/tax-rules-2026.json` and zero replay delta on existing forecasts, specialist calculators, or saved receipts under `rulesVersion: "2026.7"`.
