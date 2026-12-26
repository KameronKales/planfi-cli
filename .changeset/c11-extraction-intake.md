---
"planfi-cli": minor
---

Implement C11 provider-independent 8-profile `ExtractionIntake/v1` contract (`IntakeDocumentExtraction`, bi-temporal `GetExtractionIntake`, and filtered `ListExtractionIntakes`) in public package `planning`, enforcing `DocumentKind` <-> `ExtractionDocumentProfile` compatibility, strict `unverified_extraction` / `unverified` persistence regardless of `modelConfidenceBps`, zero canonical household mutation, optional C6 `ChangeProposal` staging via `stageChangeProposalTx` with RFC 6901 `DiffPreview`, strictly read-only A1 `previewNormalizedBatch` (`DryRun: true`, `applied: false`) via `evaluateIngestNormalizedBatchTx`, exact duplicate replay idempotency, cross-intake fact deduplication, incremental `expectedRevision` updates, immediate conflict surfacing via `assessEvidenceConflictsTx`, `dryRun: true` zero-write preview inside `h.db.View`, and atomic rollback (`#1015`, Wave 4 slice of `#937`).

Calculation impact: None. These additive C11 document extraction intake methods in public package `planning` do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation; existing decision conformance and benchmark behavior remain unchanged.
