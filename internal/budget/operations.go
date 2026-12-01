package budget

import (
	"context"
	"database/sql"
)

// These functions run the same operations as the CLI inside the caller's transaction.
func OpeningCash(ctx context.Context, tx *sql.Tx, balance Balance, revision string) (string, error) {
	r, err := (budgetService{store{tx}}).setStartingCash(ctx, balanceInput{Balance: balance, Revision: revision})
	return r.Revision, err
}

func WriteEntry(ctx context.Context, tx *sql.Tx, entry Entry, revision string) (string, error) {
	r, err := (budgetService{store{tx}}).saveEntry(ctx, saveInput{Entry: entry, Revision: revision})
	return r.Revision, err
}

func Overview(ctx context.Context, tx *sql.Tx, month string) (MonthlyOverview, error) {
	return (budgetService{store{tx}}).monthlyOverview(ctx, overviewInput{Month: month})
}
