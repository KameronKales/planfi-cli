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

func bankTransferFixture(t *testing.T, side string) planning.BankStatementRequest {
	t.Helper()
	data, err := os.ReadFile("../../examples/owned-transfer-" + side + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var q planning.BankStatementRequest
	if err = json.Unmarshal(data, &q); err != nil {
		t.Fatal(err)
	}
	return q
}

func TestOwnedTransferCashAcrossStores(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres", "memory"} {
		for _, first := range []string{"checking", "savings"} {
			t.Run(backend+"/"+first, func(t *testing.T) {
				ctx := t.Context()
				var h *planning.Household
				var err error
				switch backend {
				case "sqlite":
					h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "house.sqlite"))
				case "postgres":
					h, err = planning.Open(ctx, disposablePostgres(t))
				case "memory":
					h, err = planning.WithStore(memory.New())
				}
				if err != nil {
					t.Fatal(err)
				}
				defer h.Close()
				if _, err = h.SetOpeningCash(ctx, "2024-02-01", planning.USDFromCents(125000), ""); err != nil {
					t.Fatal(err)
				}
				created, err := h.CreateScenario(ctx, "plan", testPlan())
				if err != nil {
					t.Fatal(err)
				}
				if _, err = h.UseBudgetCash(ctx, planning.BudgetCashRequest{Action: planning.LinkBudgetCash, Scenario: "plan", Month: "2024-02", Revision: created.Revision}); err != nil {
					t.Fatal(err)
				}
				check := func() {
					t.Helper()
					month, err := h.MonthlyBudget(ctx, "2024-02")
					if err != nil {
						t.Fatal(err)
					}
					if closing, ok := month.Closing.Value(); !ok || closing.Cents() != 125000 || month.Income.Cents() != 0 || month.Expenses.Cents() != 0 || month.Transfers.Cents() != 0 {
						t.Fatal(month)
					}
					rows, err := h.Forecast(ctx, "plan", 1)
					if err != nil || rows[0].Cash.Cents() != 125000 {
						t.Fatal(rows, err)
					}
				}
				other := "savings"
				if first == other {
					other = "checking"
				}
				for i, side := range []string{first, other} {
					q := bankTransferFixture(t, side)
					preview, err := h.PreviewBankStatement(ctx, q)
					if err != nil || !preview.Ready {
						t.Fatal(preview, err)
					}
					want := []string{"transfer-pending", "transfer-paired"}[i]
					if preview.Rows[0].Status != want {
						t.Fatal(preview)
					}
					result, err := h.ImportBankStatement(ctx, q)
					if err != nil || !reflect.DeepEqual(result, preview) {
						t.Fatal(result, err)
					}
					check()
					repeat, err := h.ImportBankStatement(ctx, q)
					if err != nil || repeat.Rows[0].Status != "duplicate" {
						t.Fatal(repeat, err)
					}
					transfers, err := h.BankTransfers(ctx)
					if err != nil || len(transfers) != 1 {
						t.Fatal(transfers, err)
					}
					tr := transfers[0]
					if tr.From != "checking" || tr.To != "savings" || tr.Status != strings.TrimPrefix(want, "transfer-") {
						t.Fatal(tr)
					}
					if i == 0 && (side == "checking" && tr.Credit != nil || side == "savings" && tr.Debit != nil) {
						t.Fatal(tr)
					}
					if i == 1 && (tr.Debit.Change.Cents() != -30000 || tr.Credit.Change.Cents() != 30000 || tr.Debit.StatementClose.Amount.Cents() != 70000 || tr.Credit.StatementClose.Amount.Cents() != 55000) {
						t.Fatal(tr)
					}
				}
				cal, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{Month: "2024-02"})
				if err != nil {
					t.Fatal(err)
				}
				for _, day := range []int{5, 7} {
					d := cal.Days[day]
					want := int64(-30000)
					if day == 7 {
						want = 30000
					}
					if len(d.Postings) != 1 || d.Postings[0].Kind != "owned-transfer" || d.Postings[0].Amount.Cents() != want || d.NetChange.Cents() != 0 {
						t.Fatal(d)
					}
				}
			})
		}
	}
}

