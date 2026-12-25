package planning

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

func TestBankJournalAccountsAndSyntax(t *testing.T) {
	q := BankJournalRequest{Destination: "joint:cash", Opening: &DatedCash{Date: "2026-01-01", Amount: USDFromCents(10000)}, Through: "2026-01-31"}
	close := USDFromCents(9660)
	q.BankClose = &close
	row := func(id, date string, amount int64) budget.BankPosting {
		return budget.BankPosting{Destination: q.Destination, FITID: id, Name: "Transfer;esc\nInjected", Date: date, Cents: amount}
	}
	transfer := row("1", "2026-01-02", -125)
	transfer.TransferID = "t"
	loan := row("2", "2026-01-02", -200)
	loan.LoanPayment = &budget.LoanPayment{}
	buy := row("3", "2026-01-03", -15)
	buy.Allocations = []budget.PostingAllocation{{Category: "food:X", Cents: 14}, {Category: "food%3AX", Cents: 1}}
	buy.LastCorrectionID = "fix\nX"
	other := row("x", "2026-01-04", 2000)
	other.Destination = "other"
	deleted := row("void", "2026-01-03", 11)
	deleted.Deleted = true
	plan := budget.Plan{BankPostings: []budget.BankPosting{buy, deleted, other, loan, transfer, row("later", "2026-02-01", -200)}}
	r, err := bankJournal(plan, q)
	if err != nil || r.PostingCount != 3 || r.Closing != close {
		t.Fatal(r, err)
	}
	for _, want := range []string{"Assets:Bank:joint%3Acash", "bank-id: 1", "bank-id: 2", "bank-id: 3, correction-id: fix%0AX", "Transfer%3Besc%0AInjected", "Equity:Clearing:Loans", "Equity:Clearing:Transfers", "Expenses:Categories:food%3AX  0.14 USD", "Expenses:Categories:food%253AX  0.01 USD", "= 96.60 USD"} {
		if !strings.Contains(r.Journal, want) {
			t.Errorf("missing %q in %s", want, r.Journal)
		}
	}
	if strings.Index(r.Journal, "bank-id: 1") > strings.Index(r.Journal, "bank-id: 2") || strings.Contains(r.Journal, "bank-id: void") || strings.Contains(r.Journal, "bank-id: later") {
		t.Fatal(r.Journal)
	}
	for _, cs := range []int64{9659, 9661} {
		wrong := USDFromCents(cs)
		q.BankClose = &wrong
		bad, err := bankJournal(plan, q)
		if err == nil || bad.Journal != "" {
			t.Fatal(bad, err)
		}
	}
}

func TestBankJournalEvidenceAndLimits(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	zero := USDFromCents(0)
	valid := BankJournalRequest{Destination: "checking", Opening: &DatedCash{Date: "2026-01-01", Amount: zero}, Through: "2026-01-31", BankClose: &zero}
	for _, tc := range []struct {
		field  string
		change func(*BankJournalRequest)
	}{
		{"destination", func(q *BankJournalRequest) { q.Destination = "  " }},
		{"opening", func(q *BankJournalRequest) { q.Opening = nil }},
		{"opening", func(q *BankJournalRequest) { q.Opening = &DatedCash{Date: "2026-02-30"} }},
		{"through", func(q *BankJournalRequest) { q.Through = "2025-12-31" }},
		{"through", func(q *BankJournalRequest) { q.Through = "2026-01-32" }},
		{"bankClose", func(q *BankJournalRequest) { q.BankClose = nil }},
		{"destination", func(q *BankJournalRequest) { q.Destination = "absent" }},
	} {
		q := valid
		tc.change(&q)
		got, err := h.ExportBankJournal(ctx, q)
		path, _ := contractjson.Pointer(err)
		if err == nil || path != "/"+tc.field || got != (BankJournal{}) {
			t.Errorf("field %s: got %+v, error %v at %q", tc.field, got, err, path)
		}
	}
	row := budget.BankPosting{Destination: "checking", Date: "2026-01-02", FITID: "deposit", Name: "Payment", Cents: 1}
	run := func(q BankJournalRequest) (BankJournal, error) {
		return bankJournal(budget.Plan{BankPostings: []budget.BankPosting{row}}, q)
	}
	row.CreditCard = true
	if got, err := run(valid); err == nil || got.Journal != "" {
		t.Fatal("issuer account", got, err)
	}
	row.CreditCard = false
	over := valid
	over.Opening = &DatedCash{Date: valid.Opening.Date, Amount: USDFromCents(math.MaxInt64)}
	if got, err := run(over); err == nil || !strings.Contains(err.Error(), "64-bit cents") || got.Journal != "" {
		t.Fatal("overflow", got, err)
	}
	for _, tc := range []struct {
		cents int64
		want  string
	}{{1, "Income:Uncategorized"}, {-1, "Expenses:Uncategorized"}} {
		row.Cents = tc.cents
		close := USDFromCents(tc.cents)
		q := valid
		q.BankClose = &close
		if got, err := run(q); err != nil || !strings.Contains(got.Journal, tc.want) || got.Closing != close {
			t.Fatal("uncategorized counterparty", tc, got, err)
		}
	}
}

