package budget

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/KameronKales/planfi-cli/internal/storage"
)

// BankLedgerBalance records the balance a bank reported for one destination.
type BankLedgerBalance struct {
	Destination string
	Date        string
	Cents       int64
}

// BankClose keeps the user-confirmed receipt separate from cash flows.
type BankClose struct {
	Destination string
	Date        string
	Receipt     json.RawMessage
}

func bankRecordID(prefix string, fields ...string) string {
	raw, _ := json.Marshal(fields)
	return fmt.Sprintf("@%s/%x", prefix, sha256.Sum256(raw))
}
func SaveBankLedgerBalance(ctx context.Context, tx storage.Writer, b BankLedgerBalance) error {
	key := bankRecordID("bank-balance", b.Destination, b.Date, fmt.Sprint(b.Cents))
	exists, err := storage.Exists(tx, storage.K("budget", key))
	if err != nil || exists {
		return err
	}
	_, err = (store{tx}).save(ctx, key, "", b)
	return err
}
func SaveBankClose(ctx context.Context, tx storage.Writer, b BankClose) error {
	_, err := (store{tx}).save(ctx, bankRecordID("bank-close", b.Destination, b.Date), "", b)
	return err
}
