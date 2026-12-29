# ADR-0010: Versioned U.S. State Income Tax Engine (`internal/statetax`) and Opt-In Roth Conversion Integration

- **ADR-ID:** `ADR-0010`
- **Status:** `Accepted`
- **Date:** `2026-12-29`
- **Related Issues:** `#451`
- **Affected Domains:** `forecast`, `planning`, `cli`, `sdk`, `docs`
- **Supersedes:** `None`
- **Superseded By:** `None`
- **Invariants:** `INV-0010-01, INV-0010-02, INV-0010-03, INV-0010-04`

## 1. Context & Decision

Tax-sensitive planning operations (`compare-roth-conversions`, `compare-529-funding`, `compare-rmd-schedule`, `forecast`) previously modeled federal tax only and excluded state income tax (`exclusions: ["state_tax", ...]`), forcing households and downstream app integrators to compute state tax externally and redo cash-funding feasibility checks manually. Meanwhile, legacy `internal/specialist` `state-tax` uses an unversioned `float64` fixed schedule (`state-estimates-v1`), and `householdBenefits.stateTax` covers only 2026 MA/FL private 401(k) moves.

Per the approved PRD and `#451` human decision (first release scope), PlanFi introduces an immutable, versioned `internal/statetax` package (`us-state-income-2026.1`) using checked integer-cent `math/big` arithmetic and wires opt-in 2026 full-year Florida (`FL`) and Massachusetts (`MA`) state income tax into the existing `compare-roth-conversions` operation (`planning.CompareRothConversions`, `(*planning.Household).CompareRothConversions`, and `planfi --json ops compare-roth-conversions`). All unmodeled states, tax years, filing statuses, and inapplicable elections (`other`) fail closed as `status: "unsupported"` (`state_tax` or existing year/status codes) rather than silently returning federal-only output labeled as federal plus state. Broader state roster expansion, `compare-529-funding` state conformity/recapture (ST-3), and `forecast`/`compare-rmd-schedule` integration (ST-4) are deferred to separate follow-up issues.

## 2. Alternatives Considered (Including No Change)

| Option | Summary | Pros | Cons / Risks | Verdict |
| --- | --- | --- | --- | --- |
| **Option A: No Change** | Keep `compare-roth-conversions` federal-only and leave state tax to external callers. | Zero code or schema additions. | Cash-funded Roth conversion affordability cannot be answered in one read for state-taxed households; callers must manually recompute cash limits. | Reject |
| **Option B: Extend Existing Primitive (`compare-roth-conversions` + `internal/statetax`)** | Add immutable year/state schedules in `internal/statetax` and optional request/result fields (`stateCode`, `stateTaxElection`, `stateBaselineTaxableIncome`, `stateRulesVersion`, `stateIncomeTax`, `deltaStateIncomeTax`) on `compare-roth-conversions`, reusing its probe and forecast replay. | Reuses canonical Roth conversion primitive, preserves byte-identical v1 omission behavior, zero storage migrations, zero new `ops` domains, offline deterministic integer-cent math. | Requires caller-supplied MA taxable base and explicit eligibility election; broader state deductions/exemptions require later versioned schedules. | Accept |
| **Option C: Reuse Legacy Unversioned `internal/specialist` `state-tax` Table** | Wire existing `float64` `state-estimates-v1` table directly into typed `ops`. | Fast initial 50-state table reuse. | Unversioned `float64` tables violate PlanFi's integer-cent statutory versioning and fail-closed accuracy guarantees; risks silent rounding and tax-year drift. | Reject |

## 3. Reuse & Canonical Ownership Analysis

Per [docs/architecture-map.md](../architecture-map.md):
- `internal/statetax` owns immutable versioned state income tax schedules, edition/source metadata, and checked integer-cent evaluation. It imports only the Go standard library (`errors`, `fmt`, `math`, `math/big`, `slices`) and never imports `cli/` or `household/`.
- `internal/specialist` (`roth_conversion.go`, `calculations_gen.go`) reuses the existing Roth conversion probe and forecast cash-settlement loop to debit incremental state conversion tax in the conversion month during both binary search and candidate replay.
- `planning/` (`roth_conversion.go`) owns request validation, domain outcome precedence (`invalid_input` vs `unsupported` vs `insufficient_input` vs `complete`), and public `planning.USD` wire types.
- `cli/` (`ops_roth_schema.go`, `ops_forecast.go`) only registers the operation and Draft 2020-12 schema constraints with zero financial math.
- Legacy `internal/specialist` `state-tax` and `householdBenefits.stateTax` remain untouched; legacy plan-level state fields continue to fail closed as `unsupported/state_tax`.

## 4. Downstream Use Cases

