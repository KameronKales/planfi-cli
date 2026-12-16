package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func depositOFX(bankID, acctID, acctType, dtStart, dtEnd, ledgerBal, dtAsOf string, txns ...string) string {
	var b strings.Builder
	b.WriteString("OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n")
	b.WriteString("<OFX>\n")
	b.WriteString("<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>" + dtAsOf + "120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n")
	b.WriteString("<BANKMSGSRSV1><STMTTRNRS><TRNUID>test-1<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n")
	b.WriteString("<STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>" + bankID + "<ACCTID>" + acctID + "<ACCTTYPE>" + acctType + "</BANKACCTFROM>\n")
	b.WriteString("<BANKTRANLIST><DTSTART>" + dtStart + "000000<DTEND>" + dtEnd + "120000\n")
	for _, txn := range txns {
		b.WriteString(txn + "\n")
	}
	b.WriteString("</BANKTRANLIST><LEDGERBAL><BALAMT>" + ledgerBal + "<DTASOF>" + dtAsOf + "120000</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\n")
	return b.String()
}

func cardOFX(acctID, dtStart, dtEnd, ledgerBal, dtAsOf string, txns ...string) string {
	var b strings.Builder
	b.WriteString("OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n")
	b.WriteString("<OFX>\n")
	b.WriteString("<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>" + dtAsOf + "120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n")
	b.WriteString("<CREDITCARDMSGSRSV1><CCSTMTTRNRS><TRNUID>test-cc<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n")
	b.WriteString("<CCSTMTRS><CURDEF>USD<CCACCTFROM><ACCTID>" + acctID + "</CCACCTFROM>\n")
	b.WriteString("<BANKTRANLIST><DTSTART>" + dtStart + "000000<DTEND>" + dtEnd + "120000\n")
	for _, txn := range txns {
		b.WriteString(txn + "\n")
	}
	b.WriteString("</BANKTRANLIST><LEDGERBAL><BALAMT>" + ledgerBal + "<DTASOF>" + dtAsOf + "120000</LEDGERBAL></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>\n")
	return b.String()
}

func ofxTrn(kind, dateCompact, amt, fitID, name string) string {
	return fmt.Sprintf("<STMTTRN><TRNTYPE>%s<DTPOSTED>%s120000<TRNAMT>%s<FITID>%s<NAME>%s</STMTTRN>", kind, dateCompact, amt, fitID, name)
}

func newTestHousehold(t *testing.T) *planning.Household {
	t.Helper()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func mustImportStatement(t *testing.T, ctx context.Context, h *planning.Household, q planning.BankStatementRequest) planning.BankStatementResult {
	t.Helper()
	res, err := h.ImportBankStatement(ctx, q)
	if err != nil {
		t.Fatalf("ImportBankStatement(%s) error: %v", q.Destination, err)
	}
	if !res.Ready {
		t.Fatalf("ImportBankStatement(%s) not ready: %+v", q.Destination, res)
	}
	return res
}

func registerPostingMap(t *testing.T, ctx context.Context, h *planning.Household, destination string) map[string]planning.AttributedBankPosting {
	t.Helper()
	res, err := h.BankRegisterChanges(ctx, planning.BankRegisterChangesRequest{Destination: destination})
	if err != nil {
		t.Fatalf("BankRegisterChanges(%s) error: %v", destination, err)
	}
	out := make(map[string]planning.AttributedBankPosting, len(res.Upserts))
	for _, row := range res.Upserts {
		out[row.Posting.FITID] = row.Posting
	}
	return out
}

// AC-1: Deposit-to-deposit unmatched pair preview & atomic pairing.
func TestBankTransferPairAC1_DepositToDeposit(t *testing.T) {
	ctx := t.Context()
	h := newTestHousehold(t)

	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}

	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "111",
		AccountID:   "CHK-1",
		Destination: "checking",
		Statement: depositOFX("111", "CHK-1", "CHECKING", "20260101", "20260131", "687.55", "20260131",
			ofxTrn("DEBIT", "20260110", "-312.45", "CHK-X1", "Transfer to Savings"),
		),
	})
	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "222",
		AccountID:   "SAV-1",
		Destination: "savings",
		Statement: depositOFX("222", "SAV-1", "SAVINGS", "20260101", "20260131", "312.45", "20260131",
			ofxTrn("CREDIT", "20260112", "312.45", "SAV-X1", "Transfer from Checking"),
		),
	})

	preview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if preview.MaxDayDelta != 5 || preview.UnambiguousCount != 1 || preview.AmbiguousCount != 0 || len(preview.Candidates) != 1 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	cand := preview.Candidates[0]
	if cand.MatchKind != "unmatched-pair" || cand.Status != "unambiguous" || cand.CardPayment || cand.DayDelta != 2 || cand.Amount.Cents() != 31245 {
		t.Fatalf("unexpected candidate: %+v", cand)
	}
	if !strings.HasPrefix(cand.SuggestedTransferID, "pair-2026-01-10-") || len(cand.SuggestedTransferID) != len("pair-2026-01-10-")+8 {
		t.Fatalf("unexpected suggestedTransferId: %q", cand.SuggestedTransferID)
	}
	if cand.Debit.Destination != "checking" || cand.Debit.FITID != "CHK-X1" || cand.Debit.Amount.Cents() != -31245 || cand.Debit.Revision == "" {
		t.Fatalf("unexpected debit leg: %+v", cand.Debit)
	}
	if cand.Credit.Destination != "savings" || cand.Credit.FITID != "SAV-X1" || cand.Credit.Amount.Cents() != 31245 || cand.Credit.Revision == "" {
		t.Fatalf("unexpected credit leg: %+v", cand.Credit)
	}

	paired, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID:  cand.SuggestedTransferID,
			CardPayment: cand.CardPayment,
			Debit: planning.BankTransferPairLegRef{
				Destination: cand.Debit.Destination,
				FITID:       cand.Debit.FITID,
				Revision:    cand.Debit.Revision,
			},
			Credit: planning.BankTransferPairLegRef{
				Destination: cand.Credit.Destination,
				FITID:       cand.Credit.FITID,
				Revision:    cand.Credit.Revision,
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if paired.PairedCount != 1 || len(paired.Transfers) != 1 {
		t.Fatalf("unexpected pair result: %+v", paired)
	}
	tr := paired.Transfers[0]
	if tr.AlreadyPaired || tr.CardPayment || tr.TransferID != cand.SuggestedTransferID || tr.Transfer.Status != "paired" {
		t.Fatalf("unexpected paired transfer: %+v", tr)
	}
	if tr.DebitRevision == cand.Debit.Revision || tr.CreditRevision == cand.Credit.Revision {
		t.Fatalf("expected updated revisions after pairing: got debit=%s credit=%s", tr.DebitRevision, tr.CreditRevision)
	}

	afterPreview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(afterPreview.Candidates) != 0 || afterPreview.UnambiguousCount != 0 || afterPreview.AmbiguousCount != 0 {
		t.Fatalf("expected 0 candidates after pairing, got %+v", afterPreview)
	}

	transfers, err := h.BankTransfers(ctx)
	if err != nil || len(transfers) != 1 || !reflect.DeepEqual(transfers[0], tr.Transfer) {
		t.Fatalf("list-bank-transfers mismatch: got=%+v err=%v want=%+v", transfers, err, tr.Transfer)
	}

	month, err := h.MonthlyBudget(ctx, "2026-01")
	if err != nil {
		t.Fatal(err)
	}
	if month.Expenses.Cents() != 0 || month.Income.Cents() != 0 || month.Transfers.Cents() != 0 {
		t.Fatalf("expected $0.00 expenses/income/transfers in 2026-01, got %+v", month)
	}
}

