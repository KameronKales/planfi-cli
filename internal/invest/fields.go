package invest

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	samples "github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

// These units follow the inputs of the named model or calculator. Other
// calculators may use different units even when they use similar field names.
var guideUnits = map[string]map[string]string{
	"NetWorthInputSchema": {
		"age": "years", "retirementAge": "years", "lifeExpectancy": "years", "years": "years",
		"stocks.initialValue": "USD", "cash.initialValue": "USD", "stocks.monthlyContribution": "USD/month", "cash.monthlyContribution": "USD/month",
		"stocks.annualFee": "annual fraction of assets", "stocks.annualAppreciationRate": "annual real fraction", "cash.annualAppreciationRate": "annual real fraction", "inflationRate": "annual fraction",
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
	describe := validation.Describe
	guide := validation.FieldGuide
	if planwire.HasCalculatorPlan(name) {
		describe = planwire.DescribeFor
		guide = planwire.FieldGuideFor
	}
	if *schema {
		defs, err := describe(name)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(defs)
	}
	var sample any
	if name == "NetWorthInputSchema" {
		if err := json.Unmarshal([]byte(samples.Plan), &sample); err != nil {
			return err
		}
	} else if validation.IsCalculator(name) {
		var inputs map[string]json.RawMessage
		if err := json.Unmarshal(examples, &inputs); err != nil {
			return err
		}
		public, err := planwire.CalculatorPlan(name, inputs[name], planwire.FromEngine)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(public, &sample); err != nil {
			return err
		}
	}
	rows, err := guide(name, *query, sample)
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

type calculatorMatch struct {
	Name           string   `json:"name"`
	MatchingFields []string `json:"matchingFields"`
	ExampleCommand string   `json:"exampleCommand"`
}

func searchCalculators(query string) ([]calculatorMatch, error) {
	query = strings.ToLower(query)
	matches := []calculatorMatch{}
	for _, name := range validation.CalculatorNames() {
		fields, err := validation.FieldGuide(name, query, nil)
		if err != nil {
			return nil, err
		}
		if !strings.Contains(name, query) && len(fields) == 0 {
			continue
		}
		paths := []string{}
		for _, field := range fields {
			if len(paths) == 0 || paths[len(paths)-1] != field.Path {
				paths = append(paths, field.Path)
			}
		}
		matches = append(matches, calculatorMatch{name, paths, "planfi invest example " + name + " | planfi invest calculate " + name + " -"})
	}
	return matches, nil
}
