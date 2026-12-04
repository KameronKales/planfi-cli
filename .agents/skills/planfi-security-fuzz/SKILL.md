---
name: planfi-security-fuzz
description: Audit PlanFi parsers, file outputs, HTTP data feeds, storage boundaries and receipts for adversarial inputs, DoS, tenant leaks and credential exposure. Use when adding external file/feed parsers, modifying storage or backup paths, or running a periodic security hardening pass.
---

# Audit PlanFi against adversarial inputs and data leaks

PlanFi ingests untrusted external financial formats (OFX/QFX, arbitrary bank CSVs, JSON/Alpaca/ECB/Shiller feeds, 64 MiB forecast receipts, SQLite files and PostgreSQL URLs) and writes local databases, backups and private HTML reports. Test every boundary using synthetic inputs and temporary directories—never real household data or live credentials.

## Security & fuzzing checklist

| Surface | What to test | Expected behavior |
| --- | --- | --- |
| Untrusted parsers | Run `go test -fuzz` (or targeted adversarial corpora) against OFX/QFX, CSV bank statement, JSON plan, forecast receipt, `ParseUSD`, `ParseUnitPrice` and currency/FX parsers. | No panics, no unbounded allocations, no partial writes; malformed inputs return `ErrInvalidInput` / `invalid_input` with clean pointers. |
| Resource limits & DoS | Test oversized stdin/receipts (> 64 MiB), deeply nested JSON, huge CSV row counts, 1440-month extreme plans and HTTP feeds exceeding timeout (20s), response cap (16 MiB) or redirect limits. | Clean rejection within bounded memory and time; context cancellation aborts promptly. |
| Filesystem & output safety | Test `data backup`, `data copy`, SQLite paths and `--html` report outputs with symlinks, `..` traversal, read-only destinations and special characters (including HTML/script injection in security/merchant names). | Private file permissions, safe HTML escaping in interactive reports, and atomic publish with no partial files on error. |
| Tenant & storage isolation | Test PostgreSQL `?household=A` vs `?household=B` (when `PLANFI_TEST_POSTGRES` is available) and `household.Store` key-prefix boundaries with NUL/delimiter characters. | Zero cross-household reads or writes; invalid IDs containing NUL are rejected. |
| Credential & privacy hygiene | Supply dummy `PGPASSWORD`, `PLANFI_DB` credentials and `APCA_API_SECRET_KEY`; trigger connection, HTTP and validation failures. Inspect stderr, JSON errors, logs and captured receipts. | Secrets never appear in errors, stdout/stderr, receipts or backups; Alpaca credentials are scoped only to the Alpaca provider. |

## Reporting & fixes

For every finding, record the minimal reproducer, affected package/file, severity and whether a permanent Go fuzz target or regression test should be added. Keep real credentials and household records out of tests, logs and issue reports.
