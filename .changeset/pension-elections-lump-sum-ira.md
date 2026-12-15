---
"planfi-cli": minor
---

Extend `planning.ComparePensionElections` with Traditional IRA lump-sum rollover simulation (`lump_sum_ira_rollover`) and per-annuity `lumpSumComparison` (`preTaxImpliedIrrBps`, `iraReplicationReturnBps`, `cumulativePreTaxBreakEvenAge`, `lumpSumDepletionAge`/`Year`, `terminalIraBalanceIfMatched`, `terminalIraAfterTaxBequestIfMatched`, `afterTaxPvDeltaVsMatchedIra`) in `planning/pension_elections_lump_sum.go`, including IRC §402(c) tax-free rollover, SECURE 2.0 Table II (>10 yr younger sole spouse) and Table III RMDs, IRC §408(d)(3)(C) spousal rollover treat-as-own, exact cent binary-search gross-up to match benchmark after-tax cash flows, deterministic 200-iteration bisection IRR with negative-IRR and out-of-range null handling, and extreme-longevity depletion tracking.

Calculation impact: Additive lump-sum Traditional IRA rollover and per-annuity IRR/depletion metrics on the new read-only `planning.ComparePensionElections` API; zero changes to `internal/specialist/tax-rules-2026.json` and zero replay delta on existing forecasts, specialist calculators, or saved receipts under `rulesVersion: "2026.7"`.
