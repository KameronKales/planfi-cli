---
"planfi-cli": minor
---

Add C7 `MonthlyClose/v1` Go domain contracts (`MonthlyCloseSchemaVersion`, `MonthlyClose`, `MonthlyCloseBalanceSheet`, `MonthlyCloseBalanceSheetSleeve`, `MonthlyCloseBalanceSheetAccount`, `MonthlyCloseGateResult`, `MonthlyCloseSweepSummary`, `MonthlyCloseMandateSummary`, `MonthlyCloseReviewSummary`, `MonthlyCloseStatusRequest`, `MonthlyCloseStatusResult`, and `CloseMonthRequest`) with strict `contractjson.Object` validation and `ValidateNoSecretMaterial` secret scanning, plus the shared canonical read-only exact-cent `householdBalanceSheetAsOfTx` engine across cash (`ReconcileMonth`-anchored Budget cash, bank/card registers, multi-currency native accounts, transfers in transit, and lender escrow), investments, lender loans, real estate (strictly from `realEstateMarketValues`, never substituting purchase price), and `OtherAssets` (preserving explicit known `$0.00`) (`#919`, slice of `#778`).

Calculation impact: None for existing operations (0-cent replay delta on Budget, Review, CurrencyReport, and Invest forecasts; 907/907 conformance cases pass unchanged). Adds the additive read-only `householdBalanceSheetAsOfTx` exact-cent integer valuation helper verified against C7 Worked Case 2A (`$281,500.00` opening and `$286,850.00` closing net worth across all five sleeves).
