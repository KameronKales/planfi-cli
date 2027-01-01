---
"planfi-cli": minor
---

Wire `ClosePolicy` `reportingTimezone` cutoffs, closed 6-state `sloStatus`, and atomic idempotent standing-authorized `CloseMonth` into `monthly-close-status` and `close-month`, and register `save-close-policy`, `get-close-policy`, and `archive-close-policy` CLI operations with Draft 2020-12 schemas and standing-auth self-escalation protection (`#1178`).

Calculation impact: Existing raw C7 `monthly-close-status` and `close-month` callers that omit `applyClosePolicy`, `idempotent`, `asOfInstant`, and `standingAuth` preserve 100% backward-compatible 6-gate behavior and exact-cent balance-sheet values with zero numerical changes. When `applyClosePolicy: true` or `standingAuth` is supplied with an active `ClosePolicy`, evaluation instants map deterministically to civil dates via `ClosePolicy.ReportingTimezone` (embedded `time/tzdata`), enforce `earliestEligibleDay` cutoffs and A2 `financial_completeness` blocking gates, emit closed 6-state `sloStatus`, and record `$0.00` usage in `(grantId, monthly_close, periodKey)` without altering balance-sheet arithmetic (Case F1 closes at exact `$98,765.44`; Case F2 confirms budget overruns, sweep recommendations, and mandate warnings remain non-blocking while missing material evidence blocks close).
