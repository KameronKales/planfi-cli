package cli

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	inputcli "github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/validation"
	"github.com/KameronKales/planfi-cli/planning"
)

type forecastValidation struct {
	Valid  bool                    `json:"valid"`
	Months int                     `json:"months"`
	Notes  []planning.ForecastNote `json:"notes"`
}

type operationInfo struct {
	Name            string `json:"name"`
	Domain          string `json:"domain"`
	Description     string `json:"description"`
	HouseholdAccess string `json:"householdAccess"`
	DeprecatedFor   string `json:"deprecatedFor,omitempty"`
}

type operationDefinition struct {
	operationInfo
	input, output reflect.Type
}

func operation[I, O any](domain, name, description, access string) operationDefinition {
	return operationDefinition{operationInfo{Name: name, Domain: domain, Description: description, HouseholdAccess: access}, reflect.TypeFor[I](), reflect.TypeFor[O]()}
}

func deprecatedOperation[I, O any](domain, name, canonical, description, access string) operationDefinition {
	def := operation[I, O](domain, name, description, access)
	def.DeprecatedFor = canonical
	return def
}

type operationDispatcher func(ctx context.Context, path, op string, raw []byte) (any, error, bool)

var (
	registeredDispatchers  []operationDispatcher
	customOperationSchemas = map[string]func(schema, bool){}
)

// registerOperation registers a typed CLI operation from a domain or feature file's init()
// without requiring edits to the central operationDefinitions slice in cli/ops_schema.go.
func registerOperation(def operationDefinition) {
	for _, existing := range operationDefinitions {
		if existing.Name == def.Name {
			panic(fmt.Sprintf("duplicate cli operation registration: %s", def.Name))
		}
	}
	operationDefinitions = append(operationDefinitions, def)
}

// registerOperationDispatcher registers a typed operation handler from a domain or feature
// file's init() without requiring edits to cli/ops.go.
func registerOperationDispatcher(fn operationDispatcher) {
	if fn != nil {
		registeredDispatchers = append(registeredDispatchers, fn)
	}
}

// registerOperationSchema registers a Draft 2020-12 contract schema refiner for an operation
// from a feature file's init() without requiring edits to cli/ops_schema.go.
func registerOperationSchema(name string, fn func(schema, bool)) {
	if name == "" || fn == nil {
		return
	}
	customOperationSchemas[name] = fn
}

