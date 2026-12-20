package budget

import (
	"context"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// BankPosting preserves a bank observation separately from editable schedules.
type BankPosting struct {
	NativeTransferID                  string          `json:",omitempty"`
	LocallyNamed                      bool            `json:",omitempty"`
	FromCSV                           bool            `json:",omitempty"`
	LoanPayment                       *LoanPayment    `json:",omitempty"`
	MerchantRuleID                    string          `json:",omitempty"`
	MerchantRuleRevision              string          `json:",omitempty"`
	CreditCard                        bool            `json:",omitempty"`
	CardPayment                       bool            `json:",omitempty"`
	LastCorrectionID                  string          `json:",omitempty"`
	Deleted                           bool            `json:",omitempty"`
	ScheduleDate                      string          `json:",omitempty"`
	Correction                        *BankCorrection `json:"-"`
	Bank, Account, Destination, FITID string
	Date, Name, Schedule, Key         string
	Allocations                       []PostingAllocation `json:",omitempty"`
	Cents                             int64
	Revision                          string `json:"-"`
	TransferID                        string `json:",omitempty"`
	Counterparty                      string `json:",omitempty"`
	BankKind                          string `json:",omitempty"`
	CloseDate                         string `json:",omitempty"`
	CloseCents                        int64  `json:",omitempty"`
	SourceID                          string `json:",omitempty"`
	ExternalRecordID                  string `json:",omitempty"`
	ObservedAt                        string `json:",omitempty"`
	ImportedAt                        string `json:",omitempty"`
	SourceDocID                       string `json:",omitempty"`
}

func SaveBankPosting(ctx context.Context, tx storage.Writer, p BankPosting) error {
	_, err := (store{tx}).save(ctx, "@bank/"+p.Key, p.Revision, p)
	return err
}

// MatchedDate preserves the schedule occurrence that was cleared, including
// when a correction changes the effective date of the bank posting.
func (p BankPosting) MatchedDate() string {
	if p.ScheduleDate != "" {
		return p.ScheduleDate
	}
	return p.Date
}

// SaveCSVReference records an explicitly reviewed source row alongside its posting.
// Its source-bound key remains valid after account reclassification or corrections.
func SaveCSVReference(ctx context.Context, tx storage.Writer, token, fitID string) error {
	_, err := (store{tx}).save(ctx, "@bank-csv-reference/"+token, "", fitID)
	return err
}
