---
"planfi-cli": minor
---

Fix `ops backtest` / `planning.Backtest` error propagation by switching from `History.Backtest` to `History.BacktestJSONContext` and `History.ReplayWithdrawalSchedule`, and add optional `includeMaxSafeSpending`, `safeSpendingFundingShare`, `includeWindows`, and dated `withdrawals[]` inputs alongside additive `BacktestSummary` fields (`survivalRate`, `confidence95Years`, `confidence99Years`, `safeSpendingFundingShare`, `maximumSafeAnnualSpending`, `cohortPercentiles`, `history` SHA-256 provenance, and optional `windows[]`).

Calculation impact: Existing `BacktestSummary` metrics are numerically unchanged on valid inputs and now match `invest backtest` to the exact cent across flat, crash, bond-allocated, fee-adjusted, and SWR fixtures. For example, on a 12-month flat 0% real return series with $1,200.00 balance and $1,200.00 annual spending, `survivalRate` is 100%, `failureRate` is 0%, `cohortPercentiles` are all $0.00, and `maximumSafeAnnualSpending` is $1,200.00; on a 3-month `[0, 0, -0.5]` series with $200.00 balance and `withdrawals: [$100.00, $100.00]`, 1 of 2 windows is funded (`survivalRate` 50%, `failureRate` 50%, hardest-window shortfall $50.00). Context cancellation, bond-return mismatches, and numeric/cent-resolution overflows now return accurate typed errors rather than misreporting insufficient history.