1. **Go library & app integrator with saved household (`(*planning.Household).CompareRothConversions`):** Evaluates a saved synthetic scenario (with linked Budget cash and optional dated IRA account overlays) for a 2026 MA or FL resident in one read-only snapshot, receiving federal tax, incremental state tax, and cash-limited headroom without mutating stored revisions, Budget balances, or plan documents.
2. **Offline CLI, MCP (`planfi mcp`), and generated SDK callers (`sdk/go`, `ops typescript`, `ops python`):** Runs completely offline against compiled-in schedules (`us-state-income-2026.1`), validates requests/results against Draft 2020-12 schemas, and branches deterministically on RFC 6901 `issues[].pointer` (`unsupported` / `insufficient_input`) for unmodeled states, years, or `other` elections.

## 5. Compatibility & Migration Impact

- **`apiVersion: 1` & backward compatibility:** Omitting `stateCode`, `stateTaxElection`, and `stateBaselineTaxableIncome` preserves the existing v1 JSON payload, `exclusions[]`, `requiredTaxTreatments`, and forecast replay byte-for-byte.
- **Draft 2020-12 schemas & SDKs:** `cli/ops_roth_schema.go` adds optional typed request/result properties and conditional rules; `sdk/go/ops_gen.go` is regenerated deterministically via `go run ./cmd/planfi ops go -all`.
- **Storage & migrations:** Zero SQLite/PostgreSQL schema migrations and zero `household.Store` contract changes.
- **Cross-platform:** Pure stdlib integer-cent Go code; no platform-specific paths or dependencies.

## 6. Security & Trust Boundaries

- **Read-only redaction & household isolation:** `compare-roth-conversions` remains `householdAccess: "read"` (SQLite `mode=ro` under default read-only `planfi mcp`) with zero database writes.
- **Untrusted input bounds:** Strict JSON decoding rejects unknown fields, malformed state codes, unknown/mismatched elections, negative USD amounts, FL baseline taxable income, and `int64` cent overflow (`statetax.ErrOverflow`) with exit 1 / `invalid_input` and exact RFC 6901 pointers.
- **Offline determinism:** Compiled-in schedules and primary authority metadata require zero network calls.

## 7. Explicit Invariants

| ID | Statement | Enforcement | Verification |
| --- | --- | --- | --- |
| `INV-0010-01` | State-aware `compare-roth-conversions` output is `status: "complete"` (and omits `"state_tax"` from `exclusions[]`) only for a supported year (`2026`), filing status (`single`/`married_joint`), state (`FL`/`MA`), fully specified election, and conflict-free plan; otherwise `"state_tax"` remains in `exclusions[]` and `stateCode`/`stateRulesVersion` are omitted. | `test`, `schema` | `go test ./planning -run '^TestCompareRothConversionsStateAC4' -count=1 && go test ./cli -run '^TestOperationContracts$' -count=1` |
| `INV-0010-02` | `internal/statetax` rounds each annual state liability `T(x)` once to nearest cent (half ties away from zero) using checked integer-cent `math/big` arithmetic with zero `float64` and no `int64` wraparound, then takes `T(B+C) - T(B)`. | `test` | `go test ./internal/statetax ./planning -run 'TestMA2026SurtaxAndRounding|TestCheckedOverflowAndNegativeBounds|TestCompareRothConversionsStateAC3' -count=1` |
| `INV-0010-03` | Only incremental state conversion tax (`deltaStateIncomeTax`) is debited from cash, once, in the conversion month during both binary search and forecast replay so subsequent cash growth, spending, and 12-/36-month balances reflect the payment date. | `test` | `go test ./planning -run '^TestCompareRothConversionsStateAC2' -count=1` |
| `INV-0010-04` | Requests omitting state fields match prior v1 golden output byte-for-byte, and `internal/statetax` never imports `cli/` or `household/`. | `test`, `code` | `go test ./planning -run '^TestCompareRothConversions' -count=1 && go list -f '{{.Imports}}' ./internal/statetax` |

## 8. Rejected Alternatives

- **Option A (No Change):** Rejected because cash-limited Roth conversion sizing in state-taxed states cannot be solved accurately without integrating incremental state tax into conversion-month cash feasibility.
- **Option C (Reuse legacy `state-tax` `float64` table):** Rejected because unversioned `float64` schedules do not meet PlanFi's exact-cent statutory auditability or fail-closed eligibility requirements.

## 9. Reconsideration Triggers

1. A newly added state requires an election shape that cannot be represented cleanly by one scalar `stateTaxElection` token plus optional `stateBaselineTaxableIncome`.
2. Future `forecast` or `compare-rmd-schedule` integration (ST-4) requires keying state schedules by calendar date (part-year residency moves) rather than full calendar year.
3. A primary statutory or revenue-department authority contradicts the pinned 2026 MA values (5% Part B rate, 4% surtax above `$1,107,750`).
