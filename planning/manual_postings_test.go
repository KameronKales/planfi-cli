package planning_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestManualPostingAndBillOverrideFlows(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "manual.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatal(err)
			}
			if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: "fund-groc", Date: "2026-01-01", To: "groceries", Amount: planning.USDFromCents(20000)}); err != nil {
				t.Fatal(err)
			}

			// 1. Save a manual $42.15 grocery purchase, check cash and envelope, then void it.
			saved, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "cash-groc-1",
				Destination: "checking",
				Date:        "2026-01-08",
				Payee:       "Farmers Market",
				Amount:      planning.USDFromCents(-4215),
				Category:    "groceries",
			})
			if err != nil || saved.Revision == "" {
				t.Fatalf("save manual posting failed: %+v %v", saved, err)
			}
			envAfter, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-01-31"})
			if err != nil || envAfter.Cash.Cents() != 95785 {
				t.Fatalf("expected cash $957.85 after manual debit, got %+v %v", envAfter.Cash, err)
			}
			if _, err := h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{ID: "cash-groc-1", Destination: "checking", Revision: "stale"}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected revision conflict on stale void, got %v", err)
			}
			if _, err := h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{ID: "cash-groc-1", Destination: "checking", Revision: saved.Revision}); err != nil {
				t.Fatalf("void manual posting failed: %v", err)
			}
			envRestored, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-01-31"})
			if err != nil || envRestored.Cash.Cents() != 100000 {
				t.Fatalf("expected cash restored to $1,000.00 after void, got %+v %v", envRestored.Cash, err)
			}

			// 2. Invalid category returns /category pointer; revising a voided posting returns ErrNotFound.
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID: "bad-cat", Destination: "checking", Date: "2026-01-08", Payee: "Shop",
				Amount: planning.USDFromCents(-1000), Category: "Bad Category!",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for invalid category, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/category" {
				t.Fatalf("expected /category pointer, got %q (%v)", ptr, ok)
			}
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID: "cash-groc-1", Destination: "checking", Date: "2026-01-08", Payee: "Resurrect",
				Amount: planning.USDFromCents(-1000), Revision: saved.Revision,
			}); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound attempting to resurrect voided posting, got %v", err)
			}

			// 3. Native-currency destination collision rejected at /destination.
			if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Accounts: []planning.CurrencyAccount{{
					ID:      "eur-checking",
					Date:    "2026-01-01",
					Opening: planning.CurrencyAmount{Currency: "EUR", Amount: "100.00"},
				}},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID: "native-collide", Destination: "eur-checking", Date: "2026-01-09", Payee: "Cafe",
				Amount: planning.USDFromCents(-1250),
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for native-currency destination, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/destination" {
				t.Fatalf("expected /destination pointer for native collision, got %q (%v)", ptr, ok)
			}

			// 4. Credit-card destination rejected at /destination.
			cardCSV := "Date,Payee,Ref,Amount\n2026-01-05,Market,card-buy-1,-50.00\n"
			if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
				Destination: "visa",
				BankID:      "card-1",
				AccountID:   "visa-1",
				Statement:   cardCSV,
				CSVMapping: &planning.BankCSVMapping{
					AccountType:     "credit-card",
					Currency:        "USD",
					DateFormat:      "YYYY-MM-DD",
					DateColumn:      "Date",
					PayeeColumn:     "Payee",
					ReferenceColumn: "Ref",
					AmountColumn:    "Amount",
				},
				Allocations: map[string][]planning.PostingAllocation{
					"card-buy-1": {{Category: "groceries", Amount: planning.USDFromCents(5000)}},
				},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID: "card-mix", Destination: "visa", Date: "2026-01-09", Payee: "Direct Deposit",
				Amount: planning.USDFromCents(2500),
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for credit-card destination, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/destination" {
				t.Fatalf("expected /destination pointer for credit-card destination, got %q (%v)", ptr, ok)
			}

			// 5. Linked loan payment and native transfer postings cannot be voided (stale revision checked first).
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:        "auto-loan",
				Date:      "2026-01-01",
				Principal: planning.USDFromCents(1000000),
			}); err != nil {
				t.Fatal(err)
			}
			loanPost, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "loan-pay-1",
				Destination: "checking",
				Date:        "2026-01-12",
				Payee:       "Auto Lender",
				Amount:      planning.USDFromCents(-35000),
			})
			if err != nil {
				t.Fatal(err)
			}
			linkedLoan, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				Destination: "checking",
				FITID:       loanPost.FITID,
				Revision:    loanPost.Revision,
				LoanID:      "auto-loan",
				Principal:   planning.USDFromCents(30000),
				Interest:    planning.USDFromCents(5000),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{
				ID:          "loan-pay-1",
				Destination: "checking",
				Revision:    "stale",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict before linked-loan void guard, got %v", err)
			}
			if _, err := h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{
				ID:          "loan-pay-1",
				Destination: "checking",
				Revision:    linkedLoan.Revision,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput voiding loan-linked manual posting, got %v", err)
			}

			fxPost, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "fx-wire-1",
				Destination: "checking",
				Date:        "2026-01-14",
				Payee:       "FX Wire",
				Amount:      planning.USDFromCents(-12000),
			})
			if err != nil {
				t.Fatal(err)
			}
			eurReceived := planning.CurrencyAmount{Currency: "EUR", Amount: "110.00"}
			if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Postings: []planning.CurrencyPosting{{
					ID:       "fx-xfer-1",
					Date:     "2026-01-14",
					Account:  "checking",
					Kind:     "transfer",
					To:       "eur-checking",
					Amount:   planning.CurrencyAmount{Currency: "USD", Amount: "120.00"},
					Received: &eurReceived,
					BankLeg:  &planning.CurrencyBankLeg{FITID: fxPost.FITID, Date: "2026-01-14"},
				}},
			}); err != nil {
				t.Fatal(err)
			}
			spending, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
			if err != nil {
				t.Fatal(err)
			}
			var fxRev planning.Revision
			for _, p := range spending.Postings {
				if p.FITID == fxPost.FITID {
					fxRev = p.Revision
					break
				}
			}
			if fxRev == "" {
				t.Fatalf("could not find linked fx manual posting in CategorySpending")
			}
			if _, err := h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{
				ID:          "fx-wire-1",
				Destination: "checking",
				Revision:    fxRev,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput voiding native-transfer-linked manual posting, got %v", err)
			}

			// 6. Recurring $140/mo bill: override to $185, then $0.00, then clear:true restore, and verify linked saved-forecast.
			billRev, err := h.SaveEntry(ctx, planning.Entry{
				ID: "electric", Name: "Electric", Kind: planning.Expense, Frequency: planning.Monthly,
				StartDate: "2026-01-15", Category: "utilities", Amount: planning.USDFromCents(14000),
			}, "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SetBillOverride(ctx, planning.BillOverrideRequest{ID: "electric", Month: "2026-01", Clear: true, Revision: "stale"}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale no-op clear, got %v", err)
			}
			overrideAmt := planning.USDFromCents(18500)
			billRev, err = h.SetBillOverride(ctx, planning.BillOverrideRequest{ID: "electric", Month: "2026-01", Amount: &overrideAmt, Revision: billRev})
			if err != nil {
				t.Fatalf("set bill override failed: %v", err)
			}
			jan, err := h.MonthlyBudget(ctx, "2026-01")
			if err != nil {
				t.Fatal(err)
			}
			feb, err := h.MonthlyBudget(ctx, "2026-02")
			if err != nil {
				t.Fatal(err)
			}
			// Jan expenses include the $350.00 loan-pay-1 debit + $185.00 overridden electric bill = $535.00.
			if jan.Expenses.Cents() != 53500 || feb.Expenses.Cents() != 14000 {
				t.Fatalf("expected Jan $535.00 and Feb $140.00, got Jan=%s Feb=%s", jan.Expenses, feb.Expenses)
			}

			zeroAmt := planning.USDFromCents(0)
			billRev, err = h.SetBillOverride(ctx, planning.BillOverrideRequest{ID: "electric", Month: "2026-01", Amount: &zeroAmt, Revision: billRev})
			if err != nil {
				t.Fatalf("set $0.00 bill override failed: %v", err)
			}
			janZero, err := h.MonthlyBudget(ctx, "2026-01")
			if err != nil {
				t.Fatal(err)
			}
			if janZero.Expenses.Cents() != 35000 {
				t.Fatalf("expected Jan expenses $350.00 with zero electric override, got %s", janZero.Expenses)
			}

			// Link Budget cash into a saved scenario and verify saved-forecast reflects $0.00 override + manual postings.
			// Opening cash $1,000.00 - $350.00 (loan-pay-1) - $120.00 (fx-wire-1) - $0.00 (electric) = $530.00.
			const basePlanJSON = `{"age":40,"retirementAge":65,"years":1,"lifeExpectancy":90,"desiredAnnualSpend":{"currency":"USD","amount":"1200.00"},"safeWithdrawalRate":0.04,"cash":{"initialValue":{"currency":"USD","amount":"0.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0},"stocks":{"initialValue":{"currency":"USD","amount":"0.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0}}`
			var plan planning.Plan
			if err := json.Unmarshal([]byte(basePlanJSON), &plan); err != nil {
				t.Fatal(err)
			}
			created, err := h.CreateScenario(ctx, "base", plan)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
				Revision: created.Revision,
				Scenario: "base",
				Action:   planning.LinkBudgetCash,
				Month:    "2026-01",
			}); err != nil {
				t.Fatal(err)
			}
			rowsZero, err := h.Forecast(ctx, "base", 1)
			if err != nil {
				t.Fatal(err)
			}
			if rowsZero[0].Cash.Cents() != 53000 {
				t.Fatalf("expected linked forecast cash $530.00 with $0.00 override, got %s", rowsZero[0].Cash)
			}

			if _, err := h.SetBillOverride(ctx, planning.BillOverrideRequest{ID: "electric", Month: "2026-01", Clear: true, Revision: billRev}); err != nil {
				t.Fatalf("clear bill override failed: %v", err)
			}
			janRestored, err := h.MonthlyBudget(ctx, "2026-01")
			if err != nil {
				t.Fatal(err)
			}
			if janRestored.Expenses.Cents() != 49000 {
				t.Fatalf("expected Jan expenses restored to $490.00 after clear:true, got %s", janRestored.Expenses)
			}
			rowsRestored, err := h.Forecast(ctx, "base", 1)
			if err != nil {
				t.Fatal(err)
			}
			if rowsRestored[0].Cash.Cents() != 39000 {
				t.Fatalf("expected linked forecast cash $390.00 after clear:true, got %s", rowsRestored[0].Cash)
			}

			// 7. Split manual posting create, re-split via AttributeBankPosting, and void restoring cash & envelopes.
			if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: "fund-home", Date: "2026-01-01", To: "household", Amount: planning.USDFromCents(10000)}); err != nil {
				t.Fatal(err)
			}
			manSplit, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "man-split-1",
				Destination: "checking",
				Date:        "2026-01-20",
				Payee:       "Supercenter",
				Amount:      planning.USDFromCents(-7500),
				Allocations: []planning.PostingAllocation{
					{Category: "groceries", Amount: planning.USDFromCents(5000)},
					{Category: "household", Amount: planning.USDFromCents(2500)},
				},
			})
			if err != nil || len(manSplit.Allocations) != 2 {
				t.Fatalf("save split manual posting failed: %+v %v", manSplit, err)
			}
			reSplit, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
				Destination: "checking",
				FITID:       manSplit.FITID,
				Revision:    manSplit.Revision,
				Allocations: []planning.PostingAllocation{
					{Category: "groceries", Amount: planning.USDFromCents(4000)},
					{Category: "household", Amount: planning.USDFromCents(3500)},
				},
			})
			if err != nil || reSplit.Allocations[0].Amount.Cents() != 4000 {
				t.Fatalf("re-split manual posting failed: %+v %v", reSplit, err)
			}
			if _, err := h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{
				ID:          "man-split-1",
				Destination: "checking",
				Revision:    reSplit.Revision,
			}); err != nil {
				t.Fatalf("void split manual posting failed: %v", err)
			}
			envFinal, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-01-31"})
			if err != nil {
				t.Fatal(err)
			}
			for _, cat := range envFinal.Categories {
				if cat.Category == "groceries" && cat.Balance.Cents() != 15000 {
					// $200.00 funded - $50.00 visa purchase = $150.00
					t.Fatalf("expected groceries restored to $150.00 after void, got %s", cat.Balance)
				}
				if cat.Category == "household" && cat.Balance.Cents() != 10000 {
					t.Fatalf("expected household restored to $100.00 after void, got %s", cat.Balance)
				}
			}
		})
	}
}

