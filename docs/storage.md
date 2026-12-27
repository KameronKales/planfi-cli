# Household stores, backups and migration

By default, new installations store Invest scenarios, quotes, Budget records and Budget change history in `planfi/planfi.sqlite` under the operating system’s user configuration directory. If the new file is absent and the previous default `budget/budget.sqlite` exists, both apps use and upgrade that database in place. Run `planfi data list` to see the active path and schema version.

Set `PLANFI_DB` to choose a shared database for all commands, or pass `-db FILE` immediately after `data`, `invest` or `budget`. If you previously used a custom Budget path, continue selecting it with either option.

## Choose a household store

SQLite is the zero-setup default. A file path selects SQLite. A `postgres://` or `postgresql://` URL selects PostgreSQL in the same binary. The planning inputs, USD results and CLI commands are the same for both. Only operations that use the selected household connect to it.

For PostgreSQL, supply an existing database and credentials through your environment. The first household write or `planning.Open` initializes the `planfi` schema, so the provisioning role needs permission to create a schema in that database. The application role needs schema usage and read/write access to the PlanFi tables. PostgreSQL connection options, including TLS verification, pass through to the driver. Supply `PGPASSWORD` from your application's secret manager or use standard PostgreSQL authentication. The URL below shows an example host and database.

```sh
export PLANFI_DB='postgresql://planfi@db.example.org/finance?sslmode=verify-full&household=sample'
echo '{"date":"2024-02-01","amount":{"currency":"USD","amount":"1100.07"}}' |
  planfi --json ops set-opening-cash
echo '{"month":"2024-02"}' | planfi --json ops budget-month
```

PostgreSQL stores each logical record in an indexed row. The optional `household` parameter selects a separate household inside the same database and defaults to `default`. Reads see one consistent snapshot and conflicting updates serialize per household. Applications control authorization to select a household. PostgreSQL roles with direct table access can see the rows their database grants allow.

### Move an existing household

Use `data copy` with an empty destination. The following command reads the existing SQLite file and writes its records to the PostgreSQL household already selected in `PLANFI_DB`.

```sh
PLANFI_DEST_DB="$PLANFI_DB" planfi --db household.sqlite data copy
planfi data verify
```

The source stays intact. The copy preserves scenario revisions, Budget history, cash links, price observations, imported originals, transfers, saved reviews with their frozen datasets, and schema-13 through schema-24 append-only revision logs. A failed copy rolls back all financial records at the destination. To move back to a file, run `planfi data copy new-household.sqlite`. To create a verified local backup from either backend, run `planfi data backup backup.sqlite`. Verification on SQLite, PostgreSQL, and in-memory stores checks JSON record payloads, versioned revision envelopes (`VersionedEnvelope` metadata, zero-padded `revision_key` parity, active-revision presence in current projections, and tombstone consistency), cross-collection referential integrity (`scenario_assumption`, `scenario_account`, `household_review`, `account_transfer`, and `brokerage_statement` -> `scenario`, `household_review.history_digest` -> `review_dataset`, and `investment_valuation.account_id` -> `investment_account`), and logical record counts across all 67 collections without mutating state. SQLite file verification also runs `PRAGMA integrity_check` and `pragma_foreign_key_check`. Applications can invoke the same read-only check as a typed JSON operation via `echo '{}' | planfi --json ops verify-household` or `(*planning.Household).Verify(ctx)`.

### Portable JSON snapshots (`HouseholdSnapshot/v1`)

To archive or transfer a household as a store-agnostic, SHA-256-verified JSON file—including in `-tags planfi_nosqlite` builds where SQLite backups are omitted—use `planfi data export` and `planfi data import`.

```sh
planfi --db household.sqlite data export household-snapshot.json
planfi --db restored.sqlite data import household-snapshot.json
planfi --db restored.sqlite data verify
```

Pass `-` to stream the `HouseholdSnapshot/v1` document over stdout and stdin between any supported stores (SQLite, PostgreSQL, or a registered Go `household.Store`):

```sh
planfi --db household.sqlite data export - |
  PLANFI_DB="$PG_DEST" planfi data import -
```

`data export FILE` writes a private file (`0600` on Unix, protected ACL on Windows) and refuses to overwrite an existing destination, printing a JSON receipt with `format`, `path`, `schema_version`, `sha256`, and per-collection `records`. `data import` enforces a 64 MiB input cap, validates the `HouseholdSnapshot/v1` envelope, SHA-256 checksum, record payloads, and cross-collection references before mutating the store, and loads all collections in foreign-key order inside one atomic transaction against an empty destination. Corrupted checksums, truncated streams, malformed records, or populated targets fail without mutating the destination.

### Supply your own Go store

Implement the version 1 `household.Store` interface. Each store represents one household. Its `View` method supplies a snapshot reader. Its `Update` method supplies an atomic, isolated writer. The adapter handles keyed bytes, prefix scans and transactions. PlanFi owns the record formats, migrations of financial data, validation, forecasts and accounting. New collections use the same operations.

```go
s := memory.New() // github.com/KameronKales/planfi-cli/household/memory
h, err := planning.WithStore(s)
if err != nil {
    return err
}
defer h.Close()
month, err := h.MonthlyBudget(ctx, "2024-02")
```

Pass your adapter instance in place of `s`. The household takes ownership of closing it. Test your implementation with `storetest.Run(t, isolatedStore)` from `github.com/KameronKales/planfi-cli/household/storetest`. The in-memory adapter is a complete non-SQL reference implementation. If your application uses PostgreSQL or another adapter exclusively, build it with `go build -tags planfi_nosqlite` to leave the SQLite driver out of the executable. The same tag works with `./cmd/planfi`. Use the standard binary for SQLite files and SQLite-format backups. For the supplied persistent adapters, use `planning.Open(ctx, target)`.

To ship the standard CLI with a third-party adapter, register its opener in a small Go main and delegate to the public entry point. Your opener receives the caller's context and full URL and returns a new handle for that household. The stock binary includes SQLite and PostgreSQL.

```go
func main() {
    if err := planning.RegisterStore("mydb", myadapter.Open); err != nil {
        log.Fatal(err)
    }
    os.Exit(cli.Main()) // github.com/KameronKales/planfi-cli/cli
}
```

Call that build with `PLANFI_DB=mydb://example`. Embedded applications can also call `cli.Run(ctx, args, stdin, stdout)` or use the typed Go library directly.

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

The importer reads current plan documents and older Invest files with numeric dollar amounts. A plain plan defaults to the ID `default`. Browser models retain their IDs and names. The converter validates the recognized Invest fields for the live scenario. It archives the exact original bytes of each imported legacy plan and browser backup, including unknown extension values. The canonical plan accepts recognized fields only. An account amount that cannot be represented to the cent, such as `100.005`, fails the entire import. Supported unit prices retain subcent precision. A conflicting scenario ID or price rolls back the entire import. An identical file imported again for the same destination is skipped, including after you edit the imported scenario. To try the conversion on a new database, use `planfi data -db trial.sqlite migrate saved-plan.json`.

The archived browser export includes snapshots, net worth history, properties and preferences. To write the scenario’s effective inputs in the shared plan format, run `planfi invest extract @baseline > converted-plan.json` with a fresh filename. Run `planfi --json ops forecast < converted-plan.json` to check the opening balance and twelve-month result. To recover a legacy plan or browser backup byte for byte, run `planfi data original SHA256` with its hash from `planfi data list`. A database created by an earlier prerelease can contain unsupported extensions in its saved scenarios. Exporting one of those scenarios may report an unknown-field error.

## Back up both apps

Use the binary to take a consistent snapshot while PlanFi is running. Choose a new filename in a directory you control.

```sh
planfi data backup household-backup.sqlite
planfi data verify household-backup.sqlite
planfi data -db household-backup.sqlite list
```

Backup captures committed transactions from both apps, including any SQLite write-ahead log. It creates a private copy, checks the copy, then publishes the completed file under the requested name. The destination filesystem must support private files and hard links. Configure your own file permissions when transferring a backup to another device.

Verification opens the specified store read-only and checks its PlanFi identity, schema version, JSON payloads, and cross-collection referential integrity (plus SQLite integrity and foreign keys for SQLite files). The JSON result includes record counts for comparison with the backup receipt. A missing file or integrity violation exits with an error. For a structured JSON issue list without failing on the first violation, run `echo '{}' | planfi --json ops verify-household`. To resume from a backup, make a working copy and select that copy with `PLANFI_DB` or `-db FILE`.

