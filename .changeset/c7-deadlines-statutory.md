---
"planfi-cli": minor
---

Add C7 `HouseholdDeadlines/v1` Go domain contracts (`RMDOwnerInput`, `HouseholdDeadlinesRequest`, `HouseholdDeadlinesResult`, `HouseholdDeadlineItem`, `DeadlineCategoryCount`, and the 10 canonical deadline category constants) with strict `contractjson.Object` validation (`from <= through`, maximum 1827-day window, optional `asOf` defaulting to `from`, `estateReviewIntervalYears` in `1..10` defaulting to `3`, and `includeStatutoryDefaults` defaulting to `true`), plus pure deterministic federal statutory calendar rules for IRC §6654(c)(2)/§7503 estimated tax installments (with weekend and District of Columbia legal holiday roll-forward including DC Emancipation Day and MLK Day), IRC §401(a)(9) & SECURE 2.0 §107 RMD deadlines (age 72/73/75 thresholds, April 1 `first_year_rbd` vs December 31 `annual_rmd`, and IRS Pub. 590-B Table III exact-cent calculations), and 45 CFR §155.410(e)(4) ACA / 42 CFR §422.62(a)(2) Medicare AEP open-enrollment cutoffs (`#920`, slice of `#778`).

Calculation impact: None for existing operations (0-cent replay delta on Budget, Review, RMD schedules, and Invest forecasts). Adds additive pure statutory deadline helpers verified against C7 Worked Case 3 boundaries (`2026-06-15`, `2028-04-18`, `2029-01-16`, `$265,000.00 / 26.5 = $10,000.00` first RBD `2027-04-01`, and adjacent `1954-06-10` zero-2026 boundary).
