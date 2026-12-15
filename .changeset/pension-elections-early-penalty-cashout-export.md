---
"planfi-cli": minor
---

Extend `planning.ComparePensionElections` with IRC §72(t) 10% early-withdrawal penalty asymmetry on pre-59.5 Traditional IRA withdrawals (using `retirement.Age59AndHalf` with exact cent binary-search gross-up, never exempted by Rule of 55, and 0% penalty on post-death survivor draws under IRC §72(t)(2)(A)(ii)), opt-in `lump_sum_taxable_cashout` honoring IRC §72(t)(2)(A)(v) Rule of 55 and separating 20% IRC §3405(c) mandatory withholding into `cashOutDetails`, and `Plan`-ready `forecastInputs` export (`planning/pension_elections_export.go`) for the baseline winner.

Calculation impact: Additive IRC §72(t) IRA penalty asymmetry, opt-in Rule-of-55 taxable cash-out, and `forecastInputs` export on the new read-only `planning.ComparePensionElections` API; zero changes to `internal/specialist/tax-rules-2026.json` and zero replay delta on existing forecasts, specialist calculators, or saved receipts under `rulesVersion: "2026.7"`.
