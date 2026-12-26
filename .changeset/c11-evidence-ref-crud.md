---
"planfi-cli": minor
---

Add C11 `EvidenceRef/v1` C0 CRUD (`SaveEvidenceRef`, current and bi-temporal `asOf` `GetEvidenceRef`, `ListEvidenceRefs`, `ArchiveEvidenceRef`), explicit human verification/rejection (`VerifyEvidenceRef`), 15-kind target validation (including pending C6 `ChangeProposal` create targets), C2 `DocumentRef.SHA256` snapshotting with URI non-leakage, A1 `DataSource` `authorityRank` hydration via `resolveBindingAuthorityTx`, strict automated-extraction and model-confidence isolation, and the reusable `stageChangeProposalTx` helper in public package `planning` (`#1013`, Wave 2 slice of `#937`).

Calculation impact: None. These additive C0 provenance persistence methods and the internal `stageChangeProposalTx` refactor preserve 100% of existing `StageChangeProposal` semantics and do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation; existing decision conformance and benchmark behavior remain unchanged.
