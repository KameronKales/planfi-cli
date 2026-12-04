package cli

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	inputcli "github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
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
	Description     string `json:"description"`
	HouseholdAccess string `json:"householdAccess"`
}

type operationDefinition struct {
	operationInfo
	input, output reflect.Type
}

func operation[I, O any](name, description, access string) operationDefinition {
	return operationDefinition{operationInfo{name, description, access}, reflect.TypeFor[I](), reflect.TypeFor[O]()}
}

// The catalog contains the JSON document operations. Catalog (also list), schema, example
// and examples take command-line arguments and never consume an input document.
var operationDefinitions = []operationDefinition{
	operation[planning.ReportingCurrency, planning.ReportingCurrency]("set-reporting-currency", "Set the currency in which the household sees its budget and net worth.", "write"),
	operation[planning.SaveExchangeRatesRequest, planning.SaveExchangeRatesResult]("save-exchange-rates", "Store dated exchange-rate observations in either direction.", "write"),
	operation[planning.SaveCurrencyBudgetRecordsRequest, planning.SaveCurrencyBudgetRecordsResult]("save-currency-budget-records", "Record native account openings, spending, transfers and monthly targets.", "write"),
	operation[planning.HouseholdCurrencyReportRequest, planning.HouseholdCurrencyReport]("household-currency-report", "Show household net worth at closing rates and spending at posting-date rates.", "read"),
	operation[planning.BankRegisterChangesRequest, planning.BankRegisterChangesResult]("bank-register-changes", "Read a bank register snapshot or changed postings and removed IDs since an account cursor.", "read"),
	operation[scenarioRevisionRequest, planning.ScenarioInfo]("archive-scenario", "Archive a saved scenario at its observed revision.", "write"),
	operation[planning.CashCalendarPeriod, planning.CashCalendar]("budget-calendar", "Read daily cash, dated postings and reserve breaches from one saved household.", "read"),
	operation[monthRequest, planning.BudgetMonth]("budget-month", "Read scheduled calendar flows, covered balances and reconciliation.", "read"),
	operation[struct{}, planning.BudgetRecords]("budget-records", "Read opening cash, scheduled entries and their revisions.", "read"),
	operation[comparePlansRequest, planning.DecisionComparison]("compare-plans", "Compare two supplied plans and their historical retirement outcomes.", "none"),
	operation[compareScenariosRequest, planning.ForecastComparison]("compare-scenarios", "Compare two saved scenarios over the same horizon.", "read"),
	operation[scenarioRequest, scenarioRevisionRequest]("create-scenario", "Create an investment scenario with a canonical plan.", "write"),
	operation[editScenarioRequest, planning.ScenarioInfo]("edit-scenario", "Edit one plan field at the observed scenario revision.", "write"),
	operation[scenarioIDRequest, planning.Plan]("extract-scenario", "Export a plan with its current effective cash.", "read"),
	operation[planning.Plan, []planning.MonthBalance]("forecast", "Project a supplied plan with bundled data.", "none"),
	operation[planning.Plan, planning.ForecastSummary]("forecast-summary", "Summarize funding and liquidity for a supplied plan.", "none"),
	operation[forkScenarioRequest, planning.ScenarioInfo]("fork-scenario", "Create an independent alternative from a saved revision.", "write"),
	operation[scenarioIDRequest, planning.ScenarioRecord]("get-scenario", "Read a saved plan, revision and selected cash source.", "read"),
	operation[planning.BankJournalRequest, planning.BankJournal]("export-bank-journal", "Write a checked single-account deposit journal; use --text for hledger output.", "read"),
	operation[planning.BankReconciliationRequest, planning.BankReconciliation]("preview-bank-reconciliation", "Compare one owned account with its dated statement.", "read"),
	operation[planning.BankReconciliationRequest, planning.BankReconciliation]("finish-bank-reconciliation", "Confirm a zero-difference account statement and preserve the selected postings.", "write"),
	operation[planning.BankCorrectionHistoryRequest, []planning.BankCorrectionEvidence]("bank-correction-history", "Read the confirmed correction chain for a bank posting.", "read"),
	operation[bankDestinationRequest, []planning.BankReconciliation]("bank-reconciliations", "List completed statement receipts for an owned account.", "read"),
	operation[planning.MerchantRule, planning.MerchantRule]("save-merchant-rule", "Create, edit or disable a merchant category rule at its current revision.", "write"),
	operation[struct{}, []planning.MerchantRule]("merchant-rules", "List merchant category rules and their current revisions.", "read"),
	operation[planning.LenderLoan, planning.LenderLoan]("save-lender-loan", "Save a dated opening principal for a lender loan.", "write"),
	operation[planning.EscrowDisbursement, planning.EscrowDisbursement]("record-escrow-disbursement", "Record a servicer payment from restricted mortgage escrow.", "write"),
	operation[planning.RecordLoanPaymentRequest, planning.AttributedBankPosting]("record-loan-payment", "Apply reviewed principal and interest to an existing bank debit.", "write"),
	operation[planning.SaveReimbursementClaimRequest, planning.SavedReimbursementClaim]("save-reimbursement-claim", "Save a third-party claim against a checking purchase and its reviewed repayments and write-offs.", "write"),
	operation[planning.ReimbursementClaimsRequest, planning.ReimbursementClaimsReport]("reimbursement-claims", "Review outstanding claims, actual repayments and household cost at a dated close.", "read"),
	operation[planning.LoanRegisterRequest, planning.LoanRegisterReport]("loan-register", "Inspect dated payments, outstanding principal and cash less this loan.", "read"),
	operation[planning.AttributeBankPostingRequest, planning.AttributedBankPosting]("attribute-bank-posting", "Replace category allocations for an observed purchase or refund at its current revision.", "write"),
	operation[planning.EnvelopePrioritiesRequest, planning.EnvelopePrioritiesResult]("quote-envelope-priorities", "Split available household cash across dated envelope targets in the supplied priority order.", "read"),
	operation[planning.EnvelopeTargetRequest, planning.EnvelopeTargetQuote]("quote-envelope-target", "Quote monthly assignments from available cash to a category before a dated target.", "read"),
	operation[planning.SaveCategorySpendingTargetRequest, planning.CategorySpendingPlanReport]("save-category-spending-target", "Set or clear a monthly category spending target without assigning cash.", "write"),
	operation[planning.CategorySpendingPlanRequest, planning.CategorySpendingPlanReport]("category-spending-plan", "Compare a monthly target with posted net spending and its month-end funded balance.", "read"),
	operation[planning.EnvelopeRequest, planning.EnvelopeReport]("category-envelopes", "Read household cash, unassigned cash and category balances as of a date.", "read"),
	operation[planning.CategoryMove, planning.EnvelopeReport]("move-category-funds", "Assign available cash, release it or move it between categories without a bank posting.", "write"),
	operation[planning.InvestableSurplusRequest, planning.InvestableSurplusResult]("investable-surplus", "Quote a one-time transfer to a named brokerage through a chosen date, optionally capped by a funding account with the first feasible date for a target.", "read"),
	operation[planning.SpendingChoicesRequest, planning.SpendingChoicesResult]("compare-retirement-spending", "Compare annual spending options against every monthly cash reserve and spending requirement of one saved household scenario.", "read"),
	operation[planning.RetirementSpendingBaselineRequest, planning.RetirementSpendingBaselineResult]("retirement-spending-baseline", "Estimate annual retirement spending from named categories and reconciled bank accounts across complete months.", "read"),
	operation[planning.CategorySpendingRequest, planning.CategorySpendingReport]("category-spending", "Reconcile posted purchases, refunds and net spending by category for one month.", "read"),
	operation[struct{}, []planning.BankTransfer]("bank-transfers", "Read paired and pending transfers with their observed account movements.", "read"),
	operation[planning.BankStatementRequest, planning.BankStatementResult]("import-bank-statement", "Apply a reviewed USD bank or credit-card statement in OFX/QFX or mapped CSV and explicitly confirmed corrections atomically.", "write"),
	operation[planning.BankStatementRequest, planning.BankStatementResult]("preview-bank-statement", "Preview bank and credit-card postings in OFX/QFX or mapped CSV, schedule matches, unresolved row identities, conflicts and bank correction evidence.", "read"),
	operation[planning.InventoryRebalanceRequest, planning.InventoryRebalanceResult]("rebalance-with-accounts", "Preview an allocation and account-specific trades using selected statement revisions.", "read"),
	operation[investmentAccountLookup, []planning.InvestmentAccountDetail]("investment-valuations", "Read retained statement revisions and corrections for one named account.", "read"),
	operation[planning.PostBrokerageInterestRequest, planning.InvestmentAccountDetail]("post-brokerage-interest", "Credit an actual positive USD bank-sweep interest payment to a taxable brokerage.", "write"),
	operation[planning.PostBrokerageSplitRequest, planning.InvestmentAccountDetail]("post-brokerage-split", "Apply a same-security split to all open lots in a taxable brokerage.", "write"),
	operation[planning.PostBrokerageDividendRequest, planning.InvestmentAccountDetail]("post-brokerage-dividend", "Post a USD dividend and optional linked same-day reinvestment.", "write"),
	operation[planning.BrokerageLotTransferRequest, planning.BrokerageLotTransferResult]("transfer-brokerage-lot", "Move a specific tracked equity lot in kind between the same owners’ taxable brokerages, preserving acquisition date and basis.", "write"),
	operation[planning.PostBrokerageTradeRequest, planning.InvestmentAccountDetail]("post-brokerage-trade", "Post a settled US equity purchase or specific-lot sale. A new sale receipt includes the acquisition date and holding term.", "write"),
	operation[planning.InvestmentFlow, planning.InvestmentFlow]("save-investment-flow", "Record one actual deposit, withdrawal or owned-account transfer by stable ID.", "write"),
	operation[planning.CurrencySecurityReportRequest, planning.CurrencySecurityReportResult]("currency-security-report", "Measure each security's performance using dated FX in the household reporting currency. Use --html for a private interactive file.", "read"),
	operation[planning.SecurityReportRequest, planning.SecurityReportResult]("security-report", "Filter and sort observed security performance. Use --html to write a private offline report.", "read"),
	operation[planning.PortfolioPerformanceRequest, planning.PortfolioPerformanceResult]("portfolio-performance", "Measure household returns with optional dated benchmark and per-security contribution reports.", "read"),
	operation[planning.InventoryForecastRequest, planning.InventoryForecastResult]("forecast-with-accounts", "Preview selected statements. Set brokerageAllocation.cashAnnualReturn to model settled cash separately. Copy sourceVersion to expectedSourceVersion to accept the reviewed sources.", "read"),
	operation[investmentAccountLookup, planning.InvestmentAccountDetail]("get-investment-account", "Open one household account by stable ID or exact display name.", "read"),
	operation[planning.InvestmentAccountFilter, planning.InvestmentInventory]("list-investment-accounts", "List matching account balances by institution, optionally as of a historical close.", "read"),
	operation[planning.SaveInvestmentAccountRequest, planning.InvestmentAccountDetail]("save-investment-account", "Save a dated account, optional USD holdings and a sourced native-currency valuation.", "write"),
	operation[planning.SeededSpendingRequest, planning.SeededSpendingResult]("simulate-spending-paths", "Sample repeatable paired monthly real returns and measure unpaid retirement spending.", "none"),
	operation[planning.PathSeverityRequest, planning.PathSeverityResult]("assess-spending-paths", "Compare funding and unpaid spending across equally weighted real return paths.", "none"),
	operation[planning.InvestmentTargetRequest, planning.InvestmentTargetResult]("investment-target", "Find the minimum monthly deposit for an investment goal.", "none"),
	operation[listScenariosRequest, []planning.ScenarioInfo]("list-scenarios", "List active scenarios or include archived scenarios.", "read"),
	operation[planning.AccountCashRequest, planning.AccountCashForecast]("project-account-cash", "Project daily balances, transfers and reserve breaches by operating account.", "none"),
	operation[planning.CashCalendarRequest, planning.CashCalendar]("project-cash-calendar", "Project daily cash and reserve breaches from a supplied schedule.", "none"),
	operation[planning.ForecastReceipt, []planning.MonthBalance]("replay-forecast", "Verify captured inputs and reproduce their monthly balances.", "none"),
	operation[reviewRequest, planning.Review]("review", "Preview a dated household review.", "read"),
	operation[deleteEntryRequest, deletedEntry]("delete-entry", "Delete a scheduled Budget entry at its current revision.", "write"),
	operation[reconcileMonthRequest, planning.BudgetMonth]("reconcile-month", "Confirm or correct actual closing cash for a completed Budget month.", "write"),
	operation[saveQuotesRequest, struct{}]("save-quotes", "Save dated USD unit prices in one transaction.", "write"),
	operation[listQuotesRequest, []planning.QuoteObservation]("list-quotes", "Read saved dated security quotes, optionally filtered by symbol.", "read"),
	operation[entryRequest, revisionReceipt]("save-entry", "Create or revise a scheduled Budget entry.", "write"),
	operation[savedForecastRequest, []planning.MonthBalance]("saved-forecast", "Project a saved scenario with its household inputs.", "read"),
	operation[savedReceiptRequest, planning.ForecastReceipt]("saved-forecast-receipt", "Capture portable forecast inputs. With selected accounts, expectedSourceVersion checks the sources you reviewed.", "read"),
	operation[savedForecastRequest, planning.ForecastSummary]("saved-forecast-summary", "Summarize funding and liquidity for a saved scenario.", "read"),
	operation[cashRequest, revisionReceipt]("set-opening-cash", "Create or revise dated opening cash.", "write"),
	operation[planning.BudgetCashRequest, planning.BudgetCashSelection]("use-budget-cash", "Inspect, link, copy or unlink Budget cash for a scenario.", "action-dependent"),
	operation[planning.Plan, forecastValidation]("validate-forecast", "Check a supplied plan and projection horizon without calculating balances.", "none"),
}

