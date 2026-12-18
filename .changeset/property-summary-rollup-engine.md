---
"planfi-cli": minor
---

Add the read-only single-snapshot `(*planning.Household).PropertySummary` rollup engine uniting §121/§1016 cost basis and redacted `capital_improvement` documents (never exposing raw `DocumentRef.uri`), deed and linked C2 documents, C1 `OwnershipEdge` titling and resolved `HouseholdEntity` display details, deduplicated mortgages/escrow/YTD disbursements and elapsed-month PMI expiry, exact integer-cent recurring bill annualization with sum-then-divide monthly equivalents, transitive `card:` -> `SavedCard.AutopayAccountID` payment plumbing, and all 12 deterministically sorted completeness gap codes (slice 6 of capability `#774`, `#810`).

Calculation impact: Purely additive read-only query; zero replay delta on all existing budgets, forecasts, reviews, loans, and real estate projections. Exact integer-cent arithmetic (`planning.USD`, `checkedAdd64`, `checkedMul64`) with `roundHalfAwayFromZero` sum-then-divide for overall and per-category monthly equivalents, and elapsed calendar-month subtraction (`calendarMonthsBetween(loan.Date, asOf) >= loan.PMI.Months`) driving `activeMonthlyPMIUsd` to observable `$0.00`. All existing decision conformance cases, negative controls, and peer benchmarks remain unchanged.
