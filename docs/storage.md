# Local data and migration

New installations store Invest scenarios, quotes, Budget records and Budget change history in `planfi/planfi.sqlite` under the operating system’s user configuration directory. If the new file is absent and the previous default `budget/budget.sqlite` exists, both apps use and upgrade that database in place. Run `planfi data list` to see the active path and schema version.

Set `PLANFI_DB` to choose a shared database for all commands, or pass `-db FILE` immediately after `data`, `invest` or `budget`. If you previously used a custom Budget path, continue selecting it with either option.

## Bring over existing data

```sh
planfi data migrate
planfi data list
planfi invest
```

With no arguments, the converter looks for the previous Invest files `planfi/plan.json` and `planfi/prices.json` in the configuration directory. It reads the originals and imports all present files in a single transaction. Use explicit paths for other files.

```sh
planfi data migrate -plan baseline -prices prices.json saved-plan.json
planfi data migrate browser-backup.json
planfi invest start -plan baseline
planfi invest forecast @baseline
```

A plain plan defaults to the ID `default`. Browser models retain their IDs and names. The converter verifies model inputs and preserves additional fields. A conflicting scenario ID or price rolls back the entire import. An identical file imported again for the same destination is skipped, including after you edit the imported scenario. To try the conversion on a new database, use `planfi data -db trial.sqlite migrate saved-plan.json`.

An imported browser backup also keeps an exact copy of the original export, including snapshots, net worth history, properties and preferences. To export a scenario’s current effective inputs, run `planfi invest extract @baseline`. To recover the original browser export, run `planfi data original SHA256` using a hash from `planfi data list`. Both commands write to standard output.

## Back up both apps

Use the binary to take a consistent snapshot while PlanFi is running. Choose a new filename in a directory you control.

```sh
planfi data backup household-backup.sqlite
planfi data verify household-backup.sqlite
planfi data -db household-backup.sqlite list
```

Backup captures committed transactions from both apps, including any SQLite write-ahead log. It creates a private copy, checks the copy, then publishes the completed file under the requested name. The destination filesystem must support private files and hard links. Configure your own file permissions when transferring a backup to another device.

Verification opens the specified file read-only and checks its PlanFi identity, schema version, SQLite integrity and foreign keys. The JSON result includes record counts for comparison with the backup receipt. A missing file exits with an error. To resume from a backup, make a working copy and select that copy with `PLANFI_DB` or `-db FILE`.

## Schema

The binary applies ordered SQL migrations in a transaction and records the current version in SQLite’s `user_version`. It checks the PlanFi application ID and recognizes the previous unversioned Budget schema. The migration preserves Budget revision IDs and history cursors.

| Data | Representation |
| --- | --- |
| Budget | Existing `plan` records and `plan_history` audit trail, with currency in integer USD cents |
| Invest | Named `scenario` rows, one `scenario_assumption` row per top-level assumption, and `scenario_account` rows for cash and stocks. Account balances, contributions and growth rates are queryable columns. Nested model inputs retain their original JSON values. |
| Prices | One `quote` row per ticker, in USD. Schema version 3 adds its source and observation time. Migrated undated prices retain an unknown observation time. |
| Household reviews | Schema version 4 stores dated results, effective scenarios and quote observations. Frozen historical datasets are referenced by SHA-256. |
| Account records | Schema version 5 records dated transfers and brokerage statements by scenario. |
| Market snapshots | Schema version 3 stores the selected historical-return and rental overrides in `reference_data`, including provider and import time. A reset selects the embedded dataset. |
| Cash sources | `cash_balance` exposes Budget opening cash and Invest’s independent cash assumptions in USD. From schema version 2, a scenario may also select a Budget cash source for projections. |
| Imports | `import_receipt` records content hashes. `browser_backup` preserves complete browser exports. The `imported_net_worth` and `imported_check_in` views expose historical observations from those exports. |

The calculator input definitions are embedded in the executable. The database holds saved household data. See the [Invest guide](invest.md) for monthly balance selection and linking.