func TestBankJournalCrossAccountLinkCase3(t *testing.T) {
	q := BankJournalRequest{
		Destination: "checking",
		Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(2000000)},
		Through:     "2026-06-30",
	}
	// Opening $20,000.00 - $5,025.00 (outbound wire) + $1,980.00 (inbound wire) - $1,000.00 (zero-fee ACH) + $3,500.00 (payroll) = $19,455.00
	closing := USDFromCents(1945500)
	q.BankClose = &closing

	plan := budget.Plan{
		BankPostings: []budget.BankPosting{
			{
				Destination: "checking",
				FITID:       "wire-out",
				Date:        "2026-06-12",
				Name:        "Vanguard Wire",
				Cents:       -502500,
				CrossAccountLink: &budget.CrossAccountLink{
					Kind:             budget.CrossAccountLinkInvestmentContribution,
					LinkID:           "xlink-out",
					TargetRef:        "account:vanguard-taxable",
					InvestmentFlowID: "flow-out",
					PrincipalCents:   500000,
					FeeCents:         2500,
				},
			},
			{
				Destination: "checking",
				FITID:       "payroll-1",
				Date:        "2026-06-15",
				Name:        "Employer Payroll",
				Cents:       350000,
				CrossAccountLink: &budget.CrossAccountLink{
					Kind:           budget.CrossAccountLinkPayrollNetDeposit,
					LinkID:         "xlink-pay",
					TargetRef:      "entity:primary",
					SourceRecordID: "src-pay-1",
					PrincipalCents: 350000,
				},
			},
			{
				Destination: "checking",
				FITID:       "ach-out",
				Date:        "2026-06-18",
				Name:        "Vanguard ACH",
				Cents:       -100000,
				CrossAccountLink: &budget.CrossAccountLink{
					Kind:             budget.CrossAccountLinkInvestmentContribution,
					LinkID:           "xlink-ach",
					TargetRef:        "account:vanguard-taxable",
					InvestmentFlowID: "flow-ach",
					PrincipalCents:   100000,
				},
			},
			{
				Destination: "checking",
				FITID:       "wire-in",
				Date:        "2026-06-22",
				Name:        "Vanguard Wire",
				Cents:       198000,
				CrossAccountLink: &budget.CrossAccountLink{
					Kind:             budget.CrossAccountLinkInvestmentWithdrawal,
					LinkID:           "xlink-in",
					TargetRef:        "account:vanguard-taxable",
					InvestmentFlowID: "flow-in",
					PrincipalCents:   200000,
					FeeCents:         2000,
				},
			},
		},
	}

	got, err := bankJournal(plan, q)
	if err != nil {
		t.Fatalf("bankJournal: %v", err)
	}
	if got.PostingCount != 4 || got.Closing != closing {
		t.Fatalf("got count=%d closing=%s, want 4 and %s", got.PostingCount, got.Closing, closing)
	}

	wantBlocks := []string{
		"2026-06-12 Vanguard Wire  ; bank-id: wire-out\n  Assets:Bank:checking  -5025.00 USD\n  Equity:Clearing:Transfers  5000.00 USD\n  Expenses:Fees  25.00 USD\n",
		"2026-06-15 Employer Payroll  ; bank-id: payroll-1\n  Assets:Bank:checking  3500.00 USD\n  Income:Uncategorized\n",
		"2026-06-18 Vanguard ACH  ; bank-id: ach-out\n  Assets:Bank:checking  -1000.00 USD\n  Equity:Clearing:Transfers  1000.00 USD\n\n",
		"2026-06-22 Vanguard Wire  ; bank-id: wire-in\n  Assets:Bank:checking  1980.00 USD\n  Equity:Clearing:Transfers  -2000.00 USD\n  Expenses:Fees  20.00 USD\n",
	}
	for _, block := range wantBlocks {
		if !strings.Contains(got.Journal, block) {
			t.Errorf("missing expected balanced journal block:\n%s\nin full journal:\n%s", block, got.Journal)
		}
	}

	// Malformed CrossAccountLink must fail closed rather than emit an unbalanced transaction.
	badPlan := budget.Plan{
		BankPostings: []budget.BankPosting{
			{
				Destination: "checking",
				FITID:       "bad-wire",
				Date:        "2026-06-12",
				Name:        "Bad Wire",
				Cents:       -502500,
				CrossAccountLink: &budget.CrossAccountLink{
					Kind:             budget.CrossAccountLinkInvestmentContribution,
					LinkID:           "xlink-bad",
					TargetRef:        "account:vanguard-taxable",
					InvestmentFlowID: "flow-bad",
					PrincipalCents:   500000,
					FeeCents:         2400, // off by $1.00
				},
			},
		},
	}
	badClose := USDFromCents(1497500)
	badQ := q
	badQ.BankClose = &badClose
	if res, err := bankJournal(badPlan, badQ); !errors.Is(err, ErrInvalidInput) || res.Journal != "" {
		t.Fatalf("expected ErrInvalidInput for malformed CrossAccountLink, got res=%+v err=%v", res, err)
	}
}

