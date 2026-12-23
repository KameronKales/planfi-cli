# ADR-NNNN: <Short Imperative Decision Title>

- **ADR-ID:** `ADR-NNNN`
- **Status:** `Proposed`
- **Date:** `YYYY-MM-DD`
- **Related Issues:** `#NNNN`
- **Affected Domains:** `<domain-1>, <domain-2>`
- **Supersedes:** `None`
- **Superseded By:** `None`
- **Invariants:** `INV-NNNN-01, INV-NNNN-02`

## 1. Context & Decision

State the architectural problem, observed repository baseline (revision, affected packages, and constraints), and the concrete decision being made. Link to the governing research brief, PRD, or motivating incident.

## 2. Alternatives Considered (Including No Change)

Evaluate concrete options before introducing any new domain, operation, storage collection, or abstraction. `Option A: No Change` and `Option B: Extend Existing Primitive` are mandatory in every ADR.

| Option | Summary | Pros | Cons / Risks | Verdict |
| --- | --- | --- | --- | --- |
| **Option A: No Change** | Keep the status quo without adding new contracts or abstractions. | Zero implementation, migration, or surface-area cost. | Explain the concrete observed cost or failure mode of staying on the status quo. | Reject / Accept |
| **Option B: Extend Existing Primitive** | Reuse or generalize an existing `planning`, `internal/*`, `household.Store`, or `ops` primitive. | Reuses canonical ownership, tests, and schemas. | Explain concrete limits or tradeoffs if not chosen. | Reject / Accept |
| **Option C: Proposed Design** | Concise summary of the proposed architectural change. | Concrete benefits grounded in evidence. | Concrete maintenance, migration, or complexity costs. | Accept / Reject |

## 3. Reuse & Canonical Ownership Analysis

Reference `docs/architecture-map.md` to identify the canonical owning package(s), existing `planning`, `internal/*`, `household.Store`, `quotes.Provider`, and `ops` primitives reused, and why no parallel calculation, duplicate schema, or forbidden cross-layer coupling is introduced.

## 4. Downstream Use Cases

Document how CLI agents, Go library callers (`planning`), MCP hosts (`planfi mcp`), and SDK/application integrators compose this design across at least two concrete workflows. Confirm the design avoids overfitting to a single UI screen, advisor persona, or hardcoded preset.

## 5. Compatibility & Migration Impact

Detail impact on `apiVersion: 1`, Draft 2020-12 `ops schema`, Go `planning` package signatures, SQLite/PostgreSQL storage migrations (`internal/storage/NNN.sql` and `household.Store`), replayable forecast/review receipts, and cross-platform behavior (Linux, macOS, Windows). State explicit rollback and upgrade expectations.

## 6. Security & Trust Boundaries

Map every security assumption against the five trust boundaries in `docs/architecture-map.md`:
- Read-only output redaction vs. caller authentication, household isolation, and write authorization (including zero-existence-oracle guarantees where applicable).
- MCP read-only default (`mode=ro`) and `stage-change-proposal` staging fence.
- Storage/backup integrity, bounded parsers, and untrusted input/actor isolation.

## 7. Explicit Invariants

Every invariant must carry a stable `INV-NNNN-XX` identifier, a concrete testable statement, an honest enforcement classification (`test`, `schema`, `code`, or `review`—never label prompt-only guidance as automated enforcement), and an exact verification command or test name.

| ID | Statement | Enforcement | Verification |
| --- | --- | --- | --- |
| `INV-NNNN-01` | Concrete, falsifiable architectural or safety invariant. | `test` | `go test ./... -run '^TestExample$' -count=1` |
| `INV-NNNN-02` | Concrete compatibility, completeness, or trust-boundary invariant. | `schema` | `go test ./cli -run '^TestOperationContracts$' -count=1` |

## 8. Rejected Alternatives

Record why each non-selected option from Section 2 (including **No Change** and any rejected extension or abstraction) was declined, citing observed codebase evidence rather than speculation.

## 9. Reconsideration Triggers

Name observable, falsifiable conditions under which this decision must be revisited and superseded by a new ADR (e.g., new multi-consumer requirements, schema/storage ceiling, measured contract churn, or security model change).
