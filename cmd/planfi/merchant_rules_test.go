package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func readMerchantExample[T any](t *testing.T, stem string) T {
	t.Helper()
	var out T
	b, err := os.ReadFile("../../examples/" + stem + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMerchantRuleLifecycle(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			path := filepath.Join(t.TempDir(), "book.sqlite")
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
			_, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(50000), "")
			if err != nil {
				t.Fatal(err)
			}
			first := readMerchantExample[planning.BankStatementRequest](t, "merchant-first")
			next := readMerchantExample[planning.BankStatementRequest](t, "merchant-next")
			rule := readMerchantExample[planning.MerchantRule](t, "merchant-rule")
			rule.PayeeContains = "ROWAN    market"
			r, err := h.SaveMerchantRule(ctx, rule)
			if err != nil || r.Revision == "" {
				t.Fatal(r, err)
			}
			if _, err = h.SaveMerchantRule(ctx, rule); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal("duplicate create", err)
			}
			a, err := h.ImportBankStatement(ctx, first)
			if err != nil || a.Rows[0].MerchantRule != nil {
				t.Fatal(a, err)
			}
			preview, err := h.PreviewBankStatement(ctx, next)
			if err != nil || !preview.Ready || preview.Rows[0].MerchantRule == nil || preview.Rows[0].MerchantRule.Revision != r.Revision || preview.Rows[0].Allocations[0].Amount.Cents() != 4800 {
				t.Fatal(preview, err)
			}
			next.RuleSetRevision = preview.RuleSetRevision
			r.Disabled = true
			disabled, err := h.SaveMerchantRule(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = h.SaveMerchantRule(ctx, r); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal("stale edit", err)
			}
			if _, err = h.ImportBankStatement(ctx, next); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal("stale preview", err)
			}
			next.RuleSetRevision = ""
			p, err := h.PreviewBankStatement(ctx, next)
			if err != nil || len(p.Rows[0].Allocations) != 0 {
				t.Fatal(p, err)
			}
			disabled.Disabled = false
			r, err = h.SaveMerchantRule(ctx, disabled)
			if err != nil {
				t.Fatal(err)
			}
			if backend == "sqlite" {
				if err = h.Close(); err != nil {
					t.Fatal(err)
				}
				h, err = planning.Open(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
			}
			list, err := h.MerchantRules(ctx)
			if err != nil || len(list) != 1 || list[0] != r {
				t.Fatal(list, err)
			}
			for i := 0; i < 2; i++ {
				report, err := h.ImportBankStatement(ctx, next)
				if err != nil {
					t.Fatal(err)
				}
				row := report.Rows[0]
				if row.Payee != "Rowan Market POS 0002" || row.Amount.Cents() != -4800 || row.MerchantRule == nil || row.MerchantRule.Revision != r.Revision || i == 1 && row.Status != "duplicate" {
					t.Fatal(row)
				}
			}
			s, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
			if err != nil || len(s.Postings) != 2 || s.Postings[1].MerchantRule == nil || s.Postings[1].MerchantRule.Revision != r.Revision || len(s.Categories) != 1 || s.Categories[0].Net.Cents() != 8000 {
				t.Fatal(s, err)
			}
			month, err := h.MonthlyBudget(ctx, "2024-01")
			if err != nil {
				t.Fatal(err)
			}
			if close, ok := month.Closing.Value(); !ok || close.Cents() != 42000 {
				t.Fatal(month)
			}
			_, err = h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{FITID: "MARKET02", Destination: "checking", Revision: s.Postings[1].Revision, Allocations: []planning.PostingAllocation{{Category: "other", Amount: planning.USDFromCents(4800)}}})
			if err != nil {
				t.Fatal(err)
			}
			replay, err := h.ImportBankStatement(ctx, next)
			if err != nil || replay.Rows[0].Allocations[0].Category != "other" || replay.Rows[0].MerchantRule != nil {
				t.Fatal(replay, err)
			}
			next.Statement = strings.Replace(next.Statement, "-48.00", "-47.00", 1)
			if _, err = h.ImportBankStatement(ctx, next); err == nil {
				t.Fatal("conflicting replay was accepted")
			}
		})
	}
}