// The catalog contains the JSON document operations. Catalog (also list), schema, example
// and examples take command-line arguments and never consume an input document.
var operationDefinitions = []operationDefinition{
	operation[planning.ReportingCurrency, planning.ReportingCurrency]("currency", "set-reporting-currency", "Set the currency in which the household sees its budget and net worth.", "write"),
	operation[planning.SaveExchangeRatesRequest, planning.SaveExchangeRatesResult]("currency", "save-exchange-rates", "Store dated exchange-rate observations in either direction.", "write"),
	operation[planning.SaveCurrencyBudgetRecordsRequest, planning.SaveCurrencyBudgetRecordsResult]("currency", "save-currency-budget-records", "Record native account openings, spending, transfers and monthly targets.", "write"),
	operation[planning.HouseholdCurrencyReportRequest, planning.HouseholdCurrencyReport]("currency", "household-currency-report", "Show household net worth at closing rates and spending at posting-date rates.", "read"),
	operation[planning.BankRegisterChangesRequest, planning.BankRegisterChangesResult]("bank", "bank-register-changes", "Read a bank register snapshot or changed postings and removed IDs since an account cursor.", "read"),
	operation[scenarioRevisionRequest, planning.ScenarioInfo]("scenarios", "archive-scenario", "Archive a saved scenario at its observed revision.", "write"),
	operation[planning.CashCalendarPeriod, planning.CashCalendar]("budget", "budget-calendar", "Read daily cash, dated postings and reserve breaches from one saved household.", "read"),
	operation[planning.BillVarianceRequest, planning.BillVarianceReport]("budget", "bill-variance", "Compare scheduled Budget bills against matched actual bank postings over one or more months, detecting unmatched recurring debits and price drift.", "read"),
	operation[monthRequest, planning.BudgetMonth]("budget", "budget-month", "Read scheduled calendar flows, covered balances and reconciliation.", "read"),
	operation[struct{}, planning.BudgetRecords]("budget", "list-budget-records", "Read opening cash, scheduled entries and their revisions.", "read"),
	deprecatedOperation[struct{}, planning.BudgetRecords]("budget", "budget-records", "list-budget-records", "Read opening cash, scheduled entries and their revisions.", "read"),
	operation[planning.Education529ComparisonRequest, planning.Education529ComparisonResult]("forecast", "compare-529-funding", "Project 529 education funding (with statutory K-12 annual and $10,000 lifetime student-loan caps) and compare a SECURE 2.0 Roth IRA rollover against a full non-qualified liquidation, inline or from a saved household 529 account.", "read"),
	operation[planning.Education529SuperfundingRequest, planning.Education529SuperfundingResult]("forecast", "plan-529-superfunding", "Evaluate a Form 709 5-year IRC §529(c)(2)(B) superfunding election (single donor or gift-splitting married couple), remaining annual gift exclusions for years 1-5, and IRC §529(c)(4)(C) estate inclusion schedule on donor death.", "none"),
	operation[planning.HealthcareBridgeRequest, planning.HealthcareBridgeResult]("forecast", "compare-healthcare-bridge", "Compare pre-65 ACA Marketplace versus COBRA-first healthcare bridges, pre-reconciliation cash sufficiency, and MAGI subsidy cliff and phase-out surtax sensitivity, inline or from a saved household scenario.", "read"),
	operation[planning.HSAStrategyComparisonRequest, planning.HSAStrategyComparisonResult]("forecast", "compare-hsa-strategy", "Compare paying qualified medical expenses from an HSA today versus paying out-of-pocket and investing the HSA for deferred reimbursement, inline or from a saved household.", "read"),
	operation[planning.InheritedIRARequest, planning.InheritedIRAResult]("forecast", "compare-inherited-ira", "Compare inherited Traditional and Roth IRA minimum_only, level_10_year, and lump_sum_year_10 distribution schedules under final Treas. Reg. §1.401(a)(9)-5, inline or from a saved household IRA.", "read"),
	operation[comparePlansRequest, planning.DecisionComparison]("forecast", "compare-plans", "Compare two supplied plans and their historical retirement outcomes.", "none"),
	operation[planning.RetirementStrategyRequest, planning.RetirementStrategyResult]("forecast", "compare-retirement-strategy", "Compare multi-year tax-aware retirement drawdown strategies, withdrawal ordering, Roth conversion ladders, RMDs, Social Security taxation, and IRMAA/ACA cliffs, inline or from a saved household scenario.", "read"),
	operation[planning.RothConversionComparisonRequest, planning.RothConversionComparisonResult]("forecast", "compare-roth-conversions", "Compare single-year Roth conversion candidates against federal ordinary brackets, Marketplace 400% FPL cliff and Medicare IRMAA tiers.", "read"),
	operation[compareScenariosRequest, planning.ForecastComparison]("scenarios", "compare-scenarios", "Compare two saved scenarios over the same horizon.", "read"),
	operation[scenarioRequest, scenarioRevisionRequest]("scenarios", "create-scenario", "Create an investment scenario with a canonical plan.", "write"),
	operation[editScenarioRequest, planning.ScenarioInfo]("scenarios", "edit-scenario", "Edit one plan field at the observed scenario revision.", "write"),
	operation[scenarioIDRequest, planning.Plan]("scenarios", "extract-scenario", "Export a plan with its current effective cash.", "read"),
	operation[planning.Plan, []planning.MonthBalance]("forecast", "forecast", "Project a supplied plan with bundled data.", "none"),
	operation[planning.Plan, planning.ForecastSummary]("forecast", "forecast-summary", "Summarize funding and liquidity for a supplied plan.", "none"),
	operation[forkScenarioRequest, planning.ScenarioInfo]("scenarios", "fork-scenario", "Create an independent alternative from a saved revision.", "write"),
	operation[scenarioIDRequest, planning.ScenarioRecord]("scenarios", "get-scenario", "Read a saved plan, revision and selected cash source.", "read"),
	operation[planning.BankJournalRequest, planning.BankJournal]("bank", "export-bank-journal", "Write a checked single-account deposit journal; use --text for hledger output.", "read"),
	operation[planning.BankReconciliationRequest, planning.BankReconciliation]("bank", "preview-bank-reconciliation", "Compare one owned account with its dated statement.", "read"),
	operation[planning.BankReconciliationRequest, planning.BankReconciliation]("bank", "finish-bank-reconciliation", "Confirm a zero-difference account statement and preserve the selected postings.", "write"),
	operation[planning.BankCorrectionHistoryRequest, []planning.BankCorrectionEvidence]("bank", "bank-correction-history", "Read the confirmed correction chain for a bank posting.", "read"),
	operation[bankDestinationRequest, []planning.BankReconciliation]("bank", "list-bank-reconciliations", "List completed statement receipts for an owned account.", "read"),
	deprecatedOperation[bankDestinationRequest, []planning.BankReconciliation]("bank", "bank-reconciliations", "list-bank-reconciliations", "List completed statement receipts for an owned account.", "read"),
	operation[planning.ManualPostingRequest, planning.AttributedBankPosting]("bank", "save-manual-posting", "Create or revise a manual cash or card transaction directly on the household ledger.", "write"),
	operation[planning.VoidManualPostingRequest, planning.DeletedRecord]("bank", "void-manual-posting", "Void a manual transaction at its observed revision.", "write"),
	operation[planning.MerchantRule, planning.MerchantRule]("bank", "save-merchant-rule", "Create, edit or disable a merchant category rule at its current revision.", "write"),
	operation[deleteEntryRequest, planning.DeletedRecord]("bank", "delete-merchant-rule", "Delete a merchant category rule at its observed revision.", "write"),
	operation[struct{}, []planning.MerchantRule]("bank", "list-merchant-rules", "List merchant category rules and their current revisions.", "read"),
	deprecatedOperation[struct{}, []planning.MerchantRule]("bank", "merchant-rules", "list-merchant-rules", "List merchant category rules and their current revisions.", "read"),
	operation[planning.LenderLoan, planning.LenderLoan]("loans", "save-lender-loan", "Save a dated opening principal for a lender loan.", "write"),
	operation[deleteEntryRequest, planning.LenderLoan]("loans", "archive-lender-loan", "Archive a lender loan at its observed revision while retaining its register history.", "write"),
	operation[planning.ListLenderLoansRequest, []planning.LenderLoan]("loans", "list-lender-loans", "List saved lender loans sorted by ID, hiding archived loans unless includeArchived is true.", "read"),
	operation[planning.EscrowDisbursement, planning.EscrowDisbursement]("loans", "record-escrow-disbursement", "Record a servicer payment from restricted mortgage escrow.", "write"),
	operation[planning.RecordLoanPaymentRequest, planning.AttributedBankPosting]("loans", "record-loan-payment", "Apply reviewed principal and interest to an existing bank debit.", "write"),
	operation[planning.SaveReimbursementClaimRequest, planning.SavedReimbursementClaim]("loans", "save-reimbursement-claim", "Save a third-party claim against a checking purchase and its reviewed repayments and write-offs.", "write"),
	operation[planning.ReimbursementClaimsRequest, planning.ReimbursementClaimsReport]("loans", "list-reimbursement-claims", "Review outstanding claims, actual repayments and household cost at a dated close.", "read"),
	deprecatedOperation[planning.ReimbursementClaimsRequest, planning.ReimbursementClaimsReport]("loans", "reimbursement-claims", "list-reimbursement-claims", "Review outstanding claims, actual repayments and household cost at a dated close.", "read"),
	operation[planning.LoanRegisterRequest, planning.LoanRegisterReport]("loans", "get-loan-register", "Inspect dated payments, outstanding principal and cash less this loan.", "read"),
	deprecatedOperation[planning.LoanRegisterRequest, planning.LoanRegisterReport]("loans", "loan-register", "get-loan-register", "Inspect dated payments, outstanding principal and cash less this loan.", "read"),
	operation[planning.CompareDebtPayoffRequest, planning.CompareDebtPayoffReport]("loans", "compare-debt-payoff", "Compare minimums-only, avalanche and snowball debt payoff schedules across selected saved or inline loans.", "read"),
	operation[planning.CompareDebtVsInvestRequest, planning.CompareDebtVsInvestReport]("loans", "compare-debt-vs-invest", "Compare paying extra cash toward debt first (after-tax avalanche) vs investing extra cash immediately with LTCG tax and optional deductible debt interest.", "read"),
	operation[planning.MortgageRefinanceRequest, planning.MortgageRefinanceResult]("loans", "compare-mortgage-refinance", "Compare keeping an existing mortgage against a quoted refinance offer across break-even, horizon and payoff dates.", "read"),
	operation[planning.AttributeBankPostingRequest, planning.AttributedBankPosting]("bank", "attribute-bank-posting", "Replace category allocations for an observed purchase or refund at its current revision.", "write"),
	operation[planning.EnvelopePrioritiesRequest, planning.EnvelopePrioritiesResult]("envelopes", "quote-envelope-priorities", "Split available household cash across dated envelope targets in the supplied priority order.", "read"),
	operation[planning.EnvelopeTargetRequest, planning.EnvelopeTargetQuote]("envelopes", "quote-envelope-target", "Quote monthly assignments from available cash to a category before a dated target.", "read"),
	operation[planning.SaveCategorySpendingTargetRequest, planning.CategorySpendingPlanReport]("envelopes", "save-category-spending-target", "Set or clear a monthly category spending target without assigning cash.", "write"),
	operation[planning.DeleteCategorySpendingTargetRequest, planning.CategorySpendingPlanReport]("envelopes", "delete-category-spending-target", "Delete a monthly category spending target at its observed revision.", "write"),
	operation[planning.CategorySpendingPlanRequest, planning.CategorySpendingPlanReport]("envelopes", "category-spending-plan", "Compare a monthly target with posted net spending and its month-end funded balance.", "read"),
	operation[planning.EnvelopeRequest, planning.EnvelopeReport]("envelopes", "category-envelopes", "Read household cash, unassigned cash and category balances as of a date.", "read"),
	operation[planning.CategoryMove, planning.EnvelopeReport]("envelopes", "move-category-funds", "Assign available cash, release it or move it between categories without a bank posting.", "write"),
	operation[planning.InvestableSurplusRequest, planning.InvestableSurplusResult]("budget", "investable-surplus", "Quote a one-time transfer to a named brokerage through a chosen date, optionally capped by a funding account with the first feasible date for a target.", "read"),
	operation[planning.SpendingChoicesRequest, planning.SpendingChoicesResult]("budget", "compare-retirement-spending", "Compare annual spending options against every monthly cash reserve and spending requirement of one saved household scenario.", "read"),
	operation[planning.RetirementSpendingBaselineRequest, planning.RetirementSpendingBaselineResult]("budget", "retirement-spending-baseline", "Estimate annual retirement spending from named categories and reconciled bank accounts across complete months.", "read"),
	operation[planning.CategorySpendingRequest, planning.CategorySpendingReport]("envelopes", "category-spending", "Reconcile posted purchases, refunds and net spending by category for one month.", "read"),
	operation[struct{}, []planning.BankTransfer]("bank", "list-bank-transfers", "Read paired and pending transfers with their observed account movements.", "read"),
	deprecatedOperation[struct{}, []planning.BankTransfer]("bank", "bank-transfers", "list-bank-transfers", "Read paired and pending transfers with their observed account movements.", "read"),
	operation[planning.BankStatementRequest, planning.BankStatementResult]("bank", "import-bank-statement", "Apply a reviewed USD bank or credit-card statement in OFX/QFX, built-in institution CSV preset, or mapped CSV and explicitly confirmed corrections atomically.", "write"),
	operation[planning.BankStatementRequest, planning.BankStatementResult]("bank", "preview-bank-statement", "Preview bank and credit-card postings in OFX/QFX, built-in institution CSV preset, or mapped CSV, schedule matches, unresolved row identities, conflicts and bank correction evidence.", "read"),
	operation[planning.InventoryRebalanceRequest, planning.InventoryRebalanceResult]("brokerage", "rebalance-with-accounts", "Preview an allocation and account-specific trades using selected statement revisions.", "read"),
	operation[planning.ScreenTaxLossHarvestingRequest, planning.ScreenTaxLossHarvestingResult]("brokerage", "screen-tax-loss-harvesting", "Screen active taxable brokerage lots for gross unrealized losses at same-day saved quotes and 30-day lookback same-symbol purchases across the household.", "read"),
	operation[planning.EvaluateTaxLossHarvestingRequest, planning.EvaluateTaxLossHarvestingResult]("brokerage", "evaluate-tax-loss-harvesting", "Compute cent-exact 2026 federal tax-loss harvesting benefit (IRC §1222 netting, $3,000/$1,500 MFS cap, §1212 carryforward, 3.8% NIIT, and §1091 wash-sale treatment).", "read"),
	operation[investmentAccountLookup, []planning.InvestmentAccountDetail]("brokerage", "list-investment-valuations", "Read retained statement revisions and corrections for one named account.", "read"),
	deprecatedOperation[investmentAccountLookup, []planning.InvestmentAccountDetail]("brokerage", "investment-valuations", "list-investment-valuations", "Read retained statement revisions and corrections for one named account.", "read"),
	operation[planning.BrokerageStatementRequest, planning.BrokerageStatementResult]("brokerage", "import-brokerage-statement", "Atomically batch-import reviewed taxable USD brokerage trades, dividends/DRIP, sweep interest, and opening lots from OFX/QFX INVSTMTMSGSRSV1 (1.x SGML or 2.x XML), a built-in institution CSV preset (fidelity, vanguard, schwab, auto), or mapped CSV with IRC section 1012 tax-lot relief, SECLIST resolution, INVPOSLIST position reconciliation, and idempotent deduplication.", "write"),
	operation[planning.BrokerageStatementRequest, planning.BrokerageStatementResult]("brokerage", "preview-brokerage-statement", "Preview taxable USD brokerage activities and opening tax lots from OFX/QFX INVSTMTMSGSRSV1 (1.x SGML or 2.x XML), a built-in institution CSV preset (fidelity, vanguard, schwab, auto), or mapped CSV with IRC section 1012 tax-lot relief (spec_id default or opt-in fifo/lifo/hifo), SECLIST resolution, INVPOSLIST position reconciliation, missing-reference review, duplicates, conflicts, and explicit unsupported-row exclusions.", "read"),
	operation[planning.PostBrokerageInterestRequest, planning.InvestmentAccountDetail]("brokerage", "post-brokerage-interest", "Credit an actual positive USD bank-sweep interest payment to a taxable brokerage.", "write"),
	operation[planning.PostBrokerageSplitRequest, planning.InvestmentAccountDetail]("brokerage", "post-brokerage-split", "Apply a same-security split to all open lots in a taxable brokerage.", "write"),
	operation[planning.PostBrokerageDividendRequest, planning.InvestmentAccountDetail]("brokerage", "post-brokerage-dividend", "Post a USD dividend and optional linked same-day reinvestment.", "write"),
	operation[planning.BrokerageLotTransferRequest, planning.BrokerageLotTransferResult]("brokerage", "transfer-brokerage-lot", "Move a specific tracked equity lot in kind between the same owners’ taxable brokerages, preserving acquisition date and basis.", "write"),
	operation[planning.PostBrokerageTradeRequest, planning.InvestmentAccountDetail]("brokerage", "post-brokerage-trade", "Post a settled US equity purchase or specific-lot sale. A new sale receipt includes the acquisition date and holding term.", "write"),
	operation[planning.InvestmentFlow, planning.InvestmentFlow]("brokerage", "save-investment-flow", "Record one actual deposit, withdrawal or owned-account transfer by stable ID.", "write"),
	operation[planning.CurrencySecurityReportRequest, planning.CurrencySecurityReportResult]("brokerage", "currency-security-report", "Measure each security's performance using dated FX in the household reporting currency. Use --html for a private interactive file.", "read"),
	operation[planning.SecurityReportRequest, planning.SecurityReportResult]("brokerage", "security-report", "Filter and sort observed security performance. Use --html to write a private offline report.", "read"),
	operation[planning.PortfolioPerformanceRequest, planning.PortfolioPerformanceResult]("brokerage", "portfolio-performance", "Measure household returns with optional dated benchmark and per-security contribution reports.", "read"),
	operation[planning.InventoryForecastRequest, planning.InventoryForecastResult]("brokerage", "forecast-with-accounts", "Preview selected statements. Set brokerageAllocation.cashAnnualReturn to model settled cash separately. Copy sourceVersion to expectedSourceVersion to accept the reviewed sources.", "read"),
	operation[investmentAccountLookup, planning.InvestmentAccountDetail]("brokerage", "get-investment-account", "Open one household account by stable ID or exact display name.", "read"),
	operation[planning.InvestmentAccountFilter, planning.InvestmentInventory]("brokerage", "list-investment-accounts", "List matching account balances by institution, optionally as of a historical close.", "read"),
	operation[planning.SaveInvestmentAccountRequest, planning.InvestmentAccountDetail]("brokerage", "save-investment-account", "Save a dated account, optional USD holdings and a sourced native-currency valuation.", "write"),
	operation[archiveAccountRequest, planning.InvestmentAccountDetail]("brokerage", "archive-investment-account", "Archive an investment account at its observed revision while retaining historical valuations.", "write"),
	operation[planning.SaveHSAReceiptRequest, planning.HSAReceiptRecord]("brokerage", "save-hsa-receipt", "Create or update a saved HSA qualified medical expense receipt with IRC §223(d)(2) establishment-date validation and optimistic revision locking.", "write"),
	operation[planning.HSAReceiptFilter, []planning.HSAReceiptRecord]("brokerage", "list-hsa-receipts", "List saved household HSA qualified medical expense receipts sorted by ascending ID, hiding archived receipts by default.", "read"),
	operation[archiveAccountRequest, planning.HSAReceiptRecord]("brokerage", "archive-hsa-receipt", "Archive a saved household HSA qualified medical expense receipt at its observed revision.", "write"),
	operation[planning.SaveEquityGrantRequest, planning.EquityGrantRecord]("brokerage", "save-equity-grant", "Create or update a saved RSU, ISO, or ESPP household equity grant with optimistic revision locking.", "write"),
	operation[equityGrantIDRequest, planning.EquityGrantRecord]("brokerage", "get-equity-grant", "Read one saved household equity grant by stable ID, including archived grants.", "read"),
	operation[planning.EquityGrantFilter, []planning.EquityGrantRecord]("brokerage", "list-equity-grants", "List saved household equity grants sorted by ascending ID, hiding archived grants by default.", "read"),
	operation[archiveAccountRequest, planning.EquityGrantRecord]("brokerage", "archive-equity-grant", "Archive a saved household equity grant at its observed revision.", "write"),
	operation[planning.EquityCompProjectionRequest, planning.EquityCompProjectionResult]("brokerage", "project-equity-comp", "Project exact-cent 2026 federal tax and cash-flow impacts for RSU vests, ISO OBBBA AMT or qualifying sales, and ESPP IRC §423 dispositions from an inline or saved equity grant.", "read"),
	operation[planning.SaveRealEstatePropertyRequest, planning.RealEstatePropertyRecord]("loans", "save-real-estate-property", "Create or update a saved primary, rental, or converted real estate property with optimistic revision locking and optional LenderLoan validation.", "write"),
	operation[realEstatePropertyIDRequest, planning.RealEstatePropertyRecord]("loans", "get-real-estate-property", "Read one saved household real estate property by stable ID, including archived properties.", "read"),
	operation[planning.RealEstatePropertyFilter, []planning.RealEstatePropertyRecord]("loans", "list-real-estate-properties", "List saved household real estate properties sorted by ascending ID, hiding archived properties by default.", "read"),
	operation[archiveAccountRequest, planning.RealEstatePropertyRecord]("loans", "archive-real-estate-property", "Archive a saved household real estate property at its observed revision.", "write"),
	operation[planning.RealEstateProjectionRequest, planning.RealEstateProjectionResult]("loans", "project-real-estate", "Project exact-cent 2026 federal tax and net sale proceeds for primary residence IRC §121, 27.5-year residential rental MACRS and §1250 recapture, converted residences, and live linked LenderLoan payoff from an inline or saved property.", "read"),
	operation[planning.RMDScheduleRequest, planning.RMDScheduleResult]("forecast", "compare-rmd-schedule", "Compare annual RMDs with and without dated Qualified Charitable Distributions using inline accounts or saved household accounts and scenarios.", "read"),
	operation[planning.SocialSecurityClaimingRequest, planning.SocialSecurityClaimingResult]("forecast", "compare-social-security-claiming", "Compare single-worker, one-earner, and two-earner married Social Security lifetime benefits, spousal/survivor income and discounted payments by claiming date using inline inputs or a saved scenario.", "read"),
	operation[planning.SeededSpendingRequest, planning.SeededSpendingResult]("forecast", "simulate-spending-paths", "Sample repeatable paired monthly real returns and measure unpaid retirement spending.", "none"),
	operation[planning.PathSeverityRequest, planning.PathSeverityResult]("forecast", "assess-spending-paths", "Compare funding and unpaid spending across equally weighted real return paths.", "none"),
	operation[planning.BacktestRequest, planning.BacktestSummary]("forecast", "backtest", "Test retirement spending against historical monthly real returns using typed USD inputs.", "none"),
	operation[planning.CalculateRequest, planning.CalculateResult]("forecast", "calculate", "Validate and run a named PlanFi specialist calculator offline.", "none"),
	operation[planning.InvestmentTargetRequest, planning.InvestmentTargetResult]("forecast", "investment-target", "Find the minimum monthly deposit for an investment goal.", "none"),
	operation[listScenariosRequest, []planning.ScenarioInfo]("scenarios", "list-scenarios", "List active scenarios or include archived scenarios.", "read"),
	operation[planning.AccountCashRequest, planning.AccountCashForecast]("budget", "project-account-cash", "Project daily balances, transfers and reserve breaches by operating account.", "none"),
	operation[planning.CashCalendarRequest, planning.CashCalendar]("budget", "project-cash-calendar", "Project daily cash and reserve breaches from a supplied schedule.", "none"),
	operation[planning.ForecastReceipt, []planning.MonthBalance]("forecast", "replay-forecast", "Verify captured inputs and reproduce their monthly balances.", "none"),
	operation[planning.OpportunityBriefRequest, planning.OpportunityBriefResult]("scenarios", "household-opportunity-brief", "Read a snapshot-consistent, urgency-prioritized household opportunity brief with per-section completeness across available domains.", "read"),
	operation[planning.HouseholdChangesRequest, planning.HouseholdChangesResult]("scenarios", "household-changes", "Poll incremental multi-domain household changes since a prior HouseholdState snapshot.", "read"),
	operation[struct{}, planning.HouseholdState]("scenarios", "household-state", "Read deterministic revision markers across all household domains in one snapshot.", "read"),
	operation[struct{}, planning.HouseholdVerification]("scenarios", "verify-household", "Verify JSON payloads and cross-collection referential integrity across all household collections without mutating state.", "read"),
	operation[reviewRequest, planning.Review]("scenarios", "review", "Preview a dated household review.", "read"),
	operation[deleteEntryRequest, deletedEntry]("budget", "delete-entry", "Delete a scheduled Budget entry at its current revision.", "write"),
	operation[reconcileMonthRequest, planning.BudgetMonth]("budget", "reconcile-month", "Confirm or correct actual closing cash for a completed Budget month.", "write"),
	operation[saveQuotesRequest, []planning.QuoteObservation]("quotes", "save-quotes", "Save dated USD unit prices in one transaction.", "write"),
	operation[listQuotesRequest, []planning.QuoteObservation]("quotes", "list-quotes", "Read saved dated security quotes, optionally filtered by symbol.", "read"),
	operation[entryRequest, revisionReceipt]("budget", "save-entry", "Create or revise a scheduled Budget entry.", "write"),
	operation[planning.SavedBacktestRequest, planning.SavedBacktestResult]("scenarios", "saved-backtest", "Run rolling historical retirement backtesting against a saved scenario and its effective household inputs.", "read"),
	operation[savedForecastRequest, []planning.MonthBalance]("scenarios", "saved-forecast", "Project a saved scenario with its household inputs.", "read"),
	operation[savedReceiptRequest, planning.ForecastReceipt]("scenarios", "saved-forecast-receipt", "Capture portable forecast inputs. With selected accounts, expectedSourceVersion checks the sources you reviewed.", "read"),
	operation[savedForecastRequest, planning.ForecastSummary]("scenarios", "saved-forecast-summary", "Summarize funding and liquidity for a saved scenario.", "read"),
	operation[planning.SavedSpendingPathsRequest, planning.SavedSpendingPathsResult]("scenarios", "saved-spending-paths", "Run seeded sequence-of-returns stress tests against a saved scenario and its effective household inputs.", "read"),
	operation[planning.BillOverrideRequest, revisionReceipt]("budget", "set-bill-override", "Replace or clear one month's amount for a recurring direct-cash Budget bill.", "write"),
	operation[cashRequest, revisionReceipt]("budget", "set-opening-cash", "Create or revise dated opening cash.", "write"),
	operation[planning.BudgetCashRequest, planning.BudgetCashSelection]("scenarios", "use-budget-cash", "Inspect, link, copy or unlink Budget cash for a scenario.", "action-dependent"),
	operation[planning.Plan, forecastValidation]("forecast", "validate-forecast", "Check a supplied plan and projection horizon without calculating balances.", "none"),
}

