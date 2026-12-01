package invest

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"

	engine "github.com/KameronKales/planfi-cli"
	samples "github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/internal/jsmath"
)

// Demo runs two projections in memory using the same synthetic household and market data.
func Demo(args []string, out io.Writer, machine bool) error {
	flags := flag.NewFlagSet("demo", flag.ContinueOnError)
	flags.SetOutput(out)
	extra := flags.Int("extra", 200, "additional monthly stock contribution in whole USD")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *extra < 0 {
		return errors.New("usage: planfi demo [-extra USD]; use a nonnegative whole-dollar monthly amount")
	}
	h, err := engine.DecodeHistory(bundledMarket)
	if err != nil {
		return err
	}
	var plan map[string]any
	if err := json.Unmarshal([]byte(samples.Plan), &plan); err != nil {
		return err
	}
	stocks := plan["stocks"].(map[string]any)
	monthly := stocks["monthlyContribution"].(float64)
	stocks["monthlyContribution"] = monthly + float64(*extra)
	changed, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	const year = 10
	project := func(input []byte) (float64, error) {
		rows, err := annualProjection(input, h)
		if err != nil {
			return 0, err
		}
		if len(rows) <= year || math.IsInf(rows[year].Numeric.TotalNetWorth, 0) {
			return 0, errors.New("demo projection did not produce a finite ten-year balance")
		}
		return rows[year].Numeric.TotalNetWorth, nil
	}
	base, err := project([]byte(samples.Plan))
	if err != nil {
		return err
	}
	alternative, err := project(changed)
	if err != nil {
		return err
	}
	if machine {
		return json.NewEncoder(out).Encode(map[string]any{
			"years": year, "currency": "USD", "baseline_monthly_contribution": monthly,
			"extra_monthly_contribution": *extra, "baseline_net_worth": base,
			"alternative_net_worth": alternative, "difference": alternative - base,
		})
	}
	_, err = fmt.Fprintf(out, "What if you invested an extra %s a month?\n\n"+
		"Sample plan: %s in stocks, %s in cash, %.0f%% annual stock growth.\n"+
		"Projected net worth in %d years, in today's dollars:\n"+
		"  %s/month into stocks    %s\n  %s/month into stocks    %s\n  Difference               %s\n\n"+
		"Try another amount: planfi demo -extra 100\nStart your own plan: planfi invest\n",
		jsmath.USD(float64(*extra)), jsmath.USD(stocks["initialValue"].(float64)), jsmath.USD(plan["cash"].(map[string]any)["initialValue"].(float64)),
		100*stocks["annualAppreciationRate"].(float64), year, jsmath.USD(monthly), jsmath.USD(base),
		jsmath.USD(monthly+float64(*extra)), jsmath.USD(alternative), jsmath.USD(alternative-base))
	return err
}
