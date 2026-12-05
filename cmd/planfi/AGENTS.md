# CLI Binary & Integration Test Guidelines

## Subprocess & Storage Isolation
- Exercise real CLI entry points (`cmd/planfi`) using synthetic households in `t.TempDir()` or an explicit temporary `--db FILE`; never read or write the user's default household database path.
- Keep `cmd/planfi/VERSION` synchronized with `package.json` via Changesets (`npm run version:cli`); never bump it manually out of band.

## Cross-Platform & Build-Tag Coverage
- Verify storage changes across memory, SQLite, and PostgreSQL (`PLANFI_TEST_POSTGRES`) adapters in `cmd/planfi/store_test.go`.
- Keep SQLite-free build isolation intact (`-tags planfi_nosqlite`) and avoid Unix-only path or shell assumptions in integration tests.

## Focused Verification
```sh
go test ./cmd/planfi -run '^TestTypedOperationsWire$' -count=1
go test -tags planfi_nosqlite ./household/... ./cmd/planfi -run '^(TestPostgresStoreContract|TestStore|TestWithoutSQLite)$'
```