var operationDomains = []string{"bank", "brokerage", "budget", "currency", "envelopes", "forecast", "loans", "quotes", "scenarios"}

var operationAccessModes = []string{"none", "read", "write", "action-dependent"}

type catalogFilter struct {
	Domain            string
	Access            string
	Search            string
	ExcludeDeprecated bool
}

func listOperations(filter catalogFilter) []operationInfo {
	items := make([]operationInfo, 0, len(operationDefinitions))
	search := strings.ToLower(filter.Search)
	for _, op := range operationDefinitions {
		if filter.Domain != "" && op.Domain != filter.Domain {
			continue
		}
		if filter.Access != "" && op.HouseholdAccess != filter.Access {
			continue
		}
		if filter.ExcludeDeprecated && op.DeprecatedFor != "" {
			continue
		}
		if search != "" && !strings.Contains(op.Name, search) && !strings.Contains(op.Domain, search) && !strings.Contains(strings.ToLower(op.Description), search) {
			continue
		}
		items = append(items, op.operationInfo)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Domain != items[j].Domain {
			return items[i].Domain < items[j].Domain
		}
		return items[i].Name < items[j].Name
	})
	return items
}

type schema = map[string]any

//go:embed operation_examples.json
var operationExamples []byte

var readOperationExamples = sync.OnceValues(func() (map[string]json.RawMessage, error) {
	var examples map[string]json.RawMessage
	err := json.Unmarshal(operationExamples, &examples)
	return examples, err
})

