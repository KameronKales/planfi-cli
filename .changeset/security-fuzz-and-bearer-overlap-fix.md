---
"planfi-cli": patch
---

Add permanent Go security fuzz targets for governance dispatch, normalized ingestion, credential hygiene, and `DocumentRef` URI validation, and fix overlapping `Bearer`/`Basic` token scan bypass in `ValidateNoCredentialMaterial` (#1063).

- Adds `planning/fuzz_security_test.go` with 4 permanent Go fuzz targets (`FuzzValidateNoCredentialMaterial`, `FuzzStageChangeProposalDecodeAndValidate`, `FuzzIngestNormalizedBatchDecodeAndValidate`, `FuzzDocumentRefURIValidation`) plus oversized-batch and 22-verb coverage boundary tests, registered in `release-files.txt`.
- Fixes a fuzz-discovered regex-consumption bypass in `planning/credential_hygiene.go` (`containsBearerCredential` and `containsBasicCredential`) where overlapping scheme prefixes such as `"Bearer Bearer <token>"` or `"Basic Basic <base64>"` could evade detection.

Calculation impact: None (0-cent replay impact across all financial calculations; changes are limited to credential-hygiene string validation and offline Go fuzz tests).
