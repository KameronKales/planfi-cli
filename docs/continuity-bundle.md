# Encrypted Family Continuity Bundle

Run `planfi guide continuity-bundle` (or `planfi --json guide continuity-bundle`) to read this guide offline from any installed binary. For the machine-readable Draft 2020-12 JSON Schema covering bundle receipts and sanitized error envelopes (`urn:planfi:schema:BundleReceipt:v1`), run `planfi guide bundle-receipt-schema` ([BundleReceipt/v1 schema](bundle-receipt-schema.md)).

A **Family Continuity Bundle** (`FamilyContinuityBundle/v1`) packages one committed household snapshot into a single passphrase-encrypted offline archive containing:

- `bundle-manifest.json` — deterministic JSON manifest declaring every bundled member, byte length, SHA-256 digest, and dated `DocumentRef` metadata index
- `household-snapshot.json` — portable, store-agnostic `HouseholdSnapshot/v1` JSON archive
- `household.sqlite` — verified SQLite database copy (included by standard builds; omitted by `-tags planfi_nosqlite` builds)
- `continuity.html` — self-contained offline emergency continuity binder (rendered under `executor` scope)
- `spouse.html` — self-contained offline executive household briefing (rendered under `spouse` scope)
- `documents/<sha256>.pdf` — optional local PDF documents included **only** when explicitly requested with `--embed-document` and `--document-root` (content-addressed and deduplicated by lowercase SHA-256 hex digest, mapped from `DocumentRef.id` in `bundle-manifest.json`)

> **v1 Recovery Mode:** Core v1 supports **command-line unlock only (or embeddable Go library via `planning/continuity`)**. A terminal-free graphical or desktop recovery helper is out of scope for v1 until a separate maintainer decision and ADR authorize its launcher, secret-entry surface, and release lifecycle.

## Trust boundary: full-household custody vs. C8 `ViewScope`

- **Full-household custody:** Anyone with the encrypted bundle file and its recovery passphrase can decrypt and recover the **entire** household snapshot, complete revision history, and SQLite database (when included). Keep the bundle and recovery passphrase under full-household custody (for example, the encrypted file in family storage and the passphrase in a shared family password manager or sealed offline copy). There is no recovery backdoor if the passphrase is lost.
- **`ViewScope` applies only to rendered packets:** Inside the bundle, `continuity.html` uses the `executor` packet scope and `spouse.html` uses the `spouse` packet scope. Scope overrides (`--scope` / `--view-scope`) are rejected on `--bundle` export. For limited advisor sharing (CPA, estate attorney, or insurance broker), export a standalone scoped packet with `planfi packet <kind>` or `planfi ops export-packet` instead of sharing a continuity bundle.
- **Local-only CLI and Go library boundary:** Because bundle export, verification, and extraction handle local filesystem paths and recovery passphrases, these commands are intentionally excluded from `planfi ops catalog` and `planfi mcp`.
- **Sanitized receipts and errors:** Both `--json` receipts (`BundleReceipt/v1`) and error envelopes omit filenames, filesystem paths, URIs, database DSNs, passphrases, record IDs, and financial balances.

## Synthetic end-to-end export, verify, extract, and restore drill

Run this offline drill in a temporary directory using synthetic household data. It never touches your default household database (`PLANFI_DB`).

### 1. Create a synthetic household and export an encrypted bundle

```sh
work="$(mktemp -d)"

printf '%s\n' '{"date":"2026-06-15","amount":{"currency":"USD","amount":"12500.01"}}' |
  planfi --db "$work/source.sqlite" --json ops set-opening-cash

printf '%s\n' 'synthetic-recovery-passphrase' |
  planfi --db "$work/source.sqlite" --json packet continuity \
    --as-of 2026-06-15 \
    --passphrase-stdin \
    --bundle "$work/family-continuity-2026-06-15.bundle"
```

The JSON receipt confirms single-commit encryption and verification:

```json
{
  "apiVersion": 1,
  "ok": true,
  "result": {
    "format": "FamilyContinuityBundle/v1",
    "asOf": "2026-06-15",
    "encrypted": true,
    "portableRestore": "verified",
    "sqliteCheck": "verified"
  }
}
```

### 2. Verify the encrypted bundle offline (without touching `PLANFI_DB`)

