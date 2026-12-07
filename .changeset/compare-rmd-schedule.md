---
"planfi-cli": minor
---

Add `planfi --json ops compare-rmd-schedule` and `planning.CompareRMDSchedule` to compare multi-year baseline required minimum distributions against dated Qualified Charitable Distributions across traditional IRA and workplace pre-tax retirement accounts, with IRS Pub. 590-B Table III / Joint-Life Table II divisor lookups, SECURE 2.0 start ages, 2026 `$111,000.00` aggregate per-owner QCD limits, and explicit `unsupportedElections` reporting.

Calculation impact: This is an additive read-only operation; existing plans, monthly `ops forecast` receipts, `householdRmd` calculations, and the legacy `invest calculate rmd-projection` specialist are unchanged (verified by sharing the same IRS lifetime tables and `Age70AndHalf` month-end clamp). On the bundled 2026–2027 sample (owner born 1953-01-02, $265,000.00 IRA, 0 bps return, $4,000.00 QCD on 2026-01-01), 2026 uses Table III divisor 26.5 ($10,000.00 gross RMD, $4,000.00 applied QCD, $6,000.00 taxable RMD, $255,000.00 close), 2027 uses divisor 25.5 ($10,000.00 gross RMD, $245,000.00 close), and two-year taxable RMD totals are $20,000.00 baseline versus $16,000.00 with the QCD.
