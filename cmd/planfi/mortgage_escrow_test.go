package main

import (
	"errors"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
	"path/filepath"
	"strings"
	"testing"
)

func TestEscrowChronologyAndCorrections(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			file := filepath.Join(t.TempDir(), "book.sqlite")
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, file)
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { h.Close() }()
			usd := planning.USDFromCents
			cash := usd(200000)
			if _, err = h.SetOpeningCash(ctx, "2024-01-01", cash, ""); err != nil {
				t.Fatal(err)
			}
			opening := usd(37)
			original := planning.LenderLoan{ID: "home", Principal: usd(100000), Date: "2024-01-01", OpeningEscrow: &opening}
			saved, err := h.SaveLenderLoan(ctx, original)
			if err != nil {
				t.Fatal(err)
			}
			zero := usd(0)
			if _, err = h.SaveLenderLoan(ctx, planning.LenderLoan{ID: "other", Principal: usd(50000), Date: "2024-01-01", OpeningEscrow: &zero}); err != nil {
				t.Fatal(err)
			}
			zeroReport, e := h.LoanRegister(ctx, planning.LoanRegisterRequest{LoanID: "other", Date: "2024-01-01"})
			if e != nil || zeroReport.Escrow == nil || zeroReport.Escrow.Balance.Cents() != 0 || zeroReport.Loan.OpeningEscrow == nil {
				t.Fatal(zeroReport, e)
			}
			first := readMerchantExample[planning.BankStatementRequest](t, "merchant-first")
			first.Statement = strings.Replace(first.Statement, "-32.00", "-140.00", 1)
			first.Allocations["MARKET01"] = []planning.PostingAllocation{{Category: "old-split", Amount: usd(14000)}}
			if _, err = h.ImportBankStatement(ctx, first); err != nil {
				t.Fatal(err)
			}
			spending := func(month string) planning.CategorySpendingReport {
				t.Helper()
				r, e := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: month})
				if e != nil {
					t.Fatal(e)
				}
				return r
			}
			old := spending("2024-01").Postings[0]
			deposit := usd(3000)
			payment := planning.RecordLoanPaymentRequest{LoanID: "home", Destination: "checking", FITID: old.FITID, Revision: old.Revision, Principal: usd(10000), Interest: usd(1000), Escrow: &deposit}
			bad := payment
			bad.Interest = usd(990)
			if _, e := h.RecordLoanPayment(ctx, bad); e == nil {
				t.Fatal("unbalanced debit")
			}
			reviewed, err := h.RecordLoanPayment(ctx, payment)
			if err != nil || reviewed.LoanPayment.Escrow.Cents() != 3000 {
				t.Fatal(reviewed, err)
			}
			if r, e := h.ImportBankStatement(ctx, first); e != nil || r.Rows[0].Status != "duplicate" {
				t.Fatal(r, e)
			}
			reg := func(date string) planning.LoanRegisterReport {
				t.Helper()
				r, e := h.LoanRegister(ctx, planning.LoanRegisterRequest{LoanID: "home", Date: date})
				if e != nil {
					t.Fatal(e)
				}
				return r
			}
			if r := reg("2024-01-07"); r.Escrow.Balance.Cents() != 37 || r.RemainingDebt.Cents() != 100000 {
				t.Fatal(r)
			}
			if r := reg("2024-01-31"); r.Escrow.Balance.Cents() != 3037 || r.CashOutlay.Cents() != 14000 || r.InterestExpense.Cents() != 1000 || r.RemainingDebt.Cents() != 90000 {
				t.Fatal(r)
			}
			disburse := planning.EscrowDisbursement{LoanID: "home", ID: "county", Date: "2024-02-15", Category: "property-tax", Amount: usd(2537)}
			denied := disburse
			denied.Date = "2024-01-07"
			if _, e := h.RecordEscrowDisbursement(ctx, denied); e == nil {
				t.Fatal("future contribution spent")
			}
			observation, err := h.RecordEscrowDisbursement(ctx, disburse)
			if err != nil {
				t.Fatal(err)
			}
			if duplicate, e := h.RecordEscrowDisbursement(ctx, disburse); e != nil || duplicate != observation {
				t.Fatal(e)
			}
			disburse.Amount = usd(2500)
			if _, e := h.RecordEscrowDisbursement(ctx, disburse); !errors.Is(e, planning.ErrRevisionConflict) {
				t.Fatal(e)
			}
			if r := spending("2024-02"); r.Net.Cents() != 2537 || len(r.Postings) != 0 || len(r.EscrowDisbursements) != 1 {
				t.Fatal(r)
			}
			if r := reg("2024-02-15"); r.Escrow.Balance.Cents() != 500 || r.RemainingDebt.Cents() != 90000 {
				t.Fatal(r)
			}
			reassigned := payment
			reassigned.LoanID = "other"
			reassigned.Revision = reviewed.Revision
			if _, e := h.RecordLoanPayment(ctx, reassigned); e == nil {
				t.Fatal("removed escrow needed by existing disbursement")
			}
			// A dated correction must not invalidate a later servicer payment.
			correction := first
			correction.Allocations = nil
			correction.Statement = strings.Replace(correction.Statement, "<FITID>MARKET01</FITID>", "<FITID>R1</FITID><CORRECTFITID>MARKET01</CORRECTFITID><CORRECTACTION>REPLACE</CORRECTACTION>", 1)
			low := usd(2400)
			correction.LoanCorrections = map[string]planning.LoanPaymentSplit{"R1": {LoanID: "home", Interest: usd(1000), Principal: usd(10600), Escrow: &low}}
			token := func(q planning.BankStatementRequest) string {
				t.Helper()
				q.ConfirmCorrections = nil
				r, e := h.PreviewBankStatement(ctx, q)
				if e != nil || r.Ready || r.Rows[0].Correction == nil {
					t.Fatal(r, e)
				}
				return r.Rows[0].Correction.ConfirmationToken
			}
			correction.ConfirmCorrections = map[string]string{"R1": token(correction)}
			if _, e := h.ImportBankStatement(ctx, correction); e == nil {
				t.Fatal("correction caused escrow overdraft")
			}
			if r := reg("2024-02-15"); r.Payments[0].Revision != reviewed.Revision || r.Escrow.Balance.Cents() != 500 {
				t.Fatal(r)
			}
			high := usd(3100)
			correction.LoanCorrections["R1"] = planning.LoanPaymentSplit{LoanID: "home", Interest: usd(1000), Principal: usd(9900), Escrow: &high}
			if _, e := h.ImportBankStatement(ctx, correction); e == nil {
				t.Fatal("accepted confirmation for different allocation")
			}
			correction.ConfirmCorrections["R1"] = token(correction)
			if _, e := h.ImportBankStatement(ctx, correction); e != nil {
				t.Fatal(e)
			}
			if r, e := h.ImportBankStatement(ctx, correction); e != nil || r.Rows[0].Status != "duplicate" {
				t.Fatal(r, e)
			}
			if history, e := h.BankCorrectionHistory(ctx, planning.BankCorrectionHistoryRequest{Destination: "checking", FITID: "R1"}); e != nil || history[0].BeforeLoanPayment.Escrow.Cents() != 3000 || history[0].AfterLoanPayment.Escrow.Cents() != 3100 {
				t.Fatal(history, e)
			}
			if backend == "sqlite" {
				if err = h.Close(); err != nil {
					t.Fatal(err)
				}
				h, err = planning.Open(ctx, file)
				if err != nil {
					t.Fatal(err)
				}
			}
			if r := reg("2024-02-15"); r.Escrow.Balance.Cents() != 600 || r.RemainingDebt.Cents() != 90100 {
				t.Fatal(r)
			}
			disburse.Revision = observation.Revision
			if _, e := h.RecordEscrowDisbursement(ctx, disburse); e != nil {
				t.Fatal(e)
			}
			if r := spending("2024-02"); r.Net.Cents() != 2500 {
				t.Fatal(r)
			}
			// Moving the opening observation past an existing deposit fails atomically.
			saved.Date = "2024-02-01"
			if _, e := h.SaveLenderLoan(ctx, saved); e == nil {
				t.Fatal("loan opening moved after a payment")
			}
			if r := reg("2024-02-15"); r.Escrow.Balance.Cents() != 637 {
				t.Fatal(r)
			}
		})
	}
}

