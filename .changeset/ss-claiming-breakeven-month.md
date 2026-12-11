---
"planfi-cli": minor
---

Add nullable `breakEvenVsEarliestMonth` (`YYYY-MM` or `null`) to each complete `SocialSecurityClaimingRow` in `compare-social-security-claiming` and verify saved-scenario claiming parity across memory, SQLite, and PostgreSQL stores.

Calculation impact: Additive only; existing `lifetimeBenefits`, `presentValue`, `periods`, `bestPair`, and `forecastInputs` values are unchanged. On the bundled synthetic married household (both born January 2, 1964, PIAs $3,000.00 and $1,000.00, deaths January 2044 and January 2055), `70/62` breaks even against `(62, 62)` in `2045-02` at 0% real discount (`2051-08` at 3%), `70/66` breaks even in `2044-10` at 0% (`2052-02` at 3%), `(62, 62)` reports `2026-01`, and shortening Spouse B's death to `2045-02` (before overtaking) yields `null`.
