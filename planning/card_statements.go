package planning

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// UpcomingCardStatement identifies a statement's close and payment dates.
// StatementEntered is true for any booked total, including zero.
type UpcomingCardStatement struct {
	CardID             string `json:"cardId"`
	Name               string `json:"name"`
	StatementCloseDate string `json:"statementCloseDate"`
	PaymentDate        string `json:"paymentDate"`
	StatementEntered   bool   `json:"statementEntered"`
}

// UpcomingCardStatements reads the saved card cycles for a payment month
// (YYYY-MM), ordered by statement close date and then card ID.
func (h *Household) UpcomingCardStatements(ctx context.Context, paymentMonth string) ([]UpcomingCardStatement, error) {
	month, err := time.Parse("2006-01", paymentMonth)
	if err != nil || month.Year() < 1900 || month.Year() > 2199 {
		return nil, contractjson.At("paymentMonth", errors.New("use a payment month YYYY-MM from 1900 through 2199"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]UpcomingCardStatement, error) {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return nil, err
		}
		payments := plan.CardPayments(month)
		out := make([]UpcomingCardStatement, 0, len(payments))
		for _, p := range payments {
			out = append(out, UpcomingCardStatement{
				CardID: p.CardID, Name: p.Name, StatementCloseDate: p.Close,
				PaymentDate: p.Due, StatementEntered: p.Entered,
			})
		}
		slices.SortFunc(out, func(a, b UpcomingCardStatement) int {
			return cmp.Or(cmp.Compare(a.StatementCloseDate, b.StatementCloseDate), cmp.Compare(a.CardID, b.CardID))
		})
		return out, nil
	})
}
