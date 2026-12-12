---
"planfi-cli": minor
---

Add portable SHA-256-verified `HouseholdSnapshot/v1` JSON household export and import (`planfi data export` / `planfi data import`, `storage.ExportSnapshot` / `storage.ImportSnapshot`) compatible with both standard and `-tags planfi_nosqlite` builds across memory, SQLite, and PostgreSQL stores. File exports enforce private permissions (`0600` on Unix, protected ACL on Windows) without clobbering existing files, and imports enforce a 64 MiB size cap, strict JSON/checksum/reference validation, foreign-key insertion order, and atomic rollback on error or non-empty targets.

Calculation impact: None. No planning, tax, or projection formulas changed; all 723 supported financial conformance cases and 21-collection round-trip forecast/review replays produce identical results.
