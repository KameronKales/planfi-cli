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
  typescript NAME | -all | -domain DOMAIN  Generate TypeScript declarations for one operation, a domain or all operations.
  python NAME | -all | -domain DOMAIN  Generate Python TypedDict declarations for one operation, a domain or all operations.

forecast
  assess-spending-paths   Compare unpaid retirement spending across named real-return paths.
  backtest          Test retirement spending against historical monthly real returns.
  calculate         Run a named specialist calculator offline.
  compare-529-funding       Project 529 college funding and compare a SECURE 2.0 Roth rollover against liquidation.
  compare-healthcare-bridge Compare pre-65 ACA Marketplace vs. COBRA-first bridges and MAGI subsidy sensitivity, inline or from a saved scenario.
  compare-hsa-strategy      Compare paying medical expenses from an HSA now vs. investing and deferring reimbursement.
  compare-inherited-ira     Compare inherited Traditional/Roth IRA minimum_only, level_10_year, and lump_sum_year_10 schedules under Treas. Reg. §1.401(a)(9)-5.
  compare-plans     Compare two supplied plans, including historical decision analysis.
  compare-retirement-strategy  Compare multi-year retirement drawdown strategies, Roth conversion ladders, RMDs, Social Security taxation, and IRMAA/ACA cliffs, inline or from a saved scenario.
  compare-rmd-schedule  Compare annual RMDs with and without dated Qualified Charitable Distributions, inline or from saved household accounts/scenarios.
  compare-roth-conversions  Compare single-year Roth conversion headroom and cliff-capped candidates.
  compare-social-security-claiming   Compare claiming dates for two married workers, inline or from a saved scenario.
  forecast          Project a supplied plan, including any quoted private mortgage insurance.
                    For early Roth IRA spending, supply householdRmd.rothContributionBasis and withdrawalOrder.
                    Use documented exceptions for an eligible owner, calendar month, Form 5329 code and qualified amount.
                    For a younger sole spouse, supply beneficiary on each householdRmd.accounts entry.
                    For 2026+ federal Marketplace premiums, supply householdRmd.marketplaceCoverage (with futureRulesPolicy: "freeze_2026" for 2027+) and incomeTaxFunding.
                    For a worker receiving Social Security in 2026, supply householdRmd.retirementEarningsTest and incomeTaxFunding.socialSecurityTax.
                    For Medicare income-related premiums, supply householdRmd.medicareSurcharges.
                    For part-year MA/FL private 401(k) payments, supply householdBenefits.stateTax.
  forecast-summary  Summarize monthly retirement funding and liquidity.
  investment-target   Find the monthly deposit needed to reach a target balance.
  plan-529-superfunding  Evaluate a Form 709 5-year 529 superfunding election, remaining annual gift exclusions, and IRC §529(c)(4)(C) estate inclusion schedule.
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
  household-changes Poll incremental multi-domain household changes since a prior HouseholdState snapshot.
  household-opportunity-brief  Read a snapshot-consistent, urgency-prioritized household opportunity brief across available domains.
  household-state   Read deterministic revision markers across all household domains in one snapshot.
  review            Preview a dated household review.
  saved-backtest    Run rolling historical backtesting on a saved scenario.
  saved-forecast    Project a saved household scenario.
  saved-forecast-receipt  Forecast a scenario and capture its portable replay inputs.
                    With --json, save the result object as the receipt.
  saved-forecast-summary  Summarize a saved scenario's funding and liquidity.
  saved-spending-paths    Run seeded sequence-of-returns stress tests on a saved scenario.
  use-budget-cash   Link, copy, unlink or inspect Budget cash for a saved scenario.
                    Example: {"scenario":"baseline","revision":1,"action":"link","month":"2024-01"}

