# Storage Package Guidelines

## Household Store Contract
- Uphold the transactional `household.Store` contract across memory, SQLite, and PostgreSQL adapters: malformed or failed writes must roll back atomically without partial state.
- Preserve optimistic concurrency `revision_conflict` semantics on stale revisions; never silently overwrite concurrent updates.
- Always test against temporary databases (`t.TempDir()` or explicit temp `--db FILE`); never touch the user's default household database path.

## SQLite Migrations & Build Isolation
- For any SQLite schema upgrade, append the next ordered SQL migration in `internal/storage/db.go` and add an upgrade-path test from an older schema in `internal/storage/db_test.go`.
- Preserve `planfi_nosqlite` build-tag isolation so `modernc.org/sqlite` is never pulled into SQLite-free builds.
- Exercise PostgreSQL adapter changes with `PLANFI_TEST_POSTGRES` when a test server is available.

## Focused Verification
```sh
go test ./internal/storage -run '^TestUpgradeLegacyThenVersionOne$' -count=1
go test -tags planfi_nosqlite ./household/... ./cmd/planfi -run '^(TestPostgresStoreContract|TestStore|TestWithoutSQLite)$'
```
