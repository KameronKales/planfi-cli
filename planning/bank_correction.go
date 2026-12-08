package planning

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BankCorrectionEvidence identifies the reviewed change in both cash and category attribution.
type BankCorrectionEvidence struct {
	BeforeLoanPayment *LoanPaymentSplit       `json:"beforeLoanPayment,omitempty"`
	AfterLoanPayment  *LoanPaymentSplit       `json:"afterLoanPayment,omitempty"`
	BeforeAllocations []PostingAllocation     `json:"beforeAllocations,omitempty"`
	AfterAllocations  []PostingAllocation     `json:"afterAllocations,omitempty"`
	ID                string                  `json:"id"`
	OriginalFITID     string                  `json:"originalFitId"`
	TargetFITID       string                  `json:"targetFitId"`
	Action            string                  `json:"action"`
	Before            BankReconciliationItem  `json:"before"`
	After             *BankReconciliationItem `json:"after,omitempty"`
	CashChange        USD                     `json:"cashChange"`
	ConfirmationToken string                  `json:"confirmationToken,omitempty"`
}

func correctionEvidence(c budget.BankCorrection) BankCorrectionEvidence {
	out := BankCorrectionEvidence{ID: c.ID, OriginalFITID: c.Original, TargetFITID: c.Target, Action: c.Action, Before: BankReconciliationItem{FITID: c.Target, Date: c.BeforeDate, Payee: c.BeforeName, Amount: USDFromCents(c.BeforeCents)}}
	out.BeforeLoanPayment = presentLoanPayment(c.BeforeLoanPayment)
	out.AfterLoanPayment = presentLoanPayment(c.LoanPayment)
	out.BeforeAllocations = presentAllocations(c.BeforeAllocations)
	out.AfterAllocations = presentAllocations(c.Allocations)
	newCents := int64(0)
	if c.Action == "REPLACE" {
		newCents = c.Cents
		out.After = &BankReconciliationItem{FITID: c.ID, Date: c.Date, Payee: c.Name, Amount: USDFromCents(c.Cents)}
	}
	out.CashChange = USDFromCents(newCents - c.BeforeCents)
	return out
}
func reviewBankCorrection(plan budget.Plan, q BankStatementRequest, r bankTransaction, known map[string]budget.BankPosting, corrections map[string]budget.BankCorrection, changed map[string]bool, row *BankStatementRow) (budget.BankPosting, bool) {
	var none budget.BankPosting
	row.Status = "conflict"
	if _, ok := q.Matches[r.id]; ok {
		row.Reason = "a bank correction cannot also select a schedule"
		return none, false
	}
	if _, ok := q.Transfers[r.id]; ok {
		row.Reason = "a bank correction cannot also select a transfer"
		return none, false
	}
	if old, ok := corrections[r.id]; ok {
		if old.Target != r.target || old.Action != r.action || old.Date != r.date || old.Name != r.name || old.Cents != r.amount.cents || old.Kind != r.kind {
			row.Reason = "this correction FITID was already used for different bank evidence"
			return none, false
		}
		if parts, supplied := q.Allocations[r.id]; supplied {
			canonical, err := bankAllocations(parts, old.Cents)
			if err != nil || !slices.Equal(canonical, old.Allocations) {
				row.Reason = "this correction FITID already has different category evidence"
				return none, false
			}
		}
		if split, supplied := q.LoanCorrections[r.id]; supplied && !matchesLoanEvidence(split, old.LoanPayment, old.Cents) {
			row.Reason = "this correction FITID already has different loan evidence"
			return none, false
		}
		ev := correctionEvidence(old)
		row.Correction = &ev
		row.Status = "duplicate"
		return none, false
	}
	if _, ok := known[r.id]; ok {
		row.Reason = "a correction needs a new FITID distinct from every ordinary transaction"
		return none, false
	}
	original := r.target
	if prev, ok := corrections[r.target]; ok {
		original = prev.Original
	}
	p, ok := known[original]
	if !ok || p.Revision == "" {
		row.Reason = "the target must already exist in this bank account"
		return none, false
	}
	if p.Deleted || changed[original] || p.LastCorrectionID != "" && p.LastCorrectionID != r.target {
		row.Reason = "stale or ambiguous target; use the current active bank FITID and one correction per posting per import"
		return none, false
	}
	if p.NativeTransferID != "" {
		row.Reason = "unlink the native bank transfer before correcting its original evidence"
		return none, false
	}
	if p.TransferID != "" || r.kind == "XFER" {
		row.Reason = "review owned transfers separately; this correction path supports ordinary bank postings"
		return none, false
	}
	if p.LoanPayment != nil {
		if loan, err := findLenderLoan(plan, p.LoanPayment.LoanID); err == nil && loan.Archived {
			row.Reason = fmt.Sprintf("lender loan %q is archived and its payments cannot be modified by bank corrections", loan.ID)
			return none, false
		}
	}
	c := budget.BankCorrection{Bank: p.Bank, Account: p.Account, Destination: p.Destination, ID: r.id, Target: r.target, Original: original, Action: r.action, Date: r.date, Name: r.name, Kind: r.kind, Cents: r.amount.cents, BeforeDate: p.Date, BeforeName: p.Name, BeforeKind: p.BankKind, BeforeCSV: p.FromCSV, BeforeCents: p.Cents, PriorRevision: p.Revision}
	c.BeforeLoanPayment = p.LoanPayment
	split, reviewed := q.LoanCorrections[r.id]
	if p.LoanPayment != nil && r.action == "REPLACE" {
		if !reviewed || split.LoanID != p.LoanPayment.LoanID {
			row.Reason = "supply the reviewed loanCorrections principal and interest split for this replacement FITID"
			return none, false
		}
		payment, err := split.payment(r.amount.Cents())
		if err != nil {
			row.Reason = err.Error()
			return none, false
		}
		c.LoanPayment = payment
	} else if reviewed {
		row.Reason = "loanCorrections requires a replacement of a reviewed loan debit"
		return none, false
	}
	c.BeforeAllocations = p.Allocations
	parts, supplied := q.Allocations[r.id]
	if supplied && (r.action == "DELETE" || len(parts) == 0 || r.amount.Cents() > 0 && p.Schedule != "") {
		row.Reason = "explicit replacement allocations require an ordinary spending or refund posting"
		return none, false
	}
	if r.action == "REPLACE" {
		c.Allocations = p.Allocations
		if reviewed && !supplied && budget.ValidatePostingAllocations(c.Allocations, r.amount.Cents()) != nil {
			c.Allocations = nil
		}
		if supplied {
			var err error
			c.Allocations, err = bankAllocations(parts, r.amount.Cents())
			if err != nil {
				row.Reason = err.Error()
				return none, false
			}
		} else if len(c.Allocations) > 0 && budget.ValidatePostingAllocations(c.Allocations, r.amount.Cents()) != nil {
			row.Reason = "supply allocations for the correction FITID that total the new posted amount"
			return none, false
		}
	}
	changed[original] = true
	ev := correctionEvidence(c)
	payload, _ := json.Marshal(c)
	ev.ConfirmationToken = fmt.Sprintf("%x", sha256.Sum256(payload))
	row.Correction = &ev
	token, present := q.ConfirmCorrections[r.id]
	if !present {
		row.Status = "needs-confirmation"
		row.Reason = "review the original, replacement and cash change; supply this confirmation token for the correction FITID"
		return none, false
	}
	if token != ev.ConfirmationToken {
		row.Reason = "stale confirmation token; preview the current posting again"
		return none, false
	}
	p.MerchantRuleID, p.MerchantRuleRevision = "", ""
	p.Correction = &c
	p.LoanPayment = c.LoanPayment
	p.Allocations = c.Allocations
	p.LastCorrectionID = r.id
	p.Deleted = r.action == "DELETE"
	if !p.Deleted {
		if p.Schedule != "" {
			p.ScheduleDate = p.MatchedDate()
		}
		p.Date, p.Name, p.Cents, p.BankKind = r.date, r.name, r.amount.cents, r.kind
		p.FromCSV = false
	}
	row.Status = "correction-confirmed"
	return p, true
}

