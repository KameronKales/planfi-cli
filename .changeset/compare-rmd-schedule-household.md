---
"planfi-cli": minor
---

Connect `compare-rmd-schedule` to saved household retirement accounts and saved Qualified Charitable Distribution (QCD) history via the new read-only `(*planning.Household).CompareRMDSchedule` method and optional `scenarioId`, `ownerId`, `accountIds`, and `includeSavedQcds` request fields (`householdAccess: "read"`), while keeping standalone inline calls 100% backward-compatible without opening or creating `--db`.

Calculation impact: None for existing inline `planning.CompareRMDSchedule` or `planfi --json ops compare-rmd-schedule` callers (`RMDScheduleResult` and core IRS Pub. 590-B / 2026 QCD math are unchanged). Saved-household calls execute the same core engine in a single read-only transaction with exact prior-December-31 statement matching, SECURE 2.0 designated Roth 401(k) subtraction, exact `YYYY-MM-DD` owner birth-date resolution, and deterministic `not_found` / `invalid_input` RFC 6901 error pointers.
