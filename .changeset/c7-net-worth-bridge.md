---
"planfi-cli": minor
---

Implement the exact-cent `(*Household).NetWorthBridge` waterfall attribution engine (`NetWorthBridge/v1`) across both date mode (`fromDate`/`toDate` with optional real estate market value overrides) and saved-close mode (`fromCloseMonth`/`toCloseMonth` reading persisted `VersionedEnvelope[MonthlyClose]` records from `v1/monthlyclose`), decomposing `(fromDate, toDate]` into `netCashSavings`, `marketReturn` (with dividend/interest/price breakdown), `debtPrincipalPaydown`, `assetValuationDelta`, `taxesAndFees` (cash taxes, cash fees, escrow taxes, brokerage commissions), and `unexplainedResidual` with deterministic sleeve `residualBreakdown` (`cash`, `fx`, `investments`, `debt`, `assets`) and strict completeness semantics (`#924`, slice of `#778`).

Calculation impact: None for existing operations (0-cent replay delta on Budget, Review, PortfolioPerformance, and Invest forecasts). Adds additive read-only exact-cent net worth bridge attribution reusing `householdBalanceSheetAsOfTx`, `currency_report.go`, `cash_calendar.go`, `lender_loan.go`, `mortgage_escrow.go`, and brokerage activity primitives verified against C7 Worked Cases 2A, 2B, and 2C.