func TestOwnedTransferResolutionAndRollback(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	checking := bankTransferFixture(t, "checking")
	savings := bankTransferFixture(t, "savings")
	reject := func(q planning.BankStatementRequest) {
		t.Helper()
		report, err := h.PreviewBankStatement(ctx, q)
		if err != nil || report.Ready || report.Rows[len(report.Rows)-1].Reason == "" {
			t.Fatal(report, err)
		}
		if _, err = h.ImportBankStatement(ctx, q); err == nil {
			t.Fatal("unresolved transfer committed")
		}
	}
	for _, selection := range []planning.BankTransferSelection{{ID: "padded ", Counterparty: "savings"}, {ID: "x", Counterparty: "checking "}, {ID: "x", Counterparty: "Checking"}} {
		bad := checking
		bad.Transfers = map[string]planning.BankTransferSelection{"CHK-17": selection}
		reject(bad)
	}
	unmapped := checking
	unmapped.Transfers = nil
	reject(unmapped)
	collision := checking
	collision.Matches = map[string]string{"CHK-17": "separate"}
	reject(collision)
	// An explicitly confirmed transfer can arrive labeled as an ordinary
	// signed debit or credit by the bank.
	checking.Statement = strings.Replace(checking.Statement, "<TRNTYPE>XFER", "<TRNTYPE>DEBIT", 1)
	if _, err = h.ImportBankStatement(ctx, checking); err != nil {
		t.Fatal(err)
	}
	savings.Statement = strings.Replace(savings.Statement, "<TRNTYPE>XFER", "<TRNTYPE>CREDIT", 1)
	wrong := savings
	wrong.Transfers = map[string]planning.BankTransferSelection{"SVG-33": {ID: "february-savings", Counterparty: "another-account"}}
	reject(wrong)
	wrong = savings
	wrong.Statement = strings.Replace(wrong.Statement, "<TRNAMT>300.00", "<TRNAMT>300.01", 1)
	ordinary := "<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20240208<TRNAMT>1.23<FITID>ADDITIONAL<NAME>Bonus</STMTTRN>"
	wrong.Statement = strings.Replace(wrong.Statement, "<STMTTRN>", ordinary+"<STMTTRN>", 1)
	reject(wrong)
	month, err := h.MonthlyBudget(ctx, "2024-02")
	if err != nil || month.Income.Cents() != 0 {
		t.Fatal(month, err)
	}
	tr, err := h.BankTransfers(ctx)
	if err != nil || len(tr) != 1 || tr[0].Credit != nil {
		t.Fatal(tr, err)
	}
	overlap := savings
	overlap.Statement = strings.Replace(savings.Statement, "<STMTTRN>", ordinary+"<STMTTRN>", 1)
	got, err := h.ImportBankStatement(ctx, overlap)
	if err != nil || got.Rows[0].Status != "new" || got.Rows[1].Status != "transfer-paired" {
		t.Fatal(got, err)
	}
	got, err = h.ImportBankStatement(ctx, savings)
	if err != nil || got.Rows[0].Status != "duplicate" {
		t.Fatal(got, err)
	}
	wrong = savings
	wrong.Statement = strings.ReplaceAll(savings.Statement, "SVG-33", "SECOND")
	wrong.Transfers = map[string]planning.BankTransferSelection{"SECOND": {ID: "february-savings", Counterparty: "checking"}}
	reject(wrong)
	wrong = savings
	wrong.Transfers = map[string]planning.BankTransferSelection{"SVG-33": {ID: "other-id", Counterparty: "checking"}}
	reject(wrong)
	month, err = h.MonthlyBudget(ctx, "2024-02")
	if err != nil || month.Income.Cents() != 123 || month.Expenses.Cents() != 0 {
		t.Fatal(month, err)
	}
}

