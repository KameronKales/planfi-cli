package invest

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	samples "github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/rental"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

//go:embed examples.json
var examples []byte

//go:embed arguments.json
var arguments []byte

//go:embed market.json
var bundledMarket []byte

type commandHelp struct{ syntax, description, example string }

var helpEntries = []commandHelp{
	{"start [-plan ID | -file FILE] [-accounts]", "Create or reopen a plan interactively.", "planfi invest start -plan baseline"},
	{"edit [-plan ID | -file FILE] [-as NEW_ID | -out FILE] field.path JSON_VALUE", "Edit a saved plan or create an independent scenario.", "planfi invest edit -as higher-saving stocks.monthlyContribution.amount '\"600.00\"'"},
	{"accounts [list|show|add|export|save|example|forecast|history|flow|performance]  or  accounts [setup] [-plan ID] [-statement USD -as-of DATE [-holdings FILE]]", "List household accounts by owner or custodian, inspect holdings or reconcile a scenario brokerage.", "planfi invest accounts list  (run planfi invest accounts help for examples)"},
	{"transfer [-plan ID] [-list | -id REF -on DATE -from ACCOUNT -to ACCOUNT -amount USD]", "Post a balanced, dated transfer between checking cash and brokerage.", "planfi invest transfer -id deposit-1 -on 2024-01-15 -from cash -to brokerage -amount 500"},
	{"use-budget-cash [-plan ID] [-revision N] [-month YYYY-MM|latest|current|opening] [-link | -unlink | -status]", "Copy, link, inspect or unlink Budget cash.", "planfi invest use-budget-cash -month latest -link"},
	{"compare [-decision [-text] [-household-history]] [-market FILE] FILE|@ID FILE|@ID", "Compare net worth or retirement decisions for two scenarios.", "planfi invest compare -decision @default @higher-saving"},
	{"quote [-as-of DATE] SYMBOL PRICE", "Save a local stock or ETF price in USD.", "planfi invest quote EXAMPLE 25"},
	{"fields [-search TEXT | -schema] [NAME]", "Browse editable fields, or export the full machine-readable schema.", "planfi invest fields -search stocks.initialValue"},
	{"calculators [-search TEXT] [-catalog]", "Find specialist calculators by name or input field.", "planfi invest calculators -search pension"},
	{"example NAME", "Print a working calculator input or use plan for the demo forecast.", "planfi invest example emergency-fund"},
	{"calculate [-market FILE] [-rental-location CITY] NAME [INPUT.json|-]", "Run a calculator with a JSON object.", "planfi invest example emergency-fund | planfi invest calculate emergency-fund -"},
	{"routines [NAME]", "List financial routines or a routine's positional arguments.", "planfi invest routines debt-model.debtPayoffMonths"},
	{"routine [-market FILE] NAME [INPUT.json|-]", "Run a routine with a JSON array of arguments.", "planfi invest routine debt-model.debtPayoffMonths args.json"},
	{"forecast [-monthly] [-months N] [-market FILE] [-plan ID] [@ID|FILE|-]", "Project a stored scenario, a USD plan, or a forecast request with a monthly horizon.", "planfi invest forecast -monthly -months 24 @"},
	{"backtest [-market FILE] [INPUT.json|-]", "Test retirement spending against historical monthly returns.", "planfi invest backtest retirement.json"},
	{"plans [-saved] [BACKUP.json|-]", "List stored scenario IDs or models in a JSON backup.", "planfi invest plans -saved"},
	{"records SECTION [BACKUP.json|-]", "Read netWorthHistory, strProperties or snapshots from a backup.", "planfi invest records snapshots backup.json"},
	{"extract [-plan ID] [@ID|BACKUP.json|-]", "Print a scenario's effective input or a model from a backup.", "planfi invest extract @default"},
}