func TestMerchantRuleExceptions(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	rule := readMerchantExample[planning.MerchantRule](t, "merchant-rule")
	if _, err = h.SaveMerchantRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	next := readMerchantExample[planning.BankStatementRequest](t, "merchant-next")
	preview := func(q planning.BankStatementRequest) planning.BankStatementRow {
		t.Helper()
		p, err := h.PreviewBankStatement(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return p.Rows[0]
	}
	for _, q := range []planning.BankStatementRequest{
		{Destination: "other", BankID: next.BankID, AccountID: next.AccountID, Statement: next.Statement},
		{Destination: next.Destination, BankID: next.BankID, AccountID: next.AccountID, Statement: strings.Replace(next.Statement, "Rowan Market", "Another store", 1)},
		{Destination: next.Destination, BankID: next.BankID, AccountID: next.AccountID, Statement: strings.NewReplacer("DEBIT", "CREDIT", "-48.00", "48.00").Replace(next.Statement)},
	} {
		row := preview(q)
		if row.MerchantRule != nil || len(row.Allocations) != 0 || row.Status != "new" {
			t.Fatal(row)
		}
	}
	xfer := next
	xfer.Statement = strings.Replace(next.Statement, "DEBIT", "XFER", 1)
	if row := preview(xfer); row.Status != "conflict" || row.MerchantRule != nil {
		t.Fatal(row)
	}
	xfer.Transfers = map[string]planning.BankTransferSelection{"MARKET02": {ID: "owned-transfer", Counterparty: "savings"}}
	if row := preview(xfer); row.Status != "transfer-pending" || row.MerchantRule != nil {
		t.Fatal(row)
	}
	refund := next
	refund.Statement = strings.NewReplacer("DEBIT", "CREDIT", "-48.00", "48.00").Replace(next.Statement)
	refund.Allocations = map[string][]planning.PostingAllocation{"MARKET02": {{Category: "refund", Amount: planning.USDFromCents(4800)}}}
	if row := preview(refund); row.MerchantRule != nil || row.Allocations[0].Category != "refund" {
		t.Fatal(row)
	}

	other := rule
	other.ID = "another-rule"
	other.Destination = ""
	other.Category = "meals"
	if _, err = h.SaveMerchantRule(ctx, other); err != nil {
		t.Fatal(err)
	}
	if row := preview(next); row.Status != "conflict" || !slices.Equal(row.ConflictingRules, []string{"another-rule", "rowan-market"}) {
		t.Fatal(row)
	}
	if _, err = h.ImportBankStatement(ctx, next); err == nil {
		t.Fatal("overlapping rules imported")
	}
	s, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
	if err != nil || len(s.Postings) != 0 {
		t.Fatal(s, err)
	}
	next.Allocations = map[string][]planning.PostingAllocation{"MARKET02": {{Category: "household", Amount: planning.USDFromCents(4550)}, {Category: "snacks", Amount: planning.USDFromCents(250)}}}
	report, err := h.ImportBankStatement(ctx, next)
	if err != nil || report.Rows[0].MerchantRule != nil || len(report.Rows[0].Allocations) != 2 {
		t.Fatal(report, err)
	}
	next.Allocations = nil
	row := preview(next)
	if row.Status != "duplicate" || len(row.Allocations) != 2 || row.Allocations[0].Amount.Cents() != 4550 {
		t.Fatal(row)
	}
	bad := rule
	bad.ID = "unsafe/id"
	if _, err = h.SaveMerchantRule(ctx, bad); err == nil {
		t.Fatal("invalid rule ID accepted")
	}
	bad = rule
	bad.PayeeContains = "   "
	if _, err = h.SaveMerchantRule(ctx, bad); err == nil {
		t.Fatal("blank merchant accepted")
	}
}

func TestMerchantRuleKeepsMatchedScheduleCategory(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := readMerchantExample[planning.BankStatementRequest](t, "merchant-next")
	r := readMerchantExample[planning.MerchantRule](t, "merchant-rule")
	if _, err = h.SaveMerchantRule(ctx, r); err != nil {
		t.Fatal(err)
	}
	_, err = h.SaveEntry(ctx, planning.Entry{ID: "weekly", Name: "Rowan Market POS 0002", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2024-01-16", Category: "scheduled", Amount: planning.USDFromCents(4800)}, "")
	if err != nil {
		t.Fatal(err)
	}
	a, err := h.ImportBankStatement(ctx, q)
	if err != nil || a.Rows[0].Status != "matched" || a.Rows[0].MerchantRule != nil {
		t.Fatal(a, err)
	}
	s, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
	if err != nil || len(s.Categories) != 1 || s.Categories[0].Category != "scheduled" || s.Net.Cents() != 4800 {
		t.Fatal(s, err)
	}
}

func ofxStatement(bankID, acctID string, txns string) string {
	return "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n" +
		"<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>" + bankID + "<ACCTID>" + acctID + "<ACCTTYPE>CHECKING</BANKACCTFROM><BANKTRANLIST>" +
		txns +
		"</BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
}

func ofxCardStatement(acctID string, txns string) string {
	return "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n" +
		"<OFX><CREDITCARDMSGSRSV1><CCSTMTTRNRS><CCSTMTRS><CURDEF>USD<CCACCTFROM><ACCTID>" + acctID + "</CCACCTFROM><BANKTRANLIST>" +
		txns +
		"</BANKTRANLIST></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>"
}

func ofxTxn(kind, date, amount, fitID, name string) string {
	return "<STMTTRN><TRNTYPE>" + kind + "<DTPOSTED>" + date + "<TRNAMT>" + amount + "<FITID>" + fitID + "<NAME>" + name + "</STMTTRN>"
}

func TestMerchantRuleRetroactiveApplyAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "retro.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			if _, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatal(err)
			}
			if _, err = h.SaveEntry(ctx, planning.Entry{
				ID:        "rent",
				Name:      "ROWAN MARKET RENT",
				Kind:      planning.Expense,
				Frequency: planning.Once,
				StartDate: "2024-01-08",
				Category:  "housing",
				Amount:    planning.USDFromCents(15000),
			}, ""); err != nil {
				t.Fatal(err)
			}
			if _, err = h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:        "auto",
				Date:      "2024-01-01",
				Principal: planning.USDFromCents(500000),
			}); err != nil {
				t.Fatal(err)
			}

			checkingStmt := planning.BankStatementRequest{
				Destination: "checking",
				BankID:      "011000015",
				AccountID:   "10001",
				Statement: ofxStatement("011000015", "10001",
					ofxTxn("DEBIT", "20240105", "-47.83", "fit-buy-1", "ROWAN MARKET #42")+
						ofxTxn("DEBIT", "20240106", "-19.25", "fit-manual-1", "ROWAN MARKET #99")+
						ofxTxn("DEBIT", "20240108", "-150.00", "fit-sched-1", "ROWAN MARKET RENT")+
						ofxTxn("CREDIT", "20240109", "12.10", "fit-credit-1", "ROWAN MARKET REFUND")+
						ofxTxn("XFER", "20240110", "-100.00", "fit-xfer-1", "ROWAN MARKET XFER")+
						ofxTxn("DEBIT", "20240111", "-200.00", "fit-loan-1", "ROWAN MARKET LOAN")+
						ofxTxn("DEBIT", "20240112", "-6.45", "fit-coffee-chk", "NORTH STAR COFFEE"),
				),
				Transfers: map[string]planning.BankTransferSelection{
					"fit-xfer-1": {ID: "xfer-1", Counterparty: "savings"},
				},
				Allocations: map[string][]planning.PostingAllocation{
					"fit-manual-1": {{Category: "household", Amount: planning.USDFromCents(1925)}},
				},
			}
			if _, err = h.ImportBankStatement(ctx, checkingStmt); err != nil {
				t.Fatalf("import checking: %v", err)
			}

			// Confirm the savings transfer leg so fit-xfer-1 is a confirmed transfer.
			savingsStmt := planning.BankStatementRequest{
				Destination: "savings",
				BankID:      "011000015",
				AccountID:   "20002",
				Statement:   ofxStatement("011000015", "20002", ofxTxn("XFER", "20240110", "100.00", "fit-xfer-sav", "ROWAN MARKET XFER")),
				Transfers: map[string]planning.BankTransferSelection{
					"fit-xfer-sav": {ID: "xfer-1", Counterparty: "checking"},
				},
			}
			if _, err = h.ImportBankStatement(ctx, savingsStmt); err != nil {
				t.Fatalf("import savings: %v", err)
			}

			// Record loan split on fit-loan-1 ($170.00 principal + $30.00 interest).
			spendInit, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
			if err != nil {
				t.Fatal(err)
			}
			var loanRev planning.Revision
			for _, p := range spendInit.Postings {
				if p.Destination == "checking" && p.FITID == "fit-loan-1" {
					loanRev = p.Revision
				}
			}
			if _, err = h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID:      "auto",
				Destination: "checking",
				FITID:       "fit-loan-1",
				Revision:    loanRev,
				Principal:   planning.USDFromCents(17000),
				Interest:    planning.USDFromCents(3000),
			}); err != nil {
				t.Fatalf("record loan payment: %v", err)
			}

			// Create and void manual posting man-void-1 (on a manual destination so checking OFX re-import mapping stays clean).
			manVoid, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "man-void-1",
				Destination: "petty-cash",
				Date:        "2024-01-13",
				Payee:       "ROWAN MARKET VOID",
				Amount:      planning.USDFromCents(-811),
			})
			if err != nil {
				t.Fatalf("save manual void: %v", err)
			}
			if _, err = h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{
				ID:          "man-void-1",
				Destination: "petty-cash",
				Revision:    manVoid.Revision,
			}); err != nil {
				t.Fatalf("void manual: %v", err)
			}

			// Import Visa credit-card posting.
			visaStmt := planning.BankStatementRequest{
				Destination: "visa",
				BankID:      "021000021",
				AccountID:   "30003",
				Statement:   ofxCardStatement("30003", ofxTxn("DEBIT", "20240114", "-10.07", "visa-coffee-1", "North   Star  Coffee #7")),
			}
			if _, err = h.ImportBankStatement(ctx, visaStmt); err != nil {
				t.Fatalf("import visa: %v", err)
			}

			// Finish bank reconciliation on checking as of 2024-01-31 at $488.57.
			bankClose := planning.USDFromCents(48857)
			if _, err = h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{
				Destination: "checking",
				Date:        "2024-01-31",
				Opening:     &planning.DatedCash{Date: "2024-01-01", Amount: planning.USDFromCents(100000)},
				BankClose:   &bankClose,
			}); err != nil {
				t.Fatalf("finish reconciliation: %v", err)
			}

			// Save merchant rules AFTER postings exist.
			rowanRule, err := h.SaveMerchantRule(ctx, planning.MerchantRule{
				ID:            "rowan",
				PayeeContains: "ROWAN   market",
				Category:      "groceries",
			})
			if err != nil {
				t.Fatal(err)
			}
			coffeeRule, err := h.SaveMerchantRule(ctx, planning.MerchantRule{
				ID:            "coffee",
				PayeeContains: "north star coffee",
				Category:      "dining",
				Destination:   "visa",
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = h.SaveMerchantRule(ctx, planning.MerchantRule{
				ID:            "disabled-rule",
				PayeeContains: "rowan",
				Category:      "other",
				Disabled:      true,
			}); err != nil {
				t.Fatal(err)
			}

			// Baseline snapshots before preview/apply.
			spendBefore, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
			if err != nil {
				t.Fatal(err)
			}
			monthBefore, err := h.MonthlyBudget(ctx, "2024-01")
			if err != nil {
				t.Fatal(err)
			}
			envBefore, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2024-01-31"})
			if err != nil {
				t.Fatal(err)
			}
			regBefore, err := h.BankRegisterChanges(ctx, planning.BankRegisterChangesRequest{Destination: "checking"})
			if err != nil {
				t.Fatal(err)
			}

			// AC-1: Default uncategorized preview.
			preview, err := h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{})
			if err != nil {
				t.Fatalf("PreviewMerchantRules: %v", err)
			}
			if preview.Scope != "uncategorized" || !preview.Ready || preview.Applied ||
				preview.EvaluatedCount != 3 || preview.MatchedCount != 2 || preview.AppliedCount != 0 ||
				preview.UnchangedCount != 0 || preview.ConflictCount != 0 || preview.UnmatchedCount != 1 {
				t.Fatalf("unexpected preview summary: %+v", preview)
			}
			if len(preview.Rows) != 2 {
				t.Fatalf("expected 2 preview rows, got %+v", preview.Rows)
			}
			if preview.Rows[0].FITID != "fit-buy-1" || preview.Rows[0].Destination != "checking" ||
				preview.Rows[0].Amount.Cents() != -4783 || preview.Rows[0].Status != "matched" ||
				preview.Rows[0].Revision != preview.Rows[0].PreviousRevision ||
				preview.Rows[0].MerchantRule == nil || preview.Rows[0].MerchantRule.ID != "rowan" || preview.Rows[0].MerchantRule.Revision != rowanRule.Revision ||
				len(preview.Rows[0].Allocations) != 1 || preview.Rows[0].Allocations[0].Category != "groceries" || preview.Rows[0].Allocations[0].Amount.Cents() != 4783 {
				t.Fatalf("unexpected preview row 0: %+v", preview.Rows[0])
			}
			if preview.Rows[1].FITID != "visa-coffee-1" || preview.Rows[1].Destination != "visa" ||
				preview.Rows[1].Amount.Cents() != -1007 || preview.Rows[1].Status != "matched" ||
				preview.Rows[1].Revision != preview.Rows[1].PreviousRevision ||
				preview.Rows[1].MerchantRule == nil || preview.Rows[1].MerchantRule.ID != "coffee" || preview.Rows[1].MerchantRule.Revision != coffeeRule.Revision ||
				len(preview.Rows[1].Allocations) != 1 || preview.Rows[1].Allocations[0].Category != "dining" || preview.Rows[1].Allocations[0].Amount.Cents() != 1007 {
				t.Fatalf("unexpected preview row 1: %+v", preview.Rows[1])
			}

			// Verify preview made zero DB mutations.
			spendAfterPreview, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
			if err != nil || !reflect.DeepEqual(spendBefore, spendAfterPreview) {
				t.Fatalf("preview mutated spending: %v", err)
			}

			// AC-2: Atomic apply with pinned revisions.
			applied, err := h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{
				RuleSetRevision:  preview.RuleSetRevision,
				SnapshotRevision: preview.SnapshotRevision,
			})
			if err != nil {
				t.Fatalf("ApplyMerchantRules: %v", err)
			}
			if !applied.Applied || !applied.Ready || applied.AppliedCount != 2 || applied.MatchedCount != 2 ||
				applied.EvaluatedCount != 3 || applied.UnchangedCount != 0 || applied.ConflictCount != 0 || applied.UnmatchedCount != 1 {
				t.Fatalf("unexpected apply summary: %+v", applied)
			}
			for i, row := range applied.Rows {
				if row.Status != "applied" || row.Revision == row.PreviousRevision {
					t.Fatalf("row %d not applied cleanly: %+v", i, row)
				}
			}

			// Fixed quantities after apply.
			monthAfter, err := h.MonthlyBudget(ctx, "2024-01")
			if err != nil {
				t.Fatal(err)
			}
			closeBefore, _ := monthBefore.Closing.Value()
			closeAfter, ok := monthAfter.Closing.Value()
			// Household-wide closing cash includes checking ($488.57) + savings transfer leg (+$100.00) = $588.57.
			if !ok || closeBefore.Cents() != 58857 || closeAfter.Cents() != 58857 {
				t.Fatalf("closing cash changed: before=%v after=%v", closeBefore, closeAfter)
			}
			recs, err := h.BankReconciliations(ctx, "checking")
			if err != nil || len(recs) != 1 {
				t.Fatalf("reconciliation missing: %+v %v", recs, err)
			}
			if diffVal, ok := recs[0].Difference.Value(); !ok || diffVal.Cents() != 0 || recs[0].CurrentDifference != nil {
				t.Fatalf("reconciliation disturbed: %+v", recs[0])
			}
			spendAfter, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
			if err != nil {
				t.Fatal(err)
			}
			if spendBefore.Purchases.Cents() != 26360 || spendAfter.Purchases.Cents() != 26360 || spendAfter.Net.Cents() != 26360 {
				t.Fatalf("total spending changed: before=%+v after=%+v", spendBefore, spendAfter)
			}
			catNet := func(rep planning.CategorySpendingReport, cat string) int64 {
				for _, c := range rep.Categories {
					if c.Category == cat {
						return c.Net.Cents()
					}
				}
				return 0
			}
			if catNet(spendBefore, "") != 6435 || catNet(spendAfter, "") != 645 ||
				catNet(spendAfter, "groceries") != 4783 || catNet(spendAfter, "dining") != 1007 ||
				catNet(spendAfter, "household") != 1925 {
				t.Fatalf("unexpected category shift: before=%+v after=%+v", spendBefore.Categories, spendAfter.Categories)
			}
			for _, p := range spendAfter.Postings {
				if p.FITID == "fit-manual-1" && (p.MerchantRule != nil || len(p.Allocations) != 1 || p.Allocations[0].Category != "household" || p.Allocations[0].Amount.Cents() != 1925) {
					t.Fatalf("manual posting disturbed: %+v", p)
				}
			}

			envAfter, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2024-01-31"})
			if err != nil {
				t.Fatal(err)
			}
			if envBefore.Cash.Cents() != 58857 || envAfter.Cash.Cents() != 58857 || envAfter.CardPaymentReserve.Cents() != 1007 {
				t.Fatalf("envelope cash/reserve disturbed: before=%+v after=%+v", envBefore, envAfter)
			}
			envAvail := func(rep planning.EnvelopeReport, cat string) int64 {
				for _, e := range rep.Categories {
					if e.Category == cat {
						return e.Balance.Cents()
					}
				}
				return 0
			}
			if envAvail(envAfter, "groceries")-envAvail(envBefore, "groceries") != -4783 {
				t.Fatalf("groceries envelope delta = %d, want -4783", envAvail(envAfter, "groceries")-envAvail(envBefore, "groceries"))
			}
			if envAvail(envAfter, "dining")-envAvail(envBefore, "dining") != -1007 {
				t.Fatalf("dining envelope delta = %d, want -1007", envAvail(envAfter, "dining")-envAvail(envBefore, "dining"))
			}

			// BankRegisterChanges emits fit-buy-1.
			regAfter, err := h.BankRegisterChanges(ctx, planning.BankRegisterChangesRequest{
				Destination: "checking",
				Cursor:      &regBefore.Cursor,
			})
			if err != nil {
				t.Fatal(err)
			}
			foundUpsert := false
			for _, u := range regAfter.Upserts {
				p := u.Posting
				if p.FITID == "fit-buy-1" && p.MerchantRule != nil && p.MerchantRule.ID == "rowan" && len(p.Allocations) == 1 && p.Allocations[0].Category == "groceries" && p.Allocations[0].Amount.Cents() == 4783 {
					foundUpsert = true
				}
			}
			if !foundUpsert {
				t.Fatalf("expected fit-buy-1 upsert in register changes: %+v", regAfter.Upserts)
			}

			// Re-importing checking statement still marks fit-buy-1 as duplicate with merchantRule populated.
			reimport, err := h.ImportBankStatement(ctx, checkingStmt)
			if err != nil {
				t.Fatalf("reimport checking: %v", err)
			}
			for _, r := range reimport.Rows {
				if r.FITID == "fit-buy-1" && (r.Status != "duplicate" || r.MerchantRule == nil || r.MerchantRule.ID != "rowan") {
					t.Fatalf("unexpected reimport row for fit-buy-1: %+v", r)
				}
			}

			// Idempotent replay & snapshotRevision continuity.
			secondApply, err := h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{})
			if err != nil {
				t.Fatalf("second apply: %v", err)
			}
			if !secondApply.Applied || secondApply.AppliedCount != 0 || secondApply.MatchedCount != 0 || secondApply.Rows == nil || len(secondApply.Rows) != 0 {
				t.Fatalf("unexpected second apply: %+v", secondApply)
			}
			postPreview, err := h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if applied.SnapshotRevision != postPreview.SnapshotRevision {
				t.Fatalf("snapshotRevision mismatch: apply=%s preview=%s", applied.SnapshotRevision, postPreview.SnapshotRevision)
			}

			// AC-3: Scope modes (rule_attributed, all, and disabled rule non-clearing).
			rowanRule.Category = "supermarket"
			rowanV2, err := h.SaveMerchantRule(ctx, rowanRule)
			if err != nil {
				t.Fatal(err)
			}
			prevAttr, err := h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{Scope: "rule_attributed"})
			if err != nil {
				t.Fatal(err)
			}
			if prevAttr.Scope != "rule_attributed" || prevAttr.MatchedCount != 1 || prevAttr.UnchangedCount != 1 || prevAttr.UnmatchedCount != 1 {
				t.Fatalf("unexpected rule_attributed preview: %+v", prevAttr)
			}
			applyAttr, err := h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{
				Scope:            "rule_attributed",
				RuleSetRevision:  prevAttr.RuleSetRevision,
				SnapshotRevision: prevAttr.SnapshotRevision,
			})
			if err != nil {
				t.Fatal(err)
			}
			if applyAttr.AppliedCount != 1 || applyAttr.UnchangedCount != 1 || len(applyAttr.Rows) != 2 {
				t.Fatalf("unexpected rule_attributed apply: %+v", applyAttr)
			}
			if applyAttr.Rows[0].FITID != "fit-buy-1" || applyAttr.Rows[0].Status != "applied" ||
				applyAttr.Rows[0].PreviousMerchantRule == nil || applyAttr.Rows[0].PreviousMerchantRule.Revision != rowanRule.Revision ||
				applyAttr.Rows[0].MerchantRule == nil || applyAttr.Rows[0].MerchantRule.Revision != rowanV2.Revision ||
				len(applyAttr.Rows[0].PreviousAllocations) != 1 || applyAttr.Rows[0].PreviousAllocations[0].Category != "groceries" ||
				len(applyAttr.Rows[0].Allocations) != 1 || applyAttr.Rows[0].Allocations[0].Category != "supermarket" {
				t.Fatalf("unexpected fit-buy-1 re-attribution: %+v", applyAttr.Rows[0])
			}
			if applyAttr.Rows[1].FITID != "visa-coffee-1" || applyAttr.Rows[1].Status != "unchanged" ||
				applyAttr.Rows[1].Revision != applyAttr.Rows[1].PreviousRevision {
				t.Fatalf("visa-coffee-1 should be unchanged: %+v", applyAttr.Rows[1])
			}

			// Immediate retry with rule_attributed: zero writes.
			retryAttr, err := h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{Scope: "rule_attributed"})
			if err != nil || retryAttr.AppliedCount != 0 || retryAttr.UnchangedCount != 2 {
				t.Fatalf("unexpected rule_attributed retry: %+v %v", retryAttr, err)
			}
			for _, r := range retryAttr.Rows {
				if r.Revision != r.PreviousRevision {
					t.Fatalf("retry bumped revision: %+v", r)
				}
			}

			// Explicit scope: "all" with ruleIds: ["rowan"] overwrites fit-manual-1.
			applyAll, err := h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{
				Scope:   "all",
				RuleIDs: []string{"rowan"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if applyAll.AppliedCount != 1 || applyAll.UnchangedCount != 1 {
				t.Fatalf("unexpected scope=all apply: %+v", applyAll)
			}
			if applyAll.Rows[0].FITID != "fit-buy-1" || applyAll.Rows[0].Status != "unchanged" {
				t.Fatalf("expected fit-buy-1 unchanged under scope=all: %+v", applyAll.Rows[0])
			}
			if applyAll.Rows[1].FITID != "fit-manual-1" || applyAll.Rows[1].Status != "applied" ||
				applyAll.Rows[1].PreviousMerchantRule != nil ||
				len(applyAll.Rows[1].PreviousAllocations) != 1 || applyAll.Rows[1].PreviousAllocations[0].Category != "household" ||
				applyAll.Rows[1].MerchantRule == nil || applyAll.Rows[1].MerchantRule.ID != "rowan" ||
				len(applyAll.Rows[1].Allocations) != 1 || applyAll.Rows[1].Allocations[0].Category != "supermarket" {
				t.Fatalf("expected fit-manual-1 overwritten under scope=all: %+v", applyAll.Rows[1])
			}

			// Disable rowan: rule_attributed does NOT clear existing supermarket allocations.
			rowanV2.Disabled = true
			if _, err = h.SaveMerchantRule(ctx, rowanV2); err != nil {
				t.Fatal(err)
			}
			afterDisable, err := h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{Scope: "rule_attributed"})
			if err != nil {
				t.Fatal(err)
			}
			if afterDisable.AppliedCount != 0 || afterDisable.UnchangedCount != 1 || afterDisable.UnmatchedCount != 3 {
				t.Fatalf("unexpected apply after disabling rowan: %+v", afterDisable)
			}
			spendFinal, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
			if err != nil {
				t.Fatal(err)
			}
			if catNet(spendFinal, "supermarket") != 4783+1925 {
				t.Fatalf("disabling rule cleared existing allocations: %+v", spendFinal.Categories)
			}
		})
	}
}

