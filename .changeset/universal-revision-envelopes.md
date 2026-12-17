---
"planfi-cli": minor
---

Complete universal immutable revision envelopes, pure per-record schema upcasters, additive SQLite schema v13 append-only revision logs (`quote_observation`, `scenario_revision`, `equity_grant_revision`, `real_estate_property_revision`, `hsa_receipt_revision`, `household_currency_revision`), PostgreSQL/memory `BackfillRevisions` parity, and bi-temporal `AsOf` snapshot replay (`#771`, `#785`). Adds frozen `v1` active/tombstoned and `v99` fail-closed envelope JSON fixtures plus a frozen native `v0.1.0-schema13` golden household fixture under `testdata/upgrade-corpus/`, verifies byte-unmodified pre-v1/v6/v12 corpus upgrades and `-tags planfi_nosqlite` isolation, updates `docs/storage.md`, and registers all new distributable fixtures in `release-files.txt`.

Calculation impact: Zero replay delta on all existing forecasts, household reviews, and pinned `v6`/`v7` forecast receipts (`v6`: `$30,000.00 -> $36,187.26`; `v7`: `$20,849.59 -> $26,395.30`, 0-cent delta across all 30+ golden household totals). No existing financial calculation formula or `ForecastReceipt` wire digest changed.
