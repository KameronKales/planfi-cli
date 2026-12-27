# ADR-0002: Generated Zero-Dependency Typed Go SDK Client (`sdk/go`) and HTTP Operations Gateway Contract

- **ADR-ID:** `ADR-0002`
- **Status:** `Proposed`
- **Date:** `2026-12-23`
- **Related Issues:** `#1039`
- **Affected Domains:** `cli, sdk, docs`
- **Supersedes:** `None`
- **Superseded By:** `None`
- **Invariants:** `INV-0002-01, INV-0002-02, INV-0002-03, INV-0002-04, INV-0002-05, INV-0002-06, INV-0002-07, INV-0002-08`

## 1. Context & Decision

At `e508239` (204 registered typed operations across 16 domains), PlanFi publishes Draft 2020-12 JSON Schemas (`cli/ops_schema.go`), TypeScript codegen (`cli/ops_typescript.go`, `sdk/typescript/`), and Python codegen (`cli/ops_python.go`, `sdk/python/`). Go consumers calling PlanFi in-process can import `github.com/KameronKales/planfi-cli/planning`, which transitively links `internal/storage`, `modernc.org/sqlite`, `modernc.org/libc`, `github.com/lib/pq`, and `golang.org/x/crypto`. Go services that call PlanFi over an HTTP gateway or local CLI subprocess currently hand-author `map[string]any` payloads, causing runtime schema drift (for example, `save-document-ref` wrapper shape, opaque string `revision` tokens, and `USD`/`Observation[T]` envelopes). Meanwhile, no HTTP operations gateway wire contract is documented in this repository.

**Decision:**
1. Add a pure-Go-stdlib wire client package at `github.com/KameronKales/planfi-cli/sdk/go` (`package planfisdk`) inside the root Go module, exporting `Transport`, `MetadataTransport`, `HTTPTransport`, `CLITransport`, `Client`, `APIError`, `DecodeEnvelope`, and canonical exact-cent/completeness wire types (`USD`, `CurrencyAmount`, `UnitPrice`, `ShareQuantity`, `Observation[T]`, `Balance`, `CurrencyValue`, `EnvelopeStatus`, `VersionedEnvelope[T]`, `Revision`, `ForecastInput`, `LifestyleGoal`).
2. Add `cli/ops_go.go` (`planfi ops go NAME | -all | -domain DOMAIN [-package NAME]`) generating `sdk/go/ops_gen.go` deterministically from `cli/ops_schema.go`'s `operationDefinitions` `reflect.Type` graph, with explicit shared-type emission, deterministic `upperFirst(t.Name())` export naming for `cli`-private wrappers, fail-closed collision checks, and 100%-operations Draft 2020-12 schema round-trip verification in CI.
3. Publish the normative, policy-free **PlanFi HTTP Operations Gateway Contract (`planfi.http-ops/v1`)** in `docs/operations.md` (`POST <baseURL>/v1/ops/<op>`, `apiVersion: 1` envelope parity, fail-closed HTTP-status reconciliation, and generic `HTTPTransport.ModifyRequest(ctx, req, body)` hook with zero baked-in tenancy or authentication headers).
4. Pin two Go SDK public-contract choices against TS/Python parity: parameterless `Client` methods iff an operation's registered input is empty `struct{}` (sending `{}` on the wire), and `ForecastInput{Plan Plan; Months *int}` dual-form JSON marshaling/unmarshaling matching `cli/ops_schema.go`'s `oneOf[Plan, {"plan":Plan,"months":N}]`.

## 2. Alternatives Considered (Including No Change)

