---
"planfi-cli": minor
---

Add bounded deterministic candidate strategy generation (`(*Household).GenerateCandidateStrategies` and read-only `ops generate-candidate-strategies` in the `scenarios` domain) with Draft 2020-12 schema under 25 KB, synthetic sample, MCP `mode=ro` support, TypeScript/Python/Go SDK parity, conformance cases, offline walkthrough coverage, and `docs/operations.md` reference (`#1208`, final slice of `#943` / `ADR-0009`).

- Executes inside one read-only `h.db.View` snapshot with zero storage writes (`HouseholdAccess: "read"`, zero writer-spy mutations, zero schema migrations, zero `HouseholdState.Digest` churn; `INV-0009-05`, `INV-0009-06`).
- Reuses `extractCandidateActionsTx` and optional caller `customActions`/`customStrategies`, enforces validated hard bounds with RFC 6901 `error.pointer` (`maxCandidateActions` default `8` max `12`, `maxActionsPerStrategy` default `4` max `6`, `maxGeneratedStrategies` default `12` max `32`, `maxEvaluatedCombinations` default/ceiling `256`), performs deterministic cardinality-ordered bitmask/lexicographic subset enumeration with immediate pruning on `incompatibleWith`, `dependsOn`, and single-dollar upfront `household-cash` sum, delegates all candidate evaluation verbatim to `evaluateCompositeStrategiesTx`, and unconditionally emits `optimalityClaim: "bounded_enumerated_candidates_only"`, explicit `rankingBasis` (never `"recommended"`), and exact `searchSpaceSummary` (`INV-0009-07`).

Calculation impact: None (0-cent delta on all existing calculators, forecasts, and conformance groups; strictly additive read-only operation, conformance group, walkthrough section, documentation, and Go SDK generation).
