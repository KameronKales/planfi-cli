---
"planfi-cli": minor
---

Add one-step monthly envelope funding operations (`preview-envelope-funding` and `apply-envelope-funding`) and matching Go methods (`Household.PreviewEnvelopeFunding` and `Household.ApplyEnvelopeFunding`) to fund underfunded category envelopes atomically from unassigned cash using saved monthly USD category spending targets.

Calculation impact: Computes each category's monthly requirement as `max(0, target - (currentBalance + monthNetOutflows))` so mid-month spending does not trigger double-funding on subsequent paychecks, respects `cardPaymentReserve` and backdated `laterAssignmentLimit` invariants, supports `"priority"` (default) and fail-closed `"fail"` shortfall policies, and enforces optimistic concurrency via `expectedRevisions`.
