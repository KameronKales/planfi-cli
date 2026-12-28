---
"planfi-cli": minor
---

Implement `PLFIBND1` inner-kind discrimination in `internal/storage/backup_crypto.go` (authenticating through EOF and rejecting wrong-kind encrypted payloads in memory before forwarding any plaintext to a destination writer), add streaming `PLFIENC` v1 + `PLFIBND1` bundle encryption/decryption with ADR-0006 byte/member bounds, add a restricted deterministic uncompressed USTAR archive writer/reader, and add strict UTF-8 JSON encode/decode/validation for `FamilyContinuityBundle/v1` manifests (`#1184`, slice of `#804`).

Calculation impact: None (0-cent replay delta; legacy encrypted SQLite backups continue to round-trip unchanged).