var usage = func() string {
	var b strings.Builder
	b.WriteString("Usage: planfi invest [-db FILE] COMMAND [options]\n\n")
	for _, entry := range helpEntries {
		name, _, _ := strings.Cut(entry.syntax, " ")
		fmt.Fprintf(&b, "  %-16s %s\n", name, entry.description)
	}
	b.WriteString("\nRun planfi invest help COMMAND for options and an example.\nUse @ID for a stored scenario or @ for the default. In a terminal, forecast and extract open your saved plan and plans lists saved IDs. Pipe JSON, name a file, or use - to read stdin.\nHistorical market returns are built in.\n")
	return b.String()
}()

func unknownInvestCommand(name string) error {
	names := make([]string, 0, len(helpEntries))
	for _, entry := range helpEntries {
		cmd, _, _ := strings.Cut(entry.syntax, " ")
		names = append(names, cmd)
	}
	return cli.UnknownName("Invest command", name, "planfi invest", names, "planfi invest help")
}

func unknownCalculator(name, command string) error {
	switch name {
	case "investment-target":
		return errors.New("investment-target is a typed operation. Try: planfi invest example investment-target | planfi --json ops investment-target")
	case "plan":
		return errors.New("plan is a household forecast input. Try: planfi invest example plan | planfi --json ops forecast")
	}
	return cli.UnknownName("calculator", name, "planfi invest "+command, validation.CalculatorNames(), "planfi invest calculators")
}

func printHelp(command string, out io.Writer) error {
	if command == "" {
		_, err := io.WriteString(out, usage)
		return err
	}
	for _, entry := range helpEntries {
		name, _, _ := strings.Cut(entry.syntax, " ")
		if name == command {
			_, err := fmt.Fprintf(out, "Usage: planfi invest [-db FILE] %s\n\n%s\n\n%s\n", entry.syntax, entry.description, entry.example)
			return err
		}
	}
	return unknownInvestCommand(command)
}

type model struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input,omitempty"`
}

