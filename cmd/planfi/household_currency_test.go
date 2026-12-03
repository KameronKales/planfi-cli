package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func loadHouseholdFXExample(t *testing.T, id string, target any) {
	t.Helper()
	b, err := os.ReadFile("../../examples/household-fx-" + id + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(b, target); err != nil {
		t.Fatal(err)
	}
}
func TestHouseholdCurrencyAcrossStores(t *testing.T) {
	for _, store := range []string{"memory", "sqlite", "postgres"} {
		t.Run(store, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			path := ""
			switch store {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				path = filepath.Join(t.TempDir(), "home.sqlite")
				h, err = planning.Open(ctx, path)
			case "postgres":
				path = disposablePostgres(t)
				h, err = planning.Open(ctx, path)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { h.Close() }()
			var currency planning.ReportingCurrency
			loadHouseholdFXExample(t, "currency", &currency)
			if _, err = h.SetReportingCurrency(ctx, currency); err != nil {
				t.Fatal(err)
			}
			var q planning.SaveCurrencyBudgetRecordsRequest
			loadHouseholdFXExample(t, "budget", &q)
			if _, err = h.SaveCurrencyBudgetRecords(ctx, q); err != nil {
				t.Fatal(err)
			}
			var inv planning.SaveInvestmentAccountRequest
			loadHouseholdFXExample(t, "brokerage", &inv)
			if _, err = h.SaveInvestmentAccount(ctx, inv); err != nil {
				t.Fatal(err)
			}
			var rates planning.SaveExchangeRatesRequest
			loadHouseholdFXExample(t, "rates", &rates)
			if _, err = h.SaveExchangeRates(ctx, rates); err != nil {
				t.Fatal(err)
			}
			if path != "" {
				h.Close()
				h, err = planning.Open(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
			}
			check := func(h *planning.Household) {
				r, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-01-31"})
				if err != nil || r.Currency != "GBP" || r.NetWorth.Value == nil || r.NetWorth.Value.Amount != "162.00" || r.Categories[0].Remaining.Value.Amount != "14.00" || len(r.Postings) != 1 || r.Postings[0].Reported.Rates[0].Date != "2026-01-10" {
					t.Fatal(r, err)
				}
			}
			check(h)
			if store == "sqlite" {
				dest := filepath.Join(t.TempDir(), "copy.sqlite")
				if err := storage.Copy(ctx, path, dest); err != nil {
					t.Fatal(err)
				}
				copied, err := planning.Open(ctx, dest)
				if err != nil {
					t.Fatal(err)
				}
				defer copied.Close()
				check(copied)
			}
		})
	}
}
