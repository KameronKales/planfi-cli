---
"planfi-cli": minor
---

Wire per-class transactional standing-authorization materiality hooks, evidence-minting sub-guards (`ingest-normalized-batch.coverageUpdate` and `apply-merchant-rules` `ruleIds`/`scope:"all"`), optional `standingAuth` request schemas across the 8 allowlisted routine maintenance operations, and full failing-gate writer-spy invariance verification (#1177).

Calculation impact: None for existing manual unscoped callers (100% equivalence preserved across all 8 operations). Under opt-in host-scoped standing authorization, per-class materiality checks evaluate exact-cent gross balance-sheet deltas (`computeGrossBalanceSheetDelta`), exact-cent gross ingested payload/transfer leg residuals, and exact `math/big.Rat` half-even held-position quote deltas inside the write transaction, rolling back atomically on limit breach or unknown valuations (`materiality_impact_unknown`).
