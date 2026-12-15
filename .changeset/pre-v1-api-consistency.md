---
"planfi-cli": minor
---

Breaking (pre-`v1.0.0` API consistency): finalize offline documentation (`docs/operations.md`, `docs/integration.md`, `docs/upgrading.md`, `sdk/typescript/README.md`, `sdk/python/README.md`), release smoke verification (`scripts/smoke-release.py`), and source manifest coverage (`release-files.txt`) for all four pre-`v1.0.0` API consistency improvements:

1. **Unified string `planning.Revision` wire contract:** All optimistic-concurrency and provenance revision fields across `scenarios`, `budget`, `bank`, `envelopes`, `brokerage`, `loans`, and `currency` serialize as canonical opaque JSON strings (`planning.Revision`), with pre-`v1.0.0` backward-compatible decoding for non-negative JSON integer request literals (`0` -> `""`, `1..math.MaxInt64` -> base-10 string) and zero SQLite/PostgreSQL schema migrations.
2. **`ForecastReceipt` v6/v7 format bump:** Standard scenario receipts (`receiptVersion: 6`) and inventory-linked receipts (`receiptVersion: 7`) record canonical string `scenarioRevision` and `accountSources[].revision` tokens; legacy v4/v5 receipts fail `replay-forecast` with `incompatible_version`.
3. **Canonical `list-*` / `get-*` read operations with `deprecatedFor`:** All 7 legacy read operations remain registered as byte-identical aliases carrying `"deprecatedFor": "<canonical>"` in `ops catalog` and `ops schema` until the `v1.0.0` cutoff (`list-budget-records`, `list-merchant-rules`, `list-bank-reconciliations`, `list-bank-transfers`, `list-investment-valuations`, `get-loan-register`, `list-reimbursement-claims`).
4. **Dynamic `formatOpsUsage()` and offline SDK packaging:** `planfi help ops` is generated dynamically by domain from `operationDefinitions`, and `sdk/typescript` (`package.json`, `tsconfig.json`) and `sdk/python` (`pyproject.toml`) ship as version-synchronized offline-installable `planfi-client` packages.

Calculation impact: None. Zero financial calculation formulas, tax brackets, RMD tables, withdrawal rules, rounding rules, or market history series changed. All decision conformance cases, negative controls, and peer benchmarks produce identical numerical results (`$30,000.00 -> $36,187.26` sample forecast, `$1,100.07` linked Budget cash).