| Option | Summary | Pros | Cons / Risks | Verdict |
| --- | --- | --- | --- | --- |
| **Option A: No Change** | Keep `planning` for in-process Go callers and require HTTP/subprocess Go callers to hand-author `map[string]any` payloads or import `planning`. | Zero codegen or new package maintenance cost. | Importing `planning` pulls SQLite/Postgres/crypto into lightweight containers; `map[string]any` causes recurring wire-schema drift across 204+ ops; HTTP gateway wire behavior stays undocumented. | Reject |
| **Option B: Extend Existing Primitive (Selected)** | Extend `cli/ops_schema.go` with `cli/ops_go.go` (`planfi ops go`) mirroring `ops_typescript.go`/`ops_python.go`, ship pure-stdlib `sdk/go` (`package planfisdk`) in the root Go module, and document `planfi.http-ops/v1` in `docs/operations.md`. | Single authoritative `operationDefinitions` registry; canonical shared struct reuse (`DocumentRef`, `Plan`, `ChangeProposal`); single module/release tag (`vX.Y.Z`) and `go test ./...`; empirically verified Go 1.26.5 module-graph pruning keeps consumer `go.mod`/`go.sum`, `go list -deps`, and offline builds free of SQLite/pq/CGO. | `go list -m all` in a consumer still lists root `planfi-cli` direct requires (even though never downloaded or compiled); requires 100%-op Draft 2020-12 round-trip CI gate to prove reflect-driven codegen matches published schemas. | Accept |
| **Option C: Nested `sdk/go/go.mod` Submodule** | Place an independent `go.mod` inside `sdk/go/` with zero `require` directives. | Even `go list -m all` in a consumer shows zero external module edges. | Root `go test ./...` and `go vet ./...` skip nested modules; `release.yml`, Changesets, and `scripts/package-release.py` require synchronized `sdk/go/vX.Y.Z` Git tags and multi-module `go.work` coordination; no binary or `go.mod`/`go.sum` advantage over Option B under Go 1.17+ pruning. | Reject |
| **Option D: Pure Flattened JSON-Schema-Only Anonymous Struct Codegen** | Generate Go structs exclusively from flattened `describeOperation(name, false)` JSON Schema trees without walking `reflect.Type` identities. | Derives directly from JSON Schema without a reflection walker. | Flattened schemas erase canonical struct identities (`DocumentRef`, `AssetRef`, `ChangeProposal`), emitting duplicate anonymous/per-op types (`SaveDocumentRefResultPayload` vs `GetDocumentRefResultPayload`), breaking cross-op ergonomics and bloating `ops_gen.go` by ~5-10x. | Reject |

## 3. Reuse & Canonical Ownership Analysis

Per `docs/architecture-map.md`:
- **`cli/ops_schema.go`** remains the sole authoritative operation registry (`operationDefinitions`, `operationDomains`, `describeOperation`). `cli/ops_go.go` reads this registry without duplicating operation metadata or business rules, parallel to `cli/ops_typescript.go` and `cli/ops_python.go`.
- **`sdk/go` (`package planfisdk`)** is a strictly unprivileged wire transport and serialization layer: zero financial calculations, zero tax/RMD/rounding logic, zero storage adapters, and zero imports of `planning`, `household`, or `internal/*`.
- **Envelope v1 & Draft 2020-12 Schemas** are reused unchanged. `cli/ops_schema_test.go`'s `TestOperationContracts` suites (which already visit 100% of registered ops) are reused to validate every generated `sdk/go` request and result struct against Draft 2020-12 schemas.
- **Forbidden Couplings Enforced:** `cli/` adds no financial math; `internal/*` never imports `cli/` or `sdk/go`; `sdk/go` never imports `planning`, `household`, `internal/*`, `C` (CGO), or any non-stdlib module.

## 4. Downstream Use Cases

This design composes cleanly across three materially different Go caller topologies without baking host policy into the SDK:
1. **Containerized HTTP Gateway Orchestrator (`cfo-orchestrator`, `planfi-adapters`):** Instantiates `NewClient(&HTTPTransport{BaseURL: gwURL, ModifyRequest: hostSigner})` with `CGO_ENABLED=0`, attaching HMAC/Bearer auth and host-specific tenant headers inside `ModifyRequest` while using typed methods (`SaveDocumentRef`, `StageChangeProposal`, `IngestNormalizedBatch`, `MonthlyCloseStatus`).
2. **Offline CLI / MCP Automation Caller:** Instantiates `NewClient(&CLITransport{Binary: "planfi", DB: path})` with zero network calls, invoking typed operations and CLI discovery methods (`Version`, `Catalog`, `Schema`, `Sample`) identically to `sdk/typescript` and `sdk/python`.
3. **Single-Account Advisor or Time-Bounded Caller:** Passes per-call scoped tokens, expiry headers, or correlation metadata via `ctx` into `HTTPTransport.ModifyRequest(ctx, req, body)` (or implements a custom 1-method `Transport`) without needing hardcoded tenant fields or per-tenant client pools.

## 5. Compatibility & Migration Impact

