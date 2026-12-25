---
"planfi-cli": minor
---

Wire opt-in whole-household `financial_completeness` 7th gate (`MonthlyCloseGateFinancialCompleteness`) and `CompletenessSummary` (`MonthlyCloseCompletenessSummary`) into C7 `MonthlyCloseStatus` and `CloseMonth` (`planning/monthly_close_types.go`, `planning/monthly_close.go`, `internal/storage/copy.go`; `#1006`, slice of `#929`).

Calculation impact: Legacy callers omitting `includeCompleteness` and `requireFinancialCompleteness` (or setting both `false`) receive 100% byte-identical 6-gate results with `completenessSummary` omitted, and existing persisted 6-gate `MonthlyClose` v1 envelopes remain valid with zero storage migration. When opted in, `assessFinancialCompletenessTx` evaluates the month's `[monthStart, monthEnd]` window as of `asOf`, mapping `complete_reconciled` -> `pass`, `complete_with_authorized_exceptions` -> `pass` (default `allowAuthorizedExceptions=true`) or `fail` (`allowAuthorizedExceptions=false`), `policy_excluded` -> `not_applicable`, and any incomplete/unreconciled/ambiguous/stale/pending/unsupported state -> blocking `fail` (`requireFinancialCompleteness=true`, setting `canClose=false` and rejecting `CloseMonth` with `ErrInvalidInput` naming `financial_completeness`) or non-blocking advisory `warn` (`includeCompleteness=true` only).
