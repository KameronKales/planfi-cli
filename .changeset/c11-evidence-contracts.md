---
"planfi-cli": minor
---

Add C11 `EvidenceRef/v1`, lossless 15-kind `EvidenceTargetRef` (byte-identical to `AssetRef` / `SourceTargetRef` percent-encoding without mutating `planning/asset_ref.go`), strict RFC 6901 `ValidateEvidenceFieldPath`, exact typed 7-kind `EvidenceValue` with `CanonicalValue` and exact-cent/exact-bps disagreement deltas, deterministic SHA-256 `ComputeEvidenceDigest` and `ComputeExtractionIntakeContentDigest`, 8-profile `ExtractionIntake/v1`, 6-scope `DiscoverMissingEvidence/v1`, conflict assessment/resolution contracts, strict `contractjson.Object` unknown-field rejection, and offline `ValidateNoCredentialMaterial` hygiene in public package `planning` (`#1010`, Wave 1 slice of `#937`).

Calculation impact: None. These additive Go domain contracts, closed enums, digest helpers, and offline credential-hygiene validators do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation; existing decision conformance and benchmark behavior remain unchanged.
