# Budget Package Guidelines

## Schedules, Cash & Completeness
- Keep missing opening cash explicitly distinct from known `$0.00` across daily calendars, monthly overviews, and linked Budget-to-Invest forecasts.
- Preserve exact month, billing-cycle, and weekday settlement boundary rules (`previous_weekday`, `next_weekday`, or unadjusted) when scheduling recurring bills, income, and card statements.
- Enforce optimistic concurrency (`revision_conflict`) on updates; never silently overwrite stale revisions.

## Reconciliation, Envelopes & Transfers
- Keep CSV/OFX bank statement reconciliation, correction history, and owned-account transfers atomic and idempotent on replay.
- Preserve category envelope priority allocation and target-funding order without mutating prior settled observations when a write fails.

## Focused Verification
```sh
go test ./internal/budget -count=1
go test ./cmd/planfi -run '^(TestBank|TestCard|TestEnvelope|TestBudget)' -count=1
```
