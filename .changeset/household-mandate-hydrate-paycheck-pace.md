---
"planfi-cli": minor
---

Hydrate optional active `HouseholdMandate` defaults (`alertMaterialityUsd` and `taxPriorityOrder`) in `(*Household).CheckPaycheckPace` and CLI `check-paycheck-pace` via read-only household access when an existing DB file or non-file DSN is supplied, while falling back directly to stateless `planning.CheckPaycheckPace` with zero DB file creation when no DB file exists. Emit optional `mandateGuidance` (`alertMaterialityUsd`, `withholdingDriftMaterial`, `prioritizedPayrollBuckets` ordered strictly across applicable `401k_match`, `hsa`, `401k_max` tokens) and optional `mandateApplied` provenance only when hydrated, honor explicit overrides (including `$0.00`) 100%, and update the Draft 2020-12 operation schema (`#880`, slice of `#776`).

Calculation impact: Additive optional `mandateGuidance` and `mandateApplied` fields when `alertMaterialityUsd` and/or `taxPriorityOrder` are supplied explicitly or hydrated from an active `HouseholdMandate`. Zero change to IRC §6654, §402(g), §414(v), SECURE 2.0 §603, or §223 HSA statutory calculations; 0-cent and 0-byte delta when neither the request nor an active mandate supplies policy fields.
