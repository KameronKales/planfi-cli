---
"planfi-cli": minor
---

Support opt-in multi-year `freeze_2026` ACA Marketplace coverage in monthly `ops forecast` and `ops saved-forecast` (`householdRmd.marketplaceCoverage.futureRulesPolicy: "freeze_2026"` and optional `annualPremiumInflationBps` in `[0, 2500]`), reconciling every covered calendar year in December using the shared exact integer-cent rational compounding and statutory contribution helpers from `compare-healthcare-bridge`. Also forward saved-scenario `futureRulesPolicy` and `annualPremiumInflationBps` defaults into `ops compare-healthcare-bridge` when not overridden inline.

Calculation impact: Existing 2026-only plans without `futureRulesPolicy` are unchanged, and 2027+ coverage windows remain rejected unless `futureRulesPolicy: "freeze_2026"` is explicitly elected. With `futureRulesPolicy: "freeze_2026"` and `annualPremiumInflationBps: 500` on the `$1,221.30`/mo CA single age-60 household (`$62,600` MAGI), 2027 bills `$1,282.37`/mo (`$15,388.44`/yr), reconciles `$9,153.48` federal credit and `$6,234.96` net premium in December 2027, and matches `ops compare-healthcare-bridge` to the exact cent across 24+ months.
