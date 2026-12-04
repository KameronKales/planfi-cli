package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestBankCorrectionAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "house.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			original := bankFixture[planning.BankStatementRequest](t, "bank-statement")
			replace := bankFixture[planning.BankStatementRequest](t, "bank-correction-replace")
			del := bankFixture[planning.BankStatementRequest](t, "bank-correction-delete")
			closeReq := bankFixture[planning.BankReconciliationRequest](t, "bank-reconciliation")
			mustImport := func(q planning.BankStatementRequest) {
				t.Helper()
				if _, err := h.ImportBankStatement(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			mustReject := func(q planning.BankStatementRequest) {
				t.Helper()
				if _, err := h.ImportBankStatement(ctx, q); err == nil {
					t.Fatal("unexpected accepted correction")
				}
			}
			preview := func(q planning.BankStatementRequest) planning.BankStatementRow {
				t.Helper()
				r, err := h.PreviewBankStatement(ctx, q)
				if err != nil || len(r.Rows) == 0 {
					t.Fatal(r, err)
				}
				return r.Rows[0]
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
			mustImport(original)
			old, err := h.FinishBankReconciliation(ctx, closeReq)
			if err != nil {
				t.Fatal(err)
			}
			cash(112450)
			saved, err := h.ForecastWithReceipt(ctx, "linked", 1)
			if err != nil {
				t.Fatal(err)
			}
			row := preview(replace)
			if row.Status != "needs-confirmation" || row.Correction == nil {
				t.Fatal(row)
			}
			e := row.Correction
			if e.ID != "JUN-R1" || e.OriginalFITID != "JUN-02" || e.Before.Amount.Cents() != -7550 || e.After == nil || e.After.Amount.Cents() != -7050 || e.CashChange.Cents() != 500 {
				t.Fatal(e)
			}
			mustReject(replace)
			bad := replace
			bad.ConfirmCorrections = map[string]string{"JUN-R1": "stale"}
			mustReject(bad)
			cross := replace
			cross.AccountID = "ALT-1002"
			cross.Destination = "savings"
			cross.Statement = strings.ReplaceAll(cross.Statement, original.AccountID, cross.AccountID)
			mustReject(cross)
			unknown := replace
			unknown.Statement = strings.Replace(unknown.Statement, "<CORRECTFITID>JUN-02", "<CORRECTFITID>unknown", 1)
			mustReject(unknown)
			replace.ConfirmCorrections = map[string]string{"JUN-R1": e.ConfirmationToken}
			mixed := replace
			start := strings.Index(mixed.Statement, "<STMTTRN>")
			end := strings.Index(mixed.Statement, "</STMTTRN>") + len("</STMTTRN>")
			second := strings.Replace(mixed.Statement[start:end], "JUN-R1", "JUN-R2", 1)
			mixed.Statement = strings.Replace(mixed.Statement, "</BANKTRANLIST>", second+"</BANKTRANLIST>", 1)
			mustReject(mixed)
			cash(112450)
			mustImport(replace)
			cash(112950)
			replay, err := planning.ReplayForecast(ctx, saved)
			if err != nil || len(replay) == 0 || !reflect.DeepEqual(replay, saved.Rows) || replay[0].Cash.Cents() != 112450 {
				t.Fatal(replay, err)
			}
			if preview(replace).Status != "duplicate" {
				t.Fatal("duplicate replacement")
			}
			mustImport(replace)
			mustImport(original)
			cash(112950)
			stale := replace
			stale.Statement = strings.Replace(stale.Statement, "JUN-R1", "JUN-R9", 1)
			stale.ConfirmCorrections = nil
			mustReject(stale)
			history, err := h.BankReconciliations(ctx, "checking")
			if err != nil || len(history) != 1 || !reflect.DeepEqual(old, history[0]) {
				t.Fatal(history, err)
			}
			changed, err := h.PreviewBankReconciliation(ctx, closeReq)
			if err != nil || changed.Status != "changed-after-reconciliation" || changed.CurrentCalculated == nil || changed.CurrentCalculated.Cents() != 112950 || changed.CurrentDifference.Cents() != -500 {
				t.Fatal(changed, err)
			}
			feb := planning.USDFromCents(112950)
			next := planning.BankReconciliationRequest{Destination: "checking", Date: "2024-02-29", BankClose: &feb}
			receipt, err := h.FinishBankReconciliation(ctx, next)
			if err != nil || len(receipt.Selected) != 1 || receipt.Selected[0].Amount.Cents() != 500 || receipt.Selected[0].OriginalFITID != "JUN-02" {
				t.Fatal(receipt, err)
			}
			if unchanged, err := h.PreviewBankReconciliation(ctx, next); err != nil || unchanged.Status != "reconciled" {
				t.Fatal(unchanged, err)
			}
			d := preview(del)
			if d.Status != "needs-confirmation" || d.Correction.OriginalFITID != "JUN-02" || d.Correction.TargetFITID != "JUN-R1" || d.Correction.After != nil || d.Correction.CashChange.Cents() != 7050 {
				t.Fatal(d)
			}
			mustReject(del)
			del.ConfirmCorrections = map[string]string{"JUN-D1": d.Correction.ConfirmationToken}
			mustImport(del)
			mustImport(del)
			mustImport(original)
			cash(120000)
			for _, id := range []string{"JUN-02", "JUN-R1", "JUN-D1"} {
				chain, err := h.BankCorrectionHistory(ctx, planning.BankCorrectionHistoryRequest{Destination: "checking", FITID: id})
				if err != nil || len(chain) != 2 || chain[0].ID != "JUN-R1" || chain[1].ID != "JUN-D1" || chain[0].ConfirmationToken != "" {
					t.Fatal(chain, err)
				}
			}
			mar := planning.USDFromCents(120000)
			next.Date = "2024-03-31"
			next.BankClose = &mar
			last, err := h.FinishBankReconciliation(ctx, next)
			if err != nil || len(last.Selected) != 1 || last.Selected[0].Amount.Cents() != 7050 {
				t.Fatal(last, err)
			}
		})
	}
}