// AC-2: Credit-card pending-completion parity with examples/card-register.json (and non-round cent case).
func TestBankTransferPairAC2_CardRegisterParity(t *testing.T) {
	ctx := t.Context()

	raw, err := os.ReadFile(filepath.Join("..", "examples", "card-register.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Checking       planning.BankStatementRequest `json:"checking"`
		Card           planning.BankStatementRequest `json:"card"`
		Reconciliation struct {
			Checking planning.BankReconciliationRequest `json:"checking"`
			Card     planning.BankReconciliationRequest `json:"card"`
		} `json:"reconciliation"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}

	// Build baseline household using pre-assigned transfers from examples/card-register.json.
	base := newTestHousehold(t)
	if _, err := base.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := base.MoveCategoryFunds(ctx, planning.CategoryMove{
		ID:     "assign-groceries",
		Date:   "2024-01-01",
		To:     "groceries",
		Amount: planning.USDFromCents(20000),
	}); err != nil {
		t.Fatal(err)
	}
	mustImportStatement(t, ctx, base, fx.Checking)
	mustImportStatement(t, ctx, base, fx.Card)

	// Build post-import pairing household: checking imported WITHOUT transfers, Visa with pending transfer.
	h := newTestHousehold(t)
	if _, err := h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{
		ID:     "assign-groceries",
		Date:   "2024-01-01",
		To:     "groceries",
		Amount: planning.USDFromCents(20000),
	}); err != nil {
		t.Fatal(err)
	}
	checkingWithoutTransfers := fx.Checking
	checkingWithoutTransfers.Transfers = nil
	mustImportStatement(t, ctx, h, checkingWithoutTransfers)
	mustImportStatement(t, ctx, h, fx.Card)

	// Confirm pre-pairing state: cardPaymentReserve is $100.00 and transfer is pending.
	preEnv, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2024-01-31"})
	if err != nil {
		t.Fatal(err)
	}
	if preEnv.CardPaymentReserve.Cents() != 10000 {
		t.Fatalf("expected pre-pairing cardPaymentReserve $100.00, got %s", preEnv.CardPaymentReserve)
	}
	preTransfers, err := h.BankTransfers(ctx)
	if err != nil || len(preTransfers) != 1 || preTransfers[0].Status != "pending" {
		t.Fatalf("expected 1 pending transfer before pairing, got %+v err=%v", preTransfers, err)
	}

	preview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Candidates) != 1 || preview.UnambiguousCount != 1 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	cand := preview.Candidates[0]
	if cand.MatchKind != "pending-completion" || cand.Status != "unambiguous" || !cand.CardPayment || cand.SuggestedTransferID != "payment-jan" {
		t.Fatalf("unexpected candidate: %+v", cand)
	}

	paired, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID:  "payment-jan",
			CardPayment: true,
			Debit: planning.BankTransferPairLegRef{
				Destination: cand.Debit.Destination,
				FITID:       cand.Debit.FITID,
				Revision:    cand.Debit.Revision,
			},
			Credit: planning.BankTransferPairLegRef{
				Destination: cand.Credit.Destination,
				FITID:       cand.Credit.FITID,
				Revision:    cand.Credit.Revision,
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if paired.PairedCount != 1 || !paired.Transfers[0].CardPayment {
		t.Fatalf("unexpected paired result: %+v", paired)
	}
	// Pending credit leg revision must remain untouched.
	if paired.Transfers[0].CreditRevision != cand.Credit.Revision {
		t.Fatalf("pending credit leg revision changed: before=%s after=%s", cand.Credit.Revision, paired.Transfers[0].CreditRevision)
	}
	if paired.Transfers[0].DebitRevision == cand.Debit.Revision {
		t.Fatalf("unclassified debit leg revision did not advance")
	}

	// Compare list-bank-transfers, category-spending, category-envelopes, finish-bank-reconciliation, and forecast-with-accounts.
	gotTransfers, err := h.BankTransfers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantTransfers, err := base.BankTransfers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotTransfers) != 1 || len(wantTransfers) != 1 {
		t.Fatalf("BankTransfers count mismatch: got=%+v want=%+v", gotTransfers, wantTransfers)
	}
	if !reflect.DeepEqual(gotTransfers, wantTransfers) {
		t.Fatalf("BankTransfers mismatch:\ngot:  %+v\nwant: %+v", gotTransfers, wantTransfers)
	}
	if !reflect.DeepEqual(paired.Transfers[0].Transfer, wantTransfers[0]) {
		t.Fatalf("PairBankTransfers returned transfer mismatch:\ngot:  %+v\nwant: %+v", paired.Transfers[0].Transfer, wantTransfers[0])
	}
	if gotTransfers[0].Debit == nil || gotTransfers[0].Debit.StatementClose == nil ||
		gotTransfers[0].Debit.StatementClose.Date != "2024-01-31" ||
		gotTransfers[0].Debit.StatementClose.Amount.Cents() != 92000 {
		t.Fatalf("expected checking debit statementClose 2024-01-31 $920.00, got %+v", gotTransfers[0].Debit)
	}

	gotSpend, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
	if err != nil {
		t.Fatal(err)
	}
	wantSpend, err := base.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
	if err != nil {
		t.Fatal(err)
	}
	if gotSpend.Net.Cents() != 10000 || gotSpend.Net.Cents() != wantSpend.Net.Cents() || !reflect.DeepEqual(gotSpend.Categories, wantSpend.Categories) {
		t.Fatalf("CategorySpending mismatch: got=%+v want=%+v", gotSpend, wantSpend)
	}

	gotEnv, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2024-01-31"})
	if err != nil {
		t.Fatal(err)
	}
	wantEnv, err := base.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2024-01-31"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotEnv, wantEnv) {
		t.Fatalf("CategoryEnvelopes mismatch:\ngot:  %+v\nwant: %+v", gotEnv, wantEnv)
	}
	if gotEnv.Cash.Cents() != 92000 || gotEnv.CardPaymentReserve.Cents() != 2000 || gotEnv.Unassigned.Cents() != 80000 {
		t.Fatalf("unexpected envelope totals: %+v", gotEnv)
	}

	gotRecChk, err := h.FinishBankReconciliation(ctx, fx.Reconciliation.Checking)
	if err != nil {
		t.Fatal(err)
	}
	wantRecChk, err := base.FinishBankReconciliation(ctx, fx.Reconciliation.Checking)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotRecChk, wantRecChk) {
		t.Fatalf("checking reconciliation mismatch:\ngot:  %+v\nwant: %+v", gotRecChk, wantRecChk)
	}
	gotRecCard, err := h.FinishBankReconciliation(ctx, fx.Reconciliation.Card)
	if err != nil {
		t.Fatal(err)
	}
	wantRecCard, err := base.FinishBankReconciliation(ctx, fx.Reconciliation.Card)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotRecCard, wantRecCard) {
		t.Fatalf("card reconciliation mismatch:\ngot:  %+v\nwant: %+v", gotRecCard, wantRecCard)
	}

	// forecast-with-accounts with cardLiabilities.
	planBytes, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	var samplePlan planning.Plan
	if err := json.Unmarshal(planBytes, &samplePlan); err != nil {
		t.Fatal(err)
	}
	samplePlan.Debts = append(samplePlan.Debts, planning.Debt{
		Name:       "visa",
		Balance:    planning.USDFromCents(10000),
		Rate:       0.20,
		MinPayment: planning.USDFromCents(2500),
	})
	for _, hh := range []*planning.Household{base, h} {
		created, err := hh.CreateScenario(ctx, "main", samplePlan)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := hh.UseBudgetCash(ctx, planning.BudgetCashRequest{
			Action:   planning.LinkBudgetCash,
			Scenario: "main",
			Month:    "2024-01",
			Revision: created.Revision,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := hh.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "broker",
				Name:        "Brokerage",
				Owners:      []string{"household"},
				Institution: "Demo",
				Kind:        "brokerage",
				AsOf:        "2024-01-31",
				Balance:     planning.KnownBalance(planning.USDFromCents(3000000)),
			},
		}); err != nil {
			t.Fatal(err)
		}
	}
	invReq := planning.InventoryForecastRequest{
		Scenario:        "main",
		Months:          1,
		CardLiabilities: []planning.CardLiabilitySelection{{Destination: "visa", Date: "2024-01-31"}},
	}
	gotInv, err := h.ForecastWithAccounts(ctx, invReq)
	if err != nil {
		t.Fatal(err)
	}
	wantInv, err := base.ForecastWithAccounts(ctx, invReq)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotInv, wantInv) {
		t.Fatalf("ForecastWithAccounts mismatch:\ngot:  %+v\nwant: %+v", gotInv, wantInv)
	}

	// Non-round cent card payment parity ($83.47).
	h2 := newTestHousehold(t)
	if _, err := h2.SetOpeningCash(ctx, "2026-02-01", planning.USDFromCents(50000), ""); err != nil {
		t.Fatal(err)
	}
	mustImportStatement(t, ctx, h2, planning.BankStatementRequest{
		BankID:      "111",
		AccountID:   "CHK-2",
		Destination: "checking",
		Statement: depositOFX("111", "CHK-2", "CHECKING", "20260201", "20260228", "416.53", "20260228",
			ofxTrn("DEBIT", "20260214", "-83.47", "CHK-CP2", "Card Payment"),
		),
	})
	mustImportStatement(t, ctx, h2, planning.BankStatementRequest{
		BankID:      "cc",
		AccountID:   "CARD-2",
		Destination: "visa",
		Statement: cardOFX("CARD-2", "20260201", "20260228", "-16.53", "20260228",
			ofxTrn("DEBIT", "20260205", "-100.00", "PUR-1", "Market"),
			ofxTrn("CREDIT", "20260216", "83.47", "PAY-2", "Payment"),
		),
		Allocations: map[string][]planning.PostingAllocation{
			"PUR-1": {{Category: "groceries", Amount: planning.USDFromCents(10000)}},
		},
		Transfers: map[string]planning.BankTransferSelection{
			"PAY-2": {ID: "pay-feb-8347", Counterparty: "checking", CardPayment: true},
		},
	})
	p2, err := h2.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil || len(p2.Candidates) != 1 || p2.Candidates[0].Amount.Cents() != 8347 || p2.Candidates[0].DayDelta != 2 {
		t.Fatalf("unexpected non-round preview: %+v err=%v", p2, err)
	}
	res2, err := h2.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID:  "pay-feb-8347",
			CardPayment: true,
			Debit:       planning.BankTransferPairLegRef{Destination: "checking", FITID: "CHK-CP2", Revision: p2.Candidates[0].Debit.Revision},
			Credit:      planning.BankTransferPairLegRef{Destination: "visa", FITID: "PAY-2", Revision: p2.Candidates[0].Credit.Revision},
		}},
	})
	if err != nil || res2.PairedCount != 1 {
		t.Fatalf("unexpected non-round pair result: %+v err=%v", res2, err)
	}
	if res2.Transfers[0].Transfer.Debit == nil || res2.Transfers[0].Transfer.Debit.StatementClose == nil ||
		res2.Transfers[0].Transfer.Debit.StatementClose.Date != "2026-02-28" ||
		res2.Transfers[0].Transfer.Debit.StatementClose.Amount.Cents() != 41653 {
		t.Fatalf("expected non-round checking statementClose 2026-02-28 $416.53, got %+v", res2.Transfers[0].Transfer.Debit)
	}
	env2, err := h2.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-02-28"})
	if err != nil || env2.CardPaymentReserve.Cents() != 1653 {
		t.Fatalf("expected cardPaymentReserve $16.53, got %+v err=%v", env2, err)
	}

	// Unknown historical closes must remain unknown (nil StatementClose), even when
	// another statement has recorded a ledger balance for the same destination.
	h3 := newTestHousehold(t)
	mustImportStatement(t, ctx, h3, planning.BankStatementRequest{
		BankID:      "111",
		AccountID:   "CHK-3",
		Destination: "checking",
		Statement: depositOFX("111", "CHK-3", "CHECKING", "20260301", "20260331", "950.00", "20260331",
			ofxTrn("DEBIT", "20260305", "-50.00", "OTHER-CHK", "Coffee"),
		),
	})
	manDebit, err := h3.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "hist-debit",
		Destination: "checking",
		Date:        "2026-03-10",
		Payee:       "Transfer to Savings",
		Amount:      planning.USDFromCents(-12500),
	})
	if err != nil {
		t.Fatal(err)
	}
	manCredit, err := h3.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "hist-credit",
		Destination: "savings",
		Date:        "2026-03-10",
		Payee:       "Transfer from Checking",
		Amount:      planning.USDFromCents(12500),
	})
	if err != nil {
		t.Fatal(err)
	}
	p3, err := h3.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil || len(p3.Candidates) != 1 {
		t.Fatalf("expected 1 manual pair candidate, got %+v err=%v", p3, err)
	}
	res3, err := h3.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID: p3.Candidates[0].SuggestedTransferID,
			Debit:      planning.BankTransferPairLegRef{Destination: "checking", FITID: manDebit.FITID, Revision: manDebit.Revision},
			Credit:     planning.BankTransferPairLegRef{Destination: "savings", FITID: manCredit.FITID, Revision: manCredit.Revision},
		}},
	})
	if err != nil || res3.PairedCount != 1 {
		t.Fatalf("manual pair failed: %+v err=%v", res3, err)
	}
	if res3.Transfers[0].Transfer.Debit.StatementClose != nil || res3.Transfers[0].Transfer.Credit.StatementClose != nil {
		t.Fatalf("expected unknown statementClose to remain nil, got %+v", res3.Transfers[0].Transfer)
	}
	tr3, err := h3.BankTransfers(ctx)
	if err != nil || len(tr3) != 1 || tr3[0].Debit.StatementClose != nil || tr3[0].Credit.StatementClose != nil {
		t.Fatalf("expected stored unknown statementClose to remain nil, got %+v err=%v", tr3, err)
	}
}

// AC-3: Date-window boundary & maxDayDelta: 0 observability.
func TestBankTransferPairAC3_DateWindowAndZeroDelta(t *testing.T) {
	ctx := t.Context()
	h := newTestHousehold(t)

	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "111",
		AccountID:   "CHK-1",
		Destination: "checking",
		Statement: depositOFX("111", "CHK-1", "CHECKING", "20260101", "20260131", "900.00", "20260131",
			ofxTrn("DEBIT", "20260110", "-50.00", "D-6DAY", "Transfer 6d"),
			ofxTrn("DEBIT", "20260120", "-75.00", "D-0DAY", "Transfer same day"),
		),
	})
	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "222",
		AccountID:   "SAV-1",
		Destination: "savings",
		Statement: depositOFX("222", "SAV-1", "SAVINGS", "20260101", "20260131", "125.00", "20260131",
			ofxTrn("CREDIT", "20260116", "50.00", "C-6DAY", "Transfer 6d"),
			ofxTrn("CREDIT", "20260120", "75.00", "C-0DAY", "Transfer same day"),
		),
	})

	// Default maxDayDelta=5: finds only same-day pair, not 6-day pair.
	def, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if def.MaxDayDelta != 5 || len(def.Candidates) != 1 || def.Candidates[0].Debit.FITID != "D-0DAY" {
		t.Fatalf("unexpected default preview: %+v", def)
	}

	// maxDayDelta=6: finds both pairs.
	six, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{MaxDayDelta: intPtr(6)})
	if err != nil {
		t.Fatal(err)
	}
	if six.MaxDayDelta != 6 || len(six.Candidates) != 2 || six.Candidates[0].DayDelta != 6 || six.Candidates[1].DayDelta != 0 {
		t.Fatalf("unexpected maxDayDelta=6 preview: %+v", six)
	}

	// maxDayDelta=0: observable zero (never falls back to 5).
	zero, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{MaxDayDelta: intPtr(0)})
	if err != nil {
		t.Fatal(err)
	}
	if zero.MaxDayDelta != 0 || len(zero.Candidates) != 1 || zero.Candidates[0].DayDelta != 0 {
		t.Fatalf("unexpected maxDayDelta=0 preview: %+v", zero)
	}

	// Out-of-range maxDayDelta rejected.
	for _, bad := range []int{-1, 31} {
		_, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{MaxDayDelta: intPtr(bad)})
		if !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("maxDayDelta=%d: expected ErrInvalidInput, got %v", bad, err)
		}
		if ptr, ok := planning.InputPointer(err); !ok || ptr != "/maxDayDelta" {
			t.Fatalf("maxDayDelta=%d: expected /maxDayDelta pointer, got %q (%v)", bad, ptr, err)
		}
	}

	// Date & destination filter validation.
	if _, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{StartDate: "2026-01-20", EndDate: "2026-01-10"}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for reversed dates, got %v", err)
	}
	if _, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{Destinations: []string{" checking "}}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for padded destination, got %v", err)
	}
}

// AC-4: Ambiguous same-amount candidates & explicit disambiguation.
func TestBankTransferPairAC4_AmbiguousDisambiguation(t *testing.T) {
	ctx := t.Context()
	h := newTestHousehold(t)

	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "111",
		AccountID:   "CHK-1",
		Destination: "checking",
		Statement: depositOFX("111", "CHK-1", "CHECKING", "20260101", "20260131", "800.00", "20260131",
			ofxTrn("DEBIT", "20260110", "-100.00", "D1", "Transfer 1"),
			ofxTrn("DEBIT", "20260111", "-100.00", "D2", "Transfer 2"),
		),
	})
	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "222",
		AccountID:   "SAV-1",
		Destination: "savings",
		Statement: depositOFX("222", "SAV-1", "SAVINGS", "20260101", "20260131", "100.00", "20260131",
			ofxTrn("CREDIT", "20260110", "100.00", "C1", "Transfer in"),
		),
	})

	preview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if preview.UnambiguousCount != 0 || preview.AmbiguousCount != 2 || len(preview.Candidates) != 2 {
		t.Fatalf("expected 2 ambiguous candidates, got %+v", preview)
	}
	for _, c := range preview.Candidates {
		if c.Status != "ambiguous" {
			t.Fatalf("expected ambiguous status, got %+v", c)
		}
	}

	c0 := preview.Candidates[0]
	if c0.Debit.FITID != "D1" || c0.Credit.FITID != "C1" {
		t.Fatalf("unexpected ordering: %+v", preview.Candidates)
	}
	if _, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID: c0.SuggestedTransferID,
			Debit:      planning.BankTransferPairLegRef{Destination: c0.Debit.Destination, FITID: c0.Debit.FITID, Revision: c0.Debit.Revision},
			Credit:     planning.BankTransferPairLegRef{Destination: c0.Credit.Destination, FITID: c0.Credit.FITID, Revision: c0.Credit.Revision},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	after, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Candidates) != 0 || after.UnambiguousCount != 0 || after.AmbiguousCount != 0 {
		t.Fatalf("expected 0 candidates after disambiguation, got %+v", after)
	}
}

// AC-5: Exclusions & merchant-rule auto-attribution clearing.
func TestBankTransferPairAC5_ExclusionsAndMerchantRuleClearing(t *testing.T) {
	ctx := t.Context()
	h := newTestHousehold(t)

	// 1. Save a merchant rule that matches "AutoSave Transfer".
	if _, err := h.SaveMerchantRule(ctx, planning.MerchantRule{
		ID:            "rule-autosave",
		PayeeContains: "AutoSave Transfer",
		Category:      "misc",
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Save a scheduled expense for schedule-matched exclusion.
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "rent-bill",
		Name:      "Rent",
		Kind:      planning.Expense,
		Frequency: planning.Once,
		StartDate: "2026-01-05",
		Amount:    planning.USDFromCents(4000),
	}, ""); err != nil {
		t.Fatal(err)
	}

	// 3. Import checking debits covering every excluded state plus one rule-attributed row:
	// - SCH-D1:  -$40.00 (matched to schedule -> MUST be excluded)
	// - RULE-D1: -$60.00 (matched by merchant rule -> MUST be eligible and cleared on pair)
	// - MAN-D1:  -$70.00 (manually attributed -> MUST be excluded)
	// - CORR-D1: -$52.00 (replaced by OFX correction -> MUST be excluded)
	// - LOAN-D1: -$120.00 (linked to lender loan -> MUST be excluded)
	// - NAT-D1:  -$85.00 (linked to native-currency transfer -> MUST be excluded)
	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "111",
		AccountID:   "CHK-1",
		Destination: "checking",
		Statement: depositOFX("111", "CHK-1", "CHECKING", "20260101", "20260131", "573.00", "20260131",
			ofxTrn("DEBIT", "20260105", "-40.00", "SCH-D1", "Rent"),
			ofxTrn("DEBIT", "20260106", "-60.00", "RULE-D1", "AutoSave Transfer"),
			ofxTrn("DEBIT", "20260107", "-70.00", "MAN-D1", "Manual Purchase"),
			ofxTrn("DEBIT", "20260109", "-52.00", "CORR-D1", "Corrected Debit"),
			ofxTrn("DEBIT", "20260110", "-120.00", "LOAN-D1", "Loan Servicer"),
			ofxTrn("DEBIT", "20260111", "-85.00", "NAT-D1", "FX Wire"),
		),
		Matches: map[string]string{
			"SCH-D1": "rent-bill",
		},
		Allocations: map[string][]planning.PostingAllocation{
			"MAN-D1": {{Category: "groceries", Amount: planning.USDFromCents(7000)}},
		},
	})

	// 4a. Apply an OFX REPLACE correction to CORR-D1 so LastCorrectionID != "".
	corrStmt := depositOFX("111", "CHK-1", "CHECKING", "20260101", "20260131", "573.00", "20260131",
		`<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260109120000<TRNAMT>-52.00<FITID>CORR-FIX<CORRECTFITID>CORR-D1<CORRECTACTION>REPLACE<NAME>Corrected Debit v2</STMTTRN>`,
	)
	corrPrev, err := h.PreviewBankStatement(ctx, planning.BankStatementRequest{
		BankID: "111", AccountID: "CHK-1", Destination: "checking", Statement: corrStmt,
	})
	if err != nil || len(corrPrev.Rows) != 1 || corrPrev.Rows[0].Correction == nil || corrPrev.Rows[0].Correction.ConfirmationToken == "" {
		t.Fatalf("expected correction preview token, got %+v err=%v", corrPrev, err)
	}
	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:             "111",
		AccountID:          "CHK-1",
		Destination:        "checking",
		Statement:          corrStmt,
		ConfirmCorrections: map[string]string{"CORR-FIX": corrPrev.Rows[0].Correction.ConfirmationToken},
	})

	// 4b. Link LOAN-D1 to a saved lender loan so LoanPayment != nil.
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID: "auto-loan", Date: "2026-01-01", Principal: planning.USDFromCents(500000),
	}); err != nil {
		t.Fatal(err)
	}
	chkRowsBeforeLoan := registerPostingMap(t, ctx, h, "checking")
	if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
		LoanID:      "auto-loan",
		Destination: "checking",
		FITID:       "LOAN-D1",
		Revision:    chkRowsBeforeLoan["LOAN-D1"].Revision,
		Principal:   planning.USDFromCents(10000),
		Interest:    planning.USDFromCents(2000),
	}); err != nil {
		t.Fatal(err)
	}

	// 4c. Link NAT-D1 to a native-currency EUR transfer so NativeTransferID != "".
	eurReceived := planning.CurrencyAmount{Currency: "EUR", Amount: "78.00"}
	if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
		Accounts: []planning.CurrencyAccount{{
			ID: "eu-cash", Date: "2026-01-01", Opening: planning.CurrencyAmount{Currency: "EUR", Amount: "0.00"},
		}},
		Postings: []planning.CurrencyPosting{{
			ID:       "fx-wire-1",
			Date:     "2026-01-11",
			Account:  "checking",
			Kind:     "transfer",
			To:       "eu-cash",
			Amount:   planning.CurrencyAmount{Currency: "USD", Amount: "85.00"},
			Received: &eurReceived,
			BankLeg:  &planning.CurrencyBankLeg{FITID: "NAT-D1", Date: "2026-01-11"},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	// 4d. Voided manual posting (-$90.00, FITID "void-1").
	voided, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "void-1",
		Destination: "checking",
		Date:        "2026-01-08",
		Payee:       "Voided Transfer",
		Amount:      planning.USDFromCents(-9000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.VoidManualPosting(ctx, planning.VoidManualPostingRequest{
		ID:          "void-1",
		Destination: "checking",
		Revision:    voided.Revision,
	}); err != nil {
		t.Fatal(err)
	}

	// 5. Corresponding credits on savings for every debit above.
	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "222",
		AccountID:   "SAV-1",
		Destination: "savings",
		Statement: depositOFX("222", "SAV-1", "SAVINGS", "20260101", "20260131", "517.00", "20260131",
			ofxTrn("CREDIT", "20260105", "40.00", "SCH-C1", "Counter 40"),
			ofxTrn("CREDIT", "20260106", "60.00", "RULE-C1", "Counter 60"),
			ofxTrn("CREDIT", "20260107", "70.00", "MAN-C1", "Counter 70"),
			ofxTrn("CREDIT", "20260108", "90.00", "VOID-C1", "Counter 90"),
			ofxTrn("CREDIT", "20260109", "52.00", "CORR-C1", "Counter 52"),
			ofxTrn("CREDIT", "20260110", "120.00", "LOAN-C1", "Counter 120"),
			ofxTrn("CREDIT", "20260111", "85.00", "NAT-C1", "Counter 85"),
		),
	})

	// Preview must surface ONLY the merchant-rule auto-attributed debit (RULE-D1 / RULE-C1).
	preview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Candidates) != 1 {
		t.Fatalf("expected exactly 1 eligible candidate, got %+v", preview.Candidates)
	}
	cand := preview.Candidates[0]
	if cand.Debit.FITID != "RULE-D1" || cand.Credit.FITID != "RULE-C1" || cand.Debit.MerchantRuleID != "rule-autosave" {
		t.Fatalf("unexpected candidate: %+v", cand)
	}

	// Snapshot saved state before submitting excluded legs with real IDs and revisions.
	chkBefore := registerPostingMap(t, ctx, h, "checking")
	savBefore := registerPostingMap(t, ctx, h, "savings")

	// Submitting the voided posting's real FITID ("void-1") and revision with valid opposite leg returns ErrNotFound.
	if _, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID: "bad-void",
			Debit:      planning.BankTransferPairLegRef{Destination: "checking", FITID: voided.FITID, Revision: voided.Revision},
			Credit:     planning.BankTransferPairLegRef{Destination: "savings", FITID: "VOID-C1", Revision: savBefore["VOID-C1"].Revision},
		}},
	}); !errors.Is(err, household.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for voided posting %q, got %v", voided.FITID, err)
	}

	// Submitting each active excluded posting with its real FITID, real revision, and valid opposite leg fails with ErrInvalidInput.
	excludedPairs := []struct {
		name      string
		debitID   string
		creditID  string
		wantInErr string
	}{
		{"schedule-matched", "SCH-D1", "SCH-C1", "schedule"},
		{"manually-attributed", "MAN-D1", "MAN-C1", "manually attributed"},
		{"corrected", "CORR-D1", "CORR-C1", "corrected"},
		{"loan-linked", "LOAN-D1", "LOAN-C1", "loan"},
		{"native-currency", "NAT-D1", "NAT-C1", "native-currency"},
	}
	for _, tc := range excludedPairs {
		t.Run("reject-"+tc.name, func(t *testing.T) {
			dRow, ok := chkBefore[tc.debitID]
			if !ok || dRow.Revision == "" {
				t.Fatalf("missing checking row %s", tc.debitID)
			}
			cRow, ok := savBefore[tc.creditID]
			if !ok || cRow.Revision == "" {
				t.Fatalf("missing savings row %s", tc.creditID)
			}
			_, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
				Pairs: []planning.BankTransferPairInstruction{{
					TransferID: "bad-" + tc.name,
					Debit:      planning.BankTransferPairLegRef{Destination: "checking", FITID: dRow.FITID, Revision: dRow.Revision},
					Credit:     planning.BankTransferPairLegRef{Destination: "savings", FITID: cRow.FITID, Revision: cRow.Revision},
				}},
			})
			if !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), tc.wantInErr) {
				t.Fatalf("%s: expected ErrInvalidInput containing %q, got %v", tc.name, tc.wantInErr, err)
			}
		})
	}

	// Verify zero writes occurred after all excluded pairing attempts.
	if tr, err := h.BankTransfers(ctx); err != nil || len(tr) != 0 {
		t.Fatalf("expected 0 transfers after rejected excluded pairs, got %+v err=%v", tr, err)
	}
	if !reflect.DeepEqual(registerPostingMap(t, ctx, h, "checking"), chkBefore) {
		t.Fatalf("checking register mutated after rejected excluded pairs")
	}
	if !reflect.DeepEqual(registerPostingMap(t, ctx, h, "savings"), savBefore) {
		t.Fatalf("savings register mutated after rejected excluded pairs")
	}

	// Pair the rule-attributed debit cleanly and verify rule allocations are cleared.
	if _, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID: cand.SuggestedTransferID,
			Debit:      planning.BankTransferPairLegRef{Destination: cand.Debit.Destination, FITID: cand.Debit.FITID, Revision: cand.Debit.Revision},
			Credit:     planning.BankTransferPairLegRef{Destination: cand.Credit.Destination, FITID: cand.Credit.FITID, Revision: cand.Credit.Revision},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	// After pairing, "misc" category spending from RULE-D1 must be gone; remaining spending is
	// SCH-D1 ($40.00 uncategorized) + MAN-D1 ($70.00 groceries) + CORR-D1 ($52.00 uncategorized) + LOAN-D1 ($20.00 interest) = $182.00.
	afterSpend, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
	if err != nil {
		t.Fatal(err)
	}
	if afterSpend.Net.Cents() != 18200 {
		t.Fatalf("expected $182.00 net spending after clearing rule-attributed transfer, got %s (%+v)", afterSpend.Net, afterSpend)
	}
	for _, c := range afterSpend.Categories {
		if c.Category == "misc" {
			t.Fatalf("expected misc category from merchant rule to be cleared, got %+v", afterSpend.Categories)
		}
	}
	for _, p := range afterSpend.Postings {
		if p.FITID == "RULE-D1" {
			if p.Kind != "owned-transfer" || p.MerchantRule != nil || len(p.Allocations) != 0 {
				t.Fatalf("expected RULE-D1 to be cleared owned-transfer, got %+v", p)
			}
		}
	}
}

// AC-6: Reconciled statement & re-import invariance.
func TestBankTransferPairAC6_ReconciledAndReimportInvariance(t *testing.T) {
	ctx := t.Context()
	h := newTestHousehold(t)

	raw, err := os.ReadFile(filepath.Join("..", "examples", "card-register.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Checking       planning.BankStatementRequest `json:"checking"`
		Card           planning.BankStatementRequest `json:"card"`
		Reconciliation struct {
			Checking planning.BankReconciliationRequest `json:"checking"`
			Card     planning.BankReconciliationRequest `json:"card"`
		} `json:"reconciliation"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}

	chkReq := fx.Checking
	chkReq.Transfers = nil
	mustImportStatement(t, ctx, h, chkReq)
	mustImportStatement(t, ctx, h, fx.Card)

	// Reconcile both accounts BEFORE pairing.
	if rec, err := h.FinishBankReconciliation(ctx, fx.Reconciliation.Checking); err != nil || rec.Status != "reconciled" {
		t.Fatalf("checking reconciliation failed: %+v err=%v", rec, err)
	}
	if rec, err := h.FinishBankReconciliation(ctx, fx.Reconciliation.Card); err != nil || rec.Status != "reconciled" {
		t.Fatalf("card reconciliation failed: %+v err=%v", rec, err)
	}

	preview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil || len(preview.Candidates) != 1 {
		t.Fatalf("preview failed: %+v err=%v", preview, err)
	}
	cand := preview.Candidates[0]
	if _, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID:  cand.SuggestedTransferID,
			CardPayment: true,
			Debit:       planning.BankTransferPairLegRef{Destination: cand.Debit.Destination, FITID: cand.Debit.FITID, Revision: cand.Debit.Revision},
			Credit:      planning.BankTransferPairLegRef{Destination: cand.Credit.Destination, FITID: cand.Credit.FITID, Revision: cand.Credit.Revision},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	// Completed reconciliation receipts remain reconciled with Difference == $0.00 and zero CorrectionIDs.
	for _, dest := range []string{"checking", "visa"} {
		recs, err := h.BankReconciliations(ctx, dest)
		if err != nil || len(recs) != 1 {
			t.Fatalf("BankReconciliations(%s): %+v err=%v", dest, recs, err)
		}
		if diff, ok := recs[0].Difference.Value(); recs[0].Status != "reconciled" || !ok || diff.Cents() != 0 || len(recs[0].CorrectionIDs) != 0 {
			t.Fatalf("reconciliation receipt drifted for %s: %+v", dest, recs[0])
		}
	}

	// Re-importing both original statements returns Ready: true and status: "duplicate" on all rows.
	for _, req := range []planning.BankStatementRequest{chkReq, fx.Card} {
		prev, err := h.PreviewBankStatement(ctx, req)
		if err != nil || !prev.Ready {
			t.Fatalf("re-preview %s failed: %+v err=%v", req.Destination, prev, err)
		}
		for _, r := range prev.Rows {
			if r.Status != "duplicate" {
				t.Fatalf("expected duplicate on re-preview %s row %s, got %+v", req.Destination, r.FITID, r)
			}
		}
		imp, err := h.ImportBankStatement(ctx, req)
		if err != nil || !imp.Ready {
			t.Fatalf("re-import %s failed: %+v err=%v", req.Destination, imp, err)
		}
		for _, r := range imp.Rows {
			if r.Status != "duplicate" {
				t.Fatalf("expected duplicate on re-import %s row %s, got %+v", req.Destination, r.FITID, r)
			}
		}
	}

	// Explicit "separate" choice on initial import remains duplicate-safe on replay
	// after pairing, while a conflicting actual schedule selection is still rejected.
	hSep := newTestHousehold(t)
	sepChk := fx.Checking
	sepChk.Transfers = nil
	sepChk.Matches = map[string]string{"CP1": "separate"}
	mustImportStatement(t, ctx, hSep, sepChk)
	mustImportStatement(t, ctx, hSep, fx.Card)

	sepPrev, err := hSep.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil || len(sepPrev.Candidates) != 1 {
		t.Fatalf("expected 1 candidate after explicit separate import, got %+v err=%v", sepPrev, err)
	}
	sc := sepPrev.Candidates[0]
	if _, err := hSep.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID:  sc.SuggestedTransferID,
			CardPayment: true,
			Debit:       planning.BankTransferPairLegRef{Destination: sc.Debit.Destination, FITID: sc.Debit.FITID, Revision: sc.Debit.Revision},
			Credit:      planning.BankTransferPairLegRef{Destination: sc.Credit.Destination, FITID: sc.Credit.FITID, Revision: sc.Credit.Revision},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	// Replaying the identical explicit "separate" checking request succeeds as duplicate on preview and import.
	repPrev, err := hSep.PreviewBankStatement(ctx, sepChk)
	if err != nil || !repPrev.Ready || len(repPrev.Rows) != 1 || repPrev.Rows[0].Status != "duplicate" {
		t.Fatalf("expected duplicate on explicit separate re-preview, got %+v err=%v", repPrev, err)
	}
	repImp, err := hSep.ImportBankStatement(ctx, sepChk)
	if err != nil || !repImp.Ready || len(repImp.Rows) != 1 || repImp.Rows[0].Status != "duplicate" {
		t.Fatalf("expected duplicate on explicit separate re-import, got %+v err=%v", repImp, err)
	}

	// Replaying with a conflicting actual schedule selection is rejected on both preview and import.
	badSched := fx.Checking
	badSched.Transfers = nil
	badSched.Matches = map[string]string{"CP1": "rent"}
	badPrev, err := hSep.PreviewBankStatement(ctx, badSched)
	if err != nil || badPrev.Ready || len(badPrev.Rows) != 1 || badPrev.Rows[0].Status != "conflict" {
		t.Fatalf("expected conflict on schedule replay preview, got %+v err=%v", badPrev, err)
	}
	if _, err := hSep.ImportBankStatement(ctx, badSched); err == nil {
		t.Fatalf("expected error on conflicting schedule replay import")
	}

	// Replaying with both transfers and matches: separate is also rejected on preview and import.
	bothSel := fx.Checking
	bothSel.Matches = map[string]string{"CP1": "separate"}
	bothPrev, err := hSep.PreviewBankStatement(ctx, bothSel)
	if err != nil || bothPrev.Ready || len(bothPrev.Rows) != 1 || bothPrev.Rows[0].Status != "conflict" {
		t.Fatalf("expected conflict when combining transfers and matches on replay preview, got %+v err=%v", bothPrev, err)
	}
	if _, err := hSep.ImportBankStatement(ctx, bothSel); err == nil {
		t.Fatalf("expected error when combining transfers and matches on replay import")
	}
}

// AC-7: Optimistic concurrency, atomic batch rollback & idempotent retry.
func TestBankTransferPairAC7_ConcurrencyAtomicRollbackAndIdempotency(t *testing.T) {
	ctx := t.Context()
	h := newTestHousehold(t)

	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "111",
		AccountID:   "CHK-1",
		Destination: "checking",
		Statement: depositOFX("111", "CHK-1", "CHECKING", "20260101", "20260131", "700.00", "20260131",
			ofxTrn("DEBIT", "20260110", "-100.00", "D1", "Transfer 1"),
			ofxTrn("DEBIT", "20260115", "-200.00", "D2", "Transfer 2"),
		),
	})
	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "222",
		AccountID:   "SAV-1",
		Destination: "savings",
		Statement: depositOFX("222", "SAV-1", "SAVINGS", "20260101", "20260131", "300.00", "20260131",
			ofxTrn("CREDIT", "20260110", "100.00", "C1", "Transfer 1"),
			ofxTrn("CREDIT", "20260115", "200.00", "C2", "Transfer 2"),
		),
	})

	preview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil || len(preview.Candidates) != 2 {
		t.Fatalf("expected 2 candidates, got %+v err=%v", preview, err)
	}
	p1, p2 := preview.Candidates[0], preview.Candidates[1]

	// (a) Batch [P1, P2] where P2 has a stale revision -> ErrRevisionConflict and P1 not persisted.
	_, err = h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{
			{
				TransferID: p1.SuggestedTransferID,
				Debit:      planning.BankTransferPairLegRef{Destination: p1.Debit.Destination, FITID: p1.Debit.FITID, Revision: p1.Debit.Revision},
				Credit:     planning.BankTransferPairLegRef{Destination: p1.Credit.Destination, FITID: p1.Credit.FITID, Revision: p1.Credit.Revision},
			},
			{
				TransferID: p2.SuggestedTransferID,
				Debit:      planning.BankTransferPairLegRef{Destination: p2.Debit.Destination, FITID: p2.Debit.FITID, Revision: "stale-rev"},
				Credit:     planning.BankTransferPairLegRef{Destination: p2.Credit.Destination, FITID: p2.Credit.FITID, Revision: p2.Credit.Revision},
			},
		},
	})
	if !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict, got %v", err)
	}
	stillPending, err := h.BankTransfers(ctx)
	if err != nil || len(stillPending) != 0 {
		t.Fatalf("expected zero partial writes after failed batch, got %+v err=%v", stillPending, err)
	}

	// (b) Submit valid [P1, P2] -> pairedCount: 2.
	batchRes, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{
			{
				TransferID: p1.SuggestedTransferID,
				Debit:      planning.BankTransferPairLegRef{Destination: p1.Debit.Destination, FITID: p1.Debit.FITID, Revision: p1.Debit.Revision},
				Credit:     planning.BankTransferPairLegRef{Destination: p1.Credit.Destination, FITID: p1.Credit.FITID, Revision: p1.Credit.Revision},
			},
			{
				TransferID: p2.SuggestedTransferID,
				Debit:      planning.BankTransferPairLegRef{Destination: p2.Debit.Destination, FITID: p2.Debit.FITID, Revision: p2.Debit.Revision},
				Credit:     planning.BankTransferPairLegRef{Destination: p2.Credit.Destination, FITID: p2.Credit.FITID, Revision: p2.Credit.Revision},
			},
		},
	})
	if err != nil || batchRes.PairedCount != 2 || len(batchRes.Transfers) != 2 {
		t.Fatalf("expected pairedCount=2, got %+v err=%v", batchRes, err)
	}

	// (c) Re-submit P1 with its updated revisions -> pairedCount: 0, alreadyPaired: true.
	retryRes, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID: p1.SuggestedTransferID,
			Debit:      planning.BankTransferPairLegRef{Destination: p1.Debit.Destination, FITID: p1.Debit.FITID, Revision: batchRes.Transfers[0].DebitRevision},
			Credit:     planning.BankTransferPairLegRef{Destination: p1.Credit.Destination, FITID: p1.Credit.FITID, Revision: batchRes.Transfers[0].CreditRevision},
		}},
	})
	if err != nil || retryRes.PairedCount != 0 || len(retryRes.Transfers) != 1 || !retryRes.Transfers[0].AlreadyPaired {
		t.Fatalf("expected idempotent alreadyPaired response, got %+v err=%v", retryRes, err)
	}
}

