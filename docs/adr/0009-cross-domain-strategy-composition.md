# ADR-0009: Read-Only Generic Effect-Driven Cross-Domain Strategy Composition

- **ADR-ID:** `ADR-0009`
- **Status:** `Proposed`
- **Date:** `2026-12-28`
- **Related Issues:** `#943, #930, #1172, #938, #777, #778, #936`
- **Affected Domains:** `scenarios, goals, mandate, tax, budget, brokerage, loans, forecast`
- **Supersedes:** `None`
- **Superseded By:** `None`
- **Invariants:** `INV-0009-01, INV-0009-02, INV-0009-03, INV-0009-04, INV-0009-05, INV-0009-06, INV-0009-07`

## 1. Context & Decision

At `83b1e0c` (245 registered `ops`), PlanFi evaluates single-domain opportunities independently via `OpportunityBrief` (`planning/opportunity_brief.go`) and domain calculators. Independent recommendations compete for finite cash, account liquidity, annual IRS contribution caps, tax brackets, and `HouseholdMandate` bounds, risking silent double-allocation of the same dollar.

We decide to build A4 (`#943`) as a **pure read-only, zero-migration cross-domain strategy composition and feasibility layer in `planning/`** exposed via 4 read-only typed CLI ops in the existing `scenarios` domain (`extract-candidate-actions`, `evaluate-composite-strategies`, `check-strategy-staleness`, `generate-candidate-strategies`):

1. **Read-Only, Zero-Migration Architecture:** All A4 evaluation runs inside one read-only `h.db.View` snapshot. A4 introduces zero new SQLite/PostgreSQL tables, zero storage migrations (`storage_migration: false`), and zero `HouseholdState.Digest` churn. Durable decisions persist exclusively through C6 `DecisionRecord` (`save-decision-record`).
2. **Policy / Mechanism Separation via Generic Effect Primitives:** The evaluator consumes only generic plain-data effects (`resourceEffects`, `bucketEffects`, `taxEffects`, `portfolioEffects`) plus plain-data caller limits (`resourceLimits`, `bucketLimits`, `allocationBandBreachSeverity`). Action `kind` is descriptive metadata only and never changes feasibility. Statutory caps resolve from `internal/specialist/tax-rules-<year>.json` by `statutoryRuleId`. No expression language or policy DSL is introduced.
3. **Cryptographic Receipt & Context Binding:** `StrategyEvaluationReceipt/v1` binds `actionCatalogDigest`, per-strategy `strategyDigests`, full `evaluationContext` (request and hydrated parameters), `boundRevisions`, `householdStateDigest`, and `integrityDigest`. `CheckStrategyStaleness` recomputes all digests and fails closed (`receipt_integrity_mismatch`) on any mismatch for both supplied and re-extracted actions.
4. **Ownership Split with C6 (`#777`), A3 (`#930`, `#1172`, `#1175`), & A5 (`#938`) + Non-Authorization Invariant:** A4 owns read-only composition, feasibility, and receipts; C6 (`#777`) owns persisted `DecisionRecord` lifecycle; A3 (`#930`, `#1172`, `#1175`) owns standing-authorization eligibility through its single allowlist/materiality registry and 6-level `EvaluateAuthorization`; A5 (`#938`) owns persisted external `FinancialActionInstruction` lifecycle and defines, together with A3, how or whether A4 receipts and C6 `DecisionRecord` drafts feed authorization. Consequently, `CandidateFinancialAction/v1` omits any `standingAuthorizationEligible` wire field, A4 freezes zero speculative A5 handoff contracts, all 4 A4 ops declare `HouseholdAccess: "read"` and leave a storage writer-spy at zero, and neither `StrategyEvaluationReceipt/v1` nor a `DecisionRecord` draft is an authorization artifact (`INV-0009-06`).
5. **Explicit v1 Mandate & Ranking Policy Defaults:** Because `HouseholdMandateSchemaVersion = 1` (`planning/mandate_types.go`) defines `AllocationTargets` as `{assetClass, targetBps, bandBps}` with no severity field, v1 fixes `"blocking_on_worsen"` as the default allocation-band breach severity (overridable via plain-data `allocationBandBreachSeverity`). Sort policy is surfaced via `rankingBasis` without labeling rank #1 as `"recommended"`.

