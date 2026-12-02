package budget

import (
	"context"
	"errors"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// Transfer is one protected, signed cash leg in the Budget forecast and audit log.
type Transfer struct {
	label      string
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

// ScheduleCashTransfer adds the two legs of a planned same-day move in memory.
func ScheduleCashTransfer(from, to *Plan, id, posted, fromID, toID string, cents int64) error {
	if !slug.MatchString(id) {
		return contractjson.At("id", errors.New("provide a lowercase transfer slug"))
	}
	if _, err := date(posted); err != nil {
		return contractjson.At("date", err)
	}
	if cents <= 0 || cents > maxAmount {
		return contractjson.At("amount", errors.New("transfer amount must be positive and at most 10 billion cents"))
	}
	from.Transfers = append(from.Transfers, Transfer{ID: id, Date: posted, CashChange: -cents, label: "Transfer to " + toID})
	to.Transfers = append(to.Transfers, Transfer{ID: id, Date: posted, CashChange: cents, label: "Transfer from " + fromID})
	return nil
}
