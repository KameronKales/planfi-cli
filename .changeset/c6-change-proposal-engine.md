---
"planfi-cli": minor
---

Implement the C6 `ChangeProposal` dry-run overlay validation, deterministic RFC 6901 `diffPreview`, and atomic 16-operation commit/reject engine (`(*Household).StageChangeProposal`, `PreviewChangeProposal`, `GetChangeProposal`, `ListChangeProposals`, `CommitChangeProposal`, and `RejectChangeProposal`) dispatching all 16 C1–C5 C0 `save-*`/`archive-*` verbs with exact payload decoding, `targetRef.keyParts` enforcement, intra-batch `sourceDocumentRefId` and `approvedBy` bootstrapping, provenance stamping (`proposalId`, `sourceDocId`, `actorEntityId`), 100% mid-batch rollback on failure, bi-temporal `asOf` queries, and Memory/SQLite/PostgreSQL parity (`#900`, slice of `#777`).

Calculation impact: None. Staging, previewing, committing, rejecting, reading, or listing `ChangeProposal` records causes 0-cent replay delta on existing Budget, Review, and Forecast calculations.
