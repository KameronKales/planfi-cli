package planning

import (
	"math"

	"strings"
	"testing"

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
