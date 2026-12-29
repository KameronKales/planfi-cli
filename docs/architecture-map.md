# PlanFi Domain Map and Trust Boundaries

Run `planfi guide architecture-map` (or `planfi --json guide architecture-map`) to read this guide offline from any installed binary. Pair this reference with the [Product North Star](mission.md) (`planfi guide mission`), [Agent-First Architectural Principles](architecture-principles.md) (`planfi guide architecture-principles`), and the Git-tracked [ADR Registry](adr/README.md) (`docs/adr/README.md`, distributed in source and binary release archives) when designing changes or integrating PlanFi into another application.

## 1. Package Layering & Dependency Direction

PlanFi enforces a strict, one-way dependency hierarchy so the CLI, MCP server, Go library callers, and generated SDKs execute the same canonical engine logic offline:

```text
Transport & Entry
  cmd/planfi · cli/ · internal/cli · internal/mcp
        │
        ▼
Public Engine Facade
  planning/
        │
        ▼
Internal Domain Engines
  root (planfi-cli forecast engine) · internal/budget · internal/invest
  internal/retirement · internal/specialist · internal/statetax · internal/rental
  internal/projection · internal/marketdata · internal/planwire
  internal/validation · internal/contractjson · internal/jsmath
        │
        ▼
Persistence & Provider Contracts
  household/ · household/{memory,postgres,storetest}
  internal/storage · quotes/
```

**Isolated non-runtime tooling:** `cmd/factory-control` and `internal/factorycontrol` stay strictly outside `cmd/planfi`'s runtime dependency graph (verified across all release targets by `scripts/package-release.py --check-sources` per [Releases](releases.md)).

### Explicit Forbidden Couplings

- **`cli/` never implements financial math:** Command handlers and `cli/ops_*.go` dispatchers decode typed requests, invoke `planning/`, and encode results—never re-implementing tax rules, balances, or projection math.
- **`internal/*` never imports `cli/`:** Domain and storage packages must remain usable from Go library callers (`planning/`) without CLI transport dependencies.
- **`household.Store` adapters never embed financial rules:** Storage adapters (`household/memory`, `household/postgres`, `internal/storage`) preserve keys, bytes, and transactional atomicity; the engine owns record schemas, validation, and accounting.
- **`planning/` never depends on mandatory cloud auth or network:** Core forecasts, household queries, schema inspection, and replayable receipts must execute deterministically offline.

## 2. Canonical Domain Ownership Map

Every registered `ops` domain (16 domains, 205 typed operations) and core non-`ops` subsystem has a single canonical package owner. Check this table before proposing a new domain, operation, or storage collection.

### Registered `ops` Domains

