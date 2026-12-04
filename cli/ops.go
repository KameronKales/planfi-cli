package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	inputcli "github.com/KameronKales/planfi-cli/internal/cli"

	samples "github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

const maxReceiptBytes = 64 << 20

const opsUsage = `Usage: planfi [--json] [--db TARGET] ops COMMAND
Discovery
  catalog, list [-domain DOMAIN] [-search TEXT]  Discover operations by domain or keyword.
  schema [-compact] [-example] NAME  Print request and result schemas. Use -compact for an overview with references.
  sample NAME       Print the synthetic request JSON for one operation.
  schema -result NAME  Print a standalone result schema with its canonical URI.
  schema plan       Print the standalone canonical Invest Plan JSON Schema.
  examples          List bundled synthetic forecast requests by name.
  example [NAME]    Print a forecast request. Defaults to monthly-saving.
                    Try: planfi ops example retire-and-buy | planfi --json ops forecast
  typescript NAME             Generate matching TypeScript Request, Result and Response declarations.

forecast
  assess-spending-paths   Compare unpaid retirement spending across named real-return paths.
  compare-plans     Compare two supplied plans, including historical decision analysis.
  forecast          Project a supplied plan, including any quoted private mortgage insurance.
                    For early Roth IRA spending, supply householdRmd.rothContributionBasis and withdrawalOrder.
                    Use documented exceptions for an eligible owner, calendar month, Form 5329 code and qualified amount.
                    For a younger sole spouse, supply beneficiary on each householdRmd.accounts entry.
                    For 2026 federal Marketplace premiums, supply householdRmd.marketplaceCoverage and incomeTaxFunding.
                    For a worker receiving Social Security in 2026, supply householdRmd.retirementEarningsTest and incomeTaxFunding.socialSecurityTax.
                    For Medicare income-related premiums, supply householdRmd.medicareSurcharges.
                    For part-year MA/FL private 401(k) payments, supply householdBenefits.stateTax.
  forecast-summary  Summarize monthly retirement funding and liquidity.
  investment-target   Find the monthly deposit needed to reach a target balance.
  replay-forecast    Read that receipt on stdin and return the verified rows.
  simulate-spending-paths Generate repeatable stock/bond paths and compare unpaid retirement spending.
  validate-forecast Check a supplied plan and horizon before running a projection.

scenarios
  archive-scenario  Retain a read-only scenario and hide it from active lists.
  compare-scenarios Compare two saved scenarios over the same number of months.
  create-scenario   Save a new investment scenario.
  edit-scenario     Change one canonical field using its dotted path, value and scenario revision.
  extract-scenario  Export a portable plan including effective Budget cash.
  fork-scenario     Freeze a source scenario into an independent alternative.
  get-scenario      Read stored assumptions, the selected cash source and the scenario revision.
  list-scenarios    List IDs and revisions. Pass {"includeArchived":true} for archived scenarios.
  review            Preview a dated household review.
  saved-forecast    Project a saved household scenario.
  saved-forecast-receipt  Forecast a scenario and capture its portable replay inputs.
                    With --json, save the result object as the receipt.
  saved-forecast-summary  Summarize a saved scenario's funding and liquidity.
  use-budget-cash   Link, copy, unlink or inspect Budget cash for a saved scenario.
                    Example: {"scenario":"baseline","revision":1,"action":"link","month":"2024-01"}

budget
  budget-calendar   Read the daily cash calendar for a saved household.
  budget-month      Read a monthly Budget overview.
  budget-records    Read editable opening cash, entries and write revisions.
  compare-retirement-spending  Test annual spending amounts against monthly cash and funding constraints.
  delete-entry      Delete a scheduled Budget entry at its current revision.
  investable-surplus    Quote brokerage cash after household reserves, or find a target date from one funding account.
  project-account-cash  Forecast daily cash by account with same-day transfers and household totals.
  project-cash-calendar  Project daily cash and reserve breaches from a supplied schedule, offline.
                         Set nextWeekday on a recurring entry to move weekends to Monday.
  reconcile-month   Confirm or correct actual closing cash for a completed Budget month.
  retirement-spending-baseline  Estimate annual retirement spending from reconciled bank categories.
  save-entry        Create or revise scheduled income or an expense.
  set-opening-cash  Create or revise an opening cash balance.

bank
  attribute-bank-posting  Replace a purchase split or refund assignment using its revision.
  bank-correction-history      Read confirmed changes to a bank posting.
  bank-reconciliations         Read completed receipts for one destination.
  bank-register-changes       Refresh one account register from an optional change cursor.
  bank-transfers     List paired and pending transfers between owned deposit accounts.
  finish-bank-reconciliation   Record a zero-difference bank statement receipt.
  import-bank-statement   Apply reviewed postings and explicitly confirmed corrections.
  merchant-rules          List saved merchant category rules and their revisions.
  preview-bank-reconciliation  Compare posted register cash with one dated bank statement.
  preview-bank-statement  Review bank and credit-card postings in OFX/QFX or mapped CSV, schedule matches and bank corrections.
                          Issuer OFX accepts negative posted INT, FEE and SRVCHG charges.
                          Choose csvMapping.accountType=credit-card for an issuer CSV. Omit for deposits.
                          For CSV, map dates, payees and signed or debit/credit amounts. Supply a referenceColumn or use
                          referencePolicy review_missing and return reviewed csvReferences from preview.
                          For deposit CSVs with a balance after each posting, map runningBalance.column and its opening USD.
  save-merchant-rule      Create, edit or disable a rule for future purchases.

envelopes
  category-envelopes   Inspect funded purposes and unassigned household cash as of a date.
  category-spending   Inspect gross bank purchases, refunds and net spending by category.
  category-spending-plan  Compare the target to posted spending and funded cash.
  move-category-funds Assign or move cash between categories without posting a bank transaction.
  quote-envelope-priorities Split assignable cash across dated targets in household priority order.
  quote-envelope-target   Plan monthly assignments to reach a category balance before its due date.
  save-category-spending-target  Set or clear a monthly category spending target.

brokerage
  currency-security-report    Compare dated gains in household currency; use --html for a private offline file.
  forecast-with-accounts      Preview selected balances or linked recurring expenses and pin a later forecast with sourceVersion.
  get-investment-account      Read one account and its holdings by ID or name.
  investment-valuations       Read retained statement revisions and corrections for one named account.
  list-investment-accounts    List household accounts and balances by custodian, optionally as of a date.
  portfolio-performance       Measure actual returns, benchmark comparisons and optional per-security gains.
  post-brokerage-dividend     Post a cash dividend and optional linked reinvestment.
  post-brokerage-interest     Credit ordinary bank-sweep interest to settled brokerage cash.
  post-brokerage-split        Apply a forward or reverse split to all lots of one brokerage security.
  post-brokerage-trade        Record one executed taxable brokerage purchase or specific-lot sale.
  rebalance-with-accounts     Preview rebalancing trades using named account holdings.
  save-investment-account     Save a dated statement, optional native-currency valuation and USD holdings.
  save-investment-flow        Record one actual deposit, withdrawal or owned-account transfer by stable ID.
  security-report             Filter and sort stored security gains; use --html for an offline interactive file.
  transfer-brokerage-lot       Move shares and original basis between same-owner taxable brokerages.

quotes
  list-quotes       Read saved dated security quotes, optionally filtered by symbol.
  save-quotes       Save dated USD unit prices in one transaction.

loans
  loan-register  Inspect dated payments, outstanding principal and cash less this loan.
  record-escrow-disbursement  Record a tax or insurance payment from restricted escrow.
  record-loan-payment  Apply reviewed principal and interest to an existing bank debit.
  reimbursement-claims  Review outstanding claims by date and payer.
  save-lender-loan  Save a dated opening principal for a lender loan.
  save-reimbursement-claim  Record a purchase claim, repayment or write-off.

currency
  household-currency-report   Show household net worth at closing rates and spending at posting-date rates.
  save-currency-budget-records Record native account openings, spending, transfers and monthly targets.
  save-exchange-rates         Store dated exchange-rate observations in either direction.
  set-reporting-currency      Set the currency in which the household sees its budget and net worth.

For operations that take input, pass a JSON filename or pipe one document on stdin. Use - for explicit stdin. Choose the household with --db TARGET or PLANFI_DB.
Run planfi guide operations for the request fields, examples and money contract.
`

