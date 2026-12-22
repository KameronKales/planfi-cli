---
"planfi-cli": minor
---

Export offline Go adapter conformance helpers in `planning/adapter_conformance.go` (strictly zero `testing` and zero `net/http` imports) and add the `offlineTransport` adapter contract test suite in `cmd/planfi/adapter_contract_test.go` (`#957`, child slice of `#928`):
- `planning.ValidateNormalizedBatchOffline(source DataSource, batch IngestNormalizedBatchRequest) (AdapterValidationReport, error)`: pure, zero-DB dry-run payload, binding/domain authority, duplicate-key, exact-cent payroll conservation, and secret/credential-hygiene validator returning structured sanitized reports with zero secret token echo.
- `planning.VerifyAdapterContract(ctx context.Context, newStore func() household.Store, fixture AdapterContractFixture) (AdapterContractReport, error)`: deterministic 8-check offline conformance harness against isolated store factories exercising idempotency replay, overlapping window coalescing, out-of-order observations, pending-to-posted promotion & hold expiry, stale-vs-no-activity freshness cutoff, multi-source single-account precedence, secret/credential rejection, and fail-closed atomic conflict rollback.
- `cmd/planfi/adapter_contract_test.go`: proves a synthetic external Go adapter importing only public `planning` and `household`/`household/memory` packages passes `VerifyAdapterContract` with zero HTTP attempts via `offlineTransport` on `http.DefaultTransport` and deterministically catches malformed/secret-bearing payloads.

Calculation impact: None. This slice exports additive Go adapter conformance helpers and offline contract tests without modifying existing financial formulas, tax/RMD rules, storage schema, or CLI operations.
