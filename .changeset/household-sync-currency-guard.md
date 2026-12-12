---
"planfi-cli": patch
---

Add optional `expectedCurrency` optimistic concurrency guard to `(*Household).SetReportingCurrency` (`ops set-reporting-currency`), returning `ErrRevisionConflict` (`revision_conflict` at `/expectedCurrency`) without mutating state when stale while preserving unconditional overwrites when omitted, and add the offline multi-domain synchronization guide (`docs/household-sync.md`).

Calculation impact: None (no financial calculation changes; `SetReportingCurrency` only adds an optional precondition check before writing the reporting currency setting and stores identical records).
