package budget

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/storage"
)

// SpendingTarget records one calendar month's spending limit without moving cash.
type SpendingTarget struct {
	Month    string `json:"month"`
	Category string `json:"category"`
	Cents    int64  `json:"cents"`
	Revision string `json:"-"`
}

func SaveSpendingTarget(ctx context.Context, tx storage.Writer, target SpendingTarget, clear bool) error {
	key := "@spending-target/" + target.Month + "/" + target.Category
	if clear {
		return (store{tx}).change(key, target.Revision, nil)
	}
	_, err := (store{tx}).save(ctx, key, target.Revision, target)
	return err
}
