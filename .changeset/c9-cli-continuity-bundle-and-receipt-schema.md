---
"planfi-cli": minor
---

Wire CLI `planfi packet continuity --bundle` and `planfi packet verify-bundle [--extract]` commands with shared passphrase channels (`internal/cli/passphrase.go`), sanitized `apiVersion: 1` `BundleReceipt/v1` success/error envelopes across all 9 canonical error codes, and the installed offline Draft 2020-12 JSON Schema guide at `planfi guide bundle-receipt-schema` (`urn:planfi:schema:BundleReceipt:v1`).

Calculation impact: None. Factoring shared backup passphrase channel reading out of `internal/invest/migrate.go` into `internal/cli/passphrase.go` and wiring CLI continuity bundle transport preserves all financial calculations, packet outputs, and encrypted backup/restore behavior identically (verified by `TestReadBackupPassphraseChannelsAndBounds`, `TestEncryptedBackup`, and `TestContinuityBundleReceiptSchema`).
