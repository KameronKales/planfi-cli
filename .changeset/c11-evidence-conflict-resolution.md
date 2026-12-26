---
"planfi-cli": minor
---

Implement C11 7-state evidence quality evaluation (`AssessEvidenceConflicts` and internal transactional helper `assessEvidenceConflictsTx`), `DocumentRef.SHA256` drift detection (including archived documents without filesystem I/O or URI leakage), read-only A1 `SourceRecord.FieldProvenance` projection, and atomic `ResolveEvidenceConflict` enforcing A1 authority precedence, C1/C6 human approval gates, `expectedRevisions` concurrency locks, immutable loser transitions, optional C6 `ChangeProposal` staging without canonical mutation, and zero `modelConfidenceBps` weight (`#1014`, Wave 3 slice of `#937`).

Calculation impact: None. These additive C11 evidence conflict assessment and resolution methods in public package `planning` do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation; existing decision conformance and benchmark behavior remain unchanged.
