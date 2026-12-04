// Run from a source checkout with: go run ./examples/go-household
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func main() {
	if err := example(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func example(ctx context.Context) error {
	plan := planning.Plan{
		Age: new(40.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 30,
		DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.02),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(2500000), MonthlyContribution: planning.USDFromCents(30000), AnnualAppreciationRate: 0.05},
		Cash:   &planning.Cash{InitialValue: planning.USDFromCents(500000), MonthlyContribution: planning.USDFromCents(10000), AnnualAppreciationRate: 0.01},
	}
	rows, err := planning.Forecast(ctx, plan, 12)
	if err != nil {
		return err
	}
	fmt.Printf("Month %d net worth: $%s\n", rows[12].Month, rows[12].NetWorth)
	household, err := planning.WithStore(memory.New())
	if err != nil {
		return err
	}
	defer household.Close()
	revision, err := household.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(150000), "")
	if err != nil {
		return err
	}
	_, err = household.SaveEntry(ctx, planning.Entry{ID: "utilities", Name: "Utilities", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2024-01-05", Amount: planning.USDFromCents(25000)}, "")
	if err != nil {
		return err
	}
	budget, err := household.MonthlyBudget(ctx, "2024-01")
	if err != nil {
		return err
	}
	if closing, known := budget.Closing.Value(); known {
		fmt.Printf("January closing cash: $%s\n", closing)
	}
	created, err := household.CreateScenario(ctx, "baseline", plan)
	if err != nil {
		return err
	}
	review, err := household.Review(ctx, "baseline", "2024-01-31")
	if err != nil {
		return err
	}
	fmt.Printf("Review on %s: $%s cash (%s)\n", review.AsOf, review.Cash, review.CashSource)
	if _, err := household.UseBudgetCash(ctx, planning.BudgetCashRequest{Revision: created.Revision,
		Scenario: created.Scenario, Action: planning.LinkBudgetCash, Month: "2024-01",
	}); err != nil {
		return err
	}
	receipt, err := household.ForecastWithReceipt(ctx, "baseline", 12)
	if err != nil {
		return err
	}
	fmt.Printf("Captured January Budget cash: $%s\n", receipt.Rows[0].Cash)
	capturedDigest := receipt.IntegrityDigest // Keep separately in an access-controlled audit store.
	saved, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if _, err := household.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(180000), revision); err != nil {
		return err
	}
	live, err := household.Forecast(ctx, "baseline", 12)
	if err != nil {
		return err
	}
	var original planning.ForecastReceipt
	if err := json.Unmarshal(saved, &original); err != nil {
		return err
	}
	if original.IntegrityDigest != capturedDigest {
		return fmt.Errorf("receipt differs from the captured audit digest")
	}
	// ReplayForecast checks every row against the receipt without opening a household.
	replayed, err := planning.ReplayForecast(ctx, original)
	if err != nil {
		return err
	}
	fmt.Printf("After editing Budget: $%s live, $%s in the %d replayed rows\n", live[0].Cash, replayed[0].Cash, len(replayed))
	return nil
}
