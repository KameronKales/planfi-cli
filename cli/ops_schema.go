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
	if _, exists := customOperationSchemas[name]; exists {
		panic(fmt.Sprintf("duplicate cli operation schema registration: %s", name))
	}
	customOperationSchemas[name] = fn
}

// The catalog contains the JSON document operations. Catalog (also list), schema, example
// and examples take command-line arguments and never consume an input document.
// Domain and feature files register all operations via registerOperation in init().
var operationDefinitions []operationDefinition

var operationDomains = []string{"bank", "brokerage", "budget", "close", "currency", "documents", "envelopes", "evidence", "forecast", "goals", "governance", "loans", "mandate", "ownership", "packets", "quotes", "risk", "scenarios", "sources", "tax"}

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
	if customFn, ok := customOperationSchemas[name]; ok {
		customFn(root, request)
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
		}
	}
	// Never add document keywords to a shared field schema.
	doc := schema{}
	for k, v := range root {
		doc[k] = v
	}
	doc["$schema"] = schemaDraft

	if w.hasPlan {
		defs := schema{}
		if existing, ok := doc["$defs"].(schema); ok {
			for k, v := range existing {
				defs[k] = v
			}
		}
		if compact {
			defs["Plan"] = schema{"$ref": planSchemaURI}
		} else {
			plan, err := planwire.DescribeFor("NetWorthInputSchema")
			if err != nil {
				return nil, err
			}
			defs["Plan"] = plan
		}
		doc["$defs"] = defs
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
	case reflect.TypeFor[planning.RecurringObligationMeta]():
		return recurringObligationMetaSchema()
	case reflect.TypeFor[planning.StandingAuthContext]():
		return standingAuthContextSchema()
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
	case owner == reflect.TypeFor[planning.LenderLoan]() && key == "propertyId":
		return schema{"type": "string", "pattern": realEstateSlugPattern, "description": "Optional active real estate property ID linked to this loan."}
	case owner == reflect.TypeFor[planning.LenderLoan]() && key == "autopayAccountId":
		return schema{"type": "string", "pattern": realEstateSlugPattern, "description": "Optional checking/operating account slug used to autopay this loan."}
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
	case (owner == reflect.TypeFor[planning.BrokerageLot]() || owner == reflect.TypeFor[planning.BrokerageExecution]() || owner == reflect.TypeFor[planning.BrokerageLotMovement]()) && key == "holdingPeriodStart":
		return schema{"type": "string", "format": "date", "description": "Optional IRC section 1223(3) tacked holding-period start date (YYYY-MM-DD, on or before acquired) for a wash-sale replacement lot."}
	case owner == reflect.TypeFor[planning.BrokerageLot]() && key == "washSaleBasisAdjustment":
		return schema{"allOf": []schema{planwire.USDSchema(), {"properties": schema{"amount": schema{"pattern": `^([^-]|-0(\.0{1,2})?$)`}}}}, "description": "Optional nonnegative IRC section 1091(d) disallowed wash-sale loss basis adjustment reflected in the lot's adjusted basis (may exceed current costBasis after subsequent basis reductions such as nondividend distributions)."}
	case owner == reflect.TypeFor[planning.BrokerageLot]() && key == "acquired":
		return schema{"type": "string", "format": "date", "description": "Actual trade acquisition date of the lot (YYYY-MM-DD)."}
	case owner == reflect.TypeFor[planning.BrokerageExecution]() && key == "term":
		return schema{"type": "string", "enum": []string{"short", "long"}, "description": "Sale character for this specific lot. Eligible inherited stock is long-term; wash-sale replacement lots use holdingPeriodStart when set."}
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
	case owner == reflect.TypeFor[planning.ScreenTaxLossHarvestingRequest]() && key == "externalPurchases":
		return schema{"type": "array", "items": w.describe(t.Elem()), "description": "Optional caller-supplied purchases from external or unmodeled accounts (such as a spouse's account or outside IRA) checked within [asOf - 30 days, asOf]."}
	case owner == reflect.TypeFor[planning.ScreenTaxLossHarvestingRequest]() && key == "equivalentSymbolGroups":
		return schema{"type": "array", "items": schema{"type": "array", "minItems": 2, "items": schema{"type": "string", "minLength": 1}}, "description": "Optional disjoint groups of two or more caller-declared substantially identical symbols (for example [[\"VTI\", \"VTSAX\"]]) matched symmetrically during lookback wash-sale screening."}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingExternalPurchase]() && key == "accountId":
		return schema{"type": "string", "minLength": 1, "description": "Identifier for the external account reported in matching conflicts."}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingExternalPurchase]() && key == "accountKind":
		return schema{"type": "string", "enum": []string{"401k", "403b", "457b", "traditional-ira", "roth-ira", "hsa", "529", "brokerage", "other"}, "description": "Account type used with owners to classify potential wash-sale treatment."}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingExternalPurchase]() && key == "owners":
		return schema{"type": "array", "minItems": 1, "items": schema{"type": "string", "minLength": 1}, "description": "Account owner names compared case-insensitively against the candidate lot's account owners."}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingExternalPurchase]() && key == "symbol":
		return schema{"type": "string", "minLength": 1, "description": "Security ticker normalized before exact or equivalent-group matching."}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingExternalPurchase]() && key == "date":
		return schema{"type": "string", "format": "date", "description": "External purchase date (YYYY-MM-DD); only dates in [asOf - 30 days, asOf] flag conflicts."}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingExternalPurchase]() && key == "eventId":
		return schema{"type": "string", "minLength": 1, "description": "Optional caller-supplied trade or confirmation identifier echoed on matching conflicts."}
	case owner == reflect.TypeFor[planning.ScreenTaxLossHarvestingResult]() && (key == "asOf" || key == "lookbackFrom" || key == "forwardWindowThrough"):
		return schema{"type": "string", "format": "date"}
	case owner == reflect.TypeFor[planning.ScreenTaxLossHarvestingResult]() && key == "valuationStatus":
		return schema{"type": "string", "enum": []string{"complete", "incomplete"}}
	case owner == reflect.TypeFor[planning.ScreenTaxLossHarvestingResult]() && key == "purchaseCoverage":
		return schema{"type": "string", "enum": []string{"saved_same_symbol_only", "saved_and_external_same_symbol", "saved_with_equivalent_groups", "saved_and_external_with_equivalent_groups"}, "description": "Purchase sources and symbol matching scope included in the screen; unlisted outside accounts, missing date lists, options, ungrouped substantially identical securities and future purchases are not certified."}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingCandidate]() && (key == "statementAsOf" || key == "acquired" || key == "lookbackClearsOn"):
		return schema{"type": "string", "format": "date"}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingCandidate]() && key == "term":
		return schema{"type": "string", "enum": []string{"short", "long"}}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingConflict]() && key == "date":
		return schema{"type": "string", "format": "date"}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingConflict]() && key == "source":
		return schema{"type": "string", "enum": []string{"buy", "drip", "lot", "reported_date", "external"}}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingConflict]() && key == "potentialTreatment":
		return schema{"type": "string", "enum": []string{"taxable_deferral", "ira_permanent_disallowance", "review_required"}}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingConflict]() && key == "symbol":
		return schema{"type": "string", "minLength": 1, "description": "Normalized conflicting symbol when matched via equivalentSymbolGroups and different from the candidate lot's symbol."}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingDiagnostic]() && key == "scope":
		return schema{"type": "string", "enum": []string{"valuation", "purchases"}}
	case owner == reflect.TypeFor[planning.TaxLossHarvestingDiagnostic]() && key == "code":
		return schema{"type": "string", "enum": []string{"undated_account", "older_statement", "unitemized_balance", "untracked_holding", "missing_basis", "missing_quote", "stale_quote", "future_quote", "missing_symbol", "ambiguous_acquisition"}}
	case owner == reflect.TypeFor[planning.HouseholdVerification]() && key == "schemaVersion":
		return schema{"type": "integer", "minimum": 0, "description": "Logical PlanFi household storage schema version inspected."}
	case owner == reflect.TypeFor[planning.HouseholdIntegrityIssue]() && key == "code":
		return schema{"type": "string", "enum": []string{"invalid_json", "invalid_key", "orphan_reference", "tombstone_current_mismatch"}, "description": "Machine-readable integrity violation category."}
	default:
		return w.describe(t)
	}
}
