package main

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

// One known $1,000 opening feeds both Budget and an Invest cash link.
func TestBankCSVAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "case.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			first := bankFixture[planning.BankStatementRequest](t, "bank-csv-first")
			next := bankFixture[planning.BankStatementRequest](t, "bank-csv-next")
			if _, err = h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatal(err)
			}
			created, err := h.CreateScenario(ctx, "linked", testPlan())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "linked", Month: "2026-01", Action: planning.LinkBudgetCash, Revision: created.Revision}); err != nil {
				t.Fatal(err)
			}
			cash := func(cents int64) {
				t.Helper()
				rows, err := h.Forecast(ctx, "linked", 1)
				if err != nil || rows[0].Cash.Cents() != cents {
					t.Fatalf("want %d cents, rows %v err %v", cents, rows, err)
				}
			}
			view, err := h.PreviewBankStatement(ctx, first)
			if err != nil || !view.Ready || len(view.Rows) != 2 || view.Rows[1].Payee != "Market, Inc." || view.Rows[1].CSVLine != 3 || view.Rows[1].Amount.Cents() != -7550 {
				t.Fatal(view, err)
			}
			cash(100000)
			for _, bad := range []string{",10.00,R1", ",10.001,R1", ",10.00,"} {
				problem := next
				problem.Statement = strings.Replace(problem.Statement, ",10.00,R1", bad, 1)
				if bad == ",10.00,R1" {
					problem.Statement = strings.Replace(problem.Statement, "2026-01-07", "2026-02-30", 1)
				}
				if _, err := h.ImportBankStatement(ctx, problem); err == nil || !strings.Contains(err.Error(), "line 3") {
					t.Fatal(err)
				}
				cash(100000)
			}
			imported := func(q planning.BankStatementRequest, want ...string) {
				t.Helper()
				r, err := h.ImportBankStatement(ctx, q)
				if err != nil || !r.Ready || len(r.Rows) != len(want) {
					t.Fatal(r, err)
				}
				for i, status := range want {
					if r.Rows[i].Status != status {
						t.Fatal(r.Rows)
					}
				}
			}
			imported(first, "new", "new")
			cash(112450)
			imported(next, "duplicate", "new")
			cash(113450)
			imported(next, "duplicate", "duplicate")
			cash(113450)
			// Alternate format with the same pair of bank/account identifiers and FITID.
			ofx := first
			ofx.CSVMapping = nil
			ofx.Statement = "<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>110</BANKID><ACCTID>0001</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20260106</DTPOSTED><TRNAMT>-75.50</TRNAMT><FITID>M1</FITID><NAME>Market, Inc.</NAME></STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
			imported(ofx, "duplicate")
			cash(113450)
			// A genuine second purchase with the same date, payee and amount gets its own posting.
			ofx.Statement = strings.Replace(ofx.Statement, ">M1<", ">M2<", 1)
			imported(ofx, "new")
			cash(105900)
			twin := first
			twin.Statement = strings.Replace(first.Statement, ",M1", ",M2", 1)
			imported(twin, "duplicate", "duplicate")
			cash(105900)
			conflict := next
			conflict.Statement = strings.Replace(next.Statement, "-75.50,M1", "-75.51,M1", 1)
			r, err := h.PreviewBankStatement(ctx, conflict)
			if err != nil || r.Ready || r.Rows[0].Status != "conflict" || r.Rows[0].CSVLine != 2 {
				t.Fatal(r, err)
			}
			if _, err = h.ImportBankStatement(ctx, conflict); err == nil {
				t.Fatal("conflict applied")
			}
			cash(105900)
			close := planning.USDFromCents(105900)
			receipt, err := h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{Destination: "checking", Date: "2026-01-31", Opening: &planning.DatedCash{Date: "2026-01-01", Amount: planning.USDFromCents(100000)}, BankClose: &close})
			if err != nil || len(receipt.Selected) != 4 || receipt.Status != "reconciled" {
				t.Fatal(receipt, err)
			}
		})
	}
}