`planfi packet verify-bundle` authenticates the `PLFIENC` v1 ciphertext, verifies the inner `PLFIBND1` format discriminator, validates `bundle-manifest.json` and every member SHA-256 digest, and confirms the bundled `HouseholdSnapshot/v1` (and `household.sqlite` on standard builds) agree on the exact same committed household state—without opening `PLANFI_DB` or any default database. Passing `--db` to `verify-bundle` fails closed with `invalid_input`.

```sh
printf '%s\n' 'synthetic-recovery-passphrase' |
  planfi --json packet verify-bundle --passphrase-stdin \
    "$work/family-continuity-2026-06-15.bundle"
```

### 3. Extract privately into a new directory

`--extract NEWDIR` authenticates the entire bundle before publishing, stages members in a private sibling directory (`0700` / owner-only ACLs), and atomically publishes `NEWDIR` without replacing any existing file, symlink, or directory:

```sh
printf '%s\n' 'synthetic-recovery-passphrase' |
  planfi --json packet verify-bundle \
    --passphrase-stdin \
    --extract "$work/recovered" \
    "$work/family-continuity-2026-06-15.bundle"
```

Inside `"$work/recovered"`, family members can open `continuity.html` and `spouse.html` offline in any browser without running a server or connecting to the internet.

### 4. Verify SQLite restore and portable JSON snapshot restore

Verify the extracted SQLite database directly with `data verify`:

```sh
planfi --db "$work/recovered/household.sqlite" data verify
```

Verify portable recovery by importing `household-snapshot.json` into a fresh database (SQLite, PostgreSQL, or a registered Go `household.Store`) and running `data verify`:

```sh
planfi --db "$work/from-json.sqlite" data import "$work/recovered/household-snapshot.json"
planfi --db "$work/from-json.sqlite" data verify
```

## Opt-in local PDF document embedding

By default, every active local PDF `DocumentRef` as of `--as-of` is recorded in `bundle-manifest.json` as `reference_only` metadata (`id`, canonical `file:///` `uri`, recorded `sha256`, and `status`). Export performs **zero** filesystem opens on document URIs unless you explicitly opt in, and verification/extraction **never** opens referenced URIs.

To embed specific local PDF files into the encrypted archive under `documents/<sha256>.pdf`, pass `--document-root DIR` alongside one or more `--embed-document ID` flags:

```sh
mkdir -p "$work/docs"
printf '%%PDF-1.4\n%% synthetic sample pdf\n%%%%EOF\n' > "$work/docs/estate-will.pdf"
will_sha="$(sha256sum "$work/docs/estate-will.pdf" | awk '{print $1}')"

printf '{"payload":{"id":"doc-will","kind":"will","title":"Synthetic Will","uri":"file://%s","sha256":"%s","effectiveDate":"2026-01-01","linkedRefs":[]},"effectiveAt":"2026-01-01"}\n' \
  "$work/docs/estate-will.pdf" "$will_sha" |
  planfi --db "$work/source.sqlite" --json ops save-document-ref

printf '%s\n' 'synthetic-recovery-passphrase' |
  planfi --db "$work/source.sqlite" --json packet continuity \
    --as-of 2026-06-15 \
    --document-root "$work/docs" \
    --embed-document doc-will \
    --passphrase-stdin \
    --bundle "$work/family-with-pdf.bundle"
```

When `--embed-document` is used, PlanFi resolves the canonical local `file:///` URI strictly inside `--document-root`, rejects symlinks, reparse points, and path traversal outside the root, enforces the per-PDF 16 MiB bound, verifies the file bytes against the recorded `DocumentRef.sha256` digest over the exact bytes read, and embeds only the explicitly listed IDs.

## Passphrase channels

Supply the recovery passphrase through at most one of four non-argv channels (a literal `--passphrase` flag is intentionally unsupported so secrets never enter shell history or process listings):

- `--passphrase-stdin` — read one line from stdin (strips at most one trailing `\r\n` or `\n`).
- `--passphrase-file FILE` — read a regular file (`1..4096` bytes; rejects named pipes/FIFOs and strips at most one trailing `\r\n` or `\n`).
- `--passphrase-env VAR` — read environment variable `VAR` verbatim.
- `PLANFI_BACKUP_PASSPHRASE` — fallback environment variable used when no passphrase flag is supplied.

## Handling `private_publish_unavailable` on exFAT, SMB/NAS, and sync folders

Bundle export and `--extract` publish completed outputs atomically with owner-only private permissions and fail-closed no-replace semantics (`os.Link` for bundle files; Linux `renameat2(RENAME_NOREPLACE)`, macOS `renameatx_np(RENAME_EXCL)`, or Windows `MoveFileExW` with zero flags for extracted directories).

