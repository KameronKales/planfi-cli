package planning

import (
	"context"
	"errors"
	"fmt"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"sort"
)

type EscrowDisbursement struct {
	LoanID   string   `json:"loanId"`
	ID       string   `json:"id"`
	Date     string   `json:"date"`
	Category string   `json:"category"`
	Amount   USD      `json:"amount"`
	Revision Revision `json:"revision,omitempty"`
}
type LoanEscrowReport struct {
	Contributed   USD                  `json:"contributed"`
	Disbursed     USD                  `json:"disbursed"`
	Balance       USD                  `json:"balance"`
	Disbursements []EscrowDisbursement `json:"disbursements"`
}

func escrowCents(amount *USD) int64 {
	if amount == nil {
		return 0
	}
	return amount.Cents()
}
func presentEscrow(cents int64) *USD {
	if cents == 0 {
		return nil
	}
	amount := USDFromCents(cents)
	return &amount
}
func matchesLoanEvidence(s LoanPaymentSplit, p *budget.LoanPayment, cents int64) bool {
	split, err := s.payment(cents)
	return err == nil && p != nil && *split == *p
}
func presentDisbursement(d budget.EscrowDisbursement) EscrowDisbursement {
	return EscrowDisbursement{LoanID: d.LoanID, ID: d.ID, Date: d.Date, Category: d.Category, Amount: USDFromCents(d.Cents), Revision: Revision(d.Revision)}
}

// Check every dated close, including disbursements after a backdated edit.
// Within one date the servicer may use deposits available that same day.
func validateEscrow(p budget.Plan, l budget.LenderLoan) error {
	type event struct {
		date   string
		change int64
	}
	var events []event
	for _, b := range p.BankPostings {
		if !b.Deleted && b.LoanPayment != nil && b.LoanPayment.LoanID == l.ID && b.LoanPayment.Escrow > 0 {
			events = append(events, event{b.Date, b.LoanPayment.Escrow})
		}
	}
	for _, d := range p.EscrowDisbursements {
		if d.LoanID == l.ID {
			if d.Date < l.Date {
				return contractjson.At("date", errors.New("escrow disbursement predates the opening lender balance"))
			}
			events = append(events, event{d.Date, -d.Cents})
		}
	}
	sort.Slice(events, func(i, j int) bool {
		if events[i].date != events[j].date {
			return events[i].date < events[j].date
		}
		return events[i].change > events[j].change
	})
	available := USDFromCents(l.OpeningEscrow)
	for _, e := range events {
		next, err := addMoney(available, USDFromCents(e.change))
		if err != nil {
			return err
		}
		if next.Cents() < 0 {
			return contractjson.At("escrow", errors.New("insufficient restricted escrow on "+e.date))
		}
		available = next
	}
	return nil
}
func escrowReport(p budget.Plan, l budget.LenderLoan, date string) (*LoanEscrowReport, error) {
	r := LoanEscrowReport{Disbursements: []EscrowDisbursement{}}
	var err error
	for _, b := range p.BankPostings {
		if b.Deleted || b.Date > date || b.LoanPayment == nil || b.LoanPayment.LoanID != l.ID {
			continue
		}
		r.Contributed, err = addMoney(r.Contributed, USDFromCents(b.LoanPayment.Escrow))
		if err != nil {
			return nil, err
		}
	}
	for _, d := range p.EscrowDisbursements {
		if d.LoanID != l.ID || d.Date > date {
			continue
		}
		r.Disbursements = append(r.Disbursements, presentDisbursement(d))
		r.Disbursed, err = addMoney(r.Disbursed, USDFromCents(d.Cents))
		if err != nil {
			return nil, err
		}
	}
	if !l.EscrowOpened && r.Contributed.Cents() == 0 && len(r.Disbursements) == 0 {
		return nil, nil
	}
	sort.Slice(r.Disbursements, func(i, j int) bool {
		a, b := r.Disbursements[i], r.Disbursements[j]
		if a.Date != b.Date {
			return a.Date < b.Date
		}
		return a.ID < b.ID
	})
	r.Balance, err = moneyDifference(r.Contributed, r.Disbursed)
	if err != nil {
		return nil, err
	}
	r.Balance, err = addMoney(r.Balance, USDFromCents(l.OpeningEscrow))
	return &r, err
}

// RecordEscrowDisbursement books the actual dated service statement line.
// An unchanged retry returns the saved row; an edit requires its current revision.
func (h *Household) RecordEscrowDisbursement(ctx context.Context, q EscrowDisbursement) (EscrowDisbursement, error) {
	var empty EscrowDisbursement
	if !budget.ValidEnvelopeID(q.ID) || !budget.ValidEnvelopeID(q.Category) || !validBankDate(q.Date) || q.Amount.Cents() <= 0 {
		return empty, contractjson.Invalid(errors.New("provide a stable lowercase disbursement ID and category, date, and positive amount"))
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (EscrowDisbursement, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		l, err := findLenderLoan(p, q.LoanID)
		if err != nil {
			return empty, err
		}
		if l.Archived {
			return empty, contractjson.At("loanId", fmt.Errorf("lender loan %q is archived and cannot accept escrow disbursements", l.ID))
		}
		d := budget.EscrowDisbursement{LoanID: q.LoanID, ID: q.ID, Date: q.Date, Category: q.Category, Cents: q.Amount.Cents(), Revision: q.Revision.String()}
		for i, old := range p.EscrowDisbursements {
			if old.LoanID != d.LoanID || old.ID != d.ID {
				continue
			}
			if old.Date == d.Date && old.Category == d.Category && old.Cents == d.Cents {
				return presentDisbursement(old), nil
			}
			if old.Revision != d.Revision {
				return empty, ErrRevisionConflict
			}
			p.EscrowDisbursements = append(p.EscrowDisbursements[:i], p.EscrowDisbursements[i+1:]...)
			break
		}
		p.EscrowDisbursements = append(p.EscrowDisbursements, d)
		if err := validateEscrow(p, l); err != nil {
			return empty, err
		}
		rev, err := budget.SaveEscrowDisbursement(ctx, tx, d)
		q.Revision = Revision(rev)
		return q, err
	})
}