// AC-8: Invalid request & card-payment flag guards.
func TestBankTransferPairAC8_InvalidRequestGuards(t *testing.T) {
	ctx := t.Context()
	h := newTestHousehold(t)

	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "111",
		AccountID:   "CHK-1",
		Destination: "checking",
		Statement: depositOFX("111", "CHK-1", "CHECKING", "20260101", "20260131", "850.00", "20260131",
			ofxTrn("DEBIT", "20260110", "-100.00", "CHK-D1", "Transfer 1"),
			ofxTrn("DEBIT", "20260111", "-50.00", "CHK-D2", "Card Pay"),
		),
	})
	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "222",
		AccountID:   "SAV-1",
		Destination: "savings",
		Statement: depositOFX("222", "SAV-1", "SAVINGS", "20260101", "20260131", "150.00", "20260131",
			ofxTrn("CREDIT", "20260110", "100.00", "SAV-C1", "Transfer 1"),
			ofxTrn("CREDIT", "20260105", "50.00", "SAV-C2", "Transfer 2"),
		),
	})
	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "cc",
		AccountID:   "CARD-1",
		Destination: "visa",
		Statement: cardOFX("CARD-1", "20260101", "20260131", "-50.00", "20260131",
			ofxTrn("DEBIT", "20260105", "-50.00", "CC-D1", "Store"),
			ofxTrn("DEBIT", "20260106", "-50.00", "CC-D2", "Unallocated Card Charge"),
			ofxTrn("CREDIT", "20260111", "50.00", "CC-C1", "Payment"),
		),
		Allocations: map[string][]planning.PostingAllocation{
			"CC-D1": {{Category: "groceries", Amount: planning.USDFromCents(5000)}},
		},
		Transfers: map[string]planning.BankTransferSelection{
			"CC-C1": {ID: "pending-card-1", Counterparty: "checking", CardPayment: true},
		},
	})

	preview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil || len(preview.Candidates) != 2 {
		t.Fatalf("expected 2 candidates, got %+v err=%v", preview, err)
	}
	dep := preview.Candidates[0]  // CHK-D1 -> SAV-C1
	card := preview.Candidates[1] // CHK-D2 -> CC-C1

	chkBefore := registerPostingMap(t, ctx, h, "checking")
	savBefore := registerPostingMap(t, ctx, h, "savings")
	visaBefore := registerPostingMap(t, ctx, h, "visa")
	transfersBefore, err := h.BankTransfers(ctx)
	if err != nil {
		t.Fatal(err)
	}

	badCases := []struct {
		name string
		req  planning.PairBankTransfersRequest
	}{
		{
			name: "empty pairs",
			req:  planning.PairBankTransfersRequest{},
		},
		{
			name: "same destination",
			req: planning.PairBankTransfersRequest{Pairs: []planning.BankTransferPairInstruction{{
				TransferID: "t1",
				Debit:      planning.BankTransferPairLegRef{Destination: "checking", FITID: "CHK-D1", Revision: dep.Debit.Revision},
				Credit:     planning.BankTransferPairLegRef{Destination: "checking", FITID: "CHK-D2", Revision: card.Debit.Revision},
			}}},
		},
		{
			name: "non-opposite amounts",
			req: planning.PairBankTransfersRequest{Pairs: []planning.BankTransferPairInstruction{{
				TransferID: "t2",
				Debit:      planning.BankTransferPairLegRef{Destination: "checking", FITID: "CHK-D2", Revision: card.Debit.Revision},
				Credit:     planning.BankTransferPairLegRef{Destination: "savings", FITID: "SAV-C1", Revision: dep.Credit.Revision},
			}}},
		},
		{
			name: "credit-card debit leg (unallocated, cardPayment false)",
			req: planning.PairBankTransfersRequest{Pairs: []planning.BankTransferPairInstruction{{
				TransferID:  "t-cc-debit-1",
				CardPayment: false,
				Debit:       planning.BankTransferPairLegRef{Destination: "visa", FITID: "CC-D2", Revision: visaBefore["CC-D2"].Revision},
				Credit:      planning.BankTransferPairLegRef{Destination: "savings", FITID: "SAV-C2", Revision: savBefore["SAV-C2"].Revision},
			}}},
		},
		{
			name: "credit-card debit leg (unallocated, cardPayment true)",
			req: planning.PairBankTransfersRequest{Pairs: []planning.BankTransferPairInstruction{{
				TransferID:  "t-cc-debit-2",
				CardPayment: true,
				Debit:       planning.BankTransferPairLegRef{Destination: "visa", FITID: "CC-D2", Revision: visaBefore["CC-D2"].Revision},
				Credit:      planning.BankTransferPairLegRef{Destination: "savings", FITID: "SAV-C2", Revision: savBefore["SAV-C2"].Revision},
			}}},
		},
		{
			name: "credit-card debit leg (allocated)",
			req: planning.PairBankTransfersRequest{Pairs: []planning.BankTransferPairInstruction{{
				TransferID:  "t-cc-debit-3",
				CardPayment: false,
				Debit:       planning.BankTransferPairLegRef{Destination: "visa", FITID: "CC-D1", Revision: visaBefore["CC-D1"].Revision},
				Credit:      planning.BankTransferPairLegRef{Destination: "savings", FITID: "SAV-C2", Revision: savBefore["SAV-C2"].Revision},
			}}},
		},
		{
			name: "cardPayment true on deposit-to-deposit",
			req: planning.PairBankTransfersRequest{Pairs: []planning.BankTransferPairInstruction{{
				TransferID:  "t3",
				CardPayment: true,
				Debit:       planning.BankTransferPairLegRef{Destination: "checking", FITID: "CHK-D1", Revision: dep.Debit.Revision},
				Credit:      planning.BankTransferPairLegRef{Destination: "savings", FITID: "SAV-C1", Revision: dep.Credit.Revision},
			}}},
		},
		{
			name: "cardPayment false on checking-to-card",
			req: planning.PairBankTransfersRequest{Pairs: []planning.BankTransferPairInstruction{{
				TransferID:  "pending-card-1",
				CardPayment: false,
				Debit:       planning.BankTransferPairLegRef{Destination: "checking", FITID: "CHK-D2", Revision: card.Debit.Revision},
				Credit:      planning.BankTransferPairLegRef{Destination: "visa", FITID: "CC-C1", Revision: card.Credit.Revision},
			}}},
		},
		{
			name: "duplicate leg in one request",
			req: planning.PairBankTransfersRequest{Pairs: []planning.BankTransferPairInstruction{
				{
					TransferID: "t4",
					Debit:      planning.BankTransferPairLegRef{Destination: "checking", FITID: "CHK-D1", Revision: dep.Debit.Revision},
					Credit:     planning.BankTransferPairLegRef{Destination: "savings", FITID: "SAV-C1", Revision: dep.Credit.Revision},
				},
				{
					TransferID: "t5",
					Debit:      planning.BankTransferPairLegRef{Destination: "checking", FITID: "CHK-D1", Revision: dep.Debit.Revision},
					Credit:     planning.BankTransferPairLegRef{Destination: "visa", FITID: "CC-C1", Revision: card.Credit.Revision},
				},
			}},
		},
		{
			name: "pending-completion with mismatched transferId",
			req: planning.PairBankTransfersRequest{Pairs: []planning.BankTransferPairInstruction{{
				TransferID:  "wrong-id",
				CardPayment: true,
				Debit:       planning.BankTransferPairLegRef{Destination: "checking", FITID: "CHK-D2", Revision: card.Debit.Revision},
				Credit:      planning.BankTransferPairLegRef{Destination: "visa", FITID: "CC-C1", Revision: card.Credit.Revision},
			}}},
		},
		{
			name: "unmatched pair reusing existing transferId",
			req: planning.PairBankTransfersRequest{Pairs: []planning.BankTransferPairInstruction{{
				TransferID: "pending-card-1",
				Debit:      planning.BankTransferPairLegRef{Destination: "checking", FITID: "CHK-D1", Revision: dep.Debit.Revision},
				Credit:     planning.BankTransferPairLegRef{Destination: "savings", FITID: "SAV-C1", Revision: dep.Credit.Revision},
			}}},
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := h.PairBankTransfers(ctx, tc.req); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("%s: expected ErrInvalidInput, got %v", tc.name, err)
			}
		})
	}

	// Verify zero writes occurred across all rejected invalid requests.
	transfersAfter, err := h.BankTransfers(ctx)
	if err != nil || !reflect.DeepEqual(transfersAfter, transfersBefore) {
		t.Fatalf("transfers changed after invalid requests:\nbefore: %+v\nafter:  %+v\nerr: %v", transfersBefore, transfersAfter, err)
	}
	if !reflect.DeepEqual(registerPostingMap(t, ctx, h, "checking"), chkBefore) {
		t.Fatalf("checking register mutated after invalid requests")
	}
	if !reflect.DeepEqual(registerPostingMap(t, ctx, h, "savings"), savBefore) {
		t.Fatalf("savings register mutated after invalid requests")
	}
	if !reflect.DeepEqual(registerPostingMap(t, ctx, h, "visa"), visaBefore) {
		t.Fatalf("visa register mutated after invalid requests")
	}
}