// A receipt carries the exact engine version, tax rules and integrity digest.
// Build this specimen with the installed engine and no access to user storage.
var replayExample = sync.OnceValues(func() (json.RawMessage, error) {
	examples, err := readOperationExamples()
	if err != nil {
		return nil, err
	}
	store := memory.New()
	ctx := context.Background()
	if err := store.Update(ctx, func(tx household.Writer) error {
		return storage.Put(tx, storage.K("reference", "history"), storage.Reference{
			Provider: "synthetic",
			Loaded:   "2024-01-01T00:00:00Z",
			Payload:  json.RawMessage(`{"yearlyDates":["2024-01"],"monthlyReturns":[0.005,0.005,0.005,0.005,0.005,0.005,0.005,0.005,0.005,0.005,0.005,0.005],"bondMonthlyReturns":[0.001,0.001,0.001,0.001,0.001,0.001,0.001,0.001,0.001,0.001,0.001,0.001]}`),
		})
	}); err != nil {
		return nil, err
	}
	h, err := planning.WithStore(store)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	if _, err = h.CreateScenarioDocument(ctx, "sample", examples["forecast"]); err != nil {
		return nil, err
	}
	receipt, err := h.ForecastWithReceipt(ctx, "sample", 1)
	if err != nil {
		return nil, err
	}
	return json.Marshal(receipt)
})

func exampleRequest(name string) (json.RawMessage, error) {
	op, found := findOperation(name)
	if !found {
		return nil, unknownOperation(name, "planfi ops sample")
	}
	if name == "replay-forecast" || op.DeprecatedFor == "replay-forecast" {
		return replayExample()
	}
	examples, err := readOperationExamples()
	if err != nil {
		return nil, err
	}
	if request, ok := examples[name]; ok {
		return request, nil
	}
	if op.DeprecatedFor != "" {
		if request, ok := examples[op.DeprecatedFor]; ok {
			return request, nil
		}
	}
	for _, other := range operationDefinitions {
		if other.DeprecatedFor == name {
			if request, ok := examples[other.Name]; ok {
				return request, nil
			}
		}
	}
	return nil, fmt.Errorf("missing embedded example for %s", name)
}

type operationContract struct {
	operationInfo
	Request        schema          `json:"requestSchema"`
	Result         schema          `json:"resultSchema"`
	ExampleRequest json.RawMessage `json:"exampleRequest,omitempty"`
}

func findOperation(name string) (operationDefinition, bool) {
	for _, op := range operationDefinitions {
		if op.Name == name {
			return op, true
		}
	}
	return operationDefinition{}, false
}
func unknownOperation(name, prefix string) error {
	if validation.IsCalculator(name) {
		if prefix == "planfi ops schema" {
			return contractjson.Invalid(fmt.Errorf("%q is an Invest calculator. See planfi invest fields -schema %s", name, name))
		}
		if prefix == "planfi help ops" {
			return contractjson.Invalid(fmt.Errorf("%q is an Invest calculator. See planfi invest fields %s", name, name))
		}
		return contractjson.Invalid(fmt.Errorf("%q is an Invest calculator. Try: planfi invest example %s | planfi --json invest calculate %s -", name, name, name))
	}
	names := make([]string, 0, len(operationDefinitions))
	for _, op := range operationDefinitions {
		names = append(names, op.Name)
	}
	return contractjson.Invalid(inputcli.UnknownName("operation", name, prefix, names, "planfi ops catalog"))
}
func describeOperation(name string, compact bool) (operationContract, error) {
	op, ok := findOperation(name)
	if !ok {
		return operationContract{}, unknownOperation(name, "planfi ops schema")
	}
	request, err := operationSchema(op.input, name, true, compact)
	if err != nil {
		return operationContract{}, err
	}
	result, err := operationSchema(op.output, name, false, compact)
	if err == nil && compact {
		compactResultFields(result, name)
	}
	return operationContract{operationInfo: op.operationInfo, Request: request, Result: result}, err
}

// resultDocument expands nested fields while keeping the shared Plan independently loadable.
func resultDocument(name string) (schema, error) {
	op, ok := findOperation(name)
	if !ok {
		return nil, unknownOperation(name, "planfi ops schema")
	}
	result, err := operationSchema(op.output, name, false, true)
	if err != nil {
		return nil, err
	}
	result["$id"] = resultSchemaURI(name)
	return result, nil
}

