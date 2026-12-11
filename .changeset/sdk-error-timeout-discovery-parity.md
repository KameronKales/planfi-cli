---
"planfi-cli": minor
---

Expand the zero-dependency TypeScript (`sdk/typescript/client.ts`) and Python (`sdk/python/planfi_client.py`) SDKs with full `apiVersion: 1` error metadata (`source`, `line`, `column`, and `PlanFiErrorCode`), `PLANFI_BIN` binary discovery, `version()` and `hasOperation()` / `has_operation()` capability checks, `schema(..., { result: true })` / `schema(..., result=True)`, per-call timeout and `AbortSignal` cancellation without orphan processes, and multi-currency helpers (`CurrencyValue`, `StatementQuote`, `currencyAmount` / `currency_amount`, `unitPrice` / `unit_price`, and Python `TypeGuard` narrowing on `is_known`).

Calculation impact: The SDKs are thin transport wrappers around `planfi --json ops`. No financial calculations or wire formats change.