// BankCorrectionHistoryRequest identifies a posting by its original or subsequent bank FITID.
type BankCorrectionHistoryRequest struct {
	Destination string `json:"destination"`
	FITID       string `json:"fitId"`
}

// BankCorrectionHistory returns previously confirmed evidence, from the original posting to its latest correction.
func (h *Household) BankCorrectionHistory(ctx context.Context, q BankCorrectionHistoryRequest) ([]BankCorrectionEvidence, error) {
	if q.Destination == "" || q.FITID == "" {
		return nil, contractjson.Invalid(errors.New("supply destination and fitId"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]BankCorrectionEvidence, error) {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return nil, err
		}
		original := q.FITID
		for _, p := range plan.BankPostings {
			if p.Destination == q.Destination {
				key := issuerReferenceScope(p.Bank, p.Account, p.Destination) + csvReviewDigest(q.FITID)
				if local := plan.CSVReferences[key]; local != "" {
					original = local
				}
				break
			}
		}
		next := map[string]budget.BankCorrection{}
		for _, c := range plan.BankCorrections {
			if c.Destination != q.Destination {
				continue
			}
			next[c.Target] = c
			if c.ID == q.FITID {
				original = c.Original
			}
		}
		if !slices.ContainsFunc(plan.BankPostings, func(p budget.BankPosting) bool { return p.Destination == q.Destination && p.FITID == original }) {
			return nil, fmt.Errorf("bank posting %q in %q: %w", q.FITID, q.Destination, household.ErrNotFound)
		}
		history := []BankCorrectionEvidence{}
		for id := original; ; {
			c, ok := next[id]
			if !ok {
				break
			}
			delete(next, id)
			history = append(history, correctionEvidence(c))
			id = c.ID
		}
		return history, nil
	})
}
