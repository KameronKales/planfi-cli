package planning

import (
	"context"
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
	Month    string   `json:"month"`
	Category string   `json:"category"`
	Revision Revision `json:"revision"`
}

func (q *DeleteCategorySpendingTargetRequest) UnmarshalJSON(raw []byte) error {
	type wire DeleteCategorySpendingTargetRequest
	return contractjson.Object(raw, (*wire)(q))
}

// DeleteMerchantRule deletes a merchant categorization rule at its observed revision.
func (h *Household) DeleteMerchantRule(ctx context.Context, id string, revision Revision) (DeletedRecord, error) {
	_, err := transaction(ctx, h.db.Update, func(tx household.Writer) (struct{}, error) {
		return struct{}{}, budget.DeleteMerchantRule(ctx, tx, id, revision.String())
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
func (h *Household) ArchiveInvestmentAccount(ctx context.Context, id string, revision Revision) (InvestmentAccountDetail, error) {
	if !inventoryLabel(id) {
		return InvestmentAccountDetail{}, contractjson.At("id", errors.New("supply a valid account ID"))
	}
	if err := validateRequiredCounterRevision("revision", revision); err != nil {
		return InvestmentAccountDetail{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (InvestmentAccountDetail, error) {
		key := storage.K("inventory", id)
		old, err := storage.Get[inventoryRecord](tx, key)
		if err != nil {
			return InvestmentAccountDetail{}, err
		}
		nextRev, err := checkRequiredCounterRevision("revision", revision, old.Revision)
		if err != nil {
			return InvestmentAccountDetail{}, err
		}
		detail, err := old.detail(id)
		if err != nil {
			return InvestmentAccountDetail{}, err
		}
		detail.Account.Archived = true
		detail.Execution = nil
		detail.Dividend = nil
		detail.Split = nil
		detail.Interest = nil
		detail.Transfer = nil
		detail.Revision = RevisionFromInt64(nextRev)
		return writeInvestmentSnapshot(tx, detail, revision)
	})
}

// ArchiveLenderLoan marks a lender loan archived at its observed revision while
// preserving its payment and escrow register history.
func (h *Household) ArchiveLenderLoan(ctx context.Context, id string, revision Revision) (LenderLoan, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (LenderLoan, error) {
		saved, err := budget.ArchiveLenderLoan(ctx, tx, id, revision.String())
		if err != nil {
			return LenderLoan{}, err
		}
		return presentLenderLoan(saved), nil
	})
}
