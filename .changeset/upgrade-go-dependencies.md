---
"planfi-cli": patch
---

Upgrade direct Go module dependencies and verify `planfi_nosqlite` isolation and replay continuity:
- `modernc.org/sqlite`: `v1.53.0` → `v1.64.0` (with transitive updates `modernc.org/libc` `v1.73.4` → `v1.80.1`, `modernc.org/memory` `v1.11.0` → `v1.12.1`, `github.com/dustin/go-humanize` `v1.0.1` → `v1.1.0`, `github.com/ncruces/go-strftime` `v1.0.0` → `v1.1.0`).
- `golang.org/x/sys`: `v0.44.0` → `v0.50.0`.
- `github.com/mattn/go-isatty`: `v0.0.20` → `v0.0.24`.
- Verified `planfi_nosqlite` build isolation (`modernc.org/sqlite` absent from `-tags planfi_nosqlite` dependency graph; `TestStore`, `TestPostgresStoreContract`, and `TestWithoutSQLite` pass) and `linux/arm64` binary size delta: standard `31,252,386` → `31,635,561` bytes (`+383,175` bytes / `+1.23%`), `planfi_nosqlite` `25,633,964` → `25,635,924` bytes (`+1,960` bytes / `+0.01%`).

Calculation impact: None. No financial calculation algorithms, tax/RMD rules, public Go/JSON schemas, or SQLite migrations changed; decision conformance (506 PASS / 0 FAIL / 3 UNSUPPORTED / 8 INSUFFICIENT_INPUT), peer benchmarks, and saved-household/receipt replay checks are unchanged.