type savedForecastRequest struct {
	Scenario string `json:"scenario"`
	Months   int    `json:"months"`
}
type savedReceiptRequest struct {
	ReimbursementClaims   *planning.ReimbursementClaimsSelection `json:"reimbursementClaims,omitempty"`
	BrokerageAllocation   *planning.BrokerageAllocationPolicy    `json:"brokerageAllocation,omitempty"`
	LoanLiabilities       []planning.LoanRegisterRequest         `json:"loanLiabilities,omitempty"`
	CardLiabilities       []planning.CardLiabilitySelection      `json:"cardLiabilities,omitempty"`
	Scenario              string                                 `json:"scenario"`
	Months                int                                    `json:"months"`
	AccountIDs            []string                               `json:"accountIds,omitempty"`
	ExpectedRevisions     map[string]int64                       `json:"expectedRevisions,omitempty"`
	ExpectedSourceVersion *planning.ForecastSourceVersion        `json:"expectedSourceVersion,omitempty"`
}
type reviewRequest struct {
	Scenario string `json:"scenario"`
	AsOf     string `json:"asOf"`
}
type bankDestinationRequest struct {
	Destination string `json:"destination"`
}

type cashRequest struct {
	Date     string       `json:"date"`
	Amount   planning.USD `json:"amount"`
	Revision string       `json:"revision,omitempty"`
}
type deletedEntry struct {
	ID string `json:"id"`
}
type deleteEntryRequest struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
}
type reconcileMonthRequest struct {
	Month    string       `json:"month"`
	Actual   planning.USD `json:"actual"`
	Revision string       `json:"revision,omitempty"`
}
type saveQuotesRequest struct {
	Items []planning.QuoteObservation `json:"items"`
}
type listQuotesRequest struct {
	Symbols []string `json:"symbols,omitempty"`
}
type entryRequest struct {
	Entry    planning.Entry `json:"entry"`
	Revision string         `json:"revision,omitempty"`
}
type scenarioRequest struct {
	Scenario string          `json:"scenario"`
	Plan     json.RawMessage `json:"plan"`
}