// Regression: resolve exact posting shown in preview when an imported posting and a
// manual posting share the same (destination, fitId).
func TestBankTransferPairImportedAndManualSameFITID(t *testing.T) {
	ctx := t.Context()
	h := newTestHousehold(t)

	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "111",
		AccountID:   "CHK-1",
		Destination: "checking",
		Statement: depositOFX("111", "CHK-1", "CHECKING", "20260101", "20260131", "950.00", "20260131",
			ofxTrn("DEBIT", "20260110", "-50.00", "ref1", "Transfer to Savings"),
		),
	})
	manualOther, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "ref1",
		Destination: "checking",
		Date:        "2026-01-10",
		Payee:       "Coffee",
		Amount:      planning.USDFromCents(-400),
	})
	if err != nil {
		t.Fatal(err)
	}
	savCredit, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "sav-ref1",
		Destination: "savings",
		Date:        "2026-01-10",
		Payee:       "Transfer from Checking",
		Amount:      planning.USDFromCents(5000),
	})
	if err != nil {
		t.Fatal(err)
	}

	preview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if preview.UnambiguousCount != 1 || preview.AmbiguousCount != 0 || len(preview.Candidates) != 1 {
		t.Fatalf("expected 1 unambiguous candidate, got %+v", preview)
	}
	cand := preview.Candidates[0]
	if cand.Debit.FITID != "ref1" || cand.Debit.Amount.Cents() != -5000 || cand.Debit.Revision == manualOther.Revision {
		t.Fatalf("unexpected candidate debit: %+v (manual rev=%s)", cand.Debit, manualOther.Revision)
	}

	// Supplying the manual -$4.00 posting's revision resolves to the manual posting and fails amount check.
	if _, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID: cand.SuggestedTransferID,
			Debit:      planning.BankTransferPairLegRef{Destination: "checking", FITID: "ref1", Revision: manualOther.Revision},
			Credit:     planning.BankTransferPairLegRef{Destination: "savings", FITID: savCredit.FITID, Revision: savCredit.Revision},
		}},
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when submitting -$4 manual posting revision, got %v", err)
	}

	// Supplying an unknown revision returns ErrRevisionConflict.
	if _, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID: cand.SuggestedTransferID,
			Debit:      planning.BankTransferPairLegRef{Destination: "checking", FITID: "ref1", Revision: "stale-rev"},
			Credit:     planning.BankTransferPairLegRef{Destination: "savings", FITID: savCredit.FITID, Revision: savCredit.Revision},
		}},
	}); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict for stale revision, got %v", err)
	}

	// Submitting the exact previewed revisions succeeds and leaves the -$4 manual posting untouched.
	paired, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID: cand.SuggestedTransferID,
			Debit:      planning.BankTransferPairLegRef{Destination: cand.Debit.Destination, FITID: cand.Debit.FITID, Revision: cand.Debit.Revision},
			Credit:     planning.BankTransferPairLegRef{Destination: cand.Credit.Destination, FITID: cand.Credit.FITID, Revision: cand.Credit.Revision},
		}},
	})
	if err != nil || paired.PairedCount != 1 || len(paired.Transfers) != 1 || paired.Transfers[0].Transfer.Debit.Change.Cents() != -5000 {
		t.Fatalf("expected clean pair for imported ref1, got %+v err=%v", paired, err)
	}

	// Idempotent retry with updated revisions succeeds.
	retry, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID: cand.SuggestedTransferID,
			Debit:      planning.BankTransferPairLegRef{Destination: cand.Debit.Destination, FITID: cand.Debit.FITID, Revision: paired.Transfers[0].DebitRevision},
			Credit:     planning.BankTransferPairLegRef{Destination: cand.Credit.Destination, FITID: cand.Credit.FITID, Revision: paired.Transfers[0].CreditRevision},
		}},
	})
	if err != nil || retry.PairedCount != 0 || !retry.Transfers[0].AlreadyPaired {
		t.Fatalf("expected idempotent retry, got %+v err=%v", retry, err)
	}

	// CategorySpending still records the -$4.00 manual posting as an ordinary purchase.
	spend, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
	if err != nil || spend.Net.Cents() != 400 {
		t.Fatalf("expected $4.00 remaining spending from manual ref1, got %+v err=%v", spend, err)
	}
}