budget
  bill-variance     Compare scheduled Budget bills against matched actual bank postings over one or more months, detecting unmatched recurring debits and price drift.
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
  set-bill-override Replace or clear one month's amount for a recurring direct-cash bill.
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
  preview-bank-statement  Review bank and credit-card postings in OFX/QFX, institution CSV preset, or mapped CSV, schedule matches and bank corrections.
                          Issuer OFX accepts negative posted INT, FEE and SRVCHG charges.
                          Choose csvMapping.accountType=credit-card for an issuer CSV. Omit for deposits.
                          For CSV, map dates, payees and signed or debit/credit amounts. Supply a referenceColumn or use
                          referencePolicy review_missing and return reviewed csvReferences from preview.
                          For deposit CSVs with a balance after each posting, map runningBalance.column and its opening USD.
  delete-merchant-rule    Delete a merchant category rule at its observed revision.
  save-manual-posting     Create or revise a manual cash or card transaction on the ledger.
  void-manual-posting     Void a manual transaction at its observed revision.
  save-merchant-rule      Create, edit or disable a rule for future purchases.

envelopes
  category-envelopes   Inspect funded purposes and unassigned household cash as of a date.
  category-spending   Inspect gross bank purchases, refunds and net spending by category.
  category-spending-plan  Compare the target to posted spending and funded cash.
  move-category-funds Assign or move cash between categories without posting a bank transaction.
  quote-envelope-priorities Split assignable cash across dated targets in household priority order.
  quote-envelope-target   Plan monthly assignments to reach a category balance before its due date.
  delete-category-spending-target  Delete a monthly category spending target at its observed revision.
  save-category-spending-target  Set or clear a monthly category spending target.

brokerage
  archive-equity-grant        Archive a saved household equity grant at its observed revision.
  archive-hsa-receipt         Archive a saved household HSA qualified medical expense receipt at its observed revision.
  archive-investment-account  Archive an investment account at its observed revision.
  currency-security-report    Compare dated gains in household currency; use --html for a private offline file.
  evaluate-tax-loss-harvesting  Compute cent-exact federal tax-loss harvesting netting, MFS/single cap, carryforward, and NIIT savings.
  forecast-with-accounts      Preview selected balances or linked recurring expenses and pin a later forecast with sourceVersion.
  get-equity-grant            Read one saved household equity grant by stable ID.
  get-investment-account      Read one account and its holdings by ID or name.
  import-brokerage-statement  Atomically batch-import reviewed taxable USD brokerage activities from OFX/QFX, built-in CSV presets, or mapped CSV.
  investment-valuations       Read retained statement revisions and corrections for one named account.
  list-equity-grants          List saved household equity grants, hiding archived grants by default.
  list-hsa-receipts           List saved household HSA qualified medical expense receipts, hiding archived receipts by default.
  list-investment-accounts    List household accounts and balances by custodian, optionally as of a date.
  portfolio-performance       Measure actual returns, benchmark comparisons and optional per-security gains.
  post-brokerage-dividend     Post a cash dividend and optional linked reinvestment.
  post-brokerage-interest     Credit ordinary bank-sweep interest to settled brokerage cash.
  post-brokerage-split        Apply a forward or reverse split to all lots of one brokerage security.
  post-brokerage-trade        Record one executed taxable brokerage purchase or specific-lot sale.
  preview-brokerage-statement Preview taxable USD brokerage OFX/QFX or CSV rows, IRC section 1012 tax-lot relief, position reconciliation, and exclusions.
  project-equity-comp         Project exact-cent 2026 federal tax and cash-flow impacts for RSU vests, ISO OBBBA AMT / qualifying sales, and ESPP §423 dispositions, inline or from a saved grant.
  rebalance-with-accounts     Preview rebalancing trades using named account holdings.
  save-equity-grant           Create or update a saved RSU, ISO, or ESPP equity grant at its observed revision.
  save-hsa-receipt            Create or update a saved HSA qualified medical expense receipt with IRC §223(d)(2) establishment-date validation.
  save-investment-account     Save a dated statement, optional native-currency valuation and USD holdings.
  save-investment-flow        Record one actual deposit, withdrawal or owned-account transfer by stable ID.
  screen-tax-loss-harvesting  Screen active taxable brokerage lots for gross unrealized losses and 30-day lookback purchases.
  security-report             Filter and sort stored security gains; use --html for an offline interactive file.
  transfer-brokerage-lot       Move shares and original basis between same-owner taxable brokerages.

