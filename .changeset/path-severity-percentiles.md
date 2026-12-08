---
"planfi-cli": minor
---

Add deterministic nearest-rank `unpaidPercentiles` (`p50`, `p90`, `p95`), `endingBalancePercentiles` (`p10`, `p50`, `p90`), and optional `firstShortfallMonth` (`earliest`, `p10`, `median`, `latest`, omitted when `failedCount == 0`) to `PathSeverityResult` across `assess-spending-paths`, `simulate-spending-paths`, and `saved-spending-paths`.

Calculation impact: Additive summary fields only; existing `PathSeverityResult` fields and seeded return path replay are byte-identical to prior releases.