func TestMerchantRuleRetroactiveFiltersAndSpecialPostings(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Import checking postings across Jan and Feb plus a REPLACE-corrected debit.
	orig := planning.BankStatementRequest{
		Destination: "checking",
		BankID:      "011000015",
		AccountID:   "10001",
		Statement: ofxStatement("011000015", "10001",
			ofxTxn("DEBIT", "20240105", "-21.50", "chk-jan-1", "ROWAN MARKET JAN")+
				ofxTxn("DEBIT", "20240201", "-31.75", "chk-feb-1", "ROWAN MARKET FEB"),
		),
	}
	if _, err = h.ImportBankStatement(ctx, orig); err != nil {
		t.Fatal(err)
	}
	replaceStmt := planning.BankStatementRequest{
		Destination: "checking",
		BankID:      "011000015",
		AccountID:   "10001",
		Statement: ofxStatement("011000015", "10001",
			"<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20240105<TRNAMT>-22.15<FITID>chk-jan-1-corr<CORRECTFITID>chk-jan-1<CORRECTACTION>REPLACE<NAME>ROWAN MARKET JAN CORR</STMTTRN>",
		),
	}
	replacePrev, err := h.PreviewBankStatement(ctx, replaceStmt)
	if err != nil || len(replacePrev.Rows) != 1 || replacePrev.Rows[0].Correction == nil {
		t.Fatalf("preview replace correction: %+v %v", replacePrev, err)
	}
	replaceStmt.ConfirmCorrections = map[string]string{
		"chk-jan-1-corr": replacePrev.Rows[0].Correction.ConfirmationToken,
	}
	if _, err = h.ImportBankStatement(ctx, replaceStmt); err != nil {
		t.Fatal(err)
	}
	if _, err = h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "man-jan-1",
		Destination: "checking",
		Date:        "2024-01-14",
		Payee:       "Rowan Market Manual",
		Amount:      planning.USDFromCents(-1425),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "visa",
		BankID:      "021000021",
		AccountID:   "30003",
		Statement:   ofxCardStatement("30003", ofxTxn("DEBIT", "20240114", "-9.99", "visa-jan-1", "ROWAN MARKET VISA")),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.SaveMerchantRule(ctx, planning.MerchantRule{
		ID:            "rowan",
		PayeeContains: "rowan market",
		Category:      "groceries",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.SaveMerchantRule(ctx, planning.MerchantRule{
		ID:            "other-store",
		PayeeContains: "other store",
		Category:      "misc",
	}); err != nil {
		t.Fatal(err)
	}

	// Destination filter: visa only.
	visaPrev, err := h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{Destination: "visa"})
	if err != nil || visaPrev.EvaluatedCount != 1 || visaPrev.MatchedCount != 1 || visaPrev.Rows[0].FITID != "visa-jan-1" {
		t.Fatalf("visa filter failed: %+v %v", visaPrev, err)
	}

	// RuleIDs filter: other-store matches 0.
	otherPrev, err := h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{RuleIDs: []string{"other-store"}})
	if err != nil || otherPrev.EvaluatedCount != 4 || otherPrev.MatchedCount != 0 || otherPrev.UnmatchedCount != 4 {
		t.Fatalf("ruleIds filter failed: %+v %v", otherPrev, err)
	}

	// Combined filter: checking + Jan date range + ruleIds: ["rowan"].
	janApply, err := h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{
		Destination: "checking",
		FromDate:    "2024-01-01",
		ThroughDate: "2024-01-31",
		RuleIDs:     []string{"rowan"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if janApply.EvaluatedCount != 2 || janApply.AppliedCount != 2 || len(janApply.Rows) != 2 {
		t.Fatalf("combined filter apply failed: %+v", janApply)
	}
	if janApply.Rows[0].FITID != "chk-jan-1" || janApply.Rows[0].CurrentFITID != "chk-jan-1-corr" || janApply.Rows[0].Amount.Cents() != -2215 {
		t.Fatalf("expected REPLACE-corrected row with currentFitId preserved: %+v", janApply.Rows[0])
	}
	if janApply.Rows[1].FITID != "man-jan-1" || janApply.Rows[1].Amount.Cents() != -1425 {
		t.Fatalf("expected manual debit row applied: %+v", janApply.Rows[1])
	}

	// BankCorrectionHistory remains intact.
	hist, err := h.BankCorrectionHistory(ctx, planning.BankCorrectionHistoryRequest{Destination: "checking", FITID: "chk-jan-1"})
	if err != nil || len(hist) != 1 || hist[0].Action != "REPLACE" {
		t.Fatalf("correction history disturbed: %+v %v", hist, err)
	}

	// Out-of-range Feb checking posting and Visa posting remain uncategorized.
	remaining, err := h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{})
	if err != nil || remaining.EvaluatedCount != 2 || remaining.MatchedCount != 2 ||
		remaining.Rows[0].FITID != "visa-jan-1" || remaining.Rows[1].FITID != "chk-feb-1" {
		t.Fatalf("out-of-range postings should remain uncategorized: %+v %v", remaining, err)
	}
}

func TestMerchantRuleRetroactiveConflictRollback(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	if _, err = h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "checking",
		BankID:      "011000015",
		AccountID:   "10001",
		Statement:   ofxStatement("011000015", "10001", ofxTxn("DEBIT", "20240105", "-47.83", "fit-buy-1", "ROWAN MARKET #42")),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "visa",
		BankID:      "021000021",
		AccountID:   "30003",
		Statement:   ofxCardStatement("30003", ofxTxn("DEBIT", "20240114", "-10.07", "visa-coffee-1", "North Star Coffee")),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.SaveMerchantRule(ctx, planning.MerchantRule{ID: "rowan-a", PayeeContains: "rowan", Category: "groceries"}); err != nil {
		t.Fatal(err)
	}
	rowanB, err := h.SaveMerchantRule(ctx, planning.MerchantRule{ID: "rowan-b", PayeeContains: "market", Category: "dining"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.SaveMerchantRule(ctx, planning.MerchantRule{ID: "coffee", PayeeContains: "north star", Category: "dining", Destination: "visa"}); err != nil {
		t.Fatal(err)
	}

	preview, err := h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if preview.Ready || preview.ConflictCount != 1 || preview.MatchedCount != 1 || len(preview.Rows) != 2 {
		t.Fatalf("unexpected conflict preview: %+v", preview)
	}
	if preview.Rows[0].FITID != "fit-buy-1" || preview.Rows[0].Status != "conflict" ||
		!slices.Equal(preview.Rows[0].ConflictingRules, []string{"rowan-a", "rowan-b"}) ||
		preview.Rows[0].Reason == "" {
		t.Fatalf("unexpected conflict row: %+v", preview.Rows[0])
	}
	origVisaRev := preview.Rows[1].PreviousRevision

	// Apply must fail atomically with ErrInvalidInput and zero writes.
	if _, err = h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on conflict, got %v", err)
	}
	afterFail, err := h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{Destination: "visa"})
	if err != nil || afterFail.EvaluatedCount != 1 || afterFail.MatchedCount != 1 || afterFail.Rows[0].PreviousRevision != origVisaRev {
		t.Fatalf("conflict rollback failed; visa posting was mutated: %+v %v", afterFail, err)
	}

	// Narrowing ruleIds resolves the conflict for fit-buy-1.
	narrowed, err := h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{RuleIDs: []string{"rowan-a"}})
	if err != nil || !narrowed.Applied || narrowed.AppliedCount != 1 || narrowed.Rows[0].FITID != "fit-buy-1" {
		t.Fatalf("narrowed apply failed: %+v %v", narrowed, err)
	}

	// Disabling rowan-b also allows full apply to succeed for remaining visa-coffee-1.
	rowanB.Disabled = true
	if _, err = h.SaveMerchantRule(ctx, rowanB); err != nil {
		t.Fatal(err)
	}
	resolved, err := h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{})
	if err != nil || !resolved.Applied || resolved.AppliedCount != 1 || resolved.Rows[0].FITID != "visa-coffee-1" {
		t.Fatalf("resolved apply failed: %+v %v", resolved, err)
	}
}

