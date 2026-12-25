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

func SetBillOverride(ctx context.Context, tx storage.Writer, id, month string, amount *int64, clear bool, revision string) (string, error) {
	r, err := (budgetService{store{tx}}).setBillOverride(ctx, billOverrideInput{ID: id, Month: month, Amount: amount, Clear: clear, Revision: revision})
	return r.Revision, err
}

func SaveCard(ctx context.Context, tx storage.Writer, card SavedCard) (SavedCard, error) {
	r, err := (budgetService{store{tx}}).saveCard(ctx, card)
	if err != nil {
		return SavedCard{}, err
	}
	card.Card = card.Card.normalized()
	card.Revision = r.Revision
	return card, nil
}

func SaveCardStatement(ctx context.Context, tx storage.Writer, input CardStatementInput) (SavedEntry, error) {
	return (budgetService{store{tx}}).saveCardStatement(ctx, input)
}

func SaveBankPostingRevision(ctx context.Context, tx storage.Writer, p BankPosting, previous string) (string, error) {
	if err := p.ValidateCrossAccountLink(); err != nil {
		return "", err
	}
	p.Revision = ""
	return (store{tx}).save(ctx, "@bank/"+p.Key, previous, p)
}

func Overview(ctx context.Context, tx storage.Reader, month string) (MonthlyOverview, error) {
	return (budgetService{store{tx}}).monthlyOverview(ctx, overviewInput{Month: month})
}

// Records returns the current Budget records and their write revisions.
func Records(ctx context.Context, tx storage.Reader) (Plan, error) {
	return (store{tx}).load(ctx)
}
