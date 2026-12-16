---
"planfi-cli": patch
---

Add shared `VersionedEnvelope[T]`, pure sequential `DecodeVersioned[T]` schema upcasters failing closed with `ErrUnsupportedSchemaVersion`, and transactional `WriteDual`/`TombstoneDual`/`LatestRevision` helpers in `internal/storage/envelope.go` and `planning/envelope.go` as slice 1 of capability `#771` (`#780`).

Calculation impact: Additive storage and `planning` envelope/upcaster primitives only; no existing CLI operation, forecast formula, SQLite schema migration, or saved receipt output changes. Decision conformance (`747 PASS`, `0 FAIL`, `3 UNSUPPORTED`, `16 INSUFFICIENT_INPUT`), negative control, and peer benchmarks pass with zero numerical delta.
