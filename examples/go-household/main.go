// Run from a source checkout with: go run ./examples/go-household
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/KameronKales/planfi-cli/planning"
)

func main() {
	if err := example(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func example(ctx context.Context) error {
	plan := planning.Plan{
		Age: 40, RetirementAge: 65, LifeExpectancy: 90, Years: 30,
		AnnualSpendingUSD: 36000, WithdrawalRate: 0.04, InflationRate: 0.02,
		Stocks: planning.Account{InitialUSD: 25000, MonthlyContributionUSD: 300, AnnualGrowthRate: 0.05},
		Cash:   planning.Account{InitialUSD: 5000, MonthlyContributionUSD: 100, AnnualGrowthRate: 0.01},
	}
	rows, err := planning.Forecast(ctx, plan, 12)
	if err != nil {
		return err
	}
	fmt.Printf("Month %d net worth: $%.2f\n", rows[12].Month, rows[12].NetWorthUSD)
	dir, err := os.MkdirTemp("", "planfi-example-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	household, err := planning.Open(ctx, filepath.Join(dir, "household.sqlite"))
	if err != nil {
		return err
	}
	defer household.Close()
	if _, err = household.SetOpeningCash(ctx, "2024-01-01", 150000, ""); err != nil {
		return err
	}
	_, err = household.SaveEntry(ctx, planning.Entry{ID: "utilities", Name: "Utilities", Kind: "expense", Frequency: "monthly", StartDate: "2024-01-05", AmountCents: 25000}, "")
	if err != nil {
		return err
	}
	budget, err := household.MonthlyBudget(ctx, "2024-01")
	if err != nil {
		return err
	}
	if budget.ClosingCents != nil {
		fmt.Printf("January closing cash: %d cents\n", *budget.ClosingCents)
	}
	if err := household.CreateScenario(ctx, "baseline", plan); err != nil {
		return err
	}
	review, err := household.Review(ctx, "baseline", "2024-01-31")
	if err != nil {
		return err
	}
	fmt.Printf("Review on %s: $%.2f cash (%s)\n", review.AsOf, review.CashUSD, review.CashSource)
	return nil
}
