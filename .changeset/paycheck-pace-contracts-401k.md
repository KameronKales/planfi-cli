---
"planfi-cli": patch
---

Add public `planning.PaycheckPaceRequest`/`PaycheckPaceResult` wire contracts, strict `contractjson.Object` decoding with RFC 6901 pointer validation, fail-closed `requiredTaxTreatments` handling and canonical 6 boundary exclusions, deterministic warning sorting, and the exact-cent 401(k) §402(g)/§414(v)/§603/employer-match forfeiture engine (`planning/paycheck_pace_types.go`, `planning/paycheck_pace_401k.go`) as slice 2 of capability `#755` (`#758`).

Calculation impact: Additive `planning` package types and internal 401(k) pacing helpers only; no existing CLI operation, forecast engine formula, or saved receipt output changes. All existing decision conformance groups and negative controls pass with zero numerical delta.
