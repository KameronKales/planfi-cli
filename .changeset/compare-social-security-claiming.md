---
"planfi-cli": minor
---

Add `planfi --json ops compare-social-security-claiming` and `planning.CompareSocialSecurityClaiming` to compare married-couple Social Security claiming dates (ages 62–70) with statutory spousal top-ups, delayed retirement credits, RIB-LIM survivor step-ups, real present-value ranking, explicit unsupported-election reporting, and a ready-to-merge `forecastInputs` handoff for `ops forecast`.

Calculation impact: This is an additive read-only operation; existing plans, forecasts, receipts and the legacy `social-security-optimizer.optimizeClaiming` routine are unchanged. For two workers born January 2, 1964 with $3,000.00 and $1,000.00 PIAs dying January 2044 and January 2055, claiming 70/62 totals $1,148,640.00 ($700/mo, then $4,920/mo joint, then $3,720/mo survivor) and the 81-pair zero-discount winner 70/66 totals $1,154,052.00 ($933 + $500 living, then $3,719/mo survivor after separate per-component SSA dollar rounding).
