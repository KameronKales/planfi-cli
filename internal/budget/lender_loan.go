package budget

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// LoanPMI persists a monthly mortgage insurance premium (in USD cents) and the
// number of billed PMI months measured from LenderLoan.Date.
type LoanPMI struct {
	Monthly int64
	Months  int // measured from LenderLoan.Date
}

type LenderLoan struct {
	ID, Date             string
	EscrowOpened         bool  `json:",omitempty"`
	OpeningEscrow        int64 `json:",omitempty"`
	Principal            int64
	DefaultAPRMillionths *int64   `json:",omitempty"`
	DefaultMinPayment    *int64   `json:",omitempty"`
	OriginalTermMonths   *int     `json:",omitempty"`
	MonthlyPI            *int64   `json:",omitempty"`
	PMI                  *LoanPMI `json:",omitempty"`
	PropertyID           string   `json:",omitempty"`
	AutopayAccountID     string   `json:",omitempty"`
	Archived             bool     `json:",omitempty"`
	Revision             string   `json:"-"`
}
type LoanPayment struct {
	Escrow              int64 `json:",omitempty"`
	LoanID              string
	Principal, Interest int64
}

func SaveLenderLoan(ctx context.Context, tx storage.Writer, loan LenderLoan) (string, error) {
	return (store{tx}).save(ctx, "@lender-loan/"+loan.ID, loan.Revision, loan)
}

func ArchiveLenderLoan(ctx context.Context, tx storage.Writer, id, revision string) (LenderLoan, error) {
	if !ValidEnvelopeID(id) {
		return LenderLoan{}, contractjson.At("id", errors.New("provide a lowercase loan ID"))
	}
	if revision == "" {
		return LenderLoan{}, contractjson.At("revision", errors.New("supply the current loan revision"))
	}
	key := "@lender-loan/" + id
	rec, err := storage.Get[record](tx, storage.K("budget", key))
	if err != nil {
		return LenderLoan{}, err
	}
	if rec.Revision != revision {
		return LenderLoan{}, ErrRevisionConflict
	}
	var loan LenderLoan
	if err := json.Unmarshal([]byte(rec.Payload), &loan); err != nil {
		return LenderLoan{}, err
	}
	if loan.Archived {
		return LenderLoan{}, contractjson.Invalid(errors.New("lender loan is already archived"))
	}
	loan.Archived = true
	loan.Revision = revision
	nextRev, err := (store{tx}).save(ctx, key, revision, loan)
	if err != nil {
		return LenderLoan{}, err
	}
	loan.Revision = nextRev
	return loan, nil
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
