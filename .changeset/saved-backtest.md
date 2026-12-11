---
"planfi-cli": minor
---

Add `ops saved-backtest` (`domain: "scenarios"`, `householdAccess: "read"`) and `(*planning.Household).Backtest` to run rolling chronological historical retirement backtests directly against a saved household scenario's effective liquid net worth (including linked Budget cash, saved quotes, and optional `accountIds` with `expectedRevisions`/`expectedSourceVersion`), stored household `data history` (or bundled Shiller returns), and constant or `scenario_net` withdrawal schedules, with parity verified across `memory`, `sqlite`, and `postgres` stores.

Calculation impact: `saved-backtest` adds a new read-only saved-household backtesting operation and does not alter existing standalone `ops backtest`, `invest backtest`, `saved-spending-paths`, or forecast calculations. On a synthetic 4-month history `[0, 0, 0, -0.5]` with `$155,000.00` opening liquid net worth (`$150,000.00` selected brokerage account plus `$5,000.00` scenario cash) and `$2,000.00/mo` `scenario_net` withdrawals (`$36,000.00/yr` spending minus `$12,000.00/yr` Social Security) over 3 months, the 2 rolling windows yield a hardest-window ending reserve of `$73,500.00`; linking `$20,000.00` Budget cash raises opening liquid net worth to `$170,000.00` and the hardest-window ending reserve to `$81,000.00`.
