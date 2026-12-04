---
"planfi-cli": minor
---

Expose typed historical retirement backtesting (`ops backtest` / `planning.Backtest`) and specialist calculator execution (`ops calculate` / `planning.Calculate`) through the unified `ops` and `planning` APIs.

Calculation impact: `backtest` and `calculate` delegate to PlanFi's existing historical backtest and specialist calculation engines. Existing `invest backtest`, `invest calculate`, and forecast results are unchanged.