// Regression: preview must not return candidates whose stored destination cannot be
// addressed by pair-bank-transfers (e.g., trailing whitespace accepted by statement import).
func TestBankTransferPairSkipsNonAddressableDestination(t *testing.T) {
	ctx := t.Context()
	h := newTestHousehold(t)

	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "111",
		AccountID:   "CHK-PAD",
		Destination: "checking ",
		Statement: depositOFX("111", "CHK-PAD", "CHECKING", "20260101", "20260131", "950.00", "20260131",
			ofxTrn("DEBIT", "20260110", "-50.00", "PAD-D1", "Transfer to Savings"),
		),
	})
	savCredit, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "sav-pad-1",
		Destination: "savings",
		Date:        "2026-01-10",
		Payee:       "Transfer from Checking",
		Amount:      planning.USDFromCents(5000),
	})
	if err != nil {
		t.Fatal(err)
	}

	preview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Candidates) != 0 || preview.UnambiguousCount != 0 || preview.AmbiguousCount != 0 {
		t.Fatalf("expected 0 candidates for trailing-whitespace destination, got %+v", preview)
	}

	// Stored account identity ("checking ") remains intact.
	spend, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
	if err != nil {
		t.Fatal(err)
	}
	foundPadded := false
	var paddedRev planning.Revision
	for _, p := range spend.Postings {
		if p.FITID == "PAD-D1" && p.Destination == "checking " {
			foundPadded = true
			paddedRev = p.Revision
		}
	}
	if !foundPadded || paddedRev == "" {
		t.Fatalf("expected stored posting with intact destination %q, got %+v", "checking ", spend.Postings)
	}

	// Submitting that destination directly to PairBankTransfers still fails validation.
	if _, err := h.PairBankTransfers(ctx, planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID: "bad-pad",
			Debit:      planning.BankTransferPairLegRef{Destination: "checking ", FITID: "PAD-D1", Revision: paddedRev},
			Credit:     planning.BankTransferPairLegRef{Destination: "savings", FITID: savCredit.FITID, Revision: savCredit.Revision},
		}},
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for trailing-whitespace destination, got %v", err)
	}
}

