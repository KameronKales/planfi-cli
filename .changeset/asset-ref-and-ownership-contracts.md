---
"planfi-cli": minor
---

Add the canonical lossless `planning.AssetRef` reference codec (`account`, `property`, `policy`, `grant`, `other`, `entity`, `doc`) and validated C1 ownership domain contracts (`HouseholdEntity`, `EstateInstrument`, `EstateAppointment`, `OwnershipEdge`, `OwnershipTitle`, `OwnershipShare`, `BeneficiaryDesignations`, `TransferEvidence`, `OwnershipAuditRequest`, `OwnershipAuditResult`, and `OwnershipAuditFinding`) in `planning/` under both default and `-tags planfi_nosqlite` builds.

Calculation impact: None. These additive Go types and validators do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation; all 747 existing decision conformance cases, negative controls, and peer benchmarks remain unchanged.
