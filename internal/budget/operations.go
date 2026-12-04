package budget

import (
	"context"
	"errors"

	"github.com/KameronKales/planfi-cli/internal/storage"
)

// These functions run the same operations as the CLI inside the caller's transaction.
func OpeningCash(ctx context.Context, tx storage.Writer, balance Balance, revision string) (string, error) {
	r, err := (budgetService{store{tx}}).setStartingCash(ctx, balanceInput{Balance: balance, Revision: revision})
	return r.Revision, err
}

func WriteEntry(ctx context.Context, tx storage.Writer, entry Entry, revision string) (string, error) {
	r, err := (budgetService{store{tx}}).saveEntry(ctx, saveInput{Entry: entry, Revision: revision})
	return r.Revision, err
}

func DeleteEntry(ctx context.Context, tx storage.Writer, id, revision string) error {
	_, err := (budgetService{store{tx}}).removeEntry(ctx, deleteInput{ID: id, Revision: revision})
	// Other Budget writes report a conflict for a missing prior revision. A typed
	// entry deletion distinguishes an already removed schedule from a stale edit.
	if errors.Is(err, ErrRevisionConflict) {
		if _, readErr := tx.Get(storage.K("budget", id)); readErr != nil {
			return readErr
		}
	}
	return err
}

func ReconcileMonth(ctx context.Context, tx storage.Writer, month string, actual int64, revision string) error {
	_, err := (budgetService{store{tx}}).confirmMonthEnd(ctx, closeInput{Month: month, Actual: actual, Revision: revision})
	return err
}

func Overview(ctx context.Context, tx storage.Reader, month string) (MonthlyOverview, error) {
	return (budgetService{store{tx}}).monthlyOverview(ctx, overviewInput{Month: month})
}

// Records returns the current Budget records and their write revisions.
func Records(ctx context.Context, tx storage.Reader) (Plan, error) {
	return (store{tx}).load(ctx)
}
