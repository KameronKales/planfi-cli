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

const opsUsageHeader = `Usage: planfi [--json] [--db TARGET] ops COMMAND
Discovery
  catalog, list [-domain DOMAIN] [-access ACCESS] [-search TEXT] [-exclude-deprecated]  Discover operations by domain, access mode, or keyword.
  schema [-compact] [-example] NAME  Print request and result schemas. Use -compact for an overview with references.
  sample NAME       Print the synthetic request JSON for one operation.
  schema -result NAME  Print a standalone result schema with its canonical URI.
  schema plan       Print the standalone canonical Invest Plan JSON Schema.
  examples          List bundled synthetic forecast requests by name.
  example [NAME]    Print a forecast request. Defaults to monthly-saving.
                    Try: planfi ops example retire-and-buy | planfi --json ops forecast
  typescript NAME | -all | -domain DOMAIN  Generate TypeScript declarations for one operation, a domain or all operations.
  python NAME | -all | -domain DOMAIN  Generate Python TypedDict declarations for one operation, a domain or all operations.
  go [-package NAME] NAME | -all | -domain DOMAIN  Generate Go wire declarations and Client methods for one operation, a domain or all operations.
`

var opsUsageDomainOrder = []string{
	"forecast",
	"scenarios",
	"budget",
	"bank",
	"envelopes",
	"brokerage",
	"quotes",
	"loans",
	"currency",
	"ownership",
	"documents",
	"risk",
	"mandate",
	"governance",
	"close",
	"packets",
	"sources",
	"goals",
	"tax",
	"evidence",
}

var opsUsageFootnotes = map[string][]string{
	"forecast": {
		`For early Roth IRA spending, supply householdRmd.rothContributionBasis and withdrawalOrder.`,
		`Use documented exceptions for an eligible owner, calendar month, Form 5329 code and qualified amount.`,
		`For a younger sole spouse, supply beneficiary on each householdRmd.accounts entry.`,
		`For 2026+ federal Marketplace premiums, supply householdRmd.marketplaceCoverage (with futureRulesPolicy: "freeze_2026" for 2027+) and incomeTaxFunding.`,
		`For a worker receiving Social Security in 2026, supply householdRmd.retirementEarningsTest and incomeTaxFunding.socialSecurityTax.`,
		`For Medicare income-related premiums, supply householdRmd.medicareSurcharges.`,
		`For part-year MA/FL private 401(k) payments, supply householdBenefits.stateTax.`,
	},
	"saved-forecast-receipt": {
		`With --json, save the result object as the receipt.`,
	},
	"use-budget-cash": {
		`Example: {"scenario":"baseline","revision":"1","action":"link","month":"2024-01"}`,
	},
	"project-cash-calendar": {
		`Set nextWeekday on a recurring entry to move weekends to Monday.`,
	},
	"preview-bank-statement": {
		`Issuer OFX accepts negative posted INT, FEE and SRVCHG charges.`,
		`Choose csvMapping.accountType=credit-card for an issuer CSV. Omit for deposits.`,
		`For CSV, map dates, payees and signed or debit/credit amounts. Supply a referenceColumn or use`,
		`referencePolicy review_missing and return reviewed csvReferences from preview.`,
		`For deposit CSVs with a balance after each posting, map runningBalance.column and its opening USD.`,
	},
}

const opsUsageFooter = `For operations that take input, pass a JSON filename or pipe one document on stdin. Use - for explicit stdin. Choose the household with --db TARGET or PLANFI_DB.
Run planfi guide operations for the request fields, examples and money contract.
`

type readOnlyHouseholdKey struct{}
type proposalStagingHouseholdKey struct{}
type standingAuthScopeKey struct{}

func withReadOnlyHousehold(ctx context.Context) context.Context {
	return context.WithValue(ctx, readOnlyHouseholdKey{}, true)
}

func isReadOnlyHousehold(ctx context.Context) bool {
	readOnly, _ := ctx.Value(readOnlyHouseholdKey{}).(bool)
	return readOnly
}

func withProposalStagingHousehold(ctx context.Context) context.Context {
	return context.WithValue(ctx, proposalStagingHouseholdKey{}, true)
}

func isProposalStagingHousehold(ctx context.Context) bool {
	staging, _ := ctx.Value(proposalStagingHouseholdKey{}).(bool)
	return staging
}

func withStandingAuthScope(ctx context.Context, scope planning.StandingAuthorizationScope) context.Context {
	return context.WithValue(ctx, standingAuthScopeKey{}, scope)
}

