---
"planfi-cli": patch
---

Add SQLite v10 migration (`equity_grant` `STRICT` table, `storage.Version` 9 → 10) and revision-checked saved equity grant CRUD operations (`save-equity-grant`, `get-equity-grant`, `list-equity-grants`, `archive-equity-grant`) across memory, SQLite, and PostgreSQL with strict Draft 2020-12 JSON Schemas and TypeScript/Python SDK codegen (slice 1 of #454 / #476).

Calculation impact: Purely additive storage migration (`internal/storage/010.sql`, collection `v1/equitygrant`) and household entity CRUD (`planning/equity_grant.go`, `cli/ops_brokerage.go`, `cli/ops_equity_schema.go`) for RSU, ISO, and ESPP grants; zero changes to any existing forecast, tax, budget, or brokerage calculation formulas. Legacy v1, v5, and v9 SQLite files upgrade transparently to v10 without mutating existing records, and read-only `storage.InspectRecords` leaves v9 files unmutated. Equity compensation tax/cash-flow projection (`project-equity-comp`), `equity-comp-2026` conformance fixtures, brokerage walkthrough docs, and the feature minor changeset remain owned by sibling slices (`equity-comp-projection-engine` and `equity-comp-cli-conformance-docs`).
