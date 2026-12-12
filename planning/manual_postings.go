package planning

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BillOverrideRequest replaces or clears a single month's amount for a recurring
// direct-cash Budget bill without altering future occurrences.
type BillOverrideRequest struct {
	ID       string   `json:"id"`
	Month    string   `json:"month"`
	Amount   *USD     `json:"amount,omitempty"`
	Clear    bool     `json:"clear,omitempty"`
	Revision Revision `json:"revision"`
}

func (q *BillOverrideRequest) UnmarshalJSON(raw []byte) error {
	type wire BillOverrideRequest
	return contractjson.Object(raw, (*wire)(q))
}

// SetBillOverride replaces or clears a single monthly occurrence of a recurring bill.
func (h *Household) SetBillOverride(ctx context.Context, q BillOverrideRequest) (Revision, error) {
	if strings.TrimSpace(q.ID) == "" {
		return "", contractjson.At("id", errors.New("supply a scheduled bill ID"))
	}
	if _, err := time.Parse("2006-01", q.Month); err != nil || len(q.Month) != 7 {
		return "", contractjson.At("month", errors.New("use YYYY-MM format"))
	}
	if (q.Amount != nil) == q.Clear {
		return "", contractjson.Invalid(errors.New("supply either amount or clear: true"))
	}
	if q.Revision == "" {
		return "", contractjson.At("revision", errors.New("supply the current entry revision"))
	}
	var cents *int64
	if q.Amount != nil {
		if q.Amount.Cents() < 0 {
			return "", contractjson.At("amount", errors.New("override amount must be non-negative"))
		}
		v := q.Amount.Cents()
		cents = &v
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (Revision, error) {
		rev, err := budget.SetBillOverride(ctx, tx, q.ID, q.Month, cents, q.Clear, q.Revision.String())
		return Revision(rev), err
	})
}

// ManualPostingRequest creates or revises a manually entered cash or card
// transaction on the household bank ledger. Negative amounts record purchases;
// positive amounts record deposits or refunds.
type ManualPostingRequest struct {
	ID          string              `json:"id"`
	Destination string              `json:"destination"`
	Date        string              `json:"date"`
	Payee       string              `json:"payee"`
	Amount      USD                 `json:"amount"`
	Category    string              `json:"category,omitempty"`
	Allocations []PostingAllocation `json:"allocations,omitempty"`
	Revision    Revision            `json:"revision,omitempty"`
}

func (q *ManualPostingRequest) UnmarshalJSON(raw []byte) error {
	type wire ManualPostingRequest
	return contractjson.Object(raw, (*wire)(q))
}

// VoidManualPostingRequest voids a manually entered posting at its observed revision.
type VoidManualPostingRequest struct {
	ID          string   `json:"id"`
	Destination string   `json:"destination"`
	Revision    Revision `json:"revision"`
}

func (q *VoidManualPostingRequest) UnmarshalJSON(raw []byte) error {
	type wire VoidManualPostingRequest
	return contractjson.Object(raw, (*wire)(q))
}

func manualPostingKey(destination, id string) string {
	return "manual/" + destination + "/" + id
}