func standingAuthScopeFromContext(ctx context.Context) (planning.StandingAuthorizationScope, bool) {
	scope, ok := ctx.Value(standingAuthScopeKey{}).(planning.StandingAuthorizationScope)
	return scope, ok
}

func openHousehold(ctx context.Context, path string) (*planning.Household, error) {
	if path == "" {
		path = os.Getenv("PLANFI_DB")
	}
	if path == "" {
		return nil, errors.New("supply --db or PLANFI_DB for this household operation")
	}
	var (
		h   *planning.Household
		err error
	)
	switch {
	case isReadOnlyHousehold(ctx):
		h, err = planning.OpenReadOnly(ctx, path)
	case isProposalStagingHousehold(ctx):
		h, err = planning.OpenProposalStaging(ctx, path)
	default:
		h, err = planning.Open(ctx, path)
	}
	if err != nil {
		return nil, err
	}
	if scope, ok := standingAuthScopeFromContext(ctx); ok {
		scoped, scopeErr := h.WithStandingAuthorizationScope(scope)
		if scopeErr != nil {
			_ = h.Close()
			return nil, scopeErr
		}
		return scoped, nil
	}
	return h, nil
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

type requestSourceKey struct{}

func withRequestSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, requestSourceKey{}, source)
}

func requestSource(ctx context.Context) string {
	source, _ := ctx.Value(requestSourceKey{}).(string)
	return source
}

func typedOperation(ctx context.Context, path, op, source string, raw []byte) (any, error) {
	ctx = withRequestSource(ctx, source)
	if _, scoped := standingAuthScopeFromContext(ctx); scoped && !isReadOnlyHousehold(ctx) {
		if def, found := findOperation(op); found && def.HouseholdAccess != "read" && def.HouseholdAccess != "none" {
			entry, ok := planning.StandingAuthOpRegistryEntry(op)
			if !ok {
				return nil, fmt.Errorf("%w: %s: operation %q is not permitted under standing authorization", planning.ErrWriteNotPermitted, planning.StandingAuthReasonUnpermittedUnderStandingAuth, op)
			}
			switch entry.Disposition {
			case planning.StandingAuthDispositionAlwaysDenied:
				return nil, fmt.Errorf("%w: %s: operation %q is not permitted under standing authorization", planning.ErrWriteNotPermitted, entry.DenyReason, op)
			case planning.StandingAuthDispositionStagingOnly:
				ctx = withProposalStagingHousehold(ctx)
			case planning.StandingAuthDispositionAllowClass:
				// Permitted at Layer 1; Layer 2 WithStandingAuthorizationScope enforces
				// transactional authorization, actor/clock binding, and collection guards.
			default:
				return nil, fmt.Errorf("%w: %s: operation %q is not permitted under standing authorization", planning.ErrWriteNotPermitted, planning.StandingAuthReasonUnpermittedUnderStandingAuth, op)
			}
		}
	}
	for _, dispatch := range registeredDispatchers {
		if res, err, ok := dispatch(ctx, path, op, raw); ok {
			return res, err
		}
	}
	return nil, unknownOperation(op, "planfi ops")
}

// formatOpsUsage dynamically renders the ops help output grouped by canonical domain order
// and sorted alphabetically per domain from operationDefinitions, retaining custom footnotes.
func formatOpsUsage() string {
	byDomain := make(map[string][]operationInfo)
	for _, op := range operationDefinitions {
		byDomain[op.Domain] = append(byDomain[op.Domain], op.operationInfo)
	}
	orderedDomains := make([]string, 0, len(byDomain))
	seenDomains := make(map[string]bool, len(opsUsageDomainOrder))
	for _, domain := range opsUsageDomainOrder {
		seenDomains[domain] = true
		if len(byDomain[domain]) > 0 {
			orderedDomains = append(orderedDomains, domain)
		}
	}
	var extraDomains []string
	for domain := range byDomain {
		if !seenDomains[domain] {
			extraDomains = append(extraDomains, domain)
		}
	}
	slices.Sort(extraDomains)
	orderedDomains = append(orderedDomains, extraDomains...)

	var b strings.Builder
	b.WriteString(opsUsageHeader)
	for _, domain := range orderedDomains {
		ops := byDomain[domain]
		slices.SortFunc(ops, func(a, b operationInfo) int {
			return strings.Compare(a.Name, b.Name)
		})
		maxNameLen := 0
		for _, op := range ops {
			if len(op.Name) > maxNameLen {
				maxNameLen = len(op.Name)
			}
		}
		indent := strings.Repeat(" ", maxNameLen+4)
		b.WriteByte('\n')
		b.WriteString(domain)
		b.WriteByte('\n')
		for _, op := range ops {
			desc := op.Description
			if op.DeprecatedFor != "" {
				desc = fmt.Sprintf("%s (deprecated; use %s)", desc, op.DeprecatedFor)
			}
			fmt.Fprintf(&b, "  %-*s  %s\n", maxNameLen, op.Name, desc)
			for _, note := range opsUsageFootnotes[op.Name] {
				fmt.Fprintf(&b, "%s%s\n", indent, note)
			}
		}
	}
	b.WriteByte('\n')
	b.WriteString(opsUsageFooter)
	return b.String()
}