func TestMerchantRuleRetroactiveConcurrencyAndValidation(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	if _, err = h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "checking",
		BankID:      "011000015",
		AccountID:   "10001",
		Statement: ofxStatement("011000015", "10001",
			ofxTxn("DEBIT", "20240105", "-47.83", "fit-1", "ROWAN MARKET")+
				ofxTxn("DEBIT", "20240106", "-12.00", "fit-2", "ROWAN MARKET"),
		),
	}); err != nil {
		t.Fatal(err)
	}
	man, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "man-1",
		Destination: "checking",
		Date:        "2024-01-07",
		Payee:       "ROWAN MARKET MAN",
		Amount:      planning.USDFromCents(-500),
	})
	if err != nil {
		t.Fatal(err)
	}
	rule, err := h.SaveMerchantRule(ctx, planning.MerchantRule{ID: "rowan", PayeeContains: "rowan", Category: "groceries"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.SaveMerchantRule(ctx, planning.MerchantRule{ID: "off", PayeeContains: "off", Category: "misc", Disabled: true}); err != nil {
		t.Fatal(err)
	}

	preview, err := h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{})
	if err != nil || preview.MatchedCount != 3 {
		t.Fatalf("initial preview: %+v %v", preview, err)
	}

	// 1. Stale ruleSetRevision.
	rule.Category = "food"
	if _, err = h.SaveMerchantRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if _, err = h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{
		RuleSetRevision:  preview.RuleSetRevision,
		SnapshotRevision: preview.SnapshotRevision,
	}); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict for stale ruleSetRevision, got %v", err)
	}

	// 2. Stale snapshotRevision after AttributeBankPosting.
	preview2, err := h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
		Destination: "checking",
		FITID:       "fit-2",
		Revision:    preview2.Rows[1].PreviousRevision,
		Allocations: []planning.PostingAllocation{{Category: "household", Amount: planning.USDFromCents(1200)}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{
		RuleSetRevision:  preview2.RuleSetRevision,
		SnapshotRevision: preview2.SnapshotRevision,
	}); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict after AttributeBankPosting, got %v", err)
	}

	// 2b. Stale snapshotRevision after VoidManualPosting.
	preview3, err := h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{
		ID:          "man-1",
		Destination: "checking",
		Revision:    man.Revision,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.ApplyMerchantRules(ctx, planning.MerchantRuleApplyRequest{
		RuleSetRevision:  preview3.RuleSetRevision,
		SnapshotRevision: preview3.SnapshotRevision,
	}); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict after VoidManualPosting, got %v", err)
	}

	// 3. Invalid inputs return ErrInvalidInput with exact JSON pointers.
	cases := []struct {
		name string
		req  planning.MerchantRuleApplyRequest
		path string
	}{
		{"whitespace destination", planning.MerchantRuleApplyRequest{Destination: " checking "}, "/destination"},
		{"bad fromDate", planning.MerchantRuleApplyRequest{FromDate: "2024-13-01"}, "/fromDate"},
		{"bad throughDate", planning.MerchantRuleApplyRequest{ThroughDate: "not-a-date"}, "/throughDate"},
		{"throughDate < fromDate", planning.MerchantRuleApplyRequest{FromDate: "2024-02-01", ThroughDate: "2024-01-31"}, "/throughDate"},
		{"unknown scope", planning.MerchantRuleApplyRequest{Scope: "bogus"}, "/scope"},
		{"invalid ruleId", planning.MerchantRuleApplyRequest{RuleIDs: []string{"BAD/ID"}}, "/ruleIds"},
		{"duplicate ruleId", planning.MerchantRuleApplyRequest{RuleIDs: []string{"rowan", "rowan"}}, "/ruleIds"},
		{"unknown ruleId", planning.MerchantRuleApplyRequest{RuleIDs: []string{"missing"}}, "/ruleIds"},
		{"disabled ruleId", planning.MerchantRuleApplyRequest{RuleIDs: []string{"off"}}, "/ruleIds"},
	}
	for _, tc := range cases {
		for _, fn := range []struct {
			op   string
			call func() (planning.MerchantRuleApplyResult, error)
		}{
			{"preview", func() (planning.MerchantRuleApplyResult, error) { return h.PreviewMerchantRules(ctx, tc.req) }},
			{"apply", func() (planning.MerchantRuleApplyResult, error) { return h.ApplyMerchantRules(ctx, tc.req) }},
		} {
			if _, err = fn.call(); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("%s (%s): expected ErrInvalidInput, got %v", tc.name, fn.op, err)
			} else if got, ok := contractjson.Pointer(err); !ok || got != tc.path {
				t.Fatalf("%s (%s): pointer = %q (ok=%v), want %q (err=%v)", tc.name, fn.op, got, ok, tc.path, err)
			}
		}
	}

	// Unknown JSON property rejected.
	var q planning.MerchantRuleApplyRequest
	if err = json.Unmarshal([]byte(`{"scope":"uncategorized","extra":true}`), &q); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unknown JSON property, got %v", err)
	}
}

