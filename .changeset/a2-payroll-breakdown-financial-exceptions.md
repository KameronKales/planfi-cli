---
"planfi-cli": minor
---

Add additive `planning.PayrollSourceBreakdown` on A1 `planning.SourceRecord` (`SourceRecordSchemaVersion = 1`, populated automatically during `IngestNormalizedBatch` payroll ingestion) and additive `planning.FinancialExceptionDetail` with deterministic `ValidateExceptionFingerprint`-compatible `recon:*` fingerprints (`FormatReconciliationExceptionFingerprint`) on C6 `planning.ExceptionState` (`ExceptionStateSchemaVersion = 1`), plus matching storage verification checks (`#1003`, Wave 1 foundation slice of `#929`).

Calculation impact: Existing financial calculations, forecasts, legacy payroll `SourceRecord` rows without `PayrollBreakdown`, non-financial `ExceptionState` rows, and `OpportunityBrief` quiet-mode suppression are 100% unchanged (verified by all 1,018 passing conformance cases, negative controls, peer benchmarks, and byte-identical `OpportunityBrief` quiet-mode regression tests). When payroll observations are ingested via `IngestNormalizedBatch`, itemized `PayrollSourceBreakdown` enforces exact-cent conservation (`grossPay - sum(itemized deductions) == netPay`, `netPay == SourceRecord.Amount`, nonnegative amounts) and retains `preTaxRetirement`, `rothRetirement`, and `hsaContribution` for downstream cross-account reconciliation without altering any existing calculation outputs.