func TestImportBankStatementRollsBackAfterFirstPosting(t *testing.T) {
	ctx := t.Context()
	base := memory.New()
	// The first posting writes the inception, record and audit event.
	wrapped := &failNthPutStore{Store: base, failAt: 4}
	h, err := planning.WithStore(wrapped)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	data, err := os.ReadFile(filepath.Join("..", "examples", "bank-statement.json"))
	if err != nil {
		t.Fatal(err)
	}
	var req planning.BankStatementRequest
	if err := json.Unmarshal(data, &req); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ImportBankStatement(ctx, req); err == nil || !strings.Contains(err.Error(), "injected mid-transaction write failure") {
		t.Fatalf("expected injected failure on second posting, got %v", err)
	}
	err = base.View(ctx, func(tx household.Reader) error {
		for _, name := range []string{"v1/start", "v1/budget", "v1/history"} {
			rows, err := tx.Scan(name, household.ScanOptions{})
			if err != nil || len(rows) != 0 {
				t.Fatalf("rollback left %d rows in %s, error %v", len(rows), name, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wrapped.failAt = 0
	result, err := h.ImportBankStatement(ctx, req)
	if err != nil || !result.Ready || len(result.Rows) != 2 {
		t.Fatalf("retry: result=%+v, err=%v", result, err)
	}
}