func TestMerchantRuleRetroactiveCLIParity(t *testing.T) {
	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "cli-parity.sqlite")
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "checking",
		BankID:      "011000015",
		AccountID:   "10001",
		Statement:   ofxStatement("011000015", "10001", ofxTxn("DEBIT", "20240105", "-47.83", "fit-buy-1", "ROWAN MARKET #42")),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "visa",
		BankID:      "021000021",
		AccountID:   "30003",
		Statement:   ofxCardStatement("30003", ofxTxn("DEBIT", "20240114", "-10.07", "visa-coffee-1", "North Star Coffee")),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.SaveMerchantRule(ctx, planning.MerchantRule{ID: "rowan", PayeeContains: "rowan market", Category: "groceries"}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.SaveMerchantRule(ctx, planning.MerchantRule{ID: "coffee", PayeeContains: "north star", Category: "dining", Destination: "visa"}); err != nil {
		t.Fatal(err)
	}

	goPrev, err := h.PreviewMerchantRules(ctx, planning.MerchantRuleApplyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}

	cliPrevEnv, err := runCLIJSON(t, db, `{}`, "ops", "preview-merchant-rules")
	if err != nil || cliPrevEnv["ok"] != true {
		t.Fatalf("cli preview failed: %v %+v", err, cliPrevEnv)
	}
	goPrevJSON, _ := json.Marshal(goPrev)
	cliPrevJSON, _ := json.Marshal(cliPrevEnv["result"])
	var goPrevObj, cliPrevObj any
	_ = json.Unmarshal(goPrevJSON, &goPrevObj)
	_ = json.Unmarshal(cliPrevJSON, &cliPrevObj)
	if !reflect.DeepEqual(goPrevObj, cliPrevObj) {
		t.Fatalf("CLI vs Go preview mismatch:\nGo:  %s\nCLI: %s", goPrevJSON, cliPrevJSON)
	}

	// CLI invalid_input and revision_conflict checks.
	badEnv, err := runCLIJSON(t, db, `{"scope":"invalid"}`, "ops", "preview-merchant-rules")
	if err == nil || badEnv["ok"] != false {
		t.Fatalf("expected invalid_input error, got %+v %v", badEnv, err)
	}
	if errObj, _ := badEnv["error"].(map[string]any); errObj["code"] != "invalid_input" || errObj["pointer"] != "/scope" {
		t.Fatalf("unexpected invalid_input envelope: %+v", badEnv)
	}

	staleEnv, err := runCLIJSON(t, db, `{"ruleSetRevision":"stale"}`, "ops", "apply-merchant-rules")
	if err == nil || staleEnv["ok"] != false {
		t.Fatalf("expected revision_conflict error, got %+v %v", staleEnv, err)
	}
	if errObj, _ := staleEnv["error"].(map[string]any); errObj["code"] != "revision_conflict" {
		t.Fatalf("unexpected revision_conflict envelope: %+v", staleEnv)
	}

	// CLI apply with pinned revisions.
	applyReq, _ := json.Marshal(planning.MerchantRuleApplyRequest{
		RuleSetRevision:  goPrev.RuleSetRevision,
		SnapshotRevision: goPrev.SnapshotRevision,
	})
	cliApplyEnv, err := runCLIJSON(t, db, string(applyReq), "ops", "apply-merchant-rules")
	if err != nil || cliApplyEnv["ok"] != true {
		t.Fatalf("cli apply failed: %v %+v", err, cliApplyEnv)
	}
	resObj := cliApplyEnv["result"].(map[string]any)
	if resObj["applied"] != true || resObj["appliedCount"].(float64) != 2 {
		t.Fatalf("unexpected cli apply result: %+v", resObj)
	}
}