- **`apiVersion: 1` & Draft 2020-12 `ops schema`:** 100% unchanged and backward compatible.
- **Go `planning` package, `sdk/typescript`, `sdk/python`, SQLite/PostgreSQL storage, and receipts:** 100% unchanged; zero migrations (`internal/storage/NNN.sql` untouched).
- **Consumer Module-Graph Pruning (Empirically Verified on Go 1.26.5):** Verified in an isolated consumer module importing `github.com/KameronKales/planfi-cli/sdk/go` with `CGO_ENABLED=0 GOPROXY=off` and empty `GOMODCACHE`: `go mod tidy` writes only `require github.com/KameronKales/planfi-cli`, adds zero SQLite/Postgres/crypto entries to consumer `go.mod` or `go.sum`, downloads zero external modules, compiles offline cleanly, and `go list -deps` reports only stdlib + `sdk/go` + consumer. Note: `go list -m all` still displays `planfi-cli`'s direct module-graph edges because Go lazy loading reads direct `go.mod` files of direct requirements.
- **Semver Surface of `sdk/go`:** `Transport`, `MetadataTransport`, `HTTPTransport`, `CLITransport`, `Client`, `APIError`, `DecodeEnvelope`, canonical wire types in `sdk/go/types.go`, parameterless signatures for `struct{}` ops, and `ForecastInput` dual-form JSON rules form the public Go SDK surface. Adding a request parameter to a previously `struct{}`-input op is a breaking Go method signature change and requires either a new operation name or a major SDK version bump.
- **Cross-Platform:** Generated files use `go/format.Source`, UTF-8 without BOM, LF (`\n`) endings, and `filepath.Join` in tests across Linux, macOS, and Windows.
- **Rollback:** Strictly additive; reverting removes `cli/ops_go.go`, `sdk/go/`, and `docs/operation-go.md` with zero impact on existing household stores or callers.

## 6. Security & Trust Boundaries

Mapped against `docs/architecture-map.md`:
- **Unprivileged Client Transport (Trust Boundary 1 & 4):** `sdk/go` is never an authentication provider, authorization engine, or household/tenant isolation boundary. Any external HTTP gateway implementing `planfi.http-ops/v1` owns TLS, caller authentication, signature verification, household isolation, and write authorization. `planfi-cli` ships no HTTP server.
- **Policy-Free Mechanism:** `HTTPTransport` contains zero hardcoded auth or tenancy headers; `ModifyRequest(ctx, req, body)` executes caller-supplied policy and aborts before network I/O on error. `APIError.Message` never echoes request headers (`Authorization`, signatures, or tenant headers).
- **Input & Resource Bounds:** Both `HTTPTransport` and `CLITransport` validate `<op>` strictly against `^[a-z0-9][a-z0-9-]*$` before I/O (blocking HTTP path traversal `../`, query injection, and CLI flag injection `--...`), validate `BaseURL` scheme (`http`/`https`), bound default HTTP client timeout (`30s` when `Client == nil`), honor `ctx` cancellation/deadlines, cap response/stdout bytes (`MaxResponseBytes` / `MaxOutputBytes`, default `64 MiB`), and fail closed on non-2xx + `ok:true`, `apiVersion != 1`, malformed JSON, or oversized bodies.
- **MCP / Storage / Backup Boundaries (Trust Boundaries 2, 3, 5):** Unmodified; `sdk/go` touches neither `planfi mcp` write fences nor `household.Store` / `PLFIENC`.

## 7. Explicit Invariants

These are proposed obligations for independent review; enforcement transitions from `review` to `test`/`schema` as Slices 1–3 land.