func resultSchemaURI(name string) string { return "urn:planfi:schema:" + name + ":result" }

func objectSchema(props schema, required ...string) schema {
	out := schema{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

const schemaDraft = "https://json-schema.org/draft/2020-12/schema"

var monthsSchema = schema{"type": "integer", "minimum": 1, "maximum": 1440}
var planRef = schema{"$ref": "#/$defs/Plan"}

type wireSchema struct{ hasPlan bool }

func operationSchema(t reflect.Type, name string, request, compact bool) (schema, error) {
	w := wireSchema{}
	root := w.describe(t)
	if name == "compare-529-funding" {
		education529ContractSchema(root, request)
	}
	if name == "plan-529-superfunding" {
		education529SuperfundingContractSchema(root, request)
	}
	if name == "compare-healthcare-bridge" {
		healthcareBridgeContractSchema(root, request)
	}
	if name == "compare-hsa-strategy" {
		hsaStrategyContractSchema(root, request)
	}
	if name == "compare-social-security-claiming" {
		claimingContractSchema(root, request)
	}
	if name == "compare-retirement-strategy" {
		retirementStrategyContractSchema(root, request)
	}
	if name == "compare-inherited-ira" {
		inheritedIRAContractSchema(root, request)
	}
	if name == "compare-rmd-schedule" {
		rmdScheduleContractSchema(root, request)
	}
	if name == "compare-roth-conversions" {
		rothConversionContractSchema(root, request)
	}
	if name == "compare-debt-payoff" {
		debtPayoffContractSchema(root, request)
	}
	if customFn, ok := customOperationSchemas[name]; ok {
		customFn(root, request)
	}
	if name == "compare-debt-vs-invest" {
		debtVsInvestContractSchema(root, request)
	}
	if name == "household-opportunity-brief" {
		opportunityBriefContractSchema(root, request)
	}
	if name == "compare-mortgage-refinance" {
		refinanceContractSchema(root, request)
	}
	if name == "bill-variance" {
		billVarianceContractSchema(root, request)
	}
	switch name {
	case "save-hsa-receipt", "list-hsa-receipts", "archive-hsa-receipt":
		hsaReceiptContractSchema(root, name, request)
	case "save-equity-grant", "get-equity-grant", "list-equity-grants", "archive-equity-grant":
		equityGrantContractSchema(root, name, request)
	case "project-equity-comp":
		projectEquityCompContractSchema(root, request)
	case "save-real-estate-property", "get-real-estate-property", "list-real-estate-properties", "archive-real-estate-property":
		realEstateContractSchema(root, name, request)
	case "project-real-estate":
		projectRealEstateContractSchema(root, request)
	}
	if request {
		switch name {
		case "replay-forecast":
			if compact {
				rows := root["properties"].(schema)["rows"].(schema)
				rows["items"] = schema{"$ref": resultSchemaURI(name) + "#/items"}
			}
		case "forecast", "forecast-summary", "validate-forecast":
			root = schema{"oneOf": []schema{planRef, objectSchema(schema{"plan": planRef, "months": monthsSchema}, "plan", "months")}}
		case "save-currency-budget-records":
			postings := root["properties"].(schema)["postings"].(schema)["items"].(schema)
			postingProps := postings["properties"].(schema)
			postingProps["kind"] = schema{"type": "string", "enum": []string{"expense", "refund", "income", "transfer"}}
			postingProps["category"] = schema{"type": "string", "minLength": 1, "description": "Single lowercase spending category for an expense or refund. Mutually exclusive with allocations."}
			allocItems := postingProps["allocations"].(schema)["items"].(schema)
			allocItems["properties"].(schema)["category"] = schema{"type": "string", "minLength": 1}
			postingProps["allocations"] = schema{
				"type":        "array",
				"minItems":    1,
				"items":       allocItems,
				"description": "Positive category splits in the posting currency summing to amount in exact minor units. Mutually exclusive with category; valid only for expense or refund.",
			}
			postings["oneOf"] = []schema{
				{
					"properties": schema{
						"kind":        schema{"enum": []string{"expense", "refund"}},
						"allocations": false,
						"to":          false,
						"received":    false,
						"bankLeg":     false,
					},
					"required": []string{"category"},
				},
				{
					"properties": schema{
						"kind":     schema{"enum": []string{"expense", "refund"}},
						"category": false,
						"to":       false,
						"received": false,
						"bankLeg":  false,
					},
					"required": []string{"allocations"},
				},
				{
					"properties": schema{
						"kind":        schema{"const": "income"},
						"category":    false,
						"allocations": false,
						"to":          false,
						"received":    false,
						"bankLeg":     false,
					},
				},
				{
					"properties": schema{
						"kind":        schema{"const": "transfer"},
						"category":    false,
						"allocations": false,
					},
					"required": []string{"to", "received"},
				},
			}
		case "use-budget-cash":
			// The Go request treats empty selectors and an empty inspection revision
			// as omitted. Actual writes always require the observed scenario revision.
			revision := schema{"type": "string", "minLength": 1}
			emptyMonth := schema{"const": ""}
			root["oneOf"] = []schema{
				{"properties": schema{"action": schema{"const": "status"}, "month": emptyMonth, "revision": schema{"const": ""}}},
				{"properties": schema{"action": schema{"const": "unlink"}, "month": emptyMonth, "revision": revision}, "required": []string{"revision"}},
				{"properties": schema{"action": schema{"enum": []string{"link", "copy"}}, "revision": revision,
					"month": schema{"type": "string", "pattern": "^(|opening|current|latest|(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2]))$"}}, "required": []string{"revision"}},
			}
		}
	}
	// Never add document keywords to a shared field schema.
	doc := schema{}
	for k, v := range root {
		doc[k] = v
	}
	doc["$schema"] = schemaDraft

	if w.hasPlan && compact {
		doc["$defs"] = schema{"Plan": schema{"$ref": planSchemaURI}}
	} else if w.hasPlan {
		plan, err := planwire.DescribeFor("NetWorthInputSchema")
		if err != nil {
			return nil, err
		}
		doc["$defs"] = schema{"Plan": plan}
	}
	return doc, nil
}

const planSchemaURI = "urn:planfi:schema:plan"

// Keep the result's fields, presence and units visible. Descriptions of nested
// records can be resolved against the full result schema from the same binary.
func compactResultFields(doc schema, name string) {
	root := doc
	path := ""
	if items, ok := doc["items"].(schema); ok {
		root = items
		path = "/items"
	}
	props, _ := root["properties"].(schema)
	for key, v := range props {
		field, ok := v.(schema)
		if !ok {
			continue
		}
		nested := field
		if items, ok := field["items"].(schema); ok {
			nested = items
		}
		children, _ := nested["properties"].(schema)
		// Keep currency and decimal precision visible for monetary fields.
		if len(children) > 0 && !(len(children) == 2 && children["currency"] != nil && children["amount"] != nil) {
			props[key] = schema{"$ref": resultSchemaURI(name) + "#" + path + "/properties/" + contractjson.Escape(key)}
		}
	}
}

func (w *wireSchema) describe(t reflect.Type) schema {
	if t.Kind() == reflect.Pointer {
		return w.describe(t.Elem())
	}
	switch t {
	case reflect.TypeFor[planning.Plan]():
		w.hasPlan = true
		return planRef
	case reflect.TypeFor[planning.ShareQuantity]():
		return brokerageShareSchema()
	case reflect.TypeFor[planning.CurrencyValue]():
		return schema{"oneOf": []schema{
			objectSchema(schema{"status": schema{"const": "known"}, "value": w.describe(reflect.TypeFor[planning.CurrencyAmount]()), "rates": w.describe(reflect.TypeFor[[]planning.StatementQuote]())}, "status", "value"),
			objectSchema(schema{"status": schema{"const": "unknown"}, "reason": schema{"type": "string"}}, "status", "reason"),
		}}
	case reflect.TypeFor[planning.UnitPrice]():
		return planwire.UnitPriceSchema()
	case reflect.TypeFor[planning.USD]():
		return planwire.USDSchema()
	case reflect.TypeFor[planning.Revision]():
		return schema{"type": "string"}
	case reflect.TypeFor[time.Time]():
		return schema{"type": "string", "format": "date-time"}
	case reflect.TypeFor[json.RawMessage]():
		return schema{"not": schema{"type": "null"}}
	case reflect.TypeFor[planning.EntryKind]():
		return schema{"enum": []planning.EntryKind{planning.Income, planning.Expense}}
	case reflect.TypeFor[planning.Frequency]():
		return schema{"enum": []planning.Frequency{planning.Once, planning.Weekly, planning.Monthly, planning.Quarterly, planning.Annual, planning.Biweekly, planning.Semimonthly}}
	}
	if t.PkgPath() == reflect.TypeFor[planning.USD]().PkgPath() && strings.HasPrefix(t.Name(), "Observation[") {
		method, _ := t.MethodByName("Value")
		return schema{"oneOf": []schema{
			objectSchema(schema{"status": schema{"const": "unknown"}}, "status"),
			objectSchema(schema{"status": schema{"const": "known"}, "value": w.describe(method.Type.Out(0))}, "status", "value"),
		}}
	}
	switch t.Kind() {
	case reflect.Struct:
		props := schema{}
		required := []string{}
		for _, f := range reflect.VisibleFields(t) {
			if !f.IsExported() {
				continue
			}
			key, options, _ := strings.Cut(f.Tag.Get("json"), ",")
			if key == "" || key == "-" {
				continue
			}
			props[key] = w.field(t, key, f.Type)
			if !strings.Contains(options, "omitempty") && !strings.Contains(options, "omitzero") {
				required = append(required, key)
			}
		}
		return objectSchema(props, required...)
	case reflect.Map:
		return schema{"type": "object", "additionalProperties": w.describe(t.Elem())}
	case reflect.Slice:
		return schema{"type": "array", "items": w.describe(t.Elem())}
	case reflect.String:
		return schema{"type": "string"}
	case reflect.Uint32:
		return schema{"type": "integer", "minimum": 0, "maximum": 4294967295}
	case reflect.Int, reflect.Int64:
		return schema{"type": "integer"}
	case reflect.Float64:
		return schema{"type": "number"}
	case reflect.Bool:
		return schema{"type": "boolean"}
	default:
		panic(fmt.Sprintf("unsupported public operation field type %s", t))
	}
}

func brokerageShareSchema() schema {
	return schema{"type": "number", "exclusiveMinimum": 0, "multipleOf": 0.000001, "description": "Exact brokerage shares, to one millionth of a share."}
}

func (w *wireSchema) field(owner reflect.Type, key string, t reflect.Type) schema {
	if owner == reflect.TypeFor[planning.SecurityReportView]() {
		options := map[string][]string{
			"sortBy":    {"", "symbol", "opening", "closing", "gain", "personalReturn"},
			"direction": {"", "ascending", "descending"}, "outcome": {"", "all", "gain", "loss", "flat"},
			"closingValue": {"", "all", "positive", "zero"},
		}
		if values, ok := options[key]; ok {
			return schema{"type": "string", "enum": values}
		}
	}
	if owner == reflect.TypeFor[planning.ReportingCurrency]() && key == "expectedCurrency" {
		return schema{"type": "string", "description": "Optional optimistic concurrency guard. Supply the currently stored reporting currency (initially USD) to fail with revision_conflict if another writer changed it; omit to overwrite unconditionally."}
	}
	if owner == reflect.TypeFor[planning.CurrencySecurityReportRequest]() && key == "currency" {
		return schema{"type": "string", "description": "Optional reporting currency. Omit to use the stored household setting, initially USD."}
	}
	if (owner == reflect.TypeFor[planning.SecurityReportRequest]() || owner == reflect.TypeFor[planning.CurrencySecurityReportRequest]()) && key == "completeRecords" {
		return schema{"type": "boolean", "const": true, "description": "Confirm fully identified endpoint securities and complete intervening activity."}
	}
	switch {
	case owner == reflect.TypeFor[planning.LenderLoan]() && key == "defaultApr":
		return schema{"type": "number", "minimum": 0, "maximum": 1, "description": "Optional default fixed nominal annual note rate / APR fraction in [0, 1] on the 0.000001 grid."}
	case owner == reflect.TypeFor[planning.LenderLoan]() && key == "defaultMinPayment":
		return schema{"allOf": []schema{planwire.USDSchema(), {"properties": schema{"amount": schema{"type": "string", "pattern": `^([^-]|-0(\.0{1,2})?$)`}}}}, "description": "Optional default nonnegative monthly minimum payment inherited by compare-debt-payoff."}
	case owner == reflect.TypeFor[planning.LenderLoan]() && key == "originalTermMonths":
		return schema{"type": "integer", "minimum": 1, "maximum": 600, "description": "Optional contractual term in months (1 through 600), inherited as the default currentRemainingMonths by compare-mortgage-refinance."}
	case owner == reflect.TypeFor[planning.LenderLoan]() && key == "monthlyPI":
		return schema{"allOf": []schema{planwire.USDSchema(), {"properties": schema{"amount": schema{"type": "string", "not": schema{"pattern": `^(-|0(\.0{1,2})?$)`}}}}}, "description": "Optional contractual positive monthly principal-and-interest payment inherited as the default currentMonthlyPI by compare-mortgage-refinance."}
	case owner == reflect.TypeFor[planning.LenderLoan]() && key == "pmi":
		return mortgagePMIQuoteSchema()
	case owner == reflect.TypeFor[planning.InvestmentAccount]() && key == "openedOn":
		return schema{"type": "string", "format": "date", "description": "Account opening date (YYYY-MM-DD)."}
	case owner == reflect.TypeFor[planning.InvestmentAccount]() && key == "contributionBasis":
		return schema{"allOf": []schema{planwire.USDSchema(), {"properties": schema{"amount": schema{"pattern": `^([^-]|-0(\.0{1,2})?$)`}}}}, "description": "Custodian-confirmed cumulative 529 contribution basis on asOf."}
	case owner == reflect.TypeFor[planning.InvestmentAccount]() && key == "beneficiary":
		return schema{"type": "string", "minLength": 1, "pattern": `\S`, "description": "Designated 529 beneficiary label (kind \"529\" only)."}
	case owner == reflect.TypeFor[planning.PortfolioPerformanceRequest]() && key == "securityAttribution":
		return schema{"type": "string", "enum": []string{"", "complete-records"}, "description": "Use complete-records when both statements identify every security and all intervening activity is recorded. Omit or pass an empty string for the aggregate report."}
	case owner == reflect.TypeFor[planning.PortfolioBenchmark]() && key == "basis":
		return schema{"type": "string", "enum": []string{"total_return", "price"}, "description": "Use total_return for a series incorporating reinvested income, or price for price-only context."}
	case owner == reflect.TypeFor[planning.PortfolioBenchmark]() && key == "currency":
		return schema{"type": "string", "const": "USD"}
	case owner == reflect.TypeFor[planning.BenchmarkObservation]() && key == "date":
		return schema{"type": "string", "format": "date"}
	case owner == reflect.TypeFor[planning.BenchmarkObservation]() && key == "level":
		return schema{"type": "number", "exclusiveMinimum": 0}
	case (owner == reflect.TypeFor[scenarioRequest]() && key == "plan") || (owner == reflect.TypeFor[planning.ForecastReceipt]() && key == "effectivePlan"):
		w.hasPlan = true
		return planRef
	case owner == reflect.TypeFor[planning.ForecastReceipt]() && key == "history":
		returns := schema{"type": "array", "minItems": 1, "items": schema{"type": "number", "minimum": -1}}
		return objectSchema(schema{"monthlyReturns": returns, "bondMonthlyReturns": returns, "yearlyDates": schema{"type": "array", "minItems": 1, "items": schema{"type": "string"}}}, "monthlyReturns", "yearlyDates")
	case owner == reflect.TypeFor[planning.AccountCashRequest]() && key == "accounts":
		return schema{"type": "array", "minItems": 1, "items": w.describe(t.Elem())}
	case owner == reflect.TypeFor[planning.InvestmentTargetRequest]() && key == "annualInflation":
		return schema{"type": "number", "exclusiveMinimum": -1, "maximum": 1}
	case owner == reflect.TypeFor[planning.InvestmentTargetRequest]() && key == "annualReturn":
		return schema{"type": "number", "minimum": -1, "maximum": 1}
	case owner == reflect.TypeFor[planning.InvestmentTargetRequest]() && key == "annualFee":
		return schema{"type": "number", "minimum": 0, "maximum": 1}
	case owner == reflect.TypeFor[planning.ScheduledInvestmentDeposit]() && key == "month":
		return monthsSchema
	case owner == reflect.TypeFor[planning.InvestableSurplusRequest]() && key == "shareBps":
		return schema{"type": "integer", "minimum": 0, "maximum": 10000, "description": "Percentage in basis points, e.g. 5000 means 50 percent."}
	case key == "reserveFloor" || (owner == reflect.TypeFor[planning.ScheduledInvestmentDeposit]() && key == "amount") || (owner == reflect.TypeFor[planning.InvestmentTargetRequest]() && (key == "initialBalance" || key == "targetBalance")):
		return schema{"allOf": []schema{planwire.USDSchema(), {"properties": schema{"amount": schema{"pattern": `^([^-]|-0(\.0{1,2})?$)`}}}}}
	case owner == reflect.TypeFor[planning.BankStatementRequest]() && key == "csvPreset":
		return schema{"type": "string", "enum": []string{"auto", "chase-checking", "chase-card", "amex-card", "capital-one-card"}, "description": "Built-in USD institution CSV preset or \"auto\" for unambiguous header detection. Mutually exclusive with csvMapping."}
	case owner == reflect.TypeFor[planning.BankStatementRequest]() && key == "csvRunningBalanceOpening":
		usd := planwire.USDSchema()
		usd["description"] = "Opening USD balance before the earliest row when verifying running balances on a deposit CSV preset that includes a balance column (such as chase-checking). Requires csvPreset; omit for credit cards."
		return usd
	case owner == reflect.TypeFor[planning.BankStatementResult]() && key == "csvPreset":
		return schema{"type": "string", "enum": []string{"chase-checking", "chase-card", "amex-card", "capital-one-card"}, "description": "Resolved built-in CSV preset ID when the request supplied csvPreset (including auto). Omitted for OFX and manual csvMapping."}
	case owner == reflect.TypeFor[planning.BankCSVMapping]() && key == "accountType":
		return schema{"type": "string", "enum": []string{"deposit", "credit-card"}, "default": "deposit", "description": "Choose credit-card for a signed issuer CSV. Omit for checking or savings."}
	case owner == reflect.TypeFor[planning.BankCSVMapping]() && key == "amountFormat":
		return schema{"type": "string", "enum": []string{"plain", "currency"}, "default": "plain", "description": "CSV monetary format: plain (strict decimal USD without symbols or commas) or currency (US $, valid 3-digit comma grouping, and accounting parentheses for signed amounts)."}
	case owner == reflect.TypeFor[planning.BankCSVMapping]() && key == "invertAmountSign":
		return schema{"type": "boolean", "default": false, "description": "Negate signed amountColumn values (e.g., positive-charge credit-card exports where charges are + and payments/refunds are -). Invalid with debitColumn/creditColumn."}
	case owner == reflect.TypeFor[planning.BrokerageStatementRequest]() && key == "csvPreset":
		return schema{"type": "string", "enum": []string{"auto", "fidelity", "vanguard", "schwab"}, "description": "Built-in USD brokerage CSV institution preset (fidelity, vanguard, schwab) or \"auto\" for unambiguous header detection. Mutually exclusive with csvMapping; omit both to parse an OFX/QFX INVSTMTMSGSRSV1 statement."}
	case owner == reflect.TypeFor[planning.BrokerageStatementRequest]() && key == "securityAliases":
		return schema{"type": "object", "additionalProperties": schema{"type": "string", "minLength": 1}, "description": "Optional CUSIP/UNIQUEID to uppercase equity ticker overrides for OFX/QFX investment statements when SECLIST omits TICKER. Invalid with csvPreset or csvMapping."}
	case owner == reflect.TypeFor[planning.BrokerageStatementRequest]() && key == "lotReliefPolicy":
		return schema{"type": "string", "enum": []string{"spec_id", "fifo", "lifo", "hifo"}, "default": "spec_id", "description": "IRC section 1012 / Treas. Reg. 1.1012-1(c) tax-lot relief policy for sells. Defaults to spec_id (explicit lotSelections required); fifo, lifo, and hifo require explicit opt-in."}
	case owner == reflect.TypeFor[planning.BrokerageCSVMapping]() && key == "currency":
		return schema{"type": "string", "const": "USD", "description": "Explicitly confirm USD statement currency."}
	case owner == reflect.TypeFor[planning.BrokerageCSVMapping]() && key == "dateFormat":
		return schema{"type": "string", "enum": []string{"YYYY-MM-DD", "MM/DD/YYYY", "DD/MM/YYYY"}}
	case owner == reflect.TypeFor[planning.BrokerageCSVMapping]() && key == "referencePolicy":
		return schema{"type": "string", "enum": []string{"review_missing"}, "description": "Set to review_missing when CSV rows lack a stable native ID so preview returns row tokens for explicit rowReferences review."}
	case owner == reflect.TypeFor[planning.BrokerageCSVMapping]() && key == "amountFormat":
		return schema{"type": "string", "enum": []string{"plain", "currency"}, "default": "plain", "description": "CSV monetary format: plain (strict decimal USD) or currency (US $, 3-digit comma grouping, and accounting parentheses)."}
	case owner == reflect.TypeFor[planning.BrokerageStatementRow]() && key == "date":
		return schema{"type": "string", "format": "date"}
	case owner == reflect.TypeFor[planning.BrokerageStatementRow]() && key == "kind":
		return schema{"type": "string", "enum": []string{"opening_lot", "buy", "sell", "dividend", "drip", "interest", "unsupported"}}
	case owner == reflect.TypeFor[planning.BrokerageStatementRow]() && key == "status":
		return schema{"type": "string", "enum": []string{"new", "duplicate", "needs-lot-selection", "needs-reference", "unsupported-row", "conflict"}}
	case owner == reflect.TypeFor[planning.BrokerageLotRelief]() && key == "acquired":
		return schema{"type": "string", "format": "date"}
	case owner == reflect.TypeFor[planning.BrokerageLotRelief]() && key == "term":
		return schema{"type": "string", "enum": []string{"short", "long"}}
	case owner == reflect.TypeFor[planning.BrokerageLotRelief]() && key == "acquisitionType":
		return schema{"type": "string", "enum": []string{"purchase", "inherited"}}
	case owner == reflect.TypeFor[planning.BrokerageStatementResult]() && key == "csvPreset":
		return schema{"type": "string", "enum": []string{"fidelity", "vanguard", "schwab"}, "description": "Resolved built-in brokerage CSV preset ID when the request supplied csvPreset (including auto). Omitted for OFX/QFX and manual csvMapping."}
	case owner == reflect.TypeFor[planning.BrokeragePositionReconciliation]() && (key == "reportedShares" || key == "trackedShares"):
		return schema{"type": "number", "minimum": 0, "multipleOf": 0.000001, "description": "Nonnegative aggregate brokerage shares, to one millionth of a share."}
	case owner == reflect.TypeFor[planning.BrokeragePositionReconciliation]() && key == "priceAsOf":
		return schema{"type": "string", "format": "date"}
	case owner == reflect.TypeFor[planning.BrokeragePositionReconciliation]() && key == "status":
		return schema{"type": "string", "enum": []string{"matched", "share_mismatch", "missing_in_account", "missing_in_statement", "excluded"}}
	case owner == reflect.TypeFor[planning.BrokerageStatementResult]() && (key == "appliedCount" || key == "duplicateCount"):
		return schema{"type": "integer", "minimum": 0}
	case owner == reflect.TypeFor[planning.BrokerageInterest]() && key == "amount":
		return schema{"allOf": []schema{planwire.USDSchema(), {"properties": schema{"amount": schema{"not": schema{"pattern": `^(-|0(\.0{1,2})?$)`}}}}}}
	case owner == reflect.TypeFor[planning.BrokerageDividend]() && key == "taxCharacter":
		return schema{"type": "string", "enum": []string{"unknown", "ordinary", "qualified"}, "default": "unknown", "description": "Use ordinary for an entirely nonqualified payout and qualified for a confirmed qualified payout."}
	case owner == reflect.TypeFor[planning.BrokerageSplit]() && (key == "newShares" || key == "oldShares"):
		return schema{"type": "integer", "minimum": 1}
	case (owner == reflect.TypeFor[planning.BrokerageLot]() || owner == reflect.TypeFor[planning.BrokerageExecution]() || owner == reflect.TypeFor[planning.BrokerageLotMovement]()) && key == "acquisitionType":
		return schema{"type": "string", "enum": []string{"purchase", "inherited"}, "description": "Inherited stock uses the supplied section 1014 basis and long-term character. Omit for an ordinary dated purchase."}
	case owner == reflect.TypeFor[planning.BrokerageExecution]() && key == "term":
		return schema{"type": "string", "enum": []string{"short", "long"}, "description": "Sale character for this specific lot. Eligible inherited stock is long-term."}
	case owner == reflect.TypeFor[planning.BrokerageExecution]() && key == "acquired":
		return schema{"type": "string", "format": "date", "description": "Actual acquisition date of the disposed lot."}
	case owner == reflect.TypeFor[planning.BrokerageSplit]() && key == "date":
		return schema{"type": "string", "format": "date"}
	case key == "shares" && (owner == reflect.TypeFor[planning.BrokerageTrade]() || owner == reflect.TypeFor[planning.BrokerageLot]() || owner == reflect.TypeFor[planning.BrokerageReinvestment]()):
		return brokerageShareSchema()
	case (owner == reflect.TypeFor[planning.DatedCash]() || owner == reflect.TypeFor[planning.CashTransfer]() || owner == reflect.TypeFor[planning.BrokerageDividend]() || owner == reflect.TypeFor[planning.BrokerageInterest]()) && key == "date":
		return schema{"type": "string", "format": "date"}
	case owner == reflect.TypeFor[planning.SampledHistory]() && key == "months":
		return schema{"type": "integer", "minimum": 1, "maximum": 12000}
	case owner == reflect.TypeFor[planning.BacktestRequest]() && key == "safeSpendingFundingShare":
		return schema{"type": "number", "exclusiveMinimum": 0, "maximum": 1, "description": "Target funded-window share in (0, 1] when includeMaxSafeSpending is true. Defaults to 0.95."}
	case owner == reflect.TypeFor[planning.BacktestRequest]() && key == "withdrawals":
		return schema{"type": "array", "minItems": 1, "items": planwire.USDSchema(), "description": "Dated monthly withdrawal schedule in real USD. Mutually exclusive with annualSpending, currentAge, lifeExpectancy, and includeMaxSafeSpending."}
	case owner == reflect.TypeFor[planning.BacktestSummary]() && (key == "survivalRate" || key == "failureRate"):
		return schema{"type": "number", "minimum": 0, "maximum": 100}
	case owner == reflect.TypeFor[planning.BacktestSummary]() && key == "safeSpendingFundingShare":
		return schema{"type": "number", "exclusiveMinimum": 0, "maximum": 1}
	case owner == reflect.TypeFor[planning.SeededSpendingRequest]() && key == "pathCount":
		return schema{"type": "integer", "minimum": 1, "maximum": 10000}
	case owner == reflect.TypeFor[planning.SeededSpendingRequest]() && key == "blockMonths":
		return schema{"type": "integer", "minimum": 1, "maximum": 12000}
	case owner == reflect.TypeFor[planning.SpendingPolicy]() && key == "kind":
		return schema{"type": "string", "enum": []string{planning.SpendingPolicyGuardrails, planning.SpendingPolicyVPW, planning.SpendingPolicyPercentOfPortfolio, planning.SpendingPolicySmile}, "description": "Dynamic withdrawal policy: guardrails (Guyton-Klinger), vpw (Variable Percentage Withdrawal), percent_of_portfolio, or age-banded smile."}
	case owner == reflect.TypeFor[planning.SpendingPolicy]() && key == "upperGuardrail":
		return schema{"type": "number", "exclusiveMinimum": 0, "exclusiveMaximum": 1, "default": 0.2, "description": "Prosperity guardrail band fraction in (0, 1); triggers raisePct when current withdrawal rate falls below initialRate * (1 - upperGuardrail)."}
	case owner == reflect.TypeFor[planning.SpendingPolicy]() && key == "lowerGuardrail":
		return schema{"type": "number", "exclusiveMinimum": 0, "maximum": 1, "default": 0.2, "description": "Capital-preservation guardrail band fraction in (0, 1]; triggers cutPct when current withdrawal rate exceeds initialRate * (1 + lowerGuardrail)."}
	case owner == reflect.TypeFor[planning.SpendingPolicy]() && key == "cutPct":
		return schema{"type": "number", "minimum": 0, "exclusiveMaximum": 1, "default": 0.1, "description": "Spending cut fraction in [0, 1) when the capital-preservation guardrail triggers."}
	case owner == reflect.TypeFor[planning.SpendingPolicy]() && key == "raisePct":
		return schema{"type": "number", "minimum": 0, "maximum": 1, "default": 0.1, "description": "Spending raise fraction in [0, 1] when the prosperity guardrail triggers."}
	case owner == reflect.TypeFor[planning.SpendingPolicy]() && key == "annualInflation":
		return schema{"type": "number", "minimum": 0, "exclusiveMaximum": 1, "default": 0, "description": "Assumed annual inflation fraction in [0, 1) used by the Guyton-Klinger inflation-freeze rule to convert frozen nominal spending into real spending."}
	case owner == reflect.TypeFor[planning.SpendingPolicy]() && key == "horizonGateYears":
		return schema{"type": "integer", "minimum": 0, "maximum": 100, "default": 0, "description": "Remaining retirement horizon threshold (in years) at or below which capital-preservation cuts are skipped (0 disables the gate; 15 matches Guyton-Klinger)."}
	case owner == reflect.TypeFor[planning.SpendingPolicy]() && key == "vpwReturn":
		return schema{"type": "number", "exclusiveMinimum": -1, "maximum": 1, "default": 0.05, "description": "Expected annual real return in (-1, 1] for VPW annuity-due factor recalculation."}
	case owner == reflect.TypeFor[planning.SpendingPolicy]() && key == "withdrawalRate":
		return schema{"type": "number", "exclusiveMinimum": 0, "maximum": 1, "description": "Annual withdrawal rate fraction in (0, 1] for percent_of_portfolio."}
	case owner == reflect.TypeFor[planning.SpendingPolicy]() && key == "startAge":
		return schema{"type": "integer", "minimum": 0, "maximum": 120, "description": "Retiree age at month 1 for age-banded smile (auto-resolved from scenario age in saved-spending-paths when omitted)."}
	case owner == reflect.TypeFor[planning.SmileAgeBand]() && key == "minAge":
		return schema{"type": "integer", "minimum": 0, "maximum": 120, "description": "Inclusive starting age for this spending smile band; bands must have strictly increasing minAge."}
	case owner == reflect.TypeFor[planning.SmileAgeBand]() && key == "multiplier":
		return schema{"type": "number", "minimum": 0, "maximum": 5, "description": "Real spending multiplier applied to baseline monthly withdrawals while in this age band."}
	case owner == reflect.TypeFor[planning.SpendingPathOutcome]() && key == "maxSpendingCutPct":
		return schema{"type": "number", "minimum": 0, "maximum": 1, "description": "Maximum fractional spending cut in [0, 1] below the baseline withdrawal schedule across the path (populated when spendingPolicy is set)."}
	case (owner == reflect.TypeFor[planning.SavedBacktestRequest]() || owner == reflect.TypeFor[planning.SavedBacktestResult]()) && key == "withdrawalMode":
		return schema{"type": "string", "enum": []string{"constant", "scenario_net"}}
	case key == "months" && t.Kind() == reflect.Int:
		return monthsSchema
	case (key == "month" || key == "throughMonth") && (owner == reflect.TypeFor[monthRequest]() || owner == reflect.TypeFor[reconcileMonthRequest]() || owner == reflect.TypeFor[planning.CashCalendarRequest]() || owner == reflect.TypeFor[planning.CashCalendarPeriod]() || owner == reflect.TypeFor[planning.AccountCashRequest]()):
		return schema{"type": "string", "pattern": "^(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2])$"}
	case (owner == reflect.TypeFor[reviewRequest]() && key == "asOf") || (owner == reflect.TypeFor[cashRequest]() && key == "date"):
		return schema{"type": "string", "format": "date"}
	case owner == reflect.TypeFor[planning.ScreenTaxLossHarvestingRequest]() && key == "asOf":
		return schema{"type": "string", "format": "date", "description": "Proposed sale date and inclusive household observation cutoff (YYYY-MM-DD)."}
	case owner == reflect.TypeFor[planning.ScreenTaxLossHarvestingResult]() && (key == "asOf" || key == "lookbackFrom" || key == "forwardWindowThrough"):
		return schema{"type": "string", "format": "date"}
	case owner == reflect.TypeFor[planning.ScreenTaxLossHarvestingResult]() && key == "valuationStatus":
		return schema{"type": "string", "enum": []string{"complete", "incomplete"}}
	case owner == reflect.TypeFor[planning.ScreenTaxLossHarvestingResult]() && key == "purchaseCoverage":
		return schema{"type": "string", "const": "saved_same_symbol_only", "description": "Covers saved household records for exact normalized symbols only; missing date lists, outside accounts, options, other substantially identical securities and future purchases are not certified."}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingCandidate]() && (key == "statementAsOf" || key == "acquired" || key == "lookbackClearsOn"):
		return schema{"type": "string", "format": "date"}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingCandidate]() && key == "term":
		return schema{"type": "string", "enum": []string{"short", "long"}}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingConflict]() && key == "date":
		return schema{"type": "string", "format": "date"}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingConflict]() && key == "source":
		return schema{"type": "string", "enum": []string{"buy", "drip", "lot", "reported_date"}}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingConflict]() && key == "potentialTreatment":
		return schema{"type": "string", "enum": []string{"taxable_deferral", "ira_permanent_disallowance", "review_required"}}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingDiagnostic]() && key == "scope":
		return schema{"type": "string", "enum": []string{"valuation", "purchases"}}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingDiagnostic]() && key == "code":
		return schema{"type": "string", "enum": []string{"undated_account", "older_statement", "unitemized_balance", "untracked_holding", "missing_basis", "missing_quote", "stale_quote", "future_quote", "missing_symbol", "ambiguous_acquisition"}}
	case owner == reflect.TypeFor[planning.HouseholdVerification]() && key == "schemaVersion":
		return schema{"type": "integer", "minimum": 0, "description": "Logical PlanFi household storage schema version inspected."}
	case owner == reflect.TypeFor[planning.HouseholdIntegrityIssue]() && key == "code":
		return schema{"type": "string", "enum": []string{"invalid_json", "invalid_key", "orphan_reference"}, "description": "Machine-readable integrity violation category."}
	default:
		return w.describe(t)
	}
}