func modelInputs(raw json.RawMessage, selection string, command string) (json.RawMessage, []model, error) {
	var doc struct {
		Plan, Stocks, Years json.RawMessage
		Data                struct {
			Models []model `json:"models"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, err
	}
	models := doc.Data.Models
	if models != nil && (doc.Plan != nil || doc.Stocks != nil || doc.Years != nil) {
		return nil, nil, errors.New("a plan cannot include a browser backup")
	}
	if models == nil {
		if command != "forecast" || selection != "" {
			return nil, nil, errors.New("expected a PlanFi backup with data.models")
		}
		return raw, nil, nil
	}
	if command == "plans" {
		for i := range models {
			models[i].Input = nil
		}
		return nil, models, nil
	}
	if selection == "" && len(models) == 1 {
		return models[0].Input, models, nil
	}
	for _, m := range models {
		if selection != "" && m.ID == selection {
			return m.Input, models, nil
		}
	}
	return nil, nil, errors.New("select a model with -plan ID (use planfi invest plans to list IDs)")
}

func (a app) loadMarket(path string) (engine.History, error) {
	var h engine.History
	var explicitPrices map[string]float64
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return h, err
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return h, err
		}
		if prices, ok := fields["prices"]; ok {
			if err := json.Unmarshal(prices, &explicitPrices); err != nil {
				return h, err
			}
			if err := engine.ValidatePrices(explicitPrices); err != nil {
				return h, err
			}
			if len(fields) == 1 && len(explicitPrices) == 0 {
				return h, errors.New("a prices-only market file needs at least one ticker and USD price")
			}
		}
		if len(fields) != 1 || fields["prices"] == nil {
			h, err = engine.DecodeHistory(raw)
			if err != nil {
				return h, err
			}
		}
	}
	dbPath, err := storage.Path(a.dbPath)
	if err != nil {
		return h, err
	}
	if err = storage.Available(dbPath); errors.Is(err, os.ErrNotExist) {
		if explicitPrices == nil {
			if err := a.checkLegacy("prices.json"); err != nil {
				return h, err
			}
		}
		if len(h.MonthlyReturns) == 0 {
			h, err = BundledHistory()
		} else {
			err = nil
		}
		h.Prices = explicitPrices
		return h, err
	} else if err != nil {
		return h, err
	}
	err = a.view(func(tx storage.Reader) error {
		var readErr error
		h, readErr = a.marketFromTx(tx, h, explicitPrices, nil)
		return readErr
	})
	return h, err
}

func (a app) marketFromTx(tx storage.Reader, h engine.History, prices map[string]float64, evidence *MarketEvidence) (engine.History, error) {
	if len(h.MonthlyReturns) == 0 {
		ref, err := storage.Get[storage.Reference](tx, storage.K("reference", "history"))
		raw := ref.Payload
		if errors.Is(err, storage.ErrNotFound) {
			raw = bundledMarket
		} else if err != nil {
			return h, err
		}
		if evidence != nil {
			evidence.HistorySource = ref.Provider
			if errors.Is(err, storage.ErrNotFound) {
				evidence.HistorySource = "bundled"
			}
		}
		h, err = engine.DecodeHistory(raw)
		if err != nil {
			return h, err
		}
	}
	ref, err := storage.Get[storage.Reference](tx, storage.K("reference", "rentals"))
	raw := ref.Payload
	if err == nil {
		h.RentalMarkets, err = rental.Decode(raw)
	}
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return h, err
	}
	if prices == nil {
		if err := a.checkLegacyPrices(tx); err != nil {
			return h, err
		}
		rows, err := storage.Scan(tx, "quote")
		if err != nil {
			return h, err
		}
		prices = make(map[string]float64, len(rows))
		for _, r := range rows {
			var q storage.Quote
			if err := json.Unmarshal(r.Value, &q); err != nil {
				return h, err
			}
			prices[r.Parts[0]] = q.Price
			if evidence != nil {
				evidence.Quotes[r.Parts[0]] = q
			}
		}
	}
	h.Prices = prices
	return h, engine.ValidatePrices(prices)
}

func (a app) readInput(args []string, stdin io.Reader) (json.RawMessage, error) {
	var raw []byte
	var err error
	switch {
	case len(args) > 1:
		return nil, errors.New("expected a single JSON file or -")
	case len(args) == 0 && a.mode.NoPrompts():
		return nil, cli.ErrInput
	case len(args) == 0 || args[0] == "-":
		if stdin == nil {
			return nil, errors.New("supply a JSON document on stdin or pass a filename")
		}
		raw, err = io.ReadAll(stdin)
	default:
		raw, err = os.ReadFile(args[0])
	}
	if err != nil {
		return nil, err
	}
	if !json.Valid(raw) {
		return nil, errors.New("expected one valid JSON document")
	}
	return bytes.TrimSpace(raw), nil
}

func (a app) execute(args []string, stdin io.Reader) (any, error) {
	cmd := args[0]
	if cmd == "records" {
		if len(args) < 2 {
			return nil, errors.New("usage: planfi invest records SECTION [BACKUP.json|-]")
		}
		section := args[1]
		if section != "netWorthHistory" && section != "strProperties" && section != "snapshots" {
			return nil, errors.New("unknown backup section")
		}
		raw, err := a.readInput(args[2:], stdin)
		if err != nil {
			return nil, err
		}
		var doc struct{ Data map[string]json.RawMessage }
		if err = json.Unmarshal(raw, &doc); err != nil {
			return nil, err
		}
		if doc.Data["models"] == nil {
			return nil, errors.New("expected a PlanFi backup")
		}
		if value := doc.Data[section]; value != nil {
			return value, nil
		}
		if section == "snapshots" {
			return map[string]any{}, nil
		}
		return []any{}, nil
	}
	if cmd == "compare" {
		return a.compare(args[1:])
	}
	flags := flag.NewFlagSet(cmd, flag.ContinueOnError)
	flags.Usage = func() { fmt.Fprintf(flags.Output(), "planfi invest %s\n%s", cmd, usage); flags.PrintDefaults() }
	var market, selection, rentalLocation, search string
	var monthly, saved, catalog bool
	var months int
	switch cmd {
	case "forecast":
		flags.BoolVar(&monthly, "monthly", false, "Return monthly projection rows")
		flags.IntVar(&months, "months", 0, "Monthly horizon (default: years in the model × 12)")
		fallthrough
	case "extract":
		flags.StringVar(&selection, "plan", "", "Model ID in a backup")
	case "plans":
		flags.BoolVar(&saved, "saved", false, "List scenarios in the selected database")
	case "calculators":
		flags.BoolVar(&catalog, "catalog", false, "Include input paths and runnable examples for every calculator")
		flags.Func("search", "Find calculator names and input paths containing text", func(query string) error {
			search = strings.TrimSpace(query)
			if search == "" {
				return errors.New("supply a calculator name or input field to search")
			}
			return nil
		})
	case "example", "calculate", "routine", "routines", "backtest":
	default:
		return nil, unknownInvestCommand(cmd)
	}
	switch cmd {
	case "calculate", "routine", "forecast", "backtest":
		flags.StringVar(&market, "market", "", "Market JSON file")
	}
	if cmd == "calculate" {
		flags.Func("rental-location", "Apply a market's nightly rate and occupancy to str-calculator", func(s string) error {
			rentalLocation = strings.TrimSpace(s)
			if rentalLocation == "" {
				return errors.New("supply a rental city and state")
			}
			return nil
		})
	}
	if err := flags.Parse(args[1:]); err != nil {
		return nil, err
	}
	args = flags.Args()
	useSaved := a.mode != cli.Auto || stdin == nil || cli.Terminal(stdin)
	if cmd == "plans" && (saved || (len(args) == 0 && useSaved)) {
		if len(args) != 0 {
			return nil, errors.New("choose -saved or a JSON backup")
		}
		return a.plans()
	}
	if (cmd == "forecast" || cmd == "extract") && len(args) == 0 && useSaved {
		args = []string{"@" + selection}
		selection = ""
	}
	switch cmd {
	case "calculators", "routines":
		if cmd == "routines" && len(args) == 1 {
			var names map[string][]string
			if err := json.Unmarshal(arguments, &names); err != nil {
				return nil, err
			}
			params, ok := names[args[0]]
			if !ok {
				return nil, fmt.Errorf("unknown routine %q", args[0])
			}
			return params, nil
		}
		if len(args) != 0 {
			return nil, fmt.Errorf("%s takes no arguments", cmd)
		}
		if cmd == "routines" {
			return engine.RoutineNames(), nil
		}
		if catalog || search != "" {
			return engine.FindCalculators(search)
		}
		return validation.CalculatorNames(), nil
	case "example":
		if len(args) != 1 {
			return nil, errors.New("usage: planfi invest example NAME")
		}
		if args[0] == "investment-target" {
			return json.RawMessage(samples.InvestmentTarget), nil
		}
		if args[0] == "plan" {
			return json.RawMessage(samples.Plan), nil
		}
		var inputs map[string]json.RawMessage
		if err := json.Unmarshal(examples, &inputs); err != nil {
			return nil, err
		}
		input, ok := inputs[args[0]]
		if !ok {
			return nil, unknownCalculator(args[0], "example")
		}
		return planwire.CalculatorPlan(args[0], input, planwire.FromEngine)
	}
	name := ""
	if cmd == "calculate" || cmd == "routine" {
		if len(args) == 0 {
			if cmd == "calculate" {
				return nil, errors.New("choose a calculator from planfi invest calculators; try planfi invest example emergency-fund | planfi --json invest calculate emergency-fund -")
			}
			return nil, errors.New("choose a routine from planfi invest routines")
		}
		name, args = args[0], args[1:]
		if rentalLocation != "" && name != "str-calculator" {
			return nil, errors.New("-rental-location applies to str-calculator")
		}
		if cmd == "calculate" && !validation.IsCalculator(name) {
			return nil, unknownCalculator(name, "calculate")
		}
	}
	var h engine.History
	var err error
	if cmd != "plans" && cmd != "extract" {
		h, err = a.loadMarket(market)
	}
	if err != nil {
		return nil, err
	}
	if cmd == "backtest" && len(h.MonthlyReturns) == 0 {
		return nil, errors.New("backtest requires -market FILE with monthly returns")
	}
	var raw json.RawMessage
	savedScenario := false
	if (cmd == "forecast" || cmd == "extract") && len(args) == 1 && strings.HasPrefix(args[0], "@") {
		if selection != "" {
			return nil, errors.New("-plan is for selecting a model in a backup")
		}
		s, err := a.load(strings.TrimPrefix(args[0], "@"), true)
		if err != nil {
			return nil, err
		}
		if cmd == "extract" {
			return planwire.FromEngine(s.Input)
		}
		savedScenario = true
		raw = s.Input
	} else {
		raw, err = a.readInput(args, stdin)
	}
	if err != nil {
		return nil, err
	}
	switch cmd {
	case "calculate":
		if rentalLocation != "" {
			return h.CalculateRental(rentalLocation, raw)
		}
		return h.Calculate(name, raw)
	case "routine":
		return engine.Routine(name, raw, h)
	case "backtest":
		var request struct {
			engine.BacktestInput
			Balance  *float64 `json:"retirementBalance"`
			Spending *float64 `json:"annualSpending"`
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			return nil, err
		}
		if request.Spending == nil {
			return nil, errors.New("annualSpending is required (enter 0 for no withdrawals)")
		}
		if request.Balance == nil {
			return nil, errors.New("retirementBalance is required (enter 0 for no starting reserve)")
		}
		input := request.BacktestInput
		input.RetirementBalance, input.AnnualSpending = *request.Balance, *request.Spending
		if input.RetirementBalance < 0 || input.AnnualSpending < 0 || input.CurrentAge <= 0 {
			return nil, errors.New("provide nonnegative retirementBalance and annualSpending, and positive currentAge")
		}
		return h.BacktestJSON(input)
	}
	input, models, err := modelInputs(raw, selection, cmd)
	if err != nil {
		return nil, err
	}
	if cmd == "plans" {
		return models, nil
	}
	var reported json.RawMessage
	if models != nil || savedScenario {
		// Browser backups and saved records contain engine documents.
		reported, err = planwire.FromEngine(input)
	} else {
		var horizon *int
		reported, horizon, err = planwire.Unwrap(input)
		if err == nil {
			input, err = planwire.ToEngine(reported)
		}
		if horizon != nil {
			monthly = true
			if months == 0 {
				months = *horizon
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if cmd == "extract" {
		return reported, nil
	}
	if months < 0 || months > 1440 {
		return nil, errors.New("months must be between 0 and 1440")
	}
	if months != 0 && !monthly {
		return nil, errors.New("-months requires -monthly")
	}
	if months == 0 {
		months, err = planMonths(input)
		if err != nil {
			return nil, err
		}
	}

	return engine.Project(planwire.Projection{Numeric: input, Reported: reported}, monthly, months, len(h.MonthlyReturns) > 0, h)
}

func Run(args []string, stdin io.Reader, out io.Writer) error {
	return RunMode(args, stdin, out, cli.Auto)
}
func RunMode(args []string, stdin io.Reader, out io.Writer, mode cli.Mode) error {
	return RunContext(context.Background(), args, stdin, out, mode)
}
func RunContext(ctx context.Context, args []string, stdin io.Reader, out io.Writer, mode cli.Mode) error {
	return RunWithAccountInventory(ctx, args, stdin, out, mode, nil)
}

// AccountInventoryCommand handles a household inventory action in the application layer.
type AccountInventoryCommand func(context.Context, string, []string, io.Reader, io.Writer, cli.Mode) error

func RunWithAccountInventory(ctx context.Context, args []string, stdin io.Reader, out io.Writer, mode cli.Mode, inventory AccountInventoryCommand) error {
	flags := flag.NewFlagSet("invest", flag.ContinueOnError)
	if mode == cli.JSON {
		flags.SetOutput(out)
	}
	flags.Usage = func() { fmt.Fprint(flags.Output(), usage) }
	path := flags.String("db", "", "Household file path or PostgreSQL URL")
	if err := flags.Parse(args); err != nil {
		return err
	}
	args = flags.Args()
	a := app{ctx: ctx, dbPath: *path, mode: mode}
	if len(args) > 0 && args[0] == "help" {
		switch len(args) {
		case 1:
			return printHelp("", out)
		case 2:
			return printHelp(args[1], out)
		default:
			return errors.New("usage: planfi invest help [COMMAND]")
		}
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		return printHelp(args[0], out)
	}
	if len(args) == 0 {
		var showHelp bool
		stdin, showHelp = cli.GroupInput(stdin, out, mode)
		if showHelp {
			return printHelp("", out)
		}
	}
	if len(args) == 0 || args[0] == "start" {
		if mode.NoPrompts() {
			return fmt.Errorf("%w; create a scenario with planfi data migrate -", cli.ErrInteractive)
		}
		if len(args) > 0 {
			args = args[1:]
		}
		return a.start(args, stdin, out)
	}
	if args[0] == "accounts" {
		if len(args) > 1 && inventory != nil && args[1] != "setup" && !strings.HasPrefix(args[1], "-") {
			return inventory(ctx, *path, args[1:], stdin, out, mode)
		}
		return a.accounts(args[1:], stdin, out)
	}
	if args[0] == "transfer" {
		return a.transfer(args[1:], out)
	}
	if args[0] == "use-budget-cash" {
		return a.useBudgetCash(args[1:], out)
	}
	if args[0] == "fields" {
		return fields(args[1:], out)
	}
	if args[0] == "quote" {
		return a.quote(args[1:], out)
	}
	if args[0] == "edit" {
		return a.edit(args[1:], out)
	}
	value, err := a.execute(args, stdin)
	if err != nil {
		return err
	}
	if summary, ok := value.(decisionText); ok {
		_, err := io.WriteString(out, string(summary))
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

// BundledHistory returns an independent copy of the monthly history shipped with the CLI.
func BundledHistory() (engine.History, error) { return engine.DecodeHistory(bundledMarket) }

// MarketEvidence records the sources already read by marketFromTx.
type MarketEvidence struct {
	HistorySource string
	Quotes        map[string]storage.Quote
}

type ForecastInputs struct {
	Scenario storage.Scenario
	History  engine.History
}

// ScenarioInputs reads the effective plan and market snapshot in one transaction.
// Supplying evidence retains observations for a portable forecast receipt.
func ScenarioInputs(tx storage.Reader, path, id string, asOf time.Time, evidence *MarketEvidence) (ForecastInputs, error) {
	s, err := resolvedScenarioAt(tx, id, true, asOf)
	if err != nil {
		return ForecastInputs{}, err
	}
	if evidence != nil {
		evidence.Quotes = map[string]storage.Quote{}
	}
	h, err := (app{dbPath: path}).marketFromTx(tx, engine.History{}, nil, evidence)
	if err != nil {
		return ForecastInputs{}, err
	}
	if evidence != nil {
		symbols, err := heldSymbols(s.Input)
		if err != nil {
			return ForecastInputs{}, err
		}
		observations := make(map[string]storage.Quote, len(symbols))
		for _, symbol := range symbols {
			if q, ok := evidence.Quotes[symbol]; ok {
				observations[symbol] = q
			}
		}
		evidence.Quotes = observations
		h.Prices = make(map[string]float64, len(observations))
		for symbol, q := range observations {
			h.Prices[symbol] = q.Price
		}
		// Receipt forecasts freeze the UTC model calendar for portable replay.
		h.AsOf = asOf
	}
	return ForecastInputs{s, h}, nil
}
