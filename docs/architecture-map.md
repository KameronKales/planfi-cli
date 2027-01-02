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
  planning/ · planning/continuity
        │
        ▼
Internal Domain Engines
  root (planfi-cli forecast engine) · internal/budget · internal/invest
  internal/retirement · internal/specialist · internal/statetax · internal/rental
  internal/projection · internal/marketdata · internal/planwire
  internal/validation · internal/contractjson · internal/jsmath
  internal/packethtml
        │
        ▼
Persistence & Provider Contracts
  household/ · household/{memory,postgres,storetest}
  internal/storage · quotes/
```

### Explicit Forbidden Couplings

- **`cli/` never implements financial math:** Command handlers and `cli/ops_*.go` dispatchers decode typed requests, invoke `planning/`, and encode results—never re-implementing tax rules, balances, or projection math.
- **`internal/*` never imports `cli/`:** Domain and storage packages must remain usable from Go library callers (`planning/`) without CLI transport dependencies.
- **`household.Store` adapters never embed financial rules:** Storage adapters (`household/memory`, `household/postgres`, `internal/storage`) preserve keys, bytes, and transactional atomicity; the engine owns record schemas, validation, and accounting.
- **`planning/` never depends on mandatory cloud auth or network:** Core forecasts, household queries, schema inspection, and replayable receipts must execute deterministically offline.

## 2. Canonical Domain Ownership Map

Every registered `ops` domain (20 domains; run `planfi --json ops catalog` for the live operation list) and core non-`ops` subsystem has a single canonical package owner. Check this table before proposing a new domain, operation, or storage collection.

### Registered `ops` Domains

| Domain | Canonical Owning Package(s) | CLI Handler File(s) | Storage / Contract Notes |
| --- | --- | --- | --- |
| `bank` | `planning/`, `internal/budget/` | `cli/ops_bank.go`, `cli/ops_bank_transfer_pair.go`, `cli/ops_merchant_rules.go` | Statement imports, postings, corrections, reconciliations, merchant rules, and owned transfer pairing via `household.Store` |
| `brokerage` | `planning/`, `internal/invest/`, `internal/specialist/` | `cli/ops_brokerage.go`, `cli/ops_other_assets.go` | Investment accounts, lots, trades, dividends/splits, TLH, equity grants, HSA receipts, performance, and private/other assets |
| `budget` | `planning/`, `internal/budget/` | `cli/ops_budget.go`, `cli/ops_card_statements.go`, `cli/ops_recurring_charges.go`, `cli/ops_sinking_funds.go`, `cli/ops_sweep_review.go` | Monthly cash schedules, bills, overrides, card statements, recurring-charge detection, sinking funds, and investable surplus |
| `close` | `planning/` | `cli/ops_close.go`, `cli/ops_close_autonomous.go`, `cli/ops_reconciliation.go` | Monthly close checklists, net-worth bridges, deadlines, financial completeness, household reconciliation, singleton `ClosePolicy`, immutable cascading restatements, grounded `MonthlyCloseSummary`, and pull-based `run-autonomous-cycle` ([ADR-0007](adr/0007-standing-authorization-and-autonomous-close.md)) |
| `currency` | `planning/`, `internal/budget/` | `cli/ops_currency.go` | Reporting currency, dated FX rates, native-currency budget records, and multi-currency completeness (`CurrencyValue`) |
| `documents` | `planning/` | `cli/ops_documents.go` | Document references, advisor contacts, provenance checks, and scoped household audit log (`ViewScope` / `VisibilityPolicy/v1`, metadata only, never binary blobs) |
| `envelopes` | `planning/`, `internal/budget/` | `cli/ops_envelopes.go`, `cli/ops_envelope_funding.go` | Category spending plans, dated envelope targets, funding previews/applications, and category fund moves |
| `evidence` | `planning/` | `cli/ops_evidence.go` | Field-level financial evidence references, conflict assessment/resolution, missing-evidence discovery, and document extraction intakes |
| `forecast` | root (`planfi-cli`), `planning/`, `internal/projection/`, `internal/retirement/`, `internal/specialist/`, `internal/statetax/`, `internal/rental/`, `internal/planwire/` | `cli/ops_forecast.go`, `cli/ops_charitable.go`, `cli/ops_paycheck_pace.go`, `cli/ops_pension.go` | Stateless and receipt-replayable forecasts, historical backtests, seeded spending paths, and tax/retirement/529/HSA/SS/pension comparisons |
| `goals` | `planning/` | `cli/ops_goals.go`, `cli/ops_goals_plan.go` | Household goals, life events, baseline financial plans, life-event composition, and goal/baseline feasibility evaluation |
| `governance` | `planning/`, `internal/storage/` | `cli/ops_governance.go`, `cli/ops_standing_auth.go` | Staged change proposals (staging-only collections), diff previews, commits/rejections, decision records, exception states, execution checks, and `StandingAuthorization` / `StandingAuthorizationUsage` / `EvaluateAuthorization` ([ADR-0007](adr/0007-standing-authorization-and-autonomous-close.md)) |
| `loans` | `planning/`, `internal/budget/`, `internal/specialist/` | `cli/ops_loans.go`, `cli/ops_property_summary.go` | Lender loans, escrow disbursements, debt payoff/vs-invest/refinance comparisons, real estate properties, property summaries, and reimbursements |
| `mandate` | `planning/` | `cli/ops_mandate.go` | Versioned household investment/liquidity mandates and deterministic mandate evaluation |
| `ownership` | `planning/` | `cli/ops_ownership.go` | Household entities, estate instruments, ownership edges, and titling/beneficiary ownership audits |
| `packets` | `planning/`, `internal/packethtml/` | `cli/ops_packets.go`, `cli/packet.go` | Scoped read-only household/advisor packet export (`export-packet`, `planfi packet --visibility-policy`) and entity/asset ownership graph (`household-graph`) under `ViewScope` and `VisibilityPolicy/v1` ([ADR-0008](adr/0008-composable-household-visibility-policies.md)) |
| `quotes` | `planning/`, `quotes/`, `internal/marketdata/` | `cli/ops_quotes.go` | Dated USD security quote observations saved for offline forecast and review replay |
| `risk` | `planning/` | `cli/ops_risk.go` | Insurance policies (property, liability, life, umbrella) and household coverage/risk assessments |
| `scenarios` | `planning/`, `internal/invest/` | `cli/ops_scenarios.go` | Saved Invest scenarios, forks, diffs, budget-cash links, dated reviews, opportunity briefs, household state, and store verification |
| `sources` | `planning/` | `cli/ops_sources.go` | Normalized external data-source registry, sync-coverage tracking, coverage assessment, and batch ingestion |
| `tax` | `planning/`, `internal/specialist/` | `cli/ops_tax.go` | Tax-year financial positions, private-business Schedule K-1s, and tax-year liability/estimated-payment projections |

### Core Non-`ops` Subsystems

| Domain | Canonical Owning Package(s) | CLI Handler File(s) | Storage / Contract Notes |
| --- | --- | --- | --- |
| Persistence & Backups | `household/`, `household/{memory,postgres,storetest}`, `internal/storage/` | `cli/run.go` (`data` subcommands) | Transactional `household.Store` v1 contract, SQLite migrations (`internal/storage/001.sql`–`027.sql`), `HouseholdSnapshot/v1`, `PLFIENC` encrypted backups, and `PLFIBND1` continuity bundle archive/publication |
| Continuity Bundles | `planning/continuity/`, `internal/packethtml/`, `internal/storage/` | `cli/packet_bundle.go`, `internal/cli/passphrase.go` | Single-commit `FamilyContinuityBundle/v1` export, verify, and extract; deterministic offline `continuity.html` / `spouse.html` rendering; `BundleReceipt/v1` offline schema (`docs/bundle-receipt-schema.md`); excluded from `ops` and MCP per [ADR-0006](adr/0006-family-continuity-bundle.md) |
| Offline Docs & Guides | `docs/` | `cli/guide.go` | Embeds top-level `docs/*.md` and `docs/walkthroughs/*.md` via `//go:embed`; `docs/adr/*.md` is intentionally non-embedded |
| Market Data Providers | `quotes/`, `internal/marketdata/` | `cli/run.go`, `cli/exchange_rates.go` | Interchangeable `quotes.Provider` adapters and bundled historical/rental reference datasets for offline replay |

## 3. Consolidated Trust Boundaries (PlanFi Enforces vs. Host/Operator Owns)

PlanFi is a local-first planning engine, not a hosted identity provider or multi-tenant authorization service. Downstream applications, MCP hosts, and operators must respect five code-verified trust boundaries:

| Trust Boundary | Code Reference | What PlanFi Enforces | What the Host / Operator Owns |
| --- | --- | --- | --- |
| **1. Read-Only Output Redaction (`ViewScope` & `VisibilityPolicy/v1`) vs. Auth/AuthZ** | `planning/view_scope.go`, `planning/view_scope_policy.go`, `planning/view_scope_redact.go`, [ADR-0008](adr/0008-composable-household-visibility-policies.md) | Enforces deterministic, fail-closed read-only projections via one canonical `CompiledVisibilityPolicy` engine (6 built-in `ViewScope` presets with bit-for-bit parity plus composable `VisibilityPolicy/v1` where omitted `baseScope` starts deny-all, `deny*` overrides `allow*`/`baseScope`, and simultaneous `viewScope` + `visibilityPolicy` fails closed at `/visibilityPolicy`); embeds `ScopeProjectionMeta/v1` (`viewScope: "custom"` + 64-hex `policyDigest` for custom policies, static DB-independent `policyOmittedDomains` using `"asset-ref-subset"`/`"tax-year-window"`/`"effective-date-window"` without echoing raw `denyAssetRefs` IDs, and mandatory `ViewScopeAuthorizationBoundaryNotice`); enforces strict referential graph closure, visible-only exact-cent rollups with `unknown` subsetted totals, `PolicyDigest`-bound `AuditLog` cursors, `RedactForecastReceiptWithPolicy` `IntegrityDigest` clearing, and `SanitizeErrorForPolicy`; rejects `viewScope` and `visibilityPolicy` on all write operations and remains strictly orthogonal to C6 `ProposalStagingStore`, A3 `StandingAuthorization`, and A5 external execution gating. Stateless v1 (zero SQLite/PostgreSQL migrations; no implicit multi-hop traversal). | Caller authentication, actor identity verification, per-household database isolation, binding an authenticated caller to an effective `ViewScope` / `VisibilityPolicy/v1`, all write/action authorization decisions, and preventing cross-query difference attacks (PlanFi does not promise differential privacy, k-anonymity, or immunity when a host issues conflicting overlapping policies to the same untrusted principal). |
| **2. MCP Stdio Server (`planfi mcp`, Standing Authorization Cooperative Write Fence & Host-Pinned Visibility Ceilings)** | `cli/mcp.go`, `internal/mcp/`, `planning/standing_auth_registry.go`, `planning/standing_auth_scope.go`, [ADR-0007](adr/0007-standing-authorization-and-autonomous-close.md), [ADR-0008](adr/0008-composable-household-visibility-policies.md) | Defaults to read-only mode (`mode=ro` for SQLite reads) governed by one fail-closed `evaluateMCPAccessPolicy` seam: rejects canonical write operations and mutating `action-dependent` calls (non-`status` `use-budget-cash`, non-`dryRun` or non-boolean `ingest-normalized-batch`, non-`dryRun` or non-boolean `run-autonomous-cycle`) unless `--allow-writes` or `--standing-auth --actor <ACTOR_ID>` is explicitly passed; permits read-only `action-dependent` calls (`use-budget-cash` `status`, strict boolean `ingest-normalized-batch` `dryRun: true`, strict boolean `run-autonomous-cycle` `dryRun: true`) via `mode=ro` and `stage-change-proposal` strictly through the proposal-staging fence (mutating only staging collections with zero canonical table writes). Under `--standing-auth --actor <ACTOR_ID>` (mutually exclusive with `--allow-writes` and non-`full` visibility ceilings; optional `--standing-auth-as-of` or host-injected UTC `time.Now()`), enforces an irreversible 2-layer cooperative write fence derived solely from `planning/standing_auth_registry.go` (Layer 1 blocks `record-sync-coverage` and all non-allowlisted writes with `write_not_permitted` before DB write open; Layer 2 binds `WithStandingAuthorizationScope` with single-sampled host-bound `EvalInstant`, per-class exact-cent materiality & isolated `(grantId, class, periodKey)` buckets, total evidence-minting denial (`prohibited_evidence_minting`) on `record-sync-coverage`/`ingest-normalized-batch.coverageUpdate`/`document-ref`/`apply-merchant-rules` `ruleIds` or `scope: "all"`, and anti-replay host-clock checks matching CLI `--standing-auth-actor` + `--standing-auth-as-of`). When launched with a host-pinned non-`full` ceiling (`--visibility-policy FILE` bounded to 64 KiB strict JSON or `--max-view-scope SCOPE`), enforces pre-DB monotonic narrowing (`scope_widening_denied`), hard-blocks unscoped reads (`policy_enforced_op_required`) and all writes including `stage-change-proposal` (`write_not_permitted`), permits only policy-enforced reads (`household-graph`, `audit-log`, `export-packet`) and stateless `householdAccess: "none"` ops, and keeps `visibilityCeilingActive`/`permitted` flags 1:1 with runtime enforcement; reserves stdout exclusively for newline-delimited JSON-RPC 2.0 frames. | OS process isolation, stdio transport security, supplying and safeguarding trusted `--standing-auth --actor`/`--standing-auth-as-of` and `--visibility-policy`/`--max-view-scope` startup flags, authenticating caller actor identity (`actorId`, `approvedBy`, `revokedBy` are self-attested local audit labels unless authenticated by the host), guaranteeing host clock integrity, preventing direct unscoped DB/file access by untrusted agents, deciding whether to grant `--allow-writes`, and human/application review before committing manual proposals. |
| **3. Local Persistence & Encrypted Backups** | `household/store.go`, `internal/storage/`, [Storage and backups](storage.md) | Transactional all-or-nothing `View`/`Update` execution with rollback on error/panic; key and scan NUL-byte validation (`ValidateKey`/`ValidateScan`); ordered transactional SQLite migrations (`internal/storage/001.sql`–`027.sql`); `HouseholdSnapshot/v1` SHA-256 verification and 64 MiB import cap; `PLFIENC` v1 streaming authenticated encrypted backups (Argon2id + chunked AES-256-GCM with bounded KDF/chunk limits, non-argv passphrase channels, key zeroing, and private `0700`/`0600` staging). | OS filesystem permissions, disk encryption, PostgreSQL network TLS and role/grant isolation, separating households into isolated stores/tenants, and offline backup passphrase custody (no recovery backdoor exists). |
| **4. External Inputs, Feeds & Offline Determinism** | `internal/contractjson/`, `internal/validation/`, `quotes/`, [Data sources](data-sources.md) | Strict Draft 2020-12 JSON Schema validation with RFC 6901 `error.pointer` diagnostics (`contractjson.At`); unknown-field rejection on strict objects; bounded statement/feed parsers; exact-cent integer money (`planning.USD`, `planning.CurrencyAmount`); explicit `Observation[T]` unknown vs. known-zero completeness; deterministic offline forecast/review replay from saved observations. | Treating imported CSV/OFX/XML statements, JSON requests, and external quote HTTP feeds as untrusted inputs; securing vendor API keys outside PlanFi repositories and receipts. |
| **5. Encrypted Continuity Bundles (`FamilyContinuityBundle/v1`)** | `planning/continuity/`, `internal/packethtml/`, `internal/storage/bundle_*.go`, `cli/packet_bundle.go`, [Continuity bundles](continuity-bundle.md), [ADR-0006](adr/0006-family-continuity-bundle.md) | Captures one committed household state (`VACUUM INTO` / single `InspectRecords` transaction); authenticates `PLFIENC` v1 + inner `PLFIBND1` discriminator in memory before any destination write; enforces restricted uncompressed USTAR and streaming size/member bounds (`512 MiB` plaintext, `1,024` members, `1 MiB` manifest, `64 MiB` snapshot, `256 MiB` SQLite, `16 MiB` HTML/PDF); publishes via private sibling staging and OS no-replace primitives (`os.Link`, `renameat2(RENAME_NOREPLACE)`, `renameatx_np(RENAME_EXCL)`, `MoveFileExW(0)`), failing closed with `private_publish_unavailable` when unsupported; performs zero document URI opens by default and verifies SHA-256 under explicit `--document-root` on opt-in `--embed-document`; emits sanitized `BundleReceipt/v1` receipts/errors and excludes path/passphrase bundle verbs from `ops` and `planfi mcp`. | Full-household custody of the bundle file and recovery passphrase (anyone with both can recover the entire household; `ViewScope` applies only to rendered `continuity.html` / `spouse.html` packets), exporting/verifying on supported local storage before copying to NAS/exFAT/cloud-sync folders, explicit trusted `--document-root` selection for embedded PDFs, and offline passphrase custody (command-line or embeddable Go-library unlock only in v1). |

## 4. System Boundaries

PlanFi operates across clear repository and integration boundaries (canonical summary in `AGENTS.md`):

| Public surface | Role & integration boundary |
| --- | --- |
| `KameronKales/planfi-cli` (this repo) | Go planning engine, standalone CLI binary, typed `ops` JSON Schemas, generated SDKs, offline embedded guides, and Git-tracked ADRs (`docs/adr/`). |
| `holdequity/planfi-app` | Companion website, interactive calculators, and reader-facing walkthroughs (updated via linked PRs or follow-up issues when public CLI behavior changes). |
| `KameronKales/homebrew-tap` | Automated Homebrew formula updated by `release.yml` from published `SHA256SUMS`. |
| Downstream consumers | Applications, MCP hosts, and self-hosted deployments integrate exclusively through `planfi --json ops catalog`, `planfi --json ops schema`, `planfi mcp`, or the public `planning` Go package—never assuming private deployment topology or real household files exist in this repository. |