### Passphrase-encrypted off-device backups

To store a backup on cloud storage or external media without exposing plaintext household data, pass `-encrypt` to `planfi data backup` and decrypt it with `planfi data restore`:

```sh
printf '%s\n' "$BACKUP_SECRET" | planfi data backup -encrypt -passphrase-stdin household-backup.plfienc
printf '%s\n' "$BACKUP_SECRET" | planfi data restore -passphrase-stdin household-backup.plfienc restored-household.sqlite
planfi data verify restored-household.sqlite
```

Passphrases are accepted through one of four non-argv channels (never as a literal CLI flag, so secrets do not appear in shell history or process listings):

- `-passphrase-stdin` reads a single line from standard input and strips at most one trailing `\r\n` or `\n`.
- `-passphrase-file FILE` reads a regular file and strips at most one trailing `\r\n` or `\n`.
- `-passphrase-env VAR` reads the named environment variable verbatim.
- `PLANFI_BACKUP_PASSPHRASE` is used as a fallback when no passphrase flag is given.

Supplying conflicting passphrase flags, supplying passphrase flags without `-encrypt`, or supplying an empty or >4,096-byte passphrase fails immediately. Both `data backup -encrypt` and `data restore` support plain output and `--json` mode (`{"apiVersion":1,"ok":true,"result":{...}}`). Plaintext `data backup` and `data verify` omit `"encrypted"` from their JSON receipts; encrypted backups return `"encrypted": true`.

Encrypted backups use the `PLFIENC` v1 streaming authenticated format: a fixed 48-byte header with RFC 9106 Argon2id key derivation (`memory = 64 MiB`, `time = 3`, `threads = 4`, random 16-byte salt) and chunked AES-256-GCM (64 KiB chunks, random 8-byte nonce prefix + chunk index) with a 53-byte per-chunk AAD binding the full header, chunk index, and final-chunk flag. Decryption enforces bounded Argon2id and chunk-size limits before deriving keys, rejects wrong passphrases, header/salt/ciphertext/tag tampering, truncation, and trailing bytes, zeroes derived keys and passphrase buffers after use, stages and verifies files inside a private `0700` directory, sets owner-only file permissions (`0600` on Unix, protected owner-only ACL on Windows), and refuses to overwrite existing files.

Running `planfi data verify` on an encrypted `PLFIENC` file returns an explicit error directing you to `planfi data restore` to decrypt and verify the backup. Encrypted SQLite backups require the standard binary (use `planfi data export` / `import` in `-tags planfi_nosqlite` builds; to load an encrypted backup into PostgreSQL, restore it to a local SQLite file first and then run `planfi data copy`). Keep your passphrase safely stored offline: there is no recovery backdoor if it is lost.

## SQLite schema

The binary applies ordered SQL migrations in a transaction and records the current version in SQLite’s `user_version`. It checks the PlanFi application ID and recognizes the previous unversioned Budget schema. The migration preserves Budget revision IDs and history cursors.

Schema version 9 adds the household reporting currency, dated exchange rates, native register records and category targets. Data copy, verification and backup retain those records. Existing USD amounts keep their original units. [Household currency guide](household-currency.md)

| Data | Representation |
| --- | --- |
| Budget | Existing `plan` records and `plan_history` audit trail, with currency in integer USD cents |
| Invest | Named `scenario` rows, one `scenario_assumption` row per top-level assumption, and `scenario_account` rows for cash and stocks. Account balances, contributions and growth rates are queryable columns. Nested model inputs retain their original JSON values. |
| Prices | One `quote` row per ticker, in USD. Schema version 3 adds its source and observation time. Migrated undated prices retain an unknown observation time. |
| Household reviews | Schema version 4 stores dated results, effective scenarios and quote observations. Frozen historical datasets are referenced by SHA-256. |
| Investment inventory | Schema version 7 stores each household investment account, its dated balance, optional holdings and edit revision independently of scenarios. |
| Scenario archives | Schema version 6 stores an optional archive timestamp. Every existing scenario starts active. |
| Account records | Schema version 5 records dated transfers and brokerage statements by scenario. |
| Market snapshots | Schema version 3 stores the selected historical-return and rental overrides in `reference_data`, including provider and import time. A reset selects the embedded dataset. Historical review datasets are stored immutably by SHA-256 digest in `review_dataset`, so `reference_data` does not maintain a separate revision table. |
| Cash sources | `cash_balance` exposes Budget opening cash and Invest’s independent cash assumptions in USD. From schema version 2, a scenario may also select a Budget cash source for projections. |
| Imports | `import_receipt` records content hashes. `browser_backup` preserves imported legacy plan files and complete browser exports. The `imported_net_worth` and `imported_check_in` views expose historical observations from those exports. |
| Append-only revision logs | Schema version 13 adds six append-only revision tables (`quote_observation`, `scenario_revision`, `equity_grant_revision`, `real_estate_property_revision`, `hsa_receipt_revision`, and `household_currency_revision`) keyed by entity parts plus a zero-padded 20-digit `revision_key` (`%020d`), storing `VersionedEnvelope[T]` JSON alongside the existing current-projection tables. |
| Ownership, entities, and estate instruments | Schema version 14 (`internal/storage/014.sql`) adds six `STRICT` dual-table ownership collections (`household_entity` / `household_entity_revision`, `estate_instrument` / `estate_instrument_revision`, and `ownership_edge` / `ownership_edge_revision`) storing `VersionedEnvelope[T]` JSON with zero mutations to pre-v14 tables. |
| Document references and advisor contacts | Schema version 15 (`internal/storage/015.sql`) adds four `STRICT` dual-table C2 provenance collections (`document_ref` / `document_ref_revision` and `advisor_contact` / `advisor_contact_revision`) storing `VersionedEnvelope[T]` JSON metadata (never raw binary attachments) with zero mutations to pre-v15 tables. |
| Alternative and private assets | Schema version 16 (`internal/storage/016.sql`) adds two `STRICT` dual-table C3 asset collections (`other_asset` / `other_asset_revision`) storing `VersionedEnvelope[T]` JSON metadata for private businesses, vehicles, boats, collectibles, self-custody crypto metadata, and private notes (never private keys or seed phrases) with zero mutations to pre-v16 tables. |
| Insurance policies | Schema version 17 (`internal/storage/017.sql`) adds two `STRICT` dual-table C4 insurance policy collections (`insurance_policy` / `insurance_policy_revision`) storing `VersionedEnvelope[T]` `InsurancePolicy/v1` JSON payloads with zero mutations to pre-v17 tables. |
| Household mandate | Schema version 18 (`internal/storage/018.sql`) adds two singleton `STRICT` dual-table C5 mandate collections (`household_mandate` / `household_mandate_revision`, `CHECK (id = 'default')`) storing `VersionedEnvelope[T]` `HouseholdMandate/v1` JSON payloads with zero mutations to pre-v18 tables. |
| Governance proposals, decisions, and exceptions | Schema version 19 (`internal/storage/019.sql`) adds six `STRICT` dual-table C6 governance collections (`change_proposal` / `change_proposal_revision`, `decision_record` / `decision_record_revision`, `exception_state` / `exception_state_revision`) storing `VersionedEnvelope[T]` JSON payloads with zero mutations to pre-v19 tables. |
| Monthly close records | Schema version 20 (`internal/storage/020.sql`) adds two `STRICT` dual-table C7 close collections (`monthly_close` / `monthly_close_revision`, keyed by `YYYY-MM`) storing immutable revision-1 `VersionedEnvelope[T]` `MonthlyClose/v1` snapshots with zero mutations to pre-v20 tables. |
| Financial data sources, sync coverage, and source records | Schema version 21 (`internal/storage/021.sql`) adds six `STRICT` dual-table A1 collections (`data_source` / `data_source_revision`, `sync_coverage` / `sync_coverage_revision`, and `source_record` / `source_record_revision`) storing `VersionedEnvelope[T]` `DataSource/v1`, `SyncCoverage/v1`, and `SourceRecord/v1` JSON payloads (never provider credentials or OAuth tokens) with zero mutations to pre-v21 tables. |
| Household goals, life events, and baseline financial plans | Schema version 22 (`internal/storage/022.sql`) adds six `STRICT` dual-table C10 collections (`household_goal` / `household_goal_revision`, `household_life_event` / `household_life_event_revision`, and `baseline_plan` / `baseline_plan_revision`) storing `VersionedEnvelope[T]` `HouseholdGoal/v1`, `HouseholdLifeEvent/v1`, and `BaselineFinancialPlan/v1` JSON payloads with zero mutations to pre-v22 tables. |
| Tax-year financial positions | Schema version 23 (`internal/storage/023.sql`, sequenced after A1 `021.sql` and C10 `022.sql`) adds two `STRICT` dual-table C11 collections (`tax_year_position` / `tax_year_position_revision`, keyed by 4-digit `tax_year`) storing `VersionedEnvelope[T]` `TaxYearPosition/v1` JSON payloads with zero mutations to pre-v23 tables. |
| Private-business Schedule K-1s | Schema version 24 (`internal/storage/024.sql`) adds two `STRICT` dual-table C11 collections (`private_business_k1` / `private_business_k1_revision`, keyed by stable `id`) storing `VersionedEnvelope[T]` `PrivateBusinessK1/v1` JSON payloads with zero mutations to pre-v24 tables. |
| Field-level financial evidence and document extraction intakes | Schema version 25 (`internal/storage/025.sql`) adds four `STRICT` dual-table C11 collections (`evidence_ref` / `evidence_ref_revision` and `extraction_intake` / `extraction_intake_revision`, keyed by stable `id`) storing `VersionedEnvelope[T]` `EvidenceRef/v1` and `ExtractionIntake/v1` metadata JSON (never raw binary documents or credentials) with zero mutations to pre-v25 tables. |

