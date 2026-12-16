---
"planfi-cli": patch
---

Upgrade direct Go module dependencies and verify `planfi_nosqlite` isolation, encrypted backup interoperability, and replay continuity (#744):
- `golang.org/x/crypto`: `v0.61.0` → `v0.62.0` (runtime dependency used for RFC 9106 Argon2id key derivation in `PLFIENC` v1 encrypted household backups).
- `github.com/google/jsonschema-go`: `v0.4.3` → `v0.4.4` (test-contract dependency used for Draft 2020-12 operation schema validation).
- Verified `planfi_nosqlite` build isolation (`modernc.org/*` and `github.com/google/jsonschema-go` absent from `-tags planfi_nosqlite` dependency graph; full `go test -tags planfi_nosqlite ./cli/... ./internal/storage/... ./planning/... -count=1` plus `TestStore` and `TestWithoutSQLite` pass with build-aware SQLite test guards keeping memory-backed and backend-independent coverage active) and `linux/arm64` binary size delta against `main`: standard `37,303,307` → `37,303,163` bytes (`-144` bytes / `-0.00%`), `planfi_nosqlite` `31,214,377` → `31,214,289` bytes (`-88` bytes / `-0.00%`).
- Verified cross-binary `PLFIENC` v1 encrypted backup interoperability (`x/crypto v0.61.0` backup restores cleanly with identical `verify-household` output under `x/crypto v0.62.0`; wrong passphrases rejected without leakage).

Calculation impact: None. No production Go code, financial calculation algorithms, tax/RMD rules, public Go/JSON schemas, or SQLite migrations changed; decision conformance (747 PASS / 0 FAIL / 3 UNSUPPORTED / 16 INSUFFICIENT_INPUT), peer benchmarks, and saved-household/receipt replay checks are unchanged.
