---
"planfi-cli": minor
---

Add transactional C0 dual-write `OtherAsset` CRUD (`SaveOtherAsset`, `GetOtherAsset`, `ListOtherAssets`, `ArchiveOtherAsset`) on `(*planning.Household)`, fold bi-temporal `OtherAsset` valuations into `HouseholdCurrencyReport` (`source: "other-asset"`), and wire active/archived `OtherAsset` records as native `other:<id>` targets in C1 `AuditHouseholdOwnership` and `SaveOwnershipEdge` (slice 5 of capability `#774`, `#809`).

Calculation impact: Additive only for households that save `OtherAsset` records. When no `OtherAsset` exists, `HouseholdCurrencyReport`, Invest `Review`, and `forecast` have an exact 0-cent replay delta. When active `OtherAsset` records exist as of `asOf` (via C0 bi-temporal `ScanAsOf`), exact-cent USD valuations with `valuedAsOf <= asOf` convert at `asOf` closing FX rates using `roundHalfAwayFromZero` (keeping explicit `$0.00` observable and excluding `costBasisUsd`), while unvalued assets or `valuedAsOf > asOf` emit `missing-valuation`, increment `MissingAccountCount`, and mark `NetWorth` unknown (`incomplete-inputs`) while `KnownNetWorth` sums known values. All existing decision conformance cases, negative controls, and peer benchmarks remain unchanged.