Filesystems that lack hard links, no-replace directory rename, or private owner-only file permissions/ACLs—including **exFAT / FAT32 USB drives**, **SMB / CIFS / NFS NAS mounts**, and **iCloud Drive / Dropbox / OneDrive cloud-sync folders**—can fail closed with `"code": "private_publish_unavailable"` rather than weakening overwrite protection or exposing partially written plaintext.

**Recommended workflow for NAS, external drives, and cloud-sync folders:**

1. Export the bundle to a supported local directory first (APFS on macOS, ext4/XFS/btrfs on Linux, or NTFS on Windows):
   ```sh
   printf '%s\n' 'synthetic-recovery-passphrase' |
     planfi --db "$work/source.sqlite" --json packet continuity \
       --as-of 2026-06-15 \
       --passphrase-stdin \
       --bundle "$work/family-continuity-2026-06-15.bundle"
   ```
2. Verify the encrypted bundle on that local filesystem:
   ```sh
   printf '%s\n' 'synthetic-recovery-passphrase' |
     planfi --json packet verify-bundle --passphrase-stdin \
       "$work/family-continuity-2026-06-15.bundle"
   ```
3. Copy the verified encrypted `.bundle` file to your NAS, exFAT drive, or iCloud/cloud-sync folder using your normal file copy tool.
4. When recovering later, copy the `.bundle` file back to a supported local directory before running `planfi packet verify-bundle --extract NEWDIR <bundle-file>`.

## Standard vs. `-tags planfi_nosqlite` builds

| Producer build | Reader build | `portableRestore` | `sqliteCheck` | Behavior |
| --- | --- | --- | --- | --- |
| Standard (SQLite) | Standard (SQLite) | `"verified"` | `"verified"` | Exports and verifies both `household.sqlite` and `household-snapshot.json` for exact logical parity. |
| Standard (SQLite) | `-tags planfi_nosqlite` | `"verified"` | `"unsupported"` | Authenticates and verifies the manifest, packets, and portable snapshot; preserves `household.sqlite` byte-for-byte on `--extract` while reporting `"unsupported"` for SQLite verification. |
| `-tags planfi_nosqlite` | Standard (SQLite) | `"verified"` | `"omitted"` | Portable-only bundle (no `household.sqlite` member); restore via `planfi --db restored.sqlite data import household-snapshot.json` and `data verify`. |
| `-tags planfi_nosqlite` | `-tags planfi_nosqlite` | `"verified"` | `"omitted"` | Portable-only bundle; restore into PostgreSQL or a registered Go `household.Store` via `data import` and `data verify`. |

## Format invariants, bounds, and error codes

- **Encryption & discriminator:** Reuses `PLFIENC` v1 (Argon2id + chunked AES-256-GCM) with an authenticated 8-byte inner prefix `PLFIBND1` followed by a deterministic, uncompressed USTAR archive (manifest first, remaining regular files in ascending ASCII order). Legacy encrypted SQLite backups (`SQLite format 3\0`) are distinguished in memory before any destination write: `data restore` rejects continuity bundles and `packet verify-bundle` rejects legacy SQLite backups without creating or mutating destination files.
- **Bounded verification:** Enforces hard streaming caps before allocation or staging: `512 MiB` total authenticated plaintext, `1,024` archive members, `1 MiB` manifest, `64 MiB` portable snapshot, `256 MiB` SQLite file, and `16 MiB` per HTML packet or embedded PDF.
- **Closed `BundleReceipt/v1` error codes:** `invalid_input`, `authentication_failed`, `incompatible_version`, `invalid_bundle`, `limit_exceeded`, `already_exists`, `private_publish_unavailable`, `canceled`, and `command_failed`. See [BundleReceipt/v1 schema](bundle-receipt-schema.md) (`planfi guide bundle-receipt-schema`).

## Go library integration

Go applications can invoke the same engine directly without shelling out to the CLI via `github.com/KameronKales/planfi-cli/planning/continuity`:

- `continuity.Export(ctx, continuity.ExportRequest{...}, passphrase)`
- `continuity.Verify(ctx, bundlePath, passphrase)`
- `continuity.Extract(ctx, bundlePath, destDir, passphrase)`

See [Storage and backups](storage.md) for single-file encrypted SQLite backups (`data backup -encrypt` / `data restore`) and portable `HouseholdSnapshot/v1` snapshots (`data export` / `data import`), and [Domain Map & Trust Boundaries](architecture-map.md) for canonical package ownership.
