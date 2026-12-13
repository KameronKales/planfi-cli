---
"planfi-cli": minor
---

Add read-only `(*planning.Household).CompareCharitableGiving` brokerage lot and Traditional IRA/scenario hydration (`planning/charitable_giving_household.go`). Executes in a single read-only `h.db.View` transaction across memory, SQLite, and PostgreSQL stores with zero database mutations, hydrating open long-term (>1 year, enforcing Case F3 exact 1-year boundary) appreciated taxable brokerage lots at same-day `asOf` saved quotes via `readDatedQuotes` and `shareValueAtUnitPrice` with structured `CharitableHouseholdDiagnostic` entries (`archived_account`, `short_term_lot_excluded`, `loss_lot_excluded`, `missing_quote`, `stale_quote`, `future_quote`, `missing_cost_basis`, `untracked_holding`, `undated_account`) and explicit `valuationStatus: "incomplete"` / `eligibleAppreciatedFmv.known: false` completeness reporting, plus optional saved Traditional IRA (`iraAccountIds`) and scenario (`scenarioId`) filing status, owner birth-date, and prior-December-31 balance hydration.

Calculation impact: Strictly additive to `(*planning.Household).CompareCharitableGiving`; zero existing forecast, specialist, tax-rule, or saved receipt outputs change under `rulesVersion: "2026.7"`.
