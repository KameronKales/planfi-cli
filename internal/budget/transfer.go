package budget

import (
	"context"
	"errors"

	"github.com/KameronKales/planfi-cli/internal/storage"
)

// Transfer is one protected, signed cash leg in the Budget forecast and audit log.
type Transfer struct {
	ID         string `json:"id"`
	Date       string `json:"date"`
	Scenario   string `json:"scenario"`
	CashChange int64  `json:"cash_change_cents"`
}

// PostTransfer participates in the caller's transaction with the matching brokerage leg.
func PostTransfer(tx storage.Writer, t Transfer) error {
	s := store{tx}
	p, err := s.load(context.Background())
	if err != nil {
		return err
	}
	if p.Balance == nil || t.Date < p.Balance.Date {
		return errors.New("Budget must have an opening balance on or before the transfer date")
	}
	for _, c := range p.Closes {
		if c.Month >= t.Date[:7] {
			return errors.New("transfer date is in or before a reconciled Budget month")
		}
	}
	if t.CashChange < 0 {
		posted, err := date(t.Date)
		if err != nil {
			return err
		}
		balance, err := forecast(p, posted)
		if err != nil {
			return err
		}
		if balance.Ending+t.CashChange < 0 {
			return errors.New("insufficient Budget cash on the transfer date")
		}
	}
	_, err = s.save(context.Background(), "@transfer/"+t.ID, "", t)
	return err
}
