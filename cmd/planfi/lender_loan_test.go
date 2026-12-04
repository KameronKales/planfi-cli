package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestLenderLoanLifecycle(t *testing.T) {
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
			money := planning.USDFromCents
			loan := planning.LenderLoan{ID: "auto", Date: "2024-01-01", Principal: money(100000)}
			opened, err := h.SaveLenderLoan(ctx, loan)
			if err != nil || opened.Revision == "" {
				t.Fatal(opened, err)
			}
			replay, err := h.SaveLenderLoan(ctx, loan)
			if err != nil || replay != opened {
				t.Fatal(replay, err)
			}
			register := func(date string) planning.LoanRegisterReport {
				t.Helper()
				r, err := h.LoanRegister(ctx, planning.LoanRegisterRequest{LoanID: "auto", Date: date})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			if _, ok := register("2024-01-01").NetAssets.Value(); ok {
				t.Fatal("unknown cash gave known net assets")
			}
			if _, err := h.SetOpeningCash(ctx, "2024-01-01", money(200000), ""); err != nil {
				t.Fatal(err)
			}
			first := readMerchantExample[planning.BankStatementRequest](t, "merchant-first")
			first.Statement = strings.Replace(first.Statement, "<TRNTYPE>DEBIT</TRNTYPE>", "<TRNTYPE>PAYMENT</TRNTYPE>", 1)
			first.Statement = strings.Replace(first.Statement, "-32.00", "-110.00", 1)
			first.Allocations["MARKET01"] = []planning.PostingAllocation{{Category: "old-interest", Amount: money(1000)}, {Category: "old-principal", Amount: money(10000)}}
			if _, err = h.ImportBankStatement(ctx, first); err != nil {
				t.Fatal(err)
			}
			spending := func() planning.CategorySpendingReport {
				t.Helper()
				r, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			old := spending().Postings[0]
			q := planning.RecordLoanPaymentRequest{LoanID: "auto", Destination: "checking", FITID: "MARKET01", Revision: old.Revision, Principal: money(10000), Interest: money(1000)}
			bad := q
			bad.FITID = "absent"
			if _, err = h.RecordLoanPayment(ctx, bad); !errors.Is(err, household.ErrNotFound) {
				t.Fatal(err)
			}
			bad = q
			bad.Interest = money(999)
			if _, err = h.RecordLoanPayment(ctx, bad); err == nil || spending().Net.Cents() != 11000 {
				t.Fatal(err)
			}
			reviewed, err := h.RecordLoanPayment(ctx, q)
			if err != nil || reviewed.Kind != "loan-payment" || len(reviewed.Allocations) != 2 || reviewed.Amount.Cents() != -11000 {
				t.Fatal(reviewed, err)
			}
			again, err := h.RecordLoanPayment(ctx, q)
			if err != nil || again.Revision != reviewed.Revision {
				t.Fatal(again, err)
			}
			if r, err := h.ImportBankStatement(ctx, first); err != nil || r.Rows[0].Status != "duplicate" {
				t.Fatal(r, err)
			}
			if r := spending(); r.Net.Cents() != 1000 || len(r.Categories) != 1 || r.Categories[0].Category != "interest" {
				t.Fatal(r)
			}
			check := func(date string, cash, debt, interest int64) {
				t.Helper()
				r := register(date)
				c, ok := r.HouseholdCash.Value()
				net, known := r.NetAssets.Value()
				if !ok || !known || c.Cents() != cash || net.Cents() != cash-debt || r.RemainingDebt.Cents() != debt || r.InterestExpense.Cents() != interest {
					t.Fatal(r)
				}
			}
			check("2024-01-07", 200000, 100000, 0)
			check("2024-01-31", 189000, 90000, 1000)
			plan := readMerchantExample[planning.Plan](t, "plan")
			plan.Debts = []planning.Debt{{Name: "auto", Balance: money(100000), MinPayment: money(1000)}}
			created, err := h.CreateScenario(ctx, "lender", plan)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "lender", Revision: created.Revision, Action: planning.LinkBudgetCash, Month: "2024-01"}); err != nil {
				t.Fatal(err)
			}
			query := planning.InventoryForecastRequest{Scenario: "lender", Months: 1, LoanLiabilities: []planning.LoanRegisterRequest{{LoanID: "auto", Date: "2024-01-31"}}}
			forecast, err := h.ForecastWithAccounts(ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			if len(forecast.Sources) != 1 || forecast.Rows[0].Cash.Cents() != 189000 || forecast.Rows[0].DebtBalance.Cents() != 90000 {
				t.Fatal(forecast)
			}
			fractional := q
			fractional.Principal = money(10037)
			fractional.Interest = money(963)
			fractional.Revision = reviewed.Revision
			revisedPayment, err := h.RecordLoanPayment(ctx, fractional)
			if err != nil {
				t.Fatal(err)
			}
			query.ExpectedSourceVersion = &forecast.SourceVersion
			if _, err = h.ForecastWithAccountsReceipt(ctx, query); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal(err)
			}
			query.ExpectedSourceVersion = nil
			forecast, err = h.ForecastWithAccounts(ctx, query)
			if err != nil || forecast.Rows[0].DebtBalance.Cents() != 89963 {
				t.Fatal(forecast, err)
			}
			query.LoanLiabilities = append(query.LoanLiabilities, query.LoanLiabilities[0])
			if _, err = h.ForecastWithAccounts(ctx, query); err == nil {
				t.Fatal("duplicate debt selection")
			}
			q.Revision = revisedPayment.Revision
			if _, err = h.RecordLoanPayment(ctx, q); err != nil {
				t.Fatal(err)
			}
			correct := func(id, target, action string, amount int) planning.BankStatementRequest {
				c := first
				c.Allocations = nil
				tags := fmt.Sprintf("<FITID>%s</FITID><CORRECTFITID>%s</CORRECTFITID><CORRECTACTION>%s</CORRECTACTION>", id, target, action)
				c.Statement = strings.Replace(strings.Replace(c.Statement, "<FITID>MARKET01</FITID>", tags, 1), "-110.00", fmt.Sprintf("%d.00", -amount), 1)
				return c
			}
			replace := correct("REPL", "MARKET01", "REPLACE", 160)
			if r, err := h.PreviewBankStatement(ctx, replace); err != nil || r.Ready {
				t.Fatal(r, err)
			}
			replace.LoanCorrections = map[string]planning.LoanPaymentSplit{"REPL": {LoanID: "auto", Principal: money(15000), Interest: money(1000)}}
			preview, err := h.PreviewBankStatement(ctx, replace)
			if err != nil || preview.Ready || preview.Rows[0].Correction == nil {
				t.Fatal(preview, err)
			}
			replace.ConfirmCorrections = map[string]string{"REPL": preview.Rows[0].Correction.ConfirmationToken}
			replace.LoanCorrections["REPL"] = planning.LoanPaymentSplit{LoanID: "auto", Principal: money(14900), Interest: money(1100)}
			if _, err = h.ImportBankStatement(ctx, replace); err == nil {
				t.Fatal("old token accepted")
			}
			check("2024-01-31", 189000, 90000, 1000)
			replace.LoanCorrections["REPL"] = planning.LoanPaymentSplit{LoanID: "auto", Principal: money(15000), Interest: money(1000)}
			if _, err = h.ImportBankStatement(ctx, replace); err != nil {
				t.Fatal(err)
			}
			check("2024-01-31", 184000, 85000, 1000)
			if r := register("2024-01-31"); len(r.Payments) != 1 || r.Payments[0].FITID != "MARKET01" || r.Payments[0].CurrentFITID != "REPL" {
				t.Fatal(r)
			}
			if r, err := h.ImportBankStatement(ctx, replace); err != nil || r.Rows[0].Status != "duplicate" {
				t.Fatal(r, err)
			}
			// A reviewed correction that would overpay the loan rolls back cash and principal.
			over := correct("OVER", "REPL", "REPLACE", 1010)
			over.LoanCorrections = map[string]planning.LoanPaymentSplit{"OVER": {LoanID: "auto", Principal: money(101000)}}
			preview, err = h.PreviewBankStatement(ctx, over)
			if err != nil {
				t.Fatal(err)
			}
			over.ConfirmCorrections = map[string]string{"OVER": preview.Rows[0].Correction.ConfirmationToken}
			if _, err = h.ImportBankStatement(ctx, over); err == nil {
				t.Fatal("overpayment accepted")
			}
			check("2024-01-31", 184000, 85000, 1000)
			revised := opened
			revised.Principal = money(1)
			if _, err = h.SaveLenderLoan(ctx, revised); err == nil {
				t.Fatal("invalid opening applied")
			}
			del := correct("VOID", "REPL", "DELETE", 0)
			preview, err = h.PreviewBankStatement(ctx, del)
			if err != nil {
				t.Fatal(err)
			}
			del.ConfirmCorrections = map[string]string{"VOID": preview.Rows[0].Correction.ConfirmationToken}
			if _, err = h.ImportBankStatement(ctx, del); err != nil {
				t.Fatal(err)
			}
			check("2024-01-31", 200000, 100000, 0)
			if r := register("2024-01-31"); len(r.Payments) != 0 {
				t.Fatal(r)
			}
			history, err := h.BankCorrectionHistory(ctx, planning.BankCorrectionHistoryRequest{Destination: "checking", FITID: "VOID"})
			if err != nil || len(history) != 2 || history[0].AfterLoanPayment.Principal.Cents() != 15000 || history[1].BeforeLoanPayment.Principal.Cents() != 15000 || history[1].AfterLoanPayment != nil {
				t.Fatal(history, err)
			}
		})
	}
}
