package planning

import (
	"errors"
	"math"

	"github.com/KameronKales/planfi-cli/internal/budget"
)

// addInTransit bridges differences in posting dates between two owned registers.
// A posted debit creates a receivable until the credit arrives. A credit that
// appears before the debit has the opposite sign. Neither changes consumption.
func (b *currencyReportBuilder) addInTransit(p budget.Plan, combinedDeposits bool) error {
	pending := make(map[string]budget.BankPosting)
	for _, row := range p.BankPostings {
		if row.TransferID == "" || row.Deleted || row.Date > b.result.AsOf {
			continue
		}
		// Aggregate deposit cash already preserves owned transfers in transit.
		// A card payment also involves a separately reported card liability.
		if combinedDeposits && !row.CardPayment {
			continue
		}
		if _, ok := pending[row.TransferID]; ok {
			// The register importer admits only reciprocal, equal and opposite legs.
			delete(pending, row.TransferID)
		} else {
			pending[row.TransferID] = row
		}
	}
	for id, row := range pending {
		if row.Cents == math.MinInt64 {
			return errors.New("transfer in transit exceeds signed USD cents")
		}
		v := currencyAmount("USD", -row.Cents)
		if err := b.addAccount("transfer-in-transit", id, row.Date, &v); err != nil {
			return err
		}
	}
	return nil
}
