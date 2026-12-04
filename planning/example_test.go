package planning_test

import (
	"context"
	"fmt"
	"log"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func ExampleForecast() {
	plan := planning.Plan{
		Age: new(40.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 1,
		DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.02),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(10000), MonthlyContribution: planning.USDFromCents(1007)},
	}
	rows, err := planning.Forecast(context.Background(), plan, 1)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(rows[0].NetWorth, rows[1].NetWorth)
	// Output: 100.00 110.07
}

func ExampleWithStore() {
	ctx := context.Background()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		log.Fatal(err)
	}
	defer h.Close()
	if _, err := h.SetOpeningCash(ctx, "2024-02-01", planning.USDFromCents(0), ""); err != nil {
		log.Fatal(err)
	}
	month, err := h.MonthlyBudget(ctx, "2024-02")
	if err != nil {
		log.Fatal(err)
	}
	if closing, known := month.Closing.Value(); known {
		fmt.Printf("February closing cash: $%s\n", closing)
	}
	// Output: February closing cash: $0.00
}
