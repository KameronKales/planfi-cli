---
"planfi-cli": minor
---

Add official thin, zero-dependency TypeScript (`sdk/typescript/client.ts`) and Python (`sdk/python/planfi_client.py`) subprocess client SDKs wrapping `planfi --json ops`, `apiVersion: 1` envelope validation, `Observation<T>` helpers, and structured `PlanFiError` (`code`, `pointer`, `path`).

Calculation impact: The SDKs are thin transport wrappers around `planfi --json ops`. No financial calculations or wire formats change.
