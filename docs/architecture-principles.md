# Agent-First Architectural Principles

PlanFi is designed so both households and autonomous agents can discover, compose, and verify local-first financial workflows without relying on hardcoded presets, cloud services, or out-of-band prose.

Run `planfi guide architecture-principles` (or `planfi --json guide architecture-principles`) to read this guide offline from any installed binary. Pair this guide with the [Product North Star](mission.md) (`planfi guide mission`) when evaluating new capabilities, research briefs, and product specifications.

## Preemptive Invariant: Financial Correctness & Data Safety

**Financial correctness and data safety always preempt architectural convenience.**

Exact-cent integer arithmetic (`planning.USD`, `planning.CurrencyAmount`), explicit completeness semantics (`Observation[T]` distinguishing a verified zero from unknown or missing inputs), versioned statutory tax and RMD authority, independent numerical derivations, and transactional storage durability (`household.Store`) take strict precedence over abstraction brevity, API minimalism, or aesthetic simplicity.

- **Completeness boundary**: Architectural simplicity, composability, or local-first caching must **never** collapse `Observation[T]` into bare numbers or silently substitute `$0.00` for missing FX rates, quote observations, or account balances. For example, in the GBP reporting walkthrough in [App integration](integration.md), an empty household reports `netWorth.status = "unknown"` (`knownNetWorth = "0.00"`), an observed `£0.00` opening balance reports `netWorth.status = "known"` (`"0.00"`), and `£12.50` plus `€20.00` without an EUR/GBP rate stays `"unknown"` (`knownNetWorth = "12.50"`, `missingAccountCount = 1`) until the EUR/GBP rate is recorded.
- **No unverified approximations**: Refactoring or unifying primitives must preserve cent-exact outputs and pass the decision conformance suite and negative-control gate unchanged unless accompanied by an independent model audit and explicit versioned calculation notes.

## The Eight Architectural Principles

### 1. Agent Discoverability

Capabilities must be self-describing offline through machine-readable contracts so an agent or downstream integrator can inspect, validate, and invoke them from the installed binary alone.

- **Normative rule**: Expose typed operations through `planfi --json ops catalog`, Draft 2020-12 request/result schemas through `planfi --json ops schema` (including `-compact` URN references), runnable synthetic requests through `planfi ops sample`, offline documentation through `planfi --json guide`, and structured validation errors with RFC 6901 `error.pointer` (`contractjson.At`).
- **Positive example**: `cli/ops.go` and [App integration](integration.md) provide offline discovery (`planfi --json ops catalog -domain ... -access ... -search ... -exclude-deprecated`, `planfi --json ops schema -compact -example`, `planfi ops sample`, and `planfi --json guide -search`), verified end to end in `cli/guide_test.go`.
- **Counterexample**: Adding a capability only behind interactive TTY prompts, undocumented CLI flags, or prose-only error strings without typed JSON Schemas or RFC 6901 `error.pointer` diagnostics.

### 2. Composability

Prefer small, orthogonal, generalizable primitives that downstream applications and agents can combine over hardcoded presets or single-use competitor-UI clones.

- **Normative rule**: Design operations and data models so multiple workflows compose from the same canonical household records rather than shipping bespoke endpoints tied to one screen, advisor persona, or competitor UI layout.
- **Positive example**: Composing `save-entry`, `budget-month`, `use-budget-cash`, and `forecast` (or transactional `household.Store` scans) lets budgeting, monthly review, cash-bridge, and retirement workflows share one canonical dataset.
- **Counterexample (`#779` -> `#1030`)**: Issue `#779` (C8) shipped six fixed `ViewScope` role presets (`full|spouse|cpa|estate_attorney|insurance_broker|executor` in `planning/view_scope.go`) tailored to specific advisor packets. That immediately motivated `#1030` to research a generalizable composable visibility primitive because downstream applications and agents need custom resource, field, relationship, and time-bound rules without multiplying hardcoded roles or duplicating redaction logic.

### 3. Canonical Ownership

Each household domain and financial calculation has exactly one canonical owning package; transport and presentation layers never re-implement business rules or duplicate schemas.

- **Normative rule**: Keep financial calculations, validation rules, and domain invariants in `planning` and owning `internal/*` packages. Keep `cli/`, MCP adapters, offline HTML renderers, and generated TypeScript/Python SDKs as thin transport or presentation layers that delegate directly to the canonical engine.
- **Positive example**: `cli/ops_*.go` handlers decode typed JSON requests and delegate straight to `planning` methods (see `AGENTS.md`), and `docs/guides.go` embeds Markdown via `//go:embed *.md walkthroughs/*.md` so Go callers, plain CLI `planfi guide`, and `planfi --json guide` share one canonical source.
- **Counterexample**: Re-computing tax brackets, net-worth rollups, or redaction filters inside `cli/` command handlers, offline HTML templates, or downstream SDK wrappers.

