---
"planfi-cli": patch
---

Add SQLite v11 migration (`real_estate_property` `STRICT` table, `storage.Version` 10 → 11) and revision-checked saved real estate property CRUD operations (`save-real-estate-property`, `get-real-estate-property`, `list-real-estate-properties`, `archive-real-estate-property`) with optional `lenderLoanId` referential validation across memory, SQLite, and PostgreSQL, Draft 2020-12 JSON Schemas, and TypeScript/Python SDK codegen (slice 4 of #454 / #479).

Calculation impact: Purely additive storage migration (`internal/storage/011.sql`, collection `v1/realestate`) and household entity CRUD (`planning/real_estate.go`, `cli/ops_loans.go`, `cli/ops_real_estate_schema.go`) for primary, rental, and converted real estate properties; zero changes to any existing forecast, tax, budget, brokerage, or loan calculation formulas. Legacy v1, v5, v9, and v10 SQLite files upgrade transparently to v11 without mutating existing records (including `equity_grant` rows), and read-only `storage.InspectRecords` leaves v10 files unmutated. Real estate tax and cash-flow projection (`project-real-estate`), `real-estate-2026` conformance fixtures, real estate walkthrough docs, and the feature minor changeset remain owned by sibling slices (`real-estate-projection-engine` and `real-estate-cli-conformance-docs`).
