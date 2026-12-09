---
"planfi-cli": patch
---

Add the non-linear 2026 Roth conversion conformance group (`examples/financial-cases/groups/compare-roth-conversions-nonlinear-2026.json`), dual-spouse MFJ multi-owner Form 8606 basis isolation and mid-year/year-end (`month: 6`/`12`) forecast-replay tests in `planning/roth_conversion_test.go`, and the runnable offline/saved-household CLI walkthrough (`docs/walkthroughs/compare-roth-conversions.md`).

Calculation impact: None; locks existing 2026 non-linear Roth conversion boundaries (6% single senior phaseout `$46,745.28`, 12% MFJ two-senior phaseout `$87,232.14`, IRC §86 Social Security torpedo `$6,432.43`, Form 8606 pro-rata basis `$24,437.50`, and Medicare IRMAA 2-year lookback `$12,000.00`), dual-spouse per-owner basis isolation, and mid-year/year-end replay parity without altering engine formulas.