func TestPendingTransferNeedsOrdinaryCashDecision(t *testing.T) {
	ctx := t.Context()
	for _, separate := range []bool{false, true} {
		h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "house.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		for i, id := range []string{"first", "second"} {
			q := bankTransferFixture(t, "checking")
			fit := []string{"A", "B"}[i]
			q.Statement = strings.ReplaceAll(q.Statement, "CHK-17", fit)
			q.Transfers = map[string]planning.BankTransferSelection{fit: {ID: id, Counterparty: "savings"}}
			if _, err = h.ImportBankStatement(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		in := bankTransferFixture(t, "savings")
		in.Statement = strings.Replace(in.Statement, "<TRNTYPE>XFER", "<TRNTYPE>CREDIT", 1)
		in.Transfers = nil
		preview, err := h.PreviewBankStatement(ctx, in)
		if err != nil || preview.Ready || !reflect.DeepEqual(preview.Rows[0].TransferCandidates, []string{"first", "second"}) {
			t.Fatal(preview, err)
		}
		if _, err = h.ImportBankStatement(ctx, in); err == nil {
			t.Fatal("possible transfer counted as income")
		}
		if separate {
			in.Matches = map[string]string{"SVG-33": "separate"}
		} else {
			in.Transfers = map[string]planning.BankTransferSelection{"SVG-33": {ID: "second", Counterparty: "checking"}}
		}
		if _, err = h.ImportBankStatement(ctx, in); err != nil {
			t.Fatal(err)
		}
		month, err := h.MonthlyBudget(ctx, "2024-02")
		if err != nil || separate && month.Income.Cents() != 30000 || !separate && month.Income.Cents() != 0 {
			t.Fatal(month, err)
		}
		h.Close()
	}
}
func TestReclassifyEarlierOrdinaryBankPostingAsTransfer(t *testing.T) {
	ctx := t.Context()
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "house.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := bankTransferFixture(t, "savings")
	q.Statement = strings.Replace(q.Statement, "<TRNTYPE>XFER", "<TRNTYPE>CREDIT", 1)
	election := q.Transfers
	q.Transfers = nil
	if _, err = h.ImportBankStatement(ctx, q); err != nil {
		t.Fatal(err)
	}
	m, err := h.MonthlyBudget(ctx, "2024-02")
	if err != nil || m.Income.Cents() != 30000 {
		t.Fatal(m, err)
	}
	if _, err = h.ImportBankStatement(ctx, bankTransferFixture(t, "checking")); err != nil {
		t.Fatal(err)
	}
	q.Transfers = election
	preview, err := h.PreviewBankStatement(ctx, q)
	if err != nil || !preview.Ready || !preview.Rows[0].Reclassified || preview.Rows[0].Status != "transfer-paired" {
		t.Fatal(preview, err)
	}
	imported, err := h.ImportBankStatement(ctx, q)
	if err != nil || !reflect.DeepEqual(preview, imported) {
		t.Fatal(imported, err)
	}
	imported, err = h.ImportBankStatement(ctx, q)
	if err != nil || imported.Rows[0].Reclassified || imported.Rows[0].Status != "duplicate" {
		t.Fatal(imported, err)
	}
	m, err = h.MonthlyBudget(ctx, "2024-02")
	if err != nil || m.Income.Cents() != 0 || m.Expenses.Cents() != 0 {
		t.Fatal(m, err)
	}
}

func TestConcurrentTransferLegImport(t *testing.T) {
	ctx := t.Context()
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "house.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	checking, savings := bankTransferFixture(t, "checking"), bankTransferFixture(t, "savings")
	if _, err = h.ImportBankStatement(ctx, checking); err != nil {
		t.Fatal(err)
	}
	type observation struct {
		status string
		err    error
	}
	start := make(chan struct{})
	done := make(chan observation, 2)
	for range 2 {
		go func() {
			<-start
			result, err := h.ImportBankStatement(ctx, savings)
			if err != nil {
				done <- observation{err: err}
				return
			}
			done <- observation{status: result.Rows[0].Status}
		}()
	}
	close(start)
	first, second := <-done, <-done
	if first.err != nil || second.err != nil || !(first.status == "transfer-paired" && second.status == "duplicate" || first.status == "duplicate" && second.status == "transfer-paired") {
		t.Fatal(first, second)
	}
	transfers, err := h.BankTransfers(ctx)
	if err != nil || len(transfers) != 1 || transfers[0].Credit.Change.Cents() != 30000 {
		t.Fatal(transfers, err)
	}
}
