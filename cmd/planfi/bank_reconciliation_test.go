package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func bankFixture[T any](t *testing.T, name string) T {
	t.Helper()
	raw, err := os.ReadFile("../../examples/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var q T
	if err = json.Unmarshal(raw, &q); err != nil {
		t.Fatal(err)
	}
	return q
}
func TestBankReconciliationReceiptAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			var target string
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				target = filepath.Join(t.TempDir(), "house.sqlite")
				h, err = planning.Open(ctx, target)
			case "postgres":
				target = disposablePostgres(t)
				h, err = planning.Open(ctx, target)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { h.Close() }()
			first := bankFixture[planning.BankStatementRequest](t, "bank-reconciliation-statement")
			add := bankFixture[planning.BankStatementRequest](t, "bank-reconciliation-deposit")
			q := bankFixture[planning.BankReconciliationRequest](t, "bank-reconciliation")
			mustImport := func(b planning.BankStatementRequest) {
				t.Helper()
				if _, err := h.ImportBankStatement(ctx, b); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatal(err)
			}
			created, err := h.CreateScenario(ctx, "linked", testPlan())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "linked", Month: "2024-01", Action: planning.LinkBudgetCash, Revision: created.Revision}); err != nil {
				t.Fatal(err)
			}
			cash := func(want int64) {
				t.Helper()
				rows, err := h.Forecast(ctx, "linked", 1)
				if err != nil || rows[0].Cash.Cents() != want {
					t.Fatal(want, rows, err)
				}
			}
			mustImport(first)
			cash(112450)
			empty := q
			empty.Opening = nil
			r, err := h.PreviewBankReconciliation(ctx, empty)
			if err != nil || r.Status != "missing-opening" {
				t.Fatal(r, err)
			}
			r, err = h.PreviewBankReconciliation(ctx, q)
			if err != nil || r.Status != "difference" || len(r.Selected) != 2 || r.Selected[0].FITID != "JUN-01" || r.Selected[1].FITID != "JUN-02" {
				t.Fatal(r, err)
			}
			check := func(b planning.Balance, c int64) {
				t.Helper()
				if u, ok := b.Value(); !ok || u.Cents() != c {
					t.Fatal(u, ok, c)
				}
			}
			check(r.Calculated, 112450)
			check(r.BankClose, 113450)
			check(r.Difference, 1000)
			if _, err = h.FinishBankReconciliation(ctx, q); err == nil {
				t.Fatal("finished with a difference")
			}
			cash(112450)
			mustImport(add)
			mustImport(add)
			cash(113450)
			receipt, err := h.FinishBankReconciliation(ctx, q)
			if err != nil || receipt.Status != "reconciled" || len(receipt.Selected) != 3 {
				t.Fatal(receipt, err)
			}
			check(receipt.Difference, 0)
			cash(113450)
			if target != "" {
				h.Close()
				h, err = planning.Open(ctx, target)
				if err != nil {
					t.Fatal(err)
				}
			}
			history, err := h.BankReconciliations(ctx, "checking")
			if err != nil || len(history) != 1 || !reflect.DeepEqual(history[0], receipt) {
				t.Fatal(history, err)
			}
			retry, err := h.FinishBankReconciliation(ctx, q)
			if err != nil || !reflect.DeepEqual(retry, receipt) {
				t.Fatal(retry, err)
			}
			q.BankClose = new(planning.USDFromCents(113451))
			if _, err = h.FinishBankReconciliation(ctx, q); err == nil {
				t.Fatal("replaced completed close")
			}
		})
	}
}
func TestBankReconciliationOutstandingAndBoundaries(t *testing.T) {
	ctx := t.Context()
	h, _ := planning.WithStore(memory.New())
	defer h.Close()
	first := bankFixture[planning.BankStatementRequest](t, "bank-reconciliation-statement")
	first.Statement = strings.Replace(first.Statement, "<BALAMT>1134.50", "<BALAMT>1200.00", 1)
	if _, err := h.ImportBankStatement(ctx, first); err != nil {
		t.Fatal(err)
	}
	other := first
	other.Destination = "savings"
	other.AccountID = "OTHER"
	other.Statement = strings.Replace(other.Statement, first.AccountID, "OTHER", 1)
	if _, err := h.ImportBankStatement(ctx, other); err != nil {
		t.Fatal(err)
	}
	// A scheduled household bill is absent from the posted bank register.
	if _, err := h.SaveEntry(ctx, planning.Entry{ID: "pending", Kind: planning.Expense, Name: "Future bill", StartDate: "2024-01-08", Amount: planning.USDFromCents(10000), Frequency: planning.Once}, ""); err != nil {
		t.Fatal(err)
	}
	q := bankFixture[planning.BankReconciliationRequest](t, "bank-reconciliation")
	ids := []string{"JUN-01"}
	q.ClearedFITIDs = &ids
	r, err := h.FinishBankReconciliation(ctx, q)
	if err != nil || len(r.Selected) != 1 || len(r.Outstanding) != 1 || r.Outstanding[0].Amount.Cents() != -7550 {
		t.Fatal(r, err)
	}
	next := planning.BankReconciliationRequest{Destination: "checking", Date: "2024-02-29", BankClose: new(planning.USDFromCents(112450))}
	r, err = h.FinishBankReconciliation(ctx, next)
	if err != nil || r.Opening.Amount.Cents() != 120000 || len(r.Selected) != 1 || r.Selected[0].FITID != "JUN-02" {
		t.Fatal(r, err)
	}
	hist, err := h.BankReconciliations(ctx, "savings")
	if err != nil || len(hist) != 0 {
		t.Fatal(hist, err)
	}
	for _, bad := range []planning.BankReconciliationRequest{{Destination: "typo", Date: "2024-02-28"}, {Destination: "checking", Date: "2024-01-02"}, {Destination: "checking", Date: "2024-03-31", ClearedFITIDs: &ids}, {Destination: "checking", Date: "2024-02-30"}} {
		if _, err := h.PreviewBankReconciliation(ctx, bad); err == nil {
			t.Fatal(bad)
		}
	}
}