quotes
  list-quotes       Read saved dated security quotes, optionally filtered by symbol.
  save-quotes       Save dated USD unit prices in one transaction.

loans
  archive-lender-loan  Archive a lender loan at its observed revision.
  archive-real-estate-property  Archive a saved household real estate property at its observed revision.
  compare-debt-payoff  Compare minimums-only, avalanche and snowball payoff schedules on selected loans.
  compare-debt-vs-invest  Compare paying extra cash toward debt first vs investing extra cash with LTCG tax and deductible interest.
  compare-mortgage-refinance  Compare keeping a mortgage against a refinance offer across break-even, horizon and payoff dates.
  get-real-estate-property  Read one saved household real estate property by stable ID.
  list-lender-loans  List saved lender loans, hiding archived loans by default.
  list-real-estate-properties  List saved household real estate properties, hiding archived properties by default.
  loan-register  Inspect dated payments, outstanding principal and cash less this loan.
  project-real-estate  Project exact-cent 2026 federal tax and net sale proceeds (IRC §121, 27.5-year MACRS, §1250 recapture, NIIT, and live LenderLoan payoff), inline or from a saved property.
  record-escrow-disbursement  Record a tax or insurance payment from restricted escrow.
  record-loan-payment  Apply reviewed principal and interest to an existing bank debit.
  reimbursement-claims  Review outstanding claims by date and payer.
  save-lender-loan  Save a dated opening principal for a lender loan.
  save-real-estate-property  Create or update a saved primary, rental, or converted real estate property at its observed revision.
  save-reimbursement-claim  Record a purchase claim, repayment or write-off.

currency
  household-currency-report   Show household net worth at closing rates and spending at posting-date rates.
  save-currency-budget-records Record native account openings, spending, transfers and monthly targets.
  save-exchange-rates         Store dated exchange-rate observations in either direction.
  set-reporting-currency      Set the currency in which the household sees its budget and net worth.