The calculator input definitions are embedded in the executable. The database holds saved household data. See the [Invest guide](invest.md) for monthly balance selection and linking.

Schema version 8 retains investment statement revisions and actual account cash movements. Upgrading a version 7 SQLite file preserves its current account and revision as the first available historical observation. A statement overwritten before the upgrade cannot be reconstructed. Backup and copy include both collections.

Schema version 13 (`internal/storage/013.sql`) is strictly additive: it leaves existing tables and immutable historical rows (`plan_history`, `investment_valuation`, `review_dataset`, `household_review`, `browser_backup`, `import_receipt`, `account_transfer`, `brokerage_statement`) untouched while deterministically seeding each pre-existing row in the six mutable domains as an initial `schemaVersion: 1` revision with `recordedAt: "1970-01-01T00:00:00Z"` and domain-derived `effectiveAt` (`as_of` date for quotes, `grantDate` for equity grants, `purchaseDate` for real estate properties, `serviceDate` for HSA receipts, record `date`/`month` for currency rates/postings/targets, and `1970-01-01` fallback otherwise).

## Versioned revision envelopes, upcasters, and bi-temporal replay

PlanFi records household mutations as immutable `VersionedEnvelope[T]` entries so per-record schemas can evolve over multi-decade household histories without rewriting historical rows or altering existing forecast receipts.

### `VersionedEnvelope[T]` and pure per-record upcasters

Both `planning.VersionedEnvelope[T]` and `internal/storage.VersionedEnvelope[T]` share a byte-identical UTF-8 JSON wire contract:

- `schemaVersion`: positive integer record schema version (`>= 1`).
- `revision`: canonical base-10 positive monotonic `planning.Revision` (`"1"`, `"2"`, …), mirrored by the zero-padded 20-digit `revision_key` (`%020d`) in storage.
- `status`: `"active"` for live revisions or `"tombstoned"` for logical deletions (history is never hard-deleted; tombstoning removes the entity from its current projection table while preserving its full revision log).
- `effectiveAt`: strict civil calendar date (`YYYY-MM-DD`) when the financial fact took effect.
- `recordedAt`: UTC RFC3339 / RFC3339Nano timestamp recording when the household learned or saved the fact.
- `actorEntityId`, `sourceDocId`, `proposalId`: optional provenance identifiers omitted when empty.
- `payload`: domain record payload (`T`), required non-null for `"active"` revisions.

Live mutations use transactional dual-write helpers (`WriteDual` and `TombstoneDual`) so appending to `*_revision` and updating or deleting from `*_current` succeed or roll back atomically in one transaction. Keeping `*_current` up to date lets `HouseholdState` and `verify-household` keep `O(active)` hot-path reads within the scale budgets below.

Callers decode envelopes through `planning.DecodeVersioned[T]` (or `storage.DecodeVersioned[T]`):

- When a stored record has `schemaVersion < targetVersion`, `DecodeVersioned` applies pure deterministic sequential upcasters (`v1 -> v2 -> ... -> targetVersion`) to cloned in-memory payload buffers without mutating persisted bytes.
- When a stored record has `schemaVersion > targetVersion` or any intermediate upcaster step is missing, `DecodeVersioned` fails closed with `planning.ErrUnsupportedSchemaVersion` (`storage.ErrUnsupportedSchemaVersion`) rather than silently dropping fields or falling back to an older revision.

### PostgreSQL, memory, and `BackfillRevisions` parity

PostgreSQL (`planfi.store_version = 1`) and in-memory `household.Store` adapters store all six schema-13 revision collections (`v1/quote_obs`, `v1/scenario_rev`, `v1/equitygrant_rev`, `v1/realestate_rev`, `v1/hsareceipt_rev`, `v1/currency_rev`), all six schema-14 ownership collections (`v1/householdentity`, `v1/householdentityrev`, `v1/estateinstrument`, `v1/estateinstrumentrev`, `v1/ownershipedge`, `v1/ownershipedgerev`), all four schema-15 C2 provenance collections (`v1/documentref`, `v1/documentrefrev`, `v1/advisorcontact`, `v1/advisorcontactrev`), both schema-16 C3 alternative-asset collections (`v1/otherasset`, `v1/otherassetrev`), and both schema-17 C4 insurance-policy collections (`v1/insurancepolicy`, `v1/insurancepolicyrev`) transparently alongside existing collections. For pre-v13 PostgreSQL or custom Go stores, `storage.BackfillRevisions(ctx, store)` (and `BackfillRevisionsTx`) performs a fast read-only check first—avoiding a write lock when already seeded—and otherwise idempotently seeds missing `v1` revisions using the exact same deterministic `1970-01-01T00:00:00Z` backfill rules as `013.sql`. Live dual-write paths also lazily seed unbackfilled pre-v13 records on first edit. All 41 collections have full parity across SQLite, PostgreSQL, Memory, `storage.Copy`, `HouseholdSnapshot/v1` export/import (pre-v13, pre-v14, pre-v15, pre-v16, and pre-v17 snapshots continue importing cleanly with empty new collections), and `verify-household` (which also checks C1/C2/C3/C4 current/history consistency, active C1 entity references, exact `10000`-bps share sums, C2/C3/C4 envelope/key/payload validity, C4 fail-closed future `schemaVersion` rejection, and historical C2 links referencing archived targets).

### Bi-temporal `AsOf` replay

Read-only historical reconstruction uses `planning.AsOfQuery` (`EffectiveDate` required `YYYY-MM-DD`, optional UTC `RecordedCutoff`, and optional `IncludeTombstoned`):

```go
cutoff := time.Date(2026, 2, 1, 23, 59, 59, 0, time.UTC)
snap, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{
    EffectiveDate:  "2026-02-15",
    RecordedCutoff: &cutoff,
})
```

Generic helpers `planning.ReadAsOf[T]` and `planning.ScanAsOf[T]` operate over any `household.Reader`, and `*planning.Household` exposes single-snapshot read-only domain readers: `QuotesAsOf`, `ScenarioAsOf`, `EquityGrantsAsOf`, `RealEstatePropertiesAsOf`, `HSAReceiptsAsOf`, `ReportingCurrencyAsOf`, and `HouseholdSnapshotAsOf`.

Every `AsOf` query enforces the same deterministic temporal rule:

