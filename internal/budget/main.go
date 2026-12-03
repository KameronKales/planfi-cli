package budget

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

type command struct {
	description string
	input       reflect.Type
	call        func(context.Context, budgetService, []byte) (any, error)
}

func operation[I, O any](description string, fn func(budgetService, context.Context, I) (O, error)) command {
	return command{description, reflect.TypeFor[I](), func(ctx context.Context, service budgetService, raw []byte) (any, error) {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil, err
		}
		for _, field := range reflect.VisibleFields(reflect.TypeFor[I]()) {
			key, options, _ := strings.Cut(field.Tag.Get("json"), ",")
			if key != "" && options != "omitempty" && (len(fields[key]) == 0 || bytes.Equal(fields[key], []byte("null"))) {
				return nil, fmt.Errorf("missing required field %q", key)
			}
		}
		var input I
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			return nil, err
		}
		return fn(service, ctx, input)
	}}
}

var commands = map[string]command{
	"list-plan":           operation("List saved schedules, cards, allowances and opening cash.", budgetService.listPlan),
	"save-entry":          operation("Create or revise an income or expense schedule.", budgetService.saveEntry),
	"remove-entry":        operation("Delete an entry using its ID and revision.", budgetService.removeEntry),
	"set-starting-cash":   operation("Set opening cash before the events on the given date.", budgetService.setStartingCash),
	"save-card":           operation("Create or revise a card's closing and payment schedule.", budgetService.saveCard),
	"save-card-statement": operation("Book the full statement total in its payment month.", budgetService.saveCardStatement),
	"set-card-allowance":  operation("Set a spending estimate for a card or the household.", budgetService.setCardAllowance),
	"set-bill-override":   operation("Replace or clear the amount for a single bill occurrence.", budgetService.setBillOverride),
	"confirm-month-end":   operation("Reconcile a forecast with actual closing cash.", budgetService.confirmMonthEnd),
	"month-calendar":      operation("List bills and income by posting date.", budgetService.monthCalendar),
	"year-calendar":       operation("Show twelve months of cash flow and monthly balances.", budgetService.yearCalendar),
	"monthly-overview":    operation("Explain the selected month's bills, cards and unassigned cash.", budgetService.monthlyOverview),
	"forecast-cash":       operation("Project cash through a date or a number of months.", budgetService.forecastCash),
	"compare-months":      operation("Explain the differences between two months.", budgetService.compareMonths),
	"what-if-cash":        operation("Preview temporary schedule changes.", budgetService.whatIf),
	"forecast-history":    operation("Trace forecast changes since a cursor or timestamp.", budgetService.forecastHistory),
}

func help(w io.Writer) {
	fmt.Fprintln(w, "Usage: planfi budget [-db FILE] COMMAND [INPUT.json|-]\n       planfi budget help [COMMAND]\n       planfi budget example cash-calendar|account-cash\n       planfi budget [-db FILE] start\n\nUse - to read JSON from stdin. Omit the input to use {}.\nBank statements: planfi ops preview-bank-statement REQUEST.json and planfi ops import-bank-statement REQUEST.json. Read posted purchases and refunds with planfi ops category-spending. Assign funds with planfi ops move-category-funds and read balances with planfi ops category-envelopes. Plan monthly assignments with planfi ops quote-envelope-target. Compare posted spending with a monthly limit using planfi ops category-spending-plan.")
	names := make([]string, 0, len(commands))
	for name := range commands {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		fmt.Fprintf(w, "  %-20s %s\n", name, commands[name].description)
	}
}

func Run(ctx context.Context, args []string, stdin io.Reader, out io.Writer) error {
	return RunMode(ctx, args, stdin, out, cli.Auto)
}
func RunMode(ctx context.Context, args []string, stdin io.Reader, out io.Writer, mode cli.Mode) error {
	flags := flag.NewFlagSet("budget", flag.ContinueOnError)
	if mode == cli.JSON {
		flags.SetOutput(out)
	}
	flags.Usage = func() { help(flags.Output()) }
	dbPath := flags.String("db", "", "Household file path or PostgreSQL URL")
	if err := flags.Parse(args); err != nil {
		return err
	}
	args = flags.Args()
	if len(args) == 0 {
		var showHelp bool
		stdin, showHelp = cli.GroupInput(stdin, out, mode)
		if showHelp {
			help(out)
			return nil
		}
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "start") {
		if mode.NoPrompts() {
			return fmt.Errorf("%w; use budget set-starting-cash -", cli.ErrInteractive)
		}
		return start(ctx, *dbPath, stdin, out)
	}
	if len(args) == 1 && args[0] == "help" {
		help(out)
		return nil
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		args = []string{"help", args[0]}
	}
	if args[0] == "example" {
		if len(args) == 2 && args[1] == "account-cash" {
			_, err := io.WriteString(out, examples.AccountCash)
			return err
		}
		if len(args) != 2 || args[1] != "cash-calendar" {
			return errors.New("usage: planfi budget example cash-calendar|account-cash")
		}
		_, err := io.WriteString(out, examples.CashCalendar)
		return err
	}
	if args[0] == "help" {
		if len(args) != 2 {
			return errors.New("usage: planfi budget help COMMAND")
		}
		cmd, ok := commands[args[1]]
		if !ok {
			return cli.UnknownName("Budget command", args[1], "planfi budget help", slices.Collect(maps.Keys(commands)), "planfi budget help")
		}
		fmt.Fprintln(out, cmd.description)
		for _, f := range reflect.VisibleFields(cmd.input) {
			key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if key != "" {
				fmt.Fprintf(out, "  %-20s %-12s %s\n", key, f.Type, f.Tag.Get("jsonschema"))
			}
		}
		return nil
	}
	cmd, ok := commands[args[0]]
	if !ok {
		return cli.UnknownName("Budget command", args[0], "planfi budget", slices.Collect(maps.Keys(commands)), "planfi budget help")
	}
	if len(args) > 2 {
		return errors.New("supply a single JSON file or - for stdin")
	}
	raw := []byte("{}")
	var err error
	if len(args) == 2 {
		if args[1] == "-" {
			raw, err = io.ReadAll(stdin)
		} else {
			raw, err = os.ReadFile(args[1])
		}
		if err != nil {
			return err
		}
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' || !json.Valid(raw) {
		return errors.New("expected one JSON object")
	}
	var value any
	err = storage.Update(ctx, *dbPath, func(tx storage.Writer) error {
		var e error
		value, e = cmd.call(ctx, budgetService{store{tx}}, raw)
		return e
	})
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}
