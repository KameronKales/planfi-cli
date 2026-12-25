package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BankJournalRequest describes one observed USD deposit register. Opening is the
// balance before the first posting on its date. BankClose is independent evidence.
type BankJournalRequest struct {
	Destination string     `json:"destination"`
	Opening     *DatedCash `json:"opening"`
	Through     string     `json:"through"`
	BankClose   *USD       `json:"bankClose"`
}

type BankJournal struct {
	Journal      string `json:"journal"`
	Closing      USD    `json:"closing"`
	PostingCount int    `json:"postingCount"`
}

// ExportBankJournal returns a balanced hledger journal of the selected account.
// Current corrected dates, effective amounts and expense categories are used.
func (h *Household) ExportBankJournal(ctx context.Context, q BankJournalRequest) (BankJournal, error) {
	if strings.TrimSpace(q.Destination) == "" {
		return BankJournal{}, contractjson.At("destination", errors.New("supply the deposit account destination"))
	}
	if q.Opening == nil || !validBankDate(q.Opening.Date) {
		return BankJournal{}, contractjson.At("opening", errors.New("supply the dated opening balance before the first day's postings"))
	}
	if !validBankDate(q.Through) || q.Through < q.Opening.Date {
		return BankJournal{}, contractjson.At("through", errors.New("supply the last included date on or after the opening"))
	}
	if q.BankClose == nil {
		return BankJournal{}, contractjson.At("bankClose", errors.New("supply the observed closing USD balance"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (BankJournal, error) {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return BankJournal{}, err
		}
		return bankJournal(plan, q)
	})
}

// Encode bytes outside a small literal alphabet in account components and IDs.
// A percent sign is itself escaped so distinct original labels cannot collapse.
func journalToken(s string) string {
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			out.WriteByte(c)
		} else {
			out.WriteByte('%')
			out.WriteByte(hex[c>>4])
			out.WriteByte(hex[c&15])
		}
	}
	return out.String()
}

func bankJournal(plan budget.Plan, q BankJournalRequest) (BankJournal, error) {
	known := false
	var rows []budget.BankPosting
	for _, p := range plan.BankPostings {
		if p.Destination != q.Destination {
			continue
		}
		if p.CreditCard {
			return BankJournal{}, contractjson.At("destination", errors.New("choose a deposit account; this journal uses asset-account signs"))
		}
		known = true
		if !p.Deleted && p.Date >= q.Opening.Date && p.Date <= q.Through {
			rows = append(rows, p)
		}
	}
	if !known {
		return BankJournal{}, contractjson.At("destination", errors.New("unknown bank destination"))
	}
	slices.SortFunc(rows, func(a, b budget.BankPosting) int {
		if a.Date != b.Date {
			return strings.Compare(a.Date, b.Date)
		}
		return strings.Compare(a.FITID, b.FITID)
	})
	asset := "Assets:Bank:" + journalToken(q.Destination)
	var journal strings.Builder
	fmt.Fprintf(&journal, "commodity 1.00 USD\n\n%s Opening balance\n  %s  %s USD\n  Equity:Opening\n", q.Opening.Date, asset, q.Opening.Amount)
	total := q.Opening.Amount
	for _, p := range rows {
		delta := USDFromCents(p.Cents)
		var err error
		total, err = addMoney(total, delta)
		if err != nil {
			return BankJournal{}, err
		}
		// A payee is display text. Its ordinary spaces remain readable, while
		// line breaks, comment markers and other syntax remain encoded.
		payee := strings.ReplaceAll(journalToken(p.Name), "%20", " ")
		fmt.Fprintf(&journal, "\n%s %s  ; bank-id: %s", p.Date, payee, journalToken(p.FITID))
		if p.LastCorrectionID != "" {
			fmt.Fprintf(&journal, ", correction-id: %s", journalToken(p.LastCorrectionID))
		}
		fmt.Fprintf(&journal, "\n  %s  %s USD\n", asset, delta)
		switch {
		case p.CrossAccountLink != nil:
			if err := p.ValidateCrossAccountLink(); err != nil {
				return BankJournal{}, err
			}
			switch p.CrossAccountLink.Kind {
			case budget.CrossAccountLinkInvestmentContribution:
				fmt.Fprintf(&journal, "  Equity:Clearing:Transfers  %s USD\n", USDFromCents(p.CrossAccountLink.PrincipalCents))
				if p.CrossAccountLink.FeeCents > 0 {
					fmt.Fprintf(&journal, "  Expenses:Fees  %s USD\n", USDFromCents(p.CrossAccountLink.FeeCents))
				}
			case budget.CrossAccountLinkInvestmentWithdrawal:
				fmt.Fprintf(&journal, "  Equity:Clearing:Transfers  %s USD\n", USDFromCents(-p.CrossAccountLink.PrincipalCents))
				if p.CrossAccountLink.FeeCents > 0 {
					fmt.Fprintf(&journal, "  Expenses:Fees  %s USD\n", USDFromCents(p.CrossAccountLink.FeeCents))
				}
			case budget.CrossAccountLinkPayrollNetDeposit:
				journal.WriteString("  Income:Uncategorized\n")
			}
		case p.LoanPayment != nil:
			journal.WriteString("  Equity:Clearing:Loans\n")
		case p.TransferID != "" || p.NativeTransferID != "" || p.CardPayment:
			journal.WriteString("  Equity:Clearing:Transfers\n")
		default:
			parts := plan.Attribution(p)
			if len(parts) == 0 {
				side := "Income"
				if p.Cents < 0 {
					side = "Expenses"
				}
				fmt.Fprintf(&journal, "  %s:Uncategorized\n", side)
				continue
			}
			for _, part := range parts {
				cents := part.Cents
				if p.Cents > 0 {
					cents = -cents
				}
				fmt.Fprintf(&journal, "  Expenses:Categories:%s  %s USD\n", journalToken(part.Category), USDFromCents(cents))
			}
		}
	}
	if total != *q.BankClose {
		return BankJournal{}, contractjson.At("bankClose", fmt.Errorf("calculated closing %s USD disagrees with observed %s USD", total, *q.BankClose))
	}
	fmt.Fprintf(&journal, "\n%s Statement close\n  %s  0.00 USD = %s USD\n  Equity:Opening  0.00 USD\n", q.Through, asset, total)
	return BankJournal{Journal: journal.String(), Closing: total, PostingCount: len(rows)}, nil
}
