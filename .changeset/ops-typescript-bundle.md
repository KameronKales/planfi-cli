---
"planfi-cli": minor
---

Add `planfi ops typescript -all` and `planfi ops typescript -domain DOMAIN` bundled TypeScript declaration generation modes with deduplicated shared `$defs` (such as `Plan`), `OperationMap`, and `OperationName`, and add an optional `OperationMap` generic parameter to `PlanFiClient` in `sdk/typescript/client.ts` for compile-time checked operation calls while preserving single-operation output and untyped client usage.

Calculation impact: None — this change only adds read-only TypeScript declaration generation modes and optional TypeScript SDK generics.
