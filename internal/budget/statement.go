package budget

import (
	"context"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// BankPosting preserves a bank observation separately from editable schedules.
type BankPosting struct {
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
}

func SaveBankPosting(ctx context.Context, tx storage.Writer, p BankPosting) error {
	_, err := (store{tx}).save(ctx, "@bank/"+p.Key, p.Revision, p)
	return err
}
