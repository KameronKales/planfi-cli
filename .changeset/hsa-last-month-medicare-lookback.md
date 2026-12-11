---
"planfi-cli": minor
---

Add opt-in IRC §223(b)(8) last-month rule/testing period (`lastMonthRule`) and 6-month retroactive Medicare Part A lookback (`medicarePartAEffectiveMonth`) to `compare-hsa-strategy`.

Calculation impact: When `lastMonthRule` is omitted and `medicarePartAEffectiveMonth` is omitted, existing monthly proration and JSON outputs remain byte-for-byte unchanged. When `lastMonthRule` (`eligibleDec1: true`) is supplied for a Dec-1-only 2026 self-only HDHP enrollee (`firstYearEligibleMonths: 1`, `$1,000` employer + `$3,400` employee, 24% ordinary rate), Year 1 `statutoryLimit` increases from `$366.66` (`floor($4,400 * 1 / 12)`) to `$4,400.00`, with `$0.00` recapture when `satisfiesTestingPeriod: true` or Year 2 `testingPeriodRecapture: "$4033.34"`, `testingPeriodIncomeTax: "$968.00"`, and `testingPeriodPenalty: "$403.33"` (10% IRC §223(b)(8)(B)(i)) when `satisfiesTestingPeriod: false`. When `medicarePartAEffectiveMonth` (`1`–`12`) is supplied, 6-month retroactive Part A lookback applies clamped at the age-65 month (e.g., age-66 enrollment in October month 10 starts Part A retroactively in April, yielding 3 eligible months and `$1,350.00` self-only+catch-up room; age-65 enrollment in April month 4 clamps at January of age 65, preserving all 12 months at age 64).