func TestBankCSVCLI(t *testing.T) {
	c := isolatedCLI(t)
	operationResult(t, c, `{"date":"2026-01-01","amount":{"amount":"1000.00","currency":"USD"}}`, "ops", "set-opening-cash")
	for _, item := range []struct{ fixture, operation, first, second, cash string }{
		{"bank-csv-first", "preview-bank-statement", "new", "new", "1000.00"},
		{"bank-csv-first", "import-bank-statement", "new", "new", "1124.50"},
		{"bank-csv-next", "import-bank-statement", "duplicate", "new", "1134.50"},
		{"bank-csv-next", "import-bank-statement", "duplicate", "duplicate", "1134.50"},
	} {
		q := bankFixture[planning.BankStatementRequest](t, item.fixture)
		body, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		var r planning.BankStatementResult
		if err = json.Unmarshal(operationResult(t, c, string(body), "ops", item.operation), &r); err != nil || !r.Ready || r.Rows[0].Status != item.first || r.Rows[1].Status != item.second {
			t.Fatal(r, err)
		}
		b := operationResult(t, c, `{"month":"2026-01"}`, "ops", "budget-month")
		var month planning.BudgetMonth
		if err = json.Unmarshal(b, &month); err != nil {
			t.Fatal(err)
		}
		close, known := month.Closing.Value()
		if !known || close.String() != item.cash {
			t.Fatalf("closing %v (%v), want %s", close, known, item.cash)
		}
	}
}

func TestBankCSVDepositPaymentReplayAndCorrection(t *testing.T) {
	ctx := t.Context()
	csv := bankFixture[planning.BankStatementRequest](t, "bank-csv-first")
	csv.Statement = "Date,Merchant,Amount,Reference\n2026-01-06,Servicer,-140.00,P1\n"
	payment := csv
	payment.CSVMapping = nil
	payment.Statement = "<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>110</BANKID><ACCTID>0001</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>PAYMENT</TRNTYPE><DTPOSTED>20260106</DTPOSTED><TRNAMT>-140.00</TRNAMT><FITID>P1</FITID><NAME>Servicer</NAME></STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
	for _, pair := range [][2]planning.BankStatementRequest{{csv, payment}, {payment, csv}} {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		check := func(q planning.BankStatementRequest, want string) {
			t.Helper()
			report, err := h.ImportBankStatement(ctx, q)
			if err != nil || report.Rows[0].Status != want {
				t.Fatal(report, err)
			}
		}
		check(pair[0], "new")
		check(pair[1], "duplicate")
		changed := payment
		changed.Statement = strings.Replace(changed.Statement, ">PAYMENT<", ">XFER<", 1)
		report, err := h.PreviewBankStatement(ctx, changed)
		if err != nil || report.Ready {
			t.Fatal(report, err)
		}
		if pair[0].CSVMapping == nil {
			changed.Statement = strings.Replace(payment.Statement, ">PAYMENT<", ">DEBIT<", 1)
			report, err = h.PreviewBankStatement(ctx, changed)
			if err != nil || report.Ready {
				t.Fatal("OFX-only kind mismatch accepted", report, err)
			}
		}
		change := payment
		change.Statement = strings.Replace(change.Statement, "<FITID>P1</FITID>", "<FITID>P2</FITID><CORRECTFITID>P1</CORRECTFITID><CORRECTACTION>REPLACE</CORRECTACTION>", 1)
		change.Statement = strings.Replace(change.Statement, "-140.00", "-141.00", 1)
		report, err = h.PreviewBankStatement(ctx, change)
		if err != nil || report.Rows[0].Correction == nil {
			t.Fatal(report, err)
		}
		change.ConfirmCorrections = map[string]string{"P2": report.Rows[0].Correction.ConfirmationToken}
		check(change, "correction-confirmed")
		check(pair[0], "duplicate")
		check(pair[1], "duplicate")
		replacement := csv
		replacement.Statement = strings.ReplaceAll(strings.ReplaceAll(csv.Statement, "-140.00", "-141.00"), "P1", "P2")
		check(replacement, "duplicate")
		h.Close()
	}
}

