---
"planfi-cli": minor
---

Implement `PrivateBusinessK1/v1` C0 versioned Go domain types (`PrivateBusinessK1`, `PrivateBusinessK1Items`, `PrivateBusinessCapitalAccount`, and strict `Save`/`Get`/`List`/`Archive` requests) and `(*Household)` CRUD methods (`SavePrivateBusinessK1`, `GetPrivateBusinessK1`, `ListPrivateBusinessK1s`, `ArchivePrivateBusinessK1`) enforcing optimistic C0 concurrency, active `OtherAssetPrivateBusiness` linkage at `/payload/assetId`, single active K-1 per `(assetId, taxYear)` uniqueness (`ErrAlreadyExists` at `/payload/taxYear`), active `DocumentRef` verification, offline secret screening via `ValidateNoSecretMaterial`, entity-form statutory rules (IRC §707(c), Form 1041, IRC §1(h)(11), IRC §1367(a)(2) S-corp `$0.00` floor vs partnership negative capital allowance), and exact-cent Form 1065 Item L / Form 7203 capital-account rollforward integrity (Worked Case 2 + negative controls; slice `#985` of capability `#942`).

Calculation impact: None. Adds new C0 `PrivateBusinessK1/v1` Go types and CRUD operations without modifying existing planning calculations, decision conformance cases, negative controls, or peer benchmarks.