### 4. Policy / Mechanism Separation

Separate reusable execution, storage, or projection mechanisms from household-specific, role-specific, or application-specific policy decisions.

- **Normative rule**: Keep policy inputs explicit, versioned, and inspectable data rather than baking role matrices or household preferences into core engine control flow.
- **Positive example**: Separating a deterministic projection and filtering mechanism from explicit visibility policy inputs (`#1030`), or separating versioned statutory tax tables (`internal/specialist`) from household elections supplied in the request or stored plan.
- **Counterexample (`#779` / `#1030`)**: Hardcoding per-advisor policy matrices across domain helpers (`ScopeAllows*` switch statements in `planning/view_scope.go`) so adding a new advisor workflow, field omission, or tax-year window requires modifying core engine Go code instead of supplying a policy input.

### 5. Trust Boundaries

Explicitly declare and enforce what PlanFi guarantees versus what the embedding host owns, and fail closed by default at every process and transport boundary.

- **Normative rule**: Read-only output projections and redactions are **never** caller authentication, actor identity, tenant/household isolation, or write authorization. An output projection may omit domains or fields per policy, but must never alter financial calculations, fabricate totals, or expose redacted record counts. Process and transport interfaces default to the least-privileged mode.
- **Positive example**: `planning/view_scope.go` embeds `ViewScopeAuthorizationBoundaryNotice` (`"ViewScope is a deterministic read-only output redaction projection, not caller authentication, household isolation, or write authorization."`) and static, database-independent `policyOmittedDomains` (enforcing the zero-existence-oracle invariant). Likewise, `cli/mcp.go` defaults `planfi mcp` to read-only unless `--allow-writes` is explicitly passed while fencing `stage-change-proposal` to staging collections with zero canonical table writes.
- **Counterexample**: Treating a caller-supplied `viewScope` argument as caller identity or authorization, emitting per-record redacted counts or placeholder stubs that leak the existence of hidden assets, or permitting untrusted callers to widen a restricted scope to `full`.

### 6. Extension Points

Expose small, stable, contract-tested interfaces rather than speculative plugin frameworks or untyped hooks.

- **Normative rule**: Grow integration capacity through narrow, versioned Go interfaces and Draft 2020-12 JSON contracts backed by shared conformance tests across adapters.
- **Positive example**: `household.Store` v1 (`household/store.go`: `View`/`Update` transactional key-value contract with `ValidateKey`/`ValidateScan`) shared across memory, SQLite, and PostgreSQL adapters without storage-specific business logic; `quotes.Provider` (`internal/marketdata/providers.go`); and versioned typed `ops` schemas ([Planning operations](operations.md)).
- **Counterexample**: Introducing a generic embedded scripting engine, a premature policy DSL, or database-specific SQL business logic that bypasses `household.Store` semantics.

### 7. Simplicity

Favor reusing or deleting code, bounding public surface area, and shipping the smallest independently verifiable vertical slice over speculative abstraction or premature generalization.

- **Normative rule**: During discovery and specification, always evaluate "no change" and "extend an existing primitive" before proposing net-new operations, storage collections, or domain languages.
- **Positive example**: Reusing `docs/guides.go`'s existing `//go:embed *.md walkthroughs/*.md` mechanism to ship new offline guides instead of building a parallel guide registry; reusing existing `planning` CRUD and projection primitives instead of one-off workflow endpoints.
- **Counterexample**: Creating a custom policy DSL or net-new top-level domain before at least three concrete downstream use cases prove existing primitives cannot compose cleanly.

### 8. Local-First Guarantees

Every core workflow must run deterministically offline from a single local binary and local database with zero mandatory cloud services, SaaS accounts, or hosted identity dependencies.

- **Normative rule**: Keep planning math, guide discovery, schema inspection, storage migrations, encrypted backups, and forecast replay self-contained offline while preserving exact-cent arithmetic, explicit completeness (`known` vs. `unknown`), backward-compatible upgrades, and replayable receipts.
- **Positive example**: Offline sample forecasting (`planfi ops example | planfi --json ops forecast`), offline `planfi guide` and `planfi --json ops schema`, local SQLite/PostgreSQL portability, and authenticated `PLFIENC` local encrypted backups ([Storage and backups](storage.md)).
- **Counterexample**: Requiring remote OAuth or SaaS policy evaluation for local household reads, performing live network fetches during cached forecast replay, or silently falling back to `$0.00` when an offline FX rate or quote observation is absent.

## ADR Conventions Alignment

At `0.1.0-rc.28`, PlanFi does not yet maintain a `docs/adr/` directory or durable Architecture Decision Record (ADR) registry. Establishing the durable ADR registry, ADR template, domain ownership map, trust-boundary map, and principal architect review workflow is tracked in `#1032`. Those conventions will build directly on the eight principles in this guide without duplicating them.
