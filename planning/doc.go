// Package planning provides the typed Go API for PlanFi forecasts and saved
// households. It uses the same financial engines and household store as the CLI.
//
// # Forecast a supplied plan
//
// Pass a [Plan] and a month count to [Forecast]. Each [MonthBalance] contains
// the balances for one month, starting with the opening balances at month zero.
// [ForecastDocument] accepts the same plan as JSON. Generated types such as
// [Stocks] and [Cash] describe sections of a Plan. Choose the sections that
// apply to your household.
//
// # Work with a saved household
//
// Use [Open] for a database or [WithStore] for an application-supplied store.
// A [Household] owns that connection. Close it when finished. Use
// [Household.MonthlyBudget] for dated Budget balances and [Household.Forecast]
// for saved scenarios with local quotes and linked Budget cash.
//
// # Find methods by domain
//
//   - Forecasts: [Forecast], [ComparePlansWithOptions], [ReplayForecast].
//   - Scenarios and reviews: [Household.CreateScenario], [Household.ForecastWithReceipt].
//   - Budget and cash calendar: [Household.MonthlyBudget], [Household.CashCalendar].
//   - Bank statements and reconciliation: [Household.ImportBankStatement], [Household.BankReconciliations].
//   - Category envelopes: [Household.CategoryEnvelopes], [Household.CategorySpendingPlan].
//   - Brokerage and portfolio: [Household.PostBrokerageTrade], [Household.PortfolioPerformance].
//   - Quotes: [Household.SaveQuotes].
//   - Loans and reimbursements: [Household.LoanRegister], [Household.ReimbursementClaims].
//   - Multi-currency: [Household.SetReportingCurrency], [Household.HouseholdCurrencyReport].
//
// # Read money and observations
//
// Construct exact whole-cent [USD] amounts with [USDFromCents] or [ParseUSD].
// For a [Balance] or another [Observation], check both returns of
// [Observation.Value] before displaying the amount. A known zero is a balance.
//
// # Replay a result and inspect errors
//
// [Household.ForecastWithReceipt] captures the projection inputs and rows in a
// [ForecastReceipt]. Use [ReplayForecast] to verify them offline.
// Use [errors.Is] with [ErrInvalidInput] or [ErrRevisionConflict] to classify
// errors. [InputPointer] identifies the affected JSON field when available.
package planning