func TestBankCorrectionCLI(t *testing.T) {
	c := isolatedCLI(t)
	run := func(op string, q any) string {
		t.Helper()
		raw, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		return c.must(string(raw), "--json", "ops", op)
	}
	original := bankFixture[planning.BankStatementRequest](t, "bank-statement")
	replace := bankFixture[planning.BankStatementRequest](t, "bank-correction-replace")
	q := bankFixture[planning.BankReconciliationRequest](t, "bank-reconciliation")
	run("import-bank-statement", original)
	run("finish-bank-reconciliation", q)
	var wire struct {
		Result planning.BankStatementResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(run("preview-bank-statement", replace)), &wire); err != nil || wire.Result.Ready || len(wire.Result.Rows) != 1 || wire.Result.Rows[0].Correction == nil {
		t.Fatal(wire, err)
	}
	replace.ConfirmCorrections = map[string]string{"JUN-R1": wire.Result.Rows[0].Correction.ConfirmationToken}
	run("import-bank-statement", replace)
	var review struct {
		Result planning.BankReconciliation `json:"result"`
	}
	if err := json.Unmarshal([]byte(run("preview-bank-reconciliation", q)), &review); err != nil || review.Result.Status != "changed-after-reconciliation" || review.Result.CurrentCalculated == nil || review.Result.CurrentCalculated.Cents() != 112950 {
		t.Fatal(review, err)
	}
}

func TestBankCorrectionCategories(t *testing.T) {
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()
	original := bankFixture[planning.BankStatementRequest](t, "bank-statement")
	parts := func(food, household int64) []planning.PostingAllocation {
		return []planning.PostingAllocation{{Category: "food", Amount: planning.USDFromCents(food)}, {Category: "household", Amount: planning.USDFromCents(household)}}
	}
	original.Allocations = map[string][]planning.PostingAllocation{"JUN-02": parts(5000, 2550)}
	if _, err = h.ImportBankStatement(ctx, original); err != nil {
		t.Fatal(err)
	}
	replace := bankFixture[planning.BankStatementRequest](t, "bank-correction-replace")
	r, err := h.PreviewBankStatement(ctx, replace)
	if err != nil || r.Ready || r.Rows[0].Status != "conflict" {
		t.Fatal(r, err)
	}
	replace.Allocations = map[string][]planning.PostingAllocation{"JUN-R1": parts(5000, 2050)}
	r, err = h.PreviewBankStatement(ctx, replace)
	if err != nil || r.Rows[0].Status != "needs-confirmation" {
		t.Fatal(r, err)
	}
	evidence := r.Rows[0].Correction
	if len(evidence.BeforeAllocations) != 2 || len(evidence.AfterAllocations) != 2 || evidence.BeforeAllocations[1].Amount.Cents() != 2550 || evidence.AfterAllocations[1].Amount.Cents() != 2050 {
		t.Fatal(evidence)
	}
	replace.ConfirmCorrections = map[string]string{"JUN-R1": evidence.ConfirmationToken}
	replace.Allocations["JUN-R1"] = parts(4999, 2051)
	if _, err = h.ImportBankStatement(ctx, replace); err == nil {
		t.Fatal("reused confirmation for a different split")
	}
	replace.Allocations["JUN-R1"] = parts(5000, 2050)
	if _, err = h.ImportBankStatement(ctx, replace); err != nil {
		t.Fatal(err)
	}
	report := func(want int64) {
		t.Helper()
		got, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
		if err != nil || got.Purchases.Cents() != want {
			t.Fatal(got, err)
		}
	}
	report(7050)
	if _, err = h.ImportBankStatement(ctx, original); err != nil {
		t.Fatal(err)
	}
	original.Allocations["JUN-02"] = parts(4999, 2551)
	if _, err = h.ImportBankStatement(ctx, original); err == nil {
		t.Fatal("accepted different splits for corrected original FITID")
	}
	plain := replace
	plain.ConfirmCorrections = nil
	plain.Statement = strings.Replace(plain.Statement, "<CORRECTFITID>JUN-02<CORRECTACTION>REPLACE", "", 1)
	if _, err = h.ImportBankStatement(ctx, plain); err != nil {
		t.Fatal(err)
	}
	plain.Transfers = map[string]planning.BankTransferSelection{"JUN-R1": {ID: "other", Counterparty: "savings"}}
	if _, err = h.ImportBankStatement(ctx, plain); err == nil {
		t.Fatal("accepted transfer instructions on replacement replay")
	}
	del := bankFixture[planning.BankStatementRequest](t, "bank-correction-delete")
	r, err = h.PreviewBankStatement(ctx, del)
	if err != nil {
		t.Fatal(err)
	}
	del.ConfirmCorrections = map[string]string{"JUN-D1": r.Rows[0].Correction.ConfirmationToken}
	if _, err = h.ImportBankStatement(ctx, del); err != nil {
		t.Fatal(err)
	}
	report(0)
}
