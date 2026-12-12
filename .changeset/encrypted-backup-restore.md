---
"planfi-cli": minor
---

Add passphrase-encrypted household backup and restore (`planfi data [-db SOURCE] backup -encrypt ... NEW_FILE` and `planfi data restore ... ENCRYPTED_BACKUP NEW_FILE`, backed by `storage.BackupEncrypted` and `storage.RestoreEncrypted`) using the `PLFIENC` v1 streaming authenticated encryption format (RFC 9106 Argon2id + chunked AES-256-GCM with a 48-byte header, 53-byte header-bound AAD, bounded decrypt KDF limits, private `0600`/Windows owner-only ACL outputs, atomic stage-verify-publish without overwriting existing files, and key/passphrase zeroing) for #638. Passphrases are accepted only via `-passphrase-stdin`, `-passphrase-file`, `-passphrase-env`, or `PLANFI_BACKUP_PASSPHRASE` (never via CLI argv or echoed in output/errors), `Verification` adds an additive `encrypted` (`omitempty`) field preserving exact plaintext wire output, `planfi data verify` detects `PLFIENC` files with actionable restore guidance, and `-tags planfi_nosqlite` build isolation is preserved.

Calculation impact: None. No planning, tax, or projection formulas changed; all supported financial conformance cases and historical receipt replays produce identical results.
