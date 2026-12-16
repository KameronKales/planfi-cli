---
"planfi-cli": patch
---

Upgrade direct Go module dependencies and verify `planfi_nosqlite` isolation, encrypted backup interoperability, and replay continuity (#744):
- `golang.org/x/crypto`: `v0.61.0` → `v0.62.0` (runtime dependency used for RFC 9106 Argon2id key derivation in `PLFIENC` v1 encrypted household backups).
- `github.com/google/jsonschema-go`: `v0.4.3` → `v0.4.4` (test-contract dependency used for Draft 2020-12 operation schema validation).
- Verified `planfi_nosqlite` build isolation (`modernc.org/*` and `github.com/google/jsonschema-go` absent from `-tags planfi_nosqlite` dependency graph; `TestStore` and `TestWithoutSQLite` pass) and `linux/arm64` binary size delta: standard `37,200,721` → `37,200,721` bytes (`0` bytes / `0.00%`), `planfi_nosqlite` `31,112,967` → `31,112,967` bytes (`0` bytes / `0.00%`).
- Verified cross-binary `PLFIENC` v1 encrypted backup interoperability (`x/crypto v0.61.0` backup restores cleanly with identical `verify-household` output under `x/crypto v0.62.0`; wrong passphrases rejected without leakage).

Calculation impact: None. No production Go code, financial calculation algorithms, tax/RMD rules, public Go/JSON schemas, or SQLite migrations changed; decision conformance (747 PASS / 0 FAIL / 3 UNSUPPORTED / 16 INSUFFICIENT_INPUT), peer benchmarks, and saved-household/receipt replay checks are unchanged.
