---
"planfi-cli": minor
---

Implement C11 deterministic read-only `DiscoverMissingEvidence` engine in public package `planning` across all 6 household planning scopes (`estate_ownership`, `insurance_risk`, `real_estate_debt`, `retirement_tax`, `cash_ingestion`, `payroll_income`), composing C1 ownership/estate state, C2 `DocumentRef` verification state, C4 `InsurancePolicy` records, A1 `assessSourceCoverageTx`, and C11 `assessEvidenceConflictsTx` inside a single `h.db.View` snapshot with exact `affectedCalculations`, canonical `(priorityRank, scope, targetRef, fieldPath, code)` ordering, zero filesystem/network I/O, zero `modelConfidenceBps` weight, and strict `DocumentRef.URI` / `AdvisorContact` PII non-leakage (`#1016`, Wave 4 slice of `#937`).

Calculation impact: None. This additive read-only missing-evidence discovery method in public package `planning` does not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation; existing decision conformance and benchmark behavior remain unchanged.
