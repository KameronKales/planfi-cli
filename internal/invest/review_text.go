package invest

import (
	"bytes"
	"fmt"
	"io"
	"strings"
)

func printReview(out io.Writer, r review, o reviewOptions, briefText string) error {
	var b bytes.Buffer
	fmt.Fprintf(&b, "Household review · %s · %s\n", r.Scenario, r.AsOf)
	fmt.Fprintf(&b, "Net worth $%.2f · Liquid net worth $%.2f\nCash $%.2f (%s) · Investments $%.2f\n", r.Balances["totalNetWorth"], r.Balances["liquidNetWorth"], r.Balances["cashValue"], r.CashSource, r.Balances["stockValue"])
	writeReviewLines(&b, r.Warnings, 3, "data notes")
	if r.Previous != "" {
		fmt.Fprintf(&b, "\nChanges since %s\n", r.Previous)
		writeReviewLines(&b, r.Changes, 6, "changes")
	} else {
		fmt.Fprintln(&b, "\nFirst review for this scenario. These balances establish the baseline.")
	}
	d := r.Decision
	fmt.Fprintln(&b, "\nGoal outlook")
	if g := d.RetirementGoalCoverage; g != nil {
		fmt.Fprintf(&b, "  Retirement spending funded in %d of %d modeled retirement months.\n", g.FullyFundedMonths, g.RetirementMonths)
	} else {
		fmt.Fprintln(&b, "  Full retirement falls outside the modeled horizon.")
	}
	fmt.Fprintf(&b, "  Lowest liquid net worth $%.2f at age %.1f (month %d).\n", d.MinimumLiquidity.AmountUSD, d.MinimumLiquidity.Age, d.MinimumLiquidity.Month)
	for _, g := range d.OtherGoals[:min(3, len(d.OtherGoals))] {
		fmt.Fprintf(&b, "  %s · %s", g.Name, strings.ReplaceAll(g.Status, "_", " "))
		if g.FundedUSD != nil && g.TargetUSD != nil {
			fmt.Fprintf(&b, " · $%.2f of $%.2f", *g.FundedUSD, *g.TargetUSD)
		}
		fmt.Fprintln(&b)
	}
	if len(d.OtherGoals) > 3 {
		fmt.Fprintf(&b, "  %d more goals in -format json.\n", len(d.OtherGoals)-3)
	}
	if h := d.Historical; h != nil {
		fmt.Fprintf(&b, "  Historical withdrawals funded in %d of %d windows. Hardest period %s through %s.\n", h.FullyFundedWindows, h.TotalWindows, h.HardestPeriod.StartMonth, h.HardestPeriod.EndMonth)
	} else if d.HistoricalUnavailable != "" {
		fmt.Fprintln(&b, " ", d.HistoricalUnavailable)
	}
	fmt.Fprintln(&b, "\nDecisions to consider")
	actions := 0
	if d.LoanArrears.FirstPastDueMonth != nil {
		d.LoanArrears.writeText(&b)
		actions++
	}
	if point := d.FirstSpendingShortfall; point != nil {
		fmt.Fprintf(&b, "  Review the $%.2f spending shortfall in month %d (age %.1f).\n", point.AmountUSD, point.Month, point.Age)
		actions++
	}
	if c := d.SmallestChange; c != nil && c.ReductionUSD > 0 {
		fmt.Fprintf(&b, "  Test reducing annual portfolio withdrawals by $%d to $%.2f under the historical 95%% funding criterion.\n", c.ReductionUSD, c.NewAnnualWithdrawalUSD)
		actions++
	}
	for _, g := range d.OtherGoals {
		if g.Status != "covered" {
			fmt.Fprintf(&b, "  Review %s. %s\n", g.Name, g.Basis)
			actions++
			break
		}
	}
	if len(r.Warnings) > 0 {
		fmt.Fprintln(&b, "  Confirm the dated balances or prices flagged above before acting.")
		actions++
	}
	if actions == 0 {
		fmt.Fprintln(&b, "  Keep the current assumptions under review at your next check-in.")
	}
	if strings.TrimSpace(briefText) != "" {
		fmt.Fprintf(&b, "\n%s\n", strings.TrimRight(briefText, "\n"))
	}
	fmt.Fprintf(&b, "\nPlanFi %s · Tax rules %s · %s history through %s\n", r.EngineVersion, r.RulesVersion, r.HistorySource, r.HistoryThrough)
	switch {
	case o.replay != "":
		fmt.Fprintln(&b, "Verified against the saved results using frozen inputs.")
	case o.save:
		fmt.Fprintln(&b, "Saved this review.")
	case o.show == "":
		fmt.Fprintln(&b, "Use -save to keep this review.")
	}
	_, err := out.Write(b.Bytes())
	return err
}

func writeReviewLines(b *bytes.Buffer, lines []string, limit int, label string) {
	for _, line := range lines[:min(len(lines), limit)] {
		fmt.Fprintln(b, "  •", line)
	}
	if len(lines) > limit {
		fmt.Fprintf(b, "  %d more %s in -format json.\n", len(lines)-limit, label)
	}
}
