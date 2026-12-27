---
"planfi-cli": minor
---

Add deterministic Go SDK codegen (`planfi ops go [-package NAME] NAME | -all | -domain DOMAIN`), the pure-stdlib zero-CGO Go wire client package (`sdk/go`, `package planfisdk`, `github.com/KameronKales/planfi-cli/sdk/go`) with `CLITransport`, `HTTPTransport`, exact-cent `USD`/`Observation[T]`/`ShareQuantity`/`ForecastInput` wire types and generated typed methods for all registered operations, the normative `planfi.http-ops/v1` HTTP Operations Gateway Contract in `docs/operations.md`, and the embedded offline guide `planfi guide operation-go` (`docs/operation-go.md`).

Calculation impact: None. `planfi ops go`, `sdk/go`, and `planfi.http-ops/v1` are strictly unprivileged wire-contract codegen, transport, and documentation layers; no financial calculations, storage schemas, or existing `apiVersion: 1` wire formats change.
