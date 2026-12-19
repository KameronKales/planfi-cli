---
"planfi-cli": minor
---

Add validated C6 `ChangeProposal/v1` Go domain contracts (`ChangeProposalSchemaVersion`, `ChangeProposalMaxOperations`, `ChangeProposalStatus`, the 16 authoritative C1–C5 C0 target op constants and lookup helpers, `ChangeProposalOperation`, `CommittedProposalRevision`, `ChangeProposal`, `ChangeProposalFieldChangeKind`, `ChangeProposalFieldChange`, `ChangeProposalOperationAction`, `ChangeProposalOperationDiff`, `ChangeProposalValidationError`, `ChangeProposalDiffPreview`, `StageChangeProposalRequest`/`Result`, `PreviewChangeProposalRequest`, `GetChangeProposalRequest`, `ListChangeProposalsRequest`, `CommitChangeProposalRequest`/`Result`, and `RejectChangeProposalRequest`) with strict `contractjson.Object` decoding, archive payload/revision enforcement, mutually exclusive terminal metadata invariants, offline `ValidateNoSecretMaterial` secret scanning, and the pure deterministic RFC 6901 leaf-level JSON diff engine `computeCanonicalFieldChanges` (`#894`, slice of `#777`).

Calculation impact: None. These additive Go domain contracts, input validators, and pure JSON diff helpers do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation.
