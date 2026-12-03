package invest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"strings"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

type projectionRow struct {
	Numeric struct{ TotalNetWorth, LiquidNetWorth float64 } `json:"_num"`
}

func annualProjection(raw []byte, h engine.History) ([]projectionRow, error) {
	if _, err := validation.Parse("NetWorthInputSchema", raw); err != nil {
		return nil, err
	}

	months, err := planMonths(raw)
	if err != nil {
		return nil, err
	}
	value, err := engine.Project(planwire.Projection{Numeric: raw, Reported: raw}, false, months, true, h.Summary())
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var report struct {
		Data struct{ Summary []projectionRow }
	}
	if err = json.Unmarshal(encoded, &report); err != nil {
		return nil, err
	}
	if len(report.Data.Summary) == 0 {
		return nil, errors.New("no forecast rows")
	}
	return report.Data.Summary, nil
}

// Decision reports measure a fractional year to the nearest whole month.
func planMonths(raw json.RawMessage) (int, error) {
	var plan struct{ Years float64 }
	if err := json.Unmarshal(raw, &plan); err != nil {
		return 0, err
	}
	return int(math.Round(plan.Years * 12)), nil
}

type comparison struct {
	Year       int     `json:"year"`
	Baseline   float64 `json:"baseline_net_worth"`
	Scenario   float64 `json:"scenario_net_worth"`
	Difference float64 `json:"difference"`
}

func (a app) comparisonInput(ref string) ([]byte, error) {
	if strings.HasPrefix(ref, "@") {
		s, err := a.load(ref[1:], true)
		return s.Input, err
	}
	raw, err := os.ReadFile(ref)
	if err != nil {
		return nil, err
	}
	return authorPlan(raw)
}

func (a app) compare(args []string) (any, error) {
	flags := flag.NewFlagSet("compare", flag.ContinueOnError)
	decision := flags.Bool("decision", false, "Compare funding, cash shortfalls and historical withdrawal outcomes")
	householdHistory := flags.Bool("household-history", false, "Replay dated household retirement withdrawals alongside constant withdrawals")
	textReport := flags.Bool("text", false, "Print a human-readable decision comparison")
	market := flags.String("market", "", "Use the same market inputs for both scenarios")
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if *householdHistory && !*decision {
		return nil, errors.New("-household-history requires -decision")
	}
	if *textReport && !*decision {
		return nil, errors.New("-text requires -decision")
	}
	if flags.NArg() != 2 {
		return nil, errors.New("usage: planfi invest compare [-decision] [-market FILE] FILE|@ID FILE|@ID")
	}
	h, err := a.loadMarket(*market)
	if err != nil {
		return nil, err
	}
	var inputs [2]json.RawMessage
	for i, ref := range flags.Args() {
		inputs[i], err = a.comparisonInput(ref)
		if err != nil {
			return nil, err
		}
	}
	if *decision {
		report, err := CompareDecisionsWithHistory(context.Background(), inputs, h, *householdHistory)
		if err != nil {
			return nil, err
		}
		if *textReport {
			return report.text(flags.Arg(0), flags.Arg(1)), nil
		}
		return report, nil
	}
	var rows [2][]projectionRow
	for i, raw := range inputs {
		rows[i], err = annualProjection(raw, h)
		if err != nil {
			return nil, err
		}
	}
	out := make([]comparison, min(len(rows[0]), len(rows[1])))
	for i := range out {
		base, next := rows[0][i].Numeric.TotalNetWorth, rows[1][i].Numeric.TotalNetWorth
		out[i] = comparison{i, base, next, next - base}
	}
	return out, nil
}

type decisionText string

