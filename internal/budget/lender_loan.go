package budget

import (
	"context"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

type LenderLoan struct {
	ID, Date  string
	Principal int64
	Revision  string `json:"-"`
}
type LoanPayment struct {
	LoanID              string
	Principal, Interest int64
}

func SaveLenderLoan(ctx context.Context, tx storage.Writer, loan LenderLoan) (string, error) {
	return (store{tx}).save(ctx, "@lender-loan/"+loan.ID, loan.Revision, loan)
}