type comparePlansRequest struct {
	Options     planning.DecisionOptions `json:"options,omitempty"`
	Baseline    planning.Plan            `json:"baseline"`
	Alternative planning.Plan            `json:"alternative"`
}

type monthRequest struct {
	Month string `json:"month"`
}

type listScenariosRequest struct {
	IncludeArchived bool `json:"includeArchived,omitempty"`
}

type scenarioIDRequest struct {
	Scenario string `json:"scenario"`
}

type forkScenarioRequest struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	Revision int64  `json:"revision"`
}

type editScenarioRequest struct {
	Scenario string          `json:"scenario"`
	Revision int64           `json:"revision"`
	Path     string          `json:"path"`
	Value    json.RawMessage `json:"value"`
}

type compareScenariosRequest struct {
	Baseline    string `json:"baseline"`
	Alternative string `json:"alternative"`
	Months      int    `json:"months"`
}

type scenarioRevisionRequest struct {
	Scenario string `json:"scenario"`
	Revision int64  `json:"revision"`
}

func withHousehold(ctx context.Context, path string, fn func(*planning.Household) (any, error)) (any, error) {
	if path == "" {
		path = os.Getenv("PLANFI_DB")
	}
	if path == "" {
		return nil, errors.New("supply --db or PLANFI_DB for this household operation")
	}
	h, err := planning.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	return fn(h)
}

// requestSyntaxError locates a parser failure in the user's original input.
type requestSyntaxError struct {
	source       string
	line, column int
	cause        error
}

func (e *requestSyntaxError) Error() string {
	return fmt.Sprintf("%s:%d:%d: %v", e.source, e.line, e.column, e.cause)
}

func (e *requestSyntaxError) Unwrap() error { return e.cause }

