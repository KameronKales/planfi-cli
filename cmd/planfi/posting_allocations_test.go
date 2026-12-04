package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestPostedAllocationsAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			db := filepath.Join(t.TempDir(), "split.db")
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, db)
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { h.Close() }()
			_, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), "")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile("../../examples/split-refund.json")
			if err != nil {
				t.Fatal(err)
			}
			var q planning.BankStatementRequest
			if err = json.Unmarshal(raw, &q); err != nil {
				t.Fatal(err)
			}
			report := func() planning.CategorySpendingReport {
				r, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			q.Allocations["JUN-02"][0].Amount = planning.USDFromCents(4999)
			if _, err = h.ImportBankStatement(ctx, q); err == nil {
				t.Fatal("accepted one-cent short split")
			}
			if len(report().Postings) != 0 {
				t.Fatal("partial import")
			}
			q.Allocations["JUN-02"][0].Amount = planning.USDFromCents(5000)
			if _, err = h.PreviewBankStatement(ctx, q); err != nil || len(report().Postings) != 0 {
				t.Fatal("preview wrote bank activity", err)
			}
			if _, err = h.ImportBankStatement(ctx, q); err != nil {
				t.Fatal(err)
			}
			again, err := h.ImportBankStatement(ctx, q)
			if err != nil || again.Rows[1].Status != "duplicate" || again.Rows[2].Status != "duplicate" {
				t.Fatal(again, err)
			}
			r := report()
			if len(r.Postings) != 3 || r.Categories[0].Net.Cents() != 4000 || r.Categories[1].Net.Cents() != 2550 || r.Net.Cents() != 6550 || r.Postings[0].Kind != "income" || r.Postings[1].Amount.Cents() != -7550 {
				t.Fatal(r)
			}
			m, err := h.MonthlyBudget(ctx, "2024-01")
			if err != nil {
				t.Fatal(err)
			}
			if v, ok := m.Closing.Value(); !ok || v.Cents() != 113450 || m.Expenses.Cents() != 6550 || m.Income.Cents() != 20000 {
				t.Fatal(m)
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
			target := planning.AttributeBankPostingRequest{Destination: "checking", FITID: "JUN-02", Revision: r.Postings[1].Revision, Allocations: []planning.PostingAllocation{{Category: "food", Amount: planning.USDFromCents(6000)}, {Category: "household", Amount: planning.USDFromCents(1550)}}}
			updated, err := h.AttributeBankPosting(ctx, target)
			if err != nil || updated.Revision == target.Revision {
				t.Fatal(updated, err)
			}
			if _, err = h.AttributeBankPosting(ctx, target); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal(err)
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
			q.Allocations = nil // The original file alone must retain the edited allocation.
			if _, err = h.ImportBankStatement(ctx, q); err != nil {
				t.Fatal(err)
			}
			r = report()
			if r.Net.Cents() != 6550 || r.Categories[0].Net.Cents() != 5000 || r.Categories[1].Net.Cents() != 1550 {
				t.Fatal(r)
			}
			rows, err := h.Forecast(ctx, "linked", 1)
			if err != nil || rows[0].Cash.Cents() != 113450 {
				t.Fatal(rows, err)
			}
		})
	}
}
