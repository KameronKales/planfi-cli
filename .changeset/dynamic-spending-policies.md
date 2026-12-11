---
"planfi-cli": minor
---

Add optional dynamic retirement spending policies (`spendingPolicy`) to `assess-spending-paths`, `simulate-spending-paths`, and `saved-spending-paths` (`planning.AssessSpendingPaths`, `planning.SimulateSpendingPaths`, and `(*planning.Household).SimulateSpendingPaths`), supporting Guyton-Klinger `guardrails` (prosperity/capital-preservation bands, cut/raise, real-dollar inflation-freeze rule, optional horizon gate, and floor/ceiling), Variable Percentage Withdrawal (`vpw`), `percent_of_portfolio`, and age-banded `smile` with per-path `minMonthlySpending`, `totalSpendingDelivered`, and `maxSpendingCutPct` outcomes.

Calculation impact: Omitting `spendingPolicy` executes the unchanged fixed-schedule `ReplayWithdrawalSchedule` path and preserves existing `PathSeverityResult`, `SeededSpendingResult`, and `SavedSpendingPathsResult` outputs byte-for-byte. When `spendingPolicy` is supplied, monthly withdrawals are recalculated on annual resets (or age bands for `smile`) and rounded to whole cents (half away from zero) using the same portfolio growth factors and market drawdown math as `ReplayWithdrawalSchedule`.
