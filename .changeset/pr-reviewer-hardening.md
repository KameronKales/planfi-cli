---
"planfi-cli": patch
---

Harden recent v1 operations and SDK clients from independent adversarial PR review:
- Preserve valuation history and native-statement snapshot metadata in `ArchiveInvestmentAccount` via `writeInvestmentSnapshot`.
- Enforce `ErrRevisionConflict` before idempotent no-op returns in `SetBillOverride` and attach `not_found` / RFC 6901 `error.pointer` codes.
- Validate `NaN`/`Inf` and option bounds (`equityAllocation`, `cashFraction`, `cashAnnualRealReturn`, `annualFee`) with RFC 6901 pointers in `planning.Backtest`.
- Emit `/category` pointer for invalid `SaveManualPosting` categories and block resurrecting voided postings or overwriting loan/transfer-linked postings.
- Exclude owned transfers and post-`asOf` postings in `BillVariance`.
- Guard Node.js `EPIPE`, non-JSON output, timeouts, and leading-dash operation names in the TypeScript and Python SDKs.

Calculation impact: Existing valid calculations are unchanged. Out-of-range backtest options, stale no-op bill overrides, voided manual posting edits, and post-`asOf`/transfer bill-variance matches are now rejected or excluded as documented.
