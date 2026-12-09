---
"planfi-cli": minor
---

Add `planfi --json ops compare-inherited-ira`, `planning.CompareInheritedIRA`, and `(*planning.Household).CompareInheritedIRA` to compare inherited Traditional and Roth IRA `minimum_only`, `level_10_year`, and `lump_sum_year_10` withdrawal schedules in exact integer cents under final Treas. Reg. §1.401(a)(9)-5 (TD 10001) and IRS Pub. 590-B Table I.

Calculation impact: This is an additive read-only operation; existing `compare-rmd-schedule`, monthly `ops forecast` receipts, and the legacy `invest calculate inherited-ira` specialist are unchanged. On the bundled sample (`$316,000.00` Traditional IRA, `0` bps return, owner born `1952-06-15`, died `2026-04-01` on RBD, `non_edb` beneficiary born `1972-06-15`), `minimum_only` and `lump_sum_year_10` take exact `$10,000.00` non-recalculated Table I RMDs (`31.6`–`23.6`) in years 1–9 (`2027`–`2035`) and empty `$226,000.00` in year 10 (`2036`), while `level_10_year` withdraws `$31,600.00` per year. Trusts, estates, and pre-2020 deaths return `status: "unsupported"` with structured `unsupportedElections`.
