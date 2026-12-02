package budget

import (
	"context"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// BankPosting preserves a bank observation separately from editable schedules.
type BankPosting struct {
	Bank, Account, Destination, FITID string
	Date, Name, Schedule, Key         string
	Cents                             int64
}

func SaveBankPosting(ctx context.Context, tx storage.Writer, p BankPosting) error {
	_, err := (store{tx}).save(ctx, "@bank/"+p.Key, "", p)
	return err
}
