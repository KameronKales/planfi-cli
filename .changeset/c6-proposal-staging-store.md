---
"planfi-cli": minor
---

Add Layer 2 `storage.ProposalStagingStore`, `storage.OpenProposalStagingStore`, and `planning.OpenProposalStaging` enforcing a strict storage-layer writer fence permitting `Put` exclusively on `v1/changeproposal` and `v1/changeproposalrev` while failing closed with `ErrWriteNotPermitted` (and rolling back the full transaction) on all canonical writes, all `Delete` calls, and missing or empty SQLite files across SQLite v19, PostgreSQL, Memory, custom registered schemes, and `-tags planfi_nosqlite` (`#901`, slice of `#777`).

Calculation impact: None. The proposal-staging store wrapper only enforces write-collection boundaries and causes 0-cent replay delta on existing Budget, Review, and Forecast calculations.
