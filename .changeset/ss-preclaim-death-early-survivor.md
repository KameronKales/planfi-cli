---
"planfi-cli": minor
---

Support pre-claim worker death (accrued DRCs) and early survivor claiming (ages 60 through survivor FRA) under SSA POMS RS 00615.301, RS 00615.320, and RS 00615.704 in `compare-social-security-claiming` and `planning.CompareSocialSecurityClaiming`.

Calculation impact: Previously unsupported pre-claim death (`death_before_both_claims`) and age 60 to `< survivorFRA` (`survivor_below_fra`) claiming pairs now compute statutory survivor benefits and complete 81-pair grids with valid `bestPair` and `forecastInputs`. For a 1964-01-02 couple with $3,000/$1,000 PIAs where Spouse A dies at age 68 (`2032-01`) before claiming at 70 and Spouse B lives to 90 (`2054-01`), accrued DRCs yield a $3,240.00/mo survivor base ($905,760.00 lifetime for 68/62 and 70/62). Surviving spouses aged `60y0m` to `< survivorFRA` receive the statutory linear reduction (`71.5%` to `100%`) capped by RIB-LIM when the deceased claimed early (`< 60` remains `unsupported` with `survivor_below_min_age`). Existing post-claim, post-FRA claiming pairs are unchanged.
