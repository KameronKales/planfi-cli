package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	ctx := context.Background()
	plan := planning.Plan{
		Age: new(39.0), RetirementAge: new(67.0), LifeExpectancy: new(90.0), Years: 1,
		DesiredAnnualSpend: new(planning.USDFromCents(2500000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.0),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(2500000)},
		Cash:   &planning.Cash{InitialValue: planning.USDFromCents(500000)},
	}
	independent, err := planning.Forecast(ctx, plan, 12)
	check(err)
	h, err := planning.WithStore(memory.New())
	check(err)
	rev, err := h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(140000), "")
	check(err)
	check(h.CreateScenario(ctx, "fir", plan))
	link, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "fir", Action: planning.LinkBudgetCash, Month: "2024-01", Revision: 1})
	check(err)
	receipt, err := h.ForecastWithReceipt(ctx, "fir", 12)
	check(err)
	data, err := json.Marshal(receipt)
	check(err)
	directory, err := os.MkdirTemp("", "planfi-go-replay-")
	check(err)
	defer os.RemoveAll(directory)
	path := filepath.Join(directory, "receipt.json")
	check(os.WriteFile(path, data, 0600))
	_, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(152315), rev)
	check(err)
	live, err := h.Forecast(ctx, "fir", 12)
	check(err)
	check(h.Close())
	data, err = os.ReadFile(path)
	check(err)
	var saved planning.ForecastReceipt
	check(json.Unmarshal(data, &saved))
	replayed, err := planning.ReplayForecast(ctx, saved)
	check(err)
	if len(saved.Rows) != 13 || len(replayed) != 13 || len(independent) != 13 || len(live) != 13 || !reflect.DeepEqual(replayed, saved.Rows) {
		panic("13 complete rows must replay exactly")
	}
	for i := range 13 {
		if independent[i].Month != i || saved.Rows[i].Month != i || live[i].Month != i ||
			independent[i].NetWorth.Cents() != 3000000 || saved.Rows[i].NetWorth.Cents() != 2640000 || live[i].NetWorth.Cents() != 2652315 {
			panic(fmt.Sprintf("independent/linked/edited net worth differs in row %d", i))
		}
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		panic("module build information unavailable")
	}
	var module *debug.Module
	for _, v := range info.Deps {
		if v.Path == "github.com/KameronKales/planfi-cli" {
			module = v
		}
	}
	if module == nil || module.Replace != nil || module.Version == "" {
		panic("Expected a versioned PlanFi dependency in the consumer build")
	}
	check(json.NewEncoder(os.Stdout).Encode(map[string]any{
		"dependency": module, "source": link.Observation, "openingIndependent": independent[0].NetWorth,
		"openingLinked": saved.Rows[0].NetWorth, "openingEdited": live[0].NetWorth,
		"capturedRows": saved.Rows, "replayedRows": replayed, "receiptDigest": saved.IntegrityDigest,
	}))
}