## 2. Alternatives Considered (Including No Change)

| Option | Summary | Pros | Cons / Risks | Verdict |
| --- | --- | --- | --- | --- |
| **Option A: No Change** | Keep `OpportunityBrief` and single-domain calculators isolated. | Zero new surface area. | Allows double-allocating the same dollar across competing recommendations, misses joint tax stacking, and provides no verifiable staleness receipt. | Reject |
| **Option B: Closed Enum Evaluator + Persisted Draft Tables + Speculative A5/A3 Wire Fields** | Add new SQLite/PostgreSQL draft-strategy tables/migrations, key rules on a 14-kind action enum, add a hard-coded-false `standingAuthorizationEligible` wire field, and freeze `StrategyActionHandoff/v1` for `#938`. | Persists drafts in DB; reuses `OpportunityBrief`. | Forces unnecessary A4 schema migrations and `HouseholdState.Digest` / backup / staging-fence churn; makes narrow-scope advisor and time-bounded rules second-class; duplicates A3's standing-authorization registry (`#930`, `#1175`) in a vestigial field; freezes an unowned A5 contract before `#938` has an ADR. | Reject |
| **Option C: Read-Only Generic Effect-Driven Layer in `planning/` + 4 Read-Only `scenarios` Ops (Proposed)** | Pure read-only single-snapshot evaluator over generic effects/buckets, bound `StrategyEvaluationReceipt/v1`, opt-in C6 drafts, clean A3/A5 ownership split, and zero migrations introduced by A4. | Zero A4 migrations; first-class custom/time-bounded caller rules without a DSL; MCP `mode=ro` safe; strict fail-closed completeness; clean C6/A3/A5 ownership boundaries. | Stateless staleness re-evaluation after store drift requires supplying the original evaluated actions matching the receipt digest. | Accept (Proposed) |

## 3. Reuse & Canonical Ownership Analysis

Per `docs/architecture-map.md`: `planning/` owns all strategy contracts, generic constraint evaluation, adapters, tradeoffs, receipts, staleness verification, and bounded generation. `cli/ops_strategy.go` is a thin transport dispatcher in the existing `scenarios` domain with zero business logic. Reuses `planning/opportunity_brief.go`, `planning/mandate*.go`, `planning/baseline_plan.go` (`BaselineBoundRevision`), `planning/goal_feasibility.go`, `planning/goal_compounding.go`, `planning/household_deadlines.go`, `planning/cash_calendar.go`, `planning/tax_year_position.go`, `planning/decision_record_types.go`, `planning/household_state.go`, `planning/receipt.go`, and `internal/specialist` (`ResolveTaxRulesYear`, `OrdinaryTaxCents`, `ResolvePaycheckLimits2026`, `tax-rules-2026.json`) with zero parallel calculators and zero forbidden cross-layer couplings. Standing-authorization eligibility stays exclusively in A3's single allowlist/materiality registry and 6-level `EvaluateAuthorization` (`#930`, `#1175`); external action execution stays exclusively in A5 (`#938`).

## 4. Downstream Use Cases

1. **Multi-Domain Household Agent (CLI / MCP / SDK):** Extracts opportunities, evaluates competing strategies over one `mode=ro` snapshot, inspects `rankingBasis`, tax stacking, and fail-closed diagnostics, optionally requests a C6 `DecisionRecord` draft (`includeDecisionDrafts: true`), and verifies staleness offline later.
2. **Single-Account Advisor with Narrow View:** Expresses actions via `resourceEffects` (e.g., `account:ira-42`) and `bucketEffects` with plain-data `resourceLimits` / `bucketLimits` without fitting a closed action taxonomy or reading full-household budget cash.
3. **Custom Time-Bounded Household Rules:** Supplies plain-data `[startDate, endDate]` caps on `resourceLimits` / `bucketLimits` enforced independently alongside statutory limits without any policy DSL.
4. **Offline Replay:** Verifies `StrategyEvaluationReceipt/v1` offline against the local store with zero network calls and fail-closed `receipt_integrity_mismatch` protection.

