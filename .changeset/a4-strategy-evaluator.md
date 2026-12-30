---
"planfi-cli": minor
---

Implement single-snapshot read-only `(*Household).EvaluateCompositeStrategies` and internal `evaluateCompositeStrategiesTx` in `planning/strategy_evaluate.go` (`#1204`, slice of `#943` / `ADR-0009`): evaluates competing multi-domain `CompositeStrategy` bundles inside one `h.db.View` snapshot, wires non-additive federal ordinary cash-tax feedback (`taxPaidFromResourceRef`) into the generic single-dollar resource ledger (Worked Case 3 `$5,700.00` vs `$5,800.00` deficit `$100.00`), computes canonical baseline summaries, exact-cent baseline and pairwise tradeoffs, and deterministic 1-based rank with explicit `rankingBasis` (omitting any `recommended` label), while verifying end-to-end `kind`-invariance (`INV-0009-01`), negative-control rejections, and zero storage writes via writer-spy (`INV-0009-05`, `INV-0009-06`).

Calculation impact: None (0-cent delta on all existing calculators and forecasts; strictly additive read-only multi-strategy orchestration in `planning/` reusing `extractCandidateActionsTx`, `evaluateStrategyTaxAndBuckets`, `evaluateStrategyResourceConstraints`, and `stateSummaryTx` with exact integer-cent arithmetic, zero `float64`, zero `action.Kind` branching, and zero storage migrations).
