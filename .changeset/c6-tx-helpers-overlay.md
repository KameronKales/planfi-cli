---
"planfi-cli": patch
---

Extract package-internal transaction-level `save*Tx` and `archive*Tx` helpers across all 8 C1–C5 C0 domains (`HouseholdEntity`, `EstateInstrument`, `OwnershipEdge`, `DocumentRef`, `AdvisorContact`, `OtherAsset`, `InsurancePolicy`, and `HouseholdMandate`) operating on `household.Writer`, and add the copy-on-write in-memory `overlayReaderWriter` for zero-write dry-run simulation across intra-batch dependencies (`#895`, slice of `#777`).

Calculation impact: None. This strictly behavior-preserving internal refactor and additive in-memory `household.Writer` overlay do not alter any existing financial calculation, tax/RMD formula, storage schema, or public CLI/Go API contract. Decision conformance (`883 PASS`, `0 FAIL`, `16 UNSUPPORTED`, `34 INSUFFICIENT_INPUT`), negative control gate, and peer benchmarks pass with zero numerical delta.