## 5. Compatibility & Migration Impact

Strictly additive under `apiVersion: 1`. Zero breaking Go/CLI/schema changes, zero SQLite/PostgreSQL migrations introduced by A4 itself (independent of concurrent migrations landed by other capabilities such as A3's `026.sql`/`027.sql`), zero `HouseholdState.Digest` or backup/snapshot format changes, and `$0.00` delta on all existing conformance groups. Pure Go integer-cent / `math/big` arithmetic and canonical SHA-256 JSON guarantee identical Linux, macOS, and Windows behavior.

## 6. Security & Trust Boundaries

Mapped to `docs/architecture-map.md`:
- **Auth/AuthZ vs. Evaluation:** A4 never executes actions, never authenticates callers, never enforces multi-tenant isolation, and never authorizes money movement or standing authorization. All 4 A4 ops declare `HouseholdAccess: "read"` and leave a storage writer-spy at zero; neither `StrategyEvaluationReceipt/v1` nor an opt-in C6 `DecisionRecord` draft is an authorization artifact. Standing-authorization eligibility belongs solely to A3's (`#930`, `#1175`) single allowlist/materiality registry and 6-level `EvaluateAuthorization`, and A3/A5 (`#938`) define how or whether A4/C6 artifacts feed authorization (`INV-0009-06`).
- **MCP Read-Only Boundary:** All 4 ops declare `HouseholdAccess: "read"` and execute inside read-only `h.db.View` (`mode=ro` in default `planfi mcp`), adding zero canonical/staging writes and zero new curated MCP tool names.
- **Input & Secret Hygiene:** Strict `contractjson.Object` decoding with RFC 6901 `error.pointer` and `ValidateNoSecretMaterial` on free-text fields.
- **Receipt Integrity:** `CheckStrategyStaleness` verifies `integrityDigest`, `actionCatalogDigest`, and `strategyDigests` before consulting store revisions, failing closed (`receipt_integrity_mismatch`) on tampered receipts, altered supplied actions, or drifted re-extracted actions.
- **Completeness Integrity:** Unsupported elections (Roth IRA MAGI phase-out, Traditional IRA deductibility, non-zero `ltcgDelta`, IRMAA/NIIT/AMT/state tax) and missing required inputs (`hsa_employer_ytd`, `baseline_taxable_ordinary_income`, `taxpayer_birth_date`, `tax_filing_status`, unlabeled IRA subtype) fail closed into `completeness: "partial"` with explicit machine-readable tokens.

## 7. Explicit Invariants

| ID | Statement | Enforcement | Verification |
| --- | --- | --- | --- |
| `INV-0009-01` | Constraint evaluation depends strictly on generic plain-data effects (`resourceEffects`, `bucketEffects`, `taxEffects`, `portfolioEffects`) and limits (`resourceLimits`, `bucketLimits`); changing descriptive `kind` alone never changes feasibility, violations, or ledgers. | `test` | `go test ./planning -run '^TestStrategyKindInvariance$' -count=1` |
| `INV-0009-02` | Single-dollar resource conservation holds across `"household-cash"`, `"monthly-savings-capacity"`, `"loan-principal:<id>"`, and caller `resourceLimits`; exceeding deployable cash, reserve floor, or any resource cap by `$0.01` (including cash-tax feedback) fails closed (`feasible: false`). | `test` | `go test ./planning -run '^TestStrategyConstraintEvaluator$' -count=1` |
| `INV-0009-03` | Statutory caps (including employee+employer/payroll YTD for HSA and 401(k) §415(c)) and federal ordinary tax stacking delegate to `internal/specialist` (`tax-rules-2026.json`, `OrdinaryTaxCents` half-away-from-zero); missing inputs and unsupported elections (Roth MAGI phase-out, Traditional IRA deductibility, unlabeled IRA subtype, non-zero `ltcgDelta`, missing `hsa_employer_ytd`/`baseline_taxable_ordinary_income`/`taxpayer_birth_date`, IRMAA/NIIT/AMT/state tax caveats) fail closed. | `test` | `go test ./planning -run '^(TestStrategyTaxInteraction\|TestStrategyStatutoryLimits\|TestStrategyFailClosedGaps)$' -count=1` |
| `INV-0009-04` | `StrategyEvaluationReceipt/v1` binds `actionCatalogDigest`, per-strategy `strategyDigests`, full `evaluationContext`, `boundRevisions`, and `integrityDigest`; `CheckStrategyStaleness` recomputes all digests and fails closed (`receipt_integrity_mismatch`) on tampered receipts, altered supplied actions, or drifted re-extracted actions. | `test` | `go test ./planning -run '^TestStrategyReceiptAndStaleness$' -count=1` |
| `INV-0009-05` | All 4 strategy ops are read-only (`HouseholdAccess: "read"`), execute in one `h.db.View` snapshot with zero A4 migrations and zero `HouseholdState.Digest` mutations, validate against Draft 2020-12 `ops schema`, and run under default read-only `planfi mcp` (`mode=ro`). | `schema` | `go test ./cli ./cmd/planfi -run '^(TestOperationContracts\|TestTypedOperationsWire\|TestMCP.*Strategy.*)$' -count=1` |
| `INV-0009-06` | All 4 A4 ops declare `HouseholdAccess: "read"` and leave a storage writer-spy at zero; `CandidateFinancialAction/v1` omits any `standingAuthorizationEligible` field; A4 freezes zero speculative A5 (`#938`) handoff contracts; neither `StrategyEvaluationReceipt/v1` nor an opt-in (`includeDecisionDrafts: false` default) C6 `DecisionRecord` draft is an authorization artifact (A3 `#930`/`#1175` and A5 `#938` own authorization semantics); opt-in C6 drafts pass `SaveDecisionRecord` verbatim. | `test` | `go test ./planning ./cli -run '^(TestCandidateFinancialAction\|TestStrategyWriterSpyZeroWrites\|TestStrategyDecisionDraftRoundTrip)$' -count=1` |
| `INV-0009-07` | `GenerateCandidateStrategies` reuses `evaluateCompositeStrategiesTx` verbatim, enforces a validated `256`-combination ceiling, emits `optimalityClaim: "bounded_enumerated_candidates_only"` and explicit `rankingBasis` (never `"recommended"`), and is deterministic across repeated runs. | `test` | `go test ./planning -run '^TestGenerateCandidateStrategies$' -count=1` |

## 8. Rejected Alternatives

- **Option A (No Change):** Leaves households exposed to silent double-allocation of cash/statutory headroom and unmodeled tax-bracket stacking across `OpportunityBrief` items.
- **Option B (Closed Enum Evaluator + Persisted Draft Tables + Speculative A5/A3 Wire Fields):** Couples evaluator mechanics to a 14-kind enum (penalizing narrow-scope advisor and time-bounded rules), duplicates C6 `DecisionRecord` persistence with unnecessary A4 migration/backup/staging-fence churn, duplicates A3's standing-authorization registry (`#930`, `#1175`) in a vestigial hard-coded-false wire field, and freezes an unowned A5 contract before `#938` has an ADR.

## 9. Reconsideration Triggers

Revisit and supersede this ADR if:
1. A5 (`#938`) approves an ADR proving persisted draft strategies beyond C6 `DecisionRecord` + stateless `StrategyEvaluationReceipt/v1` are required in `household.Store`.
2. `HouseholdMandate` adds a persisted per-target allocation-band severity field (superseding the fixed `"blocking_on_worsen"` v1 default).
3. `internal/specialist` adds enacted Roth IRA MAGI phase-out tables, IRC §219(g) Traditional IRA deductibility phase-outs, joint LTCG/NIIT/IRMAA/state-tax stacking, or persisted `TaxYearPosition` taxable ordinary income.
4. Measured household catalogs consistently exceed the `256`-combination bounded enumeration ceiling.
5. Multiple independent consumers prove plain-data `resourceLimits`/`bucketLimits` cannot express a recurring cross-domain constraint without a versioned extension.
