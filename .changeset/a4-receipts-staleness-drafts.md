---
"planfi-cli": minor
---

Add cryptographically bound `StrategyEvaluationReceipt/v1`, fail-closed `(*Household).CheckStrategyStaleness`, and opt-in (`includeDecisionDrafts: false` default) C6 `DecisionRecord` draft emission wired into `(*Household).EvaluateCompositeStrategies` (`#1205`, slice of `#943` / `ADR-0009`): binds `actionCatalogDigest`, per-strategy `strategyDigests`, full `evaluationContext`, `boundRevisions`, `householdStateDigest`, and `integrityDigest` via `canonicalReceiptJSON` (`INV-0009-04`); verifies all digests fail-closed with `ErrInvalidInput` (`receipt_integrity_mismatch`) for both supplied and re-extracted actions inside one read-only `h.db.View` snapshot before classifying `fresh`, `stale`, or `invalidated` (`strategy_now_infeasible`, `action_window_expired`, `bound_record_archived`); and verifies opt-in C6 `DecisionRecord` drafts pass `SaveDecisionRecord` verbatim while conferring zero execution or standing authorization (`INV-0009-06`).

Calculation impact: None (0-cent delta on all existing calculators and forecasts; strictly additive read-only receipt, staleness verification, and opt-in C6 proposal draft construction in `planning/` reusing `canonicalReceiptJSON`, `BaselineBoundRevision`, `DecisionRecord`/`SaveDecisionRecord`, and `evaluateCompositeStrategiesTx` with zero storage migrations and zero storage writes).
