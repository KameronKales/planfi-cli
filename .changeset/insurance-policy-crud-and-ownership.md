---
"planfi-cli": minor
---

Add transactional C0 dual-write `InsurancePolicy` CRUD (`SaveInsurancePolicy`, `GetInsurancePolicy`, `ListInsurancePolicies`, `ArchiveInsurancePolicy`) on `(*planning.Household)` with atomic cross-domain reference validation (`insuredEntityId`, `ownerEntityId`, `beneficiaries`, `linkedAssetRef`, `linkedExpenseId`, and `documentRefIds`), wire active/archived `InsurancePolicy` records as native `policy:<id>` targets in C1 `AuditHouseholdOwnership` and `SaveOwnershipEdge` while preserving external declared `policy:*` compatibility, and extend C1 `ArchiveHouseholdEntity` and entity kind-change guards to protect active `InsurancePolicy` references (`#857`, slice 3 of `#775`).

Calculation impact: None. `InsurancePolicy` records are policy-audit metadata only and never post to or modify Budget cash flows, CashCalendar, Review, or Invest forecasts (verified by Case R-5 exact 0-cent replay parity). All existing decision conformance cases, negative controls, and peer benchmarks remain unchanged.
