package planning

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// DeletedRecord identifies a removed record by its stable ID.
type DeletedRecord struct {
	ID string `json:"id"`
}

// DeleteCategorySpendingTargetRequest removes a monthly category spending target
// at its observed revision.
type DeleteCategorySpendingTargetRequest struct {
	Month    string `json:"month"`
	Category string `json:"category"`
	Revision string `json:"revision"`
}

func (q *DeleteCategorySpendingTargetRequest) UnmarshalJSON(raw []byte) error {
	type wire DeleteCategorySpendingTargetRequest
	return contractjson.Object(raw, (*wire)(q))
}

// DeleteMerchantRule deletes a merchant categorization rule at its observed revision.
func (h *Household) DeleteMerchantRule(ctx context.Context, id, revision string) (DeletedRecord, error) {
	_, err := transaction(ctx, h.db.Update, func(tx household.Writer) (struct{}, error) {
		return struct{}{}, budget.DeleteMerchantRule(ctx, tx, id, revision)
	})
	if err != nil {
		return DeletedRecord{}, err
	}
	return DeletedRecord{ID: id}, nil
}

// DeleteCategorySpendingTarget clears a monthly category spending target at its observed revision.
func (h *Household) DeleteCategorySpendingTarget(ctx context.Context, q DeleteCategorySpendingTargetRequest) (CategorySpendingPlanReport, error) {
	if q.Revision == "" {
		return CategorySpendingPlanReport{}, contractjson.At("revision", errors.New("supply the current target revision to delete it"))
	}
	return h.SaveCategorySpendingTarget(ctx, SaveCategorySpendingTargetRequest{
		Month:    q.Month,
		Category: q.Category,
		Clear:    true,
		Revision: q.Revision,
	})
}

// ArchiveInvestmentAccount marks an investment account archived at its observed revision
// while retaining all historical valuations, statements, and forecast receipts.
func (h *Household) ArchiveInvestmentAccount(ctx context.Context, id string, revision int64) (InvestmentAccountDetail, error) {
	if !inventoryLabel(id) {
		return InvestmentAccountDetail{}, contractjson.At("id", errors.New("supply a valid account ID"))
	}
	if revision < 1 {
		return InvestmentAccountDetail{}, contractjson.At("revision", errors.New("supply the observed account revision"))
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (InvestmentAccountDetail, error) {
		key := storage.K("inventory", id)
		old, err := storage.Get[inventoryRecord](tx, key)
		if err != nil {
			return InvestmentAccountDetail{}, err
		}
		if old.Revision != revision {
			return InvestmentAccountDetail{}, ErrRevisionConflict
		}
		detail, err := old.detail(id)
		if err != nil {
			return InvestmentAccountDetail{}, err
		}
		detail.Account.Archived = true
		body, err := json.Marshal(detail.Account)
		if err != nil {
			return InvestmentAccountDetail{}, err
		}
		next := inventoryRecord{Revision: old.Revision + 1, Document: string(body)}
		if err := storage.Put(tx, key, next); err != nil {
			return InvestmentAccountDetail{}, err
		}
		detail.Revision = next.Revision
		return detail, nil
	})
}

// ArchiveLenderLoan marks a lender loan archived at its observed revision while
// preserving its payment and escrow register history.
func (h *Household) ArchiveLenderLoan(ctx context.Context, id, revision string) (LenderLoan, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (LenderLoan, error) {
		saved, err := budget.ArchiveLenderLoan(ctx, tx, id, revision)
		if err != nil {
			return LenderLoan{}, err
		}
		out := LenderLoan{
			ID:        saved.ID,
			Date:      saved.Date,
			Principal: USDFromCents(saved.Principal),
			Archived:  saved.Archived,
			Revision:  saved.Revision,
		}
		if saved.EscrowOpened {
			esc := USDFromCents(saved.OpeningEscrow)
			out.OpeningEscrow = &esc
		}
		return out, nil
	})
}