1. **Eligibility:** A revision is eligible only if `effectiveAt <= query.EffectiveDate` (inclusive civil date) and, when `RecordedCutoff` is set, `recordedAt <= query.RecordedCutoff.UTC()` (inclusive UTC instant).
2. **Winner selection:** Among eligible revisions for an entity, the highest `(effectiveAt, revision)` tuple wins—so a backdated correction with an earlier `effectiveAt` never clobbers a later-effective revision, while same-day corrections resolve by highest monotonic revision.
3. **Tombstones and fail-closed safety:** If no revision is eligible or the winning revision is `"tombstoned"` (and `IncludeTombstoned` is false), the entity is treated as absent (`household.ErrNotFound` for single-entity reads). If any evaluated revision has `schemaVersion > targetVersion`, the query fails closed with `ErrUnsupportedSchemaVersion`.
4. **Pre-v13 read-only fallback:** When inspecting an unmigrated SQLite v12 or un-backfilled store via `planning.OpenReadOnly`, domain `*AsOf` readers synthesize the deterministic seed revision in memory without mutating the database file.

### C1 ownership schema v14 compatibility, evidence gaps, and non-legal limits

Schema version 14 (`internal/storage/014.sql`) adds six `STRICT` dual-table ownership collections (`household_entity` / `household_entity_revision`, `estate_instrument` / `estate_instrument_revision`, and `ownership_edge` / `ownership_edge_revision`) with zero mutations to pre-v14 tables, historical forecast receipts, or existing Budget/Invest/Brokerage balances.