func locateForecastSyntax(raw []byte, source string, err error) error {
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		return err
	}
	start := max(0, int(syntax.Offset)-1)
	// Unmarshal points at the last byte for a truncated document. Its missing
	// character belongs one position later, including after a final newline.
	if syntax.Offset == int64(len(raw)) {
		var value json.RawMessage
		if errors.Is(json.NewDecoder(bytes.NewReader(raw)).Decode(&value), io.ErrUnexpectedEOF) {
			start = len(raw)
		}
	}
	before := raw[:start]
	lineStart := bytes.LastIndexByte(before, '\n') + 1
	return &requestSyntaxError{
		source: source, line: bytes.Count(before, []byte{'\n'}) + 1,
		column: utf8.RuneCount(before[lineStart:]) + 1, cause: err,
	}
}

func typedOperation(ctx context.Context, path, op, source string, raw []byte) (result any, failure error) {
	switch op {
	case "forecast", "forecast-summary", "validate-forecast":
		document, requestedMonths, err := planwire.Unwrap(raw)
		if err != nil {
			return nil, locateForecastSyntax(raw, source, err)
		}
		months := 12
		if requestedMonths != nil {
			defer func() {
				if _, ok := planning.InputPointer(failure); ok {
					failure = contractjson.At("plan", failure)
				}
			}()
			months = *requestedMonths
		}
		if op == "validate-forecast" {
			var plan planning.Plan
			if err := json.Unmarshal(document, &plan); err != nil {
				return nil, err
			}
			return forecastValidation{Valid: true, Months: months, Notes: planning.ForecastNotes(plan)}, nil
		}
		rows, err := planning.ForecastDocument(ctx, document, months)
		if err == nil && op == "forecast-summary" {
			return planning.SummarizeForecast(rows)
		}
		return rows, err
	case "project-account-cash":
		var q planning.AccountCashRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, err
		}
		return planning.ProjectAccountCash(ctx, q)
	case "list-investment-accounts":
		var q planning.InvestmentAccountFilter
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.InvestmentAccounts(ctx, q) })
	case "get-investment-account":
		var q investmentAccountLookup
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.InvestmentAccount(ctx, q.Account) })
	case "save-investment-account":
		var q planning.SaveInvestmentAccountRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveInvestmentAccount(ctx, q) })
	case "investment-valuations":
		var q investmentAccountLookup
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.InvestmentValuations(ctx, q.Account) })
	case "transfer-brokerage-lot":
		var q planning.BrokerageLotTransferRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.TransferBrokerageLot(ctx, q) })
	case "post-brokerage-trade":
		var q planning.PostBrokerageTradeRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.PostBrokerageTrade(ctx, q) })
	case "post-brokerage-interest":
		var q planning.PostBrokerageInterestRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.PostBrokerageInterest(ctx, q) })
	case "post-brokerage-dividend":
		var q planning.PostBrokerageDividendRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.PostBrokerageDividend(ctx, q) })
	case "post-brokerage-split":
		var q planning.PostBrokerageSplitRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.PostBrokerageSplit(ctx, q) })
	case "save-investment-flow":
		var q planning.InvestmentFlow
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveInvestmentFlow(ctx, q) })
	case "currency-security-report":
		var q planning.CurrencySecurityReportRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CurrencySecurityReport(ctx, q) })
	case "security-report":
		var q planning.SecurityReportRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SecurityReport(ctx, q) })
	case "portfolio-performance":
		var q planning.PortfolioPerformanceRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.PortfolioPerformance(ctx, q) })
	case "rebalance-with-accounts":
		var q planning.InventoryRebalanceRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.RebalanceWithAccounts(ctx, q) })
	case "forecast-with-accounts":
		var q planning.InventoryForecastRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ForecastWithAccounts(ctx, q) })
	case "simulate-spending-paths":
		var q planning.SeededSpendingRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return planning.SimulateSpendingPaths(ctx, q)
	case "assess-spending-paths":
		var q planning.PathSeverityRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return planning.AssessSpendingPaths(ctx, q)
	case "investment-target":
		var q planning.InvestmentTargetRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, err
		}
		return planning.InvestmentTarget(ctx, q)
	case "project-cash-calendar":
		var q planning.CashCalendarRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, err
		}
		return planning.ProjectCashCalendar(ctx, q)
	case "export-bank-journal":
		var q planning.BankJournalRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ExportBankJournal(ctx, q) })
	case "preview-bank-reconciliation", "finish-bank-reconciliation":
		var q planning.BankReconciliationRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			if op == "finish-bank-reconciliation" {
				return h.FinishBankReconciliation(ctx, q)
			}
			return h.PreviewBankReconciliation(ctx, q)
		})
	case "set-reporting-currency":
		var q planning.ReportingCurrency
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SetReportingCurrency(ctx, q) })
	case "save-exchange-rates":
		var q planning.SaveExchangeRatesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveExchangeRates(ctx, q) })
	case "save-currency-budget-records":
		var q planning.SaveCurrencyBudgetRecordsRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveCurrencyBudgetRecords(ctx, q) })
	case "household-currency-report":
		var q planning.HouseholdCurrencyReportRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.HouseholdCurrencyReport(ctx, q) })
	case "bank-register-changes":
		var q planning.BankRegisterChangesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.BankRegisterChanges(ctx, q) })
	case "bank-correction-history":
		var q planning.BankCorrectionHistoryRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.BankCorrectionHistory(ctx, q) })
	case "bank-reconciliations":
		var q bankDestinationRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.BankReconciliations(ctx, q.Destination) })
	case "save-merchant-rule":
		var q planning.MerchantRule
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveMerchantRule(ctx, q) })
	case "merchant-rules":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.MerchantRules(ctx) })
	case "save-lender-loan":
		var q planning.LenderLoan
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveLenderLoan(ctx, q) })
	case "record-escrow-disbursement":
		var q planning.EscrowDisbursement
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.RecordEscrowDisbursement(ctx, q) })
	case "record-loan-payment":
		var q planning.RecordLoanPaymentRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.RecordLoanPayment(ctx, q) })
	case "save-reimbursement-claim":
		var q planning.SaveReimbursementClaimRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveReimbursementClaim(ctx, q) })
	case "reimbursement-claims":
		var q planning.ReimbursementClaimsRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ReimbursementClaims(ctx, q) })
	case "loan-register":
		var q planning.LoanRegisterRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.LoanRegister(ctx, q) })
	case "attribute-bank-posting":
		var q planning.AttributeBankPostingRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.AttributeBankPosting(ctx, q) })
	case "quote-envelope-priorities":
		var q planning.EnvelopePrioritiesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.QuoteEnvelopePriorities(ctx, q) })
	case "quote-envelope-target":
		var q planning.EnvelopeTargetRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.QuoteEnvelopeTarget(ctx, q) })
	case "save-category-spending-target":
		var q planning.SaveCategorySpendingTargetRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveCategorySpendingTarget(ctx, q) })
	case "category-spending-plan":
		var q planning.CategorySpendingPlanRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CategorySpendingPlan(ctx, q) })
	case "category-envelopes":
		var q planning.EnvelopeRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CategoryEnvelopes(ctx, q) })
	case "move-category-funds":
		var q planning.CategoryMove
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.MoveCategoryFunds(ctx, q) })
	case "investable-surplus":
		var q planning.InvestableSurplusRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.InvestableSurplus(ctx, q) })
	case "compare-retirement-spending":
		var q planning.SpendingChoicesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CompareRetirementSpending(ctx, q) })
	case "retirement-spending-baseline":
		var q planning.RetirementSpendingBaselineRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.RetirementSpendingBaseline(ctx, q) })
	case "category-spending":
		var q planning.CategorySpendingRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CategorySpending(ctx, q) })
	case "bank-transfers":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.BankTransfers(ctx) })
	case "preview-bank-statement", "import-bank-statement":
		var q planning.BankStatementRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			if op == "preview-bank-statement" {
				return h.PreviewBankStatement(ctx, q)
			}
			return h.ImportBankStatement(ctx, q)
		})
	case "budget-calendar":
		var q planning.CashCalendarPeriod
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CashCalendar(ctx, q) })
	case "compare-plans":
		var q comparePlansRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return planning.ComparePlansWithOptions(ctx, q.Baseline, q.Alternative, q.Options)
	case "use-budget-cash":
		var q planning.BudgetCashRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.UseBudgetCash(ctx, q) })
	case "saved-forecast-receipt":
		var q savedReceiptRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			if q.ReimbursementClaims != nil || q.BrokerageAllocation != nil || q.AccountIDs != nil || q.ExpectedRevisions != nil || q.CardLiabilities != nil || q.LoanLiabilities != nil || q.ExpectedSourceVersion != nil {
				return h.ForecastWithAccountsReceipt(ctx, planning.InventoryForecastRequest{ReimbursementClaims: q.ReimbursementClaims, BrokerageAllocation: q.BrokerageAllocation, Scenario: q.Scenario, Months: q.Months, CardLiabilities: q.CardLiabilities, LoanLiabilities: q.LoanLiabilities, AccountIDs: q.AccountIDs, ExpectedRevisions: q.ExpectedRevisions, ExpectedSourceVersion: q.ExpectedSourceVersion})
			}
			return h.ForecastWithReceipt(ctx, q.Scenario, q.Months)
		})
	case "saved-forecast", "saved-forecast-summary":
		var q savedForecastRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			rows, err := h.Forecast(ctx, q.Scenario, q.Months)
			if err == nil && op == "saved-forecast-summary" {
				return planning.SummarizeForecast(rows)
			}
			return rows, err
		})
	case "replay-forecast":
		var receipt planning.ForecastReceipt
		if err := json.Unmarshal(raw, &receipt); err != nil {
			if errors.Is(err, planning.ErrIncompatibleReceipt) {
				return nil, err
			}
			return nil, contractjson.Invalid(err)
		}
		return planning.ReplayForecast(ctx, receipt)
	case "budget-records":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.BudgetRecords(ctx) })
	case "budget-month":
		var q monthRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.MonthlyBudget(ctx, q.Month) })
	case "review":
		var q reviewRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.Review(ctx, q.Scenario, q.AsOf) })
	case "set-opening-cash":
		var q cashRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			r, err := h.SetOpeningCash(ctx, q.Date, q.Amount, q.Revision)
			return revisionReceipt{r}, err
		})
	case "delete-entry":
		var q deleteEntryRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return deletedEntry{q.ID}, h.DeleteEntry(ctx, q.ID, q.Revision)
		})
	case "reconcile-month":
		var q reconcileMonthRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ReconcileMonth(ctx, q.Month, q.Actual, q.Revision) })
	case "save-quotes":
		var q saveQuotesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return struct{}{}, h.SaveQuotes(ctx, q.Items) })
	case "list-quotes":
		var q listQuotesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.Quotes(ctx, q.Symbols) })
	case "save-entry":
		var q entryRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			r, err := h.SaveEntry(ctx, q.Entry, q.Revision)
			if _, ok := planning.InputPointer(err); ok {
				err = contractjson.At("entry", err)
			}
			return revisionReceipt{r}, err
		})
	case "list-scenarios":
		var q listScenariosRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ListScenarios(ctx, q.IncludeArchived) })
	case "get-scenario", "extract-scenario":
		var q scenarioIDRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			if op == "extract-scenario" {
				return h.ExtractScenario(ctx, q.Scenario)
			}
			return h.GetScenario(ctx, q.Scenario)
		})
	case "fork-scenario":
		var q forkScenarioRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ForkScenario(ctx, q.Source, q.Target, q.Revision) })
	case "edit-scenario":
		var q editScenarioRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.EditScenario(ctx, q.Scenario, q.Revision, q.Path, q.Value)
		})
	case "compare-scenarios":
		var q compareScenariosRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.CompareScenarios(ctx, q.Baseline, q.Alternative, q.Months)
		})
	case "archive-scenario":
		var q scenarioRevisionRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ArchiveScenario(ctx, q.Scenario, q.Revision) })
	case "create-scenario":
		var q scenarioRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			created, err := h.CreateScenarioDocument(ctx, q.Scenario, q.Plan)
			if _, ok := planning.InputPointer(err); ok {
				err = contractjson.At("plan", err)
			}
			return scenarioRevisionRequest{Scenario: created.Scenario, Revision: created.Revision}, err
		})
	default:
		return nil, unknownOperation(op, "planfi ops")
	}
}

