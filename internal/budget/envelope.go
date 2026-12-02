package budget

import (
	"context"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// EnvelopeMove assigns existing household cash to a purpose without creating a ledger posting.
type EnvelopeMove struct {
	ID, Date, From, To string
	Cents              int64
}

func ValidEnvelopeID(id string) bool { return slug.MatchString(id) }
func SaveEnvelopeMove(ctx context.Context, tx storage.Writer, m EnvelopeMove) error {
	_, err := (store{tx}).save(ctx, "@envelope/"+m.ID, "", m)
	return err
}
