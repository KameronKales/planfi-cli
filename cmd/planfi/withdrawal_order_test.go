package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestOrderedRetirementSpendingAndReplay(t *testing.T) {
	data, err := os.ReadFile("../../examples/withdrawal-order.json")
	if err != nil {
		t.Fatal(err)
	}
	var q struct{ Plan planning.Plan }
	if err = json.Unmarshal(data, &q); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	project := func() []planning.MonthBalance {
		t.Helper()
		rows, err := planning.Forecast(ctx, q.Plan, 3)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	rows := project()
	if len(rows) != 4 || rows[3].RMD.AccountBalance.Cents() != 950000 || rows[3].RMD.RothAccounts[0].Balance.Cents() != 0 || rows[3].RetirementSpending.Unmet.Cents() != 0 || rows[3].RMD.OrderedDraws[0].Net.Cents() != 50000 || rows[3].RMD.OrderedDraws[1].Net.Cents() != 50000 {
		t.Fatal(rows)
	}
	h, err := planning.Open(ctx, t.TempDir()+"/book.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err = h.CreateScenario(ctx, "ordered", q.Plan); err != nil {
		t.Fatal(err)
	}
	receipt, err := h.ForecastWithReceipt(ctx, "ordered", 3)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	var saved planning.ForecastReceipt
	if err = json.Unmarshal(encoded, &saved); err != nil {
		t.Fatal(err)
	}
	replay, err := planning.ReplayForecast(ctx, saved)
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		if !rows[i].Equal(replay[i]) {
			t.Fatalf("offline replay differs in month %d", i)
		}
	}
	cfg := q.Plan.HouseholdRMD
	cfg.WithdrawalOrder[0], cfg.WithdrawalOrder[1] = cfg.WithdrawalOrder[1], cfg.WithdrawalOrder[0]
	reversed := project()
	if reversed[3].RMD.AccountBalance.Cents() != 700000 || reversed[3].RMD.RothAccounts[0].Balance.Cents() != 250000 || reversed[3].RetirementSpending.Unmet.Cents() != 0 {
		t.Fatal(reversed[3])
	}
	order := cfg.WithdrawalOrder
	cfg.WithdrawalOrder = nil
	legacy := project()
	if legacy[3].RetirementSpending.Unmet.Cents() != 100000 || legacy[3].RMD.AccountBalance.Cents() != 1000000 || legacy[3].RMD.OrderedDraws != nil {
		t.Fatal(legacy[3])
	}
	cfg.WithdrawalOrder = order
	cfg.WithdrawalOrder[1].OwnerID = "Other"
	if _, err = planning.Forecast(ctx, q.Plan, 3); err == nil || !strings.Contains(err.Error(), "accountId") {
		t.Fatalf("owner validation: %v", err)
	}
	cfg.WithdrawalOrder[1].OwnerID = "Juniper"
	cfg.WithdrawalOrder[1].FirstRothContributionYear = new(planning.Integer(2023))
	if _, err = planning.Forecast(ctx, q.Plan, 3); err == nil || !strings.Contains(err.Error(), "firstRothContributionYear") {
		t.Fatalf("qualification validation: %v", err)
	}
	cfg.WithdrawalOrder[1].FirstRothContributionYear = new(planning.Integer(2015))
	cfg.Accounts[0].BirthYear = 1952
	for i := range cfg.WithdrawalOrder {
		cfg.WithdrawalOrder[i].OwnerBirthDate = "1952-01-01"
	}
	cfg.Accounts[0].PriorDecemberBalance = planning.USDFromCents(2550000)
	rmd := project()
	if rmd[1].RMD.Gross.Cents() != 100000 || rmd[1].RMD.OrderedDraws[0].Net.Cents() != 0 || rmd[2].RMD.OrderedDraws[0].Net.Cents() != 100000 {
		t.Fatal(rmd[1], rmd[2])
	}
	// Twelve funded bills reduce the December balance to $13,500. At age
	// 75 the next required distribution uses the 24.6 divisor on that close.
	nextYear, err := planning.Forecast(ctx, q.Plan, 13)
	if err != nil {
		t.Fatal(err)
	}
	if nextYear[12].RMD.AccountBalance.Cents() != 1350000 || nextYear[13].RMD.Gross.Cents() != 54878 || nextYear[13].RMD.OrderedDraws[0].Net.Cents() != 45122 || nextYear[13].RetirementSpending.Unmet.Cents() != 0 {
		t.Fatal(nextYear[12], nextYear[13])
	}
	cfg.Accounts[0].OpeningNondeductibleBasis = new(planning.USDFromCents(100))
	if _, err = planning.Forecast(ctx, q.Plan, 3); err == nil || !strings.Contains(err.Error(), "openingNondeductibleBasis") {
		t.Fatalf("basis validation: %v", err)
	}

}