func TestBankCSVUsesSchedulesAndMerchantRules(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := bankFixture[planning.BankStatementRequest](t, "bank-csv-first")
	if _, err = h.SaveEntry(ctx, planning.Entry{ID: "pay", Name: "Payroll", StartDate: "2026-01-05", Frequency: planning.Once, Kind: planning.Income, Amount: planning.USDFromCents(20000)}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = h.SaveMerchantRule(ctx, planning.MerchantRule{ID: "market", PayeeContains: "Market", Category: "groceries"}); err != nil {
		t.Fatal(err)
	}
	report, err := h.ImportBankStatement(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if report.Rows[0].Status != "matched" || report.Rows[0].Schedule != "pay" || report.Rows[1].MerchantRule == nil || len(report.Rows[1].Allocations) != 1 || report.Rows[1].Allocations[0].Category != "groceries" {
		t.Fatal(report.Rows)
	}
}

func TestCardCSVReplaysPOSAndConfirmedPaymentAcrossFormats(t *testing.T) {
	ctx := t.Context()
	csv := bankFixture[cardRegisterFixture](t, "card-register-csv").Card
	ofx := bankFixture[cardRegisterFixture](t, "card-register").Card
	ofx.Statement = strings.Replace(ofx.Statement, "DEBIT<DTPOSTED>", "POS<DTPOSTED>", 1)
	ofx.Statement = strings.Replace(ofx.Statement, "CREDIT<DTPOSTED>20240120", "PAYMENT<DTPOSTED>20240120", 1)
	for _, pair := range [][2]planning.BankStatementRequest{{csv, ofx}, {ofx, csv}} {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.ImportBankStatement(ctx, pair[0]); err != nil {
			t.Fatal(err)
		}
		r, err := h.ImportBankStatement(ctx, pair[1])
		if err != nil || len(r.Rows) != 3 {
			t.Fatal(r, err)
		}
		for _, row := range r.Rows {
			if row.Status != "duplicate" {
				t.Fatal(row)
			}
		}
		h.Close()
	}
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	// A merchant refund with the same ID and amount as a claimed payment is conflicting evidence.
	csv.Transfers = nil
	csv.Allocations["PAY1"] = []planning.PostingAllocation{{Category: "groceries", Amount: planning.USDFromCents(8000)}}
	if _, err := h.ImportBankStatement(ctx, csv); err != nil {
		t.Fatal(err)
	}
	ofx.Transfers = nil
	r, err := h.PreviewBankStatement(ctx, ofx)
	if err != nil || r.Ready || r.Rows[2].Status != "conflict" {
		t.Fatal(r, err)
	}
}

func TestCardCSVRejectsAccountTypeChangeAndSpellingErrors(t *testing.T) {
	c := isolatedCLI(t)
	q := bankFixture[cardRegisterFixture](t, "card-register-csv").Card
	q.Transfers = nil
	delete(q.Allocations, "R1")
	q.Statement = "Date,Merchant,Amount,Reference\n2024-01-10,Groceries,-120.00,P1\n"
	operationResult(t, c, `{"date":"2024-01-01","amount":{"amount":"1000.00","currency":"USD"}}`, "ops", "set-opening-cash")
	body, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	for _, edited := range []string{strings.Replace(string(body), "accountType", "accountTyp", 1), strings.Replace(string(body), "credit-card", "creditcard", 1)} {
		if _, err := c.call(edited, "--json", "ops", "import-bank-statement"); err == nil {
			t.Fatal("invalid mapping accepted", edited)
		}
	}
	deposit := strings.Replace(string(body), `"accountType":"credit-card",`, "", 1)
	operationResult(t, c, deposit, "ops", "import-bank-statement")
	out, err := c.call(string(body), "--json", "ops", "import-bank-statement")
	if err == nil || !strings.Contains(out, "account type conflicts") {
		t.Fatal(out, err)
	}
	month := operationResult(t, c, `{"month":"2024-01"}`, "ops", "budget-month")
	cash, known := field[planning.Balance](t, month, "closing").Value()
	if !known || cash.Cents() != 88000 {
		t.Fatal(cash, known)
	}
}

func TestTwoPaydaysSettleTogether(t *testing.T) {
	for _, policy := range []struct {
		name, day string
		monday    bool
	}{{"Friday", "2026-02-13", false}, {"Monday", "2026-02-16", true}} {
		for _, sameFile := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/same-file=%t", policy.name, sameFile), func(t *testing.T) {
				ctx := t.Context()
				path := filepath.Join(t.TempDir(), "salary.sqlite")
				h, err := planning.Open(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = h.SetOpeningCash(ctx, "2026-02-01", planning.USDFromCents(100000), ""); err != nil {
					t.Fatal(err)
				}
				entry := planning.Entry{ID: "salary", Name: "Payroll", Kind: planning.Income, Frequency: planning.Semimonthly, PayDays: []int{14, 15}, StartDate: "2026-02-01", EndDate: "2026-02-15", Amount: planning.USDFromCents(10000), NextWeekday: policy.monday, PreviousWeekday: !policy.monday}
				if _, err = h.SaveEntry(ctx, entry, ""); err != nil {
					t.Fatal(err)
				}
				imported := func(ids []string, statuses []string, want int64) {
					t.Helper()
					q := bankFixture[planning.BankStatementRequest](t, "bank-csv-first")
					q.Statement = "Date,Merchant,Amount,Reference\n"
					for _, id := range ids {
						q.Statement += policy.day + ",Payroll,100.00," + id + "\n"
					}
					r, err := h.ImportBankStatement(ctx, q)
					if err != nil || len(r.Rows) != len(statuses) {
						t.Fatal(r, err)
					}
					for i, row := range r.Rows {
						if row.Status != statuses[i] {
							t.Fatal(row)
						}
					}
					m, err := h.MonthlyBudget(ctx, "2026-02")
					if err != nil {
						t.Fatal(err)
					}
					close, ok := m.Closing.Value()
					if !ok || close.Cents() != want {
						t.Fatal(close)
					}
				}
				both := []string{"pay-14", "pay-15"}
				if sameFile {
					imported(both, []string{"matched", "matched"}, 120000)
				} else {
					imported(both[:1], []string{"matched"}, 120000)
					if err := h.Close(); err != nil {
						t.Fatal(err)
					}
					h, err = planning.Open(ctx, path)
					if err != nil {
						t.Fatal(err)
					}
					imported(both[1:], []string{"matched"}, 120000)
				}
				defer h.Close()
				imported(both, []string{"duplicate", "duplicate"}, 120000)
				imported([]string{"extra"}, []string{"new"}, 130000)
			})
		}
	}
}