For operations that take input, pass a JSON filename or pipe one document on stdin. Use - for explicit stdin. Choose the household with --db TARGET or PLANFI_DB.
Run planfi guide operations for the request fields, examples and money contract.
`

type readOnlyHouseholdKey struct{}

func withReadOnlyHousehold(ctx context.Context) context.Context {
	return context.WithValue(ctx, readOnlyHouseholdKey{}, true)
}

func isReadOnlyHousehold(ctx context.Context) bool {
	readOnly, _ := ctx.Value(readOnlyHouseholdKey{}).(bool)
	return readOnly
}

func openHousehold(ctx context.Context, path string) (*planning.Household, error) {
	if path == "" {
		path = os.Getenv("PLANFI_DB")
	}
	if path == "" {
		return nil, errors.New("supply --db or PLANFI_DB for this household operation")
	}
	if isReadOnlyHousehold(ctx) {
		return planning.OpenReadOnly(ctx, path)
	}
	return planning.Open(ctx, path)
}

func withHousehold(ctx context.Context, path string, fn func(*planning.Household) (any, error)) (any, error) {
	h, err := openHousehold(ctx, path)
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

func typedOperation(ctx context.Context, path, op, source string, raw []byte) (any, error) {
	if res, err, ok := dispatchForecastOp(ctx, path, op, source, raw); ok {
		return res, err
	}
	for _, dispatch := range []func(context.Context, string, string, []byte) (any, error, bool){
		dispatchScenarioOp,
		dispatchBudgetOp,
		dispatchBankOp,
		dispatchEnvelopeOp,
		dispatchBrokerageOp,
		dispatchLoanOp,
		dispatchQuoteOp,
		dispatchCurrencyOp,
	} {
		if res, err, ok := dispatch(ctx, path, op, raw); ok {
			return res, err
		}
	}
	for _, dispatch := range registeredDispatchers {
		if res, err, ok := dispatch(ctx, path, op, raw); ok {
			return res, err
		}
	}
	return nil, unknownOperation(op, "planfi ops")
}

// formatOpsUsage returns opsUsage plus any self-registered operations not already listed
// in the static usage text, so adding a new operation never requires editing cli/ops.go.
func formatOpsUsage() string {
	var extra []operationInfo
	for _, op := range operationDefinitions {
		if !strings.Contains(opsUsage, "  "+op.Name+" ") && !strings.Contains(opsUsage, "  "+op.Name+"\n") {
			extra = append(extra, op.operationInfo)
		}
	}
	if len(extra) == 0 {
		return opsUsage
	}
	slices.SortFunc(extra, func(a, b operationInfo) int {
		if a.Domain != b.Domain {
			return strings.Compare(a.Domain, b.Domain)
		}
		return strings.Compare(a.Name, b.Name)
	})
	var b strings.Builder
	b.WriteString(opsUsage)
	b.WriteString("\nAdditional registered operations\n")
	for _, op := range extra {
		fmt.Fprintf(&b, "  %s  [%s] %s\n", op.Name, op.Domain, op.Description)
	}
	return b.String()
}

func operationHelp(name string, out io.Writer) error {
	if name == "catalog" || name == "list" {
		_, err := fmt.Fprintf(out, "Usage: planfi [--json] ops %s [-domain DOMAIN] [-search TEXT]\nList operation names, descriptions and household access. Both planfi ops list and planfi ops catalog show the same registry.\nInspect an operation with planfi ops schema NAME and find bundled forecast requests with planfi ops examples.\n", name)
		return err
	}
	utilities := map[string]string{"sample": "sample NAME", "example": "example [NAME]", "examples": "examples", "schema": "schema [-compact] [-example] NAME | schema -result NAME | schema plan", "typescript": "typescript NAME | -all | -domain DOMAIN", "python": "python NAME | -all | -domain DOMAIN"}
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
		_, err := io.WriteString(out, formatOpsUsage())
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
		flags := flag.NewFlagSet("ops typescript", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		all := flags.Bool("all", false, "generate bundled declarations for all operations")
		domain := flags.String("domain", "", "generate bundled declarations for one operation domain")
		if err := flags.Parse(args[1:]); err != nil {
			return contractjson.Invalid(err)
		}
		domainSet := false
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "domain" {
				domainSet = true
			}
		})
		if *all && domainSet {
			return contractjson.Invalid(errors.New("use -all or -domain, not both"))
		}
		if *all || domainSet {
			if flags.NArg() != 0 {
				return contractjson.Invalid(errors.New("usage: planfi ops typescript NAME | planfi ops typescript -all | planfi ops typescript -domain DOMAIN"))
			}
			if domainSet && !slices.Contains(operationDomains, *domain) {
				return contractjson.Invalid(fmt.Errorf("unknown domain %q; choose from %s", *domain, strings.Join(operationDomains, ", ")))
			}
			return operationsTypeScript(*domain, out)
		}
		if flags.NArg() != 1 {
			return contractjson.Invalid(errors.New("usage: planfi ops typescript NAME | planfi ops typescript -all | planfi ops typescript -domain DOMAIN"))
		}
		return operationTypeScript(flags.Arg(0), out)
	}
	if args[0] == "python" {
		flags := flag.NewFlagSet("ops python", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		all := flags.Bool("all", false, "generate bundled declarations for all operations")
		domain := flags.String("domain", "", "generate bundled declarations for one operation domain")
		if err := flags.Parse(args[1:]); err != nil {
			return contractjson.Invalid(err)
		}
		domainSet := false
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "domain" {
				domainSet = true
			}
		})
		if *all && domainSet {
			return contractjson.Invalid(errors.New("use -all or -domain, not both"))
		}
		if *all || domainSet {
			if flags.NArg() != 0 {
				return contractjson.Invalid(errors.New("usage: planfi ops python NAME | planfi ops python -all | planfi ops python -domain DOMAIN"))
			}
			if domainSet && !slices.Contains(operationDomains, *domain) {
				return contractjson.Invalid(fmt.Errorf("unknown domain %q; choose from %s", *domain, strings.Join(operationDomains, ", ")))
			}
			return operationsPython(*domain, out)
		}
		if flags.NArg() != 1 {
			return contractjson.Invalid(errors.New("usage: planfi ops python NAME | planfi ops python -all | planfi ops python -domain DOMAIN"))
		}
		return operationPython(flags.Arg(0), out)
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
