package planning

import (
	"context"
	"slices"
	"strings"
	"unicode"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BankTransferSelection is the household's explicit confirmation that a bank
// transaction moved money between two of its own deposit accounts.
type BankTransferSelection struct {
	// CardPayment identifies both sides of a payment from a deposit account to a card.
	CardPayment  bool   `json:"cardPayment,omitempty"`
	ID           string `json:"id"`
	Counterparty string `json:"counterparty"`
}

func (s *BankTransferSelection) UnmarshalJSON(data []byte) error {
	type wire BankTransferSelection
	return contractjson.Object(data, (*wire)(s))
}

// BankTransferLeg is observed on one bank statement. StatementClose is the
// account's reported ledger balance as of its date when that leg was imported.
type BankTransferLeg struct {
	FITID          string     `json:"fitId"`
	Date           string     `json:"date"`
	Change         USD        `json:"change"`
	StatementClose *DatedCash `json:"statementClose,omitempty"`
}

type BankTransfer struct {
	ID     string           `json:"id"`
	Status string           `json:"status"`
	From   string           `json:"from"`
	To     string           `json:"to"`
	Debit  *BankTransferLeg `json:"debit,omitempty"`
	Credit *BankTransferLeg `json:"credit,omitempty"`
}

// An unclassified debit or credit can be the other bank's representation
// of a pending transfer. Only the user can distinguish it from ordinary cash.
func pendingBankTransfers(transfers map[string][]budget.BankPosting, p budget.BankPosting) []string {
	var ids []string
	for id, legs := range transfers {
		if len(legs) == 1 && legs[0].Counterparty == p.Destination && legs[0].Cents == -p.Cents {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func reviewTransferLeg(s BankTransferSelection, hasSchedule bool, p budget.BankPosting, other []budget.BankPosting) string {
	for _, label := range []string{s.ID, s.Counterparty, p.Destination} {
		if label == "" || strings.TrimSpace(label) != label || strings.IndexFunc(label, unicode.IsControl) >= 0 {
			return "supply a transfer ID, destination and counterparty without surrounding whitespace or control characters"
		}
	}
	if strings.EqualFold(s.Counterparty, p.Destination) {
		return "supply a shared transfer ID and the distinct owned counterparty destination in transfers for this FITID"
	}
	if p.CreditCard && !s.CardPayment {
		return "confirm a credit card payment with cardPayment on both legs"
	}
	if s.CardPayment && (p.CreditCard != (p.Cents > 0)) {
		return "a card payment must debit checking or savings and credit the card"
	}
	if hasSchedule {
		return "choose either an owned transfer or a scheduled cash flow"
	}
	if len(other) > 1 {
		return "this transfer ID already has both bank legs"
	}
	if len(other) == 1 {
		leg := other[0]
		if leg.CardPayment != s.CardPayment {
			return "select the same cardPayment treatment for both legs"
		}
		if leg.Destination != s.Counterparty || leg.Counterparty != p.Destination || leg.Cents != -p.Cents {
			return "the other leg must name the reciprocal destinations and the exact opposite signed amount; check the transfer ID"
		}
	}
	return ""
}

// BankTransfers lists original bank evidence in transfer ID order.
// A pending transfer exposes only the side that actually posted.
func (h *Household) BankTransfers(ctx context.Context) ([]BankTransfer, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]BankTransfer, error) {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return nil, err
		}
		byID := map[string]*BankTransfer{}
		for _, p := range plan.BankPostings {
			if p.TransferID == "" {
				continue
			}
			t := byID[p.TransferID]
			if t == nil {
				t = &BankTransfer{ID: p.TransferID, Status: "pending"}
				byID[t.ID] = t
			}
			leg := BankTransferLeg{FITID: p.FITID, Date: p.Date, Change: USDFromCents(p.Cents)}
			if p.CloseDate != "" {
				leg.StatementClose = &DatedCash{Date: p.CloseDate, Amount: USDFromCents(p.CloseCents)}
			}
			if p.Cents < 0 {
				t.From = p.Destination
				t.To = p.Counterparty
				t.Debit = &leg
			} else {
				t.From = p.Counterparty
				t.To = p.Destination
				t.Credit = &leg
			}
			if t.Debit != nil && t.Credit != nil {
				t.Status = "paired"
			}
		}
		out := make([]BankTransfer, 0, len(byID))
		for _, t := range byID {
			out = append(out, *t)
		}
		slices.SortFunc(out, func(a, b BankTransfer) int { return strings.Compare(a.ID, b.ID) })
		return out, nil
	})
}
