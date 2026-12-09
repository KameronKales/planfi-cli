---
"planfi-cli": minor
---

Support opt-in multi-year `freeze_2026` ACA Marketplace coverage (`futureRulesPolicy: "freeze_2026"` and `annualPremiumInflationBps` in `0..2500`) on `householdRmd.marketplaceCoverage` in monthly `ops forecast` and `saved-forecast`, with exact-cent December reconciliation parity to `compare-healthcare-bridge`.

Calculation impact: Additive optional fields on `householdRmd.marketplaceCoverage`. Existing 2026-only plans produce identical outputs; 2027+ coverage continues to be rejected unless `futureRulesPolicy: "freeze_2026"` is explicitly set.
