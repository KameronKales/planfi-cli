---
"planfi-cli": minor
---

Add C8 read-only single-snapshot `HouseholdGraph/v1` projection engine (`planning/household_graph_types.go`, `planning/household_graph.go`) supporting civil-date `AsOf` effective-date selection, `ViewScope/v1` allowlist redaction, canonically sorted nodes across 11 node kinds, referentially intact edges across 10 edge kinds, scoped health flags derived directly from `auditHouseholdOwnershipTx`, `loadEligibleCheckDocuments`, `assessHouseholdRiskTx`, and `propertySummaryTx`, known `$0.00` vs. unvalued fidelity, and a post-redaction SHA-256 `GraphDigest` (`#961`, slice of `#779`).

Calculation impact: None for existing operations (0-cent replay delta on Budget, Review, CurrencyReport, OwnershipAudit, AssessHouseholdRisk, PropertySummary, and Invest forecasts). All `HouseholdGraph` projections run inside one read-only `h.db.View` snapshot, preserve known `$0.00` vs. unvalued real estate/other assets without substituting purchase price, and enforce Worked Case 3 zero-leakage and zero-existence-oracle byte-identity across restricted scopes.
