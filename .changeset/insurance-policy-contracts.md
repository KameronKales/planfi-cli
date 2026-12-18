---
"planfi-cli": minor
---

Add validated C4 `InsurancePolicy/v1` domain contracts (`InsurancePolicySchemaVersion`, `InsurancePolicyKind`, `PolicyBeneficiaryShare`, `PolicyBeneficiaries`, `InsurancePolicy`, `SaveInsurancePolicyRequest`, `InsurancePolicyIDRequest`, `ListInsurancePoliciesRequest`, `ArchiveInsurancePolicyRequest`, `ValidateInsurancePolicyID`) with explicit always-serialized `employerSponsored` portability semantics, exact-10000-bps beneficiary tier canonicalization, canonical `linkedAssetRef`/`documentRefIds` validation, reused offline `ValidateNoSecretMaterial` rejection on `policyNumber`, and strict `contractjson.Object` decoding with RFC 6901 JSON Pointer errors under both default and `-tags planfi_nosqlite` builds (`#855`, slice 1 of `#775`).

Calculation impact: None. These additive Go domain contracts and input validators do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation.
