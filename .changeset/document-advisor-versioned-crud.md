---
"planfi-cli": minor
---

Add transactional versioned `DocumentRef` and `AdvisorContact` CRUD methods (`SaveDocumentRef`, `GetDocumentRef`, `ListDocumentRefs`, `ArchiveDocumentRef`, `SaveAdvisorContact`, `GetAdvisorContact`, `ListAdvisorContacts`, `ArchiveAdvisorContact`) on `(*planning.Household)` using C0 `VersionedEnvelope[T]`, `storage.WriteDual`, `storage.TombstoneDual`, and `storage.LatestRevision`, enforcing single-winner optimistic revision concurrency, guarded no-ops without revision noise, attestation-reset on `uri`/`sha256` updates without a fresh explicit `verifiedAt`, transactional active native (`account:`, `property:`, `grant:`, `entity:`) and `doc:` link resolution while preserving declared `policy:`/`other:` refs and historical links to archived records, reserved archived IDs, and Memory/SQLite/PostgreSQL store parity with Budget opening-cash non-interference (slice 3 of capability `#773`, `#799`).

Calculation impact: None. Adds pure household document metadata and advisor contact persistence with zero changes to investment forecast, tax, withdrawal, or budget calculation formulas; all existing decision conformance cases, negative controls, and peer benchmarks remain unchanged.