- **Cross-backend and snapshot compatibility:** SQLite v14, PostgreSQL (`planfi.store_version = 1`), and in-memory `household.Store` adapters share full parity across `storage.Copy`, `HouseholdSnapshot/v1` export/import, `verify-household`, and `household-state`. Pre-v13 and pre-v14 snapshots import cleanly with empty ownership collections; unknown future record `schemaVersion` envelopes fail closed with `ErrUnsupportedSchemaVersion`. Archiving an entity, instrument, or ownership edge appends a `"tombstoned"` revision while reserving its ID/canonical `assetRef` and blocking entity archival while active instruments or edges still reference it.
- **Evidence gaps vs. verified state:** `ops audit-ownership` distinguishes verified absence of findings from missing evidence. Missing edges (`missing_ownership_edge`), archived/absent native targets (`unresolved_asset`), omitted `verifiedAsOf` dates (`unverified_title`), omitted or non-applicable retirement/HSA beneficiary evidence (`designation_unverified`, `missing_primary`, `missing_contingent`), omitted transfer evidence (`transfer_evidence_unknown`), and empty households (`assetsReviewed: 0`) all return `complete: false`. Active retirement and HSA accounts are audited regardless of whether their balance is known `$0.00`, `unknown`, or a positive dollar amount.
- **Non-legal audit limits:** Ownership records and `audit-ownership` findings summarize household-entered titling, exact `10000`-bps share splits, fiduciary appointments, and transfer evidence. PlanFi does not draft legal documents, verify county deed filings or notarization, store binary PDFs in SQLite, or determine state-specific probate law. See the [ownership operation reference](operations.md#ownership-and-estate) and the [worked offline walkthrough](walkthroughs/household-ownership.md) (`planfi guide example household-ownership`).

### C2 document references and advisor contacts schema v15

Schema version 15 (`internal/storage/015.sql`) adds four `STRICT` dual-table provenance collections (`document_ref` / `document_ref_revision` and `advisor_contact` / `advisor_contact_revision`) storing `VersionedEnvelope[T]` metadata JSON (portable `file:///` URIs, 64-character lowercase hex SHA-256 digests, dates, and canonical C1 `AssetRef` links—never raw binary attachments) with zero mutations to pre-v15 tables, historical forecast receipts, or existing Budget/Invest/Brokerage balances.

- **Cross-backend and snapshot compatibility:** SQLite v15, PostgreSQL (`planfi.store_version = 1`), and in-memory `household.Store` adapters share full parity across `storage.Copy`, `HouseholdSnapshot/v1` export/import, `verify-household`, and `household-state` / `household-changes`. Pre-v13, pre-v14, and pre-v15 snapshots import cleanly with empty C2 collections; unknown future record `schemaVersion` envelopes fail closed with `ErrUnsupportedSchemaVersion`. `verify-household` validates revision keys, envelopes, active current/history parity, and C2 payload invariants while accepting valid tombstones and historical links referencing archived targets.
- **Current-state sync digests:** `household-state` exposes additive `documents` and `advisors` `DomainState` digests computed exclusively from current-state rows (`document_ref` and `advisor_contact`) without scanning revision history on current-state reads. Legacy pre-C2 `HouseholdState` tokens passed to `household-changes` produce a deterministic incremental delta (or full-resync indication when prior history cannot be reconciled).
- **Local URI metadata boundary and PII redaction:** C2 records store only local `file:///` metadata references with empty authority (rejecting remote schemes, UNC paths, traversal segments, and binary payload fields) and caller-supplied SHA-256 digests. `check-documents` performs zero filesystem or network I/O, and both `check-documents` and `audit-log` redact local URIs and advisor contact PII (`email`, `phone`, `notes`) from their results and diagnostics.
- **Non-legal and non-tax-deadline scope:** C2 provenance tracks household-supplied document metadata, verification timestamps, and immutable revision history only. PlanFi does not host cloud files, read or hash local files on disk, certify legal execution/notarization, or determine statutory tax filing deadlines. See the [documents, advisors, and audit-log operation reference](operations.md#documents-advisors-and-audit-log) and the [worked offline walkthrough](walkthroughs/document-provenance.md) (`planfi guide example document-provenance`).

### C3 alternative and private assets schema v16

Schema version 16 (`internal/storage/016.sql`) adds two `STRICT` dual-table collections (`other_asset` / `other_asset_revision`, logical collections `v1/otherasset` / `v1/otherassetrev`) storing `VersionedEnvelope[T]` `OtherAsset/v1` JSON payloads with zero mutations to pre-v16 tables, historical forecast receipts, or existing Budget/Invest/Brokerage balances.

- **Cross-backend, snapshot, and audit-log parity:** SQLite v16, PostgreSQL (`planfi.store_version = 1`), and in-memory `household.Store` adapters share full parity across `storage.Copy`, `HouseholdSnapshot/v1` export/import, `verify-household`, `household-state` / `household-changes`, and `audit-log` (`coveredDomains` includes `other-asset` with key parts `[id]`). Pre-v16 snapshots import cleanly with empty `otherasset` / `otherassetrev` collections; `verify-household` catches corrupt envelopes, invalid revision keys, missing active current rows, and malformed `OtherAsset/v1` payloads while accepting valid tombstones.
- **Current-state sync digest:** `household-state` exposes an additive `otherAssets` `DomainState` digest computed strictly from current active `other_asset` rows without scanning `other_asset_revision` on current-state reads. Legacy pre-C3 `HouseholdState` tokens passed to `household-changes` produce a deterministic incremental delta including `otherAssets` (or `fullResyncRequired: true` when prior history cannot be reconciled).
- **Offline secret-rejection boundary:** Every `save-other-asset` write (and `RecurringObligationMeta.notes` on Budget recurring bills) runs an offline secret-material guard before persisting any row, failing closed with `invalid_input`, an RFC 6901 error pointer, and a sanitized error message (never echoing secret tokens) on English BIP-39 mnemonic phrases, 256-bit hex private keys, HD `xprv`/WIF/Nostr/age keys, PEM/PGP private key blocks, explicit seed/mnemonic/private-key labels, and unknown credential fields (`seedPhrase`, `privateKey`, etc.).
- **Additive per-house operational metadata and `property-summary`:** Optional `omitempty` metadata on Budget recurring bills (`obligationMeta`), saved credit cards (`autopayAccountId`, `primaryHolderEntityRef`, `authorizedUserEntityRefs`), lender loans (`propertyId`, `autopayAccountId` with bidirectional consistency against `RealEstateProperty.lenderLoanId`), and signed `RealEstateProperty.costBasisAdjustmentUsd` deserialize cleanly on legacy rows with exact `$0.00` (0-cent) replay delta. Read-only `property-summary` joins properties, loans, bills, cards, C1 titling, and redacted C2 `deed`/`capital_improvement` documents (never leaking local `file:///` URIs) inside one store snapshot. See the [alternative asset reference](operations.md#alternative-assets-secret-rejection-boundary-and-net-worth-inclusion), the [property-summary reference](operations.md#per-house-payment-plumbing-and-property-summary-continuity-audit), and the [worked offline walkthrough](walkthroughs/other-assets-property-plumbing.md) (`planfi guide example other-assets-property-plumbing`).

### C4 insurance policies schema v17

Schema version 17 (`internal/storage/017.sql`) adds two `STRICT` dual-table collections (`insurance_policy` / `insurance_policy_revision`, logical collections `v1/insurancepolicy` / `v1/insurancepolicyrev`) storing `VersionedEnvelope[T]` `InsurancePolicy/v1` JSON payloads with zero mutations to pre-v17 tables, historical forecast receipts, or existing Budget/Invest/Brokerage balances.

- **Cross-backend, dual-table backup/snapshot, and audit-log parity:** SQLite v17, PostgreSQL (`planfi.store_version = 1`), and in-memory `household.Store` adapters share full parity across `storage.Copy`, `HouseholdSnapshot/v1` export/import (round-tripping both current active rows and complete immutable revision/tombstone histories), `verify-household`, `household-state` / `household-changes`, and `audit-log` (`coveredDomains` includes `insurance-policy` as the 13th canonical domain with key parts `[id]`). Pre-v17 snapshots import cleanly with empty `insurancepolicy` / `insurancepolicyrev` collections; `verify-household` and snapshot import catch corrupt envelopes, invalid `%020d` revision keys, missing active current rows, tombstone/current divergence, unsupported future `schemaVersion` envelopes, and malformed `InsurancePolicy/v1` payloads (explicit `employerSponsored` boolean, exact-cent USD bounds, kind-specific `termEndDate`, offline secret-material rejection on `policyNumber`, and exact-`10000`-bps beneficiaries) while accepting valid tombstones.
- **Current-state sync digest and C1/Budget isolation:** `household-state` exposes an additive `insurancePolicies` `DomainState` digest computed strictly from current active `insurance_policy` rows without scanning `insurance_policy_revision` on current-state reads. Legacy pre-C4 `HouseholdState` tokens passed to `household-changes` produce a deterministic incremental delta including `insurancePolicies` (or `fullResyncRequired: true` when prior history cannot be reconciled). Active policies resolve natively as `policy:<id>` in C1 `audit-ownership` (blocking C1 entity archival while still referenced), and `annualPremium` never writes Budget cash postings (`$0.00` exact replay delta across `BudgetMonth`, `CashCalendar`, `Review`, `Forecast`, and frozen upgrade-corpus replays).
- **Offline and non-underwriting limits:** C4 storage and read-only `assess-household-risk` / `household-opportunity-brief` (`household_risk` 12th canonical section) operate 100% offline over household-supplied records. PlanFi never calls live insurance quoting/underwriting APIs, never calculates actuarial life-table pricing, and never fabricates missing real estate market values, equity quotes, household income, or liquid deposit cash. See the [insurance and risk management reference](operations.md#insurance-and-risk-management) and the [worked offline walkthrough](walkthroughs/household-risk.md) (`planfi guide example household-risk`).

### C5 household mandate schema v18

Schema version 18 (`internal/storage/018.sql`) adds two singleton `STRICT` dual-table collections (`household_mandate` / `household_mandate_revision`, logical collections `v1/householdmandate` / `v1/householdmandaterev`, both enforcing `CHECK (id = 'default')`) storing `VersionedEnvelope[T]` `HouseholdMandate/v1` JSON payloads with zero mutations to pre-v18 tables, historical forecast receipts, or existing Budget/Invest/Brokerage balances.

- **Cross-backend, dual-table backup/snapshot, and audit-log parity:** SQLite v18, PostgreSQL (`planfi.store_version = 1`), and in-memory `household.Store` adapters share full parity across `storage.Copy`, `HouseholdSnapshot/v1` export/import (round-tripping active, superseded, and tombstoned singleton envelopes), `verify-household`, `household-state` / `household-changes`, and `audit-log` (`coveredDomains` includes `household-mandate` as the 14th canonical domain with key parts `[id]`). Pre-v18 (`schema_version <= 17`) snapshots import cleanly with empty `householdmandate` / `householdmandaterev` collections; snapshots containing `householdmandate` without companion `householdmandaterev` fail closed. `verify-household` and snapshot import catch non-singleton IDs (`id != 'default'`), orphan revisions, zombie current rows, revision/envelope divergence, unsupported future `schemaVersion > 1`, and malformed `HouseholdMandate/v1` payloads (exact `10000` bps `allocationTargets` sum, `cashReserveTarget >= cashReserveFloor`, canonical asset classes and `taxPriorityOrder` tokens, numeric bounds, non-null `familyPriorities`, and no unknown fields) while accepting valid tombstones.
- **Current-state sync digest and legacy token compatibility:** `household-state` exposes an additive `householdMandate` `DomainState` digest computed strictly from current `household_mandate` rows without scanning `household_mandate_revision` on current-state reads. Legacy pre-C5 `HouseholdState` tokens passed to `household-changes` avoid false `householdMandate` diffs when no mandate exists while immediately emitting `householdMandate` diffs once a mandate is persisted. Pre-C5 SQLite databases (`v1..v17`) and frozen upgrade-corpus fixtures upgrade cleanly to `schema v18` with exact `$0.00` (0-cent) replay delta across Budget, CashCalendar, Review, and Forecast outputs.
- **Offline and non-execution limits:** C5 singleton storage, read-only `evaluate-mandate`, and optional default hydration across `month-end-sweep-review`, `rebalance-with-accounts`, `assess-household-risk`, `household-opportunity-brief`, and `check-paycheck-pace` execute 100% offline with zero network calls, zero automated trade/transfer execution, and zero state mutation on reads. See the [household mandate reference](operations.md#household-mandate) and the [worked offline walkthrough](walkthroughs/household-mandate.md) (`planfi guide example household-mandate`).

### C6 staged change proposals, decision ledger, and exception states schema v19

Schema version 19 (`internal/storage/019.sql`) adds six `STRICT` dual-table collections across three governance domains—`change_proposal` / `change_proposal_revision` (logical collections `v1/changeproposal` / `v1/changeproposalrev`), `decision_record` / `decision_record_revision` (`v1/decisionrecord` / `v1/decisionrecordrev`), and `exception_state` / `exception_state_revision` (`v1/exceptionstate` / `v1/exceptionstaterev`)—storing `VersionedEnvelope[T]` `ChangeProposal/v1`, `DecisionRecord/v1`, and `ExceptionState/v1` JSON payloads with zero mutations to pre-v19 tables, historical forecast receipts, or existing Budget/Invest/Brokerage balances.

- **Cross-backend, dual-table backup/snapshot, and 17-domain `audit-log` parity:** SQLite v19, PostgreSQL (`planfi.store_version = 1`), and in-memory `household.Store` adapters share full parity across `storage.Copy`, `HouseholdSnapshot/v1` export/import (round-tripping active, superseded, and tombstoned envelopes across all three C6 domains), `verify-household`, `household-state` / `household-changes`, and `audit-log` (`coveredDomains` expands to 17 sorted domains by adding `change-proposal`, `decision-record`, and `exception-state`, and `AuditLogRequest.proposalId` filters revisions stamped during atomic `ChangeProposal` commits). Pre-v19 (`schema_version <= 18`) snapshots import cleanly with empty C6 collections; snapshots containing any C6 current collection without its companion revision collection fail closed. `verify-household` and snapshot import catch orphan revisions, zombie current rows, revision/envelope divergence, unsupported future `schemaVersion > 1`, and malformed `ChangeProposal/v1`, `DecisionRecord/v1`, or `ExceptionState/v1` payloads while accepting valid tombstones.
- **Current-state sync digests and zero-delta upgrade continuity:** `household-state` exposes three additive `DomainState` digests (`changeProposals`, `decisionRecords`, `exceptionStates`) computed strictly from current-state tables without scanning revision histories. Legacy pre-C6 `HouseholdState` tokens passed to `household-changes` avoid false C6 diffs when no C6 records exist and emit targeted diffs once C6 records are persisted. Pre-C6 SQLite databases (`v1..v18`) and frozen upgrade-corpus fixtures upgrade cleanly to `schema v19` with exact `$0.00` (0-cent) replay delta across Budget, CashCalendar, Review, and Forecast outputs.
- **Layer 2 `ProposalStagingStore` writer fence (`internal/storage/staging.go`):** `storage.OpenProposalStagingStore` / `storage.ProposalStagingStore` (exposed to callers via `planning.OpenProposalStaging`) enforces a defense-in-depth transaction fence for default read-only `planfi mcp` staging: it refuses to auto-create missing SQLite files (matching `OpenReadOnlyStore`), allows `View` reads across all collections for dry-run validation and `diffPreview`, and wraps `Update` in a collection-fenced `household.Writer` that permits `Put` strictly on `v1/changeproposal` and `v1/changeproposalrev` while failing closed with `storage.ErrWriteNotPermitted` (and rolling back the transaction) on any `Put` to another collection or any `Delete`. Canonical domain digests in `HouseholdState` remain bit-identical before and after read-only MCP proposal staging.
- **Offline and non-execution limits:** C6 governance storage, 16-op atomic `ChangeProposal` commit/rollback, read-only `verify-decision-execution`, quiet-mode `household-opportunity-brief`, and the 2-layer MCP staging fence execute 100% offline with zero network calls, zero embedded LLM SDKs, zero background notification daemons, and zero automated bank/brokerage execution. See the [governance operation reference](operations.md#governance), [MCP integration guide](integration.md#connect-an-ai-assistant-over-mcp-planfi-mcp), and [worked offline walkthrough](walkthroughs/governance-proposals-decisions.md) (`planfi guide example governance-proposals-decisions`).

### C7 monthly close records schema v20

Schema version 20 (`internal/storage/020.sql`, `storage.Version = 20`) adds two `STRICT` dual-table close collections—`monthly_close` / `monthly_close_revision` (logical collections `v1/monthlyclose` / `v1/monthlycloserev`, keyed by canonical `YYYY-MM` month IDs in `1900-01`..`2199-12`)—storing immutable revision-1 `VersionedEnvelope[T]` `MonthlyClose/v1` snapshots with zero mutations to pre-v20 tables, historical forecast receipts, or existing Budget/Invest/Brokerage balances.

- **Cross-backend, dual-table backup/snapshot, and 18-domain `audit-log` parity:** SQLite v20, PostgreSQL (`planfi.store_version = 1`), and in-memory `household.Store` adapters share full parity across `storage.Copy`, `HouseholdSnapshot/v1` export/import (including `-tags planfi_nosqlite` builds), `verify-household`, `household-state` / `household-changes`, and `audit-log` (`coveredDomains` expands to 18 canonically sorted domains by registering `monthly-close` with `keyPartNames: ["month"]`). Pre-v20 (`schema_version <= 19`) snapshots import cleanly with empty `monthlyclose` / `monthlycloserev` collections; snapshots containing `monthlyclose` without companion `monthlycloserev` fail closed. `verify-household` and snapshot import enforce `schemaVersion <= 1` (`ErrUnsupportedSchemaVersion` fail-closed), strict `YYYY-MM` keys, key-to-payload month/date/balance-sheet/gate/digest invariants, orphan-revision and zombie current-row detection, and zero unknown fields.
- **Current-state sync digest, backward compatibility, and zero-delta upgrades:** `household-state` exposes an additive `monthlyCloses` `DomainState` digest computed strictly from current `monthly_close` rows without scanning `monthly_close_revision`. Legacy pre-C7 (C6) `HouseholdState` tokens passed to `household-changes` remain compatible via `preC7OverallDigest` (avoiding spurious `fullResyncRequired` when no months are closed and emitting `"monthlyCloses"` once closed). Frozen v0/v6/v12/v13 upgrade-corpus fixtures upgrade cleanly to `schema v20` with exact `$0.00` (0-cent) replay delta across Budget, CashCalendar, Review, and Forecast outputs.
- **Writer-fence isolation and offline immutability:** `storage.ProposalStagingStore` (`internal/storage/staging.go`) explicitly denies any `Put` or `Delete` against `v1/monthlyclose` and `v1/monthlycloserev` with `storage.ErrWriteNotPermitted`, and default read-only `planfi mcp` permits `monthly-close-status`, `net-worth-bridge`, and `household-deadlines` via `OpenReadOnly` while blocking `close-month` unless `--allow-writes` is passed. Persisted v1 `MonthlyClose` records are strictly immutable (duplicate `close-month` fails with `already_exists`; post-close edits surface via `changedSinceClose` / `changedDomainsSinceClose`). See the [close operation reference](operations.md#close), [review guide](review.md#whole-household-monthly-close-net-worth-bridge-and-compliance-deadlines), and [worked offline walkthrough](walkthroughs/monthly-close-net-worth-bridge.md) (`planfi guide example monthly-close-net-worth-bridge`).

### A1 financial data sources, sync coverage, and source records schema v21

Schema version 21 (`internal/storage/021.sql`, `storage.Version = 21`) adds six `STRICT` dual-table ingestion collections across three A1 domains—`data_source` / `data_source_revision` (logical collections `v1/datasource` / `v1/datasourcerev`), `sync_coverage` / `sync_coverage_revision` (`v1/synccoverage` / `v1/synccoveragerev`), and `source_record` / `source_record_revision` (`v1/sourcerecord` / `v1/sourcerecordrev`)—storing `VersionedEnvelope[T]` `DataSource/v1`, `SyncCoverage/v1`, and `SourceRecord/v1` payloads with zero mutations to pre-v21 tables, historical forecast receipts, or existing Budget/Invest/Brokerage balances.

- **Cross-backend, dual-table backup/snapshot, and 21-domain `audit-log` parity:** SQLite v21, PostgreSQL (`planfi.store_version = 1`), and in-memory `household.Store` adapters share full parity across `storage.Copy`, `HouseholdSnapshot/v1` export/import (including `-tags planfi_nosqlite` builds), `verify-household`, `household-state` / `household-changes`, and `audit-log` (`coveredDomains` expands to 21 canonically sorted domains by registering `data-source`, `source-record`, and `sync-coverage`). Pre-v21 (`schema_version <= 20`) snapshots import cleanly with empty A1 collections; snapshots containing any A1 current collection without its companion revision collection fail closed. `verify-household` and snapshot import enforce `schemaVersion <= 1` (`ErrUnsupportedSchemaVersion` fail-closed), canonical key/payload invariants, orphan-revision and zombie current-row detection, and zero unknown fields.
- **Current-state sync digests, pre-A1 compatibility, and C7 `MonthlyClose` drift isolation:** `household-state` exposes three additive `DomainState` digests (`dataSources`, `syncCoverages`, `sourceRecords`) computed strictly from current-state rows without scanning revision histories. Legacy pre-A1 (C7) `HouseholdState` tokens passed to `household-changes` remain backward-compatible via `preA1OverallDigest` (avoiding spurious `fullResyncRequired` while A1 tables are empty). C7 `MonthlyClose` snapshots intentionally exclude `dataSources`, `syncCoverages`, and `sourceRecords`, so post-close data-source registration, `no_activity` sync watermarks, and pending authorizations never trigger false drift on closed months—while settling a backdated bank posting properly mutates the `bank` domain and flags `changedSinceClose: true`. Frozen v0/v6/v12/v13 upgrade-corpus fixtures upgrade cleanly to `schema v21` with exact `$0.00` (0-cent) replay delta across Budget, CashCalendar, Review, and Forecast outputs.
- **Writer-fence isolation and zero-credential storage boundary:** `storage.ProposalStagingStore` (`internal/storage/staging.go`) explicitly denies any `Put` or `Delete` against all six A1 collections (`v1/datasource*`, `v1/synccoverage*`, `v1/sourcerecord*`) with `storage.ErrWriteNotPermitted`, and default read-only `planfi mcp` permits `get-data-source`, `list-data-sources`, `assess-source-coverage`, and `ingest-normalized-batch` with strict boolean `dryRun: true` via `OpenReadOnly` (`mode=ro`) while blocking `save-data-source`, `archive-data-source`, `record-sync-coverage`, and non-`dryRun` `ingest-normalized-batch` unless `--allow-writes` is passed. Household databases never store provider credentials, API keys, OAuth tokens, or seed phrases (`ValidateNoCredentialMaterial` rejects credential material before any write). See the [sources operation reference](operations.md#sources), [data sources guide](data-sources.md#household-financial-data-sources-and-normalized-ingestion), and [worked offline walkthrough](walkthroughs/data-source-ingestion.md) (`planfi guide example data-source-ingestion`).

### C10 household goals, life events, and baseline financial plans schema v22

Schema version 22 (`internal/storage/022.sql`, strictly sequential after A1 `021.sql`) adds six `STRICT` dual-table planning collections across three C10 domains—`household_goal` / `household_goal_revision` (logical collections `v1/householdgoal` / `v1/householdgoalrev`), `household_life_event` / `household_life_event_revision` (`v1/householdlifeevent` / `v1/householdlifeeventrev`), and `baseline_plan` / `baseline_plan_revision` (`v1/baselineplan` / `v1/baselineplanrev`)—storing `VersionedEnvelope[T]` `HouseholdGoal/v1`, `HouseholdLifeEvent/v1`, and `BaselineFinancialPlan/v1` JSON payloads with zero mutations to pre-v22 tables, historical forecast receipts, or existing Budget/Invest/Brokerage balances.

- **Cross-backend, dual-table backup/snapshot, and 24-domain `audit-log` parity:** SQLite v22+, PostgreSQL (`planfi.store_version = 1`), and in-memory `household.Store` adapters share full parity across `storage.Copy`, `HouseholdSnapshot/v1` export/import (including `-tags planfi_nosqlite` builds), `verify-household`, `household-state` / `household-changes`, and `audit-log` (`coveredDomains` includes `baseline-plan`, `household-goal`, and `household-life-event` among all 24 canonically sorted domains). Pre-v22 (`schema_version <= 21`) snapshots import cleanly with empty C10 collections; snapshots containing any C10 current collection without its companion revision collection fail closed. `verify-household` and snapshot import enforce `schemaVersion <= 1` (`ErrUnsupportedSchemaVersion` fail-closed), canonical key/payload invariants (including goal dependency DAG acyclicity, valid basis-point bounds, non-inference life-event tax treatment, and offline secret-material rejection), orphan-revision and zombie current-row detection, and zero unknown fields.
- **Descriptor-driven sync digests, backward compatibility, and C7 `MonthlyClose` drift isolation:** `household-state` exposes three additive `DomainState` digests (`householdGoals`, `householdLifeEvents`, `baselinePlans`) registered as `optional: true` entries in the canonical 28-domain `householdStateDomains` table and computed strictly from current-state rows without scanning revision histories. Authentic pre-C10 `HouseholdState` tokens remain backward-compatible with `household-changes` without spurious `fullResyncRequired`. C7 `MonthlyClose` snapshots intentionally exclude forward-planning C10 domains, so editing goals, life events, or baseline assumptions never triggers false drift on an already-closed historical month. Frozen v0/v6/v12/v13 upgrade-corpus fixtures upgrade cleanly through `schema v22` with exact `$0.00` (0-cent) replay delta across Budget, CashCalendar, Review, and Forecast outputs.
- **Writer-fence isolation, 22-verb C6 governance, and MCP controls:** `storage.ProposalStagingStore` (`internal/storage/staging.go`) explicitly denies any `Put` or `Delete` against all six C10 collections (`v1/householdgoal*`, `v1/householdlifeevent*`, `v1/baselineplan*`) with `storage.ErrWriteNotPermitted`. C6 `ChangeProposal` governance supports all six C10 `save-*` / `archive-*` verbs (22 total authoritative target verbs) with dry-run overlay diffing and atomic commit/rollback. Default read-only `planfi mcp` permits all 9 read-only `goals` operations via `OpenReadOnly` (`mode=ro`) plus C6 `stage-change-proposal`, while blocking direct `save-*` / `archive-*` goal, life-event, and baseline-plan writes with `write_not_permitted` unless `--allow-writes` is passed. See the [goals operation reference](operations.md#goals), [household sync guide](household-sync.md), and [worked offline walkthrough](walkthroughs/household-goals-baseline-plan.md) (`planfi guide example household-goals-baseline-plan`).

### C11 tax-year financial position and private-business K-1 schema v23 and v24

Schema versions 23 and 24 (`internal/storage/023.sql` and `internal/storage/024.sql`, sequenced strictly after A1 `021.sql` and C10 `022.sql`) add four `STRICT` dual-table tax-evidence collections across two C11 domains—`tax_year_position` / `tax_year_position_revision` (logical collections `v1/taxyearposition` / `v1/taxyearpositionrev`, keyed by 4-digit `tax_year` in `1900`..`2199`) and `private_business_k1` / `private_business_k1_revision` (`v1/privatebusinessk1` / `v1/privatebusinessk1rev`, keyed by stable slug `id`)—storing `VersionedEnvelope[T]` `TaxYearPosition/v1` and `PrivateBusinessK1/v1` JSON payloads with zero mutations to pre-v23 tables, historical forecast receipts, or existing Budget/Invest/Brokerage balances. `023.sql` also accompanies the backward-compatible `DocumentRef/v1.1` tax-year expansion (`k1`, `1099`, and `estimated_tax_receipt` requiring 4-digit `taxYear`; optional `taxYear` on `w2`, `paystub`, `statement`, and `capital_improvement`).

- **Cross-backend, dual-table backup/snapshot, and 26-domain `audit-log` parity:** SQLite v24 (`storage.Version = 24`), PostgreSQL (`planfi.store_version = 1`), and in-memory `household.Store` adapters share full parity across `storage.Copy`, `HouseholdSnapshot/v1` export/import (including `-tags planfi_nosqlite` builds), `verify-household` across all 67 logical collections, `household-state` / `household-changes`, and `audit-log` (`coveredDomains` expands to 26 canonically sorted domains by adding `private-business-k1` with `keyPartNames: ["id"]` and `tax-year-position` with `keyPartNames: ["taxYear"]`). Pre-v23 (`schema_version <= 22`) and pre-v24 (`schema_version <= 23`) snapshots import cleanly with empty C11 collections; snapshots containing any C11 current collection without its companion revision collection fail closed. `verify-household` and snapshot import enforce `schemaVersion <= 1` (`ErrUnsupportedSchemaVersion` fail-closed), exact-cent `TaxYearPosition/v1` and `PrivateBusinessK1/v1` payload invariants (including Item L / Form 7203 rollforward identity, S-corp §1367 `$0.00` floor, IRC §707(c)/§1(h)(11)/Form 1041 checks, and offline secret screening), orphan-revision and zombie current-row detection, and zero unknown fields.
- **Descriptor-driven sync digests, `ViewScope` redaction, and C7 `MonthlyClose` drift isolation:** `household-state` exposes two additive `DomainState` digests (`taxYearPositions`, `privateBusinessK1s`) registered as `optional: true` entries in the canonical 30-domain `householdStateDomains` table and computed strictly from current-state rows without scanning revision histories. Authentic pre-C11 `HouseholdState` tokens remain backward-compatible with `household-changes` without spurious `fullResyncRequired`. `ViewScope` allows C11 tax-year audit metadata for `full`, `spouse`, and `cpa` while omitting both domains statically for `executor`, `estate_attorney`, and `insurance_broker` with zero existence oracles. C7 `MonthlyClose` snapshots freeze strictly the 21 canonical financial domains and exclude C11 tax-year evidence domains, so updating tax-year positions or Schedule K-1s never triggers false drift on an already-closed month. Frozen v0/v6/v12/v13 upgrade-corpus fixtures upgrade cleanly through `schema v23` and `schema v24` with exact `$0.00` (0-cent) replay delta across Budget, CashCalendar, Review, and Forecast outputs.
- **Writer-fence isolation and MCP controls:** `storage.ProposalStagingStore` (`internal/storage/staging.go`) explicitly denies any `Put` or `Delete` against all four C11 collections (`v1/taxyearposition*`, `v1/privatebusinessk1*`) with `storage.ErrWriteNotPermitted`. Default read-only `planfi mcp` permits all 5 read-only `tax` operations (`get-tax-year-position`, `list-tax-year-positions`, `get-private-business-k1`, `list-private-business-k1s`, `project-tax-year-position`) via `OpenReadOnly` (`mode=ro`) while blocking all 4 direct `save-*` / `archive-*` tax write operations with `write_not_permitted` unless `--allow-writes` is passed. See the [tax operation reference](operations.md#tax), [offline tax-year position guide](tax-year-position.md) (`planfi guide tax-year-position`), and [household sync guide](household-sync.md).

### C11 field-level evidence and document extraction intake schema v25

Schema version 25 (`internal/storage/025.sql`, `storage.Version = 25`) adds four `STRICT` dual-table provenance collections across two C11 domains—`evidence_ref` / `evidence_ref_revision` (logical collections `v1/evidenceref` / `v1/evidencerefrev`, keyed by canonical `id`) and `extraction_intake` / `extraction_intake_revision` (`v1/extractionintake` / `v1/extractionintakerev`, keyed by canonical `id`)—storing `VersionedEnvelope[T]` `EvidenceRef/v1` and `ExtractionIntake/v1` JSON metadata with zero mutations to pre-v25 tables, historical forecast receipts, or existing Budget/Invest/Brokerage balances.

- **Cross-backend, dual-table backup/snapshot, and 28-domain `audit-log` parity:** SQLite v25 (`storage.Version = 25`), PostgreSQL (`planfi.store_version = 1`), and in-memory `household.Store` adapters share full parity across `storage.Copy`, `HouseholdSnapshot/v1` export/import (including `-tags planfi_nosqlite` builds), `verify-household` across all 71 logical collections, `household-state` / `household-changes`, and `audit-log` (`coveredDomains` expands to 28 canonically sorted domains by adding `evidence-ref` and `extraction-intake`, each with `keyPartNames: ["id"]`). Pre-v25 (`schema_version <= 24`) snapshots import cleanly with empty C11 evidence/intake collections; snapshots containing any C11 current collection without its companion revision collection fail closed. `verify-household` and snapshot import (`internal/storage/c11_verify.go`) enforce `schemaVersion <= 1` (`ErrUnsupportedSchemaVersion` fail-closed), canonical `EvidenceTargetRef` / RFC 6901 `fieldPath` / exact-cent `EvidenceValue` / deterministic `evidenceDigest` / `contentDigest` invariants, offline credential/secret screening, orphan-revision and zombie current-row detection, and zero unknown fields.
- **Descriptor-driven sync digests, `ViewScope` redaction, and C7 `MonthlyClose` drift isolation:** `household-state` exposes two additive `DomainState` digests (`evidenceRefs`, `extractionIntakes`) registered as `optional: true` entries in the canonical 32-domain `householdStateDomains` table and computed strictly from current-state rows without scanning revision histories. Authentic pre-C11 `HouseholdState` tokens remain backward-compatible with `household-changes` (`fullResyncRequired: false` with zero false diffs while C11 tables are empty). `ViewScope` redaction filters C11 evidence/intake audit metadata safely across restricted roles without exposing local `DocumentRef.URI` paths or `AdvisorContact` PII. C7 `MonthlyClose` snapshots freeze strictly the 21 canonical financial domains and exclude `evidenceRefs` and `extractionIntakes`, so recording, verifying, or resolving C11 evidence in a later month never triggers false `changedSinceClose: true` drift on already-closed months—while committing a staged C6 `ChangeProposal` that mutates a canonical domain accurately flips `changedSinceClose: true`. Frozen upgrade-corpus fixtures upgrade cleanly through `schema v25` with exact `$0.00` (0-cent) replay delta across Budget, CashCalendar, Review, and Forecast outputs.
- **Writer-fence isolation, zero-binary/credential boundary, and MCP controls:** `storage.ProposalStagingStore` (`internal/storage/staging.go`) explicitly denies any `Put` or `Delete` against all four C11 evidence/intake collections (`v1/evidenceref*`, `v1/extractionintake*`) with `storage.ErrWriteNotPermitted`. Default read-only `planfi mcp` permits all 6 read-only `evidence` operations (`get-evidence-ref`, `list-evidence-refs`, `assess-evidence-conflicts`, `get-extraction-intake`, `list-extraction-intakes`, `discover-missing-evidence`) via `OpenReadOnly` (`mode=ro`) while blocking all 5 write `evidence` operations (`save-evidence-ref`, `archive-evidence-ref`, `verify-evidence-ref`, `resolve-evidence-conflict`, `intake-document-extraction`) with `write_not_permitted` unless `--allow-writes` is passed. Raw document binaries, OCR/LLM engines, and provider credentials are never stored in PlanFi household databases. See the [evidence operation reference](operations.md#evidence), [worked offline walkthrough](walkthroughs/field-level-evidence-intake.md) (`planfi guide example field-level-evidence-intake`), and [household sync guide](household-sync.md).

## Scale characteristics and benchmarks

PlanFi includes a deterministic 10-year synthetic SQLite household suite in `cmd/planfi/scale_benchmark_test.go` (isolated inside `t.TempDir()`, never touching a real household database) to catch `O(N^2)` loops, full-table scans, and heap-allocation spikes across multi-year household history on laptops and single-board computers.

The 1,000-record Budget limit excludes bank postings, statement references, corrections, bank balances, and reconciliation closes. Households can continue importing statements after reaching the limit on ordinary Budget records.

### Synthetic 10-year household shape

The generator (`seedScaleHousehold`) populates a temporary SQLite store through public `planning.Household` APIs using fixed evaluation date `2026-06-15` (opening cash anchored at `2016-08-01` so the 120-month cash horizon covers `2026-06` and the 30-day lookahead through `2026-07-31`):

- **5,040 bank postings** across 120 calendar months (`2016-07` through `2026-06`, 42 postings/month, imported in 10 deterministic annual CSV batches)
- **50 recurring budget entries** (2 income streams and 48 monthly/quarterly/annual expenses, including a `2026-06` bill-variance trigger)
- **500 brokerage tax lots and trades** across two taxable brokerage accounts (`480` tracked US-equity lots + `20` executed `PostBrokerageTrade` buys, including recent purchases within 30 days for wash-sale lookback), plus Traditional IRA, Roth IRA, College 529, and Family HSA accounts and 5 same-day market quotes
- **5 saved Invest scenarios**, **3 lender loans** (360-month mortgage with PMI, high-APR credit card, auto loan), **4 equity grants** (RSU, ISO, ESPP), **12 HSA receipts**, and **2 real estate properties**

### Running the scale smoke test and benchmarks

Short-mode runs (`go test -short`) skip the scale smoke test before creating its database. CI runs it in the coverage pass and skips it in the repeated race pass. To run all six read paths with latency and allocation checks, use the following command.

```sh
go test -count=1 -v ./cmd/planfi -run '^TestScaleHousehold'
```

Run the Go benchmarks with allocation reporting (use `-benchtime=1x` for a fast single-pass check on low-power hardware, or omit `-benchtime` for full statistical sampling):

```sh
go test -bench='^BenchmarkScale' -benchmem -benchtime=1x -run='^$' ./cmd/planfi
```

### Representative baseline metrics and regression ceilings

Observed single-pass (`-benchtime=1x`) baseline on `linux/arm64` (Raspberry Pi 4 / ARM Cortex-A72) alongside the conservative regression ceilings enforced by `TestScaleHouseholdSmoke` (calibrated ~3.5x–5x above low-power ARM baselines to avoid CI runner jitter while catching superlinear blowups; automatically scaled when `-race` is active):

| Operation | Benchmark | Observed (`linux/arm64`) | Heap / op (`linux/arm64`) | Smoke time ceiling | Smoke alloc ceiling |
| --- | --- | --- | --- | --- | --- |
| `ops household-state` | `BenchmarkScaleHouseholdState` | `~0.93 s/op` | `~38.0 MiB` (`240k allocs`) | `8s` | `150 MiB` |
| `ops verify-household` | `BenchmarkScaleVerifyHousehold` | `~2.06 s/op` | `~45.3 MiB` (`457k allocs`) | `10s` | `180 MiB` |
| `ops budget-month` | `BenchmarkScaleBudgetMonth` | `~0.52 s/op` | `~37.8 MiB` (`227k allocs`) | `8s` | `150 MiB` |
| `ops bill-variance` | `BenchmarkScaleBillVariance` | `~0.54 s/op` | `~25.4 MiB` (`209k allocs`) | `6s` | `110 MiB` |
| `ops household-opportunity-brief` | `BenchmarkScaleOpportunityBrief` | `~4.75 s/op` | `~168.9 MiB` (`2.32M allocs`) | `30s` | `600 MiB` |
| `planfi review --html` | `BenchmarkScaleReviewHTML` | `~5.71 s/op` | `~260.5 MiB` (`3.22M allocs`) | `35s` | `850 MiB` |

The benchmark files are build-tagged `//go:build !planfi_nosqlite` so `-tags planfi_nosqlite` builds remain completely isolated from SQLite.
