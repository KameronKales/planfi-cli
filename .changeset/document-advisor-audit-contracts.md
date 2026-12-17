---
"planfi-cli": minor
---

Add validated C2 household document provenance (`DocumentRef`, `DocumentKind` including `capital_improvement`, `POAType`), trusted advisor (`AdvisorContact`, `AdvisorRole`), C1-convention CRUD request types, document freshness (`CheckDocumentsRequest`/`Result`/`Requirement`/`Row`), metadata-only cross-domain audit log (`AuditLogTargetRef`, `AuditLogEntry`, `AuditLogRequest`/`Result`), and pure string-only portable `file:///` local URI validation in `planning/` under both default and `-tags planfi_nosqlite` builds.

Calculation impact: None. These additive Go domain contracts and string-only validators do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation.
