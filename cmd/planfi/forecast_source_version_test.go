package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestForecastSourceVersionAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "household.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			ok := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			data, err := os.ReadFile("../../examples/plan.json")
			ok(err)
			_, err = h.CreateScenarioDocument(ctx, "river", data)
			ok(err)
			_, err = h.SetOpeningCash(ctx, "2026-11-01", planning.USDFromCents(147500), "")
			ok(err)
			e := planning.Entry{ID: "transit", Name: "Transit", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-11-04", Amount: planning.USDFromCents(12550)}
			budgetRevision, err := h.SaveEntry(ctx, e, "")
			ok(err)
			account := func(id string, cents int64, rev int64) {
				t.Helper()
				_, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Revision: rev, Account: planning.InvestmentAccount{ID: id, Name: id, Kind: "brokerage", Institution: "Example", Owners: []string{id}, AsOf: "2026-11-30", Balance: planning.KnownBalance(planning.USDFromCents(cents))}})
				ok(err)
			}
			account("robin", 25125, 0)
			account("wren", 39975, 0)
			q := planning.InventoryForecastRequest{Scenario: "river", Months: 2, AccountIDs: []string{"robin", "wren"}}
			preview := func() planning.InventoryForecastResult {
				t.Helper()
				q.ExpectedSourceVersion = nil
				r, err := h.ForecastWithAccounts(ctx, q)
				ok(err)
				q.ExpectedSourceVersion = &r.SourceVersion
				return r
			}
			stale := func() {
				t.Helper()
				if _, err := h.ForecastWithAccounts(ctx, q); !errors.Is(err, planning.ErrRevisionConflict) {
					t.Fatalf("preview: %v", err)
				}
				if _, err := h.ForecastWithAccountsReceipt(ctx, q); !errors.Is(err, planning.ErrRevisionConflict) {
					t.Fatalf("capture: %v", err)
				}
			}
			independent := preview()
			if independent.SourceVersion.BudgetCashRevision != "" {
				t.Fatal("unlinked scenario has a Budget source")
			}
			_, err = h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "river", Revision: planning.RevisionFromInt64(independent.ScenarioRevision), Action: planning.LinkBudgetCash, Month: "2026-11"})
			ok(err)
			stale()
			original := preview()
			if original.Rows[0].NetWorth.Cents() != 200050 || original.SourceVersion.BudgetCashRevision != original.BudgetCashSource.Revision {
				t.Fatal(original.SourceVersion, original.Rows[0].NetWorth)
			}
			receipt, err := h.ForecastWithAccountsReceipt(ctx, q)
			ok(err)
			account("unselected", 9999, 0)
			slices.Reverse(q.AccountIDs)
			_, err = h.ForecastWithAccounts(ctx, q)
			ok(err)
			e.Amount = planning.USDFromCents(16550)
			_, err = h.SaveEntry(ctx, e, budgetRevision)
			ok(err)
			stale()
			if r := preview(); r.Rows[0].NetWorth.Cents() != 196050 {
				t.Fatal(r.Rows[0].NetWorth)
			}
			_, err = h.ForecastWithAccountsReceipt(ctx, q)
			ok(err)
			account("robin", 25125, 1)
			stale()
			refreshed := preview()
			_, err = h.EditScenario(ctx, "river", planning.RevisionFromInt64(refreshed.ScenarioRevision), "inflationRate", 0.031)
			ok(err)
			stale()
			preview()
			q.AccountIDs = []string{"robin", "unselected"}
			stale()
			replayed, err := planning.ReplayForecast(ctx, receipt)
			ok(err)
			if !slices.EqualFunc(replayed, receipt.Rows, planning.MonthBalance.Equal) || replayed[0].NetWorth.Cents() != 200050 {
				t.Fatal("original receipt failed to replay")
			}
		})
	}
}