| ID | Statement | Enforcement | Verification |
| --- | --- | --- | --- |
| `INV-0002-01` | `sdk/go/ops_gen.go` is deterministically generated solely from `cli/ops_schema.go`'s `operationDefinitions` and matches fresh `planfi ops go -all` output byte-for-byte with LF endings and `go/format` formatting. | `review` (target: `test`) | `go test ./cli -run '^TestGoSDKUpToDate$' -count=1` |
| `INV-0002-02` | `./sdk/go` imports Go stdlib packages only (zero CGO, zero external modules, zero `planning`/`household`/`internal/*` imports), and an external consumer module importing `github.com/KameronKales/planfi-cli/sdk/go` builds offline with `CGO_ENABLED=0 GOPROXY=off` and empty `GOMODCACHE` without adding SQLite/Postgres/crypto to consumer `go.mod`/`go.sum`. | `review` (target: `test`) | `go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./sdk/go && CGO_ENABLED=0 go test ./sdk/go -run '^TestGoSDK(StdlibOnlyImports|ConsumerOfflineBuild)$' -count=1` |
| `INV-0002-03` | 100% of registered operations round-trip their sample request and live `TestOperationContracts` result through generated `sdk/go` types with zero unmapped fields and pass authoritative Draft 2020-12 `requestSchema` and `resultSchema` validation. | `review` (target: `schema`) | `go test ./cli -run '^TestGoSDKAllOperationsSchemaRoundTrip$' -count=1` |
| `INV-0002-04` | `sdk/go` performs zero financial calculations, preserves exact decimal string `USD`/`CurrencyAmount`/`UnitPrice` (never silently rounding sub-cent inputs), preserves exact 6-decimal `ShareQuantity` without `float64`, and preserves `Observation[T]`/`CurrencyValue` `unknown` vs. known-zero states. | `review` (target: `test`) | `CGO_ENABLED=0 go test ./sdk/go -run '^TestGoSDKFinancialBoundaries$' -count=1` |
| `INV-0002-05` | `HTTPTransport` implements `planfi.http-ops/v1` with zero hardcoded tenant/auth fields (all custom headers via `ModifyRequest`), validates `<op>` against `^[a-z0-9][a-z0-9-]*$` before I/O, enforces `MaxResponseBytes`, never leaks request headers in `APIError`, and fails closed on non-2xx + `ok:true`, `apiVersion != 1`, or non-JSON responses. | `review` (target: `test`) | `CGO_ENABLED=0 go test ./sdk/go -run '^TestHTTPTransportContract$' -count=1` |
| `INV-0002-06` | Empty `struct{}`-input operations emit parameterless `Client` methods transmitting `{}` on the wire, and `ForecastInput` marshals bare `Plan` when `Months == nil` and `{"plan":Plan,"months":N}` when `Months != nil` while unmarshaling both wire forms identically to `cli/ops_schema.go`. | `review` (target: `test`) | `CGO_ENABLED=0 go test ./sdk/go -run '^TestGoSDKSpecialContracts$' -count=1` |
| `INV-0002-07` | Shared `planning.*` types emit once under canonical names, `cli`-private structs emit deterministically under `upperFirst(t.Name())`, and any identifier collision, duplicate method prefix, or unsupported generic instantiation fails codegen explicitly. | `review` (target: `test`) | `go test ./cli -run '^TestOperationGoNamingAndCollisions$' -count=1` |
| `INV-0002-08` | `CLITransport` and `planfi ops go` execute 100% offline with zero network calls, reject CLI flag/path injection in operation names, enforce `Timeout`/`ctx` cancellation and `MaxOutputBytes`, and never assert authentication or write authorization. | `review` (target: `test`) | `CGO_ENABLED=0 go test ./sdk/go -run '^TestCLITransportContract$' -count=1` |

## 8. Rejected Alternatives

- **Option A (No Change):** Rejected because `planning` transitively couples lightweight Go services to SQLite/Postgres/crypto, while hand-written `map[string]any` payloads have already caused wire-shape drift on wrapper operations like `save-document-ref`.
- **Option C (Nested `sdk/go/go.mod`):** Rejected because Go 1.26.5 empirical testing confirmed root-module Option B already keeps consumer `go.mod`, `go.sum`, `GOMODCACHE` downloads, and compiled binaries 100% free of SQLite/Postgres/CGO without fracturing `go test ./...`, Changesets, or `release.yml` tagging.
- **Option D (Flattened JSON-Schema-Only Codegen):** Rejected because erasing shared canonical struct names (`DocumentRef`, `Plan`, `ChangeProposal`) breaks passing read outputs into write requests and multiplies generated source size without improving wire safety over reflect-driven codegen backed by 100%-operations Draft 2020-12 round-trip verification (`INV-0002-03`).

## 9. Reconsideration Triggers

Reopen and supersede this ADR if any of the following observable conditions occur:
1. A downstream consumer's mandatory SBOM/SCA policy rejects `go list -m all` direct module-graph edges (requiring extraction of `sdk/go/go.mod` as an independent Go module).
2. A previously `struct{}`-input operation requires optional request parameters (requiring either a new op name, an options-struct policy, or a `v2` SDK breaking contract decision).
3. `planfi.http-ops/v1` requires streaming responses, batching, or standardized authentication/idempotency headers across Go, TypeScript, and Python SDKs.
4. `cli/ops_schema.go` introduces custom `oneOf`/polymorphic wire types beyond `ForecastInput`, `Observation[T]`, `CurrencyValue`, and `LifestyleGoal` that cannot be represented cleanly by the `reflect.Type` substitution table.
