---
"planfi-cli": minor
---

Breaking (pre-`v1.0.0` API consistency): migrate Brokerage, Inventory, 529, Roth Conversion `expectedRevisions`, `HouseholdState.AccountRevisions`, Equity Grants, HSA Receipts, and Real Estate Property public `revision` fields and `Household` archive methods (`ArchiveInvestmentAccount`, `ArchiveEquityGrant`, `ArchiveHSAReceipt`, `ArchiveRealEstateProperty`) from `int64` to `planning.Revision` (canonical JSON string wire tokens with pre-`v1.0.0` non-negative integer request decoding and zero SQL migration for persisted counter records).

Calculation impact: None. Zero financial calculation formulas, tax brackets, RMD tables, withdrawal rules, rounding rules, or market history series change. All migrated operations preserve identical numerical amounts, dates, and balances; only concurrency revision tokens move from JSON integers to canonical JSON strings with legacy integer request compatibility. All decision conformance cases and peer benchmarks pass unchanged.