// Race-detector test for concurrent preview and pair attempts.
func TestBankTransferPairConcurrencyRace(t *testing.T) {
	ctx := t.Context()
	h := newTestHousehold(t)

	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "111",
		AccountID:   "CHK-1",
		Destination: "checking",
		Statement: depositOFX("111", "CHK-1", "CHECKING", "20260101", "20260131", "900.00", "20260131",
			ofxTrn("DEBIT", "20260110", "-100.00", "D1", "Transfer"),
		),
	})
	mustImportStatement(t, ctx, h, planning.BankStatementRequest{
		BankID:      "222",
		AccountID:   "SAV-1",
		Destination: "savings",
		Statement: depositOFX("222", "SAV-1", "SAVINGS", "20260101", "20260131", "100.00", "20260131",
			ofxTrn("CREDIT", "20260110", "100.00", "C1", "Transfer"),
		),
	})

	preview, err := h.PreviewBankTransferMatches(ctx, planning.BankTransferMatchPreviewRequest{})
	if err != nil || len(preview.Candidates) != 1 {
		t.Fatalf("preview failed: %+v err=%v", preview, err)
	}
	cand := preview.Candidates[0]
	req := planning.PairBankTransfersRequest{
		Pairs: []planning.BankTransferPairInstruction{{
			TransferID: cand.SuggestedTransferID,
			Debit:      planning.BankTransferPairLegRef{Destination: cand.Debit.Destination, FITID: cand.Debit.FITID, Revision: cand.Debit.Revision},
			Credit:     planning.BankTransferPairLegRef{Destination: cand.Credit.Destination, FITID: cand.Credit.FITID, Revision: cand.Credit.Revision},
		}},
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = h.PairBankTransfers(ctx, req)
		}(i)
	}
	wg.Wait()

	var okCount, conflictCount int
	for _, err := range errs {
		switch {
		case err == nil:
			okCount++
		case errors.Is(err, planning.ErrRevisionConflict):
			conflictCount++
		default:
			t.Fatalf("unexpected concurrent error: %v", err)
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("expected 1 success and 1 ErrRevisionConflict, got ok=%d conflict=%d errs=%v", okCount, conflictCount, errs)
	}
}