| Domain | Canonical Owning Package(s) | CLI Handler File(s) | Storage / Contract Notes |
| --- | --- | --- | --- |
| `bank` | `planning/`, `internal/budget/` | `cli/ops_bank.go`, `cli/ops_bank_transfer_pair.go`, `cli/ops_merchant_rules.go` | Statement imports, postings, corrections, reconciliations, merchant rules, and owned transfer pairing via `household.Store` |
| `brokerage` | `planning/`, `internal/invest/`, `internal/specialist/` | `cli/ops_brokerage.go`, `cli/ops_other_assets.go` | Investment accounts, lots, trades, dividends/splits, TLH, equity grants, HSA receipts, performance, and private/other assets |
| `budget` | `planning/`, `internal/budget/` | `cli/ops_budget.go`, `cli/ops_card_statements.go`, `cli/ops_recurring_charges.go`, `cli/ops_sinking_funds.go`, `cli/ops_sweep_review.go` | Monthly cash schedules, bills, overrides, card statements, recurring-charge detection, sinking funds, and investable surplus |
| `close` | `planning/` | `cli/ops_close.go` | Monthly close checklists, net-worth bridges, and aggregated household/statutory deadlines |
| `currency` | `planning/`, `internal/budget/` | `cli/ops_currency.go` | Reporting currency, dated FX rates, native-currency budget records, and multi-currency completeness (`CurrencyValue`) |
| `documents` | `planning/` | `cli/ops_documents.go` | Document references, advisor contacts, provenance checks, and scoped household audit log (metadata only, never binary blobs) |
| `envelopes` | `planning/`, `internal/budget/` | `cli/ops_envelopes.go`, `cli/ops_envelope_funding.go` | Category spending plans, dated envelope targets, funding previews/applications, and category fund moves |
| `forecast` | root (`planfi-cli`), `planning/`, `internal/projection/`, `internal/retirement/`, `internal/specialist/`, `internal/statetax/`, `internal/rental/`, `internal/planwire/` | `cli/ops_forecast.go`, `cli/ops_charitable.go`, `cli/ops_paycheck_pace.go`, `cli/ops_pension.go` | Stateless and receipt-replayable forecasts, historical backtests, seeded spending paths, and tax/retirement/529/HSA/SS/pension comparisons |
| `governance` | `planning/`, `internal/storage/` | `cli/ops_governance.go` | Staged change proposals (staging-only collections), diff previews, commits/rejections, decision records, exception states, and execution checks |
| `loans` | `planning/`, `internal/budget/`, `internal/specialist/` | `cli/ops_loans.go`, `cli/ops_property_summary.go` | Lender loans, escrow disbursements, debt payoff/vs-invest/refinance comparisons, real estate properties, property summaries, and reimbursements |
| `mandate` | `planning/` | `cli/ops_mandate.go` | Versioned household investment/liquidity mandates and deterministic mandate evaluation |
| `ownership` | `planning/` | `cli/ops_ownership.go` | Household entities, estate instruments, ownership edges, and titling/beneficiary ownership audits |
| `quotes` | `planning/`, `quotes/`, `internal/marketdata/` | `cli/ops_quotes.go` | Dated USD security quote observations saved for offline forecast and review replay |
| `risk` | `planning/` | `cli/ops_risk.go` | Insurance policies (property, liability, life, umbrella) and household coverage/risk assessments |
| `scenarios` | `planning/`, `internal/invest/` | `cli/ops_scenarios.go` | Saved Invest scenarios, forks, diffs, budget-cash links, dated reviews, opportunity briefs, household state, and store verification |
| `sources` | `planning/` | `cli/ops_sources.go` | Normalized external data-source registry, sync-coverage tracking, coverage assessment, and batch ingestion |

### Core Non-`ops` Subsystems

| Domain | Canonical Owning Package(s) | CLI Handler File(s) | Storage / Contract Notes |
| --- | --- | --- | --- |
| Persistence & Backups | `household/`, `household/{memory,postgres,storetest}`, `internal/storage/` | `cli/run.go` (`data` subcommands) | Transactional `household.Store` v1 contract, SQLite migrations (`internal/storage/001.sql`–`023.sql`), `HouseholdSnapshot/v1`, and `PLFIENC` encrypted backups |
| Offline Docs & Guides | `docs/` | `cli/guide.go` | Embeds top-level `docs/*.md` and `docs/walkthroughs/*.md` via `//go:embed`; `docs/adr/*.md` is intentionally non-embedded |
| Market Data Providers | `quotes/`, `internal/marketdata/` | `cli/run.go`, `cli/exchange_rates.go` | Interchangeable `quotes.Provider` adapters and bundled historical/rental reference datasets for offline replay |
| Factory Control Plane | `cmd/factory-control/`, `internal/factorycontrol/` | None (standalone dev CLI) | Repo-local deterministic validators (`validate-decomposition`, `validate-completeness`, `brief`, `drill`); never linked into `cmd/planfi` |

## 3. Consolidated Trust Boundaries (PlanFi Enforces vs. Host/Operator Owns)

PlanFi is a local-first planning engine, not a hosted identity provider or multi-tenant authorization service. Downstream applications, MCP hosts, and operators must respect five code-verified trust boundaries:

| Trust Boundary | Code Reference | What PlanFi Enforces | What the Host / Operator Owns |
| --- | --- | --- | --- |
| **1. Read-Only Output Redaction (`ViewScope`) vs. Auth/AuthZ** | `planning/view_scope.go` | Enforces deterministic, fail-closed read-only redaction projections; embeds `ViewScopeAuthorizationBoundaryNotice` (`"ViewScope is a deterministic read-only output redaction projection, not caller authentication, household isolation, or write authorization."`) in `ScopeProjectionMeta`; enforces the zero-existence-oracle invariant (static, database-independent `policyOmittedDomains`, never emitting per-record redacted counts, placeholder ID stubs, or unscoped raw digests); rejects `viewScope` on write operations. | Caller authentication, actor identity verification, per-household database isolation, binding an authenticated caller's role to a requested `ViewScope`, and all write authorization decisions. |
| **2. MCP Stdio Server (`planfi mcp`)** | `cli/mcp.go`, `internal/mcp/` | Defaults to read-only mode (`mode=ro` for SQLite reads) governed by one fail-closed `evaluateMCPAccessPolicy` seam: rejects canonical write operations and mutating `action-dependent` calls (non-`status` `use-budget-cash`, non-`dryRun` or non-boolean `ingest-normalized-batch`) unless `--allow-writes` is explicitly passed; permits read-only `action-dependent` calls (`use-budget-cash` `status`, strict boolean `ingest-normalized-batch` `dryRun: true`) via `mode=ro` and `stage-change-proposal` strictly through the proposal-staging fence (mutating only staging collections with zero canonical table writes); reserves stdout exclusively for newline-delimited JSON-RPC 2.0 frames. | OS process isolation, stdio transport security, deciding whether to grant `--allow-writes`, and human/application review before committing staged proposals. |
| **3. Local Persistence & Encrypted Backups** | `household/store.go`, `internal/storage/`, [Storage and backups](storage.md) | Transactional all-or-nothing `View`/`Update` execution with rollback on error/panic; key and scan NUL-byte validation (`ValidateKey`/`ValidateScan`); ordered transactional SQLite migrations (`internal/storage/001.sql`–`023.sql`); `HouseholdSnapshot/v1` SHA-256 verification and 64 MiB import cap; `PLFIENC` v1 streaming authenticated encrypted backups (Argon2id + chunked AES-256-GCM with bounded KDF/chunk limits, non-argv passphrase channels, key zeroing, and private `0700`/`0600` staging). | OS filesystem permissions, disk encryption, PostgreSQL network TLS and role/grant isolation, separating households into isolated stores/tenants, and offline backup passphrase custody (no recovery backdoor exists). |
| **4. External Inputs, Feeds & Offline Determinism** | `internal/contractjson/`, `internal/validation/`, `quotes/`, [Data sources](data-sources.md) | Strict Draft 2020-12 JSON Schema validation with RFC 6901 `error.pointer` diagnostics (`contractjson.At`); unknown-field rejection on strict objects; bounded statement/feed parsers; exact-cent integer money (`planning.USD`, `planning.CurrencyAmount`); explicit `Observation[T]` unknown vs. known-zero completeness; deterministic offline forecast/review replay from saved observations. | Treating imported CSV/OFX/XML statements, JSON requests, and external quote HTTP feeds as untrusted inputs; securing vendor API keys outside PlanFi repositories and receipts. |
| **5. Public Repo & Factory Control Plane** | `AGENTS.md`, `internal/factorycontrol/` | Ignores untrusted actors and fork PRs for `## Human decision` parsing, JSON control markers, contention locks, and PR approvals (`TestPublicRepoUntrustedActorsAndForkPRsIgnored`); blocks private IP/hostname/credential/home-path leakage in `AGENTS.md` files (`TestNestedAgentsContextBudgetAndPrivacy`); holds irreversible actions behind explicit `needs-human` approval gates. | Live controller scheduling, concurrency limits, secrets, and cluster execution in the separate controller repository (`KameronKales/home-assistant-k3s/factory`). |

## 4. System Boundaries

PlanFi operates across clear repository and integration boundaries (canonical summary in `AGENTS.md`):

| Public surface | Role & integration boundary |
| --- | --- |
| `KameronKales/planfi-cli` (this repo) | Go planning engine, standalone CLI binary, typed `ops` JSON Schemas, generated SDKs, offline embedded guides, and Git-tracked ADRs (`docs/adr/`). |
| `holdequity/planfi-app` | Companion website, interactive calculators, and reader-facing walkthroughs (updated via linked PRs or follow-up issues when public CLI behavior changes). |
| `KameronKales/homebrew-tap` | Automated Homebrew formula updated by `release.yml` from published `SHA256SUMS`. |
| Downstream consumers | Applications, MCP hosts, and self-hosted deployments integrate exclusively through `planfi --json ops catalog`, `planfi --json ops schema`, `planfi mcp`, or the public `planning` Go package—never assuming private deployment topology or real household files exist in this repository. |