func TestMerchantRulesExcludeCrossAccountLink(t *testing.T) {
	ctx := t.Context()
	linked := budget.BankPosting{
		Key:         "checking/wire-out",
		Destination: "checking",
		FITID:       "wire-out",
		Date:        "2026-06-12",
		Name:        "Vanguard Wire",
		Cents:       -502500,
		CrossAccountLink: &budget.CrossAccountLink{
			Kind:             budget.CrossAccountLinkInvestmentContribution,
			LinkID:           "xlink-out",
			TargetRef:        "account:vanguard-taxable",
			InvestmentFlowID: "flow-out",
			PrincipalCents:   500000,
			FeeCents:         2500,
		},
	}
	if eligibleForMerchantRule(linked) {
		t.Fatalf("expected eligibleForMerchantRule to return false for CrossAccountLink posting")
	}

	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	if _, err := h.SaveMerchantRule(ctx, MerchantRule{
		ID:            "vanguard-rule",
		PayeeContains: "vanguard",
		Category:      "investing",
	}); err != nil {
		t.Fatalf("SaveMerchantRule: %v", err)
	}
	if err := h.db.Update(ctx, func(tx household.Writer) error {
		if err := budget.SaveBankPosting(ctx, tx, linked); err != nil {
			return err
		}
		return budget.SaveBankPosting(ctx, tx, budget.BankPosting{
			Key:         "checking/ordinary",
			Destination: "checking",
			FITID:       "ordinary",
			Date:        "2026-06-13",
			Name:        "Vanguard Books",
			Cents:       -2500,
		})
	}); err != nil {
		t.Fatalf("seed postings: %v", err)
	}

	prev, err := h.PreviewMerchantRules(ctx, MerchantRuleApplyRequest{Scope: "all"})
	if err != nil {
		t.Fatalf("PreviewMerchantRules: %v", err)
	}
	if prev.EvaluatedCount != 1 || prev.MatchedCount != 1 || len(prev.Rows) != 1 || prev.Rows[0].FITID != "ordinary" {
		t.Fatalf("expected only ordinary posting to be evaluated, got %+v", prev)
	}
}

func TestBankTransferPairExcludesCrossAccountLink(t *testing.T) {
	ctx := t.Context()
	linked := budget.BankPosting{
		Key:         "checking/wire-out",
		Destination: "checking",
		FITID:       "wire-out",
		Date:        "2026-06-12",
		Name:        "Vanguard Wire",
		Cents:       -502500,
		CrossAccountLink: &budget.CrossAccountLink{
			Kind:             budget.CrossAccountLinkInvestmentContribution,
			LinkID:           "xlink-out",
			TargetRef:        "account:vanguard-taxable",
			InvestmentFlowID: "flow-out",
			PrincipalCents:   500000,
			FeeCents:         2500,
		},
	}
	if reason := bankPostingExcludedFromTransferPairing(linked); reason == "" {
		t.Fatalf("expected non-empty exclusion reason from bankPostingExcludedFromTransferPairing")
	}

	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	counterpart := budget.BankPosting{
		Key:         "savings/wire-c",
		Destination: "savings",
		FITID:       "wire-c",
		Date:        "2026-06-12",
		Name:        "Opposite Leg",
		Cents:       502500,
	}
	var linkedRev, counterRev string
	if err := h.db.Update(ctx, func(tx household.Writer) error {
		var err error
		linkedRev, err = budget.SaveBankPostingRevision(ctx, tx, linked, "")
		if err != nil {
			return err
		}
		counterRev, err = budget.SaveBankPostingRevision(ctx, tx, counterpart, "")
		return err
	}); err != nil {
		t.Fatalf("seed postings: %v", err)
	}

	prev, err := h.PreviewBankTransferMatches(ctx, BankTransferMatchPreviewRequest{})
	if err != nil {
		t.Fatalf("PreviewBankTransferMatches: %v", err)
	}
	if len(prev.Candidates) != 0 {
		t.Fatalf("expected 0 transfer candidates when debit has CrossAccountLink, got %+v", prev.Candidates)
	}

	_, err = h.PairBankTransfers(ctx, PairBankTransfersRequest{
		Pairs: []BankTransferPairInstruction{{
			TransferID: "bad-xlink-pair",
			Debit:      BankTransferPairLegRef{Destination: "checking", FITID: "wire-out", Revision: Revision(linkedRev)},
			Credit:     BankTransferPairLegRef{Destination: "savings", FITID: "wire-c", Revision: Revision(counterRev)},
		}},
	})
	if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "cross-account") {
		t.Fatalf("expected ErrInvalidInput rejecting cross-account linked posting, got %v", err)
	}
}
