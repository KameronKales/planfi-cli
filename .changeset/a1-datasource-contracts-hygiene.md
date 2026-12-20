---
"planfi-cli": minor
---

Add A1 `DataSource/v1`, lossless `SourceTargetRef` (8 canonical target kinds matching `AssetRef` percent-encoding without mutating `AssetRefKind`'s 7 invariants), `AccountSourceBinding/v1`, `SyncCoverage/v1`, `AssessSourceCoverage/v1`, `SourceRecord/v1`, C11-compatible `FieldProvenanceEntry` and `IngestItemConflict`, `IngestNormalizedBatch/v1` contracts, and offline fail-closed `ValidateNoCredentialMaterial` secret/credential hygiene composing `ValidateNoSecretMaterial` in public package `planning` (`#950`, Wave 1 slice of `#928`).

Calculation impact: None. These additive Go domain contracts, closed enums, and offline credential-hygiene validators do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation; all 920 passing decision conformance cases (0 failed, 21 unsupported, 39 insufficient input), negative control checks, and peer benchmarks remain unchanged.