func TestBankCSVRunningBalanceWorkflow(t *testing.T) {
	c := isolatedCLI(t)
	bad := bankFixture[planning.BankStatementRequest](t, "bank-csv-mismatch")
	raw, err := json.Marshal(bad)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"preview-bank-statement", "import-bank-statement"} {
		out, err := c.call(string(raw), "--json", "ops", op)
		if err == nil || !strings.Contains(out, "CSV line 3: running balance mismatch: calculated 91.94 USD, statement 91.95 USD") {
			t.Fatal(out, err)
		}
	}
	good := bankFixture[planning.BankStatementRequest](t, "bank-csv-checked")
	raw, err = json.Marshal(good)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"new", "duplicate"} {
		out := operationResult(t, c, string(raw), "ops", "import-bank-statement")
		var result planning.BankStatementResult
		if err := json.Unmarshal(out, &result); err != nil || len(result.Rows) != 3 {
			t.Fatal(string(out), err)
		}
		for _, r := range result.Rows {
			if r.Status != status {
				t.Fatalf("want %s, got %+v", status, r)
			}
		}
	}
}

func TestPortableBankJournal(t *testing.T) {
	c := isolatedCLI(t)
	in := bankFixture[planning.BankStatementRequest](t, "bank-journal-statement")
	q := bankFixture[planning.BankJournalRequest](t, "bank-journal-export")
	doc := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	operationResult(t, c, doc(in), "ops", "import-bank-statement")
	read := func() string {
		raw, err := c.call(doc(q), "ops", "export-bank-journal", "--text")
		if err != nil {
			t.Fatal(err)
		}
		var r planning.BankJournal
		if err := json.Unmarshal(operationResult(t, c, doc(q), "ops", "export-bank-journal"), &r); err != nil || r.Closing.String() != "923.86" || r.PostingCount != 2 || r.Journal != raw {
			t.Fatal(raw, r, err)
		}
		return raw
	}
	checkNative := func(journal, groceries, supplies string) {
		t.Helper()
		peer, err := exec.LookPath("hledger")
		if err != nil {
			return
		}
		cmd := exec.CommandContext(t.Context(), peer, "-f", "-", "balance", "--flat", "-O", "csv")
		cmd.Stdin = strings.NewReader(journal)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("hledger: %v: %s", err, out)
		}
		for _, balance := range []string{`"Assets:Bank:checking","923.86 USD"`, `"Expenses:Categories:groceries","` + groceries + ` USD"`, `"Expenses:Categories:household","` + supplies + ` USD"`, `"Total:","0"`} {
			if !strings.Contains(string(out), balance) {
				t.Errorf("missing %s in hledger output %s", balance, out)
			}
		}
	}
	first := read()
	checkNative(first, "50.31", "25.83")
	if raw := first; !strings.Contains(raw, "Expenses:Categories:groceries  55.44 USD") || !strings.Contains(raw, "Expenses:Categories:groceries  -5.13 USD") {
		t.Fatal(raw)
	}
	rows := field[[]planning.AttributedBankPosting](t, operationResult(t, c, `{"month":"2026-11"}`, "ops", "category-spending"), "postings")
	patch := planning.AttributeBankPostingRequest{Destination: q.Destination, FITID: "MKT-1", Revision: rows[0].Revision, Allocations: []planning.PostingAllocation{{Category: "groceries", Amount: planning.USDFromCents(5545)}, {Category: "household", Amount: planning.USDFromCents(2582)}}}
	operationResult(t, c, doc(patch), "ops", "attribute-bank-posting")
	corrected := read()
	checkNative(corrected, "50.32", "25.82")
	if raw := corrected; !strings.Contains(raw, "Expenses:Categories:household  25.82 USD") || !strings.Contains(raw, "Expenses:Categories:groceries  55.45 USD") {
		t.Fatal(raw)
	}
	wrong := planning.USDFromCents(92385)
	q.BankClose = &wrong
	out, err := c.call(doc(q), "ops", "export-bank-journal", "--text")
	if err == nil || out != "" {
		t.Fatal(out, err)
	}
}
