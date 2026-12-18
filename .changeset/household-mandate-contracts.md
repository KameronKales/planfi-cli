---
"planfi-cli": minor
---

Add validated C5 `HouseholdMandate/v1` domain contracts (`HouseholdMandateSchemaVersion`, `HouseholdMandateDefaultID`, `HouseholdMandateMaxUSDCents`, `HouseholdMandateMaxRatioBps`, `HouseholdMandateMaxPriorities`, `HouseholdMandateMaxPriorityBytes`, canonical 8-token `TaxPriorityOrder` constants and `IsValidTaxPriorityToken`, `MandateAllocationTarget`, `HouseholdMandate`, `MandateHydrationInfo`, `SaveHouseholdMandateRequest`, `GetHouseholdMandateRequest`, `ArchiveHouseholdMandateRequest`) with strict `contractjson.Object` decoding, exact-10000-bps allocation target validation, deterministic canonicalization, and offline C3 `ValidateNoSecretMaterial` secret rejection with RFC 6901 JSON Pointer errors (`#873`, slice 1 of `#776`).

Calculation impact: None. These additive Go domain contracts and input validators do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation.
