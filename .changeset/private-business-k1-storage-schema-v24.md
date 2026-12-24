---
"planfi-cli": minor
---

Add strictly additive SQLite migration `024.sql` (`storage.Version = 24`) creating `STRICT` C0 dual tables for `PrivateBusinessK1/v1` (`private_business_k1` / `private_business_k1_revision`; logical collections `v1/privatebusinessk1` and `v1/privatebusinessk1rev`), and enforce full 4-way parity across SQLite, PostgreSQL, Memory, `storage.Copy`, `HouseholdSnapshot/v1` (importing pre-v24 `<= 23` snapshots cleanly as empty while failing closed on missing companion `privatebusinessk1rev`), `VerifyReader` / `VerifyStore` (exact-cent Form 1065 Item L / Form 7203 capital-account rollforward identity, IRC §1367(a)(2) S-corp `$0.00` floor, IRC §707(c) guaranteed-payment and Form 1041 entity-form rules, IRC §1(h)(11) dividend bounds, `schemaVersion <= 1` fail-closed `ErrUnsupportedSchemaVersion`, and offline secret screening), `ProposalStagingStore` write-denial, frozen upgrade-corpus 0-cent replay parity, and `-tags planfi_nosqlite` builds (slice `#984` of capability `#942`).

Calculation impact: None. Migration `024.sql` is strictly additive with zero existing table alterations, zero historical row rewrites, and exact 0-cent replay delta across all frozen upgrade-corpus databases; all existing planning calculations, decision conformance cases, negative controls, and peer benchmarks remain unchanged.