func TestRestrictedEscrowWithRetirementAccountSpending(t *testing.T) {
	plan := earlyRothPlan(t)
	usd := planning.USDFromCents
	plan.Cash.InitialValue = usd(219962)
	annual := usd(1297962 * 12)
	plan.DesiredAnnualSpend = &annual
	plan.Debts = []planning.Debt{{Name: "mortgage", Balance: usd(97766)}}
	income := usd(5000000)
	plan.HouseholdRMD.OtherOrdinaryIncome = income
	for _, reserve := range []int64{0, 2595} {
		balance := usd(reserve)
		plan.Debts[0].RestrictedEscrow = &balance
		rows, err := planning.Forecast(t.Context(), plan, 1)
		if err != nil {
			t.Fatal(err)
		}
		if rows[0].NetWorth.Cents() != 1372196+reserve || rows[1].NetWorth.Cents() != 52234+reserve {
			t.Fatalf("reserve %d opening and ending net worth %s, %s", reserve, rows[0].NetWorth, rows[1].NetWorth)
		}
		for _, row := range rows {
			if row.RestrictedEscrow == nil || row.RestrictedEscrow.Cents() != reserve {
				t.Fatalf("missing observed reserve at month %d: %v", row.Month, row.RestrictedEscrow)
			}
		}
		if rows[1].Cash.Cents() != 0 || rows[1].RetirementSpending.CashDraw.Cents() != 219962 || rows[1].RMD.RothAccounts[0].Balance.Cents() != 150000 {
			t.Fatal(rows[1])
		}
	}
}
