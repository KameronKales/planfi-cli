---
"planfi-cli": patch
---

Add deterministic 10-year synthetic SQLite household scale benchmarks (`BenchmarkScale*`) and a regression smoke test (`TestScaleHouseholdSmoke`) covering `verify-household`, `household-state`, `budget-month`, `bill-variance`, `household-opportunity-brief`, and `planfi review --html`, and remove quadratic bottlenecks uncovered at 10-year scale:

- Exclude multi-year bank ledger records (`@bank/*`, `@bank-*`) from the 1,000-record Budget schedule cap and its per-insert full-table scan in `internal/budget/store.go`, and amortize audit-sequence lookups across multi-row `ImportBankStatement` writes via `budget.NewBankBatch`.
- Pre-bucket bank postings and transfers by `YYYY-MM` in `internal/budget/plan.go` so 120-month `forecast()` runs in `O(M + B)` instead of `O(M * B)`, and short-circuit `availability()` when no credit cards exist.
- Pre-index scheduled postings and pre-parse dates/lowercase names in `planning/bill_variance.go` (`billVarianceRangeWithPlan`).
- Cache prepared SQLite statements per transaction in `internal/storage/sql_records.go`.

Calculation impact: None. All optimizations are strictly behavior-preserving, verified by `go test ./...`, `go test -race ./internal/budget ./planning`, and the financial conformance suite (`examples/financial-cases/check_conformance.py`).
