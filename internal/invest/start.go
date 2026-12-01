package invest

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

type prompts struct {
	scanner *bufio.Scanner
	out     io.Writer
}

func (p prompts) number(label string, minValue, maxValue float64, integer bool) (float64, error) {
	for {
		fmt.Fprintf(p.out, "%s: ", label)
		if !p.scanner.Scan() {
			if err := p.scanner.Err(); err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(p.scanner.Text()), 64)
		if err == nil && value >= minValue && value <= maxValue && (!integer || value == math.Trunc(value)) {
			return value, nil
		}
		fmt.Fprintf(p.out, "Enter a number from %g to %g", minValue, maxValue)
		if integer {
			fmt.Fprint(p.out, " in whole years")
		}
		fmt.Fprintln(p.out, ".")
	}
}

// A numeric answer keeps the historical scripted setup. Typing "statement"
// selects an all-in balance without asking the new user to subtract holdings.
func (p prompts) investedAmount(allowStatement bool, useStatement *bool) (float64, error) {
	if *useStatement {
		return p.number("Total brokerage statement value, including tracked shares, in dollars", 0, 1e12, false)
	}
	if !allowStatement {
		return p.number("Brokerage balance in dollars excluding separately tracked holdings", 0, 1e12, false)
	}
	for {
		fmt.Fprint(p.out, "Enter brokerage dollars excluding separately tracked shares, or type statement to use an all-in brokerage statement: ")
		if !p.scanner.Scan() {
			if err := p.scanner.Err(); err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		answer := strings.TrimSpace(p.scanner.Text())
		if strings.EqualFold(answer, "statement") {
			*useStatement = true
			return p.number("Total brokerage statement value including tracked shares in dollars", 0, 1e12, false)
		}
		value, err := strconv.ParseFloat(answer, 64)
		if err == nil && value >= 0 && value <= 1e12 {
			return value, nil
		}
		fmt.Fprintln(p.out, "Enter an amount from 0 to 1000000000000, or type statement.")
	}
}
func createPlan(p prompts, allowStatement bool, useStatement *bool) (json.RawMessage, error) {
	age, err := p.number("Current age", 1, 119, true)
	if err != nil {
		return nil, err
	}
	retire, err := p.number("Planned retirement age (use current age if retired)", age, math.Min(120, age+100), true)
	if err != nil {
		return nil, err
	}
	end, err := p.number("Age at the end of the projection", math.Max(50, math.Max(age+1, retire)), math.Min(120, age+100), true)
	if err != nil {
		return nil, err
	}
	assets, err := p.investedAmount(allowStatement, useStatement)
	if err != nil {
		return nil, err
	}
	cash, err := p.number("Checking and savings in dollars outside the brokerage account", 0, 1e12, false)
	if err != nil {
		return nil, err
	}
	contribution, err := p.number("Monthly investment contribution in dollars", 0, 1e9, false)
	if err != nil {
		return nil, err
	}
	spending, err := p.number("Annual retirement spending in today's dollars", 1, 1e10, false)
	if err != nil {
		return nil, err
	}
	growth, err := p.number("Annual investment return after inflation (%)", 0, 100, false)
	if err != nil {
		return nil, err
	}
	inflation, err := p.number("Assumed annual inflation (%)", 0, 20, false)
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(p.out, "The starter plan uses a 4% withdrawal target and 0% cash growth after inflation.")
	return json.MarshalIndent(map[string]any{"age": age, "years": end - age, "retirementAge": retire, "lifeExpectancy": end, "desiredAnnualSpend": spending, "safeWithdrawalRate": 0.04, "inflationRate": inflation / 100,
		"stocks": map[string]any{"initialValue": assets, "monthlyContribution": contribution, "annualAppreciationRate": growth / 100},
		"cash":   map[string]any{"initialValue": cash, "monthlyContribution": 0, "annualAppreciationRate": 0}}, "", "  ")
}

func (a app) start(args []string, stdin io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("start", flag.ContinueOnError)
	path := flags.String("file", "", "Explicit JSON file")
	id := flags.String("plan", "", "Database scenario ID")
	setup := flags.Bool("accounts", false, "Continue into guided brokerage statement reconciliation")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("usage: planfi invest start [-plan ID] [-accounts] or planfi invest start -file FILE")
	}
	if *path != "" && *setup {
		return errors.New("-accounts requires a database scenario")
	}
	if *path != "" && *id != "" {
		return errors.New("choose -file or -plan")
	}
	fmt.Fprintln(out, "PlanFi Invest · Financial plan")
	var stored storage.Scenario
	var raw []byte
	var err error
	var missing *missingScenario
	if *path != "" {
		raw, err = os.ReadFile(*path)
	} else {
		stored, err = a.load(*id, true)
		raw = stored.Input
		if errors.As(err, &missing) && *id == "" {
			if legacyErr := a.checkLegacy("plan.json"); legacyErr != nil {
				return legacyErr
			}
		}
	}
	newPlan := errors.Is(err, os.ErrNotExist) || errors.As(err, &missing)
	var scan *bufio.Scanner
	if newPlan || *setup {
		scan = cli.Lines(stdin)
	}
	if newPlan {
		raw, err = createPlan(prompts{scan, out}, *path == "", setup)
	}
	if err != nil {
		return err
	}
	if _, err = validation.Parse("NetWorthInputSchema", raw); err != nil {
		return err
	}
	if *setup {
		var amount string
		var seed *storage.Scenario
		if newPlan {
			var base struct {
				Stocks struct {
					Value json.Number `json:"initialValue"`
				}
			}
			if err = json.Unmarshal(raw, &base); err != nil {
				return err
			}
			dollars, err := base.Stocks.Value.Float64()
			if err != nil {
				return err
			}
			amount = strconv.FormatFloat(dollars, 'f', -1, 64)
			stored.Input = raw
			seed = &stored
		}
		if err = a.accountSetup(stored.ID, scan, out, amount, seed); err != nil {
			return err
		}
		stored, err = a.load(stored.ID, true)
		if err != nil {
			return err
		}
		raw = stored.Input
		newPlan = false
	}
	if evidence := observationFrom(raw); evidence != nil {
		source := "Snapshot"
		if stored.CashSource != "" {
			source = "Linked"
		}
		fmt.Fprintf(out, "Starting cash: %s · %s\n", source, evidence)
	}
	if err = a.printProjection(raw, out); err != nil {
		return err
	}
	if newPlan {
		if *path != "" {
			err = saveNewPlan(*path, raw)
		} else {
			stored.Input = raw
			err = a.save(stored)
		}
		if err != nil {
			return err
		}
	}
	if *path != "" {
		fmt.Fprintln(out, "Plan file:", *path)
	} else {
		fmt.Fprintln(out, "Saved scenario:", stored.ID)
		fmt.Fprintf(out, "Run planfi review -plan %s to review balances and goal coverage.\n", stored.ID)
		fmt.Fprintln(out, "Run planfi invest accounts setup to reconcile a statement that includes individual shares.")
	}

	return nil
}

// Publish the complete file only after writing it. A competing creator keeps
// its plan and the caller receives an error.
func saveNewPlan(path string, raw []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".plan-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(raw, '\n')); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}

func (a app) printProjection(raw []byte, out io.Writer) error {
	var input struct{ Age, RetirementAge, Years int }
	if err := json.Unmarshal(raw, &input); err != nil {
		return err
	}
	h, err := a.loadMarket("")
	if err != nil {
		return err
	}
	rows, err := annualProjection(raw, h)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "\nProjected balances in today's dollars\n%-7s %17s %17s\n", "Year", "Net worth ($)", "Liquid worth ($)")
	for year, row := range rows {
		if year == 0 || year%5 == 0 || year == len(rows)-1 || year == input.RetirementAge-input.Age {
			fmt.Fprintf(out, "%-7d %17.2f %17.2f\n", year, row.Numeric.TotalNetWorth, row.Numeric.LiquidNetWorth)
		}
	}
	return nil
}
