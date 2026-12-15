---
name: planfi-household-migration
description: Use when upgrading a PlanFi database, importing legacy Invest JSON, moving a household between stores or implementing a household storage adapter. Verify the move with a replay and a failed write.
---

# Preserve a household across a storage change

Start with the origin, destination and operation. The SQLite schema version, the legacy input format and the Go storage contract version describe different things. Use the matching section of `docs/storage.md` in the CLI checkout. For rehearsals, give every command an explicit temporary database and synthetic inputs. A bare `data migrate` can discover real files in the user's configuration directory.

| Task | What establishes success |
| --- | --- |
| Import an Invest file or browser backup | Pass an explicit file to `data migrate`. Extract the effective scenario and forecast it. For a browser backup or a legacy plain plan with numeric `stocks.initialValue`, recover the original with `data original SHA256` and compare its bytes with the input. For current typed plan documents, compare the extracted effective inputs and forecast. Retry the import and verify it preserves later edits. A conflicting scenario in a multi-model input should roll back the whole import. |
| Upgrade an existing SQLite schema | Exercise the upgrade from the affected prior version with records in place. Check record values, revisions and the history cursor after reopening. Include a foreign or future database when changing recognition logic. See `internal/storage/db_test.go`. |
| Copy or back up a household | Select the source explicitly. Use `data copy` with an empty destination, or `data backup` with a fresh SQLite filename. Run `data verify` on the destination, then reopen it and repeat a public read there. Compare a relevant financial result and its evidence, such as a forecast opening balance, linked cash month or frozen review. Equal record counts alone cannot detect a changed amount. |
| Introduce a store | Start at `household/store.go` and run the public `household/storetest.Run` suite on an isolated adapter. Check ordered key-component scans across page boundaries, snapshot reads, rollback and ownership of returned bytes. Exercise the adapter through `planning.WithStore` or its registered opener. The engine owns the record formats. |

To rehearse byte recovery from the CLI checkout with the binary on PATH and jq installed, wrap the supplied synthetic plan in a browser backup. Run this in a shell with `set -e` so a failed import or comparison stops the rehearsal.

```sh
trial=$(mktemp -d)
jq '{data:{models:[{id:"trial",name:"Trial",input:.}]}}' examples/plan.json > "$trial/browser.json"
planfi --db "$trial/source.sqlite" data migrate "$trial/browser.json"
digest=$(shasum -a 256 "$trial/browser.json" | cut -d ' ' -f 1)
planfi --db "$trial/source.sqlite" data copy "$trial/destination.sqlite"
planfi --db "$trial/destination.sqlite" data original "$digest" > "$trial/recovered.json"
cmp "$trial/browser.json" "$trial/recovered.json"
```

A useful failure rehearsal interrupts a multi-page copy after some destination writes. Retry against the same destination and compare with the source. The checkout includes runnable checks for that failure, archived originals and SQLite upgrades. Pick the one matching the task.

```sh
go test -count=1 ./cmd/planfi -run '^(TestImportAtomicRoundTrip|TestCopyRollbackAcrossPages)$'
go test -count=1 ./internal/storage
go test -count=1 -v ./cmd/planfi -run '^TestHouseholdBackends$'
go test -race -count=1 ./internal/storage/... ./cmd/planfi -run 'UpgradeCorpus'
```

The PostgreSQL subtest skips unless `PLANFI_TEST_POSTGRES` points to a disposable server whose test role can create databases. Read the per-backend results. Report the source and destination types, the value or revision replayed, and what survived the failed write. Keep household contents and connection credentials out of the report.

## Golden SQLite upgrade & receipt replay corpus

Checked-in immutable synthetic snapshots live under `testdata/upgrade-corpus/`:

- `legacy-pre-v1/budget.sqlite` + `manifest.json`: unversioned pre-v1 Budget database (`user_version = 0`, `application_id = 0`) with legacy tables, triggers, non-round cent records, revision token, `history_start`, and `plan_history` seed cursor.
- `v6-pre-inventory/household.sqlite` + `manifest.json`: intermediate schema v6 database exercising mid-chain upgrades (`007.sql`–`012.sql`) with active/archived scenarios, Budget cash, and dated quote.
- `v0.1.0-schema12/household.sqlite` + `manifest.json`: multi-domain current-schema snapshot populated via public `planning` operations across budget, bank postings/rules/reconciliation, brokerage lots/flows, scenarios/quotes, lender loans/escrow, equity grants, HSA receipts, real estate, reimbursements, and currency records.
- `receipts/`: pinned v6 scenario and v7 inventory+budget-cash receipts plus retired (`v4`, `v5`) and mismatched (`engineVersion`, `taxRulesVersion`) negative-control receipts.

`internal/storage/upgrade_corpus_test.go` (`TestUpgradeCorpusStorage`) and `cmd/planfi/upgrade_corpus_test.go` (`TestUpgradeCorpus`) copy every `.sqlite` snapshot into `t.TempDir()` without mutating checked-in files, verify read-only `storage.Inspect` and `storage.Verify` before upgrade, assert post-upgrade `ops verify-household` and exact-cent Go/CLI parity against each manifest, and verify live/static receipt replay and `incompatible_version` / `invalid_input` boundaries.

### Release freeze checklist

When cutting a minor/major release or adding a new SQLite migration:

1. Preserve existing historical snapshots unchanged and add or refresh the current release snapshot with `go test -count=1 ./cmd/planfi -run '^TestUpgradeCorpus$' -update-upgrade-corpus`.
2. Confirm every `.sqlite` snapshot is compacted with `PRAGMA journal_mode=DELETE; VACUUM;` and has zero `-wal`/`-shm` sidecars, and every JSON manifest/receipt is UTF-8 LF with exact-cent USD strings (no raw JSON floats).
3. Add any new fixture paths to `release-files.txt` and run `python3 scripts/package-release.py --check-sources`.
4. Run `go test -race -count=1 ./internal/storage/... ./cmd/planfi -run 'UpgradeCorpus'` and confirm zero real or personal household data in `testdata/upgrade-corpus/`.