func listOperations() []operationInfo {
	items := make([]operationInfo, len(operationDefinitions))
	for i, op := range operationDefinitions {
		items[i] = op.operationInfo
	}
	return items
}

type schema = map[string]any
type operationContract struct {
	operationInfo
	Request schema `json:"requestSchema"`
	Result  schema `json:"resultSchema"`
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
	return operationContract{op.operationInfo, request, result}, err
}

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
	if request {
		switch name {
		case "forecast", "forecast-summary", "validate-forecast":
			root = schema{"oneOf": []schema{planRef, objectSchema(schema{"plan": planRef, "months": monthsSchema}, "plan", "months")}}
		case "use-budget-cash":
			// The Go request treats empty selectors and a zero inspection revision
			// as omitted. Actual writes always require a positive saved revision.
			revision := schema{"type": "integer", "minimum": 1}
			emptyMonth := schema{"const": ""}
			root["oneOf"] = []schema{
				{"properties": schema{"action": schema{"const": "status"}, "month": emptyMonth, "revision": schema{"const": 0}}},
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
	if compact && !request {
		compactResultFields(doc, name)
	}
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
			props[key] = schema{"$ref": "urn:planfi:schema:" + name + ":result#" + path + "/properties/" + contractjson.Escape(key)}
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
	if owner == reflect.TypeFor[planning.CurrencySecurityReportRequest]() && key == "currency" {
		return schema{"type": "string", "description": "Optional reporting currency. Omit to use the stored household setting, initially USD."}
	}
	if (owner == reflect.TypeFor[planning.SecurityReportRequest]() || owner == reflect.TypeFor[planning.CurrencySecurityReportRequest]()) && key == "completeRecords" {
		return schema{"type": "boolean", "const": true, "description": "Confirm fully identified endpoint securities and complete intervening activity."}
	}
	switch {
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
	case owner == reflect.TypeFor[planning.BankCSVMapping]() && key == "accountType":
		return schema{"type": "string", "enum": []string{"deposit", "credit-card"}, "default": "deposit", "description": "Choose credit-card for a signed issuer CSV. Omit for checking or savings."}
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
	case owner == reflect.TypeFor[planning.SeededSpendingRequest]() && key == "pathCount":
		return schema{"type": "integer", "minimum": 1, "maximum": 10000}
	case owner == reflect.TypeFor[planning.SeededSpendingRequest]() && key == "blockMonths":
		return schema{"type": "integer", "minimum": 1, "maximum": 12000}
	case key == "months" && t.Kind() == reflect.Int:
		return monthsSchema
	case key == "revision" && (owner == reflect.TypeFor[planning.BudgetCashRequest]() || owner == reflect.TypeFor[planning.SaveReimbursementClaimRequest]()):
		return schema{"type": "integer", "minimum": 0}
	case key == "revision" && t.Kind() == reflect.Int64:
		return schema{"type": "integer", "minimum": 1}
	case (key == "month" || key == "throughMonth") && (owner == reflect.TypeFor[monthRequest]() || owner == reflect.TypeFor[reconcileMonthRequest]() || owner == reflect.TypeFor[planning.CashCalendarRequest]() || owner == reflect.TypeFor[planning.CashCalendarPeriod]() || owner == reflect.TypeFor[planning.AccountCashRequest]()):
		return schema{"type": "string", "pattern": "^(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2])$"}
	case (owner == reflect.TypeFor[reviewRequest]() && key == "asOf") || (owner == reflect.TypeFor[cashRequest]() && key == "date"):
		return schema{"type": "string", "format": "date"}
	default:
		return w.describe(t)
	}
}