func operationHelp(name string, out io.Writer) error {
	if name == "catalog" || name == "list" {
		_, err := fmt.Fprintf(out, "Usage: planfi [--json] ops %s [-domain DOMAIN] [-access ACCESS] [-search TEXT] [-exclude-deprecated]\nList operation names, descriptions and household access (%s). Use -exclude-deprecated to omit legacy aliases.\nBoth planfi ops list and planfi ops catalog show the same registry.\nInspect an operation with planfi ops schema NAME and find bundled forecast requests with planfi ops examples.\n", name, strings.Join(operationAccessModes, ", "))
		return err
	}
	utilities := map[string]string{"sample": "sample NAME", "example": "example [NAME]", "examples": "examples", "schema": "schema [-compact] [-example] NAME | schema -result NAME | schema plan", "typescript": "typescript NAME | -all | -domain DOMAIN", "python": "python NAME | -all | -domain DOMAIN", "go": "go [-package NAME] NAME | -all | -domain DOMAIN"}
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
Supply a JSON request, for example {"scenario":"baseline","revision":"1","action":"link","month":"2024-01"}.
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
	if op.DeprecatedFor != "" {
		if _, err := fmt.Fprintf(out, "Deprecated: use %s instead.\n", op.DeprecatedFor); err != nil {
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
		access := flags.String("access", "", "household access mode")
		search := flags.String("search", "", "case-insensitive search")
		excludeDeprecated := flags.Bool("exclude-deprecated", false, "omit deprecated operation aliases")
		if err := flags.Parse(args[1:]); err != nil {
			return contractjson.Invalid(err)
		}
		if flags.NArg() != 0 {
			return contractjson.Invalid(errors.New("usage: planfi ops catalog [-domain DOMAIN] [-access ACCESS] [-search TEXT] [-exclude-deprecated]"))
		}
		if *domain != "" && !slices.Contains(operationDomains, *domain) {
			return contractjson.Invalid(fmt.Errorf("unknown domain %q; choose from %s", *domain, strings.Join(operationDomains, ", ")))
		}
		if *access != "" && !slices.Contains(operationAccessModes, *access) {
			return contractjson.Invalid(fmt.Errorf("unknown access %q; choose from %s", *access, strings.Join(operationAccessModes, ", ")))
		}
		return json.NewEncoder(out).Encode(listOperations(catalogFilter{
			Domain:            *domain,
			Access:            *access,
			Search:            *search,
			ExcludeDeprecated: *excludeDeprecated,
		}))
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
	if args[0] == "go" {
		flags := flag.NewFlagSet("ops go", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		all := flags.Bool("all", false, "generate Go declarations for all operations")
		domain := flags.String("domain", "", "generate Go declarations for one operation domain")
		pkgName := flags.String("package", "planfisdk", "Go package name")
		if err := flags.Parse(args[1:]); err != nil {
			return contractjson.Invalid(err)
		}
		if !isValidGoPackageName(*pkgName) {
			return contractjson.Invalid(fmt.Errorf("invalid Go package name %q", *pkgName))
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
				return contractjson.Invalid(errors.New("usage: planfi ops go [-package NAME] NAME | planfi ops go [-package NAME] -all | planfi ops go [-package NAME] -domain DOMAIN"))
			}
			if domainSet && !slices.Contains(operationDomains, *domain) {
				return contractjson.Invalid(fmt.Errorf("unknown domain %q; choose from %s", *domain, strings.Join(operationDomains, ", ")))
			}
			return operationsGo(*domain, *pkgName, out)
		}
		if flags.NArg() != 1 {
			return contractjson.Invalid(errors.New("usage: planfi ops go [-package NAME] NAME | planfi ops go [-package NAME] -all | planfi ops go [-package NAME] -domain DOMAIN"))
		}
		return operationGo(flags.Arg(0), *pkgName, out)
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
