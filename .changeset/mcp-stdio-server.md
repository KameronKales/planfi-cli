---
"planfi-cli": minor
---

Add the pure-Go stdlib offline stdio MCP server (`planfi [--db TARGET] mcp [--db TARGET] [--allow-writes]`) with JSON-RPC 2.0 transport (`internal/mcp/`), 4 MiB bounded framing, defense-in-depth read-only enforcement (`readOnlyStore` + SQLite `mode=ro` via `planning.OpenReadOnly` / `planning.WithReadOnlyStore`), and typed operation discovery/schema/execution tools (`planfi_ops_catalog`, `planfi_ops_schema`, `planfi_run_op`). Also move read-only `use-budget-cash` `action: "status"` inspection onto `h.db.View` (`invest.InspectBudgetCash`).

Calculation impact: None. No financial formulas, projections, tax rules, or rounding behaviors changed. Executing `use-budget-cash` with `action: "status"` via `h.db.View` produces identical scenario revision, link state, and Budget cash observation results while avoiding write transactions on read-only stores.
