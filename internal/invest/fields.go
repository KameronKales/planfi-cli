package invest

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/KameronKales/planfi-cli/internal/validation"
)

// These units follow the inputs of the named model or calculator. Other
// calculators may use different units even when they use similar field names.
var guideUnits = map[string]map[string]string{
	"NetWorthInputSchema": {
		"age": "years", "retirementAge": "years", "lifeExpectancy": "years", "years": "years",
		"stocks.initialValue": "USD", "cash.initialValue": "USD", "stocks.monthlyContribution": "USD/month", "cash.monthlyContribution": "USD/month",
		"stocks.annualAppreciationRate": "annual real fraction", "cash.annualAppreciationRate": "annual real fraction", "inflationRate": "annual fraction",
		"safeWithdrawalRate": "annual fraction", "desiredAnnualSpend": "today's USD/year", "annualSalary": "USD/year",
	},
	"emergency-fund": {
		"monthlyEssentialExpenses": "USD/month", "monthlyVariableExpenses": "USD/month", "currentLiquidSavings": "USD",
		"cashAPY": "annual fraction", "expectedInvestReturn": "annual fraction", "taxYear": "calendar year", "dependents": "people",
	},
}

func fields(args []string, out io.Writer) error {
	f := flag.NewFlagSet("fields", flag.ContinueOnError)
	query := f.String("search", "", "Find a field by its name or dotted path")
	schema := f.Bool("schema", false, "Print the complete machine-readable schema as JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() > 1 || (*schema && *query != "") {
		return errors.New("usage: planfi invest fields [-search TEXT | -schema] [NAME]")
	}
	name := "NetWorthInputSchema"
	if f.NArg() == 1 {
		name = f.Arg(0)
	}
	if *schema {
		defs, err := validation.Describe(name)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(defs)
	}
	var sample any
	if name == "NetWorthInputSchema" {
		sample = map[string]any{"age": 40, "years": 30, "retirementAge": 65, "lifeExpectancy": 90, "desiredAnnualSpend": 36000, "safeWithdrawalRate": 0.04, "inflationRate": 0.02,
			"stocks": map[string]any{"initialValue": 25000, "monthlyContribution": 300, "annualAppreciationRate": 0.05},
			"cash":   map[string]any{"initialValue": 5000, "monthlyContribution": 100, "annualAppreciationRate": 0.01}}
	} else if validation.IsCalculator(name) {
		var inputs map[string]json.RawMessage
		if err := json.Unmarshal(examples, &inputs); err != nil {
			return err
		}
		if err := json.Unmarshal(inputs[name], &sample); err != nil {
			return err
		}
	}
	rows, err := validation.FieldGuide(name, *query, sample)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return fmt.Errorf("no fields matched %q in %s; omit -search to see top-level fields", *query, name)
	}
	fmt.Fprintln(out, "Use -search TEXT to look inside objects and arrays. Array index 0 denotes the first item.")
	fmt.Fprintln(out, "A required nested field applies when its parent object is present.")
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "FIELD\tTYPE\tPRESENCE\tUNIT\tEXAMPLE")
	for _, r := range rows {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", r.Path, r.Type, r.Presence, guideUnits[name][r.Path], r.Example)
	}
	return table.Flush()
}
