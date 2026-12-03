package budget

import (
	"context"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

type LenderLoan struct {
	ID, Date      string
	EscrowOpened  bool  `json:",omitempty"`
	OpeningEscrow int64 `json:",omitempty"`
	Principal     int64
	Revision      string `json:"-"`
}
type LoanPayment struct {
	Escrow              int64 `json:",omitempty"`
	LoanID              string
	Principal, Interest int64
}

func SaveLenderLoan(ctx context.Context, tx storage.Writer, loan LenderLoan) (string, error) {
	return (store{tx}).save(ctx, "@lender-loan/"+loan.ID, loan.Revision, loan)
}

// EscrowDisbursement is a servicer observation. It never posts against checking.
type EscrowDisbursement struct {
	LoanID, ID, Date, Category string
	Cents                      int64
	Revision                   string `json:"-"`
}

func SaveEscrowDisbursement(ctx context.Context, tx storage.Writer, d EscrowDisbursement) (string, error) {
	return (store{tx}).save(ctx, "@escrow/"+d.LoanID+"/"+d.ID, d.Revision, d)
}
