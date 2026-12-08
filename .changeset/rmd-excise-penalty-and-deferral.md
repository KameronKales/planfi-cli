---
"planfi-cli": minor
---

Add IRC §4974 RMD shortfall excise penalty (25% standard / 10% timely corrected) and IRC §401(a)(9)(C)(i) first-year April 1 RMD deferral to `compare-rmd-schedule` (`deferFirstRmd` and `actualDistributions`).

Calculation impact: Additive optional fields (`deferFirstRmd`, `actualDistributions`, and `shortfall` on rows/totals). Existing requests that omit these fields produce byte-for-byte identical outputs; saved scenarios with `householdRmd.accounts[].deferFirstRmd: true` now project the Year-1 deferral and Year-2 double RMD instead of returning `status: "unsupported"`.
