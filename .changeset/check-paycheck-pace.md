---
"planfi-cli": minor
---

Add the `check-paycheck-pace` mid-year paycheck tax-withholding drift and 401(k)/HSA contribution-pace capability's independent decision conformance suite (`examples/financial-cases/groups/check-paycheck-pace.json`, pinning Cases A/A2, B, C1/C2/C3, D, E1/E2/E3, F, and fail-closed `unsupported` with exact cent assertions), offline documentation in `docs/operations-forecasts.md` and `docs/invest-roth-workplace.md`, embedded runnable walkthrough `docs/walkthroughs/check-paycheck-pace.md` (`planfi guide example check-paycheck-pace`), and `release-files.txt` manifest coverage across `#755` (including the SECURE 2.0 §109 super catch-up citation fix in `internal/specialist/tax-rules-2026.json`).

Calculation impact: additive read-only operation; zero replay delta on existing forecasts.
