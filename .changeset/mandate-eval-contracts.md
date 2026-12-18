---
"planfi-cli": minor
---

Add C5 `EvaluateMandate/v1` Go domain contracts (`EvaluateMandateRequest`, `MandateComplianceSummary`, `MandateAllocationEvaluation`, `MandateRuleDiagnostic`, `MandateRuleEvaluation`, `EvaluateMandateResult`, canonical rule-ID/status constants, and `IsValidMandateRuleID`/`IsValidMandateStatus`), strict `contractjson.Object` decoding and `Canonical()` validation with RFC 6901 JSON Pointer errors, exact rational `math/big` allocation-band drift evaluation (`evaluateMandateAllocationBands` covering worked boundary cases M-3a, M-3b, and M-3c without offsetting drift cancellation), and deterministic 5-rule compliance summary aggregation (`summarizeMandateRules` enforcing `breach > warn > incomplete > pass` precedence and `Complete == (IncompleteCount == 0)`) (`#874`, slice of `#776`).

Calculation impact: None. These additive Go domain contracts and pure evaluation helpers do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation.
