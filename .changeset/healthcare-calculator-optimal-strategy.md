---
"planfi-cli": patch
---

Fix legacy `invest calculate healthcare-calculator` contradiction where `summary.optimalStrategy` could disagree with `strategies[].isRecommended`, ensuring exactly one lowest-net-cost strategy is marked `isRecommended: true` and matches `summary.optimalStrategy`. Document `ops compare-healthcare-bridge` as the authoritative typed replacement in `docs/invest-retirement-tax.md`.

Calculation impact: Fixes `summary.optimalStrategy` and `strategies[].isRecommended` consistency in legacy `healthcare-calculator`; all projection rows, premiums, subsidies, and `ops compare-healthcare-bridge` calculations are unchanged.
