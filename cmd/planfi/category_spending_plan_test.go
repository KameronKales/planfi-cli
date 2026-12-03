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

func TestMonthlyCategorySpendingPlan(t *testing.T) {
	raw, err := os.ReadFile("../../examples/monthly-category-plan.json")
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
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "budget.sqlite")
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, path)
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { h.Close() }()
			q := planning.CategorySpendingPlanRequest{Month: "2026-01", Category: "groceries"}
			amount := planning.USDFromCents(40000)
			write := planning.SaveCategorySpendingTargetRequest{Month: q.Month, Category: q.Category, Target: &amount}
			known := func(value planning.Balance, want int64) {
				t.Helper()
				v, ok := value.Value()
				if !ok || v.Cents() != want {
					t.Fatal(v, ok, "want", want)
				}
			}
			unknown := func(value planning.Balance) {
				t.Helper()
				if v, ok := value.Value(); ok {
					t.Fatal("unexpected known balance", v)
				}
			}
			get := func() planning.CategorySpendingPlanReport {
				t.Helper()
				r, err := h.CategorySpendingPlan(ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			save := func() planning.CategorySpendingPlanReport {
				t.Helper()
				r, err := h.SaveCategorySpendingTarget(ctx, write)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			unknown(get().Target)
			before := save()
			known(before.Target, 40000)
			unknown(before.FundedAtMonthEnd)
			if before.Basis != "posted_to_date" || before.NetPosted.Cents() != 0 {
				t.Fatal(before)
			}
			if _, err := h.SaveCategorySpendingTarget(ctx, write); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal("duplicate create", err)
			}
			_, err = h.SetOpeningCash(ctx, "2025-12-01", planning.USDFromCents(100000), "")
			if err != nil {
				t.Fatal(err)
			}
			for _, i := range []int{1, 2} {
				var move planning.CategoryMove
				if err = json.Unmarshal(steps[i].Input, &move); err != nil {
					t.Fatal(err)
				}
				if _, err = h.MoveCategoryFunds(ctx, move); err != nil {
					t.Fatal(err)
				}
			}
			var bank planning.BankStatementRequest
			if err = json.Unmarshal(steps[3].Input, &bank); err != nil {
				t.Fatal(err)
			}
			if _, err = h.ImportBankStatement(ctx, bank); err != nil {
				t.Fatal(err)
			}
			if backend == "sqlite" {
				h.Close()
				h, err = planning.Open(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
			}
			r := get()
			known(r.FundedAtMonthEnd, -6500)
			known(r.Target, 40000)
			known(r.Variance, 1000)
			if r.NetPosted.Cents() != 39000 || r.Revision != before.Revision {
				t.Fatal(r)
			}
			write.Revision = r.Revision
			amount = planning.USDFromCents(42000)
			r = save()
			known(r.Variance, 3000)
			known(r.FundedAtMonthEnd, -6500)
			if _, err = h.SaveCategorySpendingTarget(ctx, write); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal("stale edit", err)
			}
			write.Revision = r.Revision
			amount = planning.USDFromCents(0)
			r = save()
			known(r.Target, 0)
			known(r.Variance, -39000)
			q.Month = "2026-02"
			unknown(get().Target)
			q.Month = "2026-01"
			write.Clear = true
			write.Revision = r.Revision
			if _, err = h.SaveCategorySpendingTarget(ctx, write); err == nil {
				t.Fatal("ambiguous clear")
			}
			write.Target = nil
			cleared := save()
			unknown(cleared.Target)
			unknown(cleared.Variance)
			known(cleared.FundedAtMonthEnd, -6500)
			if cleared.NetPosted.Cents() != 39000 || cleared.Revision != "" {
				t.Fatal(cleared)
			}
			if _, err = h.SaveCategorySpendingTarget(ctx, write); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal("stale delete", err)
			}
			write.Clear = false
			write.Target = &amount
			write.Revision = ""
			amount = planning.USDFromCents(-1)
			if _, err = h.SaveCategorySpendingTarget(ctx, write); err == nil {
				t.Fatal("negative target")
			}
			unknown(get().Target)
		})
	}
}

func TestMonthlySpendingPlanCountsPostedCardActivityOnce(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	var fixture struct{ Checking, Card planning.BankStatementRequest }
	b, err := os.ReadFile("../../examples/card-register-60.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(b, &fixture); err != nil {
		t.Fatal(err)
	}
	_, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []planning.BankStatementRequest{fixture.Checking, fixture.Card} {
		if _, err = h.ImportBankStatement(ctx, account); err != nil {
			t.Fatal(err)
		}
	}
	limit := planning.USDFromCents(10000)
	write := planning.SaveCategorySpendingTargetRequest{Month: "2024-01", Category: "groceries", Target: &limit}
	r, err := h.SaveCategorySpendingTarget(ctx, write)
	if err != nil {
		t.Fatal(err)
	}
	variance, ok := r.Variance.Value()
	if r.NetPosted.Cents() != 10000 || !ok || variance.Cents() != 0 {
		t.Fatalf("card $120 purchase less $20 refund; exclude both sides of the $60 payment: %+v", r)
	}
	var feb planning.BankStatementRequest
	b, err = os.ReadFile("../../examples/bank-csv-first.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(b, &feb); err != nil {
		t.Fatal(err)
	}
	feb.BankID, feb.AccountID = fixture.Checking.BankID, fixture.Checking.AccountID
	feb.Statement = "Date,Merchant,Amount,Reference\n2024-02-29,Returned goods,15.03,LEAP\n"
	feb.Allocations = map[string][]planning.PostingAllocation{"LEAP": {{Category: "groceries", Amount: planning.USDFromCents(1503)}}}
	if _, err = h.ImportBankStatement(ctx, feb); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"owned-transfer-checking.json", "owned-transfer-savings.json"} {
		b, err = os.ReadFile("../../examples/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var req planning.BankStatementRequest
		if err = json.Unmarshal(b, &req); err != nil {
			t.Fatal(err)
		}
		if req.Destination == "checking" {
			req.Destination = "transfer-checking"
		} else {
			for key, selection := range req.Transfers {
				selection.Counterparty = "transfer-checking"
				req.Transfers[key] = selection
			}
		}
		if _, err = h.ImportBankStatement(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	write.Month = "2024-02"
	limit = planning.USDFromCents(0)
	r, err = h.SaveCategorySpendingTarget(ctx, write)
	if err != nil {
		t.Fatal(err)
	}
	variance, ok = r.Variance.Value()
	if r.NetPosted.Cents() != -1503 || !ok || variance.Cents() != 1503 {
		t.Fatal(r)
	}
}

func TestMonthlyTargetOutsideCashHorizon(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err = h.SetOpeningCash(ctx, "2012-02-29", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	amount := planning.USDFromCents(25001)
	q := planning.SaveCategorySpendingTargetRequest{Month: "2022-02", Category: "groceries", Target: &amount}
	covered, err := h.SaveCategorySpendingTarget(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := covered.FundedAtMonthEnd.Value(); !ok {
		t.Fatal("last covered day treated as unknown", covered)
	}
	q.Month = "2022-03"
	later, err := h.SaveCategorySpendingTarget(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := later.FundedAtMonthEnd.Value(); ok {
		t.Fatal("outside coverage", later)
	}
	if v, ok := later.Variance.Value(); !ok || v.Cents() != 25001 {
		t.Fatal(later)
	}
}