type revisionReceipt struct {
	Revision string `json:"revision"`
}

func operationHelp(name string, out io.Writer) error {
	if name == "catalog" || name == "list" {
		_, err := fmt.Fprintf(out, "Usage: planfi [--json] ops %s [-domain DOMAIN] [-search TEXT]\nList operation names, descriptions and household access. Both planfi ops list and planfi ops catalog show the same registry.\nInspect an operation with planfi ops schema NAME and find bundled forecast requests with planfi ops examples.\n", name)
		return err
	}
	utilities := map[string]string{"sample": "sample NAME", "example": "example [NAME]", "examples": "examples", "schema": "schema [-compact] [-example] NAME | schema -result NAME | schema plan", "typescript": "typescript NAME"}
	if syntax, ok := utilities[name]; ok {
		_, err := fmt.Fprintf(out, "Usage: planfi ops %s\n", syntax)
		return err
	}
	op, ok := findOperation(name)
	if !ok {
		return unknownOperation(name, "planfi help ops")
	}
	if name == "use-budget-cash" {
		if _, err := io.WriteString(out, `Usage: planfi --db TARGET ops use-budget-cash [REQUEST.json|-]
Supply a JSON request, for example {"scenario":"baseline","revision":1,"action":"link","month":"2024-01"}.
Use link to refresh Budget cash on forecast or copy to store the amount once.
Select YYYY-MM, opening, current, or latest (default: latest reconciled month).
Use unlink to resume the stored assumption or status to inspect the source. Omit month for both.
Supply the current scenario revision for link, copy and unlink. Omit revision for status.
The result contains revision, linked and observation, with a dated USD amount when known.
`); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(out, "Usage: planfi [--json] ops %s [REQUEST.json|-]\n\n%s\n", name, op.Description); err != nil {
			return err
		}
	}
	access := map[string]string{"none": "Runs without a household database.", "read": "Reads the selected household.", "write": "Writes to the selected household.", "action-dependent": "Household access depends on the requested action."}
	if _, err := fmt.Fprintf(out, "%s\nPass one JSON file or pipe a request on stdin.\nRequest and result fields: planfi ops schema %s\n", access[op.HouseholdAccess], name); err != nil {
		return err
	}
	switch name {
	case "forecast", "forecast-summary", "validate-forecast":
		_, err := fmt.Fprintf(out, "Try: planfi ops example | planfi --json ops %s\n", name)
		return err
	case "investment-target":
		_, err := fmt.Fprintln(out, "Try: planfi invest example investment-target | planfi --json ops investment-target")
		return err
	}
	return nil
}