// SaveManualPosting creates or revises a manual transaction directly in the
// household cash and envelope ledger without requiring an OFX or CSV import.
func (h *Household) SaveManualPosting(ctx context.Context, q ManualPostingRequest) (AttributedBankPosting, error) {
	var empty AttributedBankPosting
	if !budget.ValidEnvelopeID(q.ID) {
		return empty, contractjson.At("id", errors.New("provide a lowercase manual posting ID"))
	}
	if !budget.ValidEnvelopeID(q.Destination) {
		return empty, contractjson.At("destination", errors.New("provide a lowercase account destination"))
	}
	if !validBankDate(q.Date) {
		return empty, contractjson.At("date", errors.New("use YYYY-MM-DD format"))
	}
	payee := strings.TrimSpace(q.Payee)
	if payee == "" || len(payee) > 160 {
		return empty, contractjson.At("payee", errors.New("provide a payee name of 1 to 160 bytes"))
	}
	if q.Amount.Cents() == 0 {
		return empty, contractjson.At("amount", errors.New("manual posting amount must be non-zero"))
	}
	if q.Category != "" && len(q.Allocations) > 0 {
		return empty, contractjson.Invalid(errors.New("supply either category or allocations, not both"))
	}
	parts := q.Allocations
	if q.Category != "" {
		if !budget.ValidEnvelopeID(q.Category) {
			return empty, contractjson.At("category", errors.New("provide a lowercase category ID"))
		}
		abs := q.Amount.Cents()
		if abs < 0 {
			abs = -abs
		}
		parts = []PostingAllocation{{Category: q.Category, Amount: USDFromCents(abs)}}
	}
	var allocs []budget.PostingAllocation
	if len(parts) > 0 {
		var err error
		allocs, err = bankAllocations(parts, q.Amount.Cents())
		if err != nil {
			return empty, err
		}
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (AttributedBankPosting, error) {
		if err := checkNativeDestination(tx, q.Destination); err != nil {
			if errors.Is(err, ErrInvalidInput) {
				return empty, contractjson.At("destination", err)
			}
			return empty, err
		}
		existing, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		for _, old := range existing.BankPostings {
			if old.Destination == q.Destination && old.CreditCard {
				return empty, contractjson.At("destination", fmt.Errorf("destination %q is a credit-card register; manual postings only support cash destinations", q.Destination))
			}
		}
		key := manualPostingKey(q.Destination, q.ID)
		if q.Revision != "" {
			found := false
			for _, old := range existing.BankPostings {
				if old.Key != key {
					continue
				}
				found = true
				if old.Deleted {
					return empty, household.ErrNotFound
				}
				if Revision(old.Revision) != q.Revision {
					return empty, ErrRevisionConflict
				}
				if old.LoanPayment != nil || old.TransferID != "" || old.NativeTransferID != "" {
					return empty, contractjson.Invalid(errors.New("cannot overwrite a posting linked to a loan payment or transfer"))
				}
				break
			}
			if !found {
				return empty, household.ErrNotFound
			}
		}
		posting := budget.BankPosting{
			Bank:        "manual",
			Account:     q.Destination,
			Destination: q.Destination,
			FITID:       q.ID,
			Key:         key,
			Date:        q.Date,
			Name:        payee,
			Cents:       q.Amount.Cents(),
			Allocations: allocs,
		}
		rev, err := budget.SaveBankPostingRevision(ctx, tx, posting, q.Revision.String())
		if err != nil {
			return empty, err
		}
		posting.Revision = rev
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return empty, err
		}
		return attributedPosting(plan, posting), nil
	})
}

// VoidManualPosting marks a manual posting deleted at its observed revision,
// restoring household cash and category envelopes.
func (h *Household) VoidManualPosting(ctx context.Context, q VoidManualPostingRequest) (DeletedRecord, error) {
	if !budget.ValidEnvelopeID(q.ID) {
		return DeletedRecord{}, contractjson.At("id", errors.New("provide a lowercase manual posting ID"))
	}
	if !budget.ValidEnvelopeID(q.Destination) {
		return DeletedRecord{}, contractjson.At("destination", errors.New("provide a lowercase account destination"))
	}
	if q.Revision == "" {
		return DeletedRecord{}, contractjson.At("revision", errors.New("supply the current posting revision"))
	}
	key := manualPostingKey(q.Destination, q.ID)
	_, err := transaction(ctx, h.db.Update, func(tx household.Writer) (struct{}, error) {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return struct{}{}, err
		}
		for _, p := range plan.BankPostings {
			if p.Key != key || p.Deleted {
				continue
			}
			if Revision(p.Revision) != q.Revision {
				return struct{}{}, ErrRevisionConflict
			}
			if p.LoanPayment != nil || p.TransferID != "" || p.NativeTransferID != "" {
				return struct{}{}, contractjson.Invalid(errors.New("cannot void a posting linked to a loan payment or transfer"))
			}
			p.Deleted = true
			_, err := budget.SaveBankPostingRevision(ctx, tx, p, q.Revision.String())
			return struct{}{}, err
		}
		return struct{}{}, household.ErrNotFound
	})
	if err != nil {
		return DeletedRecord{}, err
	}
	return DeletedRecord{ID: q.ID}, nil
}
