# ADR-0006: Capture and recover one household state in a family continuity bundle

- **ADR-ID:** `ADR-0006`
- **Status:** `Proposed`
- **Date:** `2026-12-27`
- **Related Issues:** `#804, #779, #1030`
- **Affected Domains:** `packets, documents, household storage, cli`
- **Supersedes:** `None`
- **Superseded By:** `None`
- **Invariants:** `INV-0006-01, INV-0006-02, INV-0006-03, INV-0006-04, INV-0006-05, INV-0006-06`

## 1. Context & Decision

A custodian needs a single offline recovery file whose database, dated packets and document index agree. At `f09f2b5`, each packet export and portable snapshot can start its own read transaction. The contract map lists 245 operations and 25 migrations. C8 supplies both packet builders. Compose them with the existing snapshot and authenticated backup operations, using the following proposed v1 decisions. [Issue and review history](https://github.com/KameronKales/planfi-cli/issues/804)

## 2. Alternatives Considered (Including No Change)

| Option | Benefit | Cost | Disposition |
| --- | --- | --- | --- |
| Option A: No Change | Today's backup and packet commands work independently. | A writer can commit between commands. The family has to reconcile the outputs. | Reject |
| Option B: Extend Existing Primitive | Reuse PLFIENC v1, the snapshot verifier, the packet engine and the read transaction. | Requires an inner payload type, a bounded member reader and platform-specific private publication. | Propose |
| Option C: Desktop vault service | Could own a graphical unlock workflow. | Adds a process, secret-entry surface and release lifecycle. | Separate maintainer decision |

## 3. Reuse & Canonical Ownership Analysis

`planning/continuity` owns typed export, verify and extract orchestration. For a SQLite source first make a private verified `VACUUM INTO` copy including committed WAL data. Read only that copy thereafter. For other supported sources use one `storage.InspectRecords` callback with a single `household.Reader` and its schema version. Within that callback derive the portable snapshot, both structured packets, and the dated document index. For a SQLite-enabled producer with a non-SQLite source, import the captured snapshot into a new private SQLite file and verify it. A tagged producer omits SQLite. No operation reopens a live source to fill a missing artifact.

Factor `storage.ExportSnapshotFromReader(ctx, reader, schemaVersion, writer)` out of `ExportSnapshot`. Expose `planning.ExportPacketFromReader(ctx, reader, req)` as a canonicalizing, scope-sanitizing wrapper over `exportPacketTx`. Add `planning.DocumentRefsAsOfFromReader(ctx, reader, asOf)` for dated metadata. Keep the current public entry points as delegates. Render through `internal/packethtml` from both CLI and bundle code, preserving existing exported CLI wrappers. The renderer takes explicit packet inputs and engine version. Identical inputs must produce byte-identical HTML. Archive encoding, authenticated I/O, bounded verification and private filesystem publication belong in `internal/storage`. [Domain ownership](../architecture-map.md)

## 4. Downstream Use Cases

A custodian exports one file. A trusted local Go application or CLI recovers it into a fresh directory. A family member can open the extracted HTML offline. For advisor sharing, the existing scoped packet export provides the limited artifact. Anyone with the full bundle and passphrase can recover the entire household. SDK/MCP consumers can discover the receipt schema through the installed guide and continue using `ops export-packet` for scoped reads.

A terminal-free unlock and restore experience requires a separate helper decision. The maintainer must choose a supported launcher and distribution model or explicitly accept command-line recovery for v1. If chosen, the helper needs its own child, ADR, platform/secret-entry and release review. A successful CLI drill establishes only the core recovery claim.

## 5. Compatibility & Migration Impact

Keep PLFIENC v1 header, flags, algorithm, parameters and passphrase channels. Inside the authenticated plaintext write the eight bytes `PLFIBND1` followed immediately by an uncompressed USTAR archive. Existing SQLite backups start with `SQLite format 3\0`. Current readers must authenticate and inspect the inner prefix in memory before forwarding plaintext to a filesystem writer. Authenticate through EOF before any publication. Verify legacy encrypted SQLite round trips and refusal by a pre-bundle restore binary of a new bundle. Old stores are read-only at source. If restoration performs an existing migration, compare logical records at the same schema version on privately upgraded copies. All interfaces are additive. The database schema and `household.Store` remain at their existing versions.

Use regular USTAR files only with deterministic headers, manifest first and remaining names in ascending ASCII order. End with exactly two zero blocks and EOF. Reject extension records, links, aliases, unsupported types, padding with nonzero bytes, duplicate or unlisted names. Manifest artifact descriptors declare each path and kind. Validate normalized portable names against the kind's grammar, singleton snapshot and optional SQLite roles, document references, unique packet identities and closed engine packet-kind/scope enums. The family's v1 producer emits continuity/executor and spouse/spouse. The verifier permits additional declared, recognized packet identities without a new envelope version. Require family baseline identities for a family recovery receipt. Fix member names for the sold family outputs to `continuity.html` and `spouse.html`. Reject scope overrides on full-backup export.

## 6. Security & Trust Boundaries

Use a new private sibling staging area. Files are owner-readable/writable, directories owner-only, with protected Windows ACLs. For a completed file use exclusive hard-link publication. Publish a completed directory using same-filesystem Linux `renameat2(RENAME_NOREPLACE)`, Darwin `renameatx_np(RENAME_EXCL)`, or Windows `MoveFileExW` with zero flags. If the primitive or required permissions are unavailable, return an error. A preflight existence check alone cannot protect a concurrent creator. Reject an existing file, symlink or empty directory. Dispose of scratch on returned failures and cancellation. Preflight space when the OS reports it, enforce actual streaming budgets, and handle disk-full and failed sync before publication. [Linux rename](https://man7.org/linux/man-pages/man2/rename.2.html) · [Windows move](https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-movefileexw)

Maximum authenticated plaintext including magic and headers is 512 MiB. Cap all archive members together at 1,024, manifest at 1 MiB, snapshot at the existing 64 MiB, SQLite at 256 MiB and each HTML or PDF at 16 MiB. Count bytes while reading and before allocating or staging. Every document ref is metadata by default. For explicitly selected IDs only, validate the canonical local URI and read a regular PDF from an explicitly trusted root, reject links and reparse points during resolution, and verify the recorded digest over the same bounded bytes that are bundled. Verification and recovery never open the referenced URI.

The host supplies explicit household access, filesystem authority and secret custody. C8 redaction governs only packet output. Keep filesystem and passphrase verbs off MCP/remote ops. Only explicitly selected PDF data crosses the document-file boundary. Release packages carry code and documentation, never household data. Public receipts and errors exclude filenames, paths, DSNs, passphrases, record IDs and balances. [Trust boundaries](../architecture-map.md)

## 7. Explicit Invariants

The following are acceptance gates for implementation. Test names identify proposed coverage.

| ID | Statement | Enforcement | Verification |
| --- | --- | --- | --- |
| INV-0006-01 | Concurrent commits yield one frozen household across both restores, packets and document index. | test | TestContinuityBundleCapture |
| INV-0006-02 | Wrong-kind inputs publish nothing, legacy backups restore and wrong-kind plaintext never reaches a destination writer. | test | TestContinuityBundleDiscriminator |
| INV-0006-03 | Authenticated, bounded and declared members round-trip across both build tags. Reference-only export and all recovery paths perform zero document URI opens. | test | TestContinuityBundleMatrix and TestContinuityBundleManifest |
| INV-0006-04 | On each release OS, one concurrent publisher wins, existing destinations retain their contents, failed attempts clean scratch and every published artifact has private access. | test | TestContinuityBundlePublish |
| INV-0006-05 | Identical dated packet inputs render identical bytes. Known zero, unavailable net worth and exact cents survive reconstruction. | test | TestContinuityBundleFinancialParity |
| INV-0006-06 | Installed offline Draft 2020-12 receipt schema validates success and sanitized failure envelopes for both CLI and Go. | schema | TestContinuityBundleReceiptSchema |

## 8. Rejected Alternatives

Separately invoking `ExportSnapshot` and `Household.ExportPacket` allows independent committed states. Encoding the payload type in an outer flags byte conflicts with existing reader validation. Plain rename can replace an existing destination. Exposing path and passphrase verbs through MCP would extend the host's filesystem authority to callers. Adding a GUI to the core slice would make its release depend on unresolved platform and secret-entry decisions.

## 9. Reconsideration Triggers

Revisit the design if a new PLFIENC payload-type facility ships, a supported filesystem lacks private no-replace publication, measured legitimate household sizes exceed a v1 bound, #1030 changes the packet policy model, a consumer needs advisor-scoped encrypted sharing, or a maintainer authorizes a terminal-free recovery client.