func operations(ctx context.Context, path string, args []string, in io.Reader, out io.Writer) error {
	journalText := len(args) >= 2 && args[0] == "export-bank-journal" && args[1] == "--text"
	reportHTML := len(args) >= 2 && (args[0] == "security-report" || args[0] == "currency-security-report") && args[1] == "--html"
	if journalText || reportHTML {
		args = append([]string{args[0]}, args[2:]...)
	}
	if len(args) == 0 || len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		_, err := io.WriteString(out, opsUsage)
		return err
	}
	if len(args) == 2 && args[0] == "help" {
		return operationHelp(args[1], out)
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		return operationHelp(args[0], out)
	}
	if args[0] == "catalog" || args[0] == "list" {
		flags := flag.NewFlagSet("ops catalog", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		domain := flags.String("domain", "", "operation domain")
		search := flags.String("search", "", "case-insensitive search")
		if err := flags.Parse(args[1:]); err != nil {
			return contractjson.Invalid(err)
		}
		if flags.NArg() != 0 {
			return contractjson.Invalid(errors.New("usage: planfi ops catalog [-domain DOMAIN] [-search TEXT]"))
		}
		if *domain != "" && !slices.Contains(operationDomains, *domain) {
			return contractjson.Invalid(fmt.Errorf("unknown domain %q; choose from %s", *domain, strings.Join(operationDomains, ", ")))
		}
		return json.NewEncoder(out).Encode(listOperations(*domain, *search))
	}
	if args[0] == "typescript" {
		if len(args) != 2 {
			return contractjson.Invalid(errors.New("usage: planfi ops typescript NAME"))
		}
		return operationTypeScript(args[1], out)
	}
	if args[0] == "schema" {
		if len(args) == 2 && args[1] == "plan" {
			plan, err := planwire.DescribeFor("NetWorthInputSchema")
			if err != nil {
				return err
			}
			return json.NewEncoder(out).Encode(plan)
		}
		flags := flag.NewFlagSet("ops schema", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		resultOnly := flags.Bool("result", false, "print the standalone result schema")
		compact := flags.Bool("compact", false, "use compact references")
		example := flags.Bool("example", false, "include a synthetic example request")
		if err := flags.Parse(args[1:]); err != nil {
			return contractjson.Invalid(err)
		}
		if flags.NArg() != 1 {
			return contractjson.Invalid(errors.New("usage: planfi ops schema [-compact] [-example] NAME or planfi ops schema plan"))
		}
		name := flags.Arg(0)
		if *resultOnly {
			if *compact || *example {
				return contractjson.Invalid(errors.New("use -result on its own"))
			}
			result, err := resultDocument(name)
			if err != nil {
				return err
			}
			return json.NewEncoder(out).Encode(result)
		}
		contract, err := describeOperation(name, *compact)
		if err != nil {
			return err
		}
		if *example {
			contract.ExampleRequest, err = exampleRequest(name)
			if err != nil {
				return err
			}
		}
		return json.NewEncoder(out).Encode(contract)
	}
	if args[0] == "sample" {
		if len(args) != 2 {
			return contractjson.Invalid(errors.New("usage: planfi ops sample NAME"))
		}
		request, err := exampleRequest(args[1])
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(request)
	}
	if args[0] == "example" {
		switch len(args) {
		case 1:
			_, err := io.WriteString(out, samples.ForecastRequest())
			return err
		case 2:
			for _, example := range samples.ForecastExamples() {
				if example.Name == args[1] {
					_, err := io.WriteString(out, example.Request)
					return err
				}
			}
			return contractjson.Invalid(fmt.Errorf("unknown forecast example %q; run planfi ops examples", args[1]))
		default:
			return contractjson.Invalid(errors.New("expected at most one example name; run planfi ops examples"))
		}
	}
	if args[0] == "examples" {
		if len(args) != 1 {
			return contractjson.Invalid(errors.New("usage: planfi ops examples"))
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(samples.ForecastExamples())
	}
	if _, found := findOperation(args[0]); !found {
		return unknownOperation(args[0], "planfi ops")
	}
	if len(args) > 2 {
		return contractjson.Invalid(fmt.Errorf("usage: planfi ops %s [REQUEST.json|-]; supply one input", args[0]))
	}
	source := "stdin"
	if len(args) == 2 && args[1] != "-" {
		if strings.HasPrefix(args[1], "--") {
			return contractjson.Invalid(fmt.Errorf("unexpected option %q after the operation; put global flags before ops, for example planfi --json ops %s request.json", args[1], args[0]))
		}
		file, err := os.Open(args[1])
		if err != nil {
			return contractjson.Invalid(fmt.Errorf("open request file: %w", err))
		}
		defer file.Close()
		in = file
		source = args[1]
	} else if len(args) == 1 && inputcli.Terminal(in) {
		return fmt.Errorf("%w; run planfi ops %s request.json", inputcli.ErrInput, args[0])
	}
	var limit int64 = 4 << 20
	if args[0] == "replay-forecast" {
		limit = maxReceiptBytes
	}
	b, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return err
	}
	if int64(len(b)) > limit {
		return contractjson.Invalid(fmt.Errorf("operation request exceeds %d MiB", limit>>20))
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return fmt.Errorf("%w; expected one JSON document for %s; see planfi help ops %s", inputcli.ErrInput, args[0], args[0])
	}
	v, err := typedOperation(ctx, path, args[0], source, b)
	if err != nil {
		return err
	}
	if args[0] == "saved-forecast-receipt" {
		// Every receipt emitted on this interface must fit the replay input limit.
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if len(raw)+1 > maxReceiptBytes {
			return fmt.Errorf("forecast receipt exceeds %d MiB; use the Go API for this household", maxReceiptBytes>>20)
		}
		_, err = out.Write(append(raw, '\n'))
		return err
	}
	if reportHTML {
		if report, ok := v.(planning.CurrencySecurityReportResult); ok {
			return writeCurrencySecurityReport(out, report)
		}
		return writeSecurityReport(out, v.(planning.SecurityReportResult))
	}
	if journalText {
		_, err := io.WriteString(out, v.(planning.BankJournal).Journal)
		return err
	}
	return json.NewEncoder(out).Encode(v)
}
