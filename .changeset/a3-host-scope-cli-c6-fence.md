---
"planfi-cli": minor
---

Implement irreversible host-bound standing authorization scoping (`Household.WithStandingAuthorizationScope` with single-sampled `EvalInstant` clock and Layer 2 `household.Store` collection fence), `StandingAuthContext`, paired CLI global flags `--standing-auth-actor` and `--standing-auth-as-of <YYYY-MM-DD|RFC3339>`, and standing-authorized C6 `CommitChangeProposal` restricted strictly to `advisor-contact` with atomic `$0.00` usage recording and `prohibited_evidence_minting` denial on `document-ref` (slice `#1176` of capability `#930`).

Calculation impact: None. Governance write-fencing, host-clock resolution, and proposal commit authorization only; all existing financial formulas, projections, tax calculations, and manual `approvedBy` proposal workflows are unchanged.