func (r decisionComparison) text(first, second string) decisionText {
	var b strings.Builder
	for _, item := range []struct {
		role, ref string
		report    DecisionReport
	}{{"Baseline", first, r.Baseline}, {"Scenario", second, r.Scenario}} {
		d := item.report
		fmt.Fprintf(&b, "%s %s · %d projected months\n", item.role, item.ref, d.HorizonMonths)
		if d.MissingSurvivorElection {
			fmt.Fprintln(&b, "  No survivor Social Security election was supplied for a death event. Check eligibility and the intended payment.")
		}
		if p := d.FirstSpendingShortfall; p != nil {
			fmt.Fprintf(&b, "  First spending shortfall $%.2f in month %d (age %.1f).\n", p.AmountUSD, p.Month, p.Age)
		} else {
			fmt.Fprintln(&b, "  Projected retirement spending has no unfunded withdrawal in this horizon.")
		}
		if past := d.LoanArrears; past.FirstPastDueMonth != nil {
			past.writeText(&b)
		} else {
			fmt.Fprintln(&b, "  No modeled loan payments were past due.")
		}
		p := d.MinimumLiquidity
		fmt.Fprintf(&b, "  Lowest liquid net worth $%.2f in month %d.\n", p.AmountUSD, p.Month)
		if g := d.RetirementGoalCoverage; g != nil {
			fmt.Fprintf(&b, "  Retirement spending funded in %d of %d projected months.", g.FullyFundedMonths, g.RetirementMonths)
			if g.CoveragePercent != nil {
				fmt.Fprintf(&b, " At retirement, income and the withdrawal-rate target cover %.1f%% of annual spending.", *g.CoveragePercent)
			}
			fmt.Fprintln(&b)
		}
		for _, g := range d.OtherGoals {
			fmt.Fprintf(&b, "  %s · %s", g.Name, strings.ReplaceAll(g.Status, "_", " "))
			if g.FundedUSD != nil && g.TargetUSD != nil {
				fmt.Fprintf(&b, " · $%.2f of $%.2f", *g.FundedUSD, *g.TargetUSD)
			}
			fmt.Fprintf(&b, ". %s\n", g.Basis)
		}
		if h := d.Historical; h != nil {
			fmt.Fprintf(&b, "  Historical withdrawals funded in %d of %d windows (constant withdrawal). Hardest period %s through %s (%d of %d months funded).\n", h.FullyFundedWindows, h.TotalWindows, h.HardestPeriod.StartMonth, h.HardestPeriod.EndMonth, h.HardestPeriod.MonthsFunded, h.RequestedMonths)
			e := h.PoorOpening
			fmt.Fprintf(&b, "  The weakest opening began %s and returned %.1f%% over %d months. That sequence funded %d months and ended with $%.2f. Its matched level-return baseline funded %d months and ended with $%.2f.\n", e.Historical.StartMonth, 100*e.OpeningReturn, e.SelectionMonths, e.Historical.MonthsFunded, e.Historical.EndingReserve, e.BaselineMonthsFunded, e.BaselineEndingReserve)
		} else {
			fmt.Fprintf(&b, "  %s\n", d.HistoricalUnavailable)
		}
		if h := d.HouseholdHistorical; h != nil {
			fmt.Fprintf(&b, "  Dated household withdrawals funded in %d of %d windows. Hardest period ended with $%.2f and $%.2f unpaid.\n", h.FullyFundedWindows, h.TotalWindows, h.HardestPeriod.EndingReserve, h.HardestPeriod.UnfundedSpending)
		} else if d.HouseholdHistoricalUnavailable != "" {
			fmt.Fprintln(&b, "  Household history unavailable:", d.HouseholdHistoricalUnavailable)
		}
		if c := d.SmallestChange; c != nil {
			fmt.Fprintf(&b, "  A $%d annual withdrawal cut reaches the 95%% historical funding criterion (new annual withdrawal $%.2f).\n", c.ReductionUSD, c.NewAnnualWithdrawalUSD)
		}
		fmt.Fprintln(&b)
	}
	fmt.Fprintf(&b, "Scenario minus baseline · minimum liquid net worth %+.2f USD", r.Difference.MinimumLiquidityUSD)
	if p := r.Difference.PassRatePoints; p != nil {
		fmt.Fprintf(&b, ", historical funding rate %+.1f percentage points", *p)
	}
	if p := r.Difference.HouseholdPassRatePoints; p != nil {
		fmt.Fprintf(&b, ", dated household funding rate %+.1f percentage points", *p)
	}
	fmt.Fprintln(&b)
	return decisionText(b.String())
}

// authorPlan accepts either a plan file or the same plan inside an ops request.
// Commands operating on the plan itself do not use a forecast horizon.
func authorPlan(raw []byte) (json.RawMessage, error) {
	plan, _, err := planwire.Unwrap(raw)
	if err != nil {
		return nil, err
	}
	return planwire.ToEngine(plan)
}
