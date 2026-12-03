package budget

import (
	"context"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// BankCorrection captures the bank evidence and the prior ordinary posting.
// The original FITID anchors reconciliation receipts across successive changes.
type BankCorrection struct {
	BeforeCSV                          bool         `json:",omitempty"`
	BeforeLoanPayment, LoanPayment     *LoanPayment `json:",omitempty"`
	Bank, Account, Destination         string
	ID, Target, Original, Action       string
	Date, Name, Kind                   string
	Cents                              int64
	BeforeDate, BeforeName, BeforeKind string
	BeforeCents                        int64
	PriorRevision                      string
	BeforeAllocations, Allocations     []PostingAllocation `json:",omitempty"`
}

func SaveBankCorrection(ctx context.Context, tx storage.Writer, c BankCorrection) error {
	_, err := (store{tx}).save(ctx, bankRecordID("bank-correction", c.Bank, c.Account, c.ID), "", c)
	return err
}
