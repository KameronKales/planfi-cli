package main

import (
	"encoding/json"
	"errors"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvelopeOwnershipAndRollover(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			db := filepath.Join(t.TempDir(), "budget.sqlite")
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, db)
				if err != nil && strings.Contains(err.Error(), "this build omits SQLite") {
					t.Skip("SQLite disabled under planfi_nosqlite build tag")
				}
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { h.Close() }()
			money := planning.USDFromCents
			amount := func(r planning.EnvelopeReport, id string) int64 {
				for _, e := range r.Categories {
					if e.Category == id {
						return e.Balance.Cents()
					}
				}
				return 0
			}
			move := func(id, date, from, to string, n int64) planning.EnvelopeReport {
				t.Helper()
				r, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: id, Date: date, From: from, To: to, Amount: money(n)})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			q := planning.CategoryMove{ID: "early", Date: "2024-01-01", To: "car", Amount: money(10)}
			if _, err := h.MoveCategoryFunds(ctx, q); err == nil {
				t.Fatal("unknown cash used")
			}
			if _, err = h.SetOpeningCash(ctx, "2024-01-01", money(100000), ""); err != nil {
				t.Fatal(err)
			}
			move("repairs", "2024-01-01", "", "car", 30000)
			move("food", "2024-01-01", "", "groceries", 20000)
			raw, err := os.ReadFile("../../examples/category-envelopes.json")
			if err != nil {
				t.Fatal(err)
			}
			var steps []struct {
				Operation string
				Input     json.RawMessage
			}
			if err = json.Unmarshal(raw, &steps); err != nil {
				t.Fatal(err)
			}
			var bank planning.BankStatementRequest
			if err = json.Unmarshal(steps[1].Input, &bank); err != nil {
				t.Fatal(err)
			}
			if _, err = h.ImportBankStatement(ctx, bank); err != nil {
				t.Fatal(err)
			}
			if _, err = h.ImportBankStatement(ctx, bank); err != nil {
				t.Fatal(err)
			}
			get := func(date string) planning.EnvelopeReport {
				t.Helper()
				r, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: date})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			if r := get("2024-01-31"); r.Cash.Cents() != 85000 || r.Unassigned.Cents() != 50000 || amount(r, "groceries") != 5000 || amount(r, "car") != 30000 {
				t.Fatal(r)
			}
			r := move("top-up", "2024-02-01", "car", "groceries", 2500)
			if r.Cash.Cents() != 85000 || r.Unassigned.Cents() != 50000 || amount(r, "car") != 27500 || amount(r, "groceries") != 7500 {
				t.Fatal(r)
			}
			r = move("top-up", "2024-02-01", "car", "groceries", 2500)
			if len(r.Moves) != 3 {
				t.Fatal(r)
			}
			_, err = h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: "top-up", Date: "2024-02-01", From: "car", To: "groceries", Amount: money(2499)})
			if !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal(err)
			}
			q.ID = "over"
			q.Amount = money(50001)
			if _, err = h.MoveCategoryFunds(ctx, q); err == nil {
				t.Fatal("over-assigned cash")
			}
			if _, err = h.SaveEntry(ctx, planning.Entry{ID: "later-pay", Name: "Pay", Kind: planning.Income, Frequency: planning.Once, StartDate: "2024-02-10", Amount: money(10000)}, ""); err != nil {
				t.Fatal(err)
			}
			if _, err = h.SaveEntry(ctx, planning.Entry{ID: "later-shop", Name: "Shop", Kind: planning.Expense, Category: "groceries", Frequency: planning.Once, StartDate: "2024-02-04", Amount: money(10000)}, ""); err != nil {
				t.Fatal(err)
			}
			r = get("2024-02-05")
			if r.Cash.Cents() != 75000 || amount(r, "groceries") != -2500 || r.Unassigned.Cents() != 50000 || r.AvailableToAssign.Cents() != 47500 {
				t.Fatal(r)
			}
			q.Date = "2024-02-05"
			q.Amount = money(50000)
			if _, err = h.MoveCategoryFunds(ctx, q); err == nil {
				t.Fatal("assigned future income or overspent funds")
			}
			r = get("2024-02-12")
			if r.Cash.Cents() != 85000 || r.Unassigned.Cents() != 60000 {
				t.Fatal(r)
			}
			r = move("cover", "2024-02-05", "", "groceries", 2500)
			if amount(r, "groceries") != 0 || r.Unassigned.Cents() != 47500 {
				t.Fatal(r)
			}
			bank.Statement = strings.NewReplacer("20240101000000", "20240201000000", "20240131120000", "20240229120000", "20240115120000", "20240215120000", "<TRNTYPE>DEBIT", "<TRNTYPE>CREDIT", "-150.00", "10.00", "GROC-1", "RETURN-1", "850.00", "860.00").Replace(bank.Statement)
			bank.Allocations = map[string][]planning.PostingAllocation{"RETURN-1": {{Category: "groceries", Amount: money(1000)}}}
			if _, err = h.ImportBankStatement(ctx, bank); err != nil {
				t.Fatal(err)
			}
			if r := get("2024-02-12"); r.Cash.Cents() != 85000 || amount(r, "groceries") != 0 {
				t.Fatal(r)
			}
			if r := get("2024-02-15"); r.Cash.Cents() != 86000 || amount(r, "groceries") != 1000 || r.Unassigned.Cents() != 57500 {
				t.Fatal(r)
			}
			if _, err = h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: "retro", Date: "2024-01-31", From: "car", To: "other", Amount: money(29000)}); err == nil {
				t.Fatal("retroactive move consumed a later transfer's funds")
			}
			if backend == "sqlite" {
				if err = h.Close(); err != nil {
					t.Fatal(err)
				}
				h, err = planning.Open(ctx, db)
				if err != nil {
					t.Fatal(err)
				}
			}
			data, err := os.ReadFile("../../examples/plan.json")
			if err != nil {
				t.Fatal(err)
			}
			created, err := h.CreateScenarioDocument(ctx, "linked", data)
			if err != nil {
				t.Fatal(err)
			}
			_, err = h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "linked", Revision: created.Revision, Action: planning.LinkBudgetCash, Month: "2024-01"})
			if err != nil {
				t.Fatal(err)
			}
			rows, err := h.Forecast(ctx, "linked", 1)
			if err != nil || rows[0].Cash.Cents() != 85000 {
				t.Fatal(err, rows)
			}
		})
	}
}
